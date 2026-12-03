// (c) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem
pragma solidity 0.8.30;

import {TeleporterMessageReceipt} from "@teleporter/ITeleporterMessenger.sol";

/**
 * THIS IS AN EXAMPLE CONTRACT THAT USES UN-AUDITED CODE.
 * DO NOT USE THIS CODE IN PRODUCTION.
 */

// #[pack(contract="TeleporterV2Parsing", visibility="internal")]
// #[unpack(contract="TeleporterV2Parsing", visibility="internal", calldata)]
struct TeleporterMessageV2 {
    uint256 messageNonce;
    address originSenderAddress;
    // This is needed because we have an extra level of abstraction now. Before TeleporterMessenger was calling
    // WarpMessenger directly, so the `senderAddress` of the warp message was the address of the TeleporterMessenger contract.
    // Now, WarpAdapter is calling WarpMessenger, so the `originSenderAddress` of the warp message is the address of the WarpAdapter contract.
    address originTeleporterAddress;
    bytes32 destinationBlockchainID;
    address destinationAddress;
    uint256 requiredGasLimit;
    // #[pack(method="serializeAddresses")]
    // #[unpack(length="uint32")]
    address[] allowedRelayerAddresses;
    // #[pack(method="serializeTeleporterReceipts")]
    // #[unpack(method="parseTeleporterReceipts")]
    // #[fuzz(method="fuzzTeleporterReceipts")]
    TeleporterMessageReceipt[] receipts;
    bytes message;
}

// A domain type for the specific kind of ICM message TeleporterV2 expects
// #[pack(contract="TeleporterV2Parsing", visibility="internal")]
// #[unpack(contract="TeleporterV2Parsing", visibility="internal", calldata)]
struct TeleporterICMMessage {
    TeleporterMessageV2 message;
    // used to distinguish between mainnet and testnets
    uint32 sourceNetworkID;
    // The blockchain on which the message originated
    bytes32 sourceBlockchainID;
    // Arbitrary bytes that is used by receiving contracts to
    // authenticate this message.
    bytes attestation;
}

/**
 * @title ICMTeleporterV2
 * @notice Utility library for making TeleporterV2 work with ICM messages. Mainly (de)serialization
 */
library ICMTeleporterV2 {
    function parseTeleporterMessageV2(
        bytes calldata data
    ) public pure returns (TeleporterMessageV2 memory) {
        (, TeleporterMessageV2 memory result) = TeleporterV2Parsing.unpackTeleporterMessageV2(data);
        return result;
    }

    function parseTeleporterICMMessage(
        bytes calldata message
    ) public pure returns (TeleporterICMMessage memory) {
        (, TeleporterICMMessage memory result) =
            TeleporterV2Parsing.unpackTeleporterICMMessage(message);
        return result;
    }
}

library TeleporterV2Parsing {
    /**
     * @notice Parse a serialized array  of `TeleporterMessageReceipt` instances
     */
    function parseTeleporterReceipts(
        bytes calldata data
    ) public pure returns (uint256, TeleporterMessageReceipt[] memory) {
        // get the number of receipts
        uint32 numReceipts = uint32(bytes4(data[:4]));
        TeleporterMessageReceipt[] memory receipts = new TeleporterMessageReceipt[](numReceipts);
        uint256 offsetReceipts = 4;
        // parse the receipts
        for (uint256 i = 0; i < numReceipts;) {
            receipts[i] = TeleporterMessageReceipt({
                receivedMessageNonce: uint256(bytes32(data[offsetReceipts:offsetReceipts + 32])),
                relayerRewardAddress: address(
                    bytes20(data[offsetReceipts + 32:offsetReceipts + 52])
                )
            });
            offsetReceipts += 52;
            unchecked {
                ++i;
            }
        }
        return (offsetReceipts, receipts);
    }

    /**
     * @notice serialize an array of `TeleporterMessageReceipt` instances
     */
    function serializeTeleporterReceipts(
        TeleporterMessageReceipt[] memory receipts
    ) public pure returns (bytes memory) {
        bytes memory serialized = new bytes(receipts.length * 52);
        uint256 length = receipts.length;

        /* solhint-disable no-inline-assembly */
        assembly ("memory-safe") {
            let s := add(serialized, 0x20)
            let r := add(receipts, 0x20)
            for { let i := 0 } lt(i, length) { i := add(i, 1) } {
                // get the value at index number i
                let value := mload(r)
                mstore(s, mload(value))
                s := add(s, 32)
                // shift the address left 12 bytes
                mstore(s, shl(96, mload(add(value, 0x20))))
                s := add(s, 20)
                r := add(r, 32)
            }
        }
        /* solhint-enable no-inline-assembly */
        return abi.encodePacked(uint32(receipts.length), serialized);
    }

    /**
     * @notice serialize an array of `address` instances, prefixed with a uint32 count.
     * @dev Single linear pass over a preallocated buffer. Packing each element with
     * abi.encodePacked in a loop would re-copy the whole buffer per element.
     */
    function serializeAddresses(
        address[] memory addresses
    ) internal pure returns (bytes memory) {
        bytes memory serialized = new bytes(addresses.length * 20);
        /* solhint-disable no-inline-assembly */
        assembly ("memory-safe") {
            let s := add(serialized, 32)
            let r := add(addresses, 44)
            let l := mload(addresses)
            for { let i := 0 } lt(i, l) { i := add(i, 1) } {
                mstore(s, mload(r))
                s := add(s, 20)
                r := add(r, 32)
            }
        }
        /* solhint-enable no-inline-assembly */
        return abi.encodePacked(uint32(addresses.length), serialized);
    }

    /**
     * @notice Builds a pseudo-random list of receipts, for the generated `fuzzTeleporterMessageV2`.
     * It takes and returns the state of the pseudo-random stream, like a generated fuzz factory.
     * @dev Internal and unused outside of tests, so it adds nothing to the deployed bytecode.
     */
    function fuzzTeleporterReceipts(
        uint256 seed
    ) internal pure returns (TeleporterMessageReceipt[] memory receipts, uint256 next) {
        next = uint256(keccak256(abi.encode(seed)));
        receipts = new TeleporterMessageReceipt[](next % 5);
        for (uint256 i = 0; i < receipts.length;) {
            next = uint256(keccak256(abi.encode(next)));
            receipts[i].receivedMessageNonce = next;
            next = uint256(keccak256(abi.encode(next)));
            receipts[i].relayerRewardAddress = address(uint160(next));
            unchecked {
                ++i;
            }
        }
    }
}
