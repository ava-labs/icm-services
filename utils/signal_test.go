// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package utils

import (
	"context"
	"syscall"
	"testing"
	"time"

	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/stretchr/testify/require"
)

func TestCancelOnSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cancelled := make(chan struct{})
	CancelOnSignal(ctx, logging.NoLog{}, func() { close(cancelled) })

	// CancelOnSignal has registered for the signal by the time it returns, so the signal is
	// delivered to it and does not terminate the test process.
	require.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGTERM))

	select {
	case <-cancelled:
	case <-time.After(10 * time.Second):
		t.Fatal("the termination signal did not cancel")
	}
}
