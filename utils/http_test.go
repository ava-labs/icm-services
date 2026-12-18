// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package utils

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ava-labs/avalanchego/utils/logging"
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

// listenOnFreePort occupies a free port on every interface, as ServeAPI does.
func listenOnFreePort(t *testing.T) (net.Listener, uint16) {
	t.Helper()
	listener, err := net.Listen("tcp", ":0")
	require.NoError(t, err)
	return listener, uint16(listener.Addr().(*net.TCPAddr).Port)
}

func TestServeAPI(t *testing.T) {
	listener, port := listenOnFreePort(t)
	require.NoError(t, listener.Close())

	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() {
		served <- ServeAPI(ctx, logging.NoLog{}, port, mux, APILimits{})
	}()

	client := &http.Client{Timeout: 5 * time.Second}
	require.Eventually(t, func() bool {
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/ping", port))
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusNoContent
	}, 10*time.Second, 20*time.Millisecond, "the API never became available")

	// Shutting down because the context is done is not an error.
	cancel()
	select {
	case err := <-served:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("ServeAPI did not return after its context was cancelled")
	}
}

// The read timeout that ServeAPI sets bounds how long a request may take to arrive, not how long
// it may take to handle. net/http lifts the read deadline once the request body has been read to
// its end, so a handler that has decoded the request must keep a live context after the timeout
// has passed.
func TestReadTimeoutDoesNotCancelHandler(t *testing.T) {
	const readTimeout = 200 * time.Millisecond

	handled := make(chan error, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var dst decodeTestRequest
		if _, err := DecodeJSONBody(w, r, 1024, &dst); err != nil {
			handled <- err
			return
		}
		select {
		case <-r.Context().Done():
			handled <- fmt.Errorf("request context ended while the handler was running: %w", r.Context().Err())
		case <-time.After(5 * readTimeout):
			handled <- nil
		}
	}))
	server.Config.ReadTimeout = readTimeout
	server.Start()
	defer server.Close()

	resp, err := http.Post(server.URL, "application/json", strings.NewReader(`{"value":"abc"}`))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.NoError(t, <-handled)
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestServeAPIFailsIfPortIsTaken(t *testing.T) {
	listener, port := listenOnFreePort(t)
	defer listener.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := ServeAPI(ctx, logging.NoLog{}, port, http.NewServeMux(), APILimits{})
	require.ErrorContains(t, err, "Failed to start server")
}

// serveTestAPI runs ServeAPI with [handler] and [limits] until the test ends, and returns the
// address it can be reached at once it is listening.
func serveTestAPI(t *testing.T, handler http.Handler, limits APILimits) string {
	t.Helper()
	listener, port := listenOnFreePort(t)
	require.NoError(t, listener.Close())

	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		served <- ServeAPI(ctx, logging.NoLog{}, port, handler, limits)
	}()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-served)
	})

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	require.Eventually(t, func() bool {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			return false
		}
		return conn.Close() == nil
	}, 10*time.Second, 20*time.Millisecond, "the API never became available")
	return addr
}

// ServeAPI must apply the connection limit it is given: a connection over the limit is answered
// only once an open one closes.
func TestServeAPILimitsConnections(t *testing.T) {
	addr := serveTestAPI(
		t,
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
		APILimits{MaxConnections: 1},
	)
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", addr)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}

	// The first connection takes the only slot and never sends a request.
	stalled := dial()

	// The second is not answered while the first is open.
	waiting := dial()
	_, err := io.WriteString(waiting, "GET / HTTP/1.1\r\nHost: test\r\n\r\n")
	require.NoError(t, err)
	require.NoError(t, waiting.SetReadDeadline(time.Now().Add(250*time.Millisecond)))
	_, err = waiting.Read(make([]byte, 1))
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)

	// Closing the first connection frees its slot for the second.
	require.NoError(t, stalled.Close())
	require.NoError(t, waiting.SetReadDeadline(time.Now().Add(10*time.Second)))
	resp, err := http.ReadResponse(bufio.NewReader(waiting), nil)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
}

// ServeAPI must apply the write timeout it is given: a response that is not written in time is
// never delivered, and its connection is closed.
func TestServeAPIWriteTimeout(t *testing.T) {
	const writeTimeout = 100 * time.Millisecond

	var handled atomic.Bool
	addr := serveTestAPI(
		t,
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(3 * writeTimeout)
			w.WriteHeader(http.StatusNoContent)
			handled.Store(true)
		}),
		APILimits{WriteTimeout: writeTimeout},
	)

	conn, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer conn.Close()
	_, err = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: test\r\n\r\n")
	require.NoError(t, err)

	// The server closes the connection without having written any of the response.
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	response, err := io.ReadAll(conn)
	require.NoError(t, err)
	require.Empty(t, response)
	require.True(t, handled.Load())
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
