// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package teleporterv2

import (
	"context"
	"fmt"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/avalanchego/vms/platformvm/warp"
	teleportermessengerv2 "github.com/ava-labs/icm-services/abi-bindings/go/TeleporterMessengerV2"
	"github.com/ava-labs/icm-services/relayer/messages"
	"github.com/ava-labs/icm-services/signature-aggregator/aggregator"
	"github.com/ava-labs/icm-services/utils"
	"github.com/ava-labs/icm-services/vms"
	"github.com/ava-labs/icm-services/vms/evm"
	"github.com/ava-labs/libevm/accounts/abi/bind"
	"github.com/ava-labs/libevm/common"
	"go.uber.org/zap"
)

// handlerBase holds the state and behavior shared by the TeleporterV2 handlers. Both verification
// paths relay the same TeleporterMessageV2 to the same destination TeleporterMessengerV2 and make
// the same send/skip decisions; they differ only in which validator set the signature is
// aggregated over and how the attestation is presented to the destination adapter.
type handlerBase struct {
	logger              logging.Logger
	teleporterMessage   *teleportermessengerv2.TeleporterMessageV2
	unsignedMessage     *warp.UnsignedMessage
	destinationClient   vms.DestinationClient
	signatureAggregator *aggregator.SignatureAggregator
	metrics             messages.Metrics
	quorumNumerator     uint64
	// teleporterMessageID identifies the message for delivery/replay checks.
	teleporterMessageID ids.ID
	messageConfig       *Config
	// teleporterAddress is the TeleporterMessengerV2 contract (receive target + message ID + status).
	teleporterAddress common.Address
}

// ShouldSendMessage returns true if the message should be relayed to the destination chain.
func (m *handlerBase) ShouldSendMessage() (bool, error) {
	// RequiredGasLimit is a Solidity uint256 (*big.Int). Calling Uint64() on a value that does not
	// fit in 64 bits is undefined, so treat any non-uint64 value as exceeding the block gas limit.
	destBlockGasLimit := m.destinationClient.BlockGasLimit()
	if !m.teleporterMessage.RequiredGasLimit.IsUint64() ||
		m.teleporterMessage.RequiredGasLimit.Uint64() > destBlockGasLimit {
		m.logger.Info(
			"Gas limit exceeds maximum threshold",
			zap.Stringer("requiredGasLimit", m.teleporterMessage.RequiredGasLimit),
			zap.Uint64("blockGasLimit", destBlockGasLimit),
		)
		return false, nil
	}

	if !messages.ContainsAllowedRelayer(
		m.teleporterMessage.AllowedRelayerAddresses, m.destinationClient.SenderAddresses(),
	) {
		m.logger.Info("Relayer EOA not allowed to deliver this message.")
		return false, nil
	}

	delivered, err := m.messageDelivered()
	if err != nil {
		m.logger.Error(
			"Failed to check if message has been delivered to destination chain.",
			zap.Error(err),
		)
		return false, err
	}
	if delivered {
		m.logger.Info("Message already delivered to destination.")
		return false, nil
	}

	return true, nil
}

// relay runs the relay flow shared with the other Warp message protocols over this message's
// send/skip decision, delegating the signing and delivery of the message to [deliver]. Returns
// the transaction hash if the message is successfully relayed, or the zero hash if it should not
// be sent or [deliver] found nothing left to send.
func (m *handlerBase) relay(deliver func(ctx context.Context) (common.Hash, error)) (common.Hash, error) {
	// The delivery is simulated on this context once the message is signed, so the deadline leaves
	// time for that on top of the signing.
	return m.warpRelay().Run(utils.DefaultSignAndSimulateTimeout, m.ShouldSendMessage, deliver)
}

// warpRelay signs the message and records the outcome of relaying it.
func (m *handlerBase) warpRelay() *messages.WarpRelay {
	return &messages.WarpRelay{
		Logger:              m.logger,
		Metrics:             m.metrics,
		SignatureAggregator: m.signatureAggregator,
		DestinationClient:   m.destinationClient,
		UnsignedMessage:     m.unsignedMessage,
		QuorumNumerator:     m.quorumNumerator,
	}
}

// sender delivers the message to the destination TeleporterMessengerV2.
func (m *handlerBase) sender() *messages.Sender {
	return &messages.Sender{
		// Receipts drive the gas a delivery needs, so they belong in every delivery log line.
		Logger:            m.logger.With(zap.Int("numReceipts", len(m.teleporterMessage.Receipts))),
		DestinationClient: m.destinationClient,
		To:                m.teleporterAddress,
		AllowedRelayers:   m.teleporterMessage.AllowedRelayerAddresses,
		Delivered:         m.messageDelivered,
	}
}

// messageDelivered reports whether the destination TeleporterMessengerV2 has received the
// message. Every query gets an RPC timeout of its own, so that a node that stops answering fails
// the attempt instead of blocking it forever.
func (m *handlerBase) messageDelivered() (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), utils.DefaultRPCTimeout)
	defer cancel()
	return MessageDelivered(ctx, m.destinationClient.Client(), m.teleporterAddress, m.teleporterMessageID)
}

// MessageDelivered reports whether the destination TeleporterMessengerV2 at
// [teleporterAddress] has received the message with [messageID].
func MessageDelivered(
	ctx context.Context,
	client evm.Client,
	teleporterAddress common.Address,
	messageID ids.ID,
) (bool, error) {
	messenger, err := teleportermessengerv2.NewTeleporterMessengerV2(teleporterAddress, client)
	if err != nil {
		return false, fmt.Errorf("failed to bind teleporter v2 messenger: %w", err)
	}
	return messenger.MessageReceived(&bind.CallOpts{Context: ctx}, messageID)
}
