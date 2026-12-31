// (c) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.
// SPDX-License-Identifier: LicenseRef-Ecosystem
pragma solidity ^0.8.30;

import {MerkleValidatorSetRegistry} from "../MerkleValidatorSetRegistry.sol";
import {ValidatorSetRegistry} from "../ValidatorSetRegistry.sol";
import {BLST} from "../utils/BLST.sol";
import {Validator, ValidatorSetMerkleAttestation, ValidatorSets} from "../utils/ValidatorSets.sol";
import {ICMMessage} from "../../common/ICM.sol";
import {TeleporterICMMessage} from "../../common/TeleporterMessageV2.sol";
import {
    ValidatorSetRegistryTest,
    ValidatorSetRegistryVerifyMessageTest,
    ValidatorSetRegistryRegisterUpdateTest,
    ValidatorSetRegistrySendMessageTest
} from "./ValidatorSetRegistry.t.sol";

/**
 * @dev Deploys MerkleValidatorSetRegistry for the shared suites and produces its attestations,
 * which carry the signing validators, a Merkle multi-proof binding them to the committed root,
 * and their aggregate BLS signature.
 */
abstract contract MerkleValidatorSetRegistryCommon is ValidatorSetRegistryTest {
    // The bootstrap P-chain validator set, in the order its leaves appear in the Merkle tree.
    Validator[] internal _pchainValidators;
    // The secret keys of the validator set that these tests register for each blockchain ID.
    mapping(bytes32 blockchainID => uint256[] secretKeys) private _secretKeys;

    function dummyPChainValidatorSetSecretKeys() public pure returns (uint256[] memory) {
        uint256[] memory secretKeys = new uint256[](4);
        secretKeys[0] = 2;
        secretKeys[1] = 3;
        secretKeys[2] = 4;
        secretKeys[3] = 5;
        return secretKeys;
    }

    /**
     * @dev Builds the bootstrap 4-validator P-chain set and deploys a MerkleValidatorSetRegistry
     * committed to that set.
     */
    function _deployRegistry(
        bool allowPChainFallback
    ) internal override returns (ValidatorSetRegistry) {
        uint256[] memory secretKeys = dummyPChainValidatorSetSecretKeys();
        (Validator[] memory validators, uint64 totalWeight) = _buildSortedValidators(secretKeys);
        _secretKeys[PCHAIN_BLOCKCHAIN_ID] = secretKeys;
        delete _pchainValidators;
        for (uint256 i = 0; i < validators.length; i++) {
            _pchainValidators.push(validators[i]);
        }

        return new MerkleValidatorSetRegistry({
            avalancheNetworkID_: NETWORK_ID,
            pChainID_: PCHAIN_BLOCKCHAIN_ID,
            pChainGenesisRoot: _buildRoot(validators),
            pChainTotalWeight: totalWeight,
            pChainHeight: 1,
            pChainTimestamp: 1,
            allowPChainFallback_: allowPChainFallback
        });
    }

    /// @dev Builds a 4-validator set for an L1 and returns the Merkle root over it.
    function _newL1ValidatorSet(
        bytes32 blockchainID
    ) internal override returns (bytes32, uint64) {
        // Ordered so that the public keys are lexicographically sorted.
        uint256[] memory secretKeys = new uint256[](4);
        secretKeys[0] = 11;
        secretKeys[1] = 12;
        secretKeys[2] = 13;
        secretKeys[3] = 10;
        (Validator[] memory validators, uint64 totalWeight) = _buildSortedValidators(secretKeys);
        _secretKeys[blockchainID] = secretKeys;
        return (_buildRoot(validators), totalWeight);
    }

    /// @dev Every validator of the set signs, so the multi-proof is empty.
    function _signedICMMessage(
        bytes32 signingChainID,
        bytes memory rawMessage
    ) internal view override returns (ICMMessage memory) {
        uint256[] memory secretKeys = _secretKeys[signingChainID];
        (Validator[] memory signers,) = _buildValidators(secretKeys);
        return _attestedICMMessage({
            sourceBlockchainID: signingChainID,
            rawMessage: rawMessage,
            secretKeys: secretKeys,
            signers: signers,
            proof: new bytes32[](0),
            proofFlags: _allTrue(signers.length - 1)
        });
    }

    /**
     * @dev Builds an ICMMessage for register and update in which `signers`, holding `secretKeys`,
     * sign the warp preimage that verifyICMMessage reconstructs (address(0) origin sender).
     */
    function _attestedICMMessage(
        bytes32 sourceBlockchainID,
        bytes memory rawMessage,
        uint256[] memory secretKeys,
        Validator[] memory signers,
        bytes32[] memory proof,
        bool[] memory proofFlags
    ) internal view returns (ICMMessage memory) {
        ICMMessage memory message = _unsignedICMMessage(sourceBlockchainID, rawMessage);
        message.attestation = _attestation({
            signedData: ValidatorSets.buildUnsignedWarpMessage(
                NETWORK_ID, sourceBlockchainID, address(0), rawMessage
            ),
            secretKeys: secretKeys,
            signers: signers,
            proof: proof,
            proofFlags: proofFlags
        });
        return message;
    }

    /// @dev Serializes an attestation in which `signers`, holding `secretKeys`, sign `signedData`.
    function _attestation(
        bytes memory signedData,
        uint256[] memory secretKeys,
        Validator[] memory signers,
        bytes32[] memory proof,
        bool[] memory proofFlags
    ) internal view returns (bytes memory) {
        return ValidatorSets.serializeMerkleAttestation(
            ValidatorSetMerkleAttestation({
                signers: signers,
                proof: proof,
                proofFlags: proofFlags,
                aggregateBlsSig: BLST.createAggregateSignature(secretKeys, signedData)
            })
        );
    }

    /**
     * @dev Builds the validator set for `secretKeys` and asserts that its public keys are
     * lexicographically sorted, which a committed validator set must be.
     */
    function _buildSortedValidators(
        uint256[] memory secretKeys
    ) internal view returns (Validator[] memory validators, uint64 totalWeight) {
        (validators, totalWeight) = _buildValidators(secretKeys);
        bytes memory previousPublicKey = new bytes(BLST.BLS_UNCOMPRESSED_PUBLIC_KEY_INPUT_LENGTH);
        for (uint256 i = 0; i < validators.length; i++) {
            bytes memory publicKey = BLST.unPadUncompressedBlsPublicKey(validators[i].blsPublicKey);
            assertEq(
                BLST.comparePublicKeys(publicKey, previousPublicKey),
                1,
                "keys must be lexicographically sorted"
            );
            previousPublicKey = publicKey;
        }
    }

    /// @dev Builds the validator set for `secretKeys`, giving the validator at index i weight i + 1.
    function _buildValidators(
        uint256[] memory secretKeys
    ) internal view returns (Validator[] memory validators, uint64 totalWeight) {
        validators = new Validator[](secretKeys.length);
        for (uint256 i = 0; i < secretKeys.length; i++) {
            validators[i] = Validator({
                blsPublicKey: BLST.getPublicKeyFromSecret(secretKeys[i]), weight: uint64(i + 1)
            });
            totalWeight += validators[i].weight;
        }
    }

    /**
     * @dev Helper function that builds the Merkle root over the validator leaves using the same
     * scheme that verifyMerkleAttestation expects. The leaves are computed as leaf := keccak256(pubkey || weight),
     * where the public keys are lexiographically sorted.
     * NOTE: Assumes number of validators is a power of 2 otherwise this won't match OZ's MerkleProof verifier.
     */
    function _buildRoot(
        Validator[] memory validators
    ) internal pure returns (bytes32) {
        uint256 n = validators.length;
        bytes32[] memory layer = new bytes32[](n);
        for (uint256 i = 0; i < n; i++) {
            layer[i] = ValidatorSets.hashValidator(validators[i]);
        }
        while (layer.length > 1) {
            uint256 nextLen = (layer.length + 1) / 2;
            bytes32[] memory next = new bytes32[](nextLen);
            for (uint256 i = 0; i < nextLen; i++) {
                if (2 * i + 1 < layer.length) {
                    bytes32 a = layer[2 * i];
                    bytes32 b = layer[2 * i + 1];
                    next[i] = ValidatorSets.keccakInternalPair(a, b);
                } else {
                    next[i] = layer[2 * i];
                }
            }
            layer = next;
        }
        return layer[0];
    }

    /// @dev Multi-proof flags that take both nodes of every combination step from the tree being
    /// hashed up, and none from the proof.
    function _allTrue(
        uint256 n
    ) internal pure returns (bool[] memory flags) {
        flags = new bool[](n);
        for (uint256 i = 0; i < n; i++) {
            flags[i] = true;
        }
    }
}

