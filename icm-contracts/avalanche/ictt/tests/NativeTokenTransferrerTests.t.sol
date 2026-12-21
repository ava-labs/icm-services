// (c) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem

pragma solidity 0.8.30;

import {TokenTransferrerTest} from "./TokenTransferrerTests.t.sol";
import {INativeTokenTransferrer} from "../interfaces/INativeTokenTransferrer.sol";
import {INativeSendAndCallReceiver} from "../interfaces/INativeSendAndCallReceiver.sol";
import {SendTokensInput, SendAndCallInput} from "../interfaces/ITokenTransferrer.sol";

abstract contract NativeTokenTransferrerTest is TokenTransferrerTest {
    INativeTokenTransferrer public nativeTokenTransferrer;

    event Deposit(address indexed sender, uint256 amount);
    event Withdrawal(address indexed sender, uint256 amount);

    function _setUpExpectedSendAndCall(
        bytes32 sourceBlockchainID,
        OriginSenderInfo memory originInfo,
        address recipient,
        uint256 amount,
        bytes memory payload,
        uint256 gasLimit,
        bool expectSuccess
    ) internal virtual override {
        // Non-zero code length
        vm.etch(recipient, new bytes(1));

        bytes memory expectedCalldata = abi.encodeCall(
            INativeSendAndCallReceiver.receiveTokens,
            (
                sourceBlockchainID,
                originInfo.tokenTransferrerAddress,
                originInfo.senderAddress,
                payload
            )
        );
        if (expectSuccess) {
            vm.mockCall(recipient, amount, expectedCalldata, new bytes(0));
        } else {
            vm.mockCallRevert(recipient, amount, expectedCalldata, new bytes(0));
        }
        vm.expectCall(recipient, amount, uint64(gasLimit), expectedCalldata);

        if (expectSuccess) {
            vm.expectEmit(true, true, true, true, address(nativeTokenTransferrer));
            emit CallSucceeded(DEFAULT_RECIPIENT_CONTRACT_ADDRESS, amount);
        } else {
            _expectCallFailed(amount);
        }
    }

    function _setUpExpectedSendAndCallNoCode(
        address recipient,
        uint256 amount
    ) internal virtual override {
        // No code at target
        vm.etch(recipient, new bytes(0));

        _expectCallFailed(amount);
    }

    function _send(
        SendTokensInput memory input,
        uint256 amount
    ) internal virtual override {
        // solhint-disable-next-line check-send-result
        nativeTokenTransferrer.send{value: amount}(input);
    }

    function _sendAndCall(
        SendAndCallInput memory input,
        uint256 amount
    ) internal virtual override {
        nativeTokenTransferrer.sendAndCall{value: amount}(input);
    }

    // The call fails, and then the amount is sent to the fallback recipient.
    function _expectCallFailed(
        uint256 amount
    ) private {
        vm.expectEmit(true, true, true, true, address(nativeTokenTransferrer));
        emit CallFailed(DEFAULT_RECIPIENT_CONTRACT_ADDRESS, amount);

        vm.expectCall(DEFAULT_FALLBACK_RECIPIENT_ADDRESS, amount, new bytes(0));
    }
}
