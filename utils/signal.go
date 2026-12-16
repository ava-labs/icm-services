// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package utils

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/ava-labs/avalanchego/utils/logging"
	"go.uber.org/zap"
)

// CancelOnSignal calls [cancel] when the process receives an interrupt or a termination signal,
// so that a service shuts down gracefully instead of being killed. It stops waiting for a signal
// once [ctx] is done, and does not block.
func CancelOnSignal(ctx context.Context, logger logging.Logger, cancel context.CancelFunc) {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	go func() {
		select {
		case sig := <-sigChan:
			logger.Info("Received os signal", zap.Stringer("signal", sig))
			cancel()
		case <-ctx.Done():
		}
	}()
}
