// (c) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem

pragma solidity 0.8.30;

import {TeleporterMessengerTest, TeleporterMessage} from "./TeleporterMessengerTest.t.sol";
import {ITeleporterMessenger} from "../ITeleporterMessenger.sol";
import {ITeleporterReceiver} from "../ITeleporterReceiver.sol";

enum FlakyMessageReceiverAction {
    ReceiveMessage,
    RetryReceive
}

// A mock contract for testing retrying message execution.
// Any message delivered in block with an even timestamp will
// revert. Message delivered in block with an odd timestamp will succeed.
contract FlakyMessageReceiver is ITeleporterReceiver {
    address public immutable teleporterContract;
    string public latestMessage;
    bytes32 public latestMessageSenderSubnetID;
    address public latestMessageSenderAddress;

    constructor(
        address teleporterContractAddress
    ) {
        teleporterContract = teleporterContractAddress;
    }

    function receiveTeleporterMessage(
        bytes32 sourceBlockchainID,
        address originSenderAddress,
        bytes calldata messageBytes
    ) external {
        require(msg.sender == teleporterContract, "unauthorized");
        // Decode the payload to recover the action and corresponding function parameters
        (FlakyMessageReceiverAction action, bytes memory actionData) =
            abi.decode(messageBytes, (FlakyMessageReceiverAction, bytes));
        if (action == FlakyMessageReceiverAction.ReceiveMessage) {
            string memory message = abi.decode(actionData, (string));
            _receiveMessage(sourceBlockchainID, originSenderAddress, message);
        } else if (action == FlakyMessageReceiverAction.RetryReceive) {
            string memory message = abi.decode(actionData, (string));
            _retryReceive(sourceBlockchainID, originSenderAddress, message);
        } else {
            revert("invalid action");
        }
    }

    // Stores the message in this contract to be fetched by anyone.
    function _receiveMessage(
        bytes32 sourceBlockchainID,
        address originSenderAddress,
        string memory message
    ) internal {
        require(msg.sender == teleporterContract, "unauthorized");
        require(block.number % 2 != 0, "even block number");
        latestMessage = message;
        latestMessageSenderSubnetID = sourceBlockchainID;
        latestMessageSenderAddress = originSenderAddress;
    }

    // Tries to call the teleporterContract to receive a message, which should always fail.
    function _retryReceive(
        bytes32 sourceBlockchainID,
        address originSenderAddress,
        string memory message
    ) internal {
        require(msg.sender == teleporterContract, "unauthorized");
        require(block.number % 2 != 0, "even block number");

        ITeleporterMessenger messenger = ITeleporterMessenger(teleporterContract);
        messenger.receiveCrossChainMessage(0, address(42));
        latestMessage = message;
        latestMessageSenderSubnetID = sourceBlockchainID;
        latestMessageSenderAddress = originSenderAddress;
    }
}

