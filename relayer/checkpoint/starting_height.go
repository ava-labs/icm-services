// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package checkpoint

import (
	"errors"

	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/icm-services/relayer/database"
	"go.uber.org/zap"
)

// StoredHeight returns the latest processed block height the database holds for [relayerID], and
// whether it holds one.
func StoredHeight(db database.RelayerDatabase, relayerID database.RelayerID) (uint64, bool, error) {
	height, err := db.GetLatestProcessedBlockHeight(relayerID.ID)
	if err == nil {
		return height, true, nil
	}

	// Check if we have the historical key for the relayerID, which is used by older versions of the relayer.
	// If we do, we should use that value instead of returning an error.
	historicalRelayerID := database.CalculateRelayerIDHistorical(
		relayerID.SourceBlockchainID,
		relayerID.DestinationBlockchainID,
		relayerID.OriginSenderAddress,
		relayerID.DestinationAddress,
	)
	if height, historicalErr := db.GetLatestProcessedBlockHeight(historicalRelayerID); historicalErr == nil {
		return height, true, nil
	}

	// Otherwise, go by the original error.
	if errors.Is(err, database.ErrKeyNotFound) {
		return 0, false, nil
	}
	return 0, false, err
}

// StartingHeight determines the height to process from when catching up on missed blocks, given
// the result of [StoredHeight]. There are two cases:
// 1) The database contains the latest processed block height for the relayer
//   - In this case, we return the maximum of the latest processed block and the
//     configured processHistoricalBlocksFromHeight.
//
// 2) The database does not contain the latest processed block height for the relayer
//   - In this case, we return the configured processHistoricalBlocksFromHeight if it is set, otherwise
//     we return the chain head.
func StartingHeight(
	logger logging.Logger,
	storedHeight uint64,
	found bool,
	processHistoricalBlocksFromHeight uint64,
	currentHeight uint64,
) uint64 {
	if !found {
		// If process-historical-blocks-from-height was not configured, start from the chain head.
		if processHistoricalBlocksFromHeight == 0 {
			return currentHeight
		}
		return processHistoricalBlocksFromHeight
	}

	// Use the max of the latest processed block and the configured start block height (if it was provided)
	if storedHeight > processHistoricalBlocksFromHeight {
		logger.Info(
			"Processing historical blocks from the latest processed block in the DB",
			zap.Uint64("latestProcessedBlock", storedHeight),
		)
		return storedHeight
	}
	logger.Info(
		"Processing historical blocks from the configured start block height",
		zap.Uint64("processHistoricalBlocksFromHeight", processHistoricalBlocksFromHeight),
	)
	return processHistoricalBlocksFromHeight
}
