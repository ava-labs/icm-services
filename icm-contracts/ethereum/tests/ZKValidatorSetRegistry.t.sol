// (c) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.
// SPDX-License-Identifier: LicenseRef-Ecosystem
pragma solidity ^0.8.30;

import {ZKValidatorSetRegistry} from "../ZKValidatorSetRegistry.sol";
import {ValidatorSetRegistry} from "../ValidatorSetRegistry.sol";
import {ValidatorSets, ValidatorSetMerkleCommitment} from "../utils/ValidatorSets.sol";
import {ISP1Verifier} from "@sp1-contracts/ISP1Verifier.sol";
import {ICMMessage} from "../../common/ICM.sol";
import {TeleporterICMMessage} from "../../common/TeleporterMessageV2.sol";
import {
    ValidatorSetRegistryTest,
    ValidatorSetRegistryVerifyMessageTest,
    ValidatorSetRegistryRegisterUpdateTest,
    ValidatorSetRegistrySendMessageTest
} from "./ValidatorSetRegistry.t.sol";

/**
 * @dev This mock verifier does not check the vkey, public values, or
 * proof bytes. The proof soundness is out of scope for these unit tests.
 */
contract MockSP1Verifier is ISP1Verifier {
    bool public shouldRevert;

    function setShouldRevert(
        bool v
    ) external {
        shouldRevert = v;
    }

    function verifyProof(
        bytes32,
        bytes calldata,
        bytes calldata
    ) external view {
        require(!shouldRevert, "mock: invalid proof");
    }
}

/**
 * @dev Deploys ZKValidatorSetRegistry with a mocked SP1 verifier for the shared suites, and
 * produces its attestations, which carry the public values the proof commits to and the proof.
 */
abstract contract ZKValidatorSetRegistryCommon is ValidatorSetRegistryTest {
    // Opaque to the contract: it only compares these bytes against the committed public values.
    bytes32 public constant PCHAIN_GENESIS_ROOT = bytes32(uint256(0xC0FFEE));
    uint64 public constant PCHAIN_TOTAL_WEIGHT = 100;
    bytes32 public constant PROGRAM_VKEY = bytes32(uint256(0x1111));

    MockSP1Verifier internal _verifier;

    /**
     * @dev Sets up and deploys a mock verifier and ZKValidatorSetRegistry bootstrapped with a
     * P-chain commitment under PCHAIN_GENESIS_ROOT.
     */
    function _deployRegistry(
        bool allowPChainFallback
    ) internal override returns (ValidatorSetRegistry) {
        _verifier = new MockSP1Verifier();
        return new ZKValidatorSetRegistry({
            avalancheNetworkID_: NETWORK_ID,
            pChainID_: PCHAIN_BLOCKCHAIN_ID,
            pChainGenesisRoot: PCHAIN_GENESIS_ROOT,
            pChainTotalWeight: PCHAIN_TOTAL_WEIGHT,
            pChainHeight: 1,
            pChainTimestamp: 1,
            allowPChainFallback_: allowPChainFallback,
            sp1Verifier_: _verifier,
            attestationProgramVKey_: PROGRAM_VKEY
        });
    }

    /// @dev The public values commit to the stored root of the signing chain, and to its whole weight.
    function _signedICMMessage(
        bytes32 signingChainID,
        bytes memory rawMessage
    ) internal view override returns (ICMMessage memory) {
        ValidatorSetMerkleCommitment memory signing =
            _registry.getValidatorSetCommitment(signingChainID);
        return _signedICMMessage(signingChainID, rawMessage, signing.root, signing.totalWeight);
    }

    /// @dev The root is opaque to the contract, so an L1's validator set is any root and weight.
    function _newL1ValidatorSet(
        bytes32
    ) internal pure override returns (bytes32, uint64) {
        return (bytes32(uint256(0x1111)), 100);
    }

    function _publicValues(
        bytes32 sourceBlockchainID,
        bytes32 root,
        bytes memory signedData,
        uint64 signedWeight
    ) internal pure returns (bytes memory) {
        return abi.encode(
            ZKValidatorSetRegistry.PublicValues({
                sourceBlockchainID: sourceBlockchainID,
                root: root,
                messageHash: sha256(signedData),
                signedWeight: signedWeight
            })
        );
    }

    function _attestation(
        bytes memory publicValues
    ) internal pure returns (bytes memory) {
        return abi.encode(publicValues, bytes("proof"));
    }

    function _validAttestation(
        bytes32 sourceBlockchainID,
        bytes32 root,
        bytes memory signedData,
        uint64 signedWeight
    ) internal pure returns (bytes memory) {
        return _attestation(_publicValues(sourceBlockchainID, root, signedData, signedWeight));
    }

    /**
     * @dev Builds an ICMMessage for register and update. Uses address(0) as the origin sender,
     * matching the warp preimage that verifyICMMessage reconstructs. pv.sourceBlockchainID is
     * set to the warp source (which equals the signingChainID in these tests), and pvRoot is
     * the stored root of the signing chain.
     */
    function _signedICMMessage(
        bytes32 warpSourceBlockchainID,
        bytes memory rawMessage,
        bytes32 pvRoot,
        uint64 signedWeight
    ) internal pure returns (ICMMessage memory) {
        bytes memory signedData = ValidatorSets.buildUnsignedWarpMessage(
            NETWORK_ID, warpSourceBlockchainID, address(0), rawMessage
        );
        return ICMMessage({
            rawMessage: rawMessage,
            sourceNetworkID: NETWORK_ID,
            sourceBlockchainID: warpSourceBlockchainID,
            attestation: _validAttestation(warpSourceBlockchainID, pvRoot, signedData, signedWeight)
        });
    }
}

