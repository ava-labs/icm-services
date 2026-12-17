//! This module contains the Solidity templates for the unpacking methods.
//!
//! **Convention**: all generated unpacking functions receive their input buffer as a parameter
//! named `data` (`bytes calldata data` or `bytes memory data`). Generated code assumes this
//! name unconditionally — callers must not rename it.

use solar::ast::{ElementaryType, StateMutability};
use solar::sema::Gcx;
use solar::sema::hir::{ContractId, Enum, ExprKind, ItemId, Struct, TypeKind};

use crate::common::{
    ASSERT_MESSAGE, AssertDef, CaptureType, LengthSpec, LengthType, custom_type_name,
    elementary_type_name, qualified_type_name_at,
};
use crate::unpack::hooks::UnpackArgs;

/// Generates the code to unpack an elementary Solidity type from the front of `data`.
/// The result is stored in a freshly declared local named `output`.
///
/// The `calldata` flag selects whether `data` is `bytes calldata` or `bytes memory`.
///
/// Only the bytes consumed by this type are removed from `data`; the rest remains available
/// for subsequent unpacking calls.
///
/// `fn_name` is the generated function's name, used only to label its revert messages.
pub fn unpack_elementary(
    fn_name: &str,
    output: &str,
    ty: ElementaryType,
    calldata: bool,
    length: &LengthSpec,
) -> String {
    let output = sanitize_local(output);
    match ty {
        ElementaryType::Bytes | ElementaryType::String => {
            let type_name = elementary_type_name(ty);
            match length {
                LengthSpec::Constant(expr) => {
                    // No length prefix in the stream; the length is a known constant expression.
                    // It is evaluated into a local first: inline assembly can only reference
                    // literal constants directly, not expressions such as `Lib.CONST`. The
                    // memory path checks that enough input remains before copying, so a short
                    // buffer reverts here just as the calldata slice does.
                    if calldata {
                        format!(
                            "\n{type_name} memory {output};\
                            \n{{\
                            \n    uint256 length = {expr};\
                            \n    {output} = {type_name}(data[0:length]);\
                            \n    data = data[length:];\
                            \n}}"
                        )
                    } else {
                        let alloc = match ty {
                            ElementaryType::Bytes => "new bytes(length)",
                            _ => "string(new bytes(length))",
                        };
                        let guard = remaining_guard(fn_name, &output);
                        format!(
                            "\n{type_name} memory {output};\
                            \n{{\
                            \n    uint256 length = {expr};\
                            \n    {guard}\
                            \n    {output} = {alloc};\
                            \n    assembly {{\
                            \n        mcopy(add({output}, 32), add(data, 32), length)\
                            \n        let _data_orig_len := mload(data)\
                            \n        data := add(data, length)\
                            \n        mstore(data, sub(_data_orig_len, length))\
                            \n    }}\
                            \n}}"
                        )
                    }
                }
                LengthSpec::Type(length_type) => {
                    let prefix_size = length_type.byte_width();
                    if calldata {
                        let read_len = read_length_calldata(*length_type);
                        let neg_guard =
                            negative_length_guard(fn_name, "length", *length_type, "\n    ");
                        format!(
                            "\n{type_name} memory {output};\
                            \n{{\
                            \n    uint256 length = {read_len};{neg_guard}\
                            \n    {output} = {type_name}(data[{prefix_size}:length + {prefix_size}]);\
                            \n    data = data[{prefix_size} + length:];\
                            \n}}"
                        )
                    } else {
                        let alloc = match ty {
                            ElementaryType::Bytes => "new bytes(data_length)".to_string(),
                            _ => "string(new bytes(data_length))".to_string(),
                        };
                        let read_len = read_length_memory(*length_type);
                        let neg_guard =
                            negative_length_guard(fn_name, "data_length", *length_type, "\n    ");
                        let payload_offset = 32 + prefix_size;
                        format!(
                            "\n{type_name} memory {output};\
                            \n{{\
                            \n    uint256 data_length;\
                            \n    assembly {{ data_length := {read_len} }}{neg_guard}\
                            \n    {output} = {alloc};\
                            \n    assembly {{\
                            \n        mcopy(add({output}, 32), add(data, {payload_offset}), data_length)\
                            \n        let _data_orig_len := mload(data)\
                            \n        data := add(data, add({prefix_size}, data_length))\
                            \n        mstore(data, sub(_data_orig_len, add({prefix_size}, data_length)))\
                            \n    }}\
                            \n}}"
                        )
                    }
                }
            }
        }
        _ => {
            let size = packed_size(ty);
            let shift = (32 - size) * 8;
            let type_name = elementary_type_name(ty);
            if calldata {
                let decode = calldata_decode("data", ty, size);
                format!(
                    "\n{type_name} {output} = {decode};\
                     \ndata = data[{size}:];"
                )
            } else {
                let read = match ty {
                    ElementaryType::Int(_) => {
                        format!("sar({shift}, mload(add(data, 32)))")
                    }
                    ElementaryType::FixedBytes(_) => {
                        format!("and(mload(add(data, 32)), shl({shift}, not(0)))")
                    }
                    _ => format!("shr({shift}, mload(add(data, 32)))"),
                };
                let slice = slice_memory(
                    "data",
                    &size.to_string(),
                    &format!("sub(mload(data), {size})"),
                );
                format!(
                    "\n{type_name} {output};\
                    \nassembly {{\
                    \n    {output} := {read}\
                    \n}}\
                    \n{slice}"
                )
            }
        }
    }
}

