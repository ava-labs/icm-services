//! This module contains to solidity templates for the packing methods.

use eyre::eyre;
use solar::ast::ElementaryType;
use solar::sema::Gcx;
use solar::sema::hir::{Enum, Struct, TypeKind};

use crate::common::{ASSERT_MESSAGE, CaptureType, LengthSpec, LengthType, custom_type_name};
use crate::pack::hooks::PackArgs;

/// Returns the expression that packs the elementary value `var`. Dynamically sized values are
/// prefixed with their length unless `length` is a constant, in which case only the payload is
/// written: the caller has already checked the length with [`length_check`].
pub fn pack_elementary(var: &str, ty: ElementaryType, length: &LengthSpec) -> String {
    let Some(len_expr) = dynamic_length(var, ty) else {
        return format!("abi.encodePacked({var})");
    };
    match length {
        LengthSpec::Constant(_) => format!("abi.encodePacked({var})"),
        LengthSpec::Type(length_type) => {
            format!(
                "abi.encodePacked({}, {var})",
                length_cast(&len_expr, *length_type)
            )
        }
    }
}

/// Returns the expression giving the byte length of `var`, or `None` if `ty` has a fixed size.
fn dynamic_length(var: &str, ty: ElementaryType) -> Option<String> {
    match ty {
        ElementaryType::Bytes => Some(format!("{var}.length")),
        ElementaryType::String => Some(format!("bytes({var}).length")),
        _ => None,
    }
}

/// Wraps a length expression in a cast to the specified type.
/// The default `uint256` type is a no-op cast so it is omitted.
fn length_cast(len_expr: &str, length_type: LengthType) -> String {
    match length_type {
        LengthType::Uint(32) => len_expr.to_string(),
        // Solidity forbids converting `uint256` straight to a narrower signed type, so go
        // through `int256` first.
        LengthType::Int(_) => format!("{}(int256({len_expr}))", length_type.name()),
        lt => format!("{}({len_expr})", lt.name()),
    }
}

/// Emits a `require` asserting that `len_expr` equals the constant `expr`. A value that does not
/// have the agreed fixed length must fail here: without a prefix on the wire, the receiver would
/// otherwise decode every later field out of alignment. The constant is parenthesized so that an
/// expression binding looser than `==` (a ternary, say) is compared as a unit, just as the unpack
/// side evaluates it.
fn length_guard(fn_name: &str, field_name: &str, len_expr: &str, expr: &str) -> String {
    format!("\nrequire({len_expr} == ({expr}), \"{fn_name}: invalid {field_name} length\");")
}

/// Emits a `require` asserting that `len_expr` fits in the prefix type `length_type`, so that
/// the cast in [`length_cast`] does not truncate it or wrap it to a negative value. Only the
/// default `uint256` prefix needs no check. An `intN` prefix, including `int256`, must stay within
/// the positive range of `intN`, because a larger value would wrap to a negative one.
fn length_bound_guard(
    fn_name: &str,
    field_name: &str,
    len_expr: &str,
    length_type: LengthType,
) -> String {
    if length_type == LengthType::Uint(32) {
        return String::new();
    }
    let ty = length_type.name();
    let bound = match length_type {
        LengthType::Uint(_) => format!("type({ty}).max"),
        // `type(intN).max` is signed, so it is reinterpreted as `uintN` before the comparison.
        // Solidity forbids a direct conversion from `intN` to `uint256`, but the widening from
        // `uintN` to `uint256` is implicit.
        LengthType::Int(width) => format!("uint{}(type({ty}).max)", width * 8),
    };
    format!("\nrequire({len_expr} <= {bound}, \"{fn_name}: {field_name} length exceeds {ty}\");")
}

/// The check on the length or count `len_expr` of the field `field_name`, as its `length`
/// annotation requires: an exact match for a constant, and a fit within the prefix otherwise.
fn length_check(fn_name: &str, field_name: &str, len_expr: &str, length: &LengthSpec) -> String {
    match length {
        LengthSpec::Constant(expr) => length_guard(fn_name, field_name, len_expr, expr),
        LengthSpec::Type(length_type) => {
            length_bound_guard(fn_name, field_name, len_expr, *length_type)
        }
    }
}

