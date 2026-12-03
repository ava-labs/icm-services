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
}