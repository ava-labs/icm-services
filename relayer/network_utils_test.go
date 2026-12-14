// Copyright (C) 2025, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package relayer

import (
	"testing"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/set"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/stretchr/testify/require"
)

// newTestDestination returns a valid destination blockchain config with its own subnet and
// blockchain IDs.
func newTestDestination() *config.DestinationBlockchain {
	destination := config.TestValidDestinationBlockchainConfig
	destination.SubnetID = ids.GenerateTestID().String()
	destination.BlockchainID = ids.GenerateTestID().String()
	return &destination
}

func TestTrackedSubnets(t *testing.T) {
	source := config.TestValidSourceBlockchainConfig
	zkOnlySource := config.TestValidSourceBlockchainConfig
	zkOnlySource.SubnetID = ids.GenerateTestID().String()
	zkOnlySource.BlockchainID = ids.GenerateTestID().String()
	zkOnlySource.MessageContracts = map[string]config.MessageProtocolConfig{
		"0x0000000000000000000000000000000000000001": {MessageFormat: config.ZK.String()},
	}
	selfSigned := newTestDestination()
	primarySigned := newTestDestination()

	cfg := config.TestValidConfig
	cfg.SourceBlockchains = []*config.SourceBlockchain{&source, &zkOnlySource}
	cfg.DestinationBlockchains = []*config.DestinationBlockchain{selfSigned, primarySigned}
	require.NoError(t, cfg.Validate())

	trackedSubnets, err := TrackedSubnets(&cfg, map[ids.ID]config.WarpConfig{
		selfSigned.GetBlockchainID():    {},
		primarySigned.GetBlockchainID(): {RequirePrimaryNetworkSigners: true},
	})
	require.NoError(t, err)

	// Left out: the ZK-only source and the destination that requires Primary Network signers.
	expectedSubnets := set.Of(source.GetSubnetID(), selfSigned.GetSubnetID())
	require.True(t, expectedSubnets.Equals(trackedSubnets))
}

// Whether a destination's subnet is tracked depends on its Warp config. A destination without
// one must be an error, not a subnet that is silently tracked or silently left out.
func TestTrackedSubnetsRequiresWarpConfigs(t *testing.T) {
	source := config.TestValidSourceBlockchainConfig
	destination := newTestDestination()

	cfg := config.TestValidConfig
	cfg.SourceBlockchains = []*config.SourceBlockchain{&source}
	cfg.DestinationBlockchains = []*config.DestinationBlockchain{destination}
	require.NoError(t, cfg.Validate())

	_, err := TrackedSubnets(&cfg, nil)
	require.ErrorContains(t, err, destination.BlockchainID)
}
