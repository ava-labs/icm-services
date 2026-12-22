// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package utils

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/ava-labs/avalanchego/utils/logging"
	"go.uber.org/zap"
	"golang.org/x/net/netutil"
)

const (
	apiReadHeaderTimeout = 10 * time.Second
	// The API handlers bound the size of a request body (see DecodeJSONBody), so a sender that has
	// not delivered a whole request within APIReadTimeout is dropped rather than holding its
	// connection and buffered bytes open, as is a keep-alive connection that stays idle for
	// apiIdleTimeout.
	//
	// Handling a request can take far longer than reading it, and neither timeout limits that:
	// the server lifts the read deadline once the request body has been read to its end, so it
	// does not cancel the context of a handler that is still running, and there is no write
	// timeout unless the service sets one in its APILimits.
	APIReadTimeout = 30 * time.Second
	apiIdleTimeout = 2 * time.Minute
)

// APILimits are the limits of an API server that depend on the service behind it. A field left
// at zero sets no limit.
type APILimits struct {
	// MaxConnections is the most connections kept open at once (see ListenWithConnLimit).
	MaxConnections int
	// WriteTimeout is how long the server has to write a response, counted from when the
	// request's headers have been read. It has to cover reading the request's body and handling
	// the request, not only writing the response.
	WriteTimeout time.Duration
}

// ServeAPI serves [handler] on [port], within [limits], until [ctx] is done, and then shuts the
// server down gracefully. It returns an error if the server could not start or stopped for any
// other reason.
func ServeAPI(
	ctx context.Context,
	logger logging.Logger,
	port uint16,
	handler http.Handler,
	limits APILimits,
) error {
	httpServer := &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		Handler:           handler,
		ReadHeaderTimeout: apiReadHeaderTimeout,
		ReadTimeout:       APIReadTimeout,
		WriteTimeout:      limits.WriteTimeout,
		IdleTimeout:       apiIdleTimeout,
	}
	// Handle graceful shutdown
	go func() {
		<-ctx.Done()
		if err := httpServer.Shutdown(context.Background()); err != nil {
			logger.Error("Failed to shutdown server", zap.Error(err))
		}
	}()

	var (
		listener net.Listener
		err      error
	)
	if limits.MaxConnections == 0 {
		listener, err = net.Listen("tcp", httpServer.Addr)
	} else {
		listener, err = ListenWithConnLimit(httpServer.Addr, limits.MaxConnections)
	}
	if err != nil {
		return fmt.Errorf("Failed to start server: %w", err)
	}
	if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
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

// ListenWithConnLimit listens on the TCP address [addr] and returns a listener that keeps at
// most [maxConns] accepted connections open at once. Connections over the limit are not accepted
// until an open one is closed, so they wait in the kernel's backlog without taking a file
// descriptor, goroutine or buffers from the process. This keeps clients that open connections
// and stall them from exhausting resources that the rest of the process shares.
//
// The limit bounds how many connections are open, not for how long. A server using the listener
// must also set read, write and idle timeouts, so that a stalled connection gives up its slot.
func ListenWithConnLimit(addr string, maxConns int) (net.Listener, error) {
	if maxConns < 1 {
		return nil, fmt.Errorf("connection limit must be positive, got %d", maxConns)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return netutil.LimitListener(listener, maxConns), nil
}
