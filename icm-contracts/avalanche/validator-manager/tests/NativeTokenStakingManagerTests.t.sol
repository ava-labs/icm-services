// (c) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem

pragma solidity 0.8.30;

import {Test} from "@forge-std/Test.sol";
import {StakingManagerTest} from "./StakingManagerTests.t.sol";
import {NativeTokenStakingManager} from "../NativeTokenStakingManager.sol";
import {StakingManagerSettings} from "../StakingManager.sol";
import {ExampleRewardCalculator} from "../ExampleRewardCalculator.sol";
import {ICMInitializable} from "../../utilities/ICMInitializable.sol";
import {INativeMinter} from "@subnet-evm/INativeMinter.sol";
import {IACP99Manager, PChainOwner} from "../interfaces/IACP99Manager.sol";
import {ValidatorManager} from "../ValidatorManager.sol";

contract NativeTokenStakingManagerTest is StakingManagerTest {
    NativeTokenStakingManager public app;

    // Helpers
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
        return app.initiateValidatorRegistration{value: stakeAmount}({
            nodeID: nodeID,
            blsPublicKey: blsPublicKey,
            remainingBalanceOwner: remainingBalanceOwner,
            disableOwner: disableOwner,
            delegationFeeBips: delegationFeeBips,
            minStakeDuration: minStakeDuration,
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
        vm.prank(delegatorAddress);
        vm.deal(delegatorAddress, value);
        return app.initiateDelegatorRegistration{value: value}(validationID, rewardRecipient);
    }

    // solhint-disable no-empty-blocks
    function _beforeSend(
        uint256 amount,
        address spender
    ) internal override {
        // Native tokens no need pre approve
    }
    // solhint-enable no-empty-blocks

    function _expectStakeUnlock(
        address account,
        uint256 amount
    ) internal override {
        // empty calldata implies the receive function will be called
        vm.expectCall(account, amount, "");
    }

    function _expectRewardIssuance(
        address account,
        uint256 amount
    ) internal override {
        address nativeMinter = address(app.NATIVE_MINTER());
        bytes memory callData = abi.encodeCall(INativeMinter.mintNativeCoin, (account, amount));
        vm.mockCall(nativeMinter, callData, "");
        vm.expectCall(nativeMinter, callData);
    }

    function _deployStakingManager(
        ICMInitializable init
    ) internal override {
        app = new NativeTokenStakingManager(init);
    }

    function _initializeStakingManager(
        StakingManagerSettings memory settings
    ) internal override {
        app.initialize(settings);
    }

    function _setUp() internal override returns (IACP99Manager) {
        // Construct the object under test
        app = new TestableNativeTokenStakingManager(ICMInitializable.Allowed);
        rewardCalculator = new ExampleRewardCalculator(DEFAULT_REWARD_RATE);
        validatorManager = new ValidatorManager(ICMInitializable.Allowed);

        validatorManager.initialize(_defaultSettings(address(app)));
        app.initialize(_defaultPoSSettings());

        stakingManager = app;

        return validatorManager;
    }

    function _getStakeAssetBalance(
        address account
    ) internal view override returns (uint256) {
        return account.balance;
    }
}

contract TestableNativeTokenStakingManager is NativeTokenStakingManager, Test {
    constructor(
        ICMInitializable init
    ) NativeTokenStakingManager(init) {}

    function _reward(
        address account,
        uint256 amount
    ) internal virtual override {
        super._reward(account, amount);
        // Units tests don't have access to the native minter precompile, so use vm.deal instead.
        vm.deal(account, account.balance + amount);
    }
}
