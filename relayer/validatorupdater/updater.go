// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// THIS IS AN EXAMPLE OF UNAUDITED CODE. DO NOT USE THIS IN PRODUCTION.

package validatorupdater

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/icm-services/utils"
	"github.com/ava-labs/icm-services/vms/evm"
	ethereum "github.com/ava-labs/libevm"
	"github.com/ava-labs/libevm/core/types"
	"go.uber.org/zap"
)

// This file holds what the updaters of this package have in common: each polls on an interval
// and keeps one contract up to date by sending it transactions from a single account.

// weiPerGwei is the conversion factor between gwei and wei.
var weiPerGwei = big.NewInt(1_000_000_000)

// txTracker is the subset of evm.TxTracker an updater uses to see the
// transactions it broadcasts through to a known outcome.
type txTracker interface {
	WaitMined(ctx context.Context, tx *types.Transaction) (*types.Receipt, error)
	Unconfirmed() *types.Transaction
	Resolve(ctx context.Context, allowReplacement func(context.Context) (bool, error)) (bool, error)
}

var _ txTracker = (*evm.TxTracker)(nil)

// runPollLoop calls [poll] at once and then every [interval], and returns nil once [ctx] is
// done. A poll that fails is logged and tried again at the next tick.
func runPollLoop(
	ctx context.Context,
	logger logging.Logger,
	interval time.Duration,
	poll func(context.Context) error,
) error {
	utils.RunPeriodically(ctx, interval, func(ctx context.Context) {
		if err := poll(ctx); err != nil {
			logger.Error("Update check failed", zap.Error(err))
		}
	})
	// Being asked to stop is a clean exit, not a failure: returning ctx.Err() would make
	// the relayer's errgroup treat every graceful shutdown as an error.
	return nil
}

// gasPriceWithinBounds reports whether the destination's suggested gas price
// is at or below [maxGasPriceWei]. A zero threshold disables the check. A
// false result means "defer until the next poll".
func gasPriceWithinBounds(
	ctx context.Context,
	logger logging.Logger,
	client ethereum.GasPricer,
	maxGasPriceWei *big.Int,
) (bool, error) {
	if maxGasPriceWei.Sign() == 0 {
		return true, nil
	}
	suggested, err := client.SuggestGasPrice(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to get suggested gas price: %w", err)
	}
	if suggested.Cmp(maxGasPriceWei) > 0 {
		logger.Info("Skipping update: suggested gas price above threshold",
			zap.String("suggestedGasPriceWei", suggested.String()),
			zap.String("maxGasPriceWei", maxGasPriceWei.String()),
		)
		return false, nil
	}
	logger.Debug("Suggested gas price within threshold",
		zap.String("suggestedGasPriceWei", suggested.String()),
		zap.String("maxGasPriceWei", maxGasPriceWei.String()),
	)
	return true, nil
}
