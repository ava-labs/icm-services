// Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package teleporter

import (
	"context"
	"fmt"
	"time"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/avalanchego/vms/evm/predicate"
	"github.com/ava-labs/avalanchego/vms/platformvm/warp"
	warpPayload "github.com/ava-labs/avalanchego/vms/platformvm/warp/payload"
	teleportermessenger "github.com/ava-labs/icm-services/abi-bindings/go/teleporter/TeleporterMessenger"
	gasUtils "github.com/ava-labs/icm-services/icm-contracts/utils/gas-utils"
	teleporterUtils "github.com/ava-labs/icm-services/icm-contracts/utils/teleporter-utils"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/icm-services/relayer/messages"
	"github.com/ava-labs/icm-services/signature-aggregator/aggregator"
	"github.com/ava-labs/icm-services/utils"
	"github.com/ava-labs/icm-services/vms"
	"github.com/ava-labs/icm-services/vms/evm"
	"github.com/ava-labs/libevm/accounts/abi/bind"
	"github.com/ava-labs/libevm/common"
	"go.uber.org/zap"
)

type factory struct {
	messageConfig   *Config
	protocolAddress common.Address
}

type messageHandler struct {
	logger              logging.Logger
	teleporterMessage   *teleportermessenger.TeleporterMessage
	unsignedMessage     *warp.UnsignedMessage
	destinationClient   vms.DestinationClient
	signatureAggregator *aggregator.SignatureAggregator
	metrics             messages.Metrics
	teleporterMessageID ids.ID
	messageConfig       *Config
	protocolAddress     common.Address
	signingSubnetID     ids.ID
	quorumNumerator     uint64
}

func NewMessageHandlerFactory(
	messageProtocolAddress common.Address,
	messageProtocolConfig config.MessageProtocolConfig,
) (messages.MessageHandlerFactory, error) {
	messageConfig, err := ConfigFromMap(messageProtocolConfig.Settings)
	if err != nil {
		return nil, fmt.Errorf("invalid teleporter config: %w", err)
	}

	return &factory{
		messageConfig:   messageConfig,
		protocolAddress: messageProtocolAddress,
	}, nil
}

// EventFilter returns the filter matching the Warp messages sent by the Teleporter contract.
func (f *factory) EventFilter() evm.EventFilter {
	return messages.WarpEventFilter(f.protocolAddress)
}

func (f *factory) NewMessageHandler(
	logger logging.Logger,
	message *messages.SourceMessage,
	destinationClient vms.DestinationClient,
	signatureAggregator *aggregator.SignatureAggregator,
	metrics messages.Metrics,
	signingSubnetID ids.ID,
	quorumNumerator uint64,
) (messages.MessageHandler, error) {
	unsignedMessage, teleporterMessage, err := parseMessage(message)
	if err != nil {
		logger.Error(
			"Failed to parse teleporter message.",
			zap.Stringer("sourceTxID", message.SourceTxID),
			zap.Error(err),
		)
		return nil, err
	}
	destinationBlockChainID := destinationClient.DestinationBlockchainID()
	teleporterMessageID, err := teleporterUtils.CalculateMessageID(
		f.protocolAddress,
		unsignedMessage.SourceChainID,
		destinationBlockChainID,
		teleporterMessage.MessageNonce,
	)
	if err != nil {
		logger.Error(
			"Failed to calculate Teleporter message ID.",
			zap.Stringer("warpMessageID", unsignedMessage.ID()),
			zap.Error(err),
		)
		return &messageHandler{}, err
	}

	logFields := []zap.Field{
		zap.Stringer("warpMessageID", unsignedMessage.ID()),
		zap.Stringer("teleporterMessageID", teleporterMessageID),
		zap.Stringer("destinationBlockchainID", destinationBlockChainID),
	}
	return &messageHandler{
		logger:            logger.With(logFields...),
		teleporterMessage: teleporterMessage,

		unsignedMessage:     unsignedMessage,
		destinationClient:   destinationClient,
		signatureAggregator: signatureAggregator,
		metrics:             metrics,
		teleporterMessageID: teleporterMessageID,
		messageConfig:       f.messageConfig,
		protocolAddress:     f.protocolAddress,
		signingSubnetID:     signingSubnetID,
		quorumNumerator:     quorumNumerator,
	}, nil
}

func (f *factory) GetMessageRoutingInfo(
	message *messages.SourceMessage,
) (messages.MessageRoutingInfo, error) {
	unsignedMessage, teleporterMessage, err := parseMessage(message)
	if err != nil {
		return messages.MessageRoutingInfo{}, fmt.Errorf("failed to parse teleporter message: %w", err)
	}
	return messages.MessageRoutingInfo{
		SourceChainID:      unsignedMessage.SourceChainID,
		SenderAddress:      teleporterMessage.OriginSenderAddress,
		DestinationChainID: teleporterMessage.DestinationBlockchainID,
		DestinationAddress: teleporterMessage.DestinationAddress,
	}, nil
}