contract RetryMessageExecutionTest is TeleporterMessengerTest {
    FlakyMessageReceiver public destinationContract;

    // The state of the contract gets reset before each
    // test is run, with the `setUp()` function being called
    // each time after deployment.
    function setUp() public virtual override {
        TeleporterMessengerTest.setUp();
        destinationContract = new FlakyMessageReceiver(address(teleporterMessenger));
    }

    function testSuccess() public {
        _successfullyRetryMessage();
    }

    function testExecutionFailsAgain() public {
        // First submit a message whose execution fails.
        (bytes32 sourceBlockchainID, TeleporterMessage memory message,) =
            _receiveFailedMessage(false);

        // Now retry it in another block with an even timestamp so that it fails again.
        vm.expectRevert(_formatTeleporterErrorMessage("retry execution failed"));
        teleporterMessenger.retryMessageExecution(sourceBlockchainID, message);
    }

    function testMessageHashNotFound() public {
        // Retrying a message that never was delivered should always fail.
        TeleporterMessage memory fakeMessage = _createMockTeleporterMessage(12345, new bytes(0));
        fakeMessage.destinationAddress = address(destinationContract);

        vm.expectRevert(_formatTeleporterErrorMessage("message not found"));
        teleporterMessenger.retryMessageExecution(DEFAULT_SOURCE_BLOCKCHAIN_ID, fakeMessage);
    }

    function testInvalidMessageHash() public {
        // First submit a message whose execution fails.
        (bytes32 sourceBlockchainID, TeleporterMessage memory message,) =
            _receiveFailedMessage(false);

        // Alter the message before retrying it.
        message.message = "altered message";
        vm.expectRevert(_formatTeleporterErrorMessage("invalid message hash"));
        teleporterMessenger.retryMessageExecution(sourceBlockchainID, message);
    }

    function testCanNotRetryAgainAfterSuccess() public {
        // Successfully retry a message execution.
        (bytes32 sourceBlockchainID, TeleporterMessage memory message) = _successfullyRetryMessage();

        // Now try again and make sure it's been cleared from state
        vm.expectRevert(_formatTeleporterErrorMessage("message not found"));
        teleporterMessenger.retryMessageExecution(sourceBlockchainID, message);
    }

    function testCanNotReceiveMessageWhileRetrying() public {
        // First submit a message whose execution fails.
        (bytes32 sourceBlockchainID, TeleporterMessage memory message,) =
            _receiveFailedMessage(true);

        // Now retry it within a block with an odd height, so that the destination contract goes
        // on to call the teleporter contract to receive a message.
        // It should still fail because it tries to re-enter the teleporter contract.
        vm.roll(13);
        vm.expectCall(
            address(teleporterMessenger),
            abi.encodeCall(ITeleporterMessenger.receiveCrossChainMessage, (0, address(42)))
        );
        vm.expectRevert(_formatTeleporterErrorMessage("retry execution failed"));
        teleporterMessenger.retryMessageExecution(sourceBlockchainID, message);
    }

    function testEOAFailsThenRetrySucceeds() public {
        (bytes32 sourceBlockchainID, address destinationAddress, TeleporterMessage memory message) =
            _receiveMessageSentToEOA();

        // Now mock a contract being deployed to the destination address. It will still return no
        // data from the method being called, but code (with non-zero length) exists at the address.
        vm.etch(destinationAddress, new bytes(10));

        // Retrying the message execution should not revert.
        teleporterMessenger.retryMessageExecution(sourceBlockchainID, message);
    }

    function testEOAFailsAgainOnRetry() public {
        (bytes32 sourceBlockchainID,, TeleporterMessage memory message) = _receiveMessageSentToEOA();

        // Retrying the message execution should revert since there is still no contract deployed
        // to the destination address.
        vm.expectRevert(_formatTeleporterErrorMessage("destination address has no code"));
        teleporterMessenger.retryMessageExecution(sourceBlockchainID, message);
    }

    function _receiveFailedMessage(
        bool retryReceive
    ) internal returns (bytes32, TeleporterMessage memory, string memory) {
        // Construct the mock message to be received.
        string memory messageString = "Testing successful message";
        FlakyMessageReceiverAction action;
        if (retryReceive) {
            action = FlakyMessageReceiverAction.RetryReceive;
        } else {
            action = FlakyMessageReceiverAction.ReceiveMessage;
        }
        TeleporterMessage memory messageToReceive =
            _createMockTeleporterMessage(42, abi.encode(action, abi.encode(messageString)));
        messageToReceive.destinationAddress = address(destinationContract);

        // Receive the message in a block with an even height.
        // The message should be successfully received, but its execution should fail.
        vm.roll(12);
        _receiveMessageAndCheckExecution(messageToReceive, false);

        // Check that the message execution didn't have any effect.
        assertEq(destinationContract.latestMessage(), "");
        assertEq(destinationContract.latestMessageSenderSubnetID(), bytes32(0));
        assertEq(destinationContract.latestMessageSenderAddress(), address(0));

        return (DEFAULT_SOURCE_BLOCKCHAIN_ID, messageToReceive, messageString);
    }

    function _successfullyRetryMessage() internal returns (bytes32, TeleporterMessage memory) {
        // First submit a message whose execution fails.
        (
            bytes32 sourceBlockchainID,
            TeleporterMessage memory message,
            string memory messageString
        ) = _receiveFailedMessage(false);

        // Now retry the message execution in a block with an odd height, which should succeed.
        vm.roll(13);
        vm.expectEmit(true, true, true, true, address(teleporterMessenger));
        emit MessageExecuted(
            teleporterMessenger.calculateMessageID(
                sourceBlockchainID, DEFAULT_DESTINATION_BLOCKCHAIN_ID, message.messageNonce
            ),
            sourceBlockchainID
        );
        teleporterMessenger.retryMessageExecution(sourceBlockchainID, message);

        // Check that the message had the proper affect on the destination contract.
        assertEq(destinationContract.latestMessage(), messageString);
        assertEq(destinationContract.latestMessageSenderSubnetID(), sourceBlockchainID);
        assertEq(destinationContract.latestMessageSenderAddress(), address(this));

        return (sourceBlockchainID, message);
    }
}
