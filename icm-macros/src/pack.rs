//! This contains the macro definitions for deriving a pack method on Solidity
//! structs.
//!
//! The macro is triggered by decorating the type (with name DEF) with #[pack(...)] in its doc
//! comment. This will produce a function with the signature
//! `function pack{DEF}(DEF memory def) public pure returns (bytes memory)`
//!
//! For each non-primitive type appearing as a field of DEF, it is assumed to possess a pack method
//! with the above-specified signature. Furthermore, there is not a canonical way to pack mappings as
//! they cannot be iterated over. A user-defined method must always be provided for mappings and
//! functions, or it must be skipped (more on how to do this below).
//!
//! _Optional arguments_
//! This macro takes several optional arguments to modify the above behavior. This should be given
//! as a comma-separated list of key-value pairs, e.g.
//! `#[pack(contract = "MyContract", name = "serialize")]`.
//!
//! `contract`: If provided, the derived code will be placed inside the contract/library with
//! this name. This is not necessary if the type is defined in this contract already. Useful for
//! free-standing types, in which case the default behavior of the macro is to create a
//! free-standing function.
//!
//! `name`: If provided, the name of the function will be changed to this value. Useful for cases
//! when name collisions might otherwise occur.
//!
//! `visibility`: If provided, the visibility of the function will be set to this value. The default
//! is `public`.
//!
//! `assert`: Provide a closure of the form `|b| {...} -> bool` to assert some post-condition on the
//! serialized data.
//!
//! Generated function bodies are wrapped with specific `/* solhint-disable <rule> */` /
//! `/* solhint-enable <rule> */` guards for only the lint rules that actually fire.
//! Functions with no suppressible violations are emitted with no guards at all.
//!
//! _Fields_
//! As mentioned above, each non-primitive field is assumed to also possess a pack method. This is
//! assumed to be in the scope in which the macro-expanded code will be placed. To override this
//! or handle special cases, annotate the field:
//!
//! `#[pack(method = "expr")]`: Use `expr(obj.field)` to serialize the field instead of the default
//! encoder. The method must return `bytes`, which is inserted verbatim: no length prefix is added,
//! so a `length = uintN` annotation on the field is ignored.
//!
//! `#[pack(ignore)]`: Skip this field entirely. Intended for use alongside `#[unpack(default)]`.
//!
//! `#[pack(length = uintN)]`: If a field is a dynamically sized type, by default its length (or
//! element count) is encoded as a `uint256` prefix. This selects a different Solidity integer type
//! for the prefix.
//!
//! `#[pack(length = constant)]`: Omit the length prefix entirely. `constant` (any Solidity
//! expression, e.g. `32`, `BLST.SIG_LENGTH` or `type(uint16).max`) is the fixed byte length of a
//! `bytes`/`string` field or the element count of an array, and the generated function reverts if
//! the value's length differs: without a prefix the receiver could not detect the mismatch. The
//! receiver annotates the field with `#[unpack(length = constant)]`.
//!
//! `#[pack(method = "expr", length = constant)]`: As `method`, but the bytes returned by `expr`
//! must be exactly `constant` long, which the generated function checks. The receiver annotates
//! the field with `#[unpack(method = "expr", length = constant)]`.
//!
//! _Arrays_
//! Arrays are supported by the macro. The macro will walk the array's elements and call the pack
//! method for each element. The result of all these calls is then passed to encodePacked,
//! concatenating their bytes in order of their definition.
//!
//! _Mappings_
//!
//! _Algorithm_
//! For structs, the macro will walk the fields and call the pack method for each field. There is a
//! default method for primitive types: For fixed size types, encodedPacked is used. For dynamically
//! sized types, the length (as uint256) and followed by the data is passed to encodePacked. The
//! exception, as mentioned above, is mappings and functions.
//!
//! The result of all these calls is then passed to encodePacked, concatenating their bytes in order
//! of their definition.
mod hooks;
mod methods;

use reforge::{MacroOriginalLocation, OriginalOffset, PreprocessingData};
use solar::ast::Span;
use solar::sema::Gcx;
use solar::sema::hir::{ContractId, SourceId};

use crate::orchestrator::{FieldMode, GeneratedFn, PackState};
use crate::pack::hooks::PackArgs;
use crate::pack::methods::{pack_enum, pack_fn_name, pack_struct};