/// The name of the generated unpack function for the item called `item_name`: the `name`
/// override if one was given, otherwise `unpack{item_name}`. Shared with the orchestrator's
/// scratchpad so that the recorded name cannot drift from the emitted one.
pub fn unpack_fn_name(name_override: Option<&str>, item_name: &str) -> String {
    name_override.map_or_else(|| format!("unpack{item_name}"), str::to_string)
}

pub fn unpack_enum(enum_def: &Enum, args: UnpackArgs, type_name: &str) -> eyre::Result<String> {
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
    let fn_name = unpack_fn_name(args.name.as_deref(), enum_def.name.as_str());
    let input = if args.calldata {
        "bytes calldata data"
    } else {
        "bytes memory data"
    };
    let vis = vis_prefix(&args.visibility);
    let field_asserts: Vec<_> = args
        .assert
        .iter()
        .filter(|a| a.captured == CaptureType::Field)
        .collect();
    let body = if field_asserts.is_empty() {
        format!(
            "function {fn_name}({input}) {vis}pure returns (uint256, {type_name}) {{\
            \n    return (1, {type_name}(uint8(data[0])));\
            \n}}"
        )
    } else {
        let assert_lines: String = field_asserts
            .iter()
            .map(|a| {
                let expr = render_expr(&a.expr, &a.var_spans, "result");
                format!("\n{}", emit_assert(&a.comment, &expr))
            })
            .collect();
        {
            let (open, close) = crate::solhint::solhint_guards(&["reason-string"]);
            format!(
                "function {fn_name}({input}) {vis}pure returns (uint256, {type_name}) {{\
                \n    {open}{type_name} result = {type_name}(uint8(data[0]));{assert_lines}\
                \n    return (1, result);{close}\
                \n}}"
            )
        }
    };
    Ok(body)
}

