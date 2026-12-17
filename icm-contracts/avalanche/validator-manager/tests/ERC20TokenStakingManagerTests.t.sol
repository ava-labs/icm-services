// (c) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem

pragma solidity 0.8.30;

import {StakingManagerTest} from "./StakingManagerTests.t.sol";
import {ERC20TokenStakingManager} from "../ERC20TokenStakingManager.sol";
import {StakingManager, StakingManagerSettings} from "../StakingManager.sol";
import {ExampleRewardCalculator} from "../ExampleRewardCalculator.sol";
import {ICMInitializable} from "../../utilities/ICMInitializable.sol";
import {ExampleERC20} from "@mocks/ExampleERC20.sol";
import {IERC20} from "@openzeppelin/contracts@5.1.0/token/ERC20/IERC20.sol";
import {IERC20Mintable} from "../interfaces/IERC20Mintable.sol";
import {SafeERC20} from "@openzeppelin/contracts@5.1.0/token/ERC20/utils/SafeERC20.sol";
import {IACP99Manager, PChainOwner} from "../interfaces/IACP99Manager.sol";
import {ValidatorManager} from "../ValidatorManager.sol";

contract ERC20TokenStakingManagerTest is StakingManagerTest {
    using SafeERC20 for IERC20Mintable;

    ERC20TokenStakingManager public app;
    IERC20Mintable public token;

    function testZeroTokenAddress() public {
        app = new ERC20TokenStakingManager(ICMInitializable.Allowed);

        vm.expectRevert(abi.encodeWithSelector(StakingManager.ZeroAddress.selector));
        app.initialize(_defaultPoSSettings(), IERC20Mintable(address(0)));
    }

    function testERC20TokenStakingManagerStorageSlot() public view {
        assertEq(
            _erc7201StorageSlot("ERC20TokenStakingManager"),
            app.ERC20_STAKING_MANAGER_STORAGE_LOCATION()
        );
    }

    function _initiateValidatorRegistration(
        bytes memory nodeID,
        bytes memory blsPublicKey,
        PChainOwner memory remainingBalanceOwner,
        PChainOwner memory disableOwner,
        uint16 delegationFeeBips,
        uint64 minStakeDuration,
        uint256 stakeAmount,
        address rewardRecipient
    ) internal virtual override returns (bytes32) {
        return app.initiateValidatorRegistration({
            nodeID: nodeID,
            blsPublicKey: blsPublicKey,
            remainingBalanceOwner: remainingBalanceOwner,
            disableOwner: disableOwner,
            delegationFeeBips: delegationFeeBips,
            minStakeDuration: minStakeDuration,
            stakeAmount: stakeAmount,
            rewardRecipient: rewardRecipient
        });
    }

    function _initiateDelegatorRegistration(
        bytes32 validationID,
        address delegatorAddress,
        uint64 weight,
        address rewardRecipient
    ) internal virtual override returns (bytes32) {
        uint256 value = _weightToValue(weight);
        vm.startPrank(delegatorAddress);
        bytes32 delegationID =
            app.initiateDelegatorRegistration(validationID, value, rewardRecipient);
        vm.stopPrank();
        return delegationID;
    }

    function _beforeSend(
        uint256 amount,
        address spender
    ) internal override {
        token.safeIncreaseAllowance(spender, amount);
        token.safeTransfer(spender, amount);

        // ERC20 tokens need to be pre-approved
        vm.startPrank(spender);
        token.safeIncreaseAllowance(address(app), amount);
        vm.stopPrank();
    }

    function _expectStakeUnlock(
        address account,
        uint256 amount
    ) internal override {
        vm.expectCall(address(token), abi.encodeCall(IERC20.transfer, (account, amount)));
    }

    function _expectRewardIssuance(
        address account,
        uint256 amount
    ) internal override {
        vm.expectCall(address(token), abi.encodeCall(IERC20Mintable.mint, (account, amount)));
    }

    function _deployStakingManager(
        ICMInitializable init
    ) internal override {
        app = new ERC20TokenStakingManager(init);
    }

    function _initializeStakingManager(
        StakingManagerSettings memory settings
    ) internal override {
        app.initialize(settings, token);
    }

    function _setUp() internal override returns (IACP99Manager) {
        // Construct the object under test
        app = new ERC20TokenStakingManager(ICMInitializable.Allowed);
        token = new ExampleERC20();
        rewardCalculator = new ExampleRewardCalculator(DEFAULT_REWARD_RATE);
        validatorManager = new ValidatorManager(ICMInitializable.Allowed);

        validatorManager.initialize(_defaultSettings(address(app)));
        app.initialize(_defaultPoSSettings(), token);

        stakingManager = app;

        return validatorManager;
    }

    function _getStakeAssetBalance(
        address account
    ) internal view override returns (uint256) {
        return token.balanceOf(account);
    }
}
