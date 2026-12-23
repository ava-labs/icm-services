// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package peers

import (
	"net/netip"
	"testing"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/icm-services/config"
	"github.com/stretchr/testify/require"
)

func TestNewNetworkLogger(t *testing.T) {
	tests := []struct {
		name         string
		serviceLevel logging.Level
		networkLevel logging.Level
	}{
		{name: "verbo service logs the network at verbo", serviceLevel: logging.Verbo, networkLevel: logging.Verbo},
		{name: "debug service logs the network at debug", serviceLevel: logging.Debug, networkLevel: logging.Debug},
		{name: "trace service only logs network errors", serviceLevel: logging.Trace, networkLevel: logging.Error},
		{name: "info service only logs network errors", serviceLevel: logging.Info, networkLevel: logging.Error},
		{name: "warn service only logs network errors", serviceLevel: logging.Warn, networkLevel: logging.Error},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			logger := NewNetworkLogger(test.serviceLevel)
			require.True(t, logger.Enabled(test.networkLevel))
			if test.networkLevel > logging.Verbo {
				require.False(t, logger.Enabled(test.networkLevel-1))
			}
		})
	}
}

func TestInfoPeers(t *testing.T) {
	require.Empty(t, InfoPeers(nil))

	nodeIDs := []ids.NodeID{ids.GenerateTestNodeID(), ids.GenerateTestNodeID()}
	addrs := []string{"127.0.0.1:9651", "[::1]:9651"}

	peerConfigs := make([]*config.PeerConfig, len(nodeIDs))
	for i := range nodeIDs {
		peerConfigs[i] = &config.PeerConfig{ID: nodeIDs[i].String(), IP: addrs[i]}
		require.NoError(t, peerConfigs[i].Validate())
	}

	infoPeers := InfoPeers(peerConfigs)
	require.Len(t, infoPeers, len(nodeIDs))
	for i := range nodeIDs {
		require.Equal(t, nodeIDs[i], infoPeers[i].ID)
		require.Equal(t, netip.MustParseAddrPort(addrs[i]), infoPeers[i].PublicIP)
	}
}
