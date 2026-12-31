// (c) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem

pragma solidity 0.8.30;

import {
    TeleporterMessengerTest,
    TeleporterMessage,
    WarpMessage
} from "./TeleporterMessengerTest.t.sol";
import {FlakyMessageReceiver} from "./RetryMessageExecutionTests.t.sol";

contract HandleInitialMessageExecutionTest is TeleporterMessengerTest {
    FlakyMessageReceiver public destinationContract;

    // The state of the contract gets reset before each
    // test is run, with the `setUp()` function being called
    // each time after deployment.
    function setUp() public virtual override {
        TeleporterMessengerTest.setUp();
        destinationContract = new FlakyMessageReceiver(address(teleporterMessenger));
    }

    function testSuccess() public {
        string memory messageString = "Testing successful message";
        TeleporterMessage memory messageToReceive = _createMessage(messageString);

        // Receive the message in a block with an odd number, which the destination contract
        // accepts, and check that message execution was successful.
        vm.roll(13);
        _receiveMessageAndCheckExecution(messageToReceive, true);

        // Check that the message had the proper affect on the destination contract.
        assertEq(destinationContract.latestMessage(), messageString);
        assertEq(destinationContract.latestMessageSenderSubnetID(), DEFAULT_SOURCE_BLOCKCHAIN_ID);
        assertEq(destinationContract.latestMessageSenderAddress(), address(this));
    }

    function testInsufficientGasProvided() public {
        // Construct the mock message to be received.
        TeleporterMessage memory messageToReceive = _createMessage("Testing successful message");
        messageToReceive.requiredGasLimit = type(uint256).max;
        WarpMessage memory warpMessage =
            _createDefaultWarpMessage(DEFAULT_SOURCE_BLOCKCHAIN_ID, abi.encode(messageToReceive));

        // Mock the call to the warp precompile to get the message.
        _setUpSuccessGetVerifiedWarpMessageMock(0, warpMessage);

        // Receive the message.
        vm.expectRevert(_formatTeleporterErrorMessage("insufficient gas"));
        teleporterMessenger.receiveCrossChainMessage(0, DEFAULT_RELAYER_REWARD_ADDRESS);
    }

    function _createMessage(
        string memory messageString
    ) private view returns (TeleporterMessage memory) {
        TeleporterMessage memory message =
            _createMockTeleporterMessage(42, abi.encode(messageString));
        message.destinationAddress = address(destinationContract);
        return message;
    }
}
