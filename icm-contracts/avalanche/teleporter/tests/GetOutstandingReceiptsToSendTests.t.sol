// (c) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem

pragma solidity 0.8.30;

import {
    TeleporterMessengerTest,
    TeleporterMessage,
    TeleporterMessageInput,
    TeleporterFeeInfo,
    TeleporterMessageReceipt,
    IWarpMessenger
} from "./TeleporterMessengerTest.t.sol";

contract GetOutstandingReceiptsToSendTest is TeleporterMessengerTest {
    // getOutstandingReceipts to send is private to the teleporter contract, but we can test
    // its correctness by looking at the receipts included in messages that are submitted to be
    // sent. First, mock receiving 3 messages such that we have 3 outstanding receipts. Then, send
    // a message that should contain the receipts. Finally, send another message that should not
    // have any more receipts since they were included in the previous message.
    function testSuccess() public {
        bytes32 blockchainID =
            bytes32(hex"11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff");

        // Assemble mock receipt information that we will expect to be
        // included in a subsequent message sent to another chain.
        TeleporterMessageReceipt[] memory expectedReceipts = new TeleporterMessageReceipt[](3);
        expectedReceipts[0] =
            TeleporterMessageReceipt(13, 0xF1DFE63909C027Ed814Dd92C5a3644590abf4850);
        expectedReceipts[1] =
            TeleporterMessageReceipt(42, 0xF1DFE63909C027Ed814Dd92C5a3644590abf4850);
        expectedReceipts[2] =
            TeleporterMessageReceipt(94, 0xdc00AB1cF6942cE0891eF1AC5ff686833Fa0C542);

        // Mock receiving each of the messages corresponding to the receipts.
        _receiveMessagesForReceipts(blockchainID, expectedReceipts);

        // Now that we have "received" 3 mock messages, when we send a message back to the
        // other chain, we should expect to see the 3 receipts included in the message metadata.
        _sendMessageExpectingReceipts(blockchainID, expectedReceipts);

        // Submit another message to be sent to check that it does not contain any more receipts.
        _sendMessageExpectingReceipts(blockchainID, new TeleporterMessageReceipt[](0));
    }

    // Test that when there are more than the maximum limit of receipts to include in a message (5),
    // the first batch of receipts on the first outbound message has the maximum batch size, and
    // next contains the remaining receipts.
    function testExceedsLimit() public {
        bytes32 blockchainID =
            bytes32(hex"11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff");

        // Assemble mock receipt information that we will expect to be
        // included in a subsequent message sent to another chain.
        TeleporterMessageReceipt[] memory expectedReceiptsBatch1 = new TeleporterMessageReceipt[](5); // the limit of receipts per message is 5.
        expectedReceiptsBatch1[0] =
            TeleporterMessageReceipt(13, 0xF1DFE63909C027Ed814Dd92C5a3644590abf4850);
        expectedReceiptsBatch1[1] =
            TeleporterMessageReceipt(42, 0x52A258ED593C793251a89bfd36caE158EE9fC4F8);
        expectedReceiptsBatch1[2] =
            TeleporterMessageReceipt(94, 0xdc00AB1cF6942cE0891eF1AC5ff686833Fa0C542);
        expectedReceiptsBatch1[3] =
            TeleporterMessageReceipt(3, 0xdc00AB1cF6942cE0891eF1AC5ff686833Fa0C542);
        expectedReceiptsBatch1[4] =
            TeleporterMessageReceipt(53, 0xdc00AB1cF6942cE0891eF1AC5ff686833Fa0C542);

        TeleporterMessageReceipt[] memory expectedReceiptsBatch2 = new TeleporterMessageReceipt[](2); // the limit of receipts per message is 5.
        expectedReceiptsBatch2[0] =
            TeleporterMessageReceipt(75, 0xdc00AB1cF6942cE0891eF1AC5ff686833Fa0C542);
        expectedReceiptsBatch2[1] =
            TeleporterMessageReceipt(80, 0xdc00AB1cF6942cE0891eF1AC5ff686833Fa0C542);

        // Mock receiving each of the messages corresponding to the receipts.
        _receiveMessagesForReceipts(blockchainID, expectedReceiptsBatch1);
        _receiveMessagesForReceipts(blockchainID, expectedReceiptsBatch2);

        // Now that we have "received" 7 mock messages, when we send a message back to the
        // other chain, we should expect to see the 5 receipts included in the message metadata because
        // that is the max receipt batch size limit.
        _sendMessageExpectingReceipts(blockchainID, expectedReceiptsBatch1);

        // Submit another message to be sent to check that it contains the remaining 2 receipts to be sent.
        _sendMessageExpectingReceipts(blockchainID, expectedReceiptsBatch2);
    }

    // Mocks receiving, from the given blockchain, each of the messages that the receipts are for.
    function _receiveMessagesForReceipts(
        bytes32 blockchainID,
        TeleporterMessageReceipt[] memory receipts
    ) private {
        for (uint256 i; i < receipts.length; ++i) {
            _receiveTestMessage(
                blockchainID,
                receipts[i].receivedMessageNonce,
                receipts[i].relayerRewardAddress,
                new TeleporterMessageReceipt[](0)
            );
        }
    }

    // Sends a message to the given blockchain, and checks that it carries exactly the given
    // receipts.
    function _sendMessageExpectingReceipts(
        bytes32 blockchainID,
        TeleporterMessageReceipt[] memory expectedReceipts
    ) private {
        TeleporterMessage memory expectedMessage =
            _createMockTeleporterMessage(_getNextMessageNonce(), hex"deadbeef");
        expectedMessage.receipts = expectedReceipts;
        expectedMessage.destinationBlockchainID = blockchainID;
        bytes32 expectedMessageID = teleporterMessenger.calculateMessageID(
            DEFAULT_DESTINATION_BLOCKCHAIN_ID, blockchainID, expectedMessage.messageNonce
        );
        TeleporterFeeInfo memory feeInfo = TeleporterFeeInfo(address(0), 0);
        TeleporterMessageInput memory messageInput = TeleporterMessageInput({
            destinationBlockchainID: blockchainID,
            destinationAddress: expectedMessage.destinationAddress,
            feeInfo: feeInfo,
            requiredGasLimit: expectedMessage.requiredGasLimit,
            allowedRelayerAddresses: expectedMessage.allowedRelayerAddresses,
            message: expectedMessage.message
        });

        vm.mockCall(
            WARP_PRECOMPILE_ADDRESS,
            abi.encode(IWarpMessenger.sendWarpMessage.selector),
            abi.encode(expectedMessageID)
        );

        // Expect the exact message to be passed to the precompile.
        vm.expectCall(
            WARP_PRECOMPILE_ADDRESS,
            abi.encodeCall(IWarpMessenger.sendWarpMessage, (abi.encode(expectedMessage)))
        );

        // Expect the SendCrossChainMessage event to be emitted.
        vm.expectEmit(true, true, true, true, address(teleporterMessenger));
        emit SendCrossChainMessage(expectedMessageID, blockchainID, expectedMessage, feeInfo);

        teleporterMessenger.sendCrossChainMessage(messageInput);
    }
}
