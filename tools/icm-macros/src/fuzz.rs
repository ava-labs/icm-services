//! This contains the macro definitions for deriving fuzz factories on Solidity structs.
//!
//! A factory builds one valid value of a struct from a seed, for use by fuzz tests. Deriving it is
//! automatic for every struct that has both `#[pack]` and `#[unpack]`. A struct that lacks either
//! gets no factory, and a `#[fuzz(...)]` on it has no effect: it is neither used nor reported.
//! There are two annotations, and both only say what cannot be inferred.
//!
//! `#[fuzz(ignore)]` on a struct: no factory is derived for it. A struct that has a field of this
//! type then has to say how to build it, with `#[fuzz(method = ...)]` on that field.
//!
//! `#[fuzz(method = "name")]`: the field's value is built by calling the hand-written factory
//! `name` instead of generated code. This is for a type the derived factory has no way to build
//! itself, such as a struct that has no macros of its own. The function takes the stream state
//! and returns the value and the advanced state, exactly like a generated factory:
//! `function name(uint256 seed) pure returns (T memory value, uint256 next)`. The state it is
//! handed has already been stepped, so it can be used as it is. A field that `#[pack(ignore)]` or
//! `#[unpack(default)]` skips may not have a `method`: it is not in the bytes, so a value built
//! for it could not come back from a round trip. That is an error.
//!
//! The factory is `function fuzz{Name}(uint256 seed) internal pure returns (Name memory,
//! uint256)`, placed next to the struct's `pack` function, with no visibility keyword at file
//! level. Being `internal` and unused, it adds nothing to deployed bytecode.
//!
//! A struct gets no factory when it has a field the rule cannot build and no `#[fuzz(method)]`
//! for it, or when it contains a struct that gets none. Each such struct is reported on stderr
//! with the reason, and is otherwise unaffected. A `#[fuzz(method)]` that names a function that
//! does not exist is reported by `solc`, against that annotation.

mod builder;
mod gen_tests;
mod hooks;

use std::collections::HashSet;

use reforge::PreprocessingData;
use solar::sema::Gcx;
use solar::sema::hir::{ContractId, StructId};

use builder::{Call, Emitter, FactoryName, FactoryNames, fuzz_fn_name};
pub use gen_tests::derive_fuzz_tests_with;
pub use hooks::FieldArgs;

use crate::common::{insertion_point, trigger_location};
use crate::orchestrator::{MacroKey, PackState};

/// Reads the `#[fuzz(...)]` annotations of every struct and its fields and records them in
/// `state`. A struct that carries none is not recorded.
pub fn record_fuzz_annotations(
    ctx: &Gcx,
    data: &mut PreprocessingData<'_>,
    state: &mut PackState,
) -> foundry_compilers::error::Result<()> {
    for struct_def in ctx.hir.structs() {
        let ignored = hooks::parse_ignore(ctx, struct_def, data)
            .map_err(foundry_compilers::error::SolcError::msg)?;
        let fields = hooks::parse_fields(ctx, struct_def, data)
            .map_err(foundry_compilers::error::SolcError::msg)?;
        // `pack` and `unpack` have recorded their fields by now. A field that either of them skips
        // is not in the bytes, so a value built for it would never come back from a round trip.
        let key = MacroKey::from_span(ctx, struct_def.source, struct_def.span)
            .map_err(foundry_compilers::error::SolcError::msg)?;
        if let Some(record) = state.get(key) {
            for (index, (&field_id, args)) in struct_def.fields.iter().zip(&fields).enumerate() {
                if args.method.is_some() && record.skipped_in_any_direction(index) {
                    let field = ctx.hir.variable(field_id);
                    let name = field.name.as_ref().map_or("?", |name| name.as_str());
                    return Err(foundry_compilers::error::SolcError::msg(format!(
                        "field `{name}` of `{}` has `#[fuzz(method)]` but is skipped by \
                         `#[pack(ignore)]` or `#[unpack(default)]`; a value that is not in the \
                         bytes cannot be built for a round trip, so drop one of them",
                        struct_def.name
                    )));
                }
            }
        }
        if ignored || fields.iter().any(|field| *field != FieldArgs::default()) {
            state.record_fuzz(ctx, struct_def, ignored, fields)?;
        }
    }
    Ok(())
}

/// Reports on stderr that `name` gets no factory, and why.
fn warn_skipped(name: impl std::fmt::Display, reason: &str) {
    eprintln!("warning: no fuzz factory for `{name}`: {reason}");
}

