pragma solidity ^0.8.30;

library Lengths {
    uint256 internal constant HASH_LENGTH = 32;
}

// #[pack()]
// #[unpack()]
enum Mode {
    First,
    Second,
    Third
}

// Every primitive kind, a dynamic value of each sort, and an enum.
// #[pack()]
// #[unpack()]
struct Primitives {
    bool flag;
    address owner;
    uint32 count;
    int64 delta;
    bytes16 tag;
    bytes payload;
    string label;
    Mode mode;
}

// Lengths that the factory has to respect.
// #[pack()]
// #[unpack()]
struct Sizes {
    // #[pack(length=uint8)]
    // #[unpack(length=uint8)]
    bytes capped;
    // #[pack(length=2)]
    // #[unpack(length=2)]
    address[] pair;
    // #[pack(length=Lengths.HASH_LENGTH)]
    // #[unpack(length=Lengths.HASH_LENGTH)]
    bytes hash;
}

// A constant length on a field that a method handles constrains the bytes of the method, not the
// value of the field, so no factory can be derived unless the field names a fuzz method.
// #[pack()]
// #[unpack()]
struct MethodLength {
    // #[pack(method="packPadded")]
    // #[unpack(length=4, method="unpackPadded")]
    bytes padded;
}

// Nested structs, arrays of structs and arrays of arrays.
// #[pack()]
// #[unpack()]
struct Nested {
    Primitives inner;
    Primitives[] list;
    uint256[][] matrix;
}

struct Receipt {
    uint256 id;
}

// A field of a type with no macros, built by a hand-written factory, and a field that never
// reaches the wire.
// #[pack()]
// #[unpack()]
struct WithCustom {
    uint64 nonce;
    // #[pack(method="packReceipts")]
    // #[unpack(method="unpackReceipts")]
    // #[fuzz(method="fuzzReceipts")]
    Receipt[] receipts;
    // #[pack(ignore)]
    // #[unpack(default)]
    bytes cache;
}

// The same, without the factory for `receipts`: no factory can be derived for this struct.
// #[pack()]
// #[unpack()]
struct Unbuildable {
    uint64 nonce;
    // #[pack(method="packReceipts")]
    // #[unpack(method="unpackReceipts")]
    Receipt[] receipts;
}

// A struct that builds on one that has no factory has none either.
// #[pack()]
// #[unpack()]
struct BuiltOnUnbuildable {
    Unbuildable inner;
}

// Opted out of having a factory.
// #[pack()]
// #[unpack()]
// #[fuzz(ignore)]
struct Opaque {
    bytes data;
}

// A struct that has an ignored field type says how to build it.
// #[pack()]
// #[unpack()]
struct HoldsOpaque {
    // #[fuzz(method="fuzzOpaque")]
    Opaque inner;
    uint64 count;
}

// Without that, no factory can be derived for it.
// #[pack()]
// #[unpack()]
struct HoldsOpaqueNoMethod {
    Opaque inner;
}

library Wire {
    // A factory placed in a library.
    // #[pack()]
    // #[unpack()]
    struct Header {
        uint64 height;
        Mode mode;
    }
}

library Kinds {
    enum Kind {
        A,
        B,
        C
    }

}

function packKind(Kinds.Kind kind) pure returns (bytes memory) {
    return abi.encodePacked(kind);
}

function unpackKind(bytes memory data) pure returns (uint256, Kinds.Kind) {
    return (1, Kinds.Kind(uint8(data[0])));
}

function packKinds(Kinds.Kind[] memory kinds) pure returns (bytes memory) {
    return abi.encodePacked(kinds.length);
}

function unpackKinds(bytes memory data) pure returns (uint256, Kinds.Kind[] memory) {
    return (data.length, new Kinds.Kind[](0));
}

// Types declared in a library are named by it from a factory at file level.
// #[pack()]
// #[unpack()]
struct FileLevel {
    // #[pack(method="packKind")]
    // #[unpack(method="unpackKind")]
    Kinds.Kind kind;
    // #[pack(method="packKinds")]
    // #[unpack(method="unpackKinds")]
    Kinds.Kind[] kinds;
}

uint256 constant seed = 3;

// A constant length named like a parameter of the factory, which the factory steers clear of.
// #[pack()]
// #[unpack()]
struct ShadowedLength {
    // #[pack(length=seed)]
    // #[unpack(length=seed)]
    bytes data;
}

// A struct whose nested struct has its factory in another contract calls it by that contract's
// name. This only builds where the contract inherits the other, as the pack function's own call
// does. The struct is declared before the one it calls, whose name has to be known by then.
contract Base {}

contract Derived is Base {
    // #[pack()]
    // #[unpack()]
    struct Outer {
        Inner inner;
    }
}

// #[pack(contract="Base")]
// #[unpack(contract="Base")]
struct Inner {
    uint64 value;
}

// Two structs of the same name, packed into one library under different names. Their factories
// follow the names of their pack functions.
library Left {
    // #[pack(contract="Merged", name="packLeftPair")]
    // #[unpack(contract="Merged", name="unpackLeftPair")]
    struct Pair {
        uint64 first;
    }
}

library Right {
    // #[pack(contract="Merged", name="packRightPair")]
    // #[unpack(contract="Merged", name="unpackRightPair")]
    struct Pair {
        uint64 second;
    }
}

library Merged {}

// A private function of a library cannot be called from the generated test, so it gets none.
// #[pack(contract="Sealed", visibility="private")]
// #[unpack(contract="Sealed", visibility="private")]
struct Hidden {
    uint64 value;
}

library Sealed {}

function fuzzOpaque(uint256 seed) pure returns (Opaque memory opaque, uint256 next) {
    next = seed;
    opaque.data = abi.encodePacked(next);
}

function packPadded(bytes memory padded) pure returns (bytes memory) {
    return abi.encodePacked(padded.length, padded);
}

function unpackPadded(bytes memory data) pure returns (bytes memory) {
    return data;
}

function packReceipts(Receipt[] memory receipts) pure returns (bytes memory) {
    return abi.encodePacked(receipts.length);
}

function unpackReceipts(bytes memory data) pure returns (uint256, Receipt[] memory) {
    return (data.length, new Receipt[](0));
}

function fuzzReceipts(uint256 seed) pure returns (Receipt[] memory receipts, uint256 next) {
    next = seed;
    receipts = new Receipt[](1);
    receipts[0].id = next;
}