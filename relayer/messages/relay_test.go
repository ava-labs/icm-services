// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package messages

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/avalanchego/vms/platformvm/warp"
	mock_vms "github.com/ava-labs/icm-services/vms/mocks"
	"github.com/ava-labs/libevm/common"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// recordedMetrics records what a relay reports. The generated mock cannot be used here, since it
// imports this package.
type recordedMetrics struct {
	successes int
	failures  []string
}

func (m *recordedMetrics) IncSuccessfulRelayMessageCount() { m.successes++ }

func (m *recordedMetrics) IncFailedRelayMessageCount(reason string) {
	m.failures = append(m.failures, reason)
}
func (*recordedMetrics) IncAbandonedRelayMessageCount(string)    {}
func (*recordedMetrics) IncFetchSignatureAppRequestCount()       {}
func (*recordedMetrics) SetCreateSignedMessageLatencyMS(float64) {}

func newTestRelay() (*WarpRelay, *recordedMetrics) {
	metrics := &recordedMetrics{}
	return &WarpRelay{Logger: logging.NoLog{}, Metrics: metrics}, metrics
}

func shouldSendReturns(send bool, err error) func() (bool, error) {
	return func() (bool, error) { return send, err }
}

// A failure to decide whether to send is reported as a failed relay, and nothing is delivered.
func TestWarpRelayRunShouldSendError(t *testing.T) {
	relay, metrics := newTestRelay()
	errShouldSend := errors.New("connection refused")

	_, err := relay.Run(
		time.Minute,
		shouldSendReturns(false, errShouldSend),
		func(context.Context) (common.Hash, error) {
			t.Fatal("deliver must not be called")
			return common.Hash{}, nil
		},
	)
	require.ErrorIs(t, err, errShouldSend)
	require.Equal(t, []string{"failed to check if message should be sent"}, metrics.failures)
	require.Zero(t, metrics.successes)
}

// A message that should not be sent is neither delivered nor counted as relayed or failed.
func TestWarpRelayRunSkipsMessage(t *testing.T) {
	relay, metrics := newTestRelay()

	txHash, err := relay.Run(
		time.Minute,
		shouldSendReturns(false, nil),
		func(context.Context) (common.Hash, error) {
			t.Fatal("deliver must not be called")
			return common.Hash{}, nil
		},
	)
	require.NoError(t, err)
	require.Equal(t, common.Hash{}, txHash)
	require.Empty(t, metrics.failures)
	require.Zero(t, metrics.successes)
}

// The delivery runs on a context bounded by the given timeout, and a delivery that reports a
// transaction is counted as relayed.
func TestWarpRelayRunDelivers(t *testing.T) {
	relay, metrics := newTestRelay()

	var deadline time.Time
	txHash, err := relay.Run(
		time.Minute,
		shouldSendReturns(true, nil),
		func(ctx context.Context) (common.Hash, error) {
			deadline, _ = ctx.Deadline()
			return testTxHash, nil
		},
	)
	require.NoError(t, err)
	require.Equal(t, testTxHash, txHash)
	require.WithinDuration(t, time.Now().Add(time.Minute), deadline, time.Second)
	require.Empty(t, metrics.failures)
	require.Equal(t, 1, metrics.successes)
}

// A delivery that found nothing left to send reports the zero hash, which is not counted as
// relayed.
func TestWarpRelayRunNothingSent(t *testing.T) {
	relay, metrics := newTestRelay()

	txHash, err := relay.Run(
		time.Minute,
		shouldSendReturns(true, nil),
		func(context.Context) (common.Hash, error) { return common.Hash{}, nil },
	)
	require.NoError(t, err)
	require.Equal(t, common.Hash{}, txHash)
	require.Empty(t, metrics.failures)
	require.Zero(t, metrics.successes)
}

// A delivery error is returned as is. The step that failed records its own failure metric, so Run
// adds none.
func TestWarpRelayRunDeliverError(t *testing.T) {
	relay, metrics := newTestRelay()
	errDeliver := errors.New("delivery failed")

	_, err := relay.Run(
		time.Minute,
		shouldSendReturns(true, nil),
		func(context.Context) (common.Hash, error) { return testTxHash, errDeliver },
	)
	require.ErrorIs(t, err, errDeliver)
	require.Empty(t, metrics.failures)
	require.Zero(t, metrics.successes)
}

// Without a P-Chain height there is no validator set to sign with, so the attempt ends before
// anything is signed or sent.
func TestWarpRelaySignAndSendPChainHeightError(t *testing.T) {
	ctrl := gomock.NewController(t)
	relay, metrics := newTestRelay()
	destinationClient := mock_vms.NewMockDestinationClient(ctrl)
	relay.DestinationClient = destinationClient
	errPChainHeight := errors.New("connection refused")
	destinationClient.EXPECT().
		GetPChainHeightForDestination(gomock.Any()).
		Return(uint64(0), errPChainHeight).
		Times(1)

	_, err := relay.SignAndSend(
		context.Background(),
		ids.Empty,
		func(context.Context, *warp.Message) (common.Hash, error) {
			t.Fatal("send must not be called")
			return common.Hash{}, nil
		},
	)
	require.ErrorIs(t, err, errPChainHeight)
	require.Equal(t, []string{"failed to determine P-Chain height"}, metrics.failures)
}
