// (c) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem

pragma solidity 0.8.30;

import {ERC20TokenTransferrerTest} from "./ERC20TokenTransferrerTests.t.sol";
import {TokenRemoteTest} from "./TokenRemoteTests.t.sol";
import {TokenTransferrerTest} from "./TokenTransferrerTests.t.sol";
import {TokenRemote} from "../TokenRemote/TokenRemote.sol";
import {TokenRemoteSettings} from "../TokenRemote/interfaces/ITokenRemote.sol";
import {ERC20TokenRemoteUpgradeable} from "../TokenRemote/ERC20TokenRemoteUpgradeable.sol";
import {ERC20TokenRemote} from "../TokenRemote/ERC20TokenRemote.sol";
import {SafeERC20} from "@openzeppelin/contracts@5.1.0/token/ERC20/utils/SafeERC20.sol";
import {IERC20} from "@openzeppelin/contracts@5.1.0/token/ERC20/IERC20.sol";
import {ICMInitializable} from "@utilities/ICMInitializable.sol";
import {TokenScalingUtils} from "@utilities/TokenScalingUtils.sol";
import {Initializable} from "@openzeppelin/contracts@5.1.0/proxy/utils/Initializable.sol";

contract ERC20TokenRemoteTest is ERC20TokenTransferrerTest, TokenRemoteTest {
    using SafeERC20 for IERC20;

    string public constant MOCK_TOKEN_NAME = "Test Token";
    string public constant MOCK_TOKEN_SYMBOL = "TST";

    ERC20TokenRemoteUpgradeable public app;

    function setUp() public virtual override {
        super.setUp();

        tokenDecimals = 14;
        tokenHomeDecimals = 18;
        app = ERC20TokenRemoteUpgradeable(address(_createNewRemoteInstance()));

        erc20TokenTransferrer = app;
        tokenRemote = app;
        tokenTransferrer = app;

        vm.expectEmit(true, true, true, true, address(app));
        emit Transfer(address(0), address(this), 10e18);

        vm.prank(MOCK_TELEPORTER_MESSENGER_ADDRESS);
        app.receiveTeleporterMessage(
            DEFAULT_TOKEN_HOME_BLOCKCHAIN_ID,
            DEFAULT_TOKEN_HOME_ADDRESS,
            _encodeSingleHopSendMessage(10e18, address(this))
        );
    }

    /**
     * Initialization unit tests
     */
    function testNonUpgradeableInitialization() public {
        app = new ERC20TokenRemote(
            _defaultSettings(), MOCK_TOKEN_NAME, MOCK_TOKEN_SYMBOL, tokenDecimals
        );
        assertEq(app.getBlockchainID(), DEFAULT_TOKEN_REMOTE_BLOCKCHAIN_ID);
    }

    function testDisableInitialization() public {
        app = new ERC20TokenRemoteUpgradeable(ICMInitializable.Disallowed);
        vm.expectRevert(abi.encodeWithSelector(Initializable.InvalidInitialization.selector));
        app.initialize(_defaultSettings(), MOCK_TOKEN_NAME, MOCK_TOKEN_SYMBOL, tokenDecimals);
    }

    function testTokenDecimalsTooHigh() public {
        app = new ERC20TokenRemoteUpgradeable(ICMInitializable.Allowed);
        vm.expectRevert(_formatErrorMessage("token decimals too high"));
        app.initialize(
            _defaultSettings(),
            MOCK_TOKEN_NAME,
            MOCK_TOKEN_SYMBOL,
            uint8(TokenScalingUtils.MAX_TOKEN_DECIMALS) + 1
        );
    }

    function testDecimals() public view {
        uint8 res = app.decimals();
        assertEq(tokenDecimals, res);
    }

    function _createNewRemoteInstance() internal override returns (TokenRemote) {
        ERC20TokenRemoteUpgradeable instance =
            new ERC20TokenRemoteUpgradeable(ICMInitializable.Allowed);
        instance.initialize(_defaultSettings(), MOCK_TOKEN_NAME, MOCK_TOKEN_SYMBOL, tokenDecimals);
        return instance;
    }

    function _invalidInitialization(
        TokenRemoteSettings memory settings,
        bytes memory expectedErrorMessage
    ) internal override {
        app = new ERC20TokenRemoteUpgradeable(ICMInitializable.Allowed);
        vm.expectRevert(expectedErrorMessage);
        app.initialize(settings, MOCK_TOKEN_NAME, MOCK_TOKEN_SYMBOL, tokenDecimals);
    }

    function _checkExpectedWithdrawal(
        address recipient,
        uint256 amount
    ) internal override {
        vm.expectEmit(true, true, true, true, address(tokenRemote));
        emit TokensWithdrawn(recipient, amount);
        vm.expectEmit(true, true, true, true, address(tokenRemote));
        emit Transfer(address(0), recipient, amount);
    }

    function _setUpExpectedSendAndCall(
        bytes32 sourceBlockchainID,
        OriginSenderInfo memory originInfo,
        address recipient,
        uint256 amount,
        bytes memory payload,
        uint256 gasLimit,
        bool expectSuccess
    ) internal override (ERC20TokenTransferrerTest, TokenTransferrerTest) {
        // The transferred tokens will be minted to the contract itself
        vm.expectEmit(true, true, true, true, address(app));
        emit Transfer(address(0), address(tokenRemote), amount);

        ERC20TokenTransferrerTest._setUpExpectedSendAndCall({
            sourceBlockchainID: sourceBlockchainID,
            originInfo: originInfo,
            recipient: recipient,
            amount: amount,
            payload: payload,
            gasLimit: gasLimit,
            expectSuccess: expectSuccess
        });
    }

    function _setUpExpectedSendAndCallNoCode(
        address recipient,
        uint256 amount
    ) internal override (ERC20TokenTransferrerTest, TokenTransferrerTest) {
        // The transferred tokens will be minted to the contract itself
        vm.expectEmit(true, true, true, true, address(app));
        emit Transfer(address(0), address(tokenRemote), amount);

        ERC20TokenTransferrerTest._setUpExpectedSendAndCallNoCode(recipient, amount);
    }

    function _setUpExpectedZeroAmountRevert() internal override {
        vm.expectRevert(_formatErrorMessage("insufficient tokens to transfer"));
    }

    function _setUpExpectedDeposit(
        uint256 amount,
        uint256 feeAmount
    ) internal virtual override {
        // Transfer the fee to the token transferrer if it is greater than 0
        if (feeAmount > 0) {
            IERC20(app).safeIncreaseAllowance(address(tokenTransferrer), feeAmount);
        }

        // Increase the allowance of the token transferrer to transfer the funds from the user
        IERC20(app).safeIncreaseAllowance(address(tokenTransferrer), amount);

        // Account for the burn before sending
        vm.expectEmit(true, true, true, true, address(app));
        emit Transfer(address(this), address(0), amount);

        if (feeAmount > 0) {
            vm.expectEmit(true, true, true, true, address(app));
            emit Transfer(address(this), address(tokenTransferrer), feeAmount);
        }
    }

    // The remote contract is itself the token.
    function _erc20TokenAddress() internal view override returns (address) {
        return address(app);
    }

    function _getTotalSupply() internal view override returns (uint256) {
        return app.totalSupply();
    }

    function _setUpMockMint(
        address,
        uint256
    ) internal pure override {
        // Don't need to mock the minting of an ERC20TokenRemoteUpgradeable since it is an internal call
        // on the remote contract.
        return;
    }
}
