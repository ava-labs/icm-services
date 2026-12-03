pragma solidity ^0.8.30;

import {Test} from "forge-std/Test.sol";
import {
    Awkward,
    Primitives,
    Sizes,
    RoundTrip,
    fuzzAwkward,
    fuzzPrimitives,
    fuzzSizes,
    packAwkward,
    packPrimitives,
    packSizes,
    unpackAwkward,
    unpackPrimitives,
    unpackSizes
} from "../RoundTrip.sol";

/// Runs each generated factory and checks that the value it builds is one the generated `pack`
/// accepts and that `unpack` reads back unchanged.
contract TestFuzzFactories is Test {
    function testFuzzPrimitives(uint256 seed) public pure {
        (Primitives memory built,) = fuzzPrimitives(seed);
        (uint256 read, Primitives memory unpacked) = unpackPrimitives(packPrimitives(built));
        assertEq(read, packPrimitives(built).length);
        assertEq(keccak256(abi.encode(unpacked)), keccak256(abi.encode(built)));
    }

    function testFuzzSizes(uint256 seed) public pure {
        (Sizes memory built,) = fuzzSizes(seed);
        (uint256 read, Sizes memory unpacked) = unpackSizes(packSizes(built));
        assertEq(read, packSizes(built).length);
        assertEq(keccak256(abi.encode(unpacked)), keccak256(abi.encode(built)));
    }

    function testFuzzLibrarySizes(uint256 seed) public pure {
        (RoundTrip.Sizes memory built,) = RoundTrip.fuzzSizes(seed);
        bytes memory data = RoundTrip.packSizes(built);
        (uint256 read, RoundTrip.Sizes memory unpacked) = RoundTrip.unpackSizes(data);
        assertEq(read, data.length);
        assertEq(keccak256(abi.encode(unpacked)), keccak256(abi.encode(built)));
    }

    function testFuzzOtherPrimitives(uint256 seed) public pure {
        (RoundTrip.OtherPrimitives memory built,) = RoundTrip.fuzzOtherPrimitives(seed);
        bytes memory data = RoundTrip.packOtherPrimitives(built);
        (uint256 read, RoundTrip.OtherPrimitives memory unpacked) = RoundTrip.deserialize(data);
        assertEq(read, data.length);
        assertEq(keccak256(abi.encode(unpacked)), keccak256(abi.encode(built)));
    }

    function testFuzzAwkward(uint256 seed) public pure {
        (Awkward memory built,) = fuzzAwkward(seed);
        (uint256 read, Awkward memory unpacked) = unpackAwkward(packAwkward(built));
        assertEq(read, packAwkward(built).length);
        assertEq(keccak256(abi.encode(unpacked)), keccak256(abi.encode(built)));
    }

    /// A factory hands back the advanced stream, so that calls can be chained, and a different
    /// seed gives a different value.
    function testFuzzStreamAdvances(uint256 seed) public pure {
        (Primitives memory first, uint256 next) = fuzzPrimitives(seed);
        (Primitives memory second,) = fuzzPrimitives(next);
        assertTrue(next != seed);
        assertTrue(keccak256(abi.encode(first)) != keccak256(abi.encode(second)));
    }
}