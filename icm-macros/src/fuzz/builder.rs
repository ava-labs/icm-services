//! The Solidity templates for the fuzz factories.
//!
//! A factory builds one valid value of a struct from a seed. It walks the struct's field types
//! and fills each from a stream of pseudo-random words, narrowing as it goes so that the value is
//! one the generated `pack` accepts: enums are reduced to their variant count, and dynamic values
//! get a length that respects the field's `length` annotation.
//!
//! The stream is `next = uint256(keccak256(abi.encode(next)))`, stepped inline before each use. It
//! needs no shared helper type, so a factory can be emitted anywhere a `pack` function can.

use std::collections::HashSet;

use solar::ast::ElementaryType;
use solar::sema::Gcx;
use solar::sema::hir::{ContractId, ItemId, Struct, StructId, Type, TypeKind};

use crate::common::qualified_type_name;
use crate::orchestrator::ItemRecord;

/// The longest dynamic value generated when the annotation does not bound it any tighter.
const MAX_LEN: usize = 40;

/// The name of the factory for the struct called `item_name`.
pub fn fuzz_fn_name(item_name: &str) -> String {
    format!("fuzz{item_name}")
}

/// Collects the structs that a value of type `ty` is built from, and returns whether the factory
/// can build `ty` at all. Fixed-point numbers, fixed-size arrays, mappings, function types and
/// user-defined value types are not supported.
fn collect_deps(ty: &Type<'_>, deps: &mut Vec<StructId>) -> bool {
    match ty.kind {
        TypeKind::Elementary(e) => {
            !matches!(e, ElementaryType::Fixed(..) | ElementaryType::UFixed(..))
        }
        TypeKind::Array(arr) => arr.size.is_none() && collect_deps(&arr.element, deps),
        TypeKind::Custom(ItemId::Struct(id)) => {
            deps.push(id);
            true
        }
        TypeKind::Custom(ItemId::Enum(_)) => true,
        _ => false,
    }
}

/// How a factory builds the value of one field.
pub enum FieldFactory {
    /// Not built: the field is skipped in every direction, so its value never reaches the wire.
    Skipped,
    /// Built by the hand-written function named in `#[fuzz(method = ...)]`.
    Custom(String),
    /// Built by generated code, which calls the factories of these structs.
    Generated(Vec<StructId>),
}

/// A function a factory calls to build part of a value.
pub enum Call {
    /// The generated factory of a struct.
    Generated(StructId),
    /// A hand-written function, named in `#[fuzz(method = ...)]`.
    Custom(String),
}

/// Decides how each field of `struct_def` is built, or describes the field that cannot be.
///
/// A field with a hand-written `pack` or `unpack` method still has to be built: its value has to
/// be a real one for the test to mean anything. So when its type is one the factory cannot build,
/// it needs a `#[fuzz(method = ...)]` instead of being left at its default.
pub fn field_factories(
    ctx: &Gcx,
    struct_def: &Struct<'_>,
    record: &ItemRecord,
) -> Result<Vec<FieldFactory>, String> {
    let mut factories = Vec::new();
    for (index, &field_id) in struct_def.fields.iter().enumerate() {
        if let Some(method) = record.fuzz_method(index) {
            factories.push(FieldFactory::Custom(method.to_string()));
        } else if record.skipped(index) {
            factories.push(FieldFactory::Skipped);
        } else {
            let field = ctx.hir.variable(field_id);
            let mut calls = Vec::new();
            if !collect_deps(&field.ty, &mut calls) {
                let name = field.name.as_ref().map_or("?", |name| name.as_str());
                return Err(format!(
                    "field `{name}` of `{}` has a type the factory cannot build; add \
                     #[fuzz(method = ...)] to provide one",
                    struct_def.name
                ));
            }
            factories.push(FieldFactory::Generated(calls));
        }
    }
    Ok(factories)
}

/// Every function a factory with these field factories calls.
pub fn recursive_calls(factories: &[FieldFactory]) -> impl Iterator<Item = Call> + '_ {
    factories.iter().flat_map(|factory| match factory {
        FieldFactory::Skipped => Vec::new(),
        FieldFactory::Custom(method) => vec![Call::Custom(method.clone())],
        FieldFactory::Generated(structs) => structs.iter().map(|&id| Call::Generated(id)).collect(),
    })
}

/// Generates the factory for `struct_def`, given how [`field_factories`] decided each of its
/// fields is built.
///
/// `placed_in` is the contract the factory is emitted into. The factory is `internal` there, and
/// has no visibility at file level, where the keyword is not allowed.
pub fn fuzz_struct(
    ctx: &Gcx,
    struct_def: &Struct<'_>,
    factories: &[FieldFactory],
    placed_in: Option<ContractId>,
) -> String {
    let type_name = qualified_type_name(
        ctx,
        struct_def.name.as_str(),
        struct_def.contract,
        placed_in,
    );
    let fn_name = fuzz_fn_name(struct_def.name.as_str());
    let vis = if placed_in.is_some() { "internal " } else { "" };

    let mut used = referenced_names(ctx, struct_def, factories, placed_in);
    used.insert(root(&type_name).to_string());
    let names = Names::avoiding(&used);
    let body = Emitter {
        ctx,
        placed_in,
        names: &names,
    }
    .fields(struct_def, factories);

    let Names { value, seed, next } = &names;
    format!(
        "function {fn_name}(uint256 {seed}) {vis}pure returns ({type_name} memory {value}, \
         uint256 {next}) {{\n    {next} = {seed};{body}\n}}"
    )
}

/// The first identifier of a possibly qualified name: the one that a local of the same name would
/// shadow.
fn root(name: &str) -> &str {
    name.split('.').next().unwrap_or(name)
}

