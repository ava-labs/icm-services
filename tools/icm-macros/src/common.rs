mod closure;
mod comment;

pub(crate) use closure::parse_closure;
pub use closure::{AssertDef, CaptureType};
pub(crate) use comment::{annotation_text, split_args};

use reforge::{MacroOriginalLocation, OriginalOffset};
use solar::ast::{ElementaryType, Span};

/// The revert reason of a generated assertion that fails. The generated fuzz tests compare a
/// revert against it, to tell a value that `pack` or `unpack` rejects by design, which they skip,
/// from a revert that is a bug, which they report. Nothing else may use it.
pub const ASSERT_MESSAGE: &str = "icm-macros: assertion failed";

use solar::sema::Gcx;
use solar::sema::hir::{ContractId, ItemId, SourceId};

/// Marker trait for the validation state of field args.
pub trait ValidationState {
    /// The type used to represent a length annotation in this state.
    type Length: Clone + std::fmt::Debug + PartialEq;
}

/// State marker: field args have not yet been validated against the HIR.
#[derive(Debug, Clone, PartialEq, Default)]
pub struct Unvalidated;

impl ValidationState for Unvalidated {
    type Length = String;
}

/// State marker: field args have been validated; `length` holds a [`LengthSpec`].
#[derive(Debug, Clone, PartialEq)]
pub struct Validated;

impl ValidationState for Validated {
    type Length = LengthSpec;
}

/// Represents a Solidity integer type used as a length/count prefix.
/// The default is `Uint(32)`, corresponding to the implicit `uint256` encoding.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum LengthType {
    /// An unsigned integer type (e.g. `uint32`), with the byte width as the inner value.
    Uint(usize),
    /// A signed integer type (e.g. `int32`), with the byte width as the inner value.
    Int(usize),
}

impl Default for LengthType {
    fn default() -> Self {
        Self::Uint(32) // uint256
    }
}

impl LengthType {
    /// Returns the byte width of this type (e.g. 4 for `uint32` / `int32`).
    pub fn byte_width(self) -> usize {
        match self {
            Self::Uint(w) | Self::Int(w) => w,
        }
    }

    /// Returns the canonical Solidity type name for this type (e.g. `"uint32"`, `"int64"`).
    pub fn name(self) -> String {
        match self {
            Self::Uint(w) => format!("uint{}", w * 8),
            Self::Int(w) => format!("int{}", w * 8),
        }
    }

    /// Parses and validates a Solidity integer type string (e.g. `"uint32"`, `"int64"`).
    /// Bare `uint` and `int` (without a suffix) are treated as aliases for `uint256`/`int256`.
    /// Returns an error if the string is not a valid Solidity integer type.
    /// Use [`eyre::WrapErr`] at the call site to attach field/struct context to the error.
    pub fn validate(ty: &str) -> eyre::Result<Self> {
        let parse_bits = |prefix: &str, ctor: fn(usize) -> Self| -> Option<eyre::Result<Self>> {
            let rest = ty.strip_prefix(prefix)?;
            let bits: u16 = if rest.is_empty() {
                256
            } else {
                rest.parse().ok().filter(|&n: &u16| {
                    (8..=256).contains(&n) && n % 8 == 0 && n.to_string() == rest
                })?
            };
            Some(Ok(ctor(bits as usize / 8)))
        };

        parse_bits("uint", Self::Uint)
            .or_else(|| parse_bits("int", Self::Int))
            .unwrap_or_else(|| Err(eyre::eyre!("`{ty}` is not a valid Solidity integer type")))
    }
}

/// How the length/count of a dynamically sized field is encoded on the wire.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum LengthSpec {
    /// The payload is prefixed with its length/count, encoded as this Solidity integer type.
    Type(LengthType),
    /// No prefix: the length/count is this compile-time Solidity expression (e.g. `32` or
    /// `BLST.SIG_LENGTH`). The pack side asserts that the value has exactly this length and the
    /// unpack side reads exactly this much, so both sides must agree on the constant.
    Constant(String),
}