/**
 * @dev Tests for the ZKValidatorSetRegistry.verifyMessage pipeline. The registry is
 * bootstrapped with a P-chain commitment and the SP1 verifier is mocked, so each test isolates
 * either the binding checks (sourceBlockchainID, root, messageHash, quorum) or the proof verification.
 */
contract ZKValidatorSetRegistryVerifyMessageTest is
    ZKValidatorSetRegistryCommon,
    ValidatorSetRegistryVerifyMessageTest
{
    /// @dev A malformed attestation fails to abi.decode and reverts.
    function testVerifyMessageMalformedAttestationReverts() public {
        (TeleporterICMMessage memory message,) = _buildICMMessage(PCHAIN_BLOCKCHAIN_ID);
        message.attestation = hex"deadbeef";

        vm.expectRevert();
        _registry.verifyMessage(message);
    }

    /// @dev Returns false when the committed sourceBlockchainID doesn't match the message.
    function testVerifyMessageWrongSourceBlockchainID() public {
        (TeleporterICMMessage memory message, bytes memory signedData) =
            _buildICMMessage(PCHAIN_BLOCKCHAIN_ID);
        message.attestation =
            _validAttestation(UNREGISTERED_BLOCKCHAIN_ID, PCHAIN_GENESIS_ROOT, signedData, 100);

        vm.expectRevert(bytes("public value chain ID mismatch"));
        _registry.verifyMessage(message);
    }

    /// @dev Returns false when the committed root doesn't match the stored commitment.
    function testVerifyMessageWrongRootReverts() public {
        (TeleporterICMMessage memory message, bytes memory signedData) =
            _buildICMMessage(PCHAIN_BLOCKCHAIN_ID);
        message.attestation =
            _validAttestation(PCHAIN_BLOCKCHAIN_ID, bytes32(uint256(0xBAD)), signedData, 100);

        vm.expectRevert(bytes("public value root mismatch"));
        _registry.verifyMessage(message);
    }

    /// @dev Returns false when the committed messageHash doesn't match sha256(signedData).
    function testVerifyMessageWrongMessageHashReverts() public {
        (TeleporterICMMessage memory message,) = _buildICMMessage(PCHAIN_BLOCKCHAIN_ID);
        // Hash a different preimage so the binding mismatches.
        bytes memory pv = abi.encode(
            ZKValidatorSetRegistry.PublicValues({
                sourceBlockchainID: PCHAIN_BLOCKCHAIN_ID,
                root: PCHAIN_GENESIS_ROOT,
                messageHash: sha256(bytes("wrong signed data")),
                signedWeight: 100
            })
        );
        message.attestation = _attestation(pv);

        vm.expectRevert(bytes("public value message hash mismatch"));
        _registry.verifyMessage(message);
    }

    /// @dev Returns false when signed weight is below quorum threshold
    function testVerifyMessageBelowQuorumReverts() public {
        (TeleporterICMMessage memory message, bytes memory signedData) =
            _buildICMMessage(PCHAIN_BLOCKCHAIN_ID);
        message.attestation =
            _validAttestation(PCHAIN_BLOCKCHAIN_ID, PCHAIN_GENESIS_ROOT, signedData, 66);

        vm.expectRevert(bytes("stake-weighted quorum threshold not met"));
        _registry.verifyMessage(message);
    }

    /// @dev Reverts with an invalid mocked proof
    function testVerifyMessageInvalidProofReverts() public {
        (TeleporterICMMessage memory message, bytes memory signedData) =
            _buildICMMessage(PCHAIN_BLOCKCHAIN_ID);
        message.attestation =
            _validAttestation(PCHAIN_BLOCKCHAIN_ID, PCHAIN_GENESIS_ROOT, signedData, 100);

        _verifier.setShouldRevert(true);
        vm.expectRevert(bytes("mock: invalid proof"));
        _registry.verifyMessage(message);
    }

    /// @dev Happy path: the public bindings are correct, weight is above threshold, and the proof is valid.
    function testVerifyMessageSuccess() public {
        (TeleporterICMMessage memory message, bytes memory signedData) =
            _buildICMMessage(PCHAIN_BLOCKCHAIN_ID);
        message.attestation =
            _validAttestation(PCHAIN_BLOCKCHAIN_ID, PCHAIN_GENESIS_ROOT, signedData, 100);

        _verifier.setShouldRevert(false);
        assertTrue(_registry.verifyMessage(message));
    }

    /// @dev Quorum boundary: exactly 67 of 100 meets the threshold
    function testVerifyMessageQuorumBoundarySuccess() public {
        (TeleporterICMMessage memory message, bytes memory signedData) =
            _buildICMMessage(PCHAIN_BLOCKCHAIN_ID);
        message.attestation =
            _validAttestation(PCHAIN_BLOCKCHAIN_ID, PCHAIN_GENESIS_ROOT, signedData, 67);

        _verifier.setShouldRevert(false);
        assertTrue(_registry.verifyMessage(message));
    }
}

