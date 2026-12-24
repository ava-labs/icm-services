package utils

import (
	"context"
	"time"

	"github.com/cenkalti/backoff/v4"
)

// WithRetriesTimeout uses an exponential backoff to run the operation until it
// succeeds or timeout limit has been reached. It is the caller's responsibility
// to ensure {operation} returns. It is safe for {operation} to take longer than {timeout}.
// {operation} should log any errors itself at an appropriate level.
func WithRetriesTimeout(
	operation backoff.Operation,
	notify backoff.Notify,
	timeout time.Duration,
) error {
	expBackOff := backoff.NewExponentialBackOff(
		backoff.WithMaxElapsedTime(timeout),
	)
	return backoff.RetryNotify(operation, expBackOff, notify)
}

// WithRetriesTimeoutContext is WithRetriesTimeout, except that it also stops retrying once {ctx}
// is done, without waiting out the backoff in progress, and then returns the error of {ctx}.
// {operation} is not interrupted, so it should observe {ctx} itself.
func WithRetriesTimeoutContext(
	ctx context.Context,
	operation backoff.Operation,
	notify backoff.Notify,
	timeout time.Duration,
) error {
	expBackOff := backoff.NewExponentialBackOff(
		backoff.WithMaxElapsedTime(timeout),
	)
	return backoff.RetryNotify(
		operation,
		backoff.WithContext(expBackOff, ctx),
		notify,
	)
}
