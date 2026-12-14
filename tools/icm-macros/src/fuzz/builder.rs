//! The Solidity templates for the fuzz factories.
//!
//! A factory builds one valid value of a struct from a seed. It walks the struct's field types
//! and fills each from a stream of pseudo-random words, narrowing as it goes so that the value is
//! one the generated `pack` accepts: enums are reduced to their variant count, and dynamic values
//! get a length that respects the field's `length` annotation.
//!
//! The stream is `next = uint256(keccak256(abi.encode(next)))`, stepped inline before each use. It
//! needs no shared helper type, so a factory can be emitted anywhere a `pack` function can.

use std::collections::{HashMap, HashSet};

use solar::ast::ElementaryType;
use solar::sema::Gcx;
use solar::sema::hir::{ContractId, ItemId, Struct, StructId, Type, TypeKind};

use crate::common::{
    LengthSpec, LengthType, custom_type_name, elementary_type_name, qualified_type_name_at,
};
use crate::orchestrator::ItemRecord;

/// The longest dynamic value generated when nothing bounds its length: no `length` annotation, or
/// a prefix wider than one byte. A one-byte prefix, which has a small range worth covering in
/// full, and a constant length are not capped by it.
const MAX_LEN: usize = 40;

/// The name of the factory that goes with the generated pack function called `pack_fn_name`:
/// `packFoo` gives `fuzzFoo`. Following the pack name keeps a `name` override on `#[pack]` working
/// for the factory too, so structs that share a name stay apart. A name that does not start with
/// `pack` is prefixed whole.
pub fn fuzz_fn_name(pack_fn_name: &str) -> String {
    let stem = pack_fn_name.strip_prefix("pack").unwrap_or(pack_fn_name);
    let mut chars = stem.chars();
    let first = chars.next().map(|c| c.to_ascii_uppercase());
    format!(
        "fuzz{}{}",
        first.into_iter().collect::<String>(),
        chars.as_str()
    )
}

/// Where the factory of a struct is declared, and what it is called.
pub struct FactoryName {
    pub name: String,
    /// The contract it is emitted into, or `None` at file level.
    pub placed_in: Option<ContractId>,
}

/// The factories of the structs that have a generated pack function.
pub type FactoryNames = HashMap<StructId, FactoryName>;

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

/// The first identifier of a possibly qualified name: the one that a local of the same name would
/// shadow.
fn root(name: &str) -> &str {
    name.split('.').next().unwrap_or(name)
}

/// The identifiers a Solidity expression starts a name with, which a local of the same name would
/// shadow: `HASH_LENGTH * 2` has `HASH_LENGTH`, and `Lengths.HASH_LENGTH` has `Lengths` but not
/// `HASH_LENGTH`, which is a member. Number literals such as `0x20` and `1e18` are not names.
fn identifiers(expr: &str) -> impl Iterator<Item = &str> {
    let is_word = |c: char| c.is_ascii_alphanumeric() || c == '_' || c == '$';
    let mut words = Vec::new();
    let mut start = None;
    for (index, c) in expr.char_indices().chain([(expr.len(), ' ')]) {
        match (is_word(c), start) {
            (true, None) => start = Some(index),
            (false, Some(from)) => {
                let word = &expr[from..index];
                let is_member = expr[..from].trim_end().ends_with('.');
                if !is_member && !word.starts_with(|c: char| c.is_ascii_digit()) {
                    words.push(word);
                }
                start = None;
            }
            _ => {}
        }
    }
    words.into_iter()
}

/// How a factory builds the value of one field.
enum FieldFactory {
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
    /// A hand-written function, named in `#[fuzz(method = ...)]`. It exists by the author's
    /// promise, so nothing about it needs to be tracked.
    Custom,
}

/// A piece of a factory function that is inserted on its own.
pub struct Part {
    pub text: String,
    /// The index of the field whose `#[fuzz(method = ...)]` this piece calls, if it does.
    pub fuzz_field: Option<usize>,
}