/// The name of the generated pack function for the item called `item_name`: the `name`
/// override if one was given, otherwise `pack{item_name}`. Shared with the orchestrator's
/// scratchpad so that the recorded name cannot drift from the emitted one.
pub fn pack_fn_name(name_override: Option<&str>, item_name: &str) -> String {
    name_override.map_or_else(|| format!("pack{item_name}"), str::to_string)
}

/// Generates a Solidity `pack` function for an enum type.
/// Enums are value types that are encoded directly via abi.encodePacked.
pub fn pack_enum(enum_def: &Enum, args: PackArgs, type_name: &str) -> eyre::Result<String> {
    if args
        .assert
        .iter()
        .any(|a| a.captured == CaptureType::Element)
    {
        eyre::bail!(
            "`each` assert on `{}` is not valid: enums are not container types",
            enum_def.name,
        );
    }
    let fn_name = pack_fn_name(args.name.as_deref(), enum_def.name.as_str());
    let vis = vis_prefix(&args.visibility);
    let assert_lines: String = args
        .assert
        .iter()
        .map(|a| {
            let expr = render_expr(&a.expr, &a.var_spans, "result");
            format!("\n{}", emit_assert(&a.comment, &expr))
        })
        .collect();
    let (open, close) = crate::solhint::solhint_guards(&["reason-string"]);
    Ok(if assert_lines.is_empty() {
        format!(
            "function {fn_name}({type_name} obj) {vis}pure returns (bytes memory) {{\n    return abi.encodePacked(obj);\n}}"
        )
    } else {
        format!(
            "function {fn_name}({type_name} obj) {vis}pure returns (bytes memory) {{\
            \n    {open}bytes memory result = abi.encodePacked(obj);{assert_lines}\
            \n    return result;{close}\
            \n}}"
        )
    })
}

