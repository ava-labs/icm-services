//! Runs the macro rules as a single orchestrated pass.
//!
//! A reforge macro rule is a plain function pointer, so two registered rules cannot share any
//! state: each sees the same HIR of the original source and nothing about what the other
//! generated. [`derive_all`] is the one registered rule. It owns a [`PackState`], runs the
//! rules in a fixed order, and each rule records what it generated as it goes. A rule can
//! therefore read whatever the rules before it recorded, and that order is spelled out in
//! [`derive_all`] rather than implied by registration order.
//!
//! The rules are `derive_pack` and `derive_unpack`, which generate the functions, then the fuzz
//! rule, which reads the `#[fuzz(...)]` annotations into the state and generates a factory for
//! each struct that has both functions. `derive_pack` and `derive_unpack` remain callable on their
//! own, with a throwaway [`PackState`], so they can still be tested in isolation.

use std::collections::BTreeMap;

use reforge::{
    OriginalOffset, PreprocessingData,
    span_utils::{Expanded, Offset, OffsetType, Original},
};
use solar::ast::Span;
use solar::sema::Gcx;
use solar::sema::hir::{self, ContractId, SourceId};

use crate::common::LengthSpec;
use crate::fuzz::{self, derive_fuzz_tests_with, derive_fuzz_with, record_fuzz_annotations};
use crate::pack::derive_pack_with;
use crate::unpack::derive_unpack_with;

/// How one direction (pack or unpack) of the generated code treats a field.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum FieldMode {
    /// Handled by the macro's own encoding or decoding.
    Auto,
    /// Delegated to a user-provided `method`.
    Method,
    /// Not written (`pack(ignore)`) or not read (`unpack(default)`).
    Skipped,
}

/// How one direction of the generated code handles a single field.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct FieldRecord {
    pub mode: FieldMode,
    /// The field's `length` annotation, if it had one. Only meaningful for dynamically sized
    /// fields: it is what a generator has to respect for the generated function to accept a value.
    pub length: Option<LengthSpec>,
}

/// What a rule generated for one item: enough to emit a correct call to the function and to
/// tell how strictly it can be tested.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct GeneratedFn {
    /// The resolved function name, after any `name` override.
    pub fn_name: String,
    /// The contract or library the function was placed in, if the annotation named one.
    pub contract: Option<ContractId>,
    /// The visibility keyword as annotated. Empty for file-level functions.
    pub visibility: String,
    /// Whether the function takes `bytes calldata data` instead of `bytes memory data`. Always
    /// `false` for pack. A caller has to know: a calldata parameter can only be passed calldata,
    /// and the memory form overwrites the buffer it is given as it reads, so a caller that still
    /// needs the original bytes must pass a copy.
    pub calldata: bool,
    /// One entry per struct field in declaration order. Empty for enums.
    pub fields: Vec<FieldRecord>,
}

/// Everything recorded about one annotated item.
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct ItemRecord {
    pub pack: Option<GeneratedFn>,
    pub unpack: Option<GeneratedFn>,
    /// The `#[fuzz(...)]` annotation of each struct field in declaration order. Empty when no
    /// field has one, and for enums.
    pub fuzz: Vec<fuzz::FieldArgs>,
    /// Whether the struct is annotated `#[fuzz(ignore)]`.
    pub fuzz_ignored: bool,
}

impl ItemRecord {
    /// The `length` annotation that constrains the value of the field at `index`. The generated
    /// `pack` is the one that enforces it, so its annotation wins and unpack's is the fallback.
    ///
    /// A direction that hands the field to a `method` does not count: there the annotation
    /// constrains the bytes the method reads or writes, which need not be the field's length.
    pub fn field_length(&self, index: usize) -> Option<&LengthSpec> {
        [&self.pack, &self.unpack]
            .into_iter()
            .flatten()
            .filter_map(|generated| generated.fields.get(index))
            .filter(|field| field.mode == FieldMode::Auto)
            .find_map(|field| field.length.as_ref())
    }

    /// Whether a `method` handles the field at `index` in some direction under a constant
    /// `length`. The generated code checks the method's bytes against that length, and the
    /// factory has no way to know what value produces bytes of it.
    pub fn method_with_constant_length(&self, index: usize) -> bool {
        [&self.pack, &self.unpack]
            .into_iter()
            .flatten()
            .filter_map(|generated| generated.fields.get(index))
            .filter(|field| field.mode == FieldMode::Method)
            .any(|field| matches!(field.length, Some(LengthSpec::Constant(_))))
    }