// ShouldSendMessage returns true if the message should be sent to the destination chain
func (m *messageHandler) ShouldSendMessage() (bool, error) {
	destBlockGasLimit := m.destinationClient.BlockGasLimit()

	// Check that the whole delivery fits in a block, not just the message's own execution
	// budget. A message's receipt count is attacker-controlled and unbounded - Teleporter's
	// sendSpecifiedReceipts is permissionless, caps nothing, and hardcodes requiredGasLimit to
	// zero - so the receipts, not RequiredGasLimit, are what can push a delivery past the block
	// limit. Signers and predicate chunks are not known until the signature is aggregated;
	// omitting them makes this a lower bound on the limit SendMessage will compute, so this
	// never declines a message that would have fit.
	//
	// RequiredGasLimit is a Solidity uint256 (*big.Int). CalculateReceiveMessageGasLimit returns
	// an error for any value that does not fit in a uint64, which is treated as exceeding the
	// block gas limit.
	minGasLimit, err := gasUtils.CalculateReceiveMessageGasLimit(
		0,
		m.teleporterMessage.RequiredGasLimit,
		0,
		len(m.unsignedMessage.Payload),
		len(m.teleporterMessage.Receipts),
	)
	if err != nil || minGasLimit > destBlockGasLimit {
		m.logger.Info(
			"Delivery gas limit exceeds destination block gas limit",
			zap.Stringer("requiredGasLimit", m.teleporterMessage.RequiredGasLimit),
			zap.Int("numReceipts", len(m.teleporterMessage.Receipts)),
			zap.Uint64("minDeliveryGasLimit", minGasLimit),
			zap.Uint64("blockGasLimit", destBlockGasLimit),
			zap.Error(err),
		)
		return false, nil
	}

	// Check if the relayer is allowed to deliver this message
	if !messages.ContainsAllowedRelayer(
		m.teleporterMessage.AllowedRelayerAddresses,
		m.destinationClient.SenderAddresses(),
	) {
		m.logger.Info("Relayer EOA not allowed to deliver this message.")
		return false, nil
	}

	// Check if the message has already been delivered to the destination chain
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

// SendMessage extracts the gasLimit and packs the call data to call the receiveCrossChainMessage
// method of the Teleporter contract, then simulates, broadcasts and confirms the delivery. Returns
// the zero hash if nothing was sent because the message turned out to be delivered already.
func (m *messageHandler) SendMessage(ctx context.Context, signedMessage *warp.Message) (common.Hash, error) {
	m.logger.Info("Sending message to destination chain")
	numSigners, err := signedMessage.Signature.NumSigners()
	if err != nil {
		m.logger.Error("Failed to get number of signers")
		return common.Hash{}, err
	}

	gasLimit, err := gasUtils.CalculateReceiveMessageGasLimit(
		numSigners,
		m.teleporterMessage.RequiredGasLimit,
		len(predicate.New(signedMessage.Bytes())),
		len(signedMessage.Payload),
		len(m.teleporterMessage.Receipts),
	)
	if err != nil {
		m.logger.Error("Failed to calculate gas limit for receiveCrossChainMessage call")
		return common.Hash{}, err
	}

	// Re-check against the block gas limit now that the signature fixes the signer and predicate
	// chunk counts. ShouldSendMessage only had a lower bound, and broadcasting a transaction that
	// cannot fit in a block would burn the relayer's funds for a guaranteed failure.
	if blockGasLimit := m.destinationClient.BlockGasLimit(); gasLimit > blockGasLimit {
		m.logger.Warn(
			"Delivery gas limit exceeds destination block gas limit, not sending",
			zap.Uint64("gasLimit", gasLimit),
			zap.Uint64("blockGasLimit", blockGasLimit),
			zap.Int("numReceipts", len(m.teleporterMessage.Receipts)),
		)
		return common.Hash{}, fmt.Errorf(
			"%w: %d exceeds %d",
			messages.ErrDeliveryExceedsBlockGasLimit, gasLimit, blockGasLimit,
		)
	}

	// Construct the transaction call data to call the receive cross chain message method of the receiver precompile.
	callData, err := teleportermessenger.PackReceiveCrossChainMessage(
		0,
		common.HexToAddress(m.messageConfig.RewardAddress),
	)
	if err != nil {
		m.logger.Error("Failed packing receiveCrossChainMessage call data")
		return common.Hash{}, err
	}

	return m.sender().Send(ctx, utils.SignedWarpMessageToAccessList(signedMessage), gasLimit, callData)
}

// sender delivers the message to the destination Teleporter.
func (m *messageHandler) sender() *messages.Sender {
	return &messages.Sender{
		// Receipts drive the gas a delivery needs, so they belong in every delivery log line.
		Logger:            m.logger.With(zap.Int("numReceipts", len(m.teleporterMessage.Receipts))),
		DestinationClient: m.destinationClient,
		To:                m.protocolAddress,
		AllowedRelayers:   m.teleporterMessage.AllowedRelayerAddresses,
		Delivered:         m.messageDelivered,
	}
}

// ProcessMessage relays the message to the destination chain by aggregating a signature for it
// and sending it via SendMessage. It does not retry on failure or checkpoint the height.
// Returns the transaction hash if the message is successfully relayed.
func (m *messageHandler) ProcessMessage() (common.Hash, error) {
	m.logger.Info("Relaying message")
	shouldSend, err := m.ShouldSendMessage()
	if err != nil {
		m.metrics.IncFailedRelayMessageCount("failed to check if message should be sent")
		return common.Hash{}, fmt.Errorf("failed to check if message should be sent: %w", err)
	}
	if !shouldSend {
		m.logger.Info("Message should not be sent")
		return common.Hash{}, nil
	}
	unsignedMessage := m.unsignedMessage

	startCreateSignedMessageTime := time.Now()

	// The delivery is simulated on this context once the message is signed, so the deadline leaves
	// time for that on top of the signing.
	ctx, cancel := context.WithTimeout(context.Background(), utils.DefaultSignAndSimulateTimeout)
	defer cancel()

	// Determine the appropriate P-Chain height for validator set selection
	pchainHeight, err := m.destinationClient.GetPChainHeightForDestination(ctx)
	if err != nil {
		m.metrics.IncFailedRelayMessageCount("failed to determine P-Chain height")
		return common.Hash{}, fmt.Errorf("failed to determine P-Chain height for validator set: %w", err)
	}

	signedMessage, err := m.signatureAggregator.CreateSignedMessage(
		ctx,
		m.logger,
		unsignedMessage,
		nil,
		m.signingSubnetID,
		m.quorumNumerator,
		pchainHeight,
	)
	m.metrics.IncFetchSignatureAppRequestCount()
	if err != nil {
		m.metrics.IncFailedRelayMessageCount("failed to create signed warp message via AppRequest network")
		return common.Hash{}, fmt.Errorf("failed to create signed warp message via AppRequest network: %w", err)
	}

	// create signed message latency (ms)
	m.metrics.SetCreateSignedMessageLatencyMS(float64(time.Since(startCreateSignedMessageTime).Milliseconds()))

	txHash, err := m.SendMessage(ctx, signedMessage)
	if err != nil {
		m.metrics.IncFailedRelayMessageCount("failed to send warp message")
		return common.Hash{}, fmt.Errorf("failed to send warp message: %w", err)
	}
	if txHash == (common.Hash{}) {
		// Nothing was sent: the message turned out to be delivered already while sending it.
		return common.Hash{}, nil
	}
	m.logger.Info(
		"Finished relaying message to destination chain",
		zap.Stringer("txID", txHash),
	)
	m.metrics.IncSuccessfulRelayMessageCount()

	return txHash, nil
}

// messageDelivered reports whether the destination Teleporter has received the message. Every
// query gets an RPC timeout of its own, so that a node that stops answering fails the attempt
// instead of blocking it forever.
func (m *messageHandler) messageDelivered() (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), utils.DefaultRPCTimeout)
	defer cancel()
	return m.getTeleporterMessenger().MessageReceived(&bind.CallOpts{Context: ctx}, m.teleporterMessageID)
}