pub fn pack_struct(
    ctx: &Gcx,
    struct_def: &Struct,
    args: PackArgs,
    type_name: &str,
) -> eyre::Result<String> {
    if args
        .assert
        .iter()
        .any(|a| a.captured == CaptureType::Element)
    {
        eyre::bail!(
            "`each` assert on `{}` is not valid at the type level: structs are not container types",
            struct_def.name,
        );
    }
    let fn_name = pack_fn_name(args.name.as_deref(), struct_def.name.as_str());
    // the arguments that will be passed to abi.encodePacked
    let mut encode_packed_args = Vec::new();
    // packing functions that need to be expanded recursively
    let mut recursive_packings = Vec::new();
    // the body of the packing function
    let mut body = String::new();
    // whether any `{name}_bytes` local was emitted, which trips solhint's var-name-mixedcase
    let mut has_bytes_locals = false;

    for (&field_id, field_args) in struct_def.fields.iter().zip(args.fields.iter()) {
        if field_args.ignore {
            continue;
        }
        let field = ctx.hir.variable(field_id);
        let name = field.name.unwrap().to_string();
        let accessor = format!("obj.{name}");
        let length = field_args.length.clone().unwrap_or_default();
        let arg = if let Some(method) = &field_args.method {
            let packed = format!("{method}({accessor})");
            match &length {
                // The method's output goes on the wire verbatim, so a constant length
                // constrains that output rather than the field itself.
                LengthSpec::Constant(expr) => {
                    let output = format!("{name}_bytes");
                    has_bytes_locals = true;
                    body.push_str(&format!("\nbytes memory {output} = {packed};"));
                    body.push_str(&length_guard(
                        &fn_name,
                        &name,
                        &format!("{output}.length"),
                        expr,
                    ));
                    output
                }
                LengthSpec::Type(_) => packed,
            }
        } else {
            match field.ty.kind {
                TypeKind::Elementary(ty) => {
                    if let Some(len_expr) = dynamic_length(&accessor, ty) {
                        body.push_str(&length_check(&fn_name, &name, &len_expr, &length));
                    }
                    pack_elementary(&accessor, ty, &length)
                }
                TypeKind::Array(_) => {
                    body.push_str(&length_check(
                        &fn_name,
                        &name,
                        &format!("{accessor}.length"),
                        &length,
                    ));
                    let output = format!("{name}_bytes");
                    has_bytes_locals = true;
                    // this will need to be handled recursively
                    recursive_packings.push(PackingTreeNode {
                        root: name,
                        depth: 0,
                        accessor,
                        output: output.clone(),
                        ty: &field.ty.kind,
                        length,
                    });
                    // instantiate the variable that will hold the bytes
                    body.push_str(&format!("\nbytes memory {output};"));
                    // add the bytes to the packing
                    output
                }
                TypeKind::Custom(item_id) => {
                    let type_name = custom_type_name(ctx, item_id);
                    format!("pack{type_name}({accessor})")
                }
                TypeKind::Mapping(_) => {
                    return Err(eyre!(
                        "field `{name}` of `{}` is a mapping and requires a user-provided packing method",
                        struct_def.name
                    ));
                }
                TypeKind::Function(_) => {
                    return Err(eyre!(
                        "field `{name}` of `{}` is a function type and requires a user-provided packing method",
                        struct_def.name
                    ));
                }
                TypeKind::Err(_) => unreachable!(),
            }
        };
        encode_packed_args.push(arg);
    }
    // collect the arguments for abi.encodePacked into a comma-separated list
    let encode_packed_args = encode_packed_args.join(", ");
    // recursively expand the packing methods for the composite types and add them to the body.
    // Each expansion gets its own block so that its count local goes out of scope once its loop
    // is done: under legacy codegen every function-scoped local holds a stack slot until the
    // function returns, and a struct with many array fields would otherwise hit "Stack too deep".
    for node in recursive_packings {
        let expansion = expand_packings_recursively(ctx, node)?;
        body.push_str(&format!("\n{{{expansion}\n}}"));
    }
    let vis = vis_prefix(&args.visibility);
    let mut rules: Vec<&str> = Vec::new();
    if has_bytes_locals {
        rules.push("var-name-mixedcase");
    }
    if !args.assert.is_empty() {
        rules.push("reason-string");
    }
    let (open, close) = crate::solhint::solhint_guards(&rules);
    let body_prefix = if body.is_empty() {
        String::new()
    } else {
        format!("{body}\n    ")
    };

    let assert_lines: String = args
        .assert
        .iter()
        .map(|a| {
            let expr = render_expr(&a.expr, &a.var_spans, "result");
            format!("\n{}", emit_assert(&a.comment, &expr))
        })
        .collect();
    Ok(if assert_lines.is_empty() {
        format!(
            "\nfunction {fn_name}({type_name} memory obj) {vis}pure returns (bytes memory)\
        {{\n    {open}{body_prefix}return abi.encodePacked({encode_packed_args});{close}\n}}"
        )
    } else {
        format!(
            "\nfunction {fn_name}({type_name} memory obj) {vis}pure returns (bytes memory)\
            {{\n    {open}{body_prefix}\n    bytes memory result = abi.encodePacked({encode_packed_args});{assert_lines}\n    return result;{close}\n}}"
        )
    })
}

/// A struct that tracks a recursive enumeration through a type to fully
/// expand its packing algorithm. Modelled as a node in a tree
struct PackingTreeNode<'a> {
    /// The name of the variable in the prelude that will
    /// ultimately contain the entire serialized type
    root: String,
    /// The level of recursion in the type
    depth: u8,
    /// The method to access the child of this node
    accessor: String,
    /// The variable which will store the result at this
    /// level of the tree
    output: String,
    /// The type of this node
    ty: &'a TypeKind<'a>,
    /// How this node's length/count prefix is encoded. Defaults to a `uint256` prefix.
    length: LengthSpec,
}

