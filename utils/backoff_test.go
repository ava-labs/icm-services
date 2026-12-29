package utils

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWithMaxRetries(t *testing.T) {
	t.Run("NotEnoughRetry", func(t *testing.T) {
		retryable := newMockRetryableFn(3)
		err := WithRetriesTimeout(
			func() (err error) {
				_, err = retryable.Run()
				return err
			},
			func(err error, duration time.Duration) {},
			// using default values: we want to run max 2 tries.
			624*time.Millisecond,
		)
		require.Error(t, err)
	})
	t.Run("EnoughRetry", func(t *testing.T) {
		retryable := newMockRetryableFn(2)
		var res bool
		err := WithRetriesTimeout(
			func() (err error) {
				res, err = retryable.Run()
				return err
			},
			func(err error, duration time.Duration) {},
			// using default values we want to run 3 tries.
			2000*time.Millisecond,
		)
		require.NoError(t, err)
		require.True(t, res)
	})
}

func TestWithRetriesTimeoutContext(t *testing.T) {
	// A context that ends while an attempt is backing off stops the retries, long before the
	// timeout.
	t.Run("ContextDone", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		attempts := 0
		err := WithRetriesTimeoutContext(
			ctx,
			func() error {
				attempts++
				return errors.New("error")
			},
			func(error, time.Duration) { cancel() },
			time.Hour,
		)
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, 1, attempts)
	})
	// A context that is not done changes nothing.
	t.Run("EnoughRetry", func(t *testing.T) {
		retryable := newMockRetryableFn(2)
		var res bool
		err := WithRetriesTimeoutContext(
			context.Background(),
			func() (err error) {
				res, err = retryable.Run()
				return err
			},
			func(error, time.Duration) {},
			2000*time.Millisecond,
		)
		require.NoError(t, err)
		require.True(t, res)
	})
	t.Run("NotEnoughRetry", func(t *testing.T) {
		retryable := newMockRetryableFn(3)
		err := WithRetriesTimeoutContext(
			context.Background(),
			func() (err error) {
				_, err = retryable.Run()
				return err
			},
			func(error, time.Duration) {},
			624*time.Millisecond,
		)
		require.ErrorContains(t, err, "error")
	})
}

type mockRetryableFn struct {
	counter uint64
	trigger uint64
}

func newMockRetryableFn(trigger uint64) mockRetryableFn {
	return mockRetryableFn{
		counter: 0,
		trigger: trigger,
	}
}

func (m *mockRetryableFn) Run() (bool, error) {
	if m.counter >= m.trigger {
		return true, nil
	}
	m.counter++
	return false, errors.New("error")
}