/**
 * @dev Tests for the MerkleValidatorSetRegistry.verifyMessage pipeline.
 * The registry is bootstrapped at construction with a single validator set committed
 * under pChainID and these tests verify messages against that set.
 */
contract MerkleValidatorSetRegistryVerifyMessageTest is
    MerkleValidatorSetRegistryCommon,
    ValidatorSetRegistryVerifyMessageTest
{
    /// @dev verifyMessage reverts when the attestation contains zero signers.
    function testVerifyMessageEmptySignersReverts() public {
        TeleporterICMMessage memory message = _messageWithoutProof(new Validator[](0));

        vm.expectRevert(bytes("No signers"));
        _registry.verifyMessage(message);
    }

    /// @dev verifyMessage returns false when the Merkle proof does not reconstruct the stored root.
    function testVerifyMessageBadMerkleProofReturnsFalse() public view {
        Validator[] memory signers = new Validator[](1);
        signers[0] = _pchainValidators[0];

        assertFalse(_registry.verifyMessage(_messageWithoutProof(signers)));
    }

    /**
     * @dev verifyMessage returns true when all 4 validators sign and the proof reconstructs the stored root.
     *           root
     *          /    \
     *        AB      CD
     *       /  \    /  \
     *      L0  L1  L2  L3
     */
    function testVerifyMessageSuccessAllSignersBalancedTree() public view {
        (TeleporterICMMessage memory message, bytes memory signedData) =
            _buildICMMessage(PCHAIN_BLOCKCHAIN_ID);

        // Build the multi-proof. The proof is empty since all validators are signers, so the flags simply instruct the verifier to hash up the tree from the leaves.
        // Recall the number of flags is computed as #leaves + #proofHashes - 1.
        message.attestation = _attestation({
            signedData: signedData,
            secretKeys: dummyPChainValidatorSetSecretKeys(),
            signers: _pchainValidators,
            proof: new bytes32[](0),
            proofFlags: _allTrue(3)
        });

        assertTrue(_registry.verifyMessage(message));
    }

    /**
     * @dev verifyMessage returns true with a partial signer set requiring a non-empty
     * Merkle multi-proof. Signers are validators 0, 2, 3 (skipping validator 1), so
     * L1 must be supplied as an external sibling hash.
     *
     *           root
     *          /    \
     *        AB      CD
     *       /  \    /  \
     *      L0  L1  L2  L3
     *
     * Signers = [L0, L2, L3], proof = [L1]
     *
     * Steps to compute proof; #flags = #leaves + #proofHashes - 1 = 3 + 1 - 1 flags
     *   1. AB = hash(L0, L1)  indicates to take L0 from leaves and L1 from proof, so the flag is false
     *   2. CD   = hash(L2, L3) indicates to take both from leaves, so the flag is true
     *   3. root = hash(AB, CD)  indicates to take both sibling nodes, so the flag is true
     */
    function testVerifyMessageSuccessPartialSignersBalancedTree() public view {
        (TeleporterICMMessage memory message, bytes memory signedData) =
            _buildICMMessage(PCHAIN_BLOCKCHAIN_ID);

        // The validators who sign the message, and their secret keys
        uint256[] memory secretKeys = new uint256[](3);
        secretKeys[0] = 2;
        secretKeys[1] = 4;
        secretKeys[2] = 5;
        Validator[] memory signers = new Validator[](3);
        signers[0] = _pchainValidators[0];
        signers[1] = _pchainValidators[2];
        signers[2] = _pchainValidators[3];

        // Build the proof
        bytes32[] memory proof = new bytes32[](1);
        proof[0] = ValidatorSets.hashValidator(_pchainValidators[1]);

        // Flags per combination step, see comment above
        bool[] memory proofFlags = new bool[](3);
        proofFlags[0] = false;
        proofFlags[1] = true;
        proofFlags[2] = true;

        message.attestation = _attestation({
            signedData: signedData,
            secretKeys: secretKeys,
            signers: signers,
            proof: proof,
            proofFlags: proofFlags
        });

        assertTrue(_registry.verifyMessage(message));
    }

    /// @dev Builds a message from the P-chain whose attestation names `signers` but carries no
    /// multi-proof and an all-zero signature.
    function _messageWithoutProof(
        Validator[] memory signers
    ) internal view returns (TeleporterICMMessage memory) {
        (TeleporterICMMessage memory message,) = _buildICMMessage(PCHAIN_BLOCKCHAIN_ID);
        message.attestation = ValidatorSets.serializeMerkleAttestation(
            ValidatorSetMerkleAttestation({
                signers: signers,
                proof: new bytes32[](0),
                proofFlags: new bool[](0),
                aggregateBlsSig: new bytes(BLST.BLS_SIGNATURE_LENGTH)
            })
        );
        return message;
    }
}