fn expand_packings_recursively(ctx: &Gcx, node: PackingTreeNode) -> eyre::Result<String> {
    Ok(match node.ty {
        TypeKind::Elementary(elem) => {
            format!(
                "{} = {};",
                node.output,
                pack_elementary(&node.accessor, *elem, &node.length)
            )
        }
        TypeKind::Array(arr) => {
            let loop_var = format!("i_{}", node.depth);
            // The element count is read into a local once rather than on every iteration.
            let count_var = format!("{}_{}_count", node.root, node.depth);
            let next_output = format!("{}_{}_bytes", node.root, node.depth + 1);
            let next_node = PackingTreeNode {
                root: node.root.clone(),
                depth: node.depth + 1,
                accessor: format!("{}[{loop_var}]", node.accessor),
                output: next_output.clone(),
                ty: &arr.element.kind,
                length: LengthSpec::default(),
            };
            let inner = expand_packings_recursively(ctx, next_node)?;
            let init = match &node.length {
                // No count prefix: the caller asserted the count against the constant, and the
                // output variable starts out empty.
                LengthSpec::Constant(_) => String::new(),
                LengthSpec::Type(length_type) => {
                    let count = length_cast(&count_var, *length_type);
                    format!("\n{} = abi.encodePacked({count});", node.output)
                }
            };

            format!(
                "\nuint256 {count_var} = {}.length;\
                {init}\
                \nfor (uint256 {loop_var} = 0; {loop_var} < {count_var};){{\
                \n    bytes memory {next_output};\
                \n    {inner}\
                \n    {} = abi.encodePacked({}, {next_output});\
                \n    unchecked {{ ++{loop_var};}}\
                \n}}",
                node.accessor, node.output, node.output
            )
        }
        TypeKind::Custom(item_id) => {
            let type_name = custom_type_name(ctx, *item_id);
            format!("{} = pack{type_name}({});", node.output, node.accessor)
        }
        TypeKind::Mapping(_) => {
            return Err(eyre!(
                "could not derive pack for `{}` as it contains a mapping",
                node.root
            ));
        }
        TypeKind::Function(_) => {
            return Err(eyre!(
                "could not derive pack for `{}` as it contains a function type",
                node.root
            ));
        }
        TypeKind::Err(_) => unreachable!(),
    })
}

/// Renders an expression by substituting `replacement` at every pre-computed span.
fn render_expr(expr: &str, var_spans: &[std::ops::Range<usize>], replacement: &str) -> String {
    let mut result = String::new();
    let mut pos = 0;
    for span in var_spans {
        result.push_str(&expr[pos..span.start]);
        result.push_str(replacement);
        pos = span.end;
    }
    result.push_str(&expr[pos..]);
    result
}

/// Wraps a single assert expression in an anonymous scope, optionally preceded by a
/// comment block.
fn emit_assert(comment: &str, expr: &str) -> String {
    if comment.is_empty() {
        format!("{{\nrequire({expr}, \"{ASSERT_MESSAGE}\");\n}}")
    } else {
        format!("{{\n{comment}\nrequire({expr}, \"{ASSERT_MESSAGE}\");\n}}")
    }
}

/// Returns the visibility keyword with a trailing space, or an empty string when
/// `visibility` is empty (i.e. for file-level functions that take no visibility specifier).
fn vis_prefix(visibility: &str) -> String {
    if visibility.is_empty() {
        String::new()
    } else {
        format!("{visibility} ")
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_uint256_length_is_not_checked() {
        assert_eq!(
            length_bound_guard("packFoo", "data", "data.length", LengthType::Uint(32)),
            ""
        );
        assert_eq!(
            length_bound_guard("packFoo", "data", "data.length", LengthType::Int(32)),
            "\nrequire(data.length <= uint256(type(int256).max), \"packFoo: data length exceeds int256\");"
        );
    }

    #[test]
    fn unsigned_length_is_bounded_by_its_maximum() {
        assert_eq!(
            length_bound_guard("packFoo", "data", "data.length", LengthType::Uint(1)),
            "\nrequire(data.length <= type(uint8).max, \"packFoo: data length exceeds uint8\");"
        );
        assert_eq!(
            length_bound_guard("packFoo", "items", "items.length", LengthType::Uint(4)),
            "\nrequire(items.length <= type(uint32).max, \"packFoo: items length exceeds uint32\");"
        );
    }

    #[test]
    fn signed_length_is_bounded_by_the_positive_range() {
        assert_eq!(
            length_bound_guard("packFoo", "data", "data.length", LengthType::Int(1)),
            "\nrequire(data.length <= uint8(type(int8).max), \"packFoo: data length exceeds int8\");"
        );
    }

    #[test]
    fn constant_length_is_checked_for_equality() {
        assert_eq!(
            length_check(
                "packFoo",
                "data",
                "data.length",
                &LengthSpec::Constant("32".to_string())
            ),
            "\nrequire(data.length == (32), \"packFoo: invalid data length\");"
        );
    }
}
