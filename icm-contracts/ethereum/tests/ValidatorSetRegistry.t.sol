// (c) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.
// SPDX-License-Identifier: LicenseRef-Ecosystem
pragma solidity ^0.8.30;

import {Test} from "@forge-std/Test.sol";
import {ValidatorSetRegistry} from "../ValidatorSetRegistry.sol";
import {ValidatorSets, ValidatorSetMerkleCommitment} from "../utils/ValidatorSets.sol";
import {ICMMessage} from "../../common/ICM.sol";
import {IWarpMessenger} from "@subnet-evm/IWarpMessenger.sol";
import {
    TeleporterMessageV2,
    TeleporterV2Parsing,
    TeleporterICMMessage
} from "../../common/TeleporterMessageV2.sol";

/// @dev Minimal stand-in for a TeleporterMessengerV2: exposes the adapter it sends through.
contract TestTeleporter {
    address public immutable messageSender;

    constructor(
        address messageSender_
    ) {
        messageSender = messageSender_;
    }
}

/**
 * @dev Fixtures shared by the tests of every ValidatorSetRegistry implementation.
 *
 * The suites in this file cover the behavior that the implementations inherit from
 * ValidatorSetRegistry. They are abstract: the tests of each implementation inherit them, and
 * provide the hooks below, which hide how that implementation's attestations are produced.
 * Tests of how an implementation checks an attestation stay with that implementation.
 */
abstract contract ValidatorSetRegistryTest is Test {
    uint32 public constant NETWORK_ID = 1;
    bytes32 public constant PCHAIN_BLOCKCHAIN_ID =
        0x3d0ad12b8ee8928edf248ca91ca55600fb383f07c32bff1d6dec472b25cf59a7;
    bytes32 public constant UNREGISTERED_BLOCKCHAIN_ID =
        0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef;
    bytes32 internal constant _NEW_CHAIN_ID =
        0xabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcd;

    ValidatorSetRegistry internal _registry;

    /// @dev Deploys a registry bootstrapped with a P-chain validator set commitment.
    function _deployRegistry(
        bool allowPChainFallback
    ) internal virtual returns (ValidatorSetRegistry);

    /**
     * @dev Prepares a validator set for a new L1, and returns the root and total weight to
     * register it with. Once it is registered for `blockchainID`, that set can attest to messages
     * through {_signedICMMessage}.
     */
    function _newL1ValidatorSet(
        bytes32 blockchainID
    ) internal virtual returns (bytes32 root, uint64 totalWeight);

    /**
     * @dev Builds an ICMMessage for register and update, attested by the whole validator set
     * registered for `signingChainID`. Uses `signingChainID` as the warp source and address(0) as
     * the origin sender, matching the warp preimage that verifyICMMessage reconstructs.
     */
    function _signedICMMessage(
        bytes32 signingChainID,
        bytes memory rawMessage
    ) internal view virtual returns (ICMMessage memory);

    /**
     * @dev Builds the verifyMessage warp preimage (address(_registry) sender) and a message with no
     * attestation over it.
     */
    function _buildICMMessage(
        bytes32 sourceBlockchainID
    ) internal view returns (TeleporterICMMessage memory, bytes memory) {
        TeleporterMessageV2 memory inner;
        bytes memory innerSerialized = TeleporterV2Parsing.packTeleporterMessageV2(inner);
        bytes memory signedData = ValidatorSets.buildUnsignedWarpMessage(
            NETWORK_ID, sourceBlockchainID, address(_registry), innerSerialized
        );
        TeleporterICMMessage memory message = TeleporterICMMessage({
            message: inner,
            sourceNetworkID: NETWORK_ID,
            sourceBlockchainID: sourceBlockchainID,
            attestation: new bytes(0)
        });
        return (message, signedData);
    }

    /// @dev Builds an ICMMessage for register and update that carries no attestation.
    function _unsignedICMMessage(
        bytes32 sourceBlockchainID,
        bytes memory rawMessage
    ) internal pure returns (ICMMessage memory) {
        return ICMMessage({
            rawMessage: rawMessage,
            sourceNetworkID: NETWORK_ID,
            sourceBlockchainID: sourceBlockchainID,
            attestation: new bytes(0)
        });
    }

    /// @dev Serializes a validator set commitment at P-chain height 2.
    function _commitment(
        bytes32 blockchainID,
        bytes32 root,
        uint64 totalWeight
    ) internal pure returns (bytes memory) {
        return _commitmentAt(blockchainID, root, totalWeight, 2);
    }

    /// @dev Serializes a validator set commitment whose P-chain timestamp equals its height.
    function _commitmentAt(
        bytes32 blockchainID,
        bytes32 root,
        uint64 totalWeight,
        uint64 pChainHeight
    ) internal pure returns (bytes memory) {
        return ValidatorSets.serializeMerkleCommitment(
            ValidatorSetMerkleCommitment({
                avalancheBlockchainID: blockchainID,
                root: root,
                totalWeight: totalWeight,
                pChainHeight: pChainHeight,
                pChainTimestamp: pChainHeight
            })
        );
    }
}