    /// Whether the field at `index` is skipped in some recorded direction, `pack(ignore)` or
    /// `unpack(default)`. Its value then does not survive a round trip.
    pub fn skipped_in_any_direction(&self, index: usize) -> bool {
        [&self.pack, &self.unpack]
            .into_iter()
            .flatten()
            .any(|generated| {
                generated
                    .fields
                    .get(index)
                    .is_some_and(|field| field.mode == FieldMode::Skipped)
            })
    }

    /// Whether the field at `index` is skipped in every recorded direction: it is neither
    /// written by `pack` nor read by `unpack`, so its value never reaches the wire.
    pub fn skipped(&self, index: usize) -> bool {
        [&self.pack, &self.unpack]
            .into_iter()
            .flatten()
            .all(|generated| {
                generated
                    .fields
                    .get(index)
                    .is_some_and(|field| field.mode == FieldMode::Skipped)
            })
    }

    /// The hand-written factory the field at `index` is annotated with, if any.
    pub fn fuzz_method(&self, index: usize) -> Option<&str> {
        self.fuzz.get(index)?.method.as_deref()
    }
}

/// An annotated HIR item: where it is defined, which is all [`PackState`] needs to record it.
pub trait HirItem {
    fn source(&self) -> SourceId;
    fn span(&self) -> Span;
}

impl HirItem for hir::Struct<'_> {
    fn source(&self) -> SourceId {
        self.source
    }

    fn span(&self) -> Span {
        self.span
    }
}

impl HirItem for hir::Enum<'_> {
    fn source(&self) -> SourceId {
        self.source
    }

    fn span(&self) -> Span {
        self.span
    }
}

/// Identifies an item by the file it is in and the offset where it starts.
///
/// An offset is relative to the start of its file, so the [`SourceId`] is what makes a key
/// unique across files.
///
/// `T` says which text the offset points into: [`Original`] is the source as written, which is
/// what the HIR spans refer to, and [`Expanded`] is the source after the rules' edits.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash)]
pub struct MacroKey<T: OffsetType> {
    source: SourceId,
    offset: Offset<T>,
}

impl MacroKey<Original> {
    /// The key of the item whose span is `span`, in the file `source`.
    pub fn from_span(ctx: &Gcx, source: SourceId, span: Span) -> eyre::Result<Self> {
        let file = &ctx
            .sources
            .get(source)
            .ok_or_else(|| eyre::eyre!("no source for {source:?}"))?
            .file;
        Ok(Self {
            source,
            offset: OriginalOffset::from_solar_pos(file, span.lo())?,
        })
    }

    /// The same item's key once the edits recorded in `data` so far are accounted for.
    // Only the tests point into the expanded text so far.
    #[cfg_attr(not(test), allow(dead_code))]
    pub fn expand(
        self,
        ctx: &Gcx,
        data: &PreprocessingData<'_>,
    ) -> eyre::Result<MacroKey<Expanded>> {
        let path = ctx
            .sources
            .get(self.source)
            .and_then(|source| source.file.name.as_real())
            .ok_or_else(|| eyre::eyre!("no real path for {:?}", self.source))?;
        Ok(MacroKey {
            source: self.source,
            offset: data.adjusted_offset(path, self.offset)?,
        })
    }
}

/// State that the rules write to as they run, keyed by where the annotated item starts.
///
/// Rules fill a `PackState<Original>`, since the HIR they read from describes the original
/// source. [`PackState::into_expanded`] turns it into a `PackState<Expanded>` once every rule
/// has run, which is the form for anything that needs to point into the expanded text.
#[derive(Debug)]
pub struct PackState<T: OffsetType = Original> {
    items: BTreeMap<MacroKey<T>, ItemRecord>,
}

impl<T: OffsetType> Default for PackState<T> {
    fn default() -> Self {
        Self {
            items: BTreeMap::new(),
        }
    }
}

impl PackState<Original> {
    pub fn record_pack(
        &mut self,
        ctx: &Gcx,
        item: &impl HirItem,
        generated: GeneratedFn,
    ) -> foundry_compilers::error::Result<()> {
        self.entry(ctx, item)?.pack = Some(generated);
        Ok(())
    }