pub fn unpack_struct(
    ctx: &Gcx,
    struct_def: &Struct,
    args: UnpackArgs,
    type_name: &str,
) -> eyre::Result<String> {
    let fn_name = unpack_fn_name(args.name.as_deref(), struct_def.name.as_str());
    let input = if args.calldata {
        "bytes calldata data"
    } else {
        "bytes memory data"
    };
    let (length_tracking, pre_return, bytes_read) = if args.calldata {
        (
            "uint256 _initial_length = data.length;".to_string(),
            String::new(),
            "_initial_length - data.length".to_string(),
        )
    } else {
        (
            "uint256 _initial_length;\nassembly { _initial_length := mload(data) }".to_string(),
            "uint256 _final_length;\nassembly { _final_length := mload(data) }".to_string(),
            "_initial_length - _final_length".to_string(),
        )
    };
    let target_contract = args.contract.or(struct_def.contract);
    let mut body = String::new();
    for (&field_id, field_args) in struct_def.fields.iter().zip(args.fields.iter()) {
        if field_args.default {
            continue;
        }
        let field = ctx.hir.variable(field_id);
        let field_type = get_type_name(ctx, &field.ty.kind, target_contract)?;
        let field_name = field.name.unwrap();
        let local_name = sanitize_local(field_name.as_str());
        let declaration = if field_args.memory {
            format!("{field_type} memory {local_name};")
        } else {
            format!("{field_type} {local_name};")
        };
        // Solidity has no memory mappings and a mapping member cannot be assigned, so the
        // generated local and `result.field = local;` are both invalid no matter what the
        // method returns. #[unpack(default)] is the only usable option for these fields.
        if matches!(field.ty.kind, TypeKind::Mapping(_)) {
            eyre::bail!(
                "Cannot unpack mapping field `{field_name}`: a custom method cannot work for \
                 mappings because they cannot live in memory or be assigned; use #[unpack(default)]"
            );
        }
        let deserialize_field_code = if let Some(method) = &field_args.method {
            if field_args
                .assert
                .iter()
                .any(|a| a.captured == CaptureType::Element)
            {
                eyre::bail!(
                    "`each` assert on field `{field_name}` with `method = \"{method}\"` is not \
                     supported: element-level assertions require type information that is not \
                     available after a custom method call; apply the assertion inside `{method}` \
                     instead"
                );
            }
            if let Some(LengthSpec::Constant(expr)) = &field_args.length {
                // method + constant: pass a pre-sliced buffer of exactly `expr` bytes.
                // The method returns just the value — no bytes-consumed count needed.
                // As in `unpack_elementary`, the constant is evaluated into a local so that
                // non-literal expressions can be used from inline assembly, and the memory
                // path checks that enough input remains before copying so that `method` is
                // never handed bytes from past the end of `data`.
                if args.calldata {
                    format!(
                        "\n{declaration}\
                        \n{{\
                        \n    uint256 length = {expr};\
                        \n    {local_name} = {method}(data[0:length]);\
                        \n    data = data[length:];\
                        \n}}"
                    )
                } else {
                    let guard = remaining_guard(&fn_name, &local_name);
                    format!(
                        "\n{declaration}\
                        \n{{\
                        \n    uint256 length = {expr};\
                        \n    {guard}\
                        \n    bytes memory _slice = new bytes(length);\
                        \n    assembly {{ mcopy(add(_slice, 32), add(data, 32), length) }}\
                        \n    {local_name} = {method}(_slice);\
                        \n    assembly {{\
                        \n        let _data_orig_len := mload(data)\
                        \n        data := add(data, length)\
                        \n        mstore(data, sub(_data_orig_len, length))\
                        \n    }}\
                        \n}}"
                    )
                }
            } else if args.calldata {
                format!(
                    "\n{declaration}\
                    \n{{\
                    \n    uint256 read;\
                    \n    (read, {local_name}) = {method}(data);\
                    \n    data = data[read:];\
                    \n}}"
                )
            } else {
                format!(
                    "\n{declaration}\
                    \n{{\
                    \n    uint256 _len_before;\
                    \n    assembly {{ _len_before := mload(data) }}\
                    \n    uint256 read;\
                    \n    (read, {local_name}) = {method}(data);\
                    \n    assembly {{\
                    \n        data := add(data, read)\
                    \n        mstore(data, sub(_len_before, read))\
                    \n    }}\
                    \n}}"
                )
            }
        } else {
            let node = UnpackingTreeNode {
                fn_name: &fn_name,
                depth: 0,
                output: local_name.clone(),
                ty: &field.ty.kind,
                length: field_args.length.clone().unwrap_or_default(),
                element_asserts: field_args
                    .assert
                    .iter()
                    .filter(|a| a.captured == CaptureType::Element)
                    .cloned()
                    .collect(),
            };
            inline_unpack(ctx, args.calldata, target_contract, node)?
        };
        body.push_str(&deserialize_field_code);
        body.push_str(&format!("\nresult.{field_name} = {local_name};"));
        for assert_def in field_args
            .assert
            .iter()
            .filter(|a| a.captured == CaptureType::Field)
        {
            let expr = render_expr(&assert_def.expr, &assert_def.var_spans, &local_name);
            body.push_str(&format!("\n{}", emit_assert(&assert_def.comment, &expr)));
        }
    }
    let mut epilogue = pre_return;
    for assert_def in &args.assert {
        match assert_def.captured {
            CaptureType::Field => {
                let expr = render_expr(&assert_def.expr, &assert_def.var_spans, "result");
                if !epilogue.is_empty() {
                    epilogue.push('\n');
                }
                epilogue.push_str(&emit_assert(&assert_def.comment, &expr));
            }
            CaptureType::Element => {
                eyre::bail!(
                    "`each` assert on `{}` is not valid at the type level: structs are not container types",
                    struct_def.name,
                );
            }
        }
    }
    let vis = vis_prefix(&args.visibility);
    let has_asserts = !args.assert.is_empty() || args.fields.iter().any(|fa| !fa.assert.is_empty());
    let mut rules: Vec<&str> = Vec::new();
    if !args.calldata {
        rules.push("no-inline-assembly");
    }
    rules.push("var-name-mixedcase");
    if has_asserts {
        rules.push("reason-string");
    }
    let (open, close) = crate::solhint::solhint_guards(&rules);
    Ok(format!(
        "function {fn_name}({input}) {vis}pure returns (uint256, {type_name} memory) {{\
        \n    {open}{length_tracking}\
        \n    {type_name} memory result;\
        \n    {body}\
        \n    {epilogue}\
        \n    return ({bytes_read}, result);{close}\
        \n}}"
    ))
}

