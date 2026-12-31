// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package validatorupdater

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/libevm/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newMerkleDestination(t *testing.T, privateKey string) *config.ExternalEVMDestination {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		// The handler runs on its own goroutine, where require must not be used.
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x2a"}))
	}))
	t.Cleanup(srv.Close)
	return &config.ExternalEVMDestination{
		RPCEndpoint:     srv.URL,
		PrivateKey:      privateKey,
		ContractAddress: "0x0000000000000000000000000000000000000001",
		BlockchainID:    ids.GenerateTestID().String(),
		SubnetID:        ids.GenerateTestID().String(),
	}
}

// A "0x"-prefixed private key passes config validation, so the Merkle updater must accept it.
func TestNewMerkleSetUpdaterForDestinationAcceptsPrefixedKey(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	keyHex := hex.EncodeToString(crypto.FromECDSA(key))

	for name, input := range map[string]string{"bare": keyHex, "0x-prefixed": "0x" + keyHex} {
		t.Run(name, func(t *testing.T) {
			updater, err := NewMerkleSetUpdaterForDestination(
				t.Context(), logging.NoLog{}, MerkleSetUpdaterDeps{NetworkID: 5}, newMerkleDestination(t, input),
			)
			require.NoError(t, err)
			require.Equal(t, crypto.PubkeyToAddress(key.PublicKey), updater.txOpts.From)
			require.Equal(t, uint32(5), updater.networkID)
		})
	}
}

func TestNewMerkleSetUpdaterForDestinationInvalidConfig(t *testing.T) {
	dest := newMerkleDestination(t, "not-a-key")
	_, err := NewMerkleSetUpdaterForDestination(t.Context(), logging.NoLog{}, MerkleSetUpdaterDeps{}, dest)
	require.ErrorContains(t, err, "invalid private key")

	dest.BlockchainID = "bogus"
	_, err = NewMerkleSetUpdaterForDestination(t.Context(), logging.NoLog{}, MerkleSetUpdaterDeps{}, dest)
	require.ErrorContains(t, err, "invalid blockchain ID")
}
