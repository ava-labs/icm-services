// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// THIS IS AN EXAMPLE OF UNAUDITED CODE. DO NOT USE THIS IN PRODUCTION.

package validatorupdater

import (
	"context"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/stretchr/testify/require"
)

// A failed poll does not end the loop: the updater polls again at the next tick, and stops only
// when its context is done, which is not an error.
func TestRunPollLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	polls := 0
	poll := func(context.Context) error {
		polls++
		switch {
		case polls <= 2:
			// Both the initial poll and one made on a tick fail.
			return errors.New("poll failed")
		case polls == 4:
			cancel()
		}
		return nil
	}

	require.NoError(t, runPollLoop(ctx, logging.NoLog{}, time.Millisecond, poll))
	require.GreaterOrEqual(t, polls, 4)
}

type fakeGasPricer struct {
	price *big.Int
	err   error
	asked int
}

func (f *fakeGasPricer) SuggestGasPrice(context.Context) (*big.Int, error) {
	f.asked++
	return f.price, f.err
}

func TestGasPriceWithinBounds(t *testing.T) {
	maxGasPrice := big.NewInt(100)
	rpcErr := errors.New("rpc down")

	tests := map[string]struct {
		maxGasPrice *big.Int
		suggested   *big.Int
		suggestErr  error
		want        bool
		wantAsked   int
	}{
		// With no maximum configured the node is not asked at all.
		"no maximum":        {maxGasPrice: new(big.Int), want: true},
		"below the maximum": {maxGasPrice: maxGasPrice, suggested: big.NewInt(99), want: true, wantAsked: 1},
		"at the maximum":    {maxGasPrice: maxGasPrice, suggested: big.NewInt(100), want: true, wantAsked: 1},
		"above the maximum": {maxGasPrice: maxGasPrice, suggested: big.NewInt(101), wantAsked: 1},
		"node error":        {maxGasPrice: maxGasPrice, suggestErr: rpcErr, wantAsked: 1},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			client := &fakeGasPricer{price: test.suggested, err: test.suggestErr}
			ok, err := gasPriceWithinBounds(context.Background(), logging.NoLog{}, client, test.maxGasPrice)
			require.ErrorIs(t, err, test.suggestErr)
			require.Equal(t, test.want, ok)
			require.Equal(t, test.wantAsked, client.asked)
		})
	}
}