/// A struct that tracks a recursive enumeration through a type to fully
/// expand its packing algorithm. Modelled as a node in a tree
struct UnpackingTreeNode<'a> {
    /// The name of the generated function, used only to label its revert messages
    fn_name: &'a str,
    /// The level of recursion in the type
    depth: u8,
    /// The variable which will store the result at this
    /// level of the tree
    output: String,
    /// The type of this node
    ty: &'a TypeKind<'a>,
    /// How this node's length/count is encoded. Defaults to a `uint256` prefix.
    length: LengthSpec,
    /// `CaptureType::Element` asserts to inject into this node's array loop body,
    /// substituting the capture variable with the per-element local. Only consulted
    /// when `ty` is an array; never propagated to the recursive element node.
    element_asserts: Vec<AssertDef>,
}

fn inline_unpack(
    ctx: &Gcx,
    calldata: bool,
    target_contract: Option<ContractId>,
    node: UnpackingTreeNode<'_>,
) -> eyre::Result<String> {
    Ok(match node.ty {
        TypeKind::Elementary(ty) => {
            let mut code =
                unpack_elementary(node.fn_name, &node.output, *ty, calldata, &node.length);
            if !node.element_asserts.is_empty() {
                code.push_str(&element_assert_loop(
                    *ty,
                    &node.output,
                    &node.element_asserts,
                )?);
            }
            code
        }
        TypeKind::Array(arr) => {
            // Only dynamic arrays are supported: the generated code reads a length prefix
            // and allocates `new T[](length)`, which cannot be assigned to a `T[N]` field.
            if arr.size.is_some() {
                let name = get_type_name(ctx, node.ty, target_contract)?;
                eyre::bail!(
                    "Cannot unpack fixed-size array types without custom methods (found `{name}`); \
                     use a dynamic array or provide #[unpack(method = \"...\")]"
                );
            }
            let type_name = get_type_name(ctx, &arr.element.kind, target_contract)?;
            let next_output = format!("{}_{}", node.output, node.depth + 1);
            let next_node = UnpackingTreeNode {
                fn_name: node.fn_name,
                depth: node.depth + 1,
                output: next_output.clone(),
                ty: &arr.element.kind,
                length: LengthSpec::default(),
                element_asserts: vec![],
            };
            let output = sanitize_local(&node.output);
            let inner = inline_unpack(ctx, calldata, target_contract, next_node)?;
            let element_assert_code: String = node
                .element_asserts
                .iter()
                .map(|a| {
                    let expr = render_expr(&a.expr, &a.var_spans, &next_output);
                    format!("\n{}", emit_assert(&a.comment, &expr))
                })
                .collect();
            let (read_length, advance_past_count) = match &node.length {
                LengthSpec::Constant(expr) => (format!("uint256 length = {expr};"), String::new()),
                LengthSpec::Type(length_type) => {
                    let prefix_size = length_type.byte_width();
                    let neg_guard =
                        negative_length_guard(node.fn_name, "length", *length_type, " ");
                    if calldata {
                        (
                            format!(
                                "uint256 length = {};{neg_guard}",
                                read_length_calldata(*length_type)
                            ),
                            format!("data = data[{prefix_size}:];"),
                        )
                    } else {
                        (
                            format!(
                                "uint256 length; assembly {{ length := {} }}{neg_guard}",
                                read_length_memory(*length_type)
                            ),
                            slice_memory(
                                "data",
                                &prefix_size.to_string(),
                                &format!("sub(mload(data), {prefix_size})"),
                            ),
                        )
                    }
                }
            };
            format!(
                "\n{type_name}[] memory {output};\
                \n{{\
                \n    {read_length}\
                \n    {advance_past_count}\
                \n    {output} = new {type_name}[](length);\
                \n    for (uint256 i = 0; i < length;){{\
                \n        {inner}\
                \n        {output}[i] = {next_output};{element_assert_code}\
                \n        unchecked {{ ++i;}}\
                \n    }}\
                \n}}"
            )
        }
        TypeKind::Custom(item_id) => {
            if !node.element_asserts.is_empty() {
                let type_name = custom_type_name(ctx, *item_id);
                eyre::bail!(
                    "`each` assert on `{}` requires a container type (array, bytes, string, or bytesN), not `{type_name}`",
                    node.output,
                );
            }
            let type_name = custom_type_name(ctx, *item_id);
            // A type owned by another contract needs both a qualified declaration and a
            // qualified call, but the generated helper's location depends on that type's
            // own #[unpack(contract=...)], which is not resolvable from here. Reject rather
            // than emit code that does not compile.
            let decl_type_name = get_type_name(ctx, node.ty, target_contract)?;
            if decl_type_name != type_name {
                eyre::bail!(
                    "Cannot unpack the cross-contract type `{decl_type_name}` without a custom \
                     method; provide #[unpack(method = \"...\")] naming the helper to call"
                );
            }
            let output = sanitize_local(&node.output);
            let is_enum = matches!(item_id, ItemId::Enum(_));
            let decl = if is_enum {
                format!("{type_name} {output};")
            } else {
                format!("{type_name} memory {output};")
            };
            if calldata {
                format!(
                    "\n{decl}\
                    \n{{\
                    \n    uint256 read;\
                    \n    (read, {output}) = unpack{type_name}(data);\
                    \n    data = data[read:];\
                    \n}}"
                )
            } else {
                format!(
                    "\n{decl}\
                    \n{{\
                    \n    uint256 _len_before;\
                    \n    assembly {{ _len_before := mload(data) }}\
                    \n    uint256 read;\
                    \n    (read, {output}) = unpack{type_name}(data);\
                    \n    assembly {{\
                    \n        data := add(data, read)\
                    \n        mstore(data, sub(_len_before, read))\
                    \n    }}\
                    \n}}"
                )
            }
        }
        TypeKind::Function(_) => eyre::bail!("Cannot unpack function types without custom methods"),
        TypeKind::Mapping(_) => eyre::bail!(
            "Cannot unpack mapping types: they cannot live in memory or be assigned, so no \
             custom method can work; use #[unpack(default)]"
        ),
        TypeKind::Err(_) => eyre::bail!("Cannot unpack error types without custom methods"),
    })
}