impl Default for LengthSpec {
    /// The default is a `uint256` prefix.
    fn default() -> Self {
        Self::Type(LengthType::default())
    }
}

impl LengthSpec {
    /// Resolves the raw `length` value of a field annotation. A value naming a Solidity integer
    /// type selects a prefix of that type; any other non-empty value is taken as a constant
    /// length expression, which only `solc` can check.
    pub fn validate(value: String, field_name: &str, struct_name: &str) -> eyre::Result<Self> {
        if value.is_empty() {
            eyre::bail!(
                "empty `length` for field `{field_name}` of `{struct_name}`: expected a Solidity \
                 integer type or a constant length expression"
            );
        }
        if let Ok(ty) = LengthType::validate(&value) {
            return Ok(Self::Type(ty));
        }
        Ok(Self::Constant(value))
    }
}

/// Returns the `(SourceId, offset)` at which derived code should be inserted.
/// If a target contract is specified (either via `arg_contract` or the item's own `item_contract`),
/// the offset is just before the contract's closing `}`. Otherwise it falls back to just after
/// the item's own span.
pub(crate) fn insertion_point(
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

/// Locates the annotation that triggered generation, so that compiler errors raised inside the
/// generated code can be attributed to it rather than to the expanded output. `annotation` is
/// the text that opens it, such as `#[pack`.
///
/// The search and the line count use the file as it was before any macro ran, since the item's
/// offset is in those terms. The text being expanded has had earlier insertions made to it.
pub(crate) fn trigger_location(
    ctx: &Gcx,
    item_source: SourceId,
    item_span: Span,
    annotation: &str,
) -> Option<MacroOriginalLocation> {
    let source = ctx.sources.get(item_source)?;
    let path = source.file.name.as_real()?;
    let content = source.file.src.as_str();
    let item_start = OriginalOffset::from_solar_pos(&source.file, item_span.lo())
        .ok()?
        .get();
    // The annotation lives in the comment block directly above the item, so search backwards
    // from the item for the nearest occurrence.
    let offset = content
        .get(..item_start.min(content.len()))?
        .rfind(annotation)?;
    let before = &content[..offset];
    Some(MacroOriginalLocation {
        file: path.to_path_buf(),
        line: before.bytes().filter(|&b| b == b'\n').count() + 1,
        col: offset - before.rfind('\n').map_or(0, |i| i + 1) + 1,
    })
}

/// The name to use for `type_name` from inside `target_contract`: qualified with the item's own
/// contract when the two differ. A `target_contract` of `None` means no `contract=` override, so
/// the code goes beside the item and nothing is qualified.
pub(crate) fn qualified_type_name(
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

/// The name to use for `type_name` from code emitted into `placed_in`, where `None` is file
/// level: qualified with the item's own contract unless that is `placed_in`. An item declared at
/// file level needs no qualifying anywhere.
pub(crate) fn qualified_type_name_at(
    ctx: &Gcx,
    type_name: &str,
    item_contract: Option<ContractId>,
    placed_in: Option<ContractId>,
) -> String {
    match item_contract {
        Some(item) if Some(item) != placed_in => {
            format!("{}.{}", ctx.hir.contract(item).name, type_name)
        }
        _ => type_name.to_string(),
    }
}

/// Returns the Solidity type name for an elementary type.
pub(crate) fn elementary_type_name(ty: ElementaryType) -> String {
    match ty {
        ElementaryType::Bool => "bool".to_string(),
        ElementaryType::Address(false) => "address".to_string(),
        ElementaryType::Address(true) => "address payable".to_string(),
        ElementaryType::UInt(s) => format!("uint{}", s.bits()),
        ElementaryType::Int(s) => format!("int{}", s.bits()),
        ElementaryType::FixedBytes(s) => format!("bytes{}", s.bytes()),
        ElementaryType::Bytes => "bytes".to_string(),
        ElementaryType::String => "string".to_string(),
        ElementaryType::Fixed(s, f) => format!("fixed{}x{}", s.bytes(), f.get()),
        ElementaryType::UFixed(s, f) => format!("ufixed{}x{}", s.bytes(), f.get()),
    }
}

/// The bare name of the struct, enum or user-defined value type behind `item_id`.
pub(crate) fn custom_type_name(ctx: &Gcx, item_id: ItemId) -> String {
    match item_id {
        ItemId::Struct(id) => ctx.hir.strukt(id).name.to_string(),
        ItemId::Enum(id) => ctx.hir.enumm(id).name.to_string(),
        ItemId::Udvt(id) => ctx.hir.udvt(id).name.to_string(),
        _ => unreachable!("unexpected ItemId in custom type position"),
    }
}

#[cfg(test)]
pub mod tests {
    use super::*;

    /// Convenience constructor: builds an `AssertDef` with `var_spans` derived from
    /// parsing `closure_src` through the visitor, so tests don't hardcode byte offsets.
    pub fn assert_def(
        captured: CaptureType,
        closure_src: &str,
        comment: &str,
        expr: &str,
    ) -> AssertDef {
        let defs = parse_closure(closure_src)
            .expect("closure present")
            .expect("closure valid");
        assert_eq!(defs.len(), 1);
        let d = defs.into_iter().next().unwrap();
        assert_eq!(d.captured, captured);
        assert_eq!(d.comment, comment);
        assert_eq!(d.expr, expr);
        d
    }

    #[test]
    fn test_validate_canonical() {
        assert_eq!(LengthType::validate("uint32").unwrap(), LengthType::Uint(4));
        assert_eq!(
            LengthType::validate("uint256").unwrap(),
            LengthType::Uint(32)
        );
        assert_eq!(LengthType::validate("uint").unwrap(), LengthType::Uint(32));
        assert_eq!(LengthType::validate("int64").unwrap(), LengthType::Int(8));
        assert_eq!(LengthType::validate("int").unwrap(), LengthType::Int(32));
    }

    #[test]
    fn test_validate_rejects_non_canonical() {
        assert!(LengthType::validate("uint032").is_err(), "leading zero");
        assert!(LengthType::validate("uint+32").is_err(), "leading plus");
        assert!(
            LengthType::validate("int032").is_err(),
            "leading zero (int)"
        );
        assert!(
            LengthType::validate("int+32").is_err(),
            "leading plus (int)"
        );
    }

    #[test]
    fn test_validate_rejects_invalid() {
        assert!(LengthType::validate("bool").is_err());
        assert!(LengthType::validate("uint0").is_err(), "zero bits");
        assert!(LengthType::validate("uint7").is_err(), "not multiple of 8");
        assert!(LengthType::validate("uint264").is_err(), "too large");
        assert!(
            LengthType::validate("uint257").is_err(),
            "not multiple of 8 and too large"
        );
    }

    #[test]
    fn test_length_spec_validate() {
        let validate = |value: &str| LengthSpec::validate(value.to_string(), "data", "Foo");
        assert_eq!(
            validate("uint32").unwrap(),
            LengthSpec::Type(LengthType::Uint(4))
        );
        assert_eq!(
            validate("32").unwrap(),
            LengthSpec::Constant("32".to_string())
        );
        assert_eq!(
            validate("BLST.SIG_LENGTH").unwrap(),
            LengthSpec::Constant("BLST.SIG_LENGTH".to_string())
        );
        assert_eq!(
            validate("type(uint16).max").unwrap(),
            LengthSpec::Constant("type(uint16).max".to_string())
        );
        let err = validate("").unwrap_err().to_string();
        assert!(
            err.contains("empty `length` for field `data` of `Foo`"),
            "{err}"
        );
    }
}
