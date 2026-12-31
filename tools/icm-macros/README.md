# icm-macros

A [Reforge](https://github.com/ava-labs/reforge)-based macro preprocessor for ICM Solidity contracts. It is a drop-in `forge` replacement that runs macro expansion over source files before handing them to `solc`.

## Macros

### `#[pack(...)]`

Derives a `pack` function for a struct or enum. The generated function serializes the type to `bytes`.

**Struct signature:**
```solidity
function pack{TypeName}({TypeName} memory def) public pure returns (bytes memory)
```

**Enum signature:**
```solidity
function pack{TypeName}({TypeName} obj) public pure returns (bytes memory)
```

#### Type-level annotation

Place a `#[pack(...)]` annotation in the NatSpec comment above the type declaration:

```solidity
/// #[pack()]
struct MyStruct {
    uint256 a;
    address b;
}
```

**Optional arguments** (comma-separated key=value pairs):

| Argument | Description | Default |
|---|---|---|
| `contract` | Name of the contract/library to inject the generated function into. Required for free-standing types; otherwise defaults to the type's own contract. | *(none — free-standing)* |
| `name` | Override the generated function name. | `pack{TypeName}` |
| `visibility` | Visibility of the generated function. | `public` |
| `assert = "\|var\| { body }"` | Emit a post-condition `require()` before the function returns. `var` is replaced by `result` (the serialised `bytes`). May appear multiple times. See [Assert closure bodies (pack)](#assert-closure-bodies-pack). Not valid with `each` captures. | *(none)* |

The `assert` value must be a quoted string so that commas and `=` signs inside the expression are not misinterpreted as argument separators. Example:

```solidity
// #[pack(
//   assert = "|b| { b.length == 20 }",
//   assert = "|b| { b.length % 2 == 0 }",
// )]
struct MyStruct { ... }
```

```solidity
/// #[pack(contract = "MyLibrary", name = "serialize", visibility = "internal")]
struct MyStruct { ... }
```

#### Assert closure bodies (pack)

Each `assert = "..."` key produces one `require()` on the serialised `bytes` returned by the function. The closure variable is replaced by `result`. A leading `//` or `/* */` comment inside the body is emitted before the `require()`.

```solidity
// #[pack(
//   assert = "|b| {
//       // must be non-empty
//       b.length > 0
//   }",
// )]
struct MyStruct { ... }
```

Generated:

```solidity
{
    // must be non-empty
    require(result.length > 0);
}
```

The same restrictions as unpack apply: single boolean expression only; no variable declarations, assignments, or nested control flow.

#### Field-level annotations

Place a `#[pack(...)]` annotation in the NatSpec comment above a struct field to control how it is serialised.

| Annotation | Description |
|---|---|
| `#[pack(ignore)]` | Skip this field entirely. |
| `#[pack(method = "expr")]` | Use `expr(obj.field)` instead of the default pack call. Must return `bytes`, which is inserted verbatim: no length prefix is added, so `length = uintN` is ignored on such fields. |
| `#[pack(length = uintN)]` | Override the length/count prefix type for `bytes`, `string`, or array fields. Must be a valid Solidity integer type (`uint8`–`uint256` or `int8`–`int256`). Defaults to `uint256`. The generated function reverts with `<fn>: <field> length exceeds <type>` when a length or count does not fit the prefix, including `int256` where a too-large value would become negative, so no value is silently truncated or wrapped to a negative number. |
| `#[pack(length = constant)]` | Omit the length/count prefix entirely. `constant` can be any Solidity expression (e.g. `32`, `BLST.SIG_LENGTH`, `type(uint16).max`) and gives the fixed byte length of a `bytes`/`string` field or the element count of an array; the generated function reverts if the value's length differs. Pairs with `#[unpack(length = constant)]`. |
| `#[pack(method = "expr", length = constant)]` | As `method`, but the `bytes` returned by `expr` must be exactly `constant` long, which the generated function checks. Pairs with `#[unpack(method = "expr", length = constant)]`. |

```solidity
/// #[pack()]
struct Example {
    uint256 a;
    /// #[pack(ignore)]
    uint256 ignored;
    /// #[pack(method = "MyLib.encodeB")]
    MyType b;
    /// #[pack(length = uint32)]
    bytes payload;
    /// #[pack(length = uint32)]
    address[] allowList;
    /// #[pack(length = SIG_LENGTH)]
    bytes signature; // must be SIG_LENGTH bytes; decoded with #[unpack(length = SIG_LENGTH)]
}
```

#### Primitive field encoding

| Type | Encoding |
|---|---|
| Fixed-size elementary (`uint*`, `int*`, `address`, `bool`, `bytes1`–`bytes32`, …) | `abi.encodePacked(field)` |
| `bytes` | `abi.encodePacked(field.length, field)` — prefix type overridable via `length = uintN`; `length = constant` omits the prefix and asserts the length |
| `string` | `abi.encodePacked(bytes(field).length, field)` — prefix type overridable via `length = uintN`; `length = constant` omits the prefix and asserts the length |
| Array | Element count prefix (`uint256` by default) followed by recursively packed elements — count type overridable via `length = uintN`; `length = constant` omits the count and asserts it |
| Custom struct/enum/UDVT | `pack{TypeName}(field)` (must be in scope) |
| Mapping / function | **Error** — must provide `#[pack(method = "...")]` or `#[pack(ignore)]` |

### `#[unpack(...)]`

Derives an `unpack` function for a struct or enum. The generated function deserializes the type from a packed byte buffer produced by `#[pack(...)]`.

**Struct signature:**
```solidity
function unpack{TypeName}(bytes memory data) public pure returns (uint256, TypeName memory)
```

The returned `uint256` is the number of bytes consumed. The `data` parameter must be named exactly `data` — generated code references it by name unconditionally.

**Enum signature:**
```solidity
function unpack{TypeName}(bytes memory data) public pure returns (uint256, TypeName)
```

#### Type-level annotation

```solidity
/// #[unpack()]
struct MyStruct {
    uint256 a;
    address b;
}
```

**Optional arguments** — key-value pairs use `key = "value"` syntax; flags are bare identifiers. All comma-separated:

| Argument | Kind | Description | Default |
|---|---|---|---|
| `contract` | key-value | Name of the contract/library to inject the generated function into. | *(none — free-standing)* |
| `name` | key-value | Override the generated function name. | `unpack{TypeName}` |
| `visibility` | key-value | Visibility of the generated function. | `public` |
| `assert = "\|var\| { body }"` | key-value | Emit post-conditions before the function returns. `var` is replaced by `result` (the decoded struct). May appear multiple times. See [Assert closure bodies](#assert-closure-bodies). Not valid on enums. | *(none)* |
| `calldata` | flag | Accept `bytes calldata data` instead of `bytes memory data`. | *(off)* |
| `solhint-disable` | flag | Wrap the generated function with `// solhint-disable no-inline-assembly` / `// solhint-enable no-inline-assembly`. | *(off)* |

The closure value must be a quoted string so that commas and `=` signs inside the expression are not misinterpreted as argument separators. Example:

```solidity
// #[unpack(
//    calldata,
//    assert = "|s| { s.length > 0 }",
//    assert = "|s| { s.field == s.other }",
//  )]
struct MyStruct { ... }
```

#### Assert closure bodies

The closure body is a restricted mini-language — not full Solidity. Each `assert = "..."` key produces exactly one `require()` call. For multiple postconditions, use multiple `assert` attributes. A leading `//` or `/* */` comment inside the body is emitted before the `require()`.

```solidity
// #[unpack(
//    assert = "|s| {
//        // must be non-empty
//        s.length > 0
//    }",
//    assert = "|s| {
//        // and within the allowed range
//        s.length <= MAX_SIZE
//    }",
//  )]
struct MyStruct { ... }
```

Generated:

```solidity
{
    // must be non-empty
    require(result.length > 0);
}
{
    // and within the allowed range
    require(result.length <= MAX_SIZE);
}
```

**Restrictions — only boolean expressions are supported:**

- The body must be a single boolean expression suitable for `require()`. Variable declarations, assignments, and other non-boolean statements are not detected at parse time and will produce a Solidity compiler error.
- Nested control flow (`if`, `for`, `while`, block scopes) is not supported.
- An expression that spans multiple text lines is flattened to a single line with spaces, so line breaks inside a boolean expression are fine — they are purely cosmetic.

#### Field-level annotations

| Annotation | Description |
|---|---|
| `#[unpack(default)]` | Skip this field; the struct is returned with its default (zero) value for this field. Useful alongside `#[pack(ignore)]`. |
| `#[unpack(method = "expr")]` | Use `(uint256 read, field) = expr(data)` instead of the inline decoder. The method must accept `data` and return `(uint256, FieldType)`. |
| `#[unpack(length = uintN)]` | Override the length/count prefix type for `bytes`, `string`, or array fields. Must match the type used by the corresponding `#[pack(length = uintN)]`. Defaults to `uint256`. |
| `#[unpack(length = constant)]` | No prefix is read; instead `constant` is used as the field length/element count. Pairs with `#[pack(length = constant)]`. `constant` can be any Solidity expression (e.g. `32`, `BLST.SIG_LENGTH`, `type(uint16).max`). For `bytes`/`string` fields the generated function reverts if fewer than `constant` bytes remain. |
| `#[unpack(method = "expr", length = constant)]` | Pass a pre-sliced buffer of exactly `constant` bytes to `expr`, reverting if fewer remain. The method returns just the field value (no bytes-consumed count); the macro advances `data` by `constant` bytes. Use for fixed-size fields decoded by a helper that does not follow the `(uint256, T)` unpack convention. Pairs with `#[pack(method = "expr", length = constant)]`. |
| `#[unpack(assert = "\|var\| { expr }")]` | Emit `require(expr)` immediately after the field is assigned to `result`, with `var` replaced by the field's local variable name. May appear multiple times. |
| `#[unpack(assert = "\|each var\| { expr }")]` | Assert a condition on each element of a container field. For **arrays**, `var` is replaced by the per-element local inside the decode loop. For **`bytes`/`string`/`bytesN`**, a post-decode loop iterates the bytes and binds `bytes1 _elem`; `var` is replaced by `_elem`. Not valid on non-container types. |

```solidity
/// #[unpack()]
struct Example {
    uint256 a;
    /// #[unpack(default)]
    uint256 ignored;
    /// #[unpack(method = "MyLib.decodeB")]
    MyType b;
    /// #[unpack(length = uint32)]
    bytes payload;
    /// #[unpack(length = uint32)]
    address[] allowList;
    /// #[unpack(length = SIG_LENGTH)]
    bytes signature;
}
```

#### Primitive field decoding

| Type | Decoding |
|---|---|
| Fixed-size elementary (`uint*`, `int*`, `address`, `bool`, `bytes1`–`bytes32`, …) | Read exact packed byte width; shift/mask as needed |
| `bytes` / `string` | Read length prefix then copy payload — prefix width overridable via `length = uintN`; no prefix via `length = constant` |
| Array | Read element count then decode each element in a loop — count width overridable via `length = uintN`; no prefix via `length = constant` |
| Custom struct/enum/UDVT | `unpack{TypeName}(data)` (must be in scope, and declared in the same contract) |
| Fixed-size array (`T[N]`) | **Error** — use a dynamic array or `#[unpack(method = "...")]` |
| Mapping | **Error** — must provide `#[unpack(default)]`; a custom method cannot work because mappings cannot live in memory or be assigned |
| Function | **Error** — must provide `#[unpack(method = "...")]` or `#[unpack(default)]` |

#### Zero-copy buffer handling — read carefully

The generated code operates **zero-copy on the input buffer**: rather than allocating a separate read cursor, it mutates `data` in place as each field is consumed. Internally, assembly is used to advance `data`'s memory pointer and overwrite its length word after every field read.

**Consequences:**
- `data` is **not safe to read after** calling an unpack function — its pointer and length have been modified to point at whatever bytes were not consumed.
- If you need the original buffer preserved, copy it before passing it in.`
- The one exception is `bytes`/`string` fields in the memory path: their payloads **are** copied into freshly allocated memory (`mcopy`), so the returned field values are independent of `data`.

> **EVM version requirement:** The memory path uses the `mcopy` opcode, which requires **Cancun** or later. Projects deriving `#[unpack()]` must set `evm_version = "cancun"` (or newer) in their `foundry.toml`.

### `#[fuzz(...)]`

Every struct that has both `#[pack]` and `#[unpack]` also gets a **fuzz factory**: a function that builds one valid value of the struct from a seed, for use by fuzz tests. No annotation is needed. `#[fuzz(...)]` only says what the factory cannot infer. On a struct that lacks either direction it has no effect, and is not reported.

```solidity
function fuzzHeader(uint256 seed) internal pure returns (Header memory x, uint256 next)
```

The factory is placed next to the struct's `pack` function, so it is declared wherever `pack` is: in the same contract or library, or at file level, where the `internal` keyword is omitted. It is `internal` and unused by the contract, so it adds nothing to deployed bytecode. Its name follows the `pack` function's: `packHeader` gives `fuzzHeader`, and `#[pack(name = "encodeHeader")]` gives `fuzzEncodeHeader`.

#### The stream

The factory draws from a stream of pseudo-random words, `next = uint256(keccak256(abi.encode(next)))`, starting from `seed`. It returns the advanced state as `next`, so factories can be chained: pass one's `next` to the next call to get an unrelated value.

#### What is built

| Field | Value |
|---|---|
| `bool`, `address`, `uintN`, `intN`, `bytesN` | A word from the stream, truncated to the type |
| Enum | A variant, chosen from the variants the enum has |
| `bytes` / `string` | Random bytes. The length is 0 to 40, unless `length` bounds it: `length = constant` is exact, and `length = uint8` / `int8` covers the whole range of the prefix. Wider prefixes still stop at 40 to keep values small |
| Array | Random elements, with the length chosen the same way |
| Struct | Built by that struct's own factory, so it needs one |
| Field skipped by both directions (`#[pack(ignore)]` and `#[unpack(default)]`) | Left at its default value |

#### Annotations

| Annotation | Effect |
|---|---|
| `#[fuzz(ignore)]` on a struct | The struct gets no factory. Structs that contain it then have to say how to build it, with `method` |
| `#[fuzz(method = "name")]` on a field | Build the field by calling `name(next)` instead of generated code. It is called with the stream already stepped, and returns the value and the advanced state, like a factory: `function name(uint256 seed) pure returns (T memory value, uint256 next)` |

A field needs `method` when its type is one the factory cannot build: a struct with no factory, a mapping, a function type, a fixed-point number, a fixed-size array, or a user-defined value type. It also needs one when `#[pack(method = ...)]` or `#[unpack(method = ...)]` handles it under `length = constant`: that length constrains the bytes of the method, not the field's value, so the factory cannot know what value fits it.

#### When a struct gets no factory

A struct is left without a factory when a field cannot be built and has no `method`, or when it contains a struct that has none. Each is reported on stderr, and the struct is otherwise unaffected:

```
warning: no fuzz factory for `Receipts`: it needs a factory for `Receipt`, which has none
```

A `method` that names a function that does not exist is reported by `solc`, against the `#[fuzz(method = ...)]` annotation that names it.

A field that `#[pack(ignore)]` or `#[unpack(default)]` skips may not have a `method`. It is not in the bytes, so a value built for it could not come back from a round trip, and the macro reports an error.

A call from one factory to another is qualified with the contract the callee is declared in, so a factory is only found from a contract that can see it, as with `pack` and `unpack`.

## Usage

Build `icm-macros` and point your Forge project at the resulting binary instead of `forge`:

```sh
cargo build --release
./target/release/icm-macros build --root path/to/project
./target/release/icm-macros test  --root path/to/project
```

All standard `forge` flags are supported. Two additional flags are available:

| Flag | Description |
|---|---|
| `--disable-macros` | Skip macro expansion and behave as a plain `forge` wrapper. |
| `--display <GLOB>` | Print macro-expanded sources matching `GLOB` to stdout and exit. `build` only. |

## Testing

### Unit tests

Tests use the `reforge::testing` utilities. Each macro has its own subdirectory under `testing/`:

```
testing/{macro}/
  source/      ← input .sol files with macro annotations
  expected/    ← pre-expanded .sol files to compare against
  mismatched/  ← written on failure; copy to expected/ to accept new output (gitignored)
  errors/      ← .sol files expected to cause the macro to error, each tested for a specific error message
```

Run the unit tests with:

```sh
cargo test
```

The snapshot tests only diff generated text, so also check that the fixtures still
compile:

```sh
./scripts/check_macro_fixtures.sh
```

When a snapshot test fails, the actual output is written to `mismatched/`. Inspect the diff, and if the new output is correct copy it to `expected/`:

```sh
mv testing/{macro}/mismatched/Foo.sol testing/{macro}/expected/Foo.sol
```