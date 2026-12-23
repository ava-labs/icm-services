// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package validatorupdater

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/logging"
	merklevalidatorsetregistry "github.com/ava-labs/icm-services/abi-bindings/go/MerkleValidatorSetRegistry"
	zkadapter "github.com/ava-labs/icm-services/abi-bindings/go/verifiers/ethereum/ZKAdapter"
	"github.com/ava-labs/icm-services/peers/clients"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/icm-services/signature-aggregator/aggregator"
	"github.com/ava-labs/icm-services/vms/evm"
	"github.com/ava-labs/libevm/common"
)

// MerkleSetUpdaterDeps holds what every Merkle set updater shares, so that it is built once rather
// than once per external destination.
type MerkleSetUpdaterDeps struct {
	PChainClient        clients.CanonicalValidatorState
	SignatureAggregator *aggregator.SignatureAggregator
	NetworkID           uint32
}

// NewMerkleSetUpdaterForDestination connects to [extDest] and builds the updater for it.
func NewMerkleSetUpdaterForDestination(
	ctx context.Context,
	logger logging.Logger,
	deps MerkleSetUpdaterDeps,
	extDest *config.ExternalEVMDestination,
) (*MerkleSetUpdater, error) {
	blockchainID, err := ids.FromString(extDest.BlockchainID)
	if err != nil {
		return nil, fmt.Errorf("invalid blockchain ID %q: %w", extDest.BlockchainID, err)
	}
	subnetID, err := ids.FromString(extDest.SubnetID)
	if err != nil {
		return nil, fmt.Errorf("invalid subnet ID %q: %w", extDest.SubnetID, err)
	}
	ethClient, txOpts, err := evm.DialKeyedTransactor(ctx, extDest.RPCEndpoint, extDest.PrivateKey)
	if err != nil {
		return nil, err
	}
	contract, err := merklevalidatorsetregistry.NewMerkleValidatorSetRegistry(
		common.HexToAddress(extDest.ContractAddress),
		ethClient,
	)
	if err != nil {
		ethClient.Close()
		return nil, fmt.Errorf("failed to bind MerkleValidatorSetRegistry contract: %w", err)
	}

	return NewMerkleSetUpdater(
		logger,
		deps.PChainClient,
		deps.SignatureAggregator,
		ethClient,
		contract,
		txOpts,
		deps.NetworkID,
		blockchainID,
		subnetID,
		extDest.GetPollInterval(),
		time.Duration(extDest.MaxUpdateIntervalSeconds)*time.Second,
		extDest.MaxGasPriceGwei,
		extDest.GetTxInclusionTimeout(),
	), nil
}

// NewConsensusUpdaterForConfig connects to the destination chain of [zkCfg] and builds the updater for it.
func NewConsensusUpdaterForConfig(
	ctx context.Context,
	logger logging.Logger,
	zkCfg *config.ZKConsensusUpdater,
) (*ConsensusUpdater, error) {
	proofSource, err := newZKProofSource(zkCfg)
	if err != nil {
		return nil, err
	}
	ethClient, txOpts, err := evm.DialKeyedTransactor(ctx, zkCfg.RPCEndpoint, zkCfg.PrivateKey)
	if err != nil {
		return nil, err
	}
	contractAddr := common.HexToAddress(zkCfg.AdapterAddress)
	contract, err := zkadapter.NewZKAdapter(contractAddr, ethClient)
	if err != nil {
		ethClient.Close()
		return nil, fmt.Errorf("failed to bind ZKAdapter contract: %w", err)
	}

	return NewConsensusUpdater(
		logger,
		proofSource,
		ethClient,
		contract,
		contractAddr,
		txOpts,
		zkCfg.GetPollInterval(),
		zkCfg.MaxGasPriceGwei,
		zkCfg.GetTxInclusionTimeout(),
	), nil
}

// newZKProofSource returns the source of SP1 Helios consensus proofs for a zk consensus updater.
//
// TODO: Return an SP1 Helios ProofSource once one is implemented. Until then, a configured zk
// consensus updater fails at startup rather than running without proofs.
// Issue: https://github.com/ava-labs/icm-services/issues/1626
func newZKProofSource(*config.ZKConsensusUpdater) (ProofSource, error) {
	return nil, errors.New("zk consensus updater is not supported yet: no SP1 Helios proof source is implemented")
}