/// Returns the Solidity type name for a HIR type kind, qualifying cross-contract custom types
/// relative to `target_contract`.
fn get_type_name(
    ctx: &Gcx<'_>,
    kind: &TypeKind<'_>,
    target_contract: Option<ContractId>,
) -> eyre::Result<String> {
    Ok(match kind {
        TypeKind::Elementary(e) => elementary_type_name(*e),
        TypeKind::Array(arr) => {
            let elem = get_type_name(ctx, &arr.element.kind, target_contract)?;
            match arr.size {
                None => format!("{elem}[]"),
                Some(expr) => {
                    let size_str = match &expr.kind {
                        ExprKind::Lit(lit) => lit.symbol.as_str().to_string(),
                        _ => eyre::bail!(
                            "array size is not a literal and cannot be used in a type declaration"
                        ),
                    };
                    format!("{elem}[{size_str}]")
                }
            }
        }
        TypeKind::Custom(ItemId::Struct(id)) => {
            let s = ctx.hir.strukt(*id);
            qualified_type_name_at(ctx, s.name.as_str(), s.contract, target_contract)
        }
        TypeKind::Custom(ItemId::Enum(id)) => {
            let e = ctx.hir.enumm(*id);
            qualified_type_name_at(ctx, e.name.as_str(), e.contract, target_contract)
        }
        TypeKind::Custom(ItemId::Udvt(id)) => {
            let u = ctx.hir.udvt(*id);
            qualified_type_name_at(ctx, u.name.as_str(), u.contract, target_contract)
        }
        TypeKind::Custom(_) => unreachable!("unexpected ItemId in custom type position"),
        TypeKind::Mapping(m) => {
            let key = get_type_name(ctx, &m.key.kind, target_contract)?;
            let value = get_type_name(ctx, &m.value.kind, target_contract)?;
            format!("mapping({key} => {value})")
        }
        TypeKind::Function(f) => {
            let params = f
                .parameters
                .iter()
                .map(|&vid| get_type_name(ctx, &ctx.hir.variable(vid).ty.kind, target_contract))
                .collect::<eyre::Result<Vec<_>>>()?
                .join(", ");
            let returns = f
                .returns
                .iter()
                .map(|&vid| get_type_name(ctx, &ctx.hir.variable(vid).ty.kind, target_contract))
                .collect::<eyre::Result<Vec<_>>>()?;
            let mutability = match f.state_mutability {
                StateMutability::NonPayable => String::new(),
                m => format!(" {m}"),
            };
            if returns.is_empty() {
                format!("function({params}) {}{mutability}", f.visibility)
            } else {
                format!(
                    "function({params}) {}{mutability} returns ({})",
                    f.visibility,
                    returns.join(", ")
                )
            }
        }
        TypeKind::Err(_) => unreachable!("Cannot unpacks errors"),
    })
}

