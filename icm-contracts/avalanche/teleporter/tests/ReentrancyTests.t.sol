// (c) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem

pragma solidity 0.8.30;

import {
    TeleporterMessengerTest,
    TeleporterMessage,
    TeleporterMessageInput,
    TeleporterFeeInfo,
    IWarpMessenger
} from "./TeleporterMessengerTest.t.sol";
import {ITeleporterMessenger} from "../ITeleporterMessenger.sol";
import {ITeleporterReceiver} from "../ITeleporterReceiver.sol";
import {Address} from "@openzeppelin/contracts@5.1.0/utils/Address.sol";

// A fee asset that can make a call back to the contract collecting a fee, to attempt to re-enter
// the Teleporter contract in the middle of a send. A revert of that call is passed on.
contract ReentrantFeeAsset {
    mapping(address account => uint256 balance) public balanceOf;
    bytes public reentrantCall;

    function setReentrantCall(
        bytes memory reentrantCall_
    ) external {
        reentrantCall = reentrantCall_;
    }

    function transferFrom(
        address,
        address to,
        uint256 amount
    ) external returns (bool) {
        if (reentrantCall.length > 0) {
            Address.functionCall(msg.sender, reentrantCall);
        }
        balanceOf[to] += amount;
        return true;
    }
}

// A message receiver that makes the call given in the message back to the Teleporter contract
// that is delivering it, and records the result of that call.
contract ReentrantReceiver is ITeleporterReceiver {
    bool public callSucceeded;
    bytes public callResult;

    function receiveTeleporterMessage(
        bytes32,
        address,
        bytes calldata message
    ) external {
        // solhint-disable-next-line avoid-low-level-calls
        (callSucceeded, callResult) = msg.sender.call(message);
    }
}