/**
 * @dev Tests for how register and update check a ZK attestation. The SP1 verifier is mocked
 * throughout. The rules for which chain may attest to a commitment are covered by the shared suite.
 */
contract ZKValidatorSetRegistryRegisterUpdateTest is
    ZKValidatorSetRegistryCommon,
    ValidatorSetRegistryRegisterUpdateTest
{
    /// @dev A binding mismatch (wrong root) makes _verifyAttestation revert.
    function testRegisterRevertsOnBindingMismatch() public {
        bytes memory raw = _commitment(_NEW_CHAIN_ID, bytes32(uint256(0xABABA)), 10);
        // pvRoot is wrong
        ICMMessage memory message =
            _signedICMMessage(PCHAIN_BLOCKCHAIN_ID, raw, bytes32(uint256(0xBAD)), 100);

        vm.expectRevert(bytes("public value root mismatch"));
        _registry.registerValidatorSet(message, PCHAIN_BLOCKCHAIN_ID);
    }

    /// @dev Below-quorum signed weight fails the weight binding
    function testRegisterRevertsBelowQuorum() public {
        bytes memory raw = _commitment(_NEW_CHAIN_ID, bytes32(uint256(0xABABA)), 10);
        ICMMessage memory message =
            _signedICMMessage(PCHAIN_BLOCKCHAIN_ID, raw, PCHAIN_GENESIS_ROOT, 66);

        vm.expectRevert(bytes("stake-weighted quorum threshold not met"));
        _registry.registerValidatorSet(message, PCHAIN_BLOCKCHAIN_ID);
    }

    /// @dev With bindings correct, an invalid proof reverts inside the verifier (distinct from
    /// the binding-mismatch revert string above).
    function testRegisterRevertsOnInvalidProof() public {
        bytes memory raw = _commitment(_NEW_CHAIN_ID, bytes32(uint256(0xABABA)), 10);
        ICMMessage memory message =
            _signedICMMessage(PCHAIN_BLOCKCHAIN_ID, raw, PCHAIN_GENESIS_ROOT, 100);

        _verifier.setShouldRevert(true);
        vm.expectRevert(bytes("mock: invalid proof"));
        _registry.registerValidatorSet(message, PCHAIN_BLOCKCHAIN_ID);
    }
}

// solhint-disable-next-line no-empty-blocks
contract ZKValidatorSetRegistrySendMessageTest is
    ZKValidatorSetRegistryCommon,
    ValidatorSetRegistrySendMessageTest
{}