/// Returns the byte size of an elementary type as encoded by `abi.encodePacked`.
fn packed_size(ty: ElementaryType) -> usize {
    match ty {
        ElementaryType::Bool => 1,
        ElementaryType::Address(_) => 20,
        ElementaryType::UInt(s) | ElementaryType::Int(s) => s.bytes() as usize,
        ElementaryType::FixedBytes(s) => s.bytes() as usize,
        ElementaryType::Fixed(s, _) | ElementaryType::UFixed(s, _) => s.bytes() as usize,
        ElementaryType::Bytes | ElementaryType::String => {
            unreachable!("dynamic types have no fixed packed size")
        }
    }
}

/// Returns a Solidity expression that decodes `size` bytes from the front of the calldata
/// slice `var` into the appropriate type.
fn calldata_decode(var: &str, ty: ElementaryType, size: usize) -> String {
    let bytes_type = format!("bytes{size}");
    match ty {
        ElementaryType::Bool => format!("bytes1({var}[0:1]) != 0x00"),
        ElementaryType::FixedBytes(_) => format!("{bytes_type}({var}[0:{size}])"),
        ElementaryType::Address(_) => format!("address(bytes20({var}[0:20]))"),
        ElementaryType::UInt(s) => format!("uint{}({bytes_type}({var}[0:{size}]))", s.bits()),
        ElementaryType::Int(s) => format!(
            "int{}(uint{}({bytes_type}({var}[0:{size}])))",
            s.bits(),
            s.bits()
        ),
        ElementaryType::Fixed(s, f) => {
            format!(
                "fixed{}x{}({bytes_type}({var}[0:{size}]))",
                s.bytes(),
                f.get()
            )
        }
        ElementaryType::UFixed(s, f) => {
            format!(
                "ufixed{}x{}({bytes_type}({var}[0:{size}]))",
                s.bytes(),
                f.get()
            )
        }
        ElementaryType::Bytes | ElementaryType::String => unreachable!(),
    }
}

