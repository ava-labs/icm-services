// Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package relayer

import (
	"fmt"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/icm-services/peers/clients"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/icm-services/relayer/messages"
	offchainregistry "github.com/ava-labs/icm-services/relayer/messages/off-chain-registry"
	"github.com/ava-labs/icm-services/relayer/messages/teleporter"
	teleporterv2 "github.com/ava-labs/icm-services/relayer/messages/teleporterv2"
	"github.com/ava-labs/icm-services/relayer/messages/zk"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/ethclient"
)

// NewMessageHandlerFactory returns the MessageHandlerFactory for the protocol identified
// by cfg.MessageFormat. Returns an error for unknown or unsupported protocols.
func NewMessageHandlerFactory(
	address common.Address,
	cfg config.MessageProtocolConfig,
	pChainClient clients.CanonicalValidatorState,
	sourceSubnetID ids.ID,
	sourceClient *ethclient.Client,
) (messages.MessageHandlerFactory, error) {
	switch config.ParseMessageProtocol(cfg.MessageFormat) {
	case config.TELEPORTER:
		return teleporter.NewMessageHandlerFactory(address, cfg)
	case config.OFF_CHAIN_REGISTRY:
		return offchainregistry.NewMessageHandlerFactory(cfg)
	case config.TELEPORTER_V2:
		return teleporterv2.NewMessageHandlerFactory(address, cfg, pChainClient, sourceSubnetID)
	case config.ZK:
		return zk.NewMessageHandlerFactory(address, cfg, sourceClient)
	default:
		return nil, fmt.Errorf("invalid message format %s", cfg.MessageFormat)
	}
}