impl FieldFactory {
    /// The functions this field's value is built by.
    fn calls(&self) -> impl Iterator<Item = Call> {
        let (custom, generated): (bool, &[StructId]) = match self {
            Self::Skipped => (false, &[]),
            Self::Custom(_) => (true, &[]),
            Self::Generated(structs) => (false, structs),
        };
        custom
            .then_some(Call::Custom)
            .into_iter()
            .chain(generated.iter().map(|&id| Call::Generated(id)))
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
    /// The identifiers the factory's names must avoid.
    used: HashSet<String>,
}

impl Names {
    /// Names that are none of the identifiers in `used`.
    fn avoiding(used: HashSet<String>) -> Self {
        let names = Self {
            value: String::new(),
            seed: String::new(),
            next: String::new(),
            used,
        };
        Self {
            value: names.fresh("x"),
            seed: names.fresh("seed"),
            next: names.fresh("next"),
            ..names
        }
    }

    /// `base`, with underscores appended until it is none of the identifiers to avoid.
    fn fresh(&self, base: &str) -> String {
        let mut name = base.to_string();
        while self.used.contains(&name) {
            name.push('_');
        }
        name
    }

    /// A local called `base` for the value at nesting level `depth`. The level keeps the locals of
    /// an array and of its elements apart.
    fn local(&self, base: &str, depth: usize) -> String {
        self.fresh(&format!("{base}{depth}"))
    }

    /// Advances the stream to the next pseudo-random word.
    fn step(&self) -> String {
        let next = &self.next;
        format!("{next} = uint256(keccak256(abi.encode({next})));")
    }
}

/// Plans the factory for one struct: how each field is built, and what the code refers to. The
/// text is written by [`Emitter::parts`], once the names of every factory are known.
pub struct Emitter<'a, 'hir> {
    ctx: &'a Gcx<'hir>,
    struct_def: &'a Struct<'hir>,
    record: &'a ItemRecord,
    placed_in: Option<ContractId>,
    factories: Vec<FieldFactory>,
    /// The identifiers the factory's code refers to, other than the factories it calls.
    used: HashSet<String>,
}

/// The name to call the factory of struct `id` by from code emitted into `placed_in`: qualified
/// with the contract it is declared in, unless that is the contract the call is in or it is
/// declared at file level. A struct with no generated pack function has no factory, but is still
/// named the default way.
fn callee_name(
    ctx: &Gcx,
    fn_names: &FactoryNames,
    id: StructId,
    placed_in: Option<ContractId>,
) -> String {
    let Some(factory) = fn_names.get(&id) else {
        return fuzz_fn_name(ctx.hir.strukt(id).name.as_str());
    };
    match factory.placed_in {
        Some(contract) if placed_in != Some(contract) => {
            format!("{}.{}", ctx.hir.contract(contract).name, factory.name)
        }
        _ => factory.name.clone(),
    }
}

impl<'a, 'hir> Emitter<'a, 'hir> {
    /// Prepares the factory for `struct_def`, or describes the field that cannot be built.
    ///
    /// `placed_in` is the contract the factory is emitted into. The factory is `internal` there,
    /// and has no visibility at file level, where the keyword is not allowed.
    pub fn new(
        ctx: &'a Gcx<'hir>,
        struct_def: &'a Struct<'hir>,
        record: &'a ItemRecord,
        placed_in: Option<ContractId>,
    ) -> Result<Self, String> {
        let factories = Self::build_factories(ctx, struct_def, record)?;

        // The factory's own names must not shadow an identifier its code refers to.
        let type_name = qualified_type_name_at(
            ctx,
            struct_def.name.as_str(),
            struct_def.contract,
            placed_in,
        );
        let mut used = HashSet::from([root(&type_name).to_string()]);
        for (index, (&field_id, factory)) in struct_def.fields.iter().zip(&factories).enumerate() {
            match factory {
                FieldFactory::Skipped => {}
                FieldFactory::Custom(method) => {
                    used.insert(root(method).to_string());
                }
                FieldFactory::Generated(_) => {
                    let ty = &ctx.hir.variable(field_id).ty;
                    Self::referenced_names(ctx, ty, placed_in, &mut used);
                    // A constant length is emitted as written, so what it names is referred to.
                    if let Some(LengthSpec::Constant(expr)) = record.field_length(index) {
                        used.extend(identifiers(expr).map(str::to_string));
                    }
                }
            }
        }

        Ok(Self {
            ctx,
            struct_def,
            record,
            placed_in,
            factories,
            used,
        })
    }

