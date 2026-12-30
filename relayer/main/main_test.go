// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	basecfg "github.com/ava-labs/icm-services/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The configured info API headers and query params must reach the info API.
func TestFetchNetworkIDSendsConfiguredHeadersAndQueryParams(t *testing.T) {
	var gotHeader, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-Api-Key")
		gotQuery = r.URL.Query().Get("token")
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		// The handler runs on its own goroutine, where require must not be used.
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": req.ID, "result": map[string]string{"networkID": "12345"},
		}))
	}))
	defer srv.Close()

	networkID, err := fetchNetworkID(t.Context(), &basecfg.APIConfig{
		BaseURL:     srv.URL,
		HTTPHeaders: map[string]string{"X-Api-Key": "secret"},
		QueryParams: map[string]string{"token": "abc"},
	})
	require.NoError(t, err)
	require.Equal(t, uint32(12345), networkID)
	require.Equal(t, "secret", gotHeader)
	require.Equal(t, "abc", gotQuery)
}

// The configured query params are part of the request URL, which a failed request reports in its
// error. They may hold an API key, and the error is logged, so they must not be in it.
func TestFetchNetworkIDRedactsQueryParams(t *testing.T) {
	// Nothing listens once the server is closed, so the request fails.
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()

	_, err := fetchNetworkID(t.Context(), &basecfg.APIConfig{
		BaseURL:     srv.URL,
		QueryParams: map[string]string{"token": "query-secret"},
	})
	require.Error(t, err)
	require.NotContains(t, err.Error(), "query-secret")
}
