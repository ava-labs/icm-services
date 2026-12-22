// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package utils

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRunPeriodically(t *testing.T) {
	t.Run("runs at once, without waiting for the first tick", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		calls := 0
		RunPeriodically(ctx, time.Hour, func(context.Context) {
			calls++
			cancel()
		})
		require.Equal(t, 1, calls)
	})

	t.Run("runs again on every tick until the context is done", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		calls := 0
		RunPeriodically(ctx, time.Millisecond, func(context.Context) {
			calls++
			if calls == 3 {
				cancel()
			}
		})
		require.GreaterOrEqual(t, calls, 3)
	})
}