    /// Every function the factory calls.
    pub fn recursive_calls(&self) -> impl Iterator<Item = Call> + '_ {
        self.factories.iter().flat_map(FieldFactory::calls)
    }

    /// The factory function, in the pieces that are inserted one after the other.
    ///
    /// An error in generated code is reported against the annotation that its insertion is
    /// attributed to. The call to a hand-written function is its own piece, so that a missing
    /// function is reported against the `#[fuzz(method = ...)]` that names it.
    ///
    /// `fn_names` has the factory of every struct, for the calls this one makes to them.
    pub fn parts(&self, fn_names: &FactoryNames) -> Vec<Part> {
        Writer::new(self, fn_names).parts()
    }

    /// Decides how each field of `struct_def` is built, or describes the field that cannot be.
    ///
    /// A field with a hand-written `pack` or `unpack` method still has to be built: its value has
    /// to be a real one for the test to mean anything. So when its type is one the factory cannot
    /// build, it needs a `#[fuzz(method = ...)]` instead of being left at its default.
    fn build_factories(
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
                let name = field.name.as_ref().map_or("?", |name| name.as_str());
                if record.method_with_constant_length(index) {
                    return Err(format!(
                        "field `{name}` of `{}` is handled by a pack or unpack method under a \
                         constant length, so a random value would almost never fit it; add \
                         #[fuzz(method = ...)] to provide one",
                        struct_def.name
                    ));
                }
                let mut calls = Vec::new();
                if !collect_deps(&field.ty, &mut calls) {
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

    /// Adds to `names` the types that code building a value of type `ty` refers to.
    fn referenced_names(
        ctx: &Gcx,
        ty: &Type<'_>,
        placed_in: Option<ContractId>,
        names: &mut HashSet<String>,
    ) {
        match ty.kind {
            TypeKind::Array(arr) => Self::referenced_names(ctx, &arr.element, placed_in, names),
            TypeKind::Custom(id @ (ItemId::Struct(_) | ItemId::Enum(_))) => {
                names.insert(root(&Self::custom_name(ctx, id, placed_in)).to_string());
            }
            _ => {}
        }
    }

    /// The name of the struct or enum `id`, qualified where it is declared in a different
    /// contract from the one the factory is emitted into.
    fn custom_name(ctx: &Gcx, id: ItemId, placed_in: Option<ContractId>) -> String {
        let contract = match id {
            ItemId::Struct(id) => ctx.hir.strukt(id).contract,
            ItemId::Enum(id) => ctx.hir.enumm(id).contract,
            _ => None,
        };
        qualified_type_name_at(ctx, &custom_type_name(ctx, id), contract, placed_in)
    }
}

/// Writes the text of one factory, once the names of every factory are known.
struct Writer<'e, 'a, 'hir> {
    ctx: &'a Gcx<'hir>,
    struct_def: &'a Struct<'hir>,
    record: &'a ItemRecord,
    placed_in: Option<ContractId>,
    factories: &'e [FieldFactory],
    /// The names of the factories of every struct, for the calls this one makes.
    fn_names: &'e FactoryNames,
    names: Names,
}

impl<'e, 'a, 'hir> Writer<'e, 'a, 'hir> {
    /// A writer for `emitter`. The names it declares for itself avoid everything that the code
    /// refers to, which includes the factories it calls.
    fn new(emitter: &'e Emitter<'a, 'hir>, fn_names: &'e FactoryNames) -> Self {
        let mut used = emitter.used.clone();
        for factory in &emitter.factories {
            if let FieldFactory::Generated(structs) = factory {
                for &id in structs {
                    let callee = callee_name(emitter.ctx, fn_names, id, emitter.placed_in);
                    used.insert(root(&callee).to_string());
                }
            }
        }
        Self {
            ctx: emitter.ctx,
            struct_def: emitter.struct_def,
            record: emitter.record,
            placed_in: emitter.placed_in,
            factories: &emitter.factories,
            fn_names,
            names: Names::avoiding(used),
        }
    }