/**
 * @dev The checks verifyMessage makes before it looks at the attestation.
 */
abstract contract ValidatorSetRegistryVerifyMessageTest is ValidatorSetRegistryTest {
    function setUp() public virtual {
        _registry = _deployRegistry(true);
    }

    /// @dev verifyMessage reverts when the source blockchain ID has no commitment.
    function testVerifyMessageUnregisteredSourceReverts() public {
        (TeleporterICMMessage memory message,) = _buildICMMessage(UNREGISTERED_BLOCKCHAIN_ID);

        vm.expectRevert(bytes("No validator set registered to given ID"));
        _registry.verifyMessage(message);
    }

    /// @dev verifyMessage reverts on a network ID mismatch (source is registered).
    function testVerifyMessageNetworkMismatchReverts() public {
        (TeleporterICMMessage memory message,) = _buildICMMessage(PCHAIN_BLOCKCHAIN_ID);
        message.sourceNetworkID = NETWORK_ID + 1;

        vm.expectRevert(bytes("Network ID mismatch"));
        _registry.verifyMessage(message);
    }
}

/**
 * @dev Tests for register and update. Register tests prove new chains can be added under P-chain
 * attestations. Update tests prove an existing chain's commitment can be replaced under its own
 * attestation or, with the fallback enabled, the P-chain's.
 */