    pub fn record_unpack(
        &mut self,
        ctx: &Gcx,
        item: &impl HirItem,
        generated: GeneratedFn,
    ) -> foundry_compilers::error::Result<()> {
        self.entry(ctx, item)?.unpack = Some(generated);
        Ok(())
    }

    pub fn record_fuzz(
        &mut self,
        ctx: &Gcx,
        item: &impl HirItem,
        ignored: bool,
        fields: Vec<fuzz::FieldArgs>,
    ) -> foundry_compilers::error::Result<()> {
        let record = self.entry(ctx, item)?;
        record.fuzz_ignored = ignored;
        record.fuzz = fields;
        Ok(())
    }

    fn entry(
        &mut self,
        ctx: &Gcx,
        item: &impl HirItem,
    ) -> foundry_compilers::error::Result<&mut ItemRecord> {
        let key = MacroKey::from_span(ctx, item.source(), item.span())
            .map_err(foundry_compilers::error::SolcError::msg)?;
        Ok(self.items.entry(key).or_default())
    }

    /// Re-keys every record to the expanded text, using the edits recorded in `data`. Call it
    /// after the last rule has run: later edits would shift the offsets again.
    ///
    /// Errors if a source has no real path, or if two items end up with the same expanded key.
    /// The rules only insert text, which keeps distinct offsets distinct.
    // Only the tests point into the expanded text so far.
    #[cfg_attr(not(test), allow(dead_code))]
    pub fn into_expanded(
        self,
        ctx: &Gcx,
        data: &PreprocessingData<'_>,
    ) -> eyre::Result<PackState<Expanded>> {
        let mut items = BTreeMap::new();
        for (key, record) in self.items {
            let expanded = key.expand(ctx, data)?;
            eyre::ensure!(
                items.insert(expanded, record).is_none(),
                "two items map to the same expanded offset: {expanded:?}"
            );
        }
        Ok(PackState { items })
    }
}

impl<T: OffsetType + Ord> PackState<T> {
    /// What the rules that have run so far recorded for the item at `key`, if anything.
    pub fn get(&self, key: MacroKey<T>) -> Option<&ItemRecord> {
        self.items.get(&key)
    }
}

/// Runs every rule, in the order below, and a rule may read what the ones above it recorded.
/// Returns what they recorded, keyed to the original source. A caller that needs to point into the
/// expanded text converts it with [`PackState::into_expanded`].
fn run_rules(
    ctx: &Gcx,
    data: &mut PreprocessingData<'_>,
) -> foundry_compilers::error::Result<PackState> {
    let mut state = PackState::default();
    derive_pack_with(ctx, data, &mut state)?;
    derive_unpack_with(ctx, data, &mut state)?;
    record_fuzz_annotations(ctx, data, &mut state)?;
    let emitted = derive_fuzz_with(ctx, data, &state)?;
    derive_fuzz_tests_with(ctx, data, &state, &emitted)?;
    Ok(state)
}

/// The single registered macro rule.
pub fn derive_all(
    ctx: &Gcx,
    data: &mut PreprocessingData<'_>,
) -> foundry_compilers::error::Result<()> {
    run_rules(ctx, data).map(drop)
}

#[cfg(test)]
mod tests {
    use std::sync::Mutex;

    use super::*;

    /// Runs the rules like [`derive_all`], then captures a description of what was recorded for
    /// each annotated item. A rule is a plain function pointer, so the only way to get the state
    /// out of one is a static.
    fn derive_and_capture(
        ctx: &Gcx,
        data: &mut PreprocessingData<'_>,
    ) -> foundry_compilers::error::Result<()> {
        let state = run_rules(ctx, data)?
            .into_expanded(ctx, data)
            .map_err(foundry_compilers::error::SolcError::msg)?;

        let describe = |direction: &str, generated: &Option<GeneratedFn>| {
            generated.as_ref().map(|g| {
                let contract = g
                    .contract
                    .map_or("-".to_string(), |id| ctx.hir.contract(id).name.to_string());
                let fields = g
                    .fields
                    .iter()
                    .map(|f| match &f.length {
                        Some(length) => format!("{:?}({length:?})", f.mode),
                        None => format!("{:?}", f.mode),
                    })
                    .collect::<Vec<_>>()
                    .join(", ");
                format!(
                    "{direction} {} in {contract} [{}] calldata={} [{fields}]",
                    g.fn_name, g.visibility, g.calldata
                )
            })
        };
        let mut captured = Vec::new();
        let items = ctx
            .hir
            .enums()
            .map(|e| (e.name.to_string(), e.source, e.span))
            .chain(
                ctx.hir
                    .structs()
                    .map(|s| (s.name.to_string(), s.source, s.span)),
            );
        for (name, source, span) in items {
            let key = MacroKey::from_span(ctx, source, span)
                .and_then(|key| key.expand(ctx, data))
                .map_err(foundry_compilers::error::SolcError::msg)?;
            if let Some(record) = state.get(key) {
                let fuzz: Vec<_> = record.fuzz.iter().map(|f| f.method.as_deref()).collect();
                captured.push(format!(
                    "{name}: {} | {} | fuzz {fuzz:?}",
                    describe("pack", &record.pack).unwrap_or_default(),
                    describe("unpack", &record.unpack).unwrap_or_default(),
                ));
            }
        }
        *CAPTURED.lock().unwrap() = captured;
        Ok(())
    }

