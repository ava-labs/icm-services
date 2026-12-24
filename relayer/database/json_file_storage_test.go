// Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package database

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/avalanchego/utils/set"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func createRelayerIDs(blockchainIDs []ids.ID) []RelayerID {
	destinationsBlockchainIDs := set.NewSet[string](1) // just needs to be non-nil
	destinationsBlockchainIDs.Add(ids.GenerateTestID().String())

	var relayerIDs []RelayerID
	for _, blockchainID := range blockchainIDs {
		for allowedDestination := range destinationsBlockchainIDs {
			id, _ := ids.FromString(allowedDestination)
			relayerIDs = append(relayerIDs, NewRelayerID(
				testingProtocolAddress,
				blockchainID,
				id,
				AllAllowedAddress,
				AllAllowedAddress,
			),
			)
		}
	}
	return relayerIDs
}

// Test that the JSON database can write and read to a single chain concurrently.
func TestConcurrentWriteReadSingleChain(t *testing.T) {
	relayerIDs := createRelayerIDs(
		[]ids.ID{
			ids.GenerateTestID(),
		},
	)
	jsonStorage := setupJsonStorage(t, relayerIDs)

	// Test writing to the JSON database concurrently.
	wg := sync.WaitGroup{}
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			testWrite(jsonStorage, relayerIDs[0], uint64(i))
		}()
	}
	wg.Wait()

	// Write one final time to ensure that concurrent writes don't cause any issues.
	finalTargetValue := uint64(11)
	testWrite(jsonStorage, relayerIDs[0], finalTargetValue)

	latestProcessedBlock, err := jsonStorage.GetLatestProcessedBlockHeight(relayerIDs[0].ID)
	if err != nil {
		t.Fatalf("failed to retrieve from JSON storage. err: %v", err)
	}
	assert.Equal(
		t,
		finalTargetValue,
		latestProcessedBlock,
		"latest processed block height is not correct.",
	)
}

// Test that the JSON database can write and read from multiple chains concurrently.
// Writes to any given chain are not concurrent.
func TestConcurrentWriteReadMultipleChains(t *testing.T) {
	relayerIDs := createRelayerIDs(
		[]ids.ID{
			ids.GenerateTestID(),
			ids.GenerateTestID(),
			ids.GenerateTestID(),
		},
	)
	jsonStorage := setupJsonStorage(t, relayerIDs)

	// Test writing to the JSON database concurrently.
	wg := sync.WaitGroup{}
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			testWrite(jsonStorage, relayerIDs[i], uint64(i))
		}()
	}
	wg.Wait()

	// Write one final time to ensure that concurrent writes don't cause any issues.
	finalTargetValue := uint64(3)
	for _, relayerID := range relayerIDs {
		testWrite(jsonStorage, relayerID, finalTargetValue)
	}

	for i, relayerID := range relayerIDs {
		latestProcessedBlock, err := jsonStorage.GetLatestProcessedBlockHeight(relayerID.ID)
		if err != nil {
			t.Fatalf("failed to retrieve from JSON storage. networkID: %d err: %v", i, err)
		}
		assert.Equal(
			t,
			finalTargetValue,
			latestProcessedBlock,
			fmt.Sprintf("latest processed block height is not correct. networkID: %d", i),
		)
	}
}

func setupJsonStorage(t *testing.T, relayerIDs []RelayerID) *JSONFileStorage {
	storageDir := t.TempDir()

	jsonStorage, err := NewJSONFileStorage(logging.NoLog{}, storageDir, relayerIDs)
	if err != nil {
		t.Fatal(err)
	}
	return jsonStorage
}

func testWrite(storage *JSONFileStorage, relayerID RelayerID, height uint64) {
	err := storage.PutLatestProcessedBlockHeight(relayerID.ID, height)
	if err != nil {
		fmt.Printf("failed to put data: %v", err)
		return
	}
}

// A relayer ID that has no height yet reports ErrKeyNotFound, and one the storage was not
// configured with is a misconfiguration.
func TestGetLatestProcessedBlockHeightNotFound(t *testing.T) {
	relayerIDs := createRelayerIDs([]ids.ID{ids.GenerateTestID(), ids.GenerateTestID()})
	jsonStorage := setupJsonStorage(t, relayerIDs[:1])

	_, err := jsonStorage.GetLatestProcessedBlockHeight(relayerIDs[0].ID)
	require.ErrorIs(t, err, ErrKeyNotFound)

	_, err = jsonStorage.GetLatestProcessedBlockHeight(relayerIDs[1].ID)
	require.ErrorIs(t, err, ErrDatabaseMisconfiguration)
}

// The height is stored on disk as a decimal string under the "latestProcessedBlock" key, which
// is the layout existing relayer deployments have. A second instance over the same directory
// reads it back.
func TestLatestProcessedBlockHeightFileFormat(t *testing.T) {
	relayerIDs := createRelayerIDs([]ids.ID{ids.GenerateTestID()})
	relayerID := relayerIDs[0].ID
	storageDir := t.TempDir()
	jsonStorage, err := NewJSONFileStorage(logging.NoLog{}, storageDir, relayerIDs)
	require.NoError(t, err)

	require.NoError(t, jsonStorage.PutLatestProcessedBlockHeight(relayerID, 123))

	contents, err := os.ReadFile(filepath.Join(storageDir, relayerID.String()+".json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"latestProcessedBlock": "123"}`, string(contents))

	reopened, err := NewJSONFileStorage(logging.NoLog{}, storageDir, relayerIDs)
	require.NoError(t, err)
	height, err := reopened.GetLatestProcessedBlockHeight(relayerID)
	require.NoError(t, err)
	require.Equal(t, uint64(123), height)
}

// A stored value that is not a height is an error of its own, not a missing height. Callers
// start from another height when none is stored, which must not happen for a height that is
// stored but unreadable.
func TestGetLatestProcessedBlockHeightUnreadableValue(t *testing.T) {
	relayerIDs := createRelayerIDs([]ids.ID{ids.GenerateTestID()})
	relayerID := relayerIDs[0].ID
	storageDir := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(storageDir, relayerID.String()+".json"),
		[]byte(`{"latestProcessedBlock": "not-a-height"}`),
		0o644,
	))
	jsonStorage, err := NewJSONFileStorage(logging.NoLog{}, storageDir, relayerIDs)
	require.NoError(t, err)

	_, err = jsonStorage.GetLatestProcessedBlockHeight(relayerID)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrKeyNotFound)
}