/// Returns the `(SourceId, offset)` at which derived code should be inserted.
/// If a target contract is specified (either via `arg_contract` or the item's own `item_contract`),
/// the offset is just before the contract's closing `}`. Otherwise it falls back to just after
/// the item's own span.
fn insertion_point(
    ctx: &Gcx,
    arg_contract: Option<ContractId>,
    item_contract: Option<ContractId>,
    item_source: SourceId,
    item_span: Span,
) -> eyre::Result<(SourceId, OriginalOffset)> {
    if let Some(contract_id) = arg_contract.or(item_contract) {
        let contract = ctx.hir.contract(contract_id);
        let source = ctx
            .sources
            .get(contract.source)
            .ok_or_else(|| eyre::eyre!("contract source not found"))?;
        Ok((
            contract.source,
            OriginalOffset::end_of_contract(&source.file, contract)?,
        ))
    } else {
        let source = ctx
            .sources
            .get(item_source)
            .ok_or_else(|| eyre::eyre!("item source not found"))?;
        Ok((
            item_source,
            OriginalOffset::from_solar_pos(&source.file, item_span.hi())?,
        ))
    }
}

/// Locates the `#[pack(...)]` annotation that triggered generation, so that compiler errors
/// raised inside the generated code can be attributed to it rather than to the expanded output.
fn trigger_location(
    ctx: &Gcx,
    data: &PreprocessingData<'_>,
    item_source: SourceId,
    item_span: Span,
) -> Option<MacroOriginalLocation> {
    let source = ctx.sources.get(item_source)?;
    let path = source.file.name.as_real()?;
    let content = data.input.get(path)?.content.as_str();
    let item_start = OriginalOffset::from_solar_pos(&source.file, item_span.lo())
        .ok()?
        .get();
    // The annotation lives in the comment block directly above the item, so search backwards
    // from the item for the nearest occurrence.
    let offset = content
        .get(..item_start.min(content.len()))?
        .rfind("#[pack")?;
    let before = &content[..offset];
    Some(MacroOriginalLocation {
        file: path.to_path_buf(),
        line: before.bytes().filter(|&b| b == b'\n').count() + 1,
        col: offset - before.rfind('\n').map_or(0, |i| i + 1) + 1,
    })
}

fn qualified_type_name(
    ctx: &Gcx,
    type_name: &str,
    item_contract: Option<ContractId>,
    target_contract: Option<ContractId>,
) -> String {
    match (item_contract, target_contract) {
        (Some(item), Some(target)) if item != target => {
            format!("{}.{}", ctx.hir.contract(item).name, type_name)
        }
        _ => type_name.to_string(),
    }
}

/// Describes the function generated from `args`, for recording in the [`PackState`].
/// `placed_in` is the contract the function is emitted into.
fn generated_fn(args: &PackArgs, item_name: &str, placed_in: Option<ContractId>) -> GeneratedFn {
    GeneratedFn {
        fn_name: pack_fn_name(args.name.as_deref(), item_name),
        contract: placed_in,
        visibility: args.visibility.clone(),
        calldata: false,
        fields: args
            .fields
            .iter()
            .map(|field| {
                if field.ignore {
                    FieldMode::Skipped
                } else if field.method.is_some() {
                    FieldMode::Method
                } else {
                    FieldMode::Auto
                }
            })
            .collect(),
    }
}