/// Generates assembly that zero-copy slices a `bytes memory` variable in place: advances its
/// pointer by `bytes_read` bytes and writes `new_length` as the new length word.
/// `new_length` is evaluated to a temporary before the pointer moves, so expressions that
/// read `mload(array)` in `new_length` correctly capture the old length word.
fn slice_memory(array: &str, bytes_read: &str, new_length: &str) -> String {
    format!(
        "assembly {{\
    \n    let _{array}_new_len := {new_length}\
    \n    {array} := add({array}, {bytes_read})\
    \n    mstore({array}, _{array}_new_len)\
    \n}}"
    )
}

/// Emits a `require` that at least `length` bytes remain in the memory buffer `data`, so that a
/// short input reverts before anything is read past its end. The calldata paths get the same
/// check from slicing.
fn remaining_guard(fn_name: &str, label: &str) -> String {
    format!("require(length <= data.length, \"{fn_name}: data too short for {label}\");")
}

/// Returns a local variable name that does not clash with any names introduced
/// by the generated unpacking function body. Appends trailing underscores until the name is free.
///
/// Reserved names: `data`, `result`, `read`, `length`, `i`, `_initial_length`, `_final_length`,
/// `data_length`, `data_orig_length`, `_len_before`, `_slice`, `_j`, `_elem`.
fn sanitize_local(name: &str) -> String {
    const RESERVED: &[&str] = &[
        "data",
        "_elem",
        "result",
        "read",
        "length",
        "i",
        "_initial_length",
        "_j",
        "_final_length",
        "data_length",
        "data_orig_length",
        "_len_before",
        "_slice",
    ];
    let mut out = name.to_string();
    while RESERVED.contains(&out.as_str()) {
        out.push('_');
    }
    out
}

/// Generates an expression reading a length/count prefix from the front of calldata `data`,
/// widened to `uint256`.
fn read_length_calldata(length_type: LengthType) -> String {
    let size = length_type.byte_width();
    match length_type {
        LengthType::Uint(32) => "uint256(bytes32(data[0:32]))".to_string(),
        LengthType::Uint(_) => {
            let bits = size * 8;
            format!("uint256(uint{bits}(bytes{size}(data[0:{size}])))")
        }
        // Read as signed and sign-extend; a negative value wraps to a huge `uint256` that
        // `negative_length_guard` rejects.
        LengthType::Int(_) => {
            let bits = size * 8;
            format!("uint256(int256(int{bits}(uint{bits}(bytes{size}(data[0:{size}])))))")
        }
    }
}

/// Generates an assembly expression that reads a length/count prefix from the front of a
/// memory `bytes` buffer (after the EVM length word). Signed prefixes are sign-extended.
fn read_length_memory(length_type: LengthType) -> String {
    let size = length_type.byte_width();
    if size == 32 {
        "mload(add(data, 32))".to_string()
    } else {
        let shift = (32 - size) * 8;
        let op = match length_type {
            LengthType::Uint(_) => "shr",
            LengthType::Int(_) => "sar",
        };
        format!("{op}({shift}, mload(add(data, 32)))")
    }
}

