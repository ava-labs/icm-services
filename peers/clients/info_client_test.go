// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package clients

import (
	"testing"

	"github.com/ava-labs/icm-services/config"
	"github.com/stretchr/testify/require"
)

// infoAPIResponse is a generic valid JSON-RPC response that works for most Info API methods.
const infoAPIResponse = `{"jsonrpc":"2.0","id":1,"result":"test-result"}`

func newForwardingInfoAPI(t *testing.T, apiConfig *config.APIConfig) any {
	client, err := NewInfoAPI(apiConfig)
	require.NoError(t, err)
	return client
}

// TestInfoAPI_AllMethodsForwardQueryParams uses reflection to verify that ALL methods
// on InfoAPI correctly forward query parameters
func TestInfoAPI_AllMethodsForwardQueryParams(t *testing.T) {
	requireAllMethodsForward(t, newForwardingInfoAPI, infoAPIResponse, forwardedQueryParams, nil)
}

// TestInfoAPI_AllMethodsForwardHTTPHeaders uses reflection to verify that ALL methods
// on InfoAPI correctly forward HTTP headers
func TestInfoAPI_AllMethodsForwardHTTPHeaders(t *testing.T) {
	requireAllMethodsForward(t, newForwardingInfoAPI, infoAPIResponse, nil, forwardedHTTPHeaders)
}