// Checks that the functions of the Teleporter contract that send messages can not be entered
// while another one of them is running, and likewise for the functions that receive messages.
contract ReentrancyTest is TeleporterMessengerTest {
    string public constant SENDER_REENTRANCY = "ReentrancyGuards: sender reentrancy";
    string public constant RECEIVER_REENTRANCY = "ReentrancyGuards: receiver reentrancy";

    ReentrantFeeAsset public reentrantFeeAsset;
    ReentrantReceiver public reentrantReceiver;

    function setUp() public virtual override {
        TeleporterMessengerTest.setUp();
        reentrantFeeAsset = new ReentrantFeeAsset();
        reentrantReceiver = new ReentrantReceiver();

        // We have to mock the precompile call so that sending a message does not revert.
        vm.mockCall(
            WARP_PRECOMPILE_ADDRESS,
            abi.encode(IWarpMessenger.sendWarpMessage.selector),
            abi.encode(bytes32(0))
        );
    }

    /**
     * Sender reentrancy unit tests
     */
    function testSendWhileSending() public {
        _checkSenderReentrancyWhileSending(_sendCall());
    }

    function testRetrySendWhileSending() public {
        _checkSenderReentrancyWhileSending(
            abi.encodeCall(
                ITeleporterMessenger.retrySendCrossChainMessage,
                (_createMockTeleporterMessage(1, new bytes(0)))
            )
        );
    }

    function testAddFeeAmountWhileSending() public {
        _checkSenderReentrancyWhileSending(_addFeeAmountCall());
    }

    function testSendSpecifiedReceiptsWhileSending() public {
        _checkSenderReentrancyWhileSending(
            abi.encodeCall(
                ITeleporterMessenger.sendSpecifiedReceipts,
                (
                    DEFAULT_SOURCE_BLOCKCHAIN_ID,
                    new bytes32[](0),
                    TeleporterFeeInfo(address(0), 0),
                    new address[](0)
                )
            )
        );
    }

    function testSendWhileSendingSpecifiedReceipts() public {
        reentrantFeeAsset.setReentrantCall(_sendCall());

        vm.expectRevert(bytes(SENDER_REENTRANCY));
        teleporterMessenger.sendSpecifiedReceipts(
            DEFAULT_SOURCE_BLOCKCHAIN_ID,
            new bytes32[](0),
            TeleporterFeeInfo(address(reentrantFeeAsset), 1),
            new address[](0)
        );
    }

    function testSendWhileAddingFeeAmount() public {
        bytes32 messageID = teleporterMessenger.sendCrossChainMessage(_createMessageInput(1));
        reentrantFeeAsset.setReentrantCall(_sendCall());

        vm.expectRevert(bytes(SENDER_REENTRANCY));
        teleporterMessenger.addFeeAmount(messageID, address(reentrantFeeAsset), 1);
    }

    /**
     * Receiver reentrancy unit tests
     */
    function testReceiveWhileAddingFeeAmount() public {
        bytes32 messageID = teleporterMessenger.sendCrossChainMessage(_createMessageInput(1));
        reentrantFeeAsset.setReentrantCall(_receiveCall());

        vm.expectRevert(bytes(RECEIVER_REENTRANCY));
        teleporterMessenger.addFeeAmount(messageID, address(reentrantFeeAsset), 1);
    }

    function testReceiveWhileReceiving() public {
        _receiveMessageWithCall(_receiveCall());
        _checkReceiverReentrancy();
    }

    function testRetryMessageExecutionWhileReceiving() public {
        _receiveMessageWithCall(
            abi.encodeCall(
                ITeleporterMessenger.retryMessageExecution,
                (DEFAULT_SOURCE_BLOCKCHAIN_ID, _createMockTeleporterMessage(2, new bytes(0)))
            )
        );
        _checkReceiverReentrancy();
    }

    function testAddFeeAmountWhileReceiving() public {
        _receiveMessageWithCall(_addFeeAmountCall());
        _checkReceiverReentrancy();
    }

    function testReceiveWhileRetryingMessageExecution() public {
        TeleporterMessage memory messageToReceive = _createMockTeleporterMessage(1, _receiveCall());
        messageToReceive.destinationAddress = address(reentrantReceiver);

        // Deliver the message while there is no code at its destination, so that its execution
        // fails.
        bytes memory receiverCode = address(reentrantReceiver).code;
        vm.etch(address(reentrantReceiver), new bytes(0));
        _receiveMessageAndCheckExecution(messageToReceive, false);

        // Retry the execution of the message now that the receiver is in place.
        vm.etch(address(reentrantReceiver), receiverCode);
        teleporterMessenger.retryMessageExecution(DEFAULT_SOURCE_BLOCKCHAIN_ID, messageToReceive);
        _checkReceiverReentrancy();
    }

    // A message can be sent while another message is being received, since the sender and
    // receiver reentrancy guards are independent.
    function testSendWhileReceivingIsAllowed() public {
        uint256 messageNonce = teleporterMessenger.messageNonce();

        _receiveMessageWithCall(_sendCall());

        assertTrue(reentrantReceiver.callSucceeded());
        assertEq(teleporterMessenger.messageNonce(), messageNonce + 1);
    }

    // Sends a message whose fee asset makes the given call to the Teleporter contract while the
    // fee is being collected, and checks that the call is rejected as sender reentrancy.
    function _checkSenderReentrancyWhileSending(
        bytes memory reentrantCall
    ) private {
        reentrantFeeAsset.setReentrantCall(reentrantCall);

        vm.expectRevert(bytes(SENDER_REENTRANCY));
        teleporterMessenger.sendCrossChainMessage(_createMessageInput(1));
    }

    // Receives a message whose execution makes the given call to the Teleporter contract.
    function _receiveMessageWithCall(
        bytes memory reentrantCall
    ) private {
        TeleporterMessage memory messageToReceive = _createMockTeleporterMessage(1, reentrantCall);
        messageToReceive.destinationAddress = address(reentrantReceiver);
        _receiveMessageAndCheckExecution(messageToReceive, true);
    }

    // Checks that the call made by the receiver was rejected as receiver reentrancy.
    function _checkReceiverReentrancy() private view {
        assertFalse(reentrantReceiver.callSucceeded());
        assertEq(
            reentrantReceiver.callResult(),
            abi.encodeWithSignature("Error(string)", RECEIVER_REENTRANCY)
        );
    }

    // A message to send, with the given fee amount in the reentrant fee asset.
    function _createMessageInput(
        uint256 feeAmount
    ) private view returns (TeleporterMessageInput memory) {
        return TeleporterMessageInput({
            destinationBlockchainID: DEFAULT_SOURCE_BLOCKCHAIN_ID,
            destinationAddress: DEFAULT_DESTINATION_ADDRESS,
            feeInfo: TeleporterFeeInfo({
                feeTokenAddress: address(reentrantFeeAsset), amount: feeAmount
            }),
            requiredGasLimit: DEFAULT_REQUIRED_GAS_LIMIT,
            allowedRelayerAddresses: new address[](0),
            message: new bytes(0)
        });
    }

    // A call that sends a message with no fee, which succeeds unless it is rejected as reentrant.
    function _sendCall() private view returns (bytes memory) {
        return abi.encodeCall(ITeleporterMessenger.sendCrossChainMessage, (_createMessageInput(0)));
    }

    function _addFeeAmountCall() private view returns (bytes memory) {
        return abi.encodeCall(
            ITeleporterMessenger.addFeeAmount, (bytes32(0), address(reentrantFeeAsset), 1)
        );
    }

    function _receiveCall() private pure returns (bytes memory) {
        return abi.encodeCall(
            ITeleporterMessenger.receiveCrossChainMessage, (0, DEFAULT_RELAYER_REWARD_ADDRESS)
        );
    }
}
