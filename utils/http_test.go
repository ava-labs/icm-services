// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package utils

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type decodeTestRequest struct {
	Value string `json:"value"`
}

func TestDecodeJSONBody(t *testing.T) {
	const limit = 64

	valid := `{"value":"abc"}`
	// JSON whitespace padding up to the limit, followed by an invalid token, must be read in full
	// and fail as undecodable rather than as too large.
	atLimit := strings.Repeat(" ", limit-len("not json")) + "not json"
	require.Len(t, atLimit, limit)

	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantValue  string
	}{
		{name: "valid", body: valid, wantStatus: http.StatusOK, wantValue: "abc"},
		{name: "malformed", body: "not json", wantStatus: http.StatusBadRequest},
		{name: "malformed at the limit", body: atLimit, wantStatus: http.StatusBadRequest},
		{
			name:       "over the limit",
			body:       `{"value":"` + strings.Repeat("a", limit) + `"}`,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tt.body))
			var dst decodeTestRequest
			status, err := DecodeJSONBody(httptest.NewRecorder(), r, limit, &dst)
			require.Equal(t, tt.wantStatus, status)
			if tt.wantStatus == http.StatusOK {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.Equal(t, tt.wantValue, dst.Value)
		})
	}
}

// endlessReader yields 'a' forever and counts the bytes it has handed out.
type endlessReader struct {
	read int
}

func (e *endlessReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	e.read += len(p)
	return len(p), nil
}

// A body that never ends, here a JSON string that is never closed, must be abandoned once the
// limit is reached instead of being buffered for as long as the sender keeps writing.
func TestDecodeJSONBodyStopsReadingAtLimit(t *testing.T) {
	const limit = 4096

	prefix := `{"value":"`
	endless := &endlessReader{}
	r := httptest.NewRequest(http.MethodPost, "/", io.MultiReader(strings.NewReader(prefix), endless))

	var dst decodeTestRequest
	status, err := DecodeJSONBody(httptest.NewRecorder(), r, limit, &dst)
	require.Equal(t, http.StatusRequestEntityTooLarge, status)
	var maxBytesErr *http.MaxBytesError
	require.ErrorAs(t, err, &maxBytesErr)
	// One byte past the limit is read to tell a body at the limit from one over it.
	require.LessOrEqual(t, len(prefix)+endless.read, limit+1)
}

func TestListenWithConnLimitRejectsNonPositiveLimit(t *testing.T) {
	for _, maxConns := range []int{0, -1} {
		listener, err := ListenWithConnLimit("127.0.0.1:0", maxConns)
		require.Error(t, err)
		require.Nil(t, listener)
	}
}

// Connections over the limit must not be accepted, so that clients which open connections and
// stall them cannot hold more than the limit's worth of file descriptors and buffers. A waiting
// connection must be served once an open one is closed.
func TestListenWithConnLimitCapsOpenConnections(t *testing.T) {
	const limit = 3

	listener, err := ListenWithConnLimit("127.0.0.1:0", limit)
	require.NoError(t, err)

	var accepted atomic.Int32
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
		ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateNew {
				accepted.Add(1)
			}
		},
		ReadHeaderTimeout: time.Minute,
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	t.Cleanup(func() {
		require.NoError(t, server.Close())
		require.ErrorIs(t, <-serveErr, http.ErrServerClosed)
	})

	dial := func() net.Conn {
		conn, err := net.Dial("tcp", listener.Addr().String())
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}

	// Fill every slot with a connection that never sends a request.
	stalled := make([]net.Conn, limit)
	for i := range stalled {
		stalled[i] = dial()
	}
	require.Eventually(
		t,
		func() bool { return accepted.Load() == limit },
		10*time.Second,
		10*time.Millisecond,
	)

	// One more connection completes its handshake in the kernel's backlog, but the server must
	// neither accept it nor answer the request it sends.
	waiting := dial()
	_, err = io.WriteString(waiting, "GET / HTTP/1.1\r\nHost: test\r\n\r\n")
	require.NoError(t, err)
	require.Never(
		t,
		func() bool { return accepted.Load() > limit },
		250*time.Millisecond,
		10*time.Millisecond,
	)

	// Closing a stalled connection frees its slot for the waiting one.
	require.NoError(t, stalled[0].Close())
	require.NoError(t, waiting.SetReadDeadline(time.Now().Add(10*time.Second)))
	resp, err := http.ReadResponse(bufio.NewReader(waiting), nil)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	require.Equal(t, int32(limit+1), accepted.Load())
}