/// Generates the pack functions, recording each one in `state` as it is emitted.
pub fn derive_pack_with(
    ctx: &Gcx,
    data: &mut PreprocessingData<'_>,
    state: &mut PackState,
) -> foundry_compilers::error::Result<()> {
    for struct_def in ctx.hir.structs() {
        let Some(arg) = hooks::parse_args(ctx, struct_def.source, struct_def.span, data) else {
            continue;
        };
        let mut arg = arg.map_err(foundry_compilers::error::SolcError::msg)?;
        if arg.contract.is_none() && struct_def.contract.is_none() {
            arg.visibility = String::new();
        }

        let (target_source_id, insertion_offset) = insertion_point(
            ctx,
            arg.contract,
            struct_def.contract,
            struct_def.source,
            struct_def.span,
        )
        .map_err(foundry_compilers::error::SolcError::msg)?;
        let trigger = trigger_location(ctx, data, struct_def.source, struct_def.span);

        let type_name = qualified_type_name(
            ctx,
            struct_def.name.as_str(),
            struct_def.contract,
            arg.contract,
        );
        let generated = generated_fn(
            &arg,
            struct_def.name.as_str(),
            arg.contract.or(struct_def.contract),
        );
        let code = pack_struct(ctx, struct_def, arg, &type_name)
            .map_err(foundry_compilers::error::SolcError::msg)?;
        state.record_pack(ctx, struct_def, generated)?;

        let path = ctx
            .sources
            .get(target_source_id)
            .unwrap()
            .file
            .name
            .as_real()
            .unwrap();
        let text = format!("\n\n{code}\n");
        if let Some(entry) = data.entry(path, &text) {
            entry
                .with("pack", trigger)
                .insert(insertion_offset)
                .map_err(foundry_compilers::error::SolcError::msg)?;
        }
    }

    for enum_def in ctx.hir.enums() {
        let Some(arg) = hooks::parse_args(ctx, enum_def.source, enum_def.span, data) else {
            continue;
        };
        let mut arg = arg.map_err(foundry_compilers::error::SolcError::msg)?;
        if arg.contract.is_none() && enum_def.contract.is_none() {
            arg.visibility = String::new();
        }

        let (target_source_id, insertion_offset) = insertion_point(
            ctx,
            arg.contract,
            enum_def.contract,
            enum_def.source,
            enum_def.span,
        )
        .map_err(foundry_compilers::error::SolcError::msg)?;
        let trigger = trigger_location(ctx, data, enum_def.source, enum_def.span);

        let type_name =
            qualified_type_name(ctx, enum_def.name.as_str(), enum_def.contract, arg.contract);
        let generated = generated_fn(
            &arg,
            enum_def.name.as_str(),
            arg.contract.or(enum_def.contract),
        );
        let code = pack_enum(enum_def, arg, &type_name)
            .map_err(foundry_compilers::error::SolcError::msg)?;
        state.record_pack(ctx, enum_def, generated)?;

        let path = ctx
            .sources
            .get(target_source_id)
            .unwrap()
            .file
            .name
            .as_real()
            .unwrap();
        let text = format!("\n\n{code}\n");
        if let Some(entry) = data.entry(path, &text) {
            entry
                .with("pack", trigger)
                .insert(insertion_offset)
                .map_err(foundry_compilers::error::SolcError::msg)?;
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Runs the pack rule on its own, with a throwaway [`PackState`], so it can be tested in
    /// isolation. The registered rule is [`crate::orchestrator::derive_all`].
    fn derive_pack(
        ctx: &Gcx,
        data: &mut PreprocessingData<'_>,
    ) -> foundry_compilers::error::Result<()> {
        derive_pack_with(ctx, data, &mut PackState::default())
    }

    #[test]
    fn test_suite() {
        let mismatched = "testing/pack/mismatched";
        let _ = std::fs::remove_dir_all(mismatched);
        std::fs::create_dir_all(mismatched).expect("Failed to create mismatched dir");
        reforge::testing::test_macros(
            "testing/pack/source",
            "testing/pack/expected",
            mismatched,
            &[derive_pack],
        )
        .expect("Test suite failed");
    }

    #[test]
    fn test_errors() {
        let cases = [
            (
                "testing/pack/errors/MappingField.sol",
                "field `data` of `HasMapping` is a mapping and requires a user-provided packing method",
            ),
            (
                "testing/pack/errors/FunctionField.sol",
                "field `handler` of `HasFunction` is a function type and requires a user-provided packing method",
            ),
            (
                "testing/pack/errors/MappingInArray.sol",
                "could not derive pack for `data` as it contains a mapping",
            ),
            (
                "testing/pack/errors/FunctionInArray.sol",
                "could not derive pack for `handlers` as it contains a function type",
            ),
            (
                "testing/pack/errors/BadContract.sol",
                "contract `NonExistent` specified in #[pack(contract=...)] was not found",
            ),
            (
                "testing/pack/errors/EmptyLength.sol",
                "empty `length` for field `data` of `HasEmptyLength`",
            ),
            (
                "testing/pack/errors/MalformedAnnotation.sol",
                "unbalanced parentheses in annotation `#[pack(length = (1 + 2]`",
            ),
        ];
        for (path, expected) in cases {
            let err = reforge::testing::test_macro_err(path, derive_pack)
                .unwrap_or_else(|e| panic!("test_macro_err failed for {path}: {e}"));
            assert!(
                err.to_string().contains(expected),
                "wrong error for {path}:\n  expected to contain: {expected:?}\n  got: {:?}",
                err.to_string()
            );
        }
    }
}