/// Generates a factory for every struct that has both `pack` and `unpack` generated, placed next
/// to its `pack` function.
///
/// A factory calls the factories of the structs it contains, so a struct only gets one if every
/// struct it calls gets one too. A struct that cannot is reported on stderr and skipped.
pub fn derive_fuzz_with(
    ctx: &Gcx,
    data: &mut PreprocessingData<'_>,
    state: &PackState,
) -> foundry_compilers::error::Result<Vec<StructId>> {
    // Factories are named after the pack function of their struct, so that a `name` override on
    // `#[pack]` keeps them apart too. A factory calls the ones of the structs it contains, so
    // every name has to be known before any emitter is built.
    let mut fn_names = FactoryNames::new();
    let mut candidates = Vec::new();
    for id in ctx.hir.strukt_ids() {
        let struct_def = ctx.hir.strukt(id);
        let key = MacroKey::from_span(ctx, struct_def.source, struct_def.span)
            .map_err(foundry_compilers::error::SolcError::msg)?;
        let Some(record) = state.get(key) else {
            continue;
        };
        let Some(pack) = &record.pack else {
            continue;
        };
        fn_names.insert(
            id,
            FactoryName {
                name: fuzz_fn_name(&pack.fn_name),
                placed_in: pack.contract,
            },
        );
        if record.unpack.is_none() {
            continue;
        }
        // An explicit opt-out is not reported: structs that contain this one have to say how to
        // build it instead, and are reported if they do not.
        if record.fuzz_ignored {
            continue;
        }
        match Emitter::new(ctx, struct_def, record, pack.contract) {
            Ok(emitter) => candidates.push((id, pack.contract, emitter)),
            Err(reason) => warn_skipped(struct_def.name, &reason),
        }
    }

    let buildable = buildable_types(&candidates);
    emit_factories(ctx, data, candidates, &buildable, &fn_names)
}

/// A struct that may get a factory: its id, the contract the factory is placed in, and the
/// emitter that builds it.
type Candidate<'a, 'hir> = (StructId, Option<ContractId>, Emitter<'a, 'hir>);

/// Inserts the factory of every candidate in `buildable`, and reports on stderr the ones that are
/// not, with the struct that is in their way. Returns the structs that got one.
fn emit_factories(
    ctx: &Gcx,
    data: &mut PreprocessingData<'_>,
    candidates: Vec<Candidate<'_, '_>>,
    buildable: &HashSet<StructId>,
    fn_names: &FactoryNames,
) -> foundry_compilers::error::Result<Vec<StructId>> {
    let mut emitted = Vec::new();
    for (id, placed_in, emitter) in candidates {
        let struct_def = ctx.hir.strukt(id);
        if !buildable.contains(&id) {
            let missing = emitter.recursive_calls().find_map(|call| match call {
                Call::Generated(dep) if !buildable.contains(&dep) => Some(ctx.hir.strukt(dep).name),
                _ => None,
            });
            let reason = missing.map_or_else(
                || "it calls a factory that cannot be built".to_string(),
                |dep| format!("it needs a factory for `{dep}`, which has none"),
            );
            warn_skipped(struct_def.name, &reason);
            continue;
        }

        let (target_source_id, insertion_offset) = insertion_point(
            ctx,
            placed_in,
            struct_def.contract,
            struct_def.source,
            struct_def.span,
        )
        .map_err(foundry_compilers::error::SolcError::msg)?;
        let struct_trigger = trigger_location(ctx, struct_def.source, struct_def.span, "#[pack");

        let path = ctx
            .sources
            .get(target_source_id)
            .unwrap()
            .file
            .name
            .as_real()
            .unwrap();
        let parts = emitter.parts(fn_names);
        let last = parts.len() - 1;
        for (position, part) in parts.into_iter().enumerate() {
            // Code that calls a hand-written function is attributed to the annotation naming it,
            // and the rest to the annotation that caused the factory to be derived.
            let trigger = match part.fuzz_field {
                Some(index) => {
                    let field = ctx.hir.variable(struct_def.fields[index]);
                    trigger_location(ctx, field.source, field.span, "#[fuzz")
                }
                None => struct_trigger.clone(),
            };
            let mut text = part.text;
            if position == 0 {
                text.insert_str(0, "\n\n");
            }
            if position == last {
                text.push('\n');
            }
            if let Some(entry) = data.entry(path, &text) {
                entry
                    .with("fuzz", trigger)
                    .insert(insertion_offset)
                    .map_err(foundry_compilers::error::SolcError::msg)?;
            }
        }
        emitted.push(id);
    }
    Ok(emitted)
}