    /// What the last [`derive_and_capture`] run recorded. Only `records_generated_functions`
    /// uses it, so tests running in parallel do not interfere.
    static CAPTURED: Mutex<Vec<String>> = Mutex::new(Vec::new());

    /// With only one kind of annotation present, the orchestrator must emit exactly what the
    /// individual rule did.
    #[test]
    fn matches_pack_fixtures() {
        let mismatched = "testing/orchestrator/mismatched/pack";
        let _ = std::fs::remove_dir_all(mismatched);
        std::fs::create_dir_all(mismatched).expect("Failed to create mismatched dir");
        reforge::testing::MacroTest::new()
            .source("testing/pack/source")
            .expected("testing/pack/expected")
            .mismatches(mismatched)
            .run(&[derive_all])
            .expect("derive_all differs from derive_pack on the pack fixtures");
    }

    #[test]
    fn matches_unpack_fixtures() {
        let mismatched = "testing/orchestrator/mismatched/unpack";
        let _ = std::fs::remove_dir_all(mismatched);
        std::fs::create_dir_all(mismatched).expect("Failed to create mismatched dir");
        reforge::testing::MacroTest::new()
            .source("testing/unpack/source")
            .expected("testing/unpack/expected")
            .mismatches(mismatched)
            .run(&[derive_all])
            .expect("derive_all differs from derive_unpack on the unpack fixtures");
    }

    /// Items carrying both `#[pack]` and `#[unpack]` get both functions generated in one pass.
    #[test]
    fn generates_both_directions() {
        let mismatched = "testing/orchestrator/mismatched/both";
        let _ = std::fs::remove_dir_all(mismatched);
        std::fs::create_dir_all(mismatched).expect("Failed to create mismatched dir");
        reforge::testing::MacroTest::new()
            .source("testing/orchestrator/source")
            .expected("testing/orchestrator/expected")
            .mismatches(mismatched)
            .run(&[derive_all])
            .expect("derive_all output does not match testing/orchestrator/expected");
    }

    /// The state records the resolved name, placement and per-field handling of each function.
    #[test]
    fn records_generated_functions() {
        let mismatched = "testing/orchestrator/mismatched/state";
        let _ = std::fs::remove_dir_all(mismatched);
        std::fs::create_dir_all(mismatched).expect("Failed to create mismatched dir");
        CAPTURED.lock().unwrap().clear();
        reforge::testing::MacroTest::new()
            .source("testing/orchestrator/source")
            .expected("testing/orchestrator/expected")
            .mismatches(mismatched)
            .run(&[derive_and_capture])
            .expect("derive_and_capture output does not match testing/orchestrator/expected");

        let captured = CAPTURED.lock().unwrap().clone();
        assert_eq!(
            captured,
            vec![
                "Kind: pack packKind in Messages [public] calldata=false [] \
                 | unpack unpackKind in Messages [public] calldata=false [] \
                 | fuzz []",
                "Header: pack encodeHeader in Messages [internal] calldata=false \
                 [Auto, Auto, Skipped, Method, Auto(Type(Uint(1)))] \
                 | unpack decodeHeader in Messages [internal] calldata=true \
                 [Auto, Auto, Skipped, Method, Auto(Type(Uint(1)))] \
                 | fuzz [None, None, None, Some(\"fuzzTag\"), None]",
            ]
        );
    }
}