/// The identifiers the code of a factory for `struct_def` refers to: the functions it calls and
/// the types it names. The factory's own names must not be any of them, or they would shadow it.
fn referenced_names(
    ctx: &Gcx,
    struct_def: &Struct<'_>,
    factories: &[FieldFactory],
    placed_in: Option<ContractId>,
) -> HashSet<String> {
    let mut names = HashSet::new();
    for (&field_id, factory) in struct_def.fields.iter().zip(factories) {
        match factory {
            FieldFactory::Skipped => {}
            FieldFactory::Custom(method) => {
                names.insert(root(method).to_string());
            }
            FieldFactory::Generated(_) => {
                referenced_type_names(ctx, &ctx.hir.variable(field_id).ty, placed_in, &mut names);
            }
        }
    }
    names
}

fn referenced_type_names(
    ctx: &Gcx,
    ty: &Type<'_>,
    placed_in: Option<ContractId>,
    names: &mut HashSet<String>,
) {
    match ty.kind {
        TypeKind::Array(arr) => referenced_type_names(ctx, &arr.element, placed_in, names),
        TypeKind::Custom(ItemId::Struct(id)) => {
            let struct_def = ctx.hir.strukt(id);
            names.insert(fuzz_fn_name(struct_def.name.as_str()));
            let name = qualified_type_name(
                ctx,
                struct_def.name.as_str(),
                struct_def.contract,
                placed_in,
            );
            names.insert(root(&name).to_string());
        }
        TypeKind::Custom(ItemId::Enum(id)) => {
            let enum_def = ctx.hir.enumm(id);
            let name =
                qualified_type_name(ctx, enum_def.name.as_str(), enum_def.contract, placed_in);
            names.insert(root(&name).to_string());
        }
        _ => {}
    }
}

/// The identifiers a factory declares for itself.
struct Names {
    /// The value being built, which the factory returns.
    value: String,
    /// The seed the stream starts from.
    seed: String,
    /// The current state of the stream.
    next: String,
}

impl Names {
    /// Names that are none of the identifiers in `used`.
    fn avoiding(used: &HashSet<String>) -> Self {
        let fresh = |base: &str| {
            let mut name = base.to_string();
            while used.contains(&name) {
                name.push('_');
            }
            name
        };
        Self {
            value: fresh("x"),
            seed: fresh("seed"),
            next: fresh("next"),
        }
    }

    /// Advances the stream to the next pseudo-random word.
    fn step(&self) -> String {
        let next = &self.next;
        format!("{next} = uint256(keccak256(abi.encode({next})));")
    }
}

struct Emitter<'a, 'hir> {
    ctx: &'a Gcx<'hir>,
    placed_in: Option<ContractId>,
    names: &'a Names,
}

impl Emitter<'_, '_> {
    /// The statements that build every field of the struct.
    fn fields(&self, struct_def: &Struct<'_>, factories: &[FieldFactory]) -> String {
        let Names { value, next, .. } = self.names;
        let mut body = String::new();
        for (&field_id, factory) in struct_def.fields.iter().zip(factories) {
            let field = self.ctx.hir.variable(field_id);
            let name = field.name.as_ref().expect("struct fields are named");
            let target = format!("{value}.{name}");
            match factory {
                FieldFactory::Skipped => {}
                FieldFactory::Custom(method) => {
                    body.push_str(&format!("\n    ({target}, {next}) = {method}({next});"));
                }
                FieldFactory::Generated(_) => self.value(&field.ty, &target, &mut body),
            }
        }
        body
    }

    /// Appends the statements that assign a generated value of type `ty` to `target`.
    fn value(&self, ty: &Type<'_>, target: &str, out: &mut String) {
        let next = &self.names.next;
        match ty.kind {
            TypeKind::Elementary(e) => self.elementary(e, target, out),
            TypeKind::Custom(ItemId::Struct(id)) => {
                let name = fuzz_fn_name(self.ctx.hir.strukt(id).name.as_str());
                out.push_str(&format!("\n    ({target}, {next}) = {name}({next});"));
            }
            TypeKind::Custom(ItemId::Enum(id)) => {
                let enum_def = self.ctx.hir.enumm(id);
                let name = qualified_type_name(
                    self.ctx,
                    enum_def.name.as_str(),
                    enum_def.contract,
                    self.placed_in,
                );
                let (step, variants) = (self.names.step(), enum_def.variants.len());
                out.push_str(&format!(
                    "\n    {step}\n    {target} = {name}(uint8({next} % {variants}));"
                ));
            }
            TypeKind::Array(_) => todo!("arrays are generated in the next step"),
            _ => unreachable!("the caller checked that the type is supported"),
        }
    }

    fn elementary(&self, ty: ElementaryType, target: &str, out: &mut String) {
        let next = &self.names.next;
        let expr = match ty {
            ElementaryType::Bool => format!("({next} & 1) == 1"),
            ElementaryType::UInt(s) => format!("uint{}({next})", s.bits()),
            ElementaryType::Int(s) => format!("int{}(int256({next}))", s.bits()),
            ElementaryType::Address(false) => format!("address(uint160({next}))"),
            ElementaryType::Address(true) => format!("payable(address(uint160({next})))"),
            ElementaryType::FixedBytes(s) => format!("bytes{}(bytes32({next}))", s.bytes()),
            ElementaryType::Bytes | ElementaryType::String => {
                todo!("dynamic values are generated in the next step")
            }
            ElementaryType::Fixed(..) | ElementaryType::UFixed(..) => {
                unreachable!("the caller checked that the type is supported")
            }
        };
        out.push_str(&format!(
            "\n    {}\n    {target} = {expr};",
            self.names.step()
        ));
    }
}
