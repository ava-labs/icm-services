// (c) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem

pragma solidity 0.8.30;

import {TeleporterMessengerTest, TeleporterMessage} from "./TeleporterMessengerTest.t.sol";

enum FallbackReceiveAction {
    Fail,
    Succeed
}

contract FallbackReceiveApp {
    bytes32 public immutable sourceBlockchainID;
    address public immutable originSenderAddress;
    uint256 public nonce;

    constructor(
        bytes32 sourceBlockchainID_,
        address originSenderAddress_
    ) {
        sourceBlockchainID = sourceBlockchainID_;
        originSenderAddress = originSenderAddress_;
    }

    // solhint-disable-next-line no-complex-fallback, payable-fallback
    fallback(
        bytes calldata data
    ) external returns (bytes memory) {
        bytes4 selector = bytes4(data[:4]);
        // Check that the function selector was for receiveTeleporterMessage.
        require(
            selector == bytes4(keccak256("receiveTeleporterMessage(bytes32,address,bytes)")),
            "FallbackReceiveApp: Invalid selector"
        );

        (bytes32 sourceBlockchainID_, address originSenderAddress_, bytes memory message) =
            abi.decode(data[4:], (bytes32, address, bytes));

        require(
            sourceBlockchainID == sourceBlockchainID_, "FallbackReceiveApp: Invalid origin chain ID"
        );
        require(
            originSenderAddress == originSenderAddress_,
            "FallbackReceiveApp: Invalid origin sender address"
        );

        FallbackReceiveAction action = abi.decode(message, (FallbackReceiveAction));

        if (action == FallbackReceiveAction.Fail) {
            revert("FallbackReceiveApp: Fallback failed");
        } else if (action == FallbackReceiveAction.Succeed) {
            nonce++;
        } else {
            revert("FallbackReceiveApp: Invalid action");
        }

        return abi.encode(nonce);
    }
}

contract FallbackReceiveTest is TeleporterMessengerTest {
    FallbackReceiveApp public destinationContract;

    function setUp() public virtual override {
        TeleporterMessengerTest.setUp();
        destinationContract = new FallbackReceiveApp(DEFAULT_SOURCE_BLOCKCHAIN_ID, address(this));
    }

    function testFallbackSuccess() public {
        uint256 nonce = destinationContract.nonce();

        // Receive the message and check that message execution was successful.
        _receiveMessageAndCheckExecution(_createMessage(FallbackReceiveAction.Succeed), true);

        // Check that the nonce was incremented.
        assertEq(destinationContract.nonce(), nonce + 1);
    }

    function testFallbackFail() public {
        uint256 nonce = destinationContract.nonce();

        // Receive the message and check that message execution failed.
        _receiveMessageAndCheckExecution(_createMessage(FallbackReceiveAction.Fail), false);

        // Check that the nonce was not incremented.
        assertEq(destinationContract.nonce(), nonce);
    }

    function _createMessage(
        FallbackReceiveAction action
    ) private view returns (TeleporterMessage memory) {
        TeleporterMessage memory message =
            _createMockTeleporterMessage(_getNextMessageNonce(), abi.encode(action));
        message.destinationAddress = address(destinationContract);
        return message;
    }
}