abstract contract ValidatorSetRegistryRegisterUpdateTest is ValidatorSetRegistryTest {
    function setUp() public virtual {
        _registry = _deployRegistry(true);
    }

    /// @dev First registration of a new chain, attested by the P-chain set.
    function testRegisterNewChainSuccess() public {
        bytes memory raw = _commitment(_NEW_CHAIN_ID, bytes32(uint256(0xABABA)), 10);

        _registry.registerValidatorSet(
            _signedICMMessage(PCHAIN_BLOCKCHAIN_ID, raw), PCHAIN_BLOCKCHAIN_ID
        );

        ValidatorSetMerkleCommitment memory stored =
            _registry.getValidatorSetCommitment(_NEW_CHAIN_ID);
        assertEq(stored.avalancheBlockchainID, _NEW_CHAIN_ID);
        assertEq(stored.root, bytes32(uint256(0xABABA)));
        assertEq(stored.totalWeight, 10);
        assertEq(stored.pChainHeight, 2);
        assertEq(stored.pChainTimestamp, 2);
    }

    /// @dev registerValidatorSet reverts when the message's network ID doesn't match.
    function testRegisterRevertsOnNetworkMismatch() public {
        ICMMessage memory message = _unsignedICMMessage(
            PCHAIN_BLOCKCHAIN_ID, _commitment(_NEW_CHAIN_ID, bytes32(uint256(0xABABA)), 10)
        );
        message.sourceNetworkID = NETWORK_ID + 1;

        vm.expectRevert(bytes("Network ID mismatch"));
        _registry.registerValidatorSet(message, PCHAIN_BLOCKCHAIN_ID);
    }

    /// @dev Update of the P-chain's own commitment, which is registered at construction, attested
    /// by the currently stored P-chain set.
    function testUpdateExistingChainSuccess() public {
        bytes memory raw = _commitment(PCHAIN_BLOCKCHAIN_ID, bytes32(uint256(0xABABA)), 10);

        _registry.registerValidatorSet(
            _signedICMMessage(PCHAIN_BLOCKCHAIN_ID, raw), PCHAIN_BLOCKCHAIN_ID
        );

        ValidatorSetMerkleCommitment memory stored =
            _registry.getValidatorSetCommitment(PCHAIN_BLOCKCHAIN_ID);
        assertEq(stored.root, bytes32(uint256(0xABABA)));
        assertEq(stored.totalWeight, 10);
        assertEq(stored.pChainHeight, 2);
    }

    /// @dev Update of the P-chain's own commitment (registered at construction with height 1)
    /// reverts when the new commitment's height doesn't exceed the stored one.
    function testUpdateExistingChainRevertsOldBlockheight() public {
        ValidatorSetMerkleCommitment memory oldCommitment =
            _registry.getValidatorSetCommitment(PCHAIN_BLOCKCHAIN_ID);
        bytes memory raw = _commitmentAt(PCHAIN_BLOCKCHAIN_ID, bytes32(uint256(0xABABA)), 10, 1);
        ICMMessage memory message = _signedICMMessage(PCHAIN_BLOCKCHAIN_ID, raw);

        vm.expectRevert(bytes("Block height of commitment is too old"));
        _registry.registerValidatorSet(message, PCHAIN_BLOCKCHAIN_ID);

        ValidatorSetMerkleCommitment memory stored =
            _registry.getValidatorSetCommitment(PCHAIN_BLOCKCHAIN_ID);
        assertEq(stored.root, oldCommitment.root);
        assertEq(stored.totalWeight, oldCommitment.totalWeight);
        assertEq(stored.pChainHeight, oldCommitment.pChainHeight);
    }

    /// @dev Reverts when the payload chain isn't registered and the signer isn't the P-chain.
    function testUpdateRevertsOnUnregisteredChain() public {
        ICMMessage memory message = _unsignedICMMessage(
            UNREGISTERED_BLOCKCHAIN_ID,
            _commitment(UNREGISTERED_BLOCKCHAIN_ID, bytes32(uint256(0xABABA)), 10)
        );

        vm.expectRevert(bytes("Initial registration must be signed by the P-Chain"));
        _registry.registerValidatorSet(message, UNREGISTERED_BLOCKCHAIN_ID);
    }

    /// @dev Reverts when a first-time registration is self-signed rather than P-chain signed.
    function testRegisterRevertsOnSelfSignedFirstTimeRegistration() public {
        ICMMessage memory message = _unsignedICMMessage(
            _NEW_CHAIN_ID, _commitment(_NEW_CHAIN_ID, bytes32(uint256(0xABABA)), 10)
        );

        // Can't self-sign before being registered
        vm.expectRevert(bytes("Initial registration must be signed by the P-Chain"));
        _registry.registerValidatorSet(message, _NEW_CHAIN_ID);
    }

    /// @dev Once a chain is registered, an update whose signing chain is neither the chain itself
    /// nor the P-chain reverts, even if the P-chain set attested to the message.
    function testRegisterRevertsOnInvalidSigningChain() public {
        _registerNewChain(bytes32(uint256(0xABABA)), 10);

        ICMMessage memory update = _signedICMMessage(
            PCHAIN_BLOCKCHAIN_ID, _commitmentAt(_NEW_CHAIN_ID, bytes32(uint256(0xCAFE)), 20, 5)
        );

        vm.expectRevert(bytes("Invalid signing chain"));
        _registry.registerValidatorSet(update, UNREGISTERED_BLOCKCHAIN_ID);
    }

    /**
     * @dev The fallback path: a registered L1's commitment is updated via a P-chain attestation
     * rather than the L1's own. This covers the scenario where an intermediate update was missed
     * and the L1's previous validators can no longer form a quorum.
     */
    function testUpdateRegisteredChainViaPChainSignature() public {
        _registerNewChain(bytes32(uint256(0xABABA)), 10);

        _registry.registerValidatorSet(
            _signedICMMessage(
                PCHAIN_BLOCKCHAIN_ID, _commitmentAt(_NEW_CHAIN_ID, bytes32(uint256(0xCAFE)), 20, 5)
            ),
            PCHAIN_BLOCKCHAIN_ID
        );

        ValidatorSetMerkleCommitment memory stored =
            _registry.getValidatorSetCommitment(_NEW_CHAIN_ID);
        assertEq(stored.root, bytes32(uint256(0xCAFE)));
        assertEq(stored.totalWeight, 20);
        assertEq(stored.pChainHeight, 5);
    }

    /// @dev With fallback disabled, a P-chain attested update of a registered L1 reverts.
    function testUpdateRevertsPChainFallbackDisabled() public {
        _registry = _deployRegistry(false);
        _registerNewChain(bytes32(uint256(0xABABA)), 10);

        ICMMessage memory update = _signedICMMessage(
            PCHAIN_BLOCKCHAIN_ID, _commitmentAt(_NEW_CHAIN_ID, bytes32(uint256(0xCAFE)), 20, 5)
        );

        vm.expectRevert(bytes("Invalid signing chain"));
        _registry.registerValidatorSet(update, PCHAIN_BLOCKCHAIN_ID);
    }

    /**
     * @dev Happy path for the L1 self-signed update flow:
     *   1. The P-chain registers a new L1 with a commitment to the L1's validator set.
     *   2. The L1's own validators attest to an update of the L1's commitment.
     *   3. The commitment is updated.
     */
    function testL1SelfSignedUpdateSuccess() public {
        (bytes32 l1Root, uint64 l1TotalWeight) = _newL1ValidatorSet(_NEW_CHAIN_ID);
        _registerNewChain(l1Root, l1TotalWeight);

        // Check the L1 is now registered
        ValidatorSetMerkleCommitment memory afterRegistration =
            _registry.getValidatorSetCommitment(_NEW_CHAIN_ID);
        assertEq(afterRegistration.root, l1Root);
        assertEq(afterRegistration.totalWeight, l1TotalWeight);

        // Self-signed update: the signer is the L1, attesting against the L1's stored commitment.
        _registry.registerValidatorSet(
            _signedICMMessage(
                _NEW_CHAIN_ID, _commitmentAt(_NEW_CHAIN_ID, bytes32(uint256(0xABABA)), 10, 5)
            ),
            _NEW_CHAIN_ID
        );

        ValidatorSetMerkleCommitment memory stored =
            _registry.getValidatorSetCommitment(_NEW_CHAIN_ID);
        assertEq(stored.root, bytes32(uint256(0xABABA)));
        assertEq(stored.totalWeight, 10);
        assertEq(stored.pChainHeight, 5);
        assertEq(stored.pChainTimestamp, 5);
    }

    /// @dev Registers _NEW_CHAIN_ID at P-chain height 2 under a P-chain attestation.
    function _registerNewChain(
        bytes32 root,
        uint64 totalWeight
    ) internal {
        _registry.registerValidatorSet(
            _signedICMMessage(PCHAIN_BLOCKCHAIN_ID, _commitment(_NEW_CHAIN_ID, root, totalWeight)),
            PCHAIN_BLOCKCHAIN_ID
        );
    }
}