    /// The factory function, in the pieces that are inserted one after the other.
    fn parts(&self) -> Vec<Part> {
        let pack = self.record.pack.as_ref().expect("a factory follows a pack");
        let fn_name = fuzz_fn_name(&pack.fn_name);
        let type_name = qualified_type_name_at(
            self.ctx,
            self.struct_def.name.as_str(),
            self.struct_def.contract,
            self.placed_in,
        );
        let vis = if self.placed_in.is_some() {
            "internal "
        } else {
            ""
        };
        let Names {
            value, seed, next, ..
        } = &self.names;
        let header = format!(
            "function {fn_name}(uint256 {seed}) {vis}pure returns ({type_name} memory {value}, \
             uint256 {next}) {{\n    {next} = {seed};"
        );

        let mut parts = vec![Part {
            text: header,
            fuzz_field: None,
        }];
        parts.extend(self.fields());
        parts.push(Part {
            text: "\n}".to_string(),
            fuzz_field: None,
        });
        parts
    }

    /// The statements that build the fields of the struct, a piece for each field that is built.
    fn fields(&self) -> Vec<Part> {
        let Names { value, next, .. } = &self.names;
        let mut parts = Vec::new();
        let fields = self.struct_def.fields.iter().zip(self.factories);
        for (index, (&field_id, factory)) in fields.enumerate() {
            let field = self.ctx.hir.variable(field_id);
            let name = field.name.as_ref().expect("struct fields are named");
            let target = format!("{value}.{name}");
            match factory {
                FieldFactory::Skipped => {}
                FieldFactory::Custom(method) => parts.push(Part {
                    // Stepped first, like every other use of the stream, so that the method
                    // never sees a state that an earlier field has already drawn from.
                    text: format!(
                        "\n    {}\n    ({target}, {next}) = {method}({next});",
                        self.names.step()
                    ),
                    fuzz_field: Some(index),
                }),
                FieldFactory::Generated(_) => {
                    let length = self.record.field_length(index);
                    let mut text = String::new();
                    self.value(&field.ty, &target, length, 0, &mut text);
                    parts.push(Part {
                        text,
                        fuzz_field: None,
                    });
                }
            }
        }
        parts
    }

    /// Appends the statements that assign a generated value of type `ty` to `target`. `length`
    /// applies to the outermost dynamic level only, as it does for `pack`; inner levels use the
    /// default. `depth` keeps the locals of nested levels apart.
    fn value(
        &self,
        ty: &Type<'_>,
        target: &str,
        length: Option<&LengthSpec>,
        depth: usize,
        out: &mut String,
    ) {
        let next = &self.names.next;
        match ty.kind {
            TypeKind::Elementary(e @ (ElementaryType::Bytes | ElementaryType::String)) => {
                self.bytes(e == ElementaryType::String, target, length, depth, out);
            }
            TypeKind::Elementary(e) => self.elementary(e, target, out),
            TypeKind::Custom(ItemId::Struct(id)) => {
                let name = callee_name(self.ctx, self.fn_names, id, self.placed_in);
                out.push_str(&format!("\n    ({target}, {next}) = {name}({next});"));
            }
            TypeKind::Custom(id @ ItemId::Enum(enum_id)) => {
                let name = Emitter::custom_name(self.ctx, id, self.placed_in);
                let variants = self.ctx.hir.enumm(enum_id).variants.len();
                let step = self.names.step();
                out.push_str(&format!(
                    "\n    {step}\n    {target} = {name}(uint8({next} % {variants}));"
                ));
            }
            TypeKind::Array(arr) => {
                let element = self.type_name(&arr.element);
                let items = self.names.local("items", depth);
                let index = self.names.local("index", depth);
                self.open_block(length, out);
                out.push_str(&format!(
                    "\n        {element}[] memory {items} = new {element}[]({});\
                     \n        for (uint256 {index}; {index} < {items}.length;) {{",
                    self.length(length)
                ));
                let element_target = format!("{items}[{index}]");
                self.value(&arr.element, &element_target, None, depth + 1, out);
                out.push_str(&format!(
                    "\n            unchecked {{ ++{index}; }}\
                     \n        }}\
                     \n        {target} = {items};\
                     \n    }}"
                ));
            }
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
                unreachable!("dynamic values are generated by `bytes`")
            }
            ElementaryType::Fixed(..) | ElementaryType::UFixed(..) => {
                unreachable!("the caller checked that the type is supported")
            }
        };
        let step = self.names.step();
        out.push_str(&format!("\n    {step}\n    {target} = {expr};"));
    }