/**
 * @dev Tests for how register and update check a Merkle attestation. The rules for which chain
 * may attest to a commitment are covered by the shared suite.
 */
contract MerkleValidatorSetRegistryRegisterUpdateTest is
    MerkleValidatorSetRegistryCommon,
    ValidatorSetRegistryRegisterUpdateTest
{
    /// @dev registerValidatorSet reverts when the attestation's signers are not included
    /// against the registered chain's stored Merkle root. Here we attempt to update P-chain's
    /// commitment but sign with an unregistered set of validators. The multi-proof
    /// can't reconstruct the stored P-chain root from these leaves.
    function testUpdateRevertsOnWrongSigners() public {
        uint256[] memory wrongSecretKeys = new uint256[](4);
        wrongSecretKeys[0] = 6;
        wrongSecretKeys[1] = 7;
        wrongSecretKeys[2] = 8;
        wrongSecretKeys[3] = 9;
        (Validator[] memory wrongValidators,) = _buildValidators(wrongSecretKeys);

        // Sign a new commitment with the wrong validator keys
        ICMMessage memory message = _attestedICMMessage({
            sourceBlockchainID: PCHAIN_BLOCKCHAIN_ID,
            rawMessage: _commitment(PCHAIN_BLOCKCHAIN_ID, bytes32(uint256(0xbeef)), 10),
            secretKeys: wrongSecretKeys,
            signers: wrongValidators,
            proof: new bytes32[](0), // all validators sign so multi-proof is empty
            proofFlags: _allTrue(3)
        });

        vm.expectRevert(bytes("Failed to verify attestation"));
        _registry.registerValidatorSet(message, PCHAIN_BLOCKCHAIN_ID);
    }

    /**
     * @dev registerValidatorSet reverts when the signing validators are correct, but
     * quorum threshold is not reached.
     *
     * Signers are validators 0 and 1 with weights 1 and 2 respectively against total weight 10.
     * This puts quorum threshold at 7. The Merkle multi-proof reconstructs the
     * stored root correctly, so verification proceeds to the weight check and fails there.
     *
     * Below, CD is in the external proof, and L0 and L1 are the signers.
     *           root
     *          /    \
     *        AB      CD
     *       /  \    /  \
     *      L0  L1  L2  L3
     */
    function testUpdateRevertsBelowQuorum() public {
        // Sign with validators 0 and 1 only
        uint256[] memory partialSecretKeys = new uint256[](2);
        partialSecretKeys[0] = 2;
        partialSecretKeys[1] = 3;

        Validator[] memory signers = new Validator[](2);
        signers[0] = _pchainValidators[0];
        signers[1] = _pchainValidators[1];

        // Build the multi-proof
        bytes32 l2 = ValidatorSets.hashValidator(_pchainValidators[2]);
        bytes32 l3 = ValidatorSets.hashValidator(_pchainValidators[3]);
        bytes32[] memory proof = new bytes32[](1);
        proof[0] = ValidatorSets.keccakInternalPair(l2, l3);

        // Set flags
        bool[] memory proofFlags = new bool[](2);
        proofFlags[0] = true;
        proofFlags[1] = false;

        ICMMessage memory message = _attestedICMMessage({
            sourceBlockchainID: PCHAIN_BLOCKCHAIN_ID,
            rawMessage: _commitment(PCHAIN_BLOCKCHAIN_ID, bytes32(uint256(0xababa)), 3),
            secretKeys: partialSecretKeys,
            signers: signers,
            proof: proof,
            proofFlags: proofFlags
        });

        vm.expectRevert(bytes("Failed to verify attestation"));
        _registry.registerValidatorSet(message, PCHAIN_BLOCKCHAIN_ID);
    }
}

// solhint-disable-next-line no-empty-blocks
contract MerkleValidatorSetRegistrySendMessageTest is
    MerkleValidatorSetRegistryCommon,
    ValidatorSetRegistrySendMessageTest
{}
