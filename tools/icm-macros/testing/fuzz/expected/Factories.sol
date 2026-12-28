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

function packMode(Mode obj) pure returns (bytes memory) {
    return abi.encodePacked(obj);
}

function unpackMode(bytes memory data) pure returns (uint256, Mode) {
    return (1, Mode(uint8(data[0])));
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

function packPrimitives(Primitives memory obj) pure returns (bytes memory) {
    return abi.encodePacked(
        abi.encodePacked(obj.flag),
        abi.encodePacked(obj.owner),
        abi.encodePacked(obj.count),
        abi.encodePacked(obj.delta),
        abi.encodePacked(obj.tag),
        abi.encodePacked(obj.payload.length, obj.payload),
        abi.encodePacked(bytes(obj.label).length, obj.label),
        packMode(obj.mode)
    );
}

function unpackPrimitives(bytes memory data) pure returns (uint256, Primitives memory) {
    /* solhint-disable no-inline-assembly */
    /* solhint-disable var-name-mixedcase */
    uint256 _initial_length;
    assembly { _initial_length := mload(data) }
    Primitives memory result;

    bool flag;
    assembly {
        flag := shr(248, mload(add(data, 32)))
    }
    assembly {
        let _data_new_len := sub(mload(data), 1)
        data := add(data, 1)
        mstore(data, _data_new_len)
    }
    result.flag = flag;
    address owner;
    assembly {
        owner := shr(96, mload(add(data, 32)))
    }
    assembly {
        let _data_new_len := sub(mload(data), 20)
        data := add(data, 20)
        mstore(data, _data_new_len)
    }
    result.owner = owner;
    uint32 count;
    assembly {
        count := shr(224, mload(add(data, 32)))
    }
    assembly {
        let _data_new_len := sub(mload(data), 4)
        data := add(data, 4)
        mstore(data, _data_new_len)
    }
    result.count = count;
    int64 delta;
    assembly {
        delta := sar(192, mload(add(data, 32)))
    }
    assembly {
        let _data_new_len := sub(mload(data), 8)
        data := add(data, 8)
        mstore(data, _data_new_len)
    }
    result.delta = delta;
    bytes16 tag;
    assembly {
        tag := and(mload(add(data, 32)), shl(128, not(0)))
    }
    assembly {
        let _data_new_len := sub(mload(data), 16)
        data := add(data, 16)
        mstore(data, _data_new_len)
    }
    result.tag = tag;
    bytes memory payload;
    {
        uint256 data_length;
        assembly { data_length := mload(add(data, 32)) }
        payload = new bytes(data_length);
        assembly {
            mcopy(add(payload, 32), add(data, 64), data_length)
            let _data_orig_len := mload(data)
            data := add(data, add(32, data_length))
            mstore(data, sub(_data_orig_len, add(32, data_length)))
        }
    }
    result.payload = payload;
    string memory label;
    {
        uint256 data_length;
        assembly { data_length := mload(add(data, 32)) }
        label = string(new bytes(data_length));
        assembly {
            mcopy(add(label, 32), add(data, 64), data_length)
            let _data_orig_len := mload(data)
            data := add(data, add(32, data_length))
            mstore(data, sub(_data_orig_len, add(32, data_length)))
        }
    }
    result.label = label;
    Mode mode;
    {
        uint256 _len_before;
        assembly { _len_before := mload(data) }
        uint256 read;
        (read, mode) = unpackMode(data);
        assembly {
            data := add(data, read)
            mstore(data, sub(_len_before, read))
        }
    }
    result.mode = mode;
    uint256 _final_length;
    assembly { _final_length := mload(data) }
    return (_initial_length - _final_length, result);
    /* solhint-enable no-inline-assembly */
    /* solhint-enable var-name-mixedcase */
}

function fuzzPrimitives(uint256 seed) pure returns (Primitives memory x, uint256 next) {
    next = seed;
    next = uint256(keccak256(abi.encode(next)));
    x.flag = (next & 1) == 1;
    next = uint256(keccak256(abi.encode(next)));
    x.owner = address(uint160(next));
    next = uint256(keccak256(abi.encode(next)));
    x.count = uint32(next);
    next = uint256(keccak256(abi.encode(next)));
    x.delta = int64(int256(next));
    next = uint256(keccak256(abi.encode(next)));
    x.tag = bytes16(bytes32(next));
    {
        next = uint256(keccak256(abi.encode(next)));
        bytes memory data0 = new bytes(next % 41);
        for (uint256 index0; index0 < data0.length;) {
            next = uint256(keccak256(abi.encode(next)));
            data0[index0] = bytes1(uint8(next));
            unchecked {
                ++index0;
            }
        }
        x.payload = data0;
    }
    {
        next = uint256(keccak256(abi.encode(next)));
        bytes memory data0 = new bytes(next % 41);
        for (uint256 index0; index0 < data0.length;) {
            next = uint256(keccak256(abi.encode(next)));
            data0[index0] = bytes1(uint8(next));
            unchecked {
                ++index0;
            }
        }
        x.label = string(data0);
    }
    next = uint256(keccak256(abi.encode(next)));
    x.mode = Mode(uint8(next % 3));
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

function packSizes(Sizes memory obj) pure returns (bytes memory) {
    /* solhint-disable var-name-mixedcase */

    require(obj.capped.length <= type(uint8).max, "packSizes: capped length exceeds uint8");
    require(obj.pair.length == (2), "packSizes: invalid pair length");
    bytes memory pair_bytes;
    require(obj.hash.length == (Lengths.HASH_LENGTH), "packSizes: invalid hash length");
    {
        uint256 pair_0_count = obj.pair.length;
        for (uint256 i_0 = 0; i_0 < pair_0_count;) {
            bytes memory pair_1_bytes;
            pair_1_bytes = abi.encodePacked(obj.pair[i_0]);
            pair_bytes = abi.encodePacked(pair_bytes, pair_1_bytes);
            unchecked {
                ++i_0;
            }
        }
    }
    return
        abi.encodePacked(abi.encodePacked(uint8(obj.capped.length), obj.capped), pair_bytes, abi.encodePacked(obj.hash));
    /* solhint-enable var-name-mixedcase */
}

function unpackSizes(bytes memory data) pure returns (uint256, Sizes memory) {
    /* solhint-disable no-inline-assembly */
    /* solhint-disable var-name-mixedcase */
    uint256 _initial_length;
    assembly { _initial_length := mload(data) }
    Sizes memory result;

    bytes memory capped;
    {
        uint256 data_length;
        assembly { data_length := shr(248, mload(add(data, 32))) }
        capped = new bytes(data_length);
        assembly {
            mcopy(add(capped, 32), add(data, 33), data_length)
            let _data_orig_len := mload(data)
            data := add(data, add(1, data_length))
            mstore(data, sub(_data_orig_len, add(1, data_length)))
        }
    }
    result.capped = capped;
    address[] memory pair;
    {
        uint256 length = 2;

        pair = new address[](length);
        for (uint256 i = 0; i < length;) {
            address pair_1;
            assembly {
                pair_1 := shr(96, mload(add(data, 32)))
            }
            assembly {
                let _data_new_len := sub(mload(data), 20)
                data := add(data, 20)
                mstore(data, _data_new_len)
            }
            pair[i] = pair_1;
            unchecked {
                ++i;
            }
        }
    }
    result.pair = pair;
    bytes memory hash;
    {
        uint256 length = Lengths.HASH_LENGTH;
        require(length <= data.length, "unpackSizes: data too short for hash");
        hash = new bytes(length);
        assembly {
            mcopy(add(hash, 32), add(data, 32), length)
            let _data_orig_len := mload(data)
            data := add(data, length)
            mstore(data, sub(_data_orig_len, length))
        }
    }
    result.hash = hash;
    uint256 _final_length;
    assembly { _final_length := mload(data) }
    return (_initial_length - _final_length, result);
    /* solhint-enable no-inline-assembly */
    /* solhint-enable var-name-mixedcase */
}

function fuzzSizes(uint256 seed) pure returns (Sizes memory x, uint256 next) {
    next = seed;
    {
        next = uint256(keccak256(abi.encode(next)));
        bytes memory data0 = new bytes(next % 256);
        for (uint256 index0; index0 < data0.length;) {
            next = uint256(keccak256(abi.encode(next)));
            data0[index0] = bytes1(uint8(next));
            unchecked {
                ++index0;
            }
        }
        x.capped = data0;
    }
    {
        address[] memory items0 = new address[]((2));
        for (uint256 index0; index0 < items0.length;) {
            next = uint256(keccak256(abi.encode(next)));
            items0[index0] = address(uint160(next));
            unchecked {
                ++index0;
            }
        }
        x.pair = items0;
    }
    {
        bytes memory data0 = new bytes((Lengths.HASH_LENGTH));
        for (uint256 index0; index0 < data0.length;) {
            next = uint256(keccak256(abi.encode(next)));
            data0[index0] = bytes1(uint8(next));
            unchecked {
                ++index0;
            }
        }
        x.hash = data0;
    }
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

function packMethodLength(MethodLength memory obj) pure returns (bytes memory) {
    return abi.encodePacked(packPadded(obj.padded));
}

function unpackMethodLength(bytes memory data) pure returns (uint256, MethodLength memory) {
    /* solhint-disable no-inline-assembly */
    /* solhint-disable var-name-mixedcase */
    uint256 _initial_length;
    assembly { _initial_length := mload(data) }
    MethodLength memory result;

    bytes memory padded;
    {
        uint256 length = 4;
        require(length <= data.length, "unpackMethodLength: data too short for padded");
        bytes memory _slice = new bytes(length);
        assembly { mcopy(add(_slice, 32), add(data, 32), length) }
        padded = unpackPadded(_slice);
        assembly {
            let _data_orig_len := mload(data)
            data := add(data, length)
            mstore(data, sub(_data_orig_len, length))
        }
    }
    result.padded = padded;
    uint256 _final_length;
    assembly { _final_length := mload(data) }
    return (_initial_length - _final_length, result);
    /* solhint-enable no-inline-assembly */
    /* solhint-enable var-name-mixedcase */
}

// Nested structs, arrays of structs and arrays of arrays.
// #[pack()]
// #[unpack()]
struct Nested {
    Primitives inner;
    Primitives[] list;
    uint256[][] matrix;
}

function packNested(Nested memory obj) pure returns (bytes memory) {
    /* solhint-disable var-name-mixedcase */

    bytes memory list_bytes;
    bytes memory matrix_bytes;
    {
        uint256 list_0_count = obj.list.length;
        list_bytes = abi.encodePacked(list_0_count);
        for (uint256 i_0 = 0; i_0 < list_0_count;) {
            bytes memory list_1_bytes;
            list_1_bytes = packPrimitives(obj.list[i_0]);
            list_bytes = abi.encodePacked(list_bytes, list_1_bytes);
            unchecked {
                ++i_0;
            }
        }
    }
    {
        uint256 matrix_0_count = obj.matrix.length;
        matrix_bytes = abi.encodePacked(matrix_0_count);
        for (uint256 i_0 = 0; i_0 < matrix_0_count;) {
            bytes memory matrix_1_bytes;

            uint256 matrix_1_count = obj.matrix[i_0].length;
            matrix_1_bytes = abi.encodePacked(matrix_1_count);
            for (uint256 i_1 = 0; i_1 < matrix_1_count;) {
                bytes memory matrix_2_bytes;
                matrix_2_bytes = abi.encodePacked(obj.matrix[i_0][i_1]);
                matrix_1_bytes = abi.encodePacked(matrix_1_bytes, matrix_2_bytes);
                unchecked {
                    ++i_1;
                }
            }
            matrix_bytes = abi.encodePacked(matrix_bytes, matrix_1_bytes);
            unchecked {
                ++i_0;
            }
        }
    }
    return abi.encodePacked(packPrimitives(obj.inner), list_bytes, matrix_bytes);
    /* solhint-enable var-name-mixedcase */
}

function unpackNested(bytes memory data) pure returns (uint256, Nested memory) {
    /* solhint-disable no-inline-assembly */
    /* solhint-disable var-name-mixedcase */
    uint256 _initial_length;
    assembly { _initial_length := mload(data) }
    Nested memory result;

    Primitives memory inner;
    {
        uint256 _len_before;
        assembly { _len_before := mload(data) }
        uint256 read;
        (read, inner) = unpackPrimitives(data);
        assembly {
            data := add(data, read)
            mstore(data, sub(_len_before, read))
        }
    }
    result.inner = inner;
    Primitives[] memory list;
    {
        uint256 length;
        assembly { length := mload(add(data, 32)) }
        assembly {
            let _data_new_len := sub(mload(data), 32)
            data := add(data, 32)
            mstore(data, _data_new_len)
        }
        list = new Primitives[](length);
        for (uint256 i = 0; i < length;) {
            Primitives memory list_1;
            {
                uint256 _len_before;
                assembly { _len_before := mload(data) }
                uint256 read;
                (read, list_1) = unpackPrimitives(data);
                assembly {
                    data := add(data, read)
                    mstore(data, sub(_len_before, read))
                }
            }
            list[i] = list_1;
            unchecked {
                ++i;
            }
        }
    }
    result.list = list;
    uint256[][] memory matrix;
    {
        uint256 length;
        assembly { length := mload(add(data, 32)) }
        assembly {
            let _data_new_len := sub(mload(data), 32)
            data := add(data, 32)
            mstore(data, _data_new_len)
        }
        matrix = new uint256[][](length);
        for (uint256 i = 0; i < length;) {
            uint256[] memory matrix_1;
            {
                uint256 length;
                assembly { length := mload(add(data, 32)) }
                assembly {
                    let _data_new_len := sub(mload(data), 32)
                    data := add(data, 32)
                    mstore(data, _data_new_len)
                }
                matrix_1 = new uint256[](length);
                for (uint256 i = 0; i < length;) {
                    uint256 matrix_1_2;
                    assembly {
                        matrix_1_2 := shr(0, mload(add(data, 32)))
                    }
                    assembly {
                        let _data_new_len := sub(mload(data), 32)
                        data := add(data, 32)
                        mstore(data, _data_new_len)
                    }
                    matrix_1[i] = matrix_1_2;
                    unchecked {
                        ++i;
                    }
                }
            }
            matrix[i] = matrix_1;
            unchecked {
                ++i;
            }
        }
    }
    result.matrix = matrix;
    uint256 _final_length;
    assembly { _final_length := mload(data) }
    return (_initial_length - _final_length, result);
    /* solhint-enable no-inline-assembly */
    /* solhint-enable var-name-mixedcase */
}

function fuzzNested(uint256 seed) pure returns (Nested memory x, uint256 next) {
    next = seed;
    (x.inner, next) = fuzzPrimitives(next);
    {
        next = uint256(keccak256(abi.encode(next)));
        Primitives[] memory items0 = new Primitives[](next % 41);
        for (uint256 index0; index0 < items0.length;) {
            (items0[index0], next) = fuzzPrimitives(next);
            unchecked {
                ++index0;
            }
        }
        x.list = items0;
    }
    {
        next = uint256(keccak256(abi.encode(next)));
        uint256[][] memory items0 = new uint256[][](next % 41);
        for (uint256 index0; index0 < items0.length;) {
            {
                next = uint256(keccak256(abi.encode(next)));
                uint256[] memory items1 = new uint256[](next % 41);
                for (uint256 index1; index1 < items1.length;) {
                    next = uint256(keccak256(abi.encode(next)));
                    items1[index1] = uint256(next);
                    unchecked {
                        ++index1;
                    }
                }
                items0[index0] = items1;
            }
            unchecked {
                ++index0;
            }
        }
        x.matrix = items0;
    }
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

function packWithCustom(WithCustom memory obj) pure returns (bytes memory) {
    return abi.encodePacked(abi.encodePacked(obj.nonce), packReceipts(obj.receipts));
}

function unpackWithCustom(bytes memory data) pure returns (uint256, WithCustom memory) {
    /* solhint-disable no-inline-assembly */
    /* solhint-disable var-name-mixedcase */
    uint256 _initial_length;
    assembly { _initial_length := mload(data) }
    WithCustom memory result;

    uint64 nonce;
    assembly {
        nonce := shr(192, mload(add(data, 32)))
    }
    assembly {
        let _data_new_len := sub(mload(data), 8)
        data := add(data, 8)
        mstore(data, _data_new_len)
    }
    result.nonce = nonce;
    Receipt[] memory receipts;
    {
        uint256 _len_before;
        assembly { _len_before := mload(data) }
        uint256 read;
        (read, receipts) = unpackReceipts(data);
        assembly {
            data := add(data, read)
            mstore(data, sub(_len_before, read))
        }
    }
    result.receipts = receipts;
    uint256 _final_length;
    assembly { _final_length := mload(data) }
    return (_initial_length - _final_length, result);
    /* solhint-enable no-inline-assembly */
    /* solhint-enable var-name-mixedcase */
}

function fuzzWithCustom(uint256 seed) pure returns (WithCustom memory x, uint256 next) {
    next = seed;
    next = uint256(keccak256(abi.encode(next)));
    x.nonce = uint64(next);
    next = uint256(keccak256(abi.encode(next)));
    (x.receipts, next) = fuzzReceipts(next);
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

function packUnbuildable(Unbuildable memory obj) pure returns (bytes memory) {
    return abi.encodePacked(abi.encodePacked(obj.nonce), packReceipts(obj.receipts));
}

function unpackUnbuildable(bytes memory data) pure returns (uint256, Unbuildable memory) {
    /* solhint-disable no-inline-assembly */
    /* solhint-disable var-name-mixedcase */
    uint256 _initial_length;
    assembly { _initial_length := mload(data) }
    Unbuildable memory result;

    uint64 nonce;
    assembly {
        nonce := shr(192, mload(add(data, 32)))
    }
    assembly {
        let _data_new_len := sub(mload(data), 8)
        data := add(data, 8)
        mstore(data, _data_new_len)
    }
    result.nonce = nonce;
    Receipt[] memory receipts;
    {
        uint256 _len_before;
        assembly { _len_before := mload(data) }
        uint256 read;
        (read, receipts) = unpackReceipts(data);
        assembly {
            data := add(data, read)
            mstore(data, sub(_len_before, read))
        }
    }
    result.receipts = receipts;
    uint256 _final_length;
    assembly { _final_length := mload(data) }
    return (_initial_length - _final_length, result);
    /* solhint-enable no-inline-assembly */
    /* solhint-enable var-name-mixedcase */
}

// A struct that builds on one that has no factory has none either.
// #[pack()]
// #[unpack()]
struct BuiltOnUnbuildable {
    Unbuildable inner;
}

function packBuiltOnUnbuildable(BuiltOnUnbuildable memory obj) pure returns (bytes memory) {
    return abi.encodePacked(packUnbuildable(obj.inner));
}

function unpackBuiltOnUnbuildable(bytes memory data) pure returns (uint256, BuiltOnUnbuildable memory) {
    /* solhint-disable no-inline-assembly */
    /* solhint-disable var-name-mixedcase */
    uint256 _initial_length;
    assembly { _initial_length := mload(data) }
    BuiltOnUnbuildable memory result;

    Unbuildable memory inner;
    {
        uint256 _len_before;
        assembly { _len_before := mload(data) }
        uint256 read;
        (read, inner) = unpackUnbuildable(data);
        assembly {
            data := add(data, read)
            mstore(data, sub(_len_before, read))
        }
    }
    result.inner = inner;
    uint256 _final_length;
    assembly { _final_length := mload(data) }
    return (_initial_length - _final_length, result);
    /* solhint-enable no-inline-assembly */
    /* solhint-enable var-name-mixedcase */
}

// Opted out of having a factory.
// #[pack()]
// #[unpack()]
// #[fuzz(ignore)]
struct Opaque {
    bytes data;
}

function packOpaque(Opaque memory obj) pure returns (bytes memory) {
    return abi.encodePacked(abi.encodePacked(obj.data.length, obj.data));
}

function unpackOpaque(bytes memory data) pure returns (uint256, Opaque memory) {
    /* solhint-disable no-inline-assembly */
    /* solhint-disable var-name-mixedcase */
    uint256 _initial_length;
    assembly { _initial_length := mload(data) }
    Opaque memory result;

    bytes memory data_;
    {
        uint256 data_length;
        assembly { data_length := mload(add(data, 32)) }
        data_ = new bytes(data_length);
        assembly {
            mcopy(add(data_, 32), add(data, 64), data_length)
            let _data_orig_len := mload(data)
            data := add(data, add(32, data_length))
            mstore(data, sub(_data_orig_len, add(32, data_length)))
        }
    }
    result.data = data_;
    uint256 _final_length;
    assembly { _final_length := mload(data) }
    return (_initial_length - _final_length, result);
    /* solhint-enable no-inline-assembly */
    /* solhint-enable var-name-mixedcase */
}

// A struct that has an ignored field type says how to build it.
// #[pack()]
// #[unpack()]
struct HoldsOpaque {
    // #[fuzz(method="fuzzOpaque")]
    Opaque inner;
    uint64 count;
}

function packHoldsOpaque(HoldsOpaque memory obj) pure returns (bytes memory) {
    return abi.encodePacked(packOpaque(obj.inner), abi.encodePacked(obj.count));
}

function unpackHoldsOpaque(bytes memory data) pure returns (uint256, HoldsOpaque memory) {
    /* solhint-disable no-inline-assembly */
    /* solhint-disable var-name-mixedcase */
    uint256 _initial_length;
    assembly { _initial_length := mload(data) }
    HoldsOpaque memory result;

    Opaque memory inner;
    {
        uint256 _len_before;
        assembly { _len_before := mload(data) }
        uint256 read;
        (read, inner) = unpackOpaque(data);
        assembly {
            data := add(data, read)
            mstore(data, sub(_len_before, read))
        }
    }
    result.inner = inner;
    uint64 count;
    assembly {
        count := shr(192, mload(add(data, 32)))
    }
    assembly {
        let _data_new_len := sub(mload(data), 8)
        data := add(data, 8)
        mstore(data, _data_new_len)
    }
    result.count = count;
    uint256 _final_length;
    assembly { _final_length := mload(data) }
    return (_initial_length - _final_length, result);
    /* solhint-enable no-inline-assembly */
    /* solhint-enable var-name-mixedcase */
}

function fuzzHoldsOpaque(uint256 seed) pure returns (HoldsOpaque memory x, uint256 next) {
    next = seed;
    next = uint256(keccak256(abi.encode(next)));
    (x.inner, next) = fuzzOpaque(next);
    next = uint256(keccak256(abi.encode(next)));
    x.count = uint64(next);
}

// Without that, no factory can be derived for it.
// #[pack()]
// #[unpack()]
struct HoldsOpaqueNoMethod {
    Opaque inner;
}

function packHoldsOpaqueNoMethod(HoldsOpaqueNoMethod memory obj) pure returns (bytes memory) {
    return abi.encodePacked(packOpaque(obj.inner));
}

function unpackHoldsOpaqueNoMethod(bytes memory data) pure returns (uint256, HoldsOpaqueNoMethod memory) {
    /* solhint-disable no-inline-assembly */
    /* solhint-disable var-name-mixedcase */
    uint256 _initial_length;
    assembly { _initial_length := mload(data) }
    HoldsOpaqueNoMethod memory result;

    Opaque memory inner;
    {
        uint256 _len_before;
        assembly { _len_before := mload(data) }
        uint256 read;
        (read, inner) = unpackOpaque(data);
        assembly {
            data := add(data, read)
            mstore(data, sub(_len_before, read))
        }
    }
    result.inner = inner;
    uint256 _final_length;
    assembly { _final_length := mload(data) }
    return (_initial_length - _final_length, result);
    /* solhint-enable no-inline-assembly */
    /* solhint-enable var-name-mixedcase */
}

library Wire {
    // A factory placed in a library.
    // #[pack()]
    // #[unpack()]
    struct Header {
        uint64 height;
        Mode mode;
    }

    function packHeader(Header memory obj) public pure returns (bytes memory) {
        return abi.encodePacked(abi.encodePacked(obj.height), packMode(obj.mode));
    }

    function unpackHeader(bytes memory data) public pure returns (uint256, Header memory) {
        /* solhint-disable no-inline-assembly */
        /* solhint-disable var-name-mixedcase */
        uint256 _initial_length;
        assembly { _initial_length := mload(data) }
        Header memory result;

        uint64 height;
        assembly {
            height := shr(192, mload(add(data, 32)))
        }
        assembly {
            let _data_new_len := sub(mload(data), 8)
            data := add(data, 8)
            mstore(data, _data_new_len)
        }
        result.height = height;
        Mode mode;
        {
            uint256 _len_before;
            assembly { _len_before := mload(data) }
            uint256 read;
            (read, mode) = unpackMode(data);
            assembly {
                data := add(data, read)
                mstore(data, sub(_len_before, read))
            }
        }
        result.mode = mode;
        uint256 _final_length;
        assembly { _final_length := mload(data) }
        return (_initial_length - _final_length, result);
        /* solhint-enable no-inline-assembly */
        /* solhint-enable var-name-mixedcase */
    }

    function fuzzHeader(uint256 seed) internal pure returns (Header memory x, uint256 next) {
        next = seed;
        next = uint256(keccak256(abi.encode(next)));
        x.height = uint64(next);
        next = uint256(keccak256(abi.encode(next)));
        x.mode = Mode(uint8(next % 3));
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

function packFileLevel(FileLevel memory obj) pure returns (bytes memory) {
    return abi.encodePacked(packKind(obj.kind), packKinds(obj.kinds));
}

function unpackFileLevel(bytes memory data) pure returns (uint256, FileLevel memory) {
    /* solhint-disable no-inline-assembly */
    /* solhint-disable var-name-mixedcase */
    uint256 _initial_length;
    assembly { _initial_length := mload(data) }
    FileLevel memory result;

    Kinds.Kind kind;
    {
        uint256 _len_before;
        assembly { _len_before := mload(data) }
        uint256 read;
        (read, kind) = unpackKind(data);
        assembly {
            data := add(data, read)
            mstore(data, sub(_len_before, read))
        }
    }
    result.kind = kind;
    Kinds.Kind[] memory kinds;
    {
        uint256 _len_before;
        assembly { _len_before := mload(data) }
        uint256 read;
        (read, kinds) = unpackKinds(data);
        assembly {
            data := add(data, read)
            mstore(data, sub(_len_before, read))
        }
    }
    result.kinds = kinds;
    uint256 _final_length;
    assembly { _final_length := mload(data) }
    return (_initial_length - _final_length, result);
    /* solhint-enable no-inline-assembly */
    /* solhint-enable var-name-mixedcase */
}

function fuzzFileLevel(uint256 seed) pure returns (FileLevel memory x, uint256 next) {
    next = seed;
    next = uint256(keccak256(abi.encode(next)));
    x.kind = Kinds.Kind(uint8(next % 3));
    {
        next = uint256(keccak256(abi.encode(next)));
        Kinds.Kind[] memory items0 = new Kinds.Kind[](next % 41);
        for (uint256 index0; index0 < items0.length;) {
            next = uint256(keccak256(abi.encode(next)));
            items0[index0] = Kinds.Kind(uint8(next % 3));
            unchecked {
                ++index0;
            }
        }
        x.kinds = items0;
    }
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

function packShadowedLength(ShadowedLength memory obj) pure returns (bytes memory) {
    require(obj.data.length == (seed), "packShadowedLength: invalid data length");
    return abi.encodePacked(abi.encodePacked(obj.data));
}

function unpackShadowedLength(bytes memory data) pure returns (uint256, ShadowedLength memory) {
    /* solhint-disable no-inline-assembly */
    /* solhint-disable var-name-mixedcase */
    uint256 _initial_length;
    assembly { _initial_length := mload(data) }
    ShadowedLength memory result;

    bytes memory data_;
    {
        uint256 length = seed;
        require(length <= data.length, "unpackShadowedLength: data too short for data_");
        data_ = new bytes(length);
        assembly {
            mcopy(add(data_, 32), add(data, 32), length)
            let _data_orig_len := mload(data)
            data := add(data, length)
            mstore(data, sub(_data_orig_len, length))
        }
    }
    result.data = data_;
    uint256 _final_length;
    assembly { _final_length := mload(data) }
    return (_initial_length - _final_length, result);
    /* solhint-enable no-inline-assembly */
    /* solhint-enable var-name-mixedcase */
}

function fuzzShadowedLength(uint256 seed_) pure returns (ShadowedLength memory x, uint256 next) {
    next = seed_;
    {
        bytes memory data0 = new bytes((seed));
        for (uint256 index0; index0 < data0.length;) {
            next = uint256(keccak256(abi.encode(next)));
            data0[index0] = bytes1(uint8(next));
            unchecked {
                ++index0;
            }
        }
        x.data = data0;
    }
}

// A struct whose nested struct has its factory in another contract calls it by that contract's
// name. This only builds where the contract inherits the other, as the pack function's own call
// does. The struct is declared before the one it calls, whose name has to be known by then.
contract Base {
    function packInner(Inner memory obj) public pure returns (bytes memory) {
        return abi.encodePacked(abi.encodePacked(obj.value));
    }

    function unpackInner(bytes memory data) public pure returns (uint256, Inner memory) {
        /* solhint-disable no-inline-assembly */
        /* solhint-disable var-name-mixedcase */
        uint256 _initial_length;
        assembly { _initial_length := mload(data) }
        Inner memory result;

        uint64 value;
        assembly {
            value := shr(192, mload(add(data, 32)))
        }
        assembly {
            let _data_new_len := sub(mload(data), 8)
            data := add(data, 8)
            mstore(data, _data_new_len)
        }
        result.value = value;
        uint256 _final_length;
        assembly { _final_length := mload(data) }
        return (_initial_length - _final_length, result);
        /* solhint-enable no-inline-assembly */
        /* solhint-enable var-name-mixedcase */
    }

    function fuzzInner(uint256 seed) internal pure returns (Inner memory x, uint256 next) {
        next = seed;
        next = uint256(keccak256(abi.encode(next)));
        x.value = uint64(next);
    }
}

contract Derived is Base {
    // #[pack()]
    // #[unpack()]
    struct Outer {
        Inner inner;
    }

    function packOuter(Outer memory obj) public pure returns (bytes memory) {
        return abi.encodePacked(packInner(obj.inner));
    }

    function unpackOuter(bytes memory data) public pure returns (uint256, Outer memory) {
        /* solhint-disable no-inline-assembly */
        /* solhint-disable var-name-mixedcase */
        uint256 _initial_length;
        assembly { _initial_length := mload(data) }
        Outer memory result;

        Inner memory inner;
        {
            uint256 _len_before;
            assembly { _len_before := mload(data) }
            uint256 read;
            (read, inner) = unpackInner(data);
            assembly {
                data := add(data, read)
                mstore(data, sub(_len_before, read))
            }
        }
        result.inner = inner;
        uint256 _final_length;
        assembly { _final_length := mload(data) }
        return (_initial_length - _final_length, result);
        /* solhint-enable no-inline-assembly */
        /* solhint-enable var-name-mixedcase */
    }

    function fuzzOuter(uint256 seed) internal pure returns (Outer memory x, uint256 next) {
        next = seed;
        (x.inner, next) = Base.fuzzInner(next);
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

library Merged {
    function packLeftPair(Left.Pair memory obj) public pure returns (bytes memory) {
        return abi.encodePacked(abi.encodePacked(obj.first));
    }

    function packRightPair(Right.Pair memory obj) public pure returns (bytes memory) {
        return abi.encodePacked(abi.encodePacked(obj.second));
    }

    function unpackLeftPair(bytes memory data) public pure returns (uint256, Left.Pair memory) {
        /* solhint-disable no-inline-assembly */
        /* solhint-disable var-name-mixedcase */
        uint256 _initial_length;
        assembly { _initial_length := mload(data) }
        Left.Pair memory result;

        uint64 first;
        assembly {
            first := shr(192, mload(add(data, 32)))
        }
        assembly {
            let _data_new_len := sub(mload(data), 8)
            data := add(data, 8)
            mstore(data, _data_new_len)
        }
        result.first = first;
        uint256 _final_length;
        assembly { _final_length := mload(data) }
        return (_initial_length - _final_length, result);
        /* solhint-enable no-inline-assembly */
        /* solhint-enable var-name-mixedcase */
    }

    function unpackRightPair(bytes memory data) public pure returns (uint256, Right.Pair memory) {
        /* solhint-disable no-inline-assembly */
        /* solhint-disable var-name-mixedcase */
        uint256 _initial_length;
        assembly { _initial_length := mload(data) }
        Right.Pair memory result;

        uint64 second;
        assembly {
            second := shr(192, mload(add(data, 32)))
        }
        assembly {
            let _data_new_len := sub(mload(data), 8)
            data := add(data, 8)
            mstore(data, _data_new_len)
        }
        result.second = second;
        uint256 _final_length;
        assembly { _final_length := mload(data) }
        return (_initial_length - _final_length, result);
        /* solhint-enable no-inline-assembly */
        /* solhint-enable var-name-mixedcase */
    }

    function fuzzLeftPair(uint256 seed) internal pure returns (Left.Pair memory x, uint256 next) {
        next = seed;
        next = uint256(keccak256(abi.encode(next)));
        x.first = uint64(next);
    }

    function fuzzRightPair(uint256 seed) internal pure returns (Right.Pair memory x, uint256 next) {
        next = seed;
        next = uint256(keccak256(abi.encode(next)));
        x.second = uint64(next);
    }
}

// A private function of a library cannot be called from the generated test, so it gets none.
// #[pack(contract="Sealed", visibility="private")]
// #[unpack(contract="Sealed", visibility="private")]
struct Hidden {
    uint64 value;
}

library Sealed {
    function packHidden(Hidden memory obj) private pure returns (bytes memory) {
        return abi.encodePacked(abi.encodePacked(obj.value));
    }

    function unpackHidden(bytes memory data) private pure returns (uint256, Hidden memory) {
        /* solhint-disable no-inline-assembly */
        /* solhint-disable var-name-mixedcase */
        uint256 _initial_length;
        assembly { _initial_length := mload(data) }
        Hidden memory result;

        uint64 value;
        assembly {
            value := shr(192, mload(add(data, 32)))
        }
        assembly {
            let _data_new_len := sub(mload(data), 8)
            data := add(data, 8)
            mstore(data, _data_new_len)
        }
        result.value = value;
        uint256 _final_length;
        assembly { _final_length := mload(data) }
        return (_initial_length - _final_length, result);
        /* solhint-enable no-inline-assembly */
        /* solhint-enable var-name-mixedcase */
    }

    function fuzzHidden(uint256 seed) internal pure returns (Hidden memory x, uint256 next) {
        next = seed;
        next = uint256(keccak256(abi.encode(next)));
        x.value = uint64(next);
    }
}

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