    /// Appends the statements that assign a generated `bytes` or `string` to `target`.
    fn bytes(
        &self,
        is_string: bool,
        target: &str,
        length: Option<&LengthSpec>,
        depth: usize,
        out: &mut String,
    ) {
        let data = self.names.local("data", depth);
        let index = self.names.local("index", depth);
        let (step, next) = (self.names.step(), &self.names.next);
        let result = if is_string {
            format!("string({data})")
        } else {
            data.clone()
        };
        self.open_block(length, out);
        out.push_str(&format!(
            "\n        bytes memory {data} = new bytes({});\
             \n        for (uint256 {index}; {index} < {data}.length;) {{\
             \n            {step}\
             \n            {data}[{index}] = bytes1(uint8({next}));\
             \n            unchecked {{ ++{index}; }}\
             \n        }}\
             \n        {target} = {result};\
             \n    }}",
            self.length(length)
        ));
    }

    /// Opens the block around a dynamic value, stepping the stream first if its length is drawn
    /// from it.
    fn open_block(&self, length: Option<&LengthSpec>, out: &mut String) {
        out.push_str("\n    {");
        if !matches!(length, Some(LengthSpec::Constant(_))) {
            out.push_str(&format!("\n        {}", self.names.step()));
        }
    }

    /// The expression for the length of a dynamic value. A constant length is exact, and a
    /// one-byte prefix covers everything it can hold, including its largest value. Any other
    /// value is capped at [`MAX_LEN`] to keep values small, which every wider prefix allows.
    fn length(&self, length: Option<&LengthSpec>) -> String {
        let next = &self.names.next;
        match length {
            Some(LengthSpec::Constant(expr)) => format!("({expr})"),
            Some(LengthSpec::Type(LengthType::Uint(1))) => format!("{next} % 256"),
            Some(LengthSpec::Type(LengthType::Int(1))) => format!("{next} % 128"),
            _ => format!("{next} % {}", MAX_LEN + 1),
        }
    }

    /// The Solidity name of `ty`, qualified where it is declared in a different contract from the
    /// one the factory is emitted into.
    fn type_name(&self, ty: &Type<'_>) -> String {
        match ty.kind {
            TypeKind::Elementary(e) => elementary_type_name(e),
            TypeKind::Array(arr) => format!("{}[]", self.type_name(&arr.element)),
            TypeKind::Custom(id) => Emitter::custom_name(self.ctx, id, self.placed_in),
            _ => unreachable!("the caller checked that the type is supported"),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn names(expr: &str) -> Vec<&str> {
        identifiers(expr).collect()
    }

    #[test]
    fn test_identifiers() {
        assert_eq!(names("32"), Vec::<&str>::new());
        assert_eq!(names("seed"), ["seed"]);
        assert_eq!(names("HASH_LENGTH * 2"), ["HASH_LENGTH"]);
        assert_eq!(names("(next+1)"), ["next"]);
        assert_eq!(
            names("data0 + items0*index0"),
            ["data0", "items0", "index0"]
        );
    }

    #[test]
    fn test_identifiers_skip_members_and_numbers() {
        assert_eq!(names("Lengths.HASH_LENGTH"), ["Lengths"]);
        assert_eq!(names("Lengths . HASH_LENGTH"), ["Lengths"]);
        assert_eq!(names("0x20 + 1e18"), Vec::<&str>::new());
        assert_eq!(names("x + a.b.c"), ["x", "a"]);
    }
}
