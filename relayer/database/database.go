// Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

//go:generate go run go.uber.org/mock/mockgen -source=$GOFILE -destination=./mocks/mock_database.go -package=mocks

package database

import (
	"fmt"

	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/libevm/common"
	"github.com/pkg/errors"
)

var (
	// ErrKeyNotFound is returned when no height is stored for a relayer ID.
	ErrKeyNotFound              = errors.New("key not found")
	ErrDatabaseMisconfiguration = errors.New("database misconfiguration")
)

// latestProcessedBlockKey is the key the latest processed block height is stored under, in each
// relayer ID's state.
const latestProcessedBlockKey = "latestProcessedBlock"

// RelayerDatabase stores the latest processed block height of each relayer ID.
// Implementations should be thread-safe.
type RelayerDatabase interface {
	// GetLatestProcessedBlockHeight returns the height stored for [relayerID], or
	// [ErrKeyNotFound] if there is none.
	GetLatestProcessedBlockHeight(relayerID common.Hash) (uint64, error)
	PutLatestProcessedBlockHeight(relayerID common.Hash, height uint64) error
	Close() error
}

func NewDatabase(logger logging.Logger, cfg *config.Config) (RelayerDatabase, error) {
	if cfg.RedisURL != "" {
		db, err := NewRedisDatabase(logger, cfg.RedisURL)
		if err != nil {
			return nil, fmt.Errorf("failed to create redis database: %w", err)
		}
		return db, nil
	} else {
		db, err := NewJSONFileStorage(logger, cfg.StorageLocation, GetConfigRelayerIDs(cfg))
		if err != nil {
			return nil, fmt.Errorf("failed to create json database: %w", err)
		}
		return db, nil
	}
}