/// For a signed length prefix, a statement reverting when the decoded `length` is negative
/// (sign-extended, so at least 2^255 as a `uint256`). Empty for unsigned prefixes.
/// `sep` is placed before the statement, so that nothing at all (not even whitespace) is
/// emitted for unsigned prefixes.
fn negative_length_guard(fn_name: &str, var: &str, length_type: LengthType, sep: &str) -> String {
    match length_type {
        LengthType::Uint(_) => String::new(),
        LengthType::Int(_) => {
            format!("{sep}require({var} < 2 ** 255, \"{fn_name}: negative length\");")
        }
    }
}

/// Wraps a single assert expression in an anonymous scope, optionally preceded by a
/// comment block. The anonymous scope ensures that any locals introduced by the
/// assertion expression cannot collide with names in adjacent assertion scopes.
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

/// Generates a post-decode element-assertion loop for container elementary types
/// (`bytes`, `string`, `bytesN`). Each iteration binds `bytes1 _elem` to the current
/// element and evaluates the assert expressions with the capture variable substituted
/// by `_elem`. Returns an empty string for non-container types.
fn element_assert_loop(
    ty: ElementaryType,
    output: &str,
    asserts: &[AssertDef],
) -> eyre::Result<String> {
    let (length_expr, access_expr) = match ty {
        ElementaryType::Bytes => (format!("{output}.length"), format!("{output}[_j]")),
        ElementaryType::String => (
            format!("bytes({output}).length"),
            format!("bytes({output})[_j]"),
        ),
        ElementaryType::FixedBytes(s) => (s.bytes().to_string(), format!("{output}[_j]")),
        _ => eyre::bail!(
            "`each` assert on `{output}` requires a container type (array, bytes, string, or bytesN), \
             not `{}`",
            elementary_type_name(ty),
        ),
    };
    let assert_lines: String = asserts
        .iter()
        .map(|a| {
            let expr = render_expr(&a.expr, &a.var_spans, "_elem");
            format!("\n{}", emit_assert(&a.comment, &expr))
        })
        .collect();
    Ok(format!(
        "\nfor (uint256 _j = 0; _j < {length_expr};){{\
        \n    bytes1 _elem = {access_expr};{assert_lines}\
        \n    unchecked {{ ++_j;}}\
        \n}}"
    ))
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

#[cfg(test)]
mod tests {
    use super::*;

    /// Builds the byte ranges `render_expr` splices at from `(start, end)` pairs.
    fn spans(pairs: &[(usize, usize)]) -> Vec<std::ops::Range<usize>> {
        pairs.iter().map(|&(start, end)| start..end).collect()
    }

    #[test]
    fn test_render_expr_basic() {
        assert_eq!(
            render_expr("x > 0", &spans(&[(0, 1)]), "result"),
            "result > 0"
        );
        assert_eq!(render_expr("v == v", &[0..1, 5..6], "out"), "out == out");
        assert_eq!(
            render_expr("1 + x", &spans(&[(4, 5)]), "result"),
            "1 + result"
        );
    }

    #[test]
    fn test_render_expr_no_spans() {
        // No spans — expr is returned verbatim.
        assert_eq!(
            render_expr("address != address(0)", &[], "result"),
            "address != address(0)"
        );
    }

    #[test]
    fn test_render_expr_multiple_spans() {
        // Two non-adjacent spans in one expression.
        assert_eq!(
            render_expr("x > 0 && x < 100", &[0..1, 9..10], "v"),
            "v > 0 && v < 100",
        );
    }

    #[test]
    fn test_render_expr_member_access() {
        // span covers only the leading var, not the member name after `.`
        assert_eq!(render_expr("x.foo", &spans(&[(0, 1)]), "v"), "v.foo");
        // no span for `.x` member — untouched
        assert_eq!(render_expr("a.x", &[], "v"), "a.x");
    }
}
