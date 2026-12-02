//! This contains the macro definitions for deriving fuzz factories on Solidity structs.
//!
//! A factory builds one valid value of a struct from a seed, for use by fuzz tests. Deriving it is
//! automatic for every struct that has both `#[pack]` and `#[unpack]`. There are two annotations,
//! and both only say what cannot be inferred.
//!
//! `#[fuzz(ignore)]` on a struct: no factory is derived for it. A struct that has a field of this
//! type then has to say how to build it, with `#[fuzz(method = ...)]` on that field.
//!
//! `#[fuzz(method = "name")]`: the field's value is built by calling the hand-written factory
//! `name` instead of generated code. This is for a type the derived factory has no way to build
//! itself, such as a struct that has no macros of its own. The function takes the stream state
//! and returns the value and the advanced state, exactly like a generated factory:
//! `function name(uint256 next) pure returns (T memory value, uint256 next)`.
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
mod hooks;

use std::collections::HashSet;

use reforge::PreprocessingData;
use solar::sema::Gcx;

use builder::{Call, Emitter, FactoryName, FactoryNames, fuzz_fn_name};

use crate::common::{insertion_point, trigger_location};
use crate::orchestrator::{MacroKey, PackState};

pub use hooks::FieldArgs;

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
) -> foundry_compilers::error::Result<()> {
    // Factories are named after the pack function of their struct, so that a `name` override on
    // `#[pack]` keeps them apart too.
    let mut fn_names = FactoryNames::new();
    for id in ctx.hir.strukt_ids() {
        let struct_def = ctx.hir.strukt(id);
        let key = MacroKey::from_span(ctx, struct_def.source, struct_def.span)
            .map_err(foundry_compilers::error::SolcError::msg)?;
        if let Some(pack) = state.get(key).and_then(|record| record.pack.as_ref()) {
            fn_names.insert(
                id,
                FactoryName {
                    name: fuzz_fn_name(&pack.fn_name),
                    placed_in: pack.contract,
                },
            );
        }
    }

    let mut candidates = Vec::new();
    for id in ctx.hir.strukt_ids() {
        let struct_def = ctx.hir.strukt(id);
        let key = MacroKey::from_span(ctx, struct_def.source, struct_def.span)
            .map_err(foundry_compilers::error::SolcError::msg)?;
        let Some(record) = state.get(key) else {
            continue;
        };
        let (Some(pack), Some(_)) = (&record.pack, &record.unpack) else {
            continue;
        };
        // An explicit opt-out is not reported: structs that contain this one have to say how to
        // build it instead, and are reported if they do not.
        if record.fuzz_ignored {
            continue;
        }
        match Emitter::new(ctx, struct_def, record, pack.contract, &fn_names) {
            Ok(emitter) => candidates.push((id, pack.contract, emitter)),
            Err(reason) => warn_skipped(struct_def.name, &reason),
        }
    }

    // Start from nothing and keep adding the structs whose calls all go to structs already added,
    // until nothing changes. A struct that contains itself is therefore never added.
    let mut buildable = HashSet::new();
    loop {
        let before = buildable.len();
        for (id, _, emitter) in &candidates {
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
        let struct_trigger =
            trigger_location(ctx, data, struct_def.source, struct_def.span, "#[pack");

        let path = ctx
            .sources
            .get(target_source_id)
            .unwrap()
            .file
            .name
            .as_real()
            .unwrap();
        let parts = emitter.parts();
        let last = parts.len() - 1;
        for (position, part) in parts.into_iter().enumerate() {
            // Code that calls a hand-written function is attributed to the annotation naming it,
            // and the rest to the annotation that caused the factory to be derived.
            let trigger = match part.fuzz_field {
                Some(index) => {
                    let field = ctx.hir.variable(struct_def.fields[index]);
                    trigger_location(ctx, data, field.source, field.span, "#[fuzz")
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
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use crate::orchestrator::derive_all;

    #[test]
    fn matches_fixtures() {
        let mismatched = "testing/fuzz/mismatched";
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
