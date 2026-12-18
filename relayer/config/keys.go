// Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package config

// Top-level configuration keys specific to the relayer. The command line keys and the
// configuration keys it shares with the signature aggregator are in the common config package.
const (
	AccountPrivateKeyKey               = "account-private-key"
	AccountPrivateKeysKey              = "account-private-keys-list"
	StorageLocationKey                 = "storage-location"
	ProcessMissedBlocksKey             = "process-missed-blocks"
	DBWriteIntervalSecondsKey          = "db-write-interval-seconds"
	InitialConnectionTimeoutSecondsKey = "initial-connection-timeout-seconds"
	MaxConcurrentMessagesKey           = "max-concurrent-messages"
)
