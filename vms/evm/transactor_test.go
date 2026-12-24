// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package evm

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ava-labs/libevm/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newChainIDServer serves eth_chainId with [chainID] (hex) and counts the requests it receives.
func newChainIDServer(t *testing.T, chainID string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	requests := new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		// The handler runs on its own goroutine, where require must not be used.
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": req.ID, "result": chainID,
		}))
	}))
	t.Cleanup(srv.Close)
	return srv, requests
}

func TestDialKeyedTransactor(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	keyHex := hex.EncodeToString(crypto.FromECDSA(key))
	srv, _ := newChainIDServer(t, "0x2a")

	for name, input := range map[string]string{"bare key": keyHex, "0x-prefixed key": "0x" + keyHex} {
		t.Run(name, func(t *testing.T) {
			client, opts, err := DialKeyedTransactor(t.Context(), srv.URL, input)
			require.NoError(t, err)
			defer client.Close()
			require.Equal(t, crypto.PubkeyToAddress(key.PublicKey), opts.From)
			require.NotNil(t, opts.Signer)
		})
	}
}

func TestDialKeyedTransactorInvalidKey(t *testing.T) {
	srv, requests := newChainIDServer(t, "0x2a")

	_, _, err := DialKeyedTransactor(t.Context(), srv.URL, "not-a-key")
	require.ErrorContains(t, err, "invalid private key")
	require.Zero(t, requests.Load(), "a bad key must fail before any request is made")
}

// An API key in the endpoint's path or query must not reach the error. A password in the
// userinfo would not show this, since net/url masks that one by itself.
func TestDialKeyedTransactorRedactsEndpoint(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	keyHex := hex.EncodeToString(crypto.FromECDSA(key))

	// Nothing listens once the server is closed, so the chain ID request fails.
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()

	_, _, err = DialKeyedTransactor(t.Context(), srv.URL+"/v2/path-secret?key=query-secret", keyHex)
	require.ErrorContains(t, err, "failed to get chain ID")
	require.NotContains(t, err.Error(), "path-secret")
	require.NotContains(t, err.Error(), "query-secret")
}

// An endpoint that accepts the connection but never answers must fail the call once the setup
// bound passes, even though the caller's context has no deadline of its own.
func TestDialKeyedTransactorBoundsSetup(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	keyHex := hex.EncodeToString(crypto.FromECDSA(key))

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// Hold the request open until the client gives up or the test ends.
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	// Registered after the server's own cleanup would be, so that it runs first and no handler
	// is left blocking the server's shutdown.
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	const setupTimeout = 100 * time.Millisecond
	start := time.Now()
	_, _, err = dialKeyedTransactor(context.Background(), srv.URL, keyHex, setupTimeout)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "failed to get chain ID")
	require.Less(t, time.Since(start), 10*setupTimeout)
}

// The bound applies to the setup calls only: the returned client keeps working after it passes.
func TestDialKeyedTransactorClientOutlivesSetupBound(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	keyHex := hex.EncodeToString(crypto.FromECDSA(key))
	srv, _ := newChainIDServer(t, "0x2a")

	const setupTimeout = 100 * time.Millisecond
	client, _, err := dialKeyedTransactor(context.Background(), srv.URL, keyHex, setupTimeout)
	require.NoError(t, err)
	defer client.Close()

	time.Sleep(2 * setupTimeout)
	chainID, err := client.ChainID(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(42), chainID.Int64())
}
