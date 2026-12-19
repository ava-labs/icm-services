// (c) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.
// SPDX-License-Identifier: LicenseRef-Ecosystem
pragma solidity ^0.8.30;

import {ValidatorSetRegistry} from "./ValidatorSetRegistry.sol";
import {ValidatorSetMerkleCommitment, ValidatorSets} from "./utils/ValidatorSets.sol";
import {ISP1Verifier} from "@sp1-contracts/ISP1Verifier.sol";

/**
 * THIS IS AN EXAMPLE CONTRACT THAT USES UN-AUDITED CODE.
 * DO NOT USE THIS CODE IN PRODUCTION.
 */

// A contract for managing Avalanche validator sets which can be used to verify ICM messages
// via a zero-knowledge (ZK) proof of a quorum of signatures.
//
// Like MerkleValidatorSetRegistry, validator sets are anchored on-chain by a Merkle root
// commitment over the set, rather than by storing the full validator set. Unlike that
// contract, the Merkle multi-inclusion proof and the aggregate BLS signature checks are not
// performed on-chain. Instead, a single SP1 ZK proof attests that:
//   (a) a set of validators is committed under the stored Merkle root, and
//   (b) their aggregate BLS signature over the signed message is valid,
// committing the total signing weight as a public value. The contract then checks those
// public values against its own state (the committed root matches storage, the message
// hash matches, the signing weight meets quorum) and verifies the ZK proof, trading on-chain
// proof-verification and per-message calldata for off-chain proving.
// As a result, the signing validators, the multi-inclusion proof, and the aggregate
// signature never appear in calldata; only the proof and its public values do.
contract ZKValidatorSetRegistry is ValidatorSetRegistry {
    // The public values committed by the SP1 program
    struct PublicValues {
        bytes32 sourceBlockchainID;
        bytes32 root;
        bytes32 messageHash;
        uint64 signedWeight;
    }

    // The SP1 verifier gateway for this chain, which routes a proof to the correct SNARK verifier based on its version
    ISP1Verifier public immutable sp1Verifier;
    // The verification key of the attestation guest program
    // TODO: Kept immutable here for simplicity; in production make this owner-upgradeable so the program or the
    // SP1 version can be updated without redeploying the registry
    bytes32 public immutable attestationProgramVKey;

    // Constructs a new registry instance with the initial validator set commitment registered on the P-chain,
    // including the SP1 verifier gateway and the attestation program's verification key
    constructor(
        uint32 avalancheNetworkID_,
        bytes32 pChainID_,
        bytes32 pChainGenesisRoot,
        uint64 pChainTotalWeight,
        uint64 pChainHeight,
        uint64 pChainTimestamp,
        bool allowPChainFallback_,
        ISP1Verifier sp1Verifier_,
        bytes32 attestationProgramVKey_
    )
        ValidatorSetRegistry(
            avalancheNetworkID_,
            pChainID_,
            pChainGenesisRoot,
            pChainTotalWeight,
            pChainHeight,
            pChainTimestamp,
            allowPChainFallback_
        )
    {
        sp1Verifier = sp1Verifier_;
        attestationProgramVKey = attestationProgramVKey_;
    }

    /**
     * @notice Verify the ZK attestation against a message. Performs the following checks:
     *   1. The proof's committed source blockchain ID and validator set Merkle root match
     *      the stored on-chain commitment.
     *   2. The proof's committed message hash matches the message being verified.
     *   3. The committed signing weight meets the configured quorum of the stored total weight.
     *   4. The SP1 ZK proof itself is valid against the attestation program's verification key.
     * Reverts if any of the above checks fail, otherwise returns true.
     *
     * @dev Rather than verifying a Merkle multi-inclusion proof and an aggregate BLS signature
     * on-chain, this checks a single SP1 proof whose public values bind it to the stored
     * commitment and to the message.
     * `attestation` is `abi.encode(bytes publicValues, bytes proofBytes)`. The public values
     * are produced by the guest program, which performs the Merkle multi-inclusion proof and the
     * aggregate BLS12-381 signature check in-circuit; this function checks those public
     * values against the on-chain state. The final `verifyProof` call reverts on an invalid ZK proof.
     */
    function _verifyAttestation(
        bytes calldata attestation,
        bytes memory signedData,
        bytes32 blockchainID
    ) internal view override returns (bool) {
        (bytes memory publicValues, bytes memory proofBytes) =
            abi.decode(attestation, (bytes, bytes));

        PublicValues memory pv = abi.decode(publicValues, (PublicValues));
        ValidatorSetMerkleCommitment storage commitment = _valSetCommitments[blockchainID];

        // Check the ZK proof's public values against the on-chain commitment
        require(pv.sourceBlockchainID == blockchainID, "public value chain ID mismatch");
        require(pv.root == commitment.root, "public value root mismatch");
        require(pv.messageHash == sha256(signedData), "public value message hash mismatch");
        require(
            ValidatorSets.verifyWeight(pv.signedWeight, commitment.totalWeight),
            "stake-weighted quorum threshold not met"
        );

        ISP1Verifier(sp1Verifier).verifyProof(attestationProgramVKey, publicValues, proofBytes);
        return true;
    }
}
