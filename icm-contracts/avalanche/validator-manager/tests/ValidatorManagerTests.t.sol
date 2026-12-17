// (c) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// SPDX-License-Identifier: LicenseRef-Ecosystem

pragma solidity 0.8.30;

import {Test} from "@forge-std/Test.sol";
import {
    IValidatorManager,
    ValidatorManager,
    ValidatorManagerSettings
} from "../ValidatorManager.sol";
import {ValidatorMessages} from "../ValidatorMessages.sol";
import {WarpMessage, IWarpMessenger} from "@subnet-evm/IWarpMessenger.sol";
import {
    IACP99Manager,
    ConversionData,
    InitialValidator,
    PChainOwner,
    Validator,
    ValidatorStatus
} from "../interfaces/IACP99Manager.sol";
import {
    OwnableUpgradeable
} from "@openzeppelin/contracts-upgradeable@5.1.0/access/OwnableUpgradeable.sol";

abstract contract ValidatorManagerTest is Test {
    bytes32 public constant DEFAULT_SUBNET_ID =
        bytes32(hex"1234567812345678123456781234567812345678123456781234567812345678");
    bytes public constant DEFAULT_NODE_ID = bytes(hex"1234123412341234123412341234123412341234");
    bytes public constant DEFAULT_INITIAL_VALIDATOR_NODE_ID_1 =
        bytes(hex"2341234123412341234123412341234123412341");
    bytes public constant DEFAULT_INITIAL_VALIDATOR_NODE_ID_2 =
        bytes(hex"3412341234123412341234123412341234123412");
    bytes public constant DEFAULT_BLS_PUBLIC_KEY = bytes(
        hex"123456781234567812345678123456781234567812345678123456781234567812345678123456781234567812345678"
    );
    bytes32 public constant DEFAULT_SOURCE_BLOCKCHAIN_ID =
        bytes32(hex"abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcd");
    address public constant WARP_PRECOMPILE_ADDRESS = 0x0200000000000000000000000000000000000005;

    uint64 public constant DEFAULT_WEIGHT = 1e6;
    // Set the default weight to 1e10 to avoid churn issues
    uint64 public constant DEFAULT_INITIAL_VALIDATOR_WEIGHT = DEFAULT_WEIGHT * 1e4;
    uint64 public constant DEFAULT_INITIAL_TOTAL_WEIGHT =
        DEFAULT_INITIAL_VALIDATOR_WEIGHT + DEFAULT_WEIGHT;
    uint256 public constant DEFAULT_MINIMUM_STAKE_AMOUNT = 20e12;
    uint256 public constant DEFAULT_MAXIMUM_STAKE_AMOUNT = 1e22;
    uint64 public constant DEFAULT_CHURN_PERIOD = 1 hours;
    uint8 public constant DEFAULT_MAXIMUM_CHURN_PERCENTAGE = 20;
    uint64 public constant DEFAULT_REGISTRATION_TIMESTAMP = 1000;
    uint256 public constant DEFAULT_STARTING_TOTAL_WEIGHT = 1e10 + DEFAULT_WEIGHT;
    uint64 public constant DEFAULT_COMPLETION_TIMESTAMP = 100_000;
    // Foundry's default block.timestamp at the start of each test (before any vm.warp calls).
    // Used to replay validator registrations with the same validationID.
    uint64 public constant DEFAULT_INITIAL_TIMESTAMP = 1;
    // solhint-disable-next-line var-name-mixedcase
    PChainOwner public DEFAULT_P_CHAIN_OWNER;

    ValidatorManager public validatorManager;

    // Used to create unique validator IDs in {_newNodeID}
    uint64 public nodeIDCounter = 0;

    event RegisteredInitialValidator(
        bytes32 indexed validationID,
        bytes20 indexed nodeID,
        bytes32 indexed subnetID,
        uint64 weight
    );

    event InitiatedValidatorRegistration(
        bytes32 indexed validationID,
        bytes20 indexed nodeID,
        bytes32 registrationMessageID,
        uint64 registrationExpiry,
        uint64 weight
    );

    event CompletedValidatorRegistration(bytes32 indexed validationID, uint64 weight);

    event InitiatedValidatorRemoval(
        bytes32 indexed validationID,
        bytes32 validatorWeightMessageID,
        uint64 weight,
        uint64 endTime
    );

    event CompletedValidatorRemoval(bytes32 indexed validationID);

    event InitiatedValidatorWeightUpdate(
        bytes32 indexed validationID, uint64 nonce, bytes32 weightUpdateMessageID, uint64 weight
    );

    event CompletedValidatorWeightUpdate(bytes32 indexed validationID, uint64 nonce, uint64 weight);

    receive() external payable {}
    fallback() external payable {}

    function setUp() public virtual {
        address[] memory addresses = new address[](1);
        addresses[0] = 0x1234567812345678123456781234567812345678;
        DEFAULT_P_CHAIN_OWNER = PChainOwner({threshold: 1, addresses: addresses});

        _setUp();
        _mockGetBlockchainID();

        ConversionData memory conversion = _defaultConversionData();
        bytes32 conversionID = sha256(ValidatorMessages.packConversionData(conversion));
        _mockInitializeValidatorSet(conversionID);
        validatorManager.initializeValidatorSet(conversion, 0);
    }

    function testInitiateValidatorRegistrationSuccess() public {
        _setUpInitiateValidatorRegistration(
            DEFAULT_NODE_ID,
            DEFAULT_SUBNET_ID,
            DEFAULT_WEIGHT,
            DEFAULT_BLS_PUBLIC_KEY,
            address(this)
        );
    }

    function testInitiateValidatorRegistrationPChainOwnerThresholdTooLarge() public {
        // Threshold too large
        address[] memory addresses = new address[](1);
        addresses[0] = 0x1234567812345678123456781234567812345678;
        PChainOwner memory invalidPChainOwner1 = PChainOwner({threshold: 2, addresses: addresses});
        _beforeSend(_weightToValue(DEFAULT_WEIGHT), address(this));
        vm.expectRevert(
            abi.encodeWithSelector(IValidatorManager.InvalidPChainOwnerThreshold.selector, 2, 1)
        );
        _initiateValidatorRegistration({
            nodeID: DEFAULT_NODE_ID,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            remainingBalanceOwner: invalidPChainOwner1,
            disableOwner: DEFAULT_P_CHAIN_OWNER,
            weight: DEFAULT_WEIGHT
        });
    }

    function testInitiateValidatorRegistrationZeroPChainOwnerThreshold() public {
        // Zero threshold for non-zero address
        address[] memory addresses = new address[](1);
        addresses[0] = 0x1234567812345678123456781234567812345678;
        PChainOwner memory invalidPChainOwner1 = PChainOwner({threshold: 0, addresses: addresses});
        _beforeSend(_weightToValue(DEFAULT_WEIGHT), address(this));
        vm.expectRevert(
            abi.encodeWithSelector(IValidatorManager.InvalidPChainOwnerThreshold.selector, 0, 1)
        );
        _initiateValidatorRegistration({
            nodeID: DEFAULT_NODE_ID,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            remainingBalanceOwner: invalidPChainOwner1,
            disableOwner: DEFAULT_P_CHAIN_OWNER,
            weight: DEFAULT_WEIGHT
        });
    }

    function testInitiateValidatorRegistrationPChainOwnerAddressesUnsorted() public {
        // Addresses not sorted
        address[] memory addresses = new address[](2);
        addresses[0] = 0x1234567812345678123456781234567812345678;
        addresses[1] = 0x0123456781234567812345678123456781234567;
        PChainOwner memory invalidPChainOwner1 = PChainOwner({threshold: 1, addresses: addresses});

        _beforeSend(_weightToValue(DEFAULT_WEIGHT), address(this));
        vm.expectRevert(
            abi.encodeWithSelector(IValidatorManager.InvalidPChainOwnerAddresses.selector)
        );
        _initiateValidatorRegistration({
            nodeID: DEFAULT_NODE_ID,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            remainingBalanceOwner: invalidPChainOwner1,
            disableOwner: DEFAULT_P_CHAIN_OWNER,
            weight: DEFAULT_WEIGHT
        });
    }

    function testInitiateValidatorRegistrationDuplicatePChainOwnerAddress() public {
        // Addresses not sorted
        address[] memory addresses = new address[](2);
        addresses[0] = 0x1234567812345678123456781234567812345678;
        addresses[1] = 0x1234567812345678123456781234567812345678;
        PChainOwner memory invalidPChainOwner1 = PChainOwner({threshold: 1, addresses: addresses});

        _beforeSend(_weightToValue(DEFAULT_WEIGHT), address(this));
        vm.expectRevert(
            abi.encodeWithSelector(IValidatorManager.InvalidPChainOwnerAddresses.selector)
        );
        _initiateValidatorRegistration({
            nodeID: DEFAULT_NODE_ID,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            remainingBalanceOwner: invalidPChainOwner1,
            disableOwner: DEFAULT_P_CHAIN_OWNER,
            weight: DEFAULT_WEIGHT
        });
    }

    function testInitiateValidatorRegistrationPChainOwnerZeroAddress() public {
        // Addresses not sorted
        address[] memory addresses = new address[](1);
        addresses[0] = address(0);
        PChainOwner memory invalidPChainOwner1 = PChainOwner({threshold: 1, addresses: addresses});

        _beforeSend(_weightToValue(DEFAULT_WEIGHT), address(this));
        vm.expectRevert(abi.encodeWithSelector(IValidatorManager.ZeroAddress.selector));
        _initiateValidatorRegistration({
            nodeID: DEFAULT_NODE_ID,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            remainingBalanceOwner: invalidPChainOwner1,
            disableOwner: DEFAULT_P_CHAIN_OWNER,
            weight: DEFAULT_WEIGHT
        });
    }

    // The following tests call functions that are  implemented in ValidatorManager, but access state that's
    // only set in NativeTokenValidatorManager. Therefore we call them via the concrete type, rather than a
    // reference to the abstract type.
    function testResendRegisterValidatorMessage() public {
        bytes32 validationID = _setUpInitiateValidatorRegistration(
            DEFAULT_NODE_ID,
            DEFAULT_SUBNET_ID,
            DEFAULT_WEIGHT,
            DEFAULT_BLS_PUBLIC_KEY,
            address(this)
        );
        (, bytes memory registerL1ValidatorMessage) = ValidatorMessages.packRegisterL1ValidatorMessage(
            ValidatorMessages.ValidationPeriod({
                subnetID: DEFAULT_SUBNET_ID,
                nodeID: DEFAULT_NODE_ID,
                blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
                registrationExpiry: uint64(block.timestamp) + 1 days,
                remainingBalanceOwner: DEFAULT_P_CHAIN_OWNER,
                disableOwner: DEFAULT_P_CHAIN_OWNER,
                weight: DEFAULT_WEIGHT
            })
        );
        _mockSendWarpMessage(registerL1ValidatorMessage, bytes32(0));
        validatorManager.resendRegisterValidatorMessage(validationID);
    }

    function testCompleteValidatorRegistration() public {
        _registerDefaultValidator();
    }

    function testInitiateValidatorRemoval() public virtual {
        bytes32 validationID = _registerDefaultValidator();
        bytes memory setWeightMessage =
            ValidatorMessages.packL1ValidatorWeightMessage(validationID, 1, 0);
        bytes memory uptimeMessage;
        _initiateValidatorRemoval({
            validationID: validationID,
            completionTimestamp: DEFAULT_COMPLETION_TIMESTAMP,
            setWeightMessage: setWeightMessage,
            includeUptime: false,
            uptimeMessage: uptimeMessage,
            force: false
        });
    }

    function testResendEndValidation() public virtual {
        bytes32 validationID = _registerDefaultValidator();
        bytes memory setWeightMessage =
            ValidatorMessages.packL1ValidatorWeightMessage(validationID, 1, 0);
        bytes memory uptimeMessage;
        _initiateValidatorRemoval({
            validationID: validationID,
            completionTimestamp: DEFAULT_COMPLETION_TIMESTAMP,
            setWeightMessage: setWeightMessage,
            includeUptime: false,
            uptimeMessage: uptimeMessage,
            force: false
        });

        bytes memory setValidatorWeightPayload =
            ValidatorMessages.packL1ValidatorWeightMessage(validationID, 1, 0);
        _mockSendWarpMessage(setValidatorWeightPayload, bytes32(0));
        validatorManager.resendValidatorRemovalMessage(validationID);
    }

    function testCompleteValidatorRemoval() public virtual {
        _registerAndCompleteDefaultValidator();
    }

    function testReplayValidatorRegistration() public virtual {
        bytes32 validationID = _registerDefaultValidator();
        bytes memory setWeightMessage =
            ValidatorMessages.packL1ValidatorWeightMessage(validationID, 1, 0);
        bytes memory uptimeMessage;
        _initiateValidatorRemoval({
            validationID: validationID,
            completionTimestamp: DEFAULT_COMPLETION_TIMESTAMP,
            setWeightMessage: setWeightMessage,
            includeUptime: false,
            uptimeMessage: uptimeMessage,
            force: false
        });

        bytes memory l1ValidatorRegistrationMessage =
            ValidatorMessages.packL1ValidatorRegistrationMessage(validationID, false);

        _mockGetPChainWarpMessage(l1ValidatorRegistrationMessage, true);

        vm.expectEmit(true, true, true, true, address(validatorManager));
        emit CompletedValidatorRemoval(validationID);

        _completeValidatorRemoval(0);

        // Set the timestamp to be the same as when we registered the initial validator so that the
        // expiries will be the same, leading to the same validation ID.
        // NOTE: avoid reading block.timestamp into a local variable here — with --via-ir the Yul
        // optimizer defers the TIMESTAMP opcode to the point of first use, so by the time
        // vm.warp() is called the value would reflect a later warp rather than the initial one.
        // Use the explicit constant instead.
        vm.warp(DEFAULT_INITIAL_TIMESTAMP);
        _beforeSend(_weightToValue(DEFAULT_WEIGHT), address(this));

        vm.expectRevert(
            abi.encodeWithSelector(IValidatorManager.InvalidValidatorStatus.selector, 4)
        );

        _initiateValidatorRegistration({
            nodeID: DEFAULT_NODE_ID,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            remainingBalanceOwner: DEFAULT_P_CHAIN_OWNER,
            disableOwner: DEFAULT_P_CHAIN_OWNER,
            weight: DEFAULT_WEIGHT
        });
    }

    function testCompleteInvalidatedValidation() public {
        bytes32 validationID = _setUpInitiateValidatorRegistration(
            DEFAULT_NODE_ID,
            DEFAULT_SUBNET_ID,
            DEFAULT_WEIGHT,
            DEFAULT_BLS_PUBLIC_KEY,
            address(this)
        );

        uint64 totalWeight = validatorManager.l1TotalWeight();

        bytes memory l1ValidatorRegistrationMessage =
            ValidatorMessages.packL1ValidatorRegistrationMessage(validationID, false);

        _mockGetPChainWarpMessage(l1ValidatorRegistrationMessage, true);

        vm.expectEmit(true, true, true, true, address(validatorManager));
        emit CompletedValidatorRemoval(validationID);

        _completeValidatorRemoval(0);

        assertEq(validatorManager.l1TotalWeight(), totalWeight - DEFAULT_WEIGHT);
    }

    function testInitialWeightsTooLow() public {
        vm.prank(address(0x123));
        IACP99Manager manager = _setUp();

        _mockGetBlockchainID();

        ConversionData memory conversionData = _defaultConversionDataWeightsTooLow();
        bytes32 id = sha256(ValidatorMessages.packConversionData(conversionData));

        _mockGetPChainWarpMessage(ValidatorMessages.packSubnetToL1ConversionMessage(id), true);
        vm.expectRevert(abi.encodeWithSelector(IValidatorManager.InvalidTotalWeight.selector, 4));
        manager.initializeValidatorSet(conversionData, 0);
    }

    // The conversionID authenticates only the packed bytes, in which BLS keys carry no length prefix. A key of
    // the wrong length must be rejected even though the data hashes to the attested conversionID, otherwise the
    // same bytes could be re-split into different keys and weights.
    function testInitializeValidatorSetInvalidBLSKeyLength() public {
        vm.prank(address(0x123));
        IACP99Manager manager = _setUp();

        _mockGetBlockchainID();

        uint256[2] memory badLengths = [uint256(47), uint256(49)];
        for (uint256 i; i < badLengths.length; ++i) {
            ConversionData memory conversionData = _defaultConversionData();
            conversionData.initialValidators[0].blsPublicKey = new bytes(badLengths[i]);
            bytes32 id = sha256(ValidatorMessages.packConversionData(conversionData));

            _mockGetPChainWarpMessage(ValidatorMessages.packSubnetToL1ConversionMessage(id), true);
            vm.expectRevert(
                abi.encodeWithSelector(
                    IValidatorManager.InvalidBLSKeyLength.selector, badLengths[i]
                )
            );
            manager.initializeValidatorSet(conversionData, 0);
        }
    }

    // The P-Chain attests the conversion of any Subnet that names this chain and contract as its validator
    // manager, so conversion data for a Subnet other than the one this contract was initialized for passes the
    // blockchainID, address, and conversionID checks. It must be rejected, otherwise anyone could convert a
    // Subnet of their own that points at this contract and hijack the validator set.
    function testInitializeValidatorSetInvalidSubnetID() public {
        vm.prank(address(0x123));
        IACP99Manager manager = _setUp();

        _mockGetBlockchainID();

        bytes32 otherSubnetID =
            bytes32(hex"8765432187654321876543218765432187654321876543218765432187654321");
        ConversionData memory conversionData = _defaultConversionData();
        conversionData.subnetID = otherSubnetID;
        bytes32 id = sha256(ValidatorMessages.packConversionData(conversionData));
        // The attacker can obtain a genuine P-Chain attestation of their own Subnet's conversion, so provide
        // one rather than relying on the conversionID check to fail.
        vm.mockCall(
            WARP_PRECOMPILE_ADDRESS,
            abi.encodeWithSelector(IWarpMessenger.getVerifiedWarpMessage.selector, uint32(0)),
            abi.encode(
                WarpMessage({
                    sourceChainID: validatorManager.P_CHAIN_BLOCKCHAIN_ID(),
                    originSenderAddress: address(0),
                    payload: ValidatorMessages.packSubnetToL1ConversionMessage(id)
                }),
                true
            )
        );

        vm.expectRevert(
            abi.encodeWithSelector(IValidatorManager.InvalidSubnetID.selector, otherSubnetID)
        );
        manager.initializeValidatorSet(conversionData, 0);

        // The conversion of the Subnet this contract was initialized for is still accepted afterwards.
        conversionData = _defaultConversionData();
        _mockInitializeValidatorSet(sha256(ValidatorMessages.packConversionData(conversionData)));
        manager.initializeValidatorSet(conversionData, 0);
    }

    function testRemoveValidatorTotalWeight5() public {
        // Use prank here, because otherwise each test will end up with a different contract address, leading to a different subnet conversion hash.
        vm.prank(address(0x123));
        IACP99Manager manager = _setUp();

        _mockGetBlockchainID();

        ConversionData memory conversion = _defaultConversionDataTotalWeight5();
        bytes32 id = sha256(ValidatorMessages.packConversionData(conversion));
        _mockGetPChainWarpMessage(ValidatorMessages.packSubnetToL1ConversionMessage(id), true);
        manager.initializeValidatorSet(conversion, 0);

        bytes32 validationID = sha256(abi.encodePacked(DEFAULT_SUBNET_ID, uint32(0)));
        vm.expectRevert(abi.encodeWithSelector(IValidatorManager.InvalidTotalWeight.selector, 4));
        _forceInitiateValidatorRemoval(validationID, false);
    }

    function testCumulativeChurnRegistration() public {
        uint64 churnThreshold =
            (uint64(DEFAULT_STARTING_TOTAL_WEIGHT) * DEFAULT_MAXIMUM_CHURN_PERCENTAGE) / 100;
        _beforeSend(_weightToValue(churnThreshold), address(this));

        // First registration should succeed
        _registerValidator({
            nodeID: _newNodeID(),
            subnetID: DEFAULT_SUBNET_ID,
            weight: churnThreshold,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            registrationTimestamp: DEFAULT_REGISTRATION_TIMESTAMP,
            rewardRecipient: address(this)
        });

        _beforeSend(DEFAULT_MINIMUM_STAKE_AMOUNT, address(this));

        // Second call should fail
        vm.expectRevert(
            abi.encodeWithSelector(
                IValidatorManager.MaxChurnRateExceeded.selector,
                churnThreshold + _valueToWeight(DEFAULT_MINIMUM_STAKE_AMOUNT)
            )
        );
        _initiateValidatorRegistration({
            nodeID: DEFAULT_NODE_ID,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            remainingBalanceOwner: DEFAULT_P_CHAIN_OWNER,
            disableOwner: DEFAULT_P_CHAIN_OWNER,
            weight: _valueToWeight(DEFAULT_MINIMUM_STAKE_AMOUNT)
        });
    }

    function testCumulativeChurnRegistrationAndEndValidation() public {
        // Registration should succeed
        bytes32 validationID = _registerValidator({
            nodeID: DEFAULT_NODE_ID,
            subnetID: DEFAULT_SUBNET_ID,
            weight: _valueToWeight(DEFAULT_MINIMUM_STAKE_AMOUNT),
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            registrationTimestamp: DEFAULT_REGISTRATION_TIMESTAMP,
            rewardRecipient: address(this)
        });

        uint64 churnThreshold =
            (uint64(DEFAULT_STARTING_TOTAL_WEIGHT) * DEFAULT_MAXIMUM_CHURN_PERCENTAGE) / 100;
        _beforeSend(_weightToValue(churnThreshold), address(this));

        vm.warp(block.timestamp + 1 days + 1);

        // Registration should succeed
        _registerValidator({
            nodeID: _newNodeID(),
            subnetID: DEFAULT_SUBNET_ID,
            weight: churnThreshold,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            registrationTimestamp: DEFAULT_REGISTRATION_TIMESTAMP + 25 hours,
            rewardRecipient: address(this)
        });

        // Second call should fail
        // The first registration churn amount is not part of the new churn amount since
        // a new churn period has started.
        vm.expectRevert(
            abi.encodeWithSelector(
                IValidatorManager.MaxChurnRateExceeded.selector,
                _valueToWeight(DEFAULT_MINIMUM_STAKE_AMOUNT) + churnThreshold
            )
        );

        _initiateValidatorRemoval(validationID, false);
    }

    function testInitiateValidatorRegistrationUnauthorizedCaller() public {
        vm.prank(address(0x123));
        vm.expectRevert(
            abi.encodeWithSelector(
                OwnableUpgradeable.OwnableUnauthorizedAccount.selector, address(0x123)
            )
        );
        validatorManager.initiateValidatorRegistration({
            nodeID: DEFAULT_NODE_ID,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            remainingBalanceOwner: DEFAULT_P_CHAIN_OWNER,
            disableOwner: DEFAULT_P_CHAIN_OWNER,
            weight: DEFAULT_WEIGHT
        });
    }

    function testCompleteValidatorRegistrationUnauthorizedCaller() public {
        vm.prank(address(0x123));
        vm.expectRevert(
            abi.encodeWithSelector(
                OwnableUpgradeable.OwnableUnauthorizedAccount.selector, address(0x123)
            )
        );
        validatorManager.completeValidatorRegistration(0);
    }

    function testInitiateValidatorWeightUpdateUnauthorizedCaller() public {
        vm.prank(address(0x123));
        vm.expectRevert(
            abi.encodeWithSelector(
                OwnableUpgradeable.OwnableUnauthorizedAccount.selector, address(0x123)
            )
        );
        validatorManager.initiateValidatorWeightUpdate(bytes32(0), 0);
    }

    function testInitiateValidatorWeightUpdateInactiveValidator() public {
        bytes32 validationID = _registerAndCompleteDefaultValidator();

        // Only the owner may update a validator's weight. Depending on the suite, that is this
        // test contract or the manager contract deployed in front of the ValidatorManager.
        vm.prank(validatorManager.owner());
        vm.expectRevert(
            abi.encodeWithSelector(
                IValidatorManager.InvalidValidatorStatus.selector, ValidatorStatus.Completed
            )
        );
        validatorManager.initiateValidatorWeightUpdate(validationID, 100);
    }

    function testCompleteValidatorWeightUpdateUnauthorizedCaller() public {
        vm.prank(address(0x123));
        vm.expectRevert(
            abi.encodeWithSelector(
                OwnableUpgradeable.OwnableUnauthorizedAccount.selector, address(0x123)
            )
        );
        validatorManager.completeValidatorWeightUpdate(0);
    }

    function testInitiateValidatorRemovalUnauthorizedCaller() public {
        vm.prank(address(0x123));
        vm.expectRevert(
            abi.encodeWithSelector(
                OwnableUpgradeable.OwnableUnauthorizedAccount.selector, address(0x123)
            )
        );
        validatorManager.initiateValidatorRemoval(bytes32(0));
    }

    function testCompleteValidatorRemovalUnauthorizedCaller() public {
        vm.prank(address(0x123));
        vm.expectRevert(
            abi.encodeWithSelector(
                OwnableUpgradeable.OwnableUnauthorizedAccount.selector, address(0x123)
            )
        );
        validatorManager.completeValidatorRemoval(0);
    }

    function testMigrateFromV1UnauthorizedCaller() public {
        bytes32 validationID = sha256("legacy");
        _seedLegacyValidator(validationID, DEFAULT_NODE_ID, 3);

        vm.prank(address(0x123));
        vm.expectRevert(
            abi.encodeWithSelector(
                OwnableUpgradeable.OwnableUnauthorizedAccount.selector, address(0x123)
            )
        );
        validatorManager.migrateFromV1(validationID, 3);

        // The legacy entry must still be migratable by the owner afterwards.
        vm.prank(validatorManager.owner());
        validatorManager.migrateFromV1(validationID, 0);
        assertEq(validatorManager.getValidator(validationID).receivedNonce, 0);
    }

    function testMigrateFromV1() public {
        bytes32 validationID = sha256("legacy");
        uint64 messageNonce = 3;
        _seedLegacyValidator(validationID, DEFAULT_NODE_ID, messageNonce);

        vm.startPrank(validatorManager.owner());
        validatorManager.migrateFromV1(validationID, 2);

        Validator memory validator = validatorManager.getValidator(validationID);
        assertEq(uint8(validator.status), uint8(ValidatorStatus.Active));
        assertEq(validator.nodeID, DEFAULT_NODE_ID);
        assertEq(validator.startingWeight, DEFAULT_WEIGHT);
        assertEq(validator.sentNonce, messageNonce);
        assertEq(validator.receivedNonce, 2);
        assertEq(validator.weight, DEFAULT_WEIGHT);
        assertEq(validator.startTime, DEFAULT_REGISTRATION_TIMESTAMP);
        assertEq(validator.endTime, 0);

        // Migration is one-shot per validation ID.
        vm.expectRevert(
            abi.encodeWithSelector(IValidatorManager.InvalidValidationID.selector, validationID)
        );
        validatorManager.migrateFromV1(validationID, 2);
        vm.stopPrank();
    }

    function testMigrateFromV1InvalidNonce() public {
        bytes32 validationID = sha256("legacy");
        _seedLegacyValidator(validationID, DEFAULT_NODE_ID, 3);

        vm.prank(validatorManager.owner());
        vm.expectRevert(abi.encodeWithSelector(IValidatorManager.InvalidNonce.selector, 4));
        validatorManager.migrateFromV1(validationID, 4);
    }

    function testValidatorManagerStorageSlot() public view {
        assertEq(
            _erc7201StorageSlot("ValidatorManager"),
            validatorManager.VALIDATOR_MANAGER_STORAGE_LOCATION()
        );
    }

    // Returns a 20-byte node ID
    function _newNodeID() internal returns (bytes memory) {
        nodeIDCounter++;
        return abi.encodePacked(bytes20(sha256(new bytes(nodeIDCounter))));
    }

    /**
     * @dev Writes an active V1 `ValidatorLegacy` entry directly into the ValidatorManager's
     * ERC-7201 storage, mirroring the state a V1 contract would leave behind before an upgrade.
     * `_validationPeriodsLegacy` is the 6th member of `ValidatorManagerStorage` (offset 5, after
     * `_subnetID`, the packed churn settings, the two-slot `_churnTracker`, and
     * `_pendingRegisterValidationMessages`).
     */
    function _seedLegacyValidator(
        bytes32 validationID,
        bytes memory nodeID,
        uint64 messageNonce
    ) internal {
        require(nodeID.length <= 31, "nodeID must be a short bytes value");
        uint256 mappingSlot = uint256(validatorManager.VALIDATOR_MANAGER_STORAGE_LOCATION()) + 5;
        uint256 base = uint256(keccak256(abi.encode(validationID, mappingSlot)));

        // status
        vm.store(address(validatorManager), bytes32(base), bytes32(uint256(ValidatorStatus.Active)));
        // nodeID: short bytes are stored in place, left-aligned, with length * 2 in the lowest byte.
        bytes32 nodeIDWord =
            abi.decode(abi.encodePacked(nodeID, new bytes(32 - nodeID.length)), (bytes32));
        vm.store(
            address(validatorManager),
            bytes32(base + 1),
            nodeIDWord | bytes32(uint256(nodeID.length * 2))
        );
        // startingWeight | messageNonce | weight | startedAt, packed as four uint64s.
        uint256 packed = uint256(DEFAULT_WEIGHT) | (uint256(messageNonce) << 64)
            | (uint256(DEFAULT_WEIGHT) << 128) | (uint256(DEFAULT_REGISTRATION_TIMESTAMP) << 192);
        vm.store(address(validatorManager), bytes32(base + 2), bytes32(packed));
        // endedAt
        vm.store(address(validatorManager), bytes32(base + 3), bytes32(0));
    }

    function _setUpInitiateValidatorRegistration(
        bytes memory nodeID,
        bytes32 subnetID,
        uint64 weight,
        bytes memory blsPublicKey,
        address rewardRecipient
    ) internal returns (bytes32) {
        uint64 registrationExpiry = uint64(block.timestamp) + 1 days;

        (bytes32 validationID, bytes memory registerL1ValidatorMessage) = ValidatorMessages.packRegisterL1ValidatorMessage(
            ValidatorMessages.ValidationPeriod({
                nodeID: nodeID,
                subnetID: subnetID,
                blsPublicKey: blsPublicKey,
                registrationExpiry: registrationExpiry,
                remainingBalanceOwner: DEFAULT_P_CHAIN_OWNER,
                disableOwner: DEFAULT_P_CHAIN_OWNER,
                weight: weight
            })
        );

        bytes20 fixedID = _fixedNodeID(nodeID);
        _mockSendWarpMessage(registerL1ValidatorMessage, bytes32(0));

        _beforeSend(_weightToValue(weight), address(this));
        vm.expectEmit(true, true, true, true, address(validatorManager));
        emit InitiatedValidatorRegistration(
            validationID, fixedID, bytes32(0), registrationExpiry, weight
        );

        _beforeRegisterValidator(validationID, rewardRecipient);
        _initiateValidatorRegistration({
            nodeID: nodeID,
            blsPublicKey: blsPublicKey,
            remainingBalanceOwner: DEFAULT_P_CHAIN_OWNER,
            disableOwner: DEFAULT_P_CHAIN_OWNER,
            weight: weight,
            rewardRecipient: rewardRecipient
        });

        return validationID;
    }

    function _registerValidator(
        bytes memory nodeID,
        bytes32 subnetID,
        uint64 weight,
        bytes memory blsPublicKey,
        uint64 registrationTimestamp,
        address rewardRecipient
    ) internal returns (bytes32 validationID) {
        validationID = _setUpInitiateValidatorRegistration(
            nodeID, subnetID, weight, blsPublicKey, rewardRecipient
        );
        bytes memory l1ValidatorRegistrationMessage =
            ValidatorMessages.packL1ValidatorRegistrationMessage(validationID, true);

        _mockGetPChainWarpMessage(l1ValidatorRegistrationMessage, true);

        vm.warp(registrationTimestamp);
        vm.expectEmit(true, true, true, true, address(validatorManager));
        emit CompletedValidatorRegistration(validationID, weight);

        _completeValidatorRegistration(0);
    }

    function _initiateValidatorRemoval(
        bytes32 validationID,
        uint64 completionTimestamp,
        bytes memory setWeightMessage,
        bool includeUptime,
        bytes memory uptimeMessage,
        bool force
    ) internal {
        _mockSendWarpMessage(setWeightMessage, bytes32(0));
        if (includeUptime) {
            _mockGetUptimeWarpMessage(uptimeMessage, true);
        }

        vm.warp(completionTimestamp);
        if (force) {
            _forceInitiateValidatorRemoval(validationID, includeUptime);
        } else {
            _initiateValidatorRemoval(validationID, includeUptime);
        }
    }

    function _registerDefaultValidator() internal returns (bytes32 validationID) {
        return _registerValidator({
            nodeID: DEFAULT_NODE_ID,
            subnetID: DEFAULT_SUBNET_ID,
            weight: DEFAULT_WEIGHT,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            registrationTimestamp: DEFAULT_REGISTRATION_TIMESTAMP,
            rewardRecipient: address(this)
        });
    }

    function _registerDefaultValidatorWithRecipient(
        address rewardRecipient
    ) internal returns (bytes32 validationID) {
        return _registerValidator({
            nodeID: DEFAULT_NODE_ID,
            subnetID: DEFAULT_SUBNET_ID,
            weight: DEFAULT_WEIGHT,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY,
            registrationTimestamp: DEFAULT_REGISTRATION_TIMESTAMP,
            rewardRecipient: rewardRecipient
        });
    }

    // Registers the default validator and takes it all the way through removal, leaving it
    // Completed. Virtual because what a removal requires differs between the suites.
    function _registerAndCompleteDefaultValidator()
        internal
        virtual
        returns (bytes32 validationID)
    {
        validationID = _registerDefaultValidator();
        bytes memory setWeightMessage =
            ValidatorMessages.packL1ValidatorWeightMessage(validationID, 1, 0);
        bytes memory uptimeMessage;
        _initiateValidatorRemoval({
            validationID: validationID,
            completionTimestamp: DEFAULT_COMPLETION_TIMESTAMP,
            setWeightMessage: setWeightMessage,
            includeUptime: false,
            uptimeMessage: uptimeMessage,
            force: false
        });

        bytes memory l1ValidatorRegistrationMessage =
            ValidatorMessages.packL1ValidatorRegistrationMessage(validationID, false);

        _mockGetPChainWarpMessage(l1ValidatorRegistrationMessage, true);

        vm.expectEmit(true, true, true, true, address(validatorManager));
        emit CompletedValidatorRemoval(validationID);

        _completeValidatorRemoval(0);
    }

    function _mockSendWarpMessage(
        bytes memory payload,
        bytes32 expectedMessageID
    ) internal {
        vm.mockCall(
            WARP_PRECOMPILE_ADDRESS,
            abi.encode(IWarpMessenger.sendWarpMessage.selector),
            abi.encode(expectedMessageID)
        );
        vm.expectCall(
            WARP_PRECOMPILE_ADDRESS, abi.encodeCall(IWarpMessenger.sendWarpMessage, payload)
        );
    }

    function _mockGetPChainWarpMessage(
        bytes memory expectedPayload,
        bool valid
    ) internal {
        vm.mockCall(
            WARP_PRECOMPILE_ADDRESS,
            abi.encodeWithSelector(IWarpMessenger.getVerifiedWarpMessage.selector, uint32(0)),
            abi.encode(
                WarpMessage({
                    sourceChainID: validatorManager.P_CHAIN_BLOCKCHAIN_ID(),
                    originSenderAddress: address(0),
                    payload: expectedPayload
                }),
                valid
            )
        );
        vm.expectCall(
            WARP_PRECOMPILE_ADDRESS, abi.encodeCall(IWarpMessenger.getVerifiedWarpMessage, 0)
        );
    }

    function _mockGetUptimeWarpMessage(
        bytes memory expectedPayload,
        bool valid
    ) internal {
        vm.mockCall(
            WARP_PRECOMPILE_ADDRESS,
            abi.encodeWithSelector(IWarpMessenger.getVerifiedWarpMessage.selector, uint32(0)),
            abi.encode(
                WarpMessage({
                    sourceChainID: DEFAULT_SOURCE_BLOCKCHAIN_ID,
                    originSenderAddress: address(0),
                    payload: expectedPayload
                }),
                valid
            )
        );
        vm.expectCall(
            WARP_PRECOMPILE_ADDRESS, abi.encodeCall(IWarpMessenger.getVerifiedWarpMessage, 0)
        );
    }

    function _mockGetBlockchainID() internal {
        _mockGetBlockchainID(DEFAULT_SOURCE_BLOCKCHAIN_ID);
    }

    function _mockGetBlockchainID(
        bytes32 blockchainID
    ) internal {
        vm.mockCall(
            WARP_PRECOMPILE_ADDRESS,
            abi.encodeWithSelector(IWarpMessenger.getBlockchainID.selector),
            abi.encode(blockchainID)
        );
        vm.expectCall(
            WARP_PRECOMPILE_ADDRESS, abi.encodeWithSelector(IWarpMessenger.getBlockchainID.selector)
        );
    }

    function _mockInitializeValidatorSet(
        bytes32 conversionID
    ) internal {
        _mockGetPChainWarpMessage(
            ValidatorMessages.packSubnetToL1ConversionMessage(conversionID), true
        );
    }

    function _initiateValidatorRegistration(
        bytes memory nodeID,
        bytes memory blsPublicKey,
        PChainOwner memory remainingBalanceOwner,
        PChainOwner memory disableOwner,
        uint64 weight,
        address rewardRecipient
    ) internal virtual returns (bytes32);

    function _initiateValidatorRegistration(
        bytes memory nodeID,
        bytes memory blsPublicKey,
        PChainOwner memory remainingBalanceOwner,
        PChainOwner memory disableOwner,
        uint64 weight
    ) internal returns (bytes32) {
        return _initiateValidatorRegistration({
            nodeID: nodeID,
            blsPublicKey: blsPublicKey,
            remainingBalanceOwner: remainingBalanceOwner,
            disableOwner: disableOwner,
            weight: weight,
            rewardRecipient: address(this)
        });
    }

    function _completeValidatorRegistration(
        uint32 messageIndex
    ) internal virtual returns (bytes32);

    function _initiateValidatorRemoval(
        bytes32 validationID,
        bool includeUptime
    ) internal virtual;

    function _forceInitiateValidatorRemoval(
        bytes32 validationID,
        bool includeUptime
    ) internal virtual;

    function _completeValidatorRemoval(
        uint32 messageIndex
    ) internal virtual returns (bytes32);

    function _setUp() internal virtual returns (IACP99Manager);

    function _beforeSend(
        uint256 amount,
        address spender
    ) internal virtual;

    function _beforeRegisterValidator(
        bytes32 validationID,
        address rewardRecipient
    ) internal virtual;

    function _defaultConversionData() internal view returns (ConversionData memory) {
        InitialValidator[] memory initialValidators = new InitialValidator[](2);
        // The first initial validator has a high weight relative to the default PoS validator weight
        // to avoid churn issues
        initialValidators[0] = InitialValidator({
            nodeID: DEFAULT_INITIAL_VALIDATOR_NODE_ID_1,
            weight: DEFAULT_INITIAL_VALIDATOR_WEIGHT,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY
        });
        // The second initial validator has a low weight so that it can be safely removed in tests
        initialValidators[1] = InitialValidator({
            nodeID: DEFAULT_INITIAL_VALIDATOR_NODE_ID_2,
            weight: DEFAULT_WEIGHT,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY
        });

        // Confirm the total initial weight
        uint64 initialWeight;
        for (uint256 i = 0; i < initialValidators.length; i++) {
            initialWeight += initialValidators[i].weight;
        }
        assertEq(initialWeight, DEFAULT_INITIAL_TOTAL_WEIGHT);

        return ConversionData({
            subnetID: DEFAULT_SUBNET_ID,
            validatorManagerBlockchainID: DEFAULT_SOURCE_BLOCKCHAIN_ID,
            validatorManagerAddress: address(validatorManager),
            initialValidators: initialValidators
        });
    }

    function _defaultConversionDataWeightsTooLow() internal view returns (ConversionData memory) {
        InitialValidator[] memory initialValidators = new InitialValidator[](2);

        initialValidators[0] = InitialValidator({
            nodeID: DEFAULT_INITIAL_VALIDATOR_NODE_ID_1,
            weight: 1,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY
        });
        initialValidators[1] = InitialValidator({
            nodeID: DEFAULT_INITIAL_VALIDATOR_NODE_ID_2,
            weight: 3,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY
        });

        return ConversionData({
            subnetID: DEFAULT_SUBNET_ID,
            validatorManagerBlockchainID: DEFAULT_SOURCE_BLOCKCHAIN_ID,
            validatorManagerAddress: address(validatorManager),
            initialValidators: initialValidators
        });
    }

    function _defaultConversionDataTotalWeight5() internal view returns (ConversionData memory) {
        InitialValidator[] memory initialValidators = new InitialValidator[](2);

        initialValidators[0] = InitialValidator({
            nodeID: DEFAULT_INITIAL_VALIDATOR_NODE_ID_1,
            weight: 1,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY
        });
        initialValidators[1] = InitialValidator({
            nodeID: DEFAULT_INITIAL_VALIDATOR_NODE_ID_2,
            weight: 4,
            blsPublicKey: DEFAULT_BLS_PUBLIC_KEY
        });

        return ConversionData({
            subnetID: DEFAULT_SUBNET_ID,
            validatorManagerBlockchainID: DEFAULT_SOURCE_BLOCKCHAIN_ID,
            validatorManagerAddress: address(validatorManager),
            initialValidators: initialValidators
        });
    }

    // This needs to be kept in line with the contract conversions, but we can't make external calls
    // to the contract and use vm.expectRevert at the same time.
    // These are okay to use for PoA as well, because they're just used for conversions inside the tests.
    function _valueToWeight(
        uint256 value
    ) internal pure returns (uint64) {
        return uint64(value / 1e12);
    }

    // This needs to be kept in line with the contract conversions, but we can't make external calls
    // to the contract and use vm.expectRevert at the same time.
    // These are okay to use for PoA as well, because they're just used for conversions inside the tests.
    function _weightToValue(
        uint64 weight
    ) internal pure returns (uint256) {
        return uint256(weight) * 1e12;
    }

    function _defaultSettings(
        address admin
    ) internal pure returns (ValidatorManagerSettings memory) {
        return ValidatorManagerSettings({
            admin: admin,
            subnetID: DEFAULT_SUBNET_ID,
            churnPeriodSeconds: DEFAULT_CHURN_PERIOD,
            maximumChurnPercentage: DEFAULT_MAXIMUM_CHURN_PERCENTAGE
        });
    }

    function _erc7201StorageSlot(
        bytes memory storageName
    ) internal pure returns (bytes32) {
        return keccak256(
            abi.encode(
            uint256(keccak256(abi.encodePacked("avalanche-icm.storage.", storageName))) - 1
        )
        ) & ~bytes32(uint256(0xff));
    }

    function _fixedNodeID(
        bytes memory nodeID
    ) internal pure returns (bytes20) {
        bytes20 fixedID;
        // solhint-disable-next-line no-inline-assembly
        assembly {
            fixedID := mload(add(nodeID, 32))
        }
        return fixedID;
    }
}
