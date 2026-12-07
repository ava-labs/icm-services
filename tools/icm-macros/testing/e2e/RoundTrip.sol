pragma solidity ^0.8.30;

// #[pack()]
// #[unpack()]
struct Primitives {
    bool a;
    address b;
    uint32 c;
    int64 d;
    bytes16 e;
    bytes f;
    string g;
}

// #[pack()]
// #[unpack()]
struct Sizes {
    // #[pack(length=uint8)]
    // #[unpack(length=uint8)]
    bytes Bytes;
    // #[pack(length=uint16)]
    // #[unpack(length=uint16)]
    string String;
    // #[pack(length=uint32)]
    // #[unpack(length=uint32)]
    address[] Addresses;
    // #[pack(length=RoundTrip.PAIR_LENGTH)]
    // #[unpack(length=RoundTrip.PAIR_LENGTH)]
    address[] Pair;
    // #[pack(length=32, method="RoundTrip.reverseBytes")]
    // #[unpack(length=32, method="RoundTrip.reverseBytes")]
    // #[fuzz(method="RoundTrip.fuzzHash")]
    bytes ReverseHash;
}

// Signed length prefixes, read back as signed (so a negative length is rejected).
// #[pack()]
// #[unpack()]
struct SignedLengths {
    // #[pack(length=int8)]
    // #[unpack(length=int8)]
    bytes Small;
    // #[pack(length=int16)]
    // #[unpack(length=int16)]
    address[] Addresses;
}

// Types named like the locals of a factory, which it has to steer clear of.
// #[pack()]
// #[unpack()]
enum index0 {
    Left,
    Right,
    Both
}

// #[pack()]
// #[unpack()]
struct x {
    uint8 v;
}

// Arrays of `bytes` and of an enum, and the type names above.
// #[pack()]
// #[unpack()]
struct Awkward {
    x inner;
    index0[] picks;
    bytes[] blobs;
}

// #[pack(contract="RoundTrip")]
// #[unpack(contract="RoundTrip")]
enum Choice {
    First,
    Second
}

library RoundTrip {
    // #[pack()]
    // #[unpack(calldata, name="deserialize")]
    struct OtherPrimitives {
        // #[pack(ignore)]
        // #[unpack(default)]
        bool a;
        address b;
        uint32 c;
        int64 d;
        bytes16 e;
        bytes f;
        string g;
        Primitives[] primitives;
        Choice choice;
    }

    // #[pack()]
    // #[unpack(calldata)]
    struct Sizes {
        // #[pack(length=uint8)]
        // #[unpack(length=uint8)]
        bytes Bytes;
        // #[pack(length=uint16)]
        // #[unpack(length=uint16)]
        string String;
        // #[pack(length=uint32)]
        // #[unpack(length=uint32)]
        address[] Addresses;
        // #[pack(length=PAIR_LENGTH)]
        // #[unpack(length=PAIR_LENGTH)]
        address[] Pair;
        // #[pack(length=32, method="reverseBytes")]
        // #[unpack(length=32, method="reverseBytes")]
        // #[fuzz(method="fuzzHash")]
        bytes ReverseHash;
    }

    // #[pack()]
    // #[unpack(calldata)]
    struct SignedLengths {
        // #[pack(length=int8)]
        // #[unpack(length=int8)]
        bytes Small;
        // #[pack(length=int16)]
        // #[unpack(length=int16)]
        address[] Addresses;
    }

    uint256 internal constant PAIR_LENGTH = 2;

    /// The hash is always 32 bytes, the length the wire format fixes for it.
    function fuzzHash(uint256 seed) internal pure returns (bytes memory hash, uint256 next) {
        next = uint256(keccak256(abi.encode(seed)));
        hash = abi.encodePacked(next);
    }

    function reverseBytes(bytes memory reversed) public pure returns (bytes memory) {
        uint256 length = reversed.length;
        bytes memory res = new bytes(length);
        for (uint256 i = 0; i < length;) {
            res[length - 1 - i] = reversed[i];
            unchecked { ++i; }
        }
        return res;
    }
}