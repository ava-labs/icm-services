// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package utils

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/ava-labs/avalanchego/utils/logging"
	"go.uber.org/zap"
)

const (
	apiReadHeaderTimeout = 10 * time.Second
	// The API handlers bound the size of a request body (see DecodeJSONBody), so a sender that has
	// not delivered a whole request within apiReadTimeout is dropped rather than holding its
	// connection and buffered bytes open, as is a keep-alive connection that stays idle for
	// apiIdleTimeout.
	//
	// Handling a request can take far longer than reading it, and neither timeout limits that:
	// the server lifts the read deadline once the request body has been read to its end, so it
	// does not cancel the context of a handler that is still running, and there is no write
	// timeout.
	apiReadTimeout = 30 * time.Second
	apiIdleTimeout = 2 * time.Minute
)

// ServeAPI serves [handler] on [port] until [ctx] is done, and then shuts the server down
// gracefully. It returns an error if the server could not start or stopped for any other reason.
func ServeAPI(ctx context.Context, logger logging.Logger, port uint16, handler http.Handler) error {
	httpServer := &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		Handler:           handler,
		ReadHeaderTimeout: apiReadHeaderTimeout,
		ReadTimeout:       apiReadTimeout,
		IdleTimeout:       apiIdleTimeout,
	}
	// Handle graceful shutdown
	go func() {
		<-ctx.Done()
		if err := httpServer.Shutdown(context.Background()); err != nil {
			logger.Error("Failed to shutdown server", zap.Error(err))
		}
	}()

	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("Failed to start server: %w", err)
	}

	return nil
}

// DecodeJSONBody decodes the JSON body of [r] into [dst], reading at most [maxBytes] of it. A
// larger body fails before it is buffered in full, so a request cannot make the server allocate
// memory in proportion to a size chosen by its sender.
//
// If decoding fails, the returned status is the one to respond with:
// http.StatusRequestEntityTooLarge for a body over the limit, http.StatusBadRequest otherwise.
func DecodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) (int, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	err := json.NewDecoder(r.Body).Decode(dst)
	if err == nil {
		return http.StatusOK, nil
	}
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return http.StatusRequestEntityTooLarge, err
	}
	return http.StatusBadRequest, err
}
