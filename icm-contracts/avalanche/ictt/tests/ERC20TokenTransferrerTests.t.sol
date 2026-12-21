// (c) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem

pragma solidity 0.8.30;

import {TokenTransferrerTest} from "./TokenTransferrerTests.t.sol";
import {IERC20TokenTransferrer} from "../interfaces/IERC20TokenTransferrer.sol";
import {IERC20SendAndCallReceiver} from "../interfaces/IERC20SendAndCallReceiver.sol";
import {SendTokensInput, SendAndCallInput} from "../interfaces/ITokenTransferrer.sol";
import {IERC20Errors} from "@openzeppelin/contracts@5.1.0/interfaces/draft-IERC6093.sol";

abstract contract ERC20TokenTransferrerTest is TokenTransferrerTest {
    IERC20TokenTransferrer public erc20TokenTransferrer;

    function testSendNoAllowance() public {
        uint256 amount = 2e15;

        SendTokensInput memory input = _createDefaultSendTokensInput();
        _setUpRegisteredRemote(
            input.destinationBlockchainID, input.destinationTokenTransferrerAddress, 0
        );
        vm.expectRevert(
            abi.encodeWithSelector(
                IERC20Errors.ERC20InsufficientAllowance.selector, erc20TokenTransferrer, 0, amount
            )
        );
        _send(input, amount);
    }

    function testSendAndCallNoAllowance() public {
        uint256 amount = 2e15;

        SendAndCallInput memory input = _createDefaultSendAndCallInput();
        _setUpRegisteredRemote(
            input.destinationBlockchainID, input.destinationTokenTransferrerAddress, 0
        );
        vm.expectRevert(
            abi.encodeWithSelector(
                IERC20Errors.ERC20InsufficientAllowance.selector, erc20TokenTransferrer, 0, amount
            )
        );
        _sendAndCall(input, amount);
    }

    function _setUpExpectedSendAndCall(
        bytes32 sourceBlockchainID,
        OriginSenderInfo memory originInfo,
        address recipient,
        uint256 amount,
        bytes memory payload,
        uint256 gasLimit,
        bool expectSuccess
    ) internal virtual override {
        _expectRecipientApproval(amount);

        // Non-zero code length
        vm.etch(recipient, new bytes(1));

        bytes memory expectedCalldata = abi.encodeCall(
            IERC20SendAndCallReceiver.receiveTokens,
            (
                sourceBlockchainID,
                originInfo.tokenTransferrerAddress,
                originInfo.senderAddress,
                _erc20TokenAddress(),
                amount,
                payload
            )
        );
        if (expectSuccess) {
            vm.mockCall(recipient, expectedCalldata, new bytes(0));
        } else {
            vm.mockCallRevert(recipient, expectedCalldata, new bytes(0));
        }
        vm.expectCall(recipient, 0, uint64(gasLimit), expectedCalldata);

        // Then recipient contract approval is reset
        _expectRecipientApproval(0);

        if (expectSuccess) {
            vm.expectEmit(true, true, true, true, address(erc20TokenTransferrer));
            emit CallSucceeded(DEFAULT_RECIPIENT_CONTRACT_ADDRESS, amount);
        } else {
            _expectCallFailed(amount);
        }
    }

    function _setUpExpectedSendAndCallNoCode(
        address recipient,
        uint256 amount
    ) internal virtual override {
        _expectRecipientApproval(amount);

        // No code at target
        vm.etch(recipient, new bytes(0));

        // Then recipient contract approval is reset
        _expectRecipientApproval(0);

        _expectCallFailed(amount);
    }

    function _send(
        SendTokensInput memory input,
        uint256 amount
    ) internal virtual override {
        // solhint-disable-next-line check-send-result
        erc20TokenTransferrer.send(input, amount);
    }

    function _sendAndCall(
        SendAndCallInput memory input,
        uint256 amount
    ) internal virtual override {
        erc20TokenTransferrer.sendAndCall(input, amount);
    }

    // The ERC20 token that the token transferrer under test pays out to recipients.
    function _erc20TokenAddress() internal view virtual returns (address);

    // The token transferrer sets the amount the recipient contract may spend of its tokens.
    function _expectRecipientApproval(
        uint256 amount
    ) private {
        vm.expectEmit(true, true, true, true, _erc20TokenAddress());
        emit Approval(address(erc20TokenTransferrer), DEFAULT_RECIPIENT_CONTRACT_ADDRESS, amount);
    }

    // The call fails, and then the amount is sent to the fallback recipient.
    function _expectCallFailed(
        uint256 amount
    ) private {
        vm.expectEmit(true, true, true, true, address(erc20TokenTransferrer));
        emit CallFailed(DEFAULT_RECIPIENT_CONTRACT_ADDRESS, amount);

        vm.expectEmit(true, true, true, true, _erc20TokenAddress());
        emit Transfer(
            address(erc20TokenTransferrer), address(DEFAULT_FALLBACK_RECIPIENT_ADDRESS), amount
        );
    }
}
