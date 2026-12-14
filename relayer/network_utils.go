// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package relayer

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/avalanchego/utils/set"
	pchainapi "github.com/ava-labs/avalanchego/vms/platformvm/api"
	"github.com/ava-labs/icm-services/peers"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/icm-services/utils"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

const retryPeriodSeconds = 5

// TrackedSubnets returns the subnets whose validators the relayer tracks: the subnet of every
// source that is not ZK-only, and of every destination whose own validators sign for it.
// [warpConfigs] must hold the Warp config of every configured destination blockchain.
func TrackedSubnets(
	cfg *config.Config,
	warpConfigs map[ids.ID]config.WarpConfig,
) (set.Set[ids.ID], error) {
	var trackedSubnets set.Set[ids.ID]
	for _, sourceBlockchain := range cfg.SourceBlockchains {
		// A ZK-only source is not an Avalanche chain and has no validators to track. Tracking its
		// subnet ID would also fail network health, which covers every tracked subnet.
		if sourceBlockchain.IsZKOnly() {
			continue
		}
		trackedSubnets.Add(sourceBlockchain.GetSubnetID())
	}
	for _, destinationBlockchain := range cfg.DestinationBlockchains {
		warpConfig, err := destinationWarpConfig(warpConfigs, destinationBlockchain.GetBlockchainID())
		if err != nil {
			return nil, err
		}
		// A destination's own validators only sign for it when it does not require Primary Network
		// signers: they then sign the messages sent to it from the Primary Network. Otherwise every
		// message to it is signed by the source's subnet, which is tracked above.
		if !warpConfig.RequirePrimaryNetworkSigners {
			trackedSubnets.Add(destinationBlockchain.GetSubnetID())
		}
	}
	return trackedSubnets, nil
}

// destinationWarpConfig returns the Warp config that applies to messages delivered to
// [blockchainID], out of the Warp configs that vms.CreateDestinationClients returned.
func destinationWarpConfig(
	warpConfigs map[ids.ID]config.WarpConfig,
	blockchainID ids.ID,
) (config.WarpConfig, error) {
	warpConfig, ok := warpConfigs[blockchainID]
	if !ok {
		return config.WarpConfig{}, fmt.Errorf("blockchain %s not configured as a destination", blockchainID)
	}
	return warpConfig, nil
}

// Convenience function to initialize connections and check stake for all source blockchains.
// This function blocks until it successfully connects to sufficient stake for all source blockchains
// or returns an error if unable to connect to sufficient stake before timeout.
//
// Sufficient stake is determined by the Warp quora of the configured supported destinations,
// or if the subnet supports all destinations, by the quora of all configured destinations.
func InitializeConnectionsAndCheckStake(
	ctx context.Context,
	logger logging.Logger,
	network *peers.AppRequestNetwork,
	cfg *config.Config,
	warpConfigs map[ids.ID]config.WarpConfig,
) error {
	cctx, cancel := context.WithTimeout(
		ctx,
		time.Duration(cfg.InitialConnectionTimeoutSeconds)*time.Second,
	)
	defer cancel()

	eg, ectx := errgroup.WithContext(cctx)
	for _, sourceBlockchain := range cfg.SourceBlockchains {
		// ZK messages carry a zero-knowledge consensus proof rather than Warp signatures, so a
		// ZK-only source has no validator stake to connect to.
		if sourceBlockchain.IsZKOnly() {
			logger.Info("Skipping stake check for ZK-only source blockchain",
				zap.Stringer("blockchainID", sourceBlockchain.GetBlockchainID()),
			)
			continue
		}
		eg.Go(func() error {
			logger.Info("Checking sufficient stake for source blockchain",
				zap.Stringer("subnetID", sourceBlockchain.GetSubnetID()),
				zap.Stringer("blockchainID", sourceBlockchain.GetBlockchainID()),
			)
			return checkSufficientConnectedStake(ectx, logger, network, warpConfigs, sourceBlockchain)
		})
	}
	return eg.Wait()
}

// Returns when connected to sufficient stake for all supported destinations of the source blockchain or
// in case of errors or timeouts.
func checkSufficientConnectedStake(
	ctx context.Context,
	logger logging.Logger,
	network *peers.AppRequestNetwork,
	warpConfigs map[ids.ID]config.WarpConfig,
	sourceBlockchain *config.SourceBlockchain,
) error {
	subnetID := sourceBlockchain.GetSubnetID()
	logger = logger.With(zap.Stringer("subnetID", subnetID))

	// Loop over destination blockchains here to confirm connections to a threshold of stake
	// which is determined by the Warp Quorum configs of the destination blockchains.
	var maxQuorumNumerator uint64

	for _, destination := range sourceBlockchain.SupportedDestinations {
		destinationBlockchainID := destination.GetBlockchainID()
		warpConfig, err := destinationWarpConfig(warpConfigs, destinationBlockchainID)
		logger.Debug("Fetched warp config for destination",
			zap.Stringer("destinationBlockchainID", destinationBlockchainID),
			zap.Any("warpConfig", warpConfig),
			zap.Error(err),
		)
		if err != nil {
			logger.Error(
				"Failed to get warp config for destination",
				zap.Stringer("destinationBlockchainID", destinationBlockchainID),
				zap.Error(err),
			)
			return err
		}
		maxQuorumNumerator = max(maxQuorumNumerator, warpConfig.QuorumNumerator)
	}

	checkConns := func() error {
		vdrs, err := network.GetCanonicalValidators(ctx, subnetID, uint64(pchainapi.ProposedHeight))
		if err != nil {
			logger.Error("Failed to retrieve currently connected validators", zap.Error(err))
			return err
		}

		// Log details of each connected validator (nodeID and weight).
		for _, nodeID := range vdrs.ConnectedNodes.List() {
			vdr, _ := vdrs.GetValidator(nodeID)
			logger.Debug(
				"Connected validator details",
				zap.Stringer("nodeID", nodeID),
				zap.Uint64("weight", vdr.Weight),
			)
		}

		if !utils.CheckStakeWeightExceedsThreshold(
			big.NewInt(0).SetUint64(vdrs.ConnectedWeight),
			vdrs.ValidatorSet.TotalWeight,
			maxQuorumNumerator,
		) {
			logger.Info(
				"Failed to connect to a threshold of stake, retrying...",
				zap.Uint64("quorumNumerator", maxQuorumNumerator),
				zap.Uint64("connectedWeight", vdrs.ConnectedWeight),
				zap.Uint64("totalValidatorWeight", vdrs.ValidatorSet.TotalWeight),
				zap.Int("numConnectedPeers", vdrs.ConnectedNodes.Len()),
			)
			return fmt.Errorf("failed to connect to sufficient stake")
		}

		logger.Info(
			"Connected to sufficient stake",
			zap.Uint64("quorumNumerator", maxQuorumNumerator),
			zap.Uint64("connectedWeight", vdrs.ConnectedWeight),
			zap.Uint64("totalValidatorWeight", vdrs.ValidatorSet.TotalWeight),
			zap.Int("numConnectedPeers", vdrs.ConnectedNodes.Len()),
		)
		return nil
	}

	ticker := time.Tick(retryPeriodSeconds * time.Second)
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("failed to connect to sufficient stake: %w", ctx.Err())
		case <-ticker:
			if err := checkConns(); err == nil {
				return nil
			}
		}
	}
}
