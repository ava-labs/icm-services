// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package messages

import (
	"context"
	"fmt"
	"time"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/avalanchego/vms/platformvm/warp"
	"github.com/ava-labs/icm-services/signature-aggregator/aggregator"
	"github.com/ava-labs/icm-services/vms"
	"github.com/ava-labs/libevm/common"
	"go.uber.org/zap"
)

// WarpRelay runs the steps of relaying a single message that are the same for every message
// protocol verified by an aggregate signature over a Warp message: deciding whether to send,
// aggregating the signature, and recording the outcome. What differs between protocols (the
// send/skip decision and how the signed message is delivered) is passed in by the handler.
type WarpRelay struct {
	Logger              logging.Logger
	Metrics             Metrics
	SignatureAggregator *aggregator.SignatureAggregator
	DestinationClient   vms.DestinationClient
	// UnsignedMessage is the Warp message the signature is aggregated over.
	UnsignedMessage *warp.UnsignedMessage
	QuorumNumerator uint64
}

// Run relays the message if [shouldSend] says so, delegating the signing and delivery to
// [deliver] and bounding both by [timeout]. It does not retry on failure or checkpoint the
// height. Returns the transaction hash if the message is successfully relayed, or the zero hash
// if it should not be sent or [deliver] found nothing left to send.
func (r *WarpRelay) Run(
	timeout time.Duration,
	shouldSend func() (bool, error),
	deliver func(ctx context.Context) (common.Hash, error),
) (common.Hash, error) {
	r.Logger.Info("Relaying message")
	send, err := shouldSend()
	if err != nil {
		r.Metrics.IncFailedRelayMessageCount("failed to check if message should be sent")
		return common.Hash{}, fmt.Errorf("failed to check if message should be sent: %w", err)
	}
	if !send {
		r.Logger.Info("Message should not be sent")
		return common.Hash{}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	txHash, err := deliver(ctx)
	if err != nil {
		return common.Hash{}, err
	}
	if txHash == (common.Hash{}) {
		// Nothing was sent: the message turned out to be delivered already while sending it.
		return common.Hash{}, nil
	}
	r.Logger.Info(
		"Finished relaying message to destination chain",
		zap.Stringer("txID", txHash),
	)
	r.Metrics.IncSuccessfulRelayMessageCount()
	return txHash, nil
}

// SignAndSend aggregates a signature over the message from the [signingSubnetID] validator set
// at the P-Chain height the destination verifies against, and hands the signed message to
// [send]. It is the delivery of the protocols that present the signed message to the destination
// as a transaction predicate.
func (r *WarpRelay) SignAndSend(
	ctx context.Context,
	signingSubnetID ids.ID,
	send func(ctx context.Context, signedMessage *warp.Message) (common.Hash, error),
) (common.Hash, error) {
	// Determine the appropriate P-Chain height for validator set selection
	pChainHeight, err := r.DestinationClient.GetPChainHeightForDestination(ctx)
	if err != nil {
		r.Metrics.IncFailedRelayMessageCount("failed to determine P-Chain height")
		return common.Hash{}, fmt.Errorf("failed to determine P-Chain height for validator set: %w", err)
	}

	signedMessage, err := r.SignMessage(ctx, signingSubnetID, pChainHeight)
	if err != nil {
		return common.Hash{}, err
	}

	txHash, err := send(ctx, signedMessage)
	if err != nil {
		r.Metrics.IncFailedRelayMessageCount("failed to send warp message")
		return common.Hash{}, fmt.Errorf("failed to send warp message: %w", err)
	}
	return txHash, nil
}

// SignMessage aggregates a signature over the message from the [signingSubnetID] validator set at
// [pChainHeight], recording the request count and latency metrics.
func (r *WarpRelay) SignMessage(
	ctx context.Context,
	signingSubnetID ids.ID,
	pChainHeight uint64,
) (*warp.Message, error) {
	startCreateSignedMessageTime := time.Now()
	signedMessage, err := r.SignatureAggregator.CreateSignedMessage(
		ctx,
		r.Logger,
		r.UnsignedMessage,
		nil,
		signingSubnetID,
		r.QuorumNumerator,
		pChainHeight,
	)
	r.Metrics.IncFetchSignatureAppRequestCount()
	if err != nil {
		r.Metrics.IncFailedRelayMessageCount("failed to create signed warp message via AppRequest network")
		return nil, fmt.Errorf("failed to create signed warp message via AppRequest network: %w", err)
	}
	r.Metrics.SetCreateSignedMessageLatencyMS(float64(time.Since(startCreateSignedMessageTime).Milliseconds()))
	return signedMessage, nil
}
