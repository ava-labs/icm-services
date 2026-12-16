// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package utils

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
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
		served <- ServeAPI(ctx, logging.NoLog{}, port, mux)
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
	err := ServeAPI(ctx, logging.NoLog{}, port, http.NewServeMux())
	require.ErrorContains(t, err, "Failed to start server")
}
