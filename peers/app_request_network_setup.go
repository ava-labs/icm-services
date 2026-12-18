// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package peers

import (
	"os"

	"github.com/ava-labs/avalanchego/api/info"
	"github.com/ava-labs/avalanchego/network/peer"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/icm-services/config"
)

// NewNetworkLogger returns the logger to create the app request network with, given the log
// level of the service that runs it.
func NewNetworkLogger(logLevel logging.Level) logging.Logger {
	// The app request network generates P2P networking logs that are verbose at the info level.
	// Unless the log level is debug or lower, set the network log level to error to avoid spamming the logs.
	networkLogLevel := logging.Error
	if logLevel <= logging.Debug {
		networkLogLevel = logLevel
	}
	return logging.NewLogger(
		"p2p-network",
		logging.NewWrappedCore(
			networkLogLevel,
			os.Stdout,
			logging.JSON.ConsoleEncoder(),
		),
	)
}

// InfoPeers converts the manually tracked peers of a service's configuration to the form that
// NewNetwork takes them in. The peer configurations must have been validated.
func InfoPeers(peerConfigs []*config.PeerConfig) []info.Peer {
	infoPeers := make([]info.Peer, 0, len(peerConfigs))
	for _, p := range peerConfigs {
		infoPeers = append(infoPeers, info.Peer{
			Info: peer.Info{
				PublicIP: p.GetIP(),
				ID:       p.GetID(),
			},
		})
	}
	return infoPeers
}