// parseMessage decodes the Teleporter message that [message] was sent as. Teleporter sends its
// messages through the Warp precompile, so the source message payload is the encoded unsigned
// Warp message that carries the Teleporter message as its addressed payload.
func parseMessage(
	message *messages.SourceMessage,
) (*warp.UnsignedMessage, *teleportermessenger.TeleporterMessage, error) {
	unsignedMessage, err := utils.UnpackWarpMessage(message.Payload)
	if err != nil {
		return nil, nil, fmt.Errorf("failed parsing unsigned warp message: %w", err)
	}
	addressedPayload, err := warpPayload.ParseAddressedCall(unsignedMessage.Payload)
	if err != nil {
		return nil, nil, fmt.Errorf("failed parsing addressed payload: %w", err)
	}
	var teleporterMessage teleportermessenger.TeleporterMessage
	err = teleporterMessage.Unpack(addressedPayload.Payload)
	if err != nil {
		return nil, nil, fmt.Errorf("failed unpacking teleporter message: %w", err)
	}

	return unsignedMessage, &teleporterMessage, nil
}

// getTeleporterMessenger returns the Teleporter messenger instance for the destination chain.
// Panic instead of returning errors because this should never happen, and if it does, we do not
// want to log and swallow the error, since operations after this will fail too.
func (m *messageHandler) getTeleporterMessenger() *teleportermessenger.TeleporterMessenger {
	// Get the teleporter messenger contract
	teleporterMessenger, err := teleportermessenger.NewTeleporterMessenger(m.protocolAddress, m.destinationClient.Client())
	if err != nil {
		panic(fmt.Sprintf("Failed to get teleporter messenger contract: %s", err.Error()))
	}
	return teleporterMessenger
}
