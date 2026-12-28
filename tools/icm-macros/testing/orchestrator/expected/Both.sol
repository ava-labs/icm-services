pragma solidity ^0.8.30;

library Messages {
    // #[pack()]
    // #[unpack()]
    enum Kind {
        First,
        Second
    }

    // #[pack(name="encodeHeader", visibility="internal")]
    // #[unpack(name="decodeHeader", visibility="internal", calldata)]
    struct Header {
        uint64 height;
        Kind kind;
        // #[pack(ignore)]
        // #[unpack(default)]
        bytes cache;
        // #[pack(method="encodeTag")]
        // #[unpack(method="decodeTag")]
        // #[fuzz(method="fuzzTag")]
        bytes4 tag;
        // #[pack(length=uint8)]
        // #[unpack(length=uint8)]
        bytes payload;
    }

    function encodeTag(bytes4 tag) internal pure returns (bytes memory) {
        return abi.encodePacked(tag);
    }

    function decodeTag(bytes memory data) internal pure returns (uint256, bytes4) {
        return (4, bytes4(data));
    }

    function fuzzTag(uint256 seed) internal pure returns (bytes4 tag, uint256 next) {
        next = seed;
        tag = bytes4(bytes32(next));
    }

    function encodeHeader(Header memory obj) internal pure returns (bytes memory) {
        require(obj.payload.length <= type(uint8).max, "encodeHeader: payload length exceeds uint8");
        return abi.encodePacked(
            abi.encodePacked(obj.height),
            packKind(obj.kind),
            encodeTag(obj.tag),
            abi.encodePacked(uint8(obj.payload.length), obj.payload)
        );
    }

    function packKind(Kind obj) public pure returns (bytes memory) {
        return abi.encodePacked(obj);
    }

    function decodeHeader(bytes calldata data) internal pure returns (uint256, Header memory) {
        /* solhint-disable var-name-mixedcase */
        uint256 _initial_length = data.length;
        Header memory result;

        uint64 height = uint64(bytes8(data[0:8]));
        data = data[8:];
        result.height = height;
        Kind kind;
        {
            uint256 read;
            (read, kind) = unpackKind(data);
            data = data[read:];
        }
        result.kind = kind;
        bytes4 tag;
        {
            uint256 read;
            (read, tag) = decodeTag(data);
            data = data[read:];
        }
        result.tag = tag;
        bytes memory payload;
        {
            uint256 length = uint256(uint8(bytes1(data[0:1])));
            payload = bytes(data[1:length + 1]);
            data = data[1 + length:];
        }
        result.payload = payload;

        return (_initial_length - data.length, result);
        /* solhint-enable var-name-mixedcase */
    }

    function unpackKind(bytes memory data) public pure returns (uint256, Kind) {
        return (1, Kind(uint8(data[0])));
    }

    function fuzzEncodeHeader(uint256 seed) internal pure returns (Header memory x, uint256 next) {
        next = seed;
        next = uint256(keccak256(abi.encode(next)));
        x.height = uint64(next);
        next = uint256(keccak256(abi.encode(next)));
        x.kind = Kind(uint8(next % 2));
        next = uint256(keccak256(abi.encode(next)));
        (x.tag, next) = fuzzTag(next);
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
            x.payload = data0;
        }
    }
}
