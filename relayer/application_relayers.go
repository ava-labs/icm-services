// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package relayer

import (
	"context"
	"fmt"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/icm-services/relayer/checkpoint"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/icm-services/relayer/database"
	"github.com/ava-labs/icm-services/signature-aggregator/aggregator"
	"github.com/ava-labs/icm-services/utils"
	"github.com/ava-labs/icm-services/vms"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/ethclient"
	"go.uber.org/zap"
)

// ApplicationRelayerDeps holds what is shared by every ApplicationRelayer that is created at startup.
type ApplicationRelayerDeps struct {
	Logger              logging.Logger
	Metrics             *ApplicationRelayerMetrics
	CheckpointMetrics   *checkpoint.CheckpointManagerMetrics
	DB                  database.RelayerDatabase
	Ticker              *utils.Ticker
	Config              *config.Config
	SourceClients       map[ids.ID]*ethclient.Client
	DestinationClients  map[ids.ID]vms.DestinationClient
	SignatureAggregator *aggregator.SignatureAggregator
	// ProcessMessageSemaphore limits the number of messages processed concurrently across all relayers.
	ProcessMessageSemaphore chan struct{}
}

// CreateApplicationRelayers returns a map of application relayers, as well as a map of source
// blockchain IDs to starting heights.
func CreateApplicationRelayers(
	ctx context.Context,
	deps ApplicationRelayerDeps,
) (map[common.Hash]*ApplicationRelayer, map[ids.ID]uint64, error) {
	applicationRelayers := make(map[common.Hash]*ApplicationRelayer)
	minHeights := make(map[ids.ID]uint64)
	for _, sourceBlockchain := range deps.Config.SourceBlockchains {
		// Shadow the logger rather than reassign it, so that each source chain's logs carry
		// only its own ID and not those of the chains processed before it.
		logger := deps.Logger.With(
			zap.Stringer("sourceBlockchainID", sourceBlockchain.GetBlockchainID()),
		)
		currentHeight, err := deps.SourceClients[sourceBlockchain.GetBlockchainID()].BlockNumber(ctx)
		if err != nil {
			logger.Error("Failed to get current block height", zap.Error(err))
			return nil, nil, err
		}

		// Create the ApplicationRelayers
		applicationRelayersForSource, minHeight, err := createApplicationRelayersForSourceChain(
			logger,
			deps,
			sourceBlockchain,
			currentHeight,
		)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to create application relayers: %w", err)
		}

		for relayerID, applicationRelayer := range applicationRelayersForSource {
			applicationRelayers[relayerID] = applicationRelayer
		}
		minHeights[sourceBlockchain.GetBlockchainID()] = minHeight

		logger.Info("Created application relayers")
	}
	return applicationRelayers, minHeights, nil
}

// createApplicationRelayersForSourceChain creates Application Relayers for a given source blockchain.
func createApplicationRelayersForSourceChain(
	logger logging.Logger,
	deps ApplicationRelayerDeps,
	sourceBlockchain *config.SourceBlockchain,
	currentHeight uint64,
) (map[common.Hash]*ApplicationRelayer, uint64, error) {
	cfg, db := deps.Config, deps.DB
	// Create the ApplicationRelayers
	logger.Info("Creating application relayers")
	applicationRelayers := make(map[common.Hash]*ApplicationRelayer)

	// Each ApplicationRelayer determines its starting height based on the configuration and database state.
	// The Listener begins processing messages starting from the minimum height across all the ApplicationRelayers
	// If catch up is disabled, the first block the ApplicationRelayer processes is the next block after the current height
	//
	// Only the relayers of protocols with a listener count towards the minimum. A relayer's
	// checkpoint is only advanced by its own protocol's listener, so the checkpoint of a
	// listener-less relayer never moves and would otherwise pin the starting height forever.
	var height, minHeight uint64
	if !cfg.ProcessMissedBlocks {
		logger.Info("processed-missed-blocks set to false, starting processing from chain head")
		height = currentHeight + 1
		minHeight = height
	}

	for _, protocol := range sourceBlockchain.Protocols() {
		for _, relayerID := range database.GetProtocolRelayerIDs(sourceBlockchain, protocol) {
			log := logger.With(
				zap.Stringer("relayerID", relayerID.ID),
				zap.Stringer("destinationBlockchainID", relayerID.DestinationBlockchainID),
				zap.Stringer("originSenderAddress", relayerID.OriginSenderAddress),
				zap.Stringer("destinationAddress", relayerID.DestinationAddress),
			)
			storedHeight, found, err := checkpoint.StoredHeight(db, relayerID)
			if err != nil {
				log.Error("Failed to get latest processed block height", zap.Error(err))
				return nil, 0, fmt.Errorf("failed to get the latest processed block height: %w", err)
			}
			// Calculate the catch-up starting block height, and update the min height if necessary
			if cfg.ProcessMissedBlocks {
				height = checkpoint.StartingHeight(
					log,
					storedHeight,
					found,
					sourceBlockchain.ProcessHistoricalBlocksFromHeight,
					currentHeight,
				)

				// Update the min height. This is the height that the listener will start processing from
				if protocol.HasListener() && (minHeight == 0 || height < minHeight) {
					minHeight = height
				}
			}

			// The checkpoint starts from the stored height if that is ahead of the starting height,
			// so that it never moves backwards.
			checkpointManager := checkpoint.NewCheckpointManager(
				log,
				deps.CheckpointMetrics,
				db,
				deps.Ticker.Subscribe(),
				relayerID,
				max(storedHeight, height),
			)

			applicationRelayer, err := NewApplicationRelayer(
				log,
				deps.Metrics,
				relayerID,
				deps.DestinationClients[relayerID.DestinationBlockchainID],
				sourceBlockchain,
				checkpointManager,
				cfg,
				deps.SignatureAggregator,
				deps.ProcessMessageSemaphore,
			)
			if err != nil {
				log.Error("Failed to create application relayer", zap.Error(err))
				return nil, 0, err
			}
			applicationRelayers[relayerID.ID] = applicationRelayer

			log.Info("Created application relayer")
		}
	}
	return applicationRelayers, minHeight, nil
}
