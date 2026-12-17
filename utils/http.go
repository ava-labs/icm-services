// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package utils

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"

	"golang.org/x/net/netutil"
)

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
