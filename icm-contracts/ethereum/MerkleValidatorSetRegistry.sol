// (c) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.
// SPDX-License-Identifier: LicenseRef-Ecosystem
pragma solidity ^0.8.30;

import {ValidatorSetRegistry} from "./ValidatorSetRegistry.sol";
import {ValidatorSets} from "./utils/ValidatorSets.sol";

/**
 * THIS IS AN EXAMPLE CONTRACT THAT USES UN-AUDITED CODE.
 * DO NOT USE THIS CODE IN PRODUCTION.
 */

// A contract for managing Avalanche validator sets which can be used to verify ICM messages
// via a quorum of signatures.
//
// Validator sets are anchored on-chain by a Merkle root commitment over the set, rather
// than by storing the full validator set. Updates and message verification supply signing
// validators in calldata along with a Merkle multi-inclusion proof against the stored root,
// trading per-validator storage costs for per-message calldata and proof verification work.
contract MerkleValidatorSetRegistry is ValidatorSetRegistry {
    // Constructs a new registry instance with the initial validator set commitment registered on the P-chain.
    constructor(
        uint32 avalancheNetworkID_,
        bytes32 pChainID_,
        bytes32 pChainGenesisRoot,
        uint64 pChainTotalWeight,
        uint64 pChainHeight,
        uint64 pChainTimestamp,
        bool allowPChainFallback_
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
    {}

    /**
     * @dev Verifies that `attestation` was signed by a quorum of the validators committed to
     * under the Merkle root registered for `blockchainID`. The attestation supplies the signing
     * validators along with a Merkle multi-inclusion proof against that root.
     */
    function _verifyAttestation(
        bytes calldata attestation,
        bytes memory signedData,
        bytes32 blockchainID
    ) internal view override returns (bool) {
        return ValidatorSets.verifyMerkleAttestation(
            attestation, signedData, _valSetCommitments[blockchainID]
        );
    }
}