/// The candidates that can get a factory: those whose calls all go to candidates that can.
fn buildable_types(candidates: &[Candidate<'_, '_>]) -> HashSet<StructId> {
    // Start from nothing and keep adding the structs whose calls all go to structs already added,
    // until nothing changes. A struct that contains itself is therefore never added.
    let mut buildable = HashSet::new();
    loop {
        let before = buildable.len();
        for (id, _, emitter) in candidates {
            let ready = emitter.recursive_calls().all(|call| match call {
                Call::Generated(dep) => buildable.contains(&dep),
                Call::Custom => true,
            });
            if ready {
                buildable.insert(*id);
            }
        }
        if buildable.len() == before {
            break;
        }
    }
    buildable
}

#[cfg(test)]
mod tests {
    use std::sync::Mutex;

    use reforge::PreprocessingData;
    use solar::sema::Gcx;

    use crate::common::trigger_location;
    use crate::orchestrator::derive_all;

    /// The `(line, column)` that [`trigger_location`] reported for the item each test looks at,
    /// as `(label, location)`. A rule is a plain function pointer, so the only way to get them
    /// out of one is a static.
    static LOCATIONS: Mutex<Vec<Located>> = Mutex::new(Vec::new());

    /// An item's label and the `(line, column)` of its trigger, if one was found.
    type Located = (&'static str, Option<(usize, usize)>);

    /// Runs the rules, so that earlier insertions have been made to the files, then locates the
    /// annotations of two items that sit after them.
    fn derive_and_locate(
        ctx: &Gcx,
        data: &mut PreprocessingData<'_>,
    ) -> foundry_compilers::error::Result<()> {
        derive_all(ctx, data)?;
        let mut locations = LOCATIONS.lock().unwrap();
        for id in ctx.hir.strukt_ids() {
            let struct_def = ctx.hir.strukt(id);
            let (label, source, span, annotation) = match struct_def.name.as_str() {
                "HoldsOpaque" => ("struct", struct_def.source, struct_def.span, "#[pack"),
                "WithCustom" => {
                    let field = ctx.hir.variable(struct_def.fields[1]);
                    ("field", field.source, field.span, "#[fuzz")
                }
                _ => continue,
            };
            let location = trigger_location(ctx, source, span, annotation)
                .map(|location| (location.line, location.col));
            locations.push((label, location));
        }
        Ok(())
    }

    /// The 1-based `(line, column)` of the first `pattern` found on or after line `from` of
    /// `source`, counting in the original text.
    fn find(source: &str, from: usize, pattern: &str) -> (usize, usize) {
        source
            .lines()
            .enumerate()
            .skip(from.saturating_sub(1))
            .find_map(|(index, line)| line.find(pattern).map(|col| (index + 1, col + 1)))
            .unwrap_or_else(|| panic!("`{pattern}` not found in the fixture"))
    }

    /// A trigger is located in the file as written, however much earlier macros have inserted
    /// into it: the item's offset is in the original text.
    #[test]
    fn locates_triggers_in_the_original_source() {
        let mismatched = "testing/fuzz/mismatched/locations";
        let _ = std::fs::remove_dir_all(mismatched);
        std::fs::create_dir_all(mismatched).expect("Failed to create mismatched dir");
        LOCATIONS.lock().unwrap().clear();
        reforge::testing::MacroTest::new()
            .source("testing/fuzz/source")
            .expected("testing/fuzz/expected")
            .mismatches(mismatched)
            .run(&[derive_and_locate])
            .expect("Test suite failed");

        let source = std::fs::read_to_string("testing/fuzz/source/Factories.sol").unwrap();
        let (struct_line, _) = find(&source, 1, "struct HoldsOpaque {");
        let pack = source
            .lines()
            .take(struct_line)
            .enumerate()
            .filter(|(_, line)| line.contains("#[pack"))
            .last()
            .map(|(index, line)| (index + 1, line.find("#[pack").unwrap() + 1))
            .expect("the struct has a pack annotation");
        let (with_custom, _) = find(&source, 1, "struct WithCustom {");
        let field = find(&source, with_custom, "#[fuzz(method=\"fuzzReceipts\")]");

        let mut locations = LOCATIONS.lock().unwrap().clone();
        locations.sort();
        assert_eq!(
            locations,
            vec![("field", Some(field)), ("struct", Some(pack))]
        );
    }

    #[test]
    fn matches_fixtures() {
        let mismatched = "testing/fuzz/mismatched/factories";
        let _ = std::fs::remove_dir_all(mismatched);
        std::fs::create_dir_all(mismatched).expect("Failed to create mismatched dir");
        reforge::testing::MacroTest::new()
            .source("testing/fuzz/source")
            .expected("testing/fuzz/expected")
            .mismatches(mismatched)
            .run(&[derive_all])
            .expect("Test suite failed");
    }
}
