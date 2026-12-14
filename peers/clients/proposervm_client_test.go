// Copyright (C) 2025, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package clients

import (
	"testing"

	"github.com/ava-labs/icm-services/config"
)

// proposerVMAPIResponse is a generic valid JSON-RPC response for the ProposerVM API methods.
const proposerVMAPIResponse = `{"jsonrpc":"2.0","id":1,"result":{"Number":1,"PChainHeight":100,"StartTime":1234567890}}`

func newForwardingProposerVMAPI(_ *testing.T, apiConfig *config.APIConfig) any {
	return NewProposerVMAPI(apiConfig.BaseURL, "test-chain", apiConfig)
}

// TestProposerVMAPI_AllMethodsForwardQueryParams uses reflection to verify that ALL methods
// on ProposerVMAPI correctly forward query parameters
func TestProposerVMAPI_AllMethodsForwardQueryParams(t *testing.T) {
	requireAllMethodsForward(t, newForwardingProposerVMAPI, proposerVMAPIResponse, forwardedQueryParams, nil)
}

// TestProposerVMAPI_AllMethodsForwardHTTPHeaders uses reflection to verify that ALL methods
// on ProposerVMAPI correctly forward HTTP headers
func TestProposerVMAPI_AllMethodsForwardHTTPHeaders(t *testing.T) {
	requireAllMethodsForward(t, newForwardingProposerVMAPI, proposerVMAPIResponse, nil, forwardedHTTPHeaders)
}
