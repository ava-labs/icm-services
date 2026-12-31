// Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package database

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/libevm/common"
	"github.com/pkg/errors"
	"go.uber.org/zap"
)

var _ RelayerDatabase = &JSONFileStorage{}

type chainState map[string]string

// JSONFileStorage implements RelayerDatabase
type JSONFileStorage struct {
	// the directory where the json files are stored
	dir string

	// Each network has its own mutex
	// The RelayerIDs used to index the JSONFileStorage are created at initialization
	// and are not modified afterwards, so we don't need to lock the map itself.
	mutexes      map[common.Hash]*sync.RWMutex
	logger       logging.Logger
	currentState map[common.Hash]chainState
}

// NewJSONFileStorage creates a new JSONFileStorage instance
func NewJSONFileStorage(logger logging.Logger, dir string, relayerIDs []RelayerID) (*JSONFileStorage, error) {
	storage := &JSONFileStorage{
		dir:          filepath.Clean(dir),
		mutexes:      make(map[common.Hash]*sync.RWMutex),
		logger:       logger,
		currentState: make(map[common.Hash]chainState),
	}

	for _, relayerID := range relayerIDs {
		key := relayerID.ID
		storage.currentState[key] = make(chainState)
		storage.mutexes[key] = &sync.RWMutex{}
	}

	_, err := os.Stat(dir)
	if err == nil {
		// Directory already exists.
		// Read the existing storage.
		for _, relayerID := range relayerIDs {
			key := relayerID.ID
			currentState, fileExists, err := storage.getCurrentState(key)
			if err != nil {
				return nil, err
			}
			if fileExists {
				storage.currentState[key] = currentState
			}
		}

		return storage, nil
	}

	// 0755: The owner can read, write, execute.
	// Everyone else can read and execute but not modify the file.
	err = os.MkdirAll(dir, 0755)
	if err != nil {
		storage.logger.Error("failed to create directory",
			zap.String("dir", dir),
			zap.Error(err))
		return nil, err
	}

	return storage, nil
}

// GetLatestProcessedBlockHeight reads the latest chain state from the JSON database, and
// retrieves the height from it.
func (s *JSONFileStorage) GetLatestProcessedBlockHeight(relayerID common.Hash) (uint64, error) {
	mutex, ok := s.mutexes[relayerID]
	if !ok {
		return 0, errors.Wrap(
			ErrDatabaseMisconfiguration,
			fmt.Sprintf("database not configured for key %s", relayerID.String()),
		)
	}

	mutex.RLock()
	defer mutex.RUnlock()
	currentState, _, err := s.getCurrentState(relayerID)
	if err != nil {
		return 0, err
	}
	// A relayer ID without a file has no state at all, so it has no height either.
	val, ok := currentState[latestProcessedBlockKey]
	if !ok {
		return 0, ErrKeyNotFound
	}
	return strconv.ParseUint(val, 10, 64)
}

// Helper to get the current state of a relayerID. Not thread-safe.
func (s *JSONFileStorage) getCurrentState(relayerID common.Hash) (chainState, bool, error) {
	currentState := make(chainState)
	fileExists, err := s.read(relayerID, &currentState)
	if err != nil {
		s.logger.Error(
			"failed to read file",
			zap.Stringer("relayerID", relayerID),
			zap.Error(err),
		)
		return nil, false, err
	}
	return currentState, fileExists, nil
}

// PutLatestProcessedBlockHeight writes the height into the JSON database, overwriting the stored
// one if it exists. If the file corresponding to {relayerID} does not exist, then it will be created
func (s *JSONFileStorage) PutLatestProcessedBlockHeight(relayerID common.Hash, height uint64) error {
	s.logger.Debug(
		"db put",
		zap.Stringer("relayerID", relayerID),
		zap.Uint64("latestProcessedBlockHeight", height),
	)
	mutex, ok := s.mutexes[relayerID]
	if !ok {
		return errors.Wrap(
			ErrDatabaseMisconfiguration,
			fmt.Sprintf("database not configured for key %s", relayerID.String()),
		)
	}

	mutex.Lock()
	defer mutex.Unlock()

	// Update the in-memory state and write to disk
	s.currentState[relayerID][latestProcessedBlockKey] = strconv.FormatUint(height, 10)
	return s.write(relayerID, s.currentState[relayerID])
}

func (s *JSONFileStorage) getFileName(relayerID common.Hash) string {
	return filepath.Join(s.dir, relayerID.String()+".json")
}

// Write the value to the file. The caller is responsible for ensuring proper synchronization
func (s *JSONFileStorage) write(relayerID common.Hash, v interface{}) error {
	fnlPath := s.getFileName(relayerID)
	tmpPath := fnlPath + ".tmp"

	b, err := json.MarshalIndent(v, "", "\t")
	if err != nil {
		return err
	}

	// Write marshaled data to the temp file.
	// If the write fails, the original file is not affected.
	// Set file permissions to 0644 so only the owner can read and write.
	// Everyone else can only read. No one can execute the file.
	if err := os.WriteFile(tmpPath, b, 0644); err != nil {
		return errors.Wrap(err, "failed to write file")
	}

	// Move final file into place
	if err := os.Rename(tmpPath, fnlPath); err != nil {
		return errors.Wrap(err, "failed to rename file")
	}

	return nil
}

// Read from disk and unmarshal into v
// Returns a bool indicating whether the file exists, and an error.
// If an error is returned, the bool should be ignored.
// The caller is responsible for ensuring proper synchronization
func (s *JSONFileStorage) read(relayerID common.Hash, v interface{}) (bool, error) {
	path := s.getFileName(relayerID)

	// If the file does not exist, return false, but do not return an error as this
	// is an expected case
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		s.logger.Debug(
			"file does not exist",
			zap.String("path", path),
			zap.Error(err),
		)
		return false, nil
	}

	b, err := os.ReadFile(path)
	if err != nil {
		return false, errors.Wrap(err, "failed to read file")
	}

	// Unmarshal data
	if err = json.Unmarshal(b, &v); err != nil {
		return false, errors.Wrap(err, "failed to unmarshal json file")
	}

	// Return true to indicate that the file exists and we read from it successfully
	return true, nil
}

func (s *JSONFileStorage) Close() error {
	return nil
}