/**
 * @dev sendMessage turns a caller-supplied message into a Warp message that the destination chain
 * will accept as authentic, so only the messenger named in the message, or the adapter that
 * messenger sends through, may call it. Anyone else calling it directly would otherwise be able to
 * forge messages from any application.
 */
abstract contract ValidatorSetRegistrySendMessageTest is ValidatorSetRegistryTest {
    address private constant _WARP_PRECOMPILE_ADDRESS = 0x0200000000000000000000000000000000000005;
    address private constant _WRAPPER_ADAPTER = address(0xA11CE);
    address private constant _ATTACKER = address(0xBAD);

    TestTeleporter private _teleporter;

    function setUp() public virtual {
        _registry = _deployRegistry(true);
        _teleporter = new TestTeleporter(_WRAPPER_ADAPTER);
        // The Warp precompile does not exist in the test VM. Give it code so its calls can be mocked.
        vm.etch(_WARP_PRECOMPILE_ADDRESS, hex"00");
        vm.mockCall(
            _WARP_PRECOMPILE_ADDRESS,
            abi.encodeWithSelector(IWarpMessenger.sendWarpMessage.selector),
            abi.encode(bytes32(0))
        );
    }

    function testSendMessageFromOriginTeleporter() public {
        TeleporterMessageV2 memory message = _message();
        vm.expectCall(
            _WARP_PRECOMPILE_ADDRESS,
            abi.encodeWithSelector(IWarpMessenger.sendWarpMessage.selector)
        );
        vm.prank(address(_teleporter));
        _registry.sendMessage(message);
    }

    function testSendMessageFromOriginTeleporterAdapter() public {
        TeleporterMessageV2 memory message = _message();
        vm.expectCall(
            _WARP_PRECOMPILE_ADDRESS,
            abi.encodeWithSelector(IWarpMessenger.sendWarpMessage.selector)
        );
        vm.prank(_WRAPPER_ADAPTER);
        _registry.sendMessage(message);
    }

    function testSendMessageRevertsForUnauthorizedSender() public {
        TeleporterMessageV2 memory message = _message();
        vm.prank(_ATTACKER);
        vm.expectRevert("unauthorized sender");
        _registry.sendMessage(message);
    }

    function testSendMessageRevertsWhenOriginTeleporterIsNotAContract() public {
        // Looking up the messenger's adapter fails on an address without code, which rejects the send.
        TeleporterMessageV2 memory message = _message();
        message.originTeleporterAddress = address(0xBEEF);
        vm.prank(_ATTACKER);
        vm.expectRevert();
        _registry.sendMessage(message);
    }

    function testSendMessageRevertsForAdapterOfAnotherTeleporter() public {
        // The attacker's own messenger may name any adapter, but a message it originates carries the
        // attacker's messenger address, which the destination messenger rejects. Naming the real
        // messenger while calling from another adapter must fail here.
        TestTeleporter attackerTeleporter = new TestTeleporter(_ATTACKER);
        TeleporterMessageV2 memory message = _message();
        message.originTeleporterAddress = address(attackerTeleporter);
        vm.prank(_WRAPPER_ADAPTER);
        vm.expectRevert("unauthorized sender");
        _registry.sendMessage(message);
    }

    function _message() internal view returns (TeleporterMessageV2 memory message) {
        message.originTeleporterAddress = address(_teleporter);
        message.destinationBlockchainID = bytes32(uint256(2));
        message.message = hex"deadbeef";
    }
}
