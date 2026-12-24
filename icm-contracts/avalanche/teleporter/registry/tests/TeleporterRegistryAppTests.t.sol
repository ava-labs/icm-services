// (c) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem

pragma solidity 0.8.30;

import {GetTeleporterMessengerTest} from "./GetTeleporterMessengerTests.t.sol";
import {PauseTeleporterAddressTest} from "./PauseTeleporterAddressTests.t.sol";
import {UpdateMinTeleporterVersionTest} from "./UpdateMinTeleporterVersionTests.t.sol";
import {SendTeleporterMessageTest} from "./SendTeleporterMessageTests.t.sol";
import {UnpauseTeleporterAddressTest} from "./UnpauseTeleporterAddressTests.t.sol";
import {BaseTeleporterRegistryAppTest} from "./BaseTeleporterRegistryAppTests.t.sol";
import {
    ExampleRegistryApp,
    ExampleRegistryAppUpgradeable
} from "./BaseTeleporterRegistryAppTests.t.sol";
import {
    NonReentrantTest,
    NonReentrantApp,
    NonReentrantUpgradeableApp
} from "./NonReentrantTests.t.sol";
import {ITeleporterReceiver} from "@teleporter/ITeleporterReceiver.sol";
import {TeleporterRegistry, ProtocolRegistryEntry} from "../TeleporterRegistry.sol";

contract TeleporterRegistryAppTest is
    GetTeleporterMessengerTest,
    PauseTeleporterAddressTest,
    UpdateMinTeleporterVersionTest,
    SendTeleporterMessageTest,
    UnpauseTeleporterAddressTest,
    NonReentrantTest
{
    function setUp() public virtual override (BaseTeleporterRegistryAppTest, NonReentrantTest) {
        BaseTeleporterRegistryAppTest.setUp();
        app =
            new ExampleRegistryApp(address(teleporterRegistry), teleporterRegistry.latestVersion());
        NonReentrantTest.setUp();
    }

    function testZeroRegistryAddress() public {
        _invalidDeployment(address(0), 0, _formatErrorMessage("zero Teleporter registry address"));
    }

    function testInvalidRegistryAddress() public {
        // Create a new Teleporter registry with no registered Teleporters
        TeleporterRegistry emptyRegistry = new TeleporterRegistry(new ProtocolRegistryEntry[](0));
        _invalidDeployment(
            address(emptyRegistry), 0, _formatErrorMessage("invalid Teleporter registry")
        );
    }

    function testGreaterThanLatestVersion() public {
        _invalidDeployment(
            address(teleporterRegistry),
            teleporterRegistry.latestVersion() + 1,
            _formatErrorMessage("invalid Teleporter version")
        );
    }

    function testZeroMinTeleporterVersion() public {
        _invalidDeployment(
            address(teleporterRegistry),
            0,
            _formatErrorMessage("not greater than current minimum version")
        );
    }

    // Deploys a new app with the given registry and minimum Teleporter version, and expects
    // that to revert.
    function _invalidDeployment(
        address registryAddress,
        uint256 minTeleporterVersion,
        bytes memory expectedErrorMessage
    ) internal virtual {
        vm.expectRevert(expectedErrorMessage);
        new ExampleRegistryApp(registryAddress, minTeleporterVersion);
    }

    function _deployNonReentrantApp() internal virtual override returns (ITeleporterReceiver) {
        return new NonReentrantApp(address(teleporterRegistry), teleporterRegistry.latestVersion());
    }
}

contract TeleporterRegistryAppUpgradeableTest is TeleporterRegistryAppTest {
    function setUp() public virtual override {
        TeleporterRegistryAppTest.setUp();
        ExampleRegistryAppUpgradeable upgradeableApp = new ExampleRegistryAppUpgradeable();
        upgradeableApp.initialize(address(teleporterRegistry), teleporterRegistry.latestVersion());
        app = ExampleRegistryApp(address(upgradeableApp));
    }

    function testStorageSlot() public {
        assertEq(
            _erc7201StorageSlot("TeleporterRegistryApp"),
            new ExampleRegistryAppUpgradeable().TELEPORTER_REGISTRY_APP_STORAGE_LOCATION()
        );
    }

    function _invalidDeployment(
        address registryAddress,
        uint256 minTeleporterVersion,
        bytes memory expectedErrorMessage
    ) internal override {
        ExampleRegistryAppUpgradeable upgradeableApp = new ExampleRegistryAppUpgradeable();
        vm.expectRevert(expectedErrorMessage);
        upgradeableApp.initialize(registryAddress, minTeleporterVersion);
    }

    function _deployNonReentrantApp() internal override returns (ITeleporterReceiver) {
        NonReentrantUpgradeableApp upgradeableApp = new NonReentrantUpgradeableApp();
        upgradeableApp.initialize(address(teleporterRegistry), teleporterRegistry.latestVersion());
        return upgradeableApp;
    }

    function _erc7201StorageSlot(
        bytes memory storageName
    ) private pure returns (bytes32) {
        return keccak256(
            abi.encode(uint256(keccak256(abi.encodePacked("teleporter.storage.", storageName))) - 1)
        ) & ~bytes32(uint256(0xff));
    }
}
