// Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package config

import (
	"fmt"
	"os"
	"strings"

	commonConfig "github.com/ava-labs/icm-services/config"
	"github.com/ava-labs/icm-services/utils"
	"github.com/spf13/viper"
)

func NewConfig(v *viper.Viper) (Config, error) {
	cfg, err := BuildConfig(v)
	if err != nil {
		return cfg, err
	}
	if err = cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("failed to validate configuration: %w", err)
	}
	return cfg, nil
}

func setDefaultConfigValues(v *viper.Viper) {
	v.SetDefault(commonConfig.LogLevelKey, defaultLogLevel)
	v.SetDefault(StorageLocationKey, defaultStorageLocation)
	v.SetDefault(ProcessMissedBlocksKey, defaultProcessMissedBlocks)
	v.SetDefault(commonConfig.APIPortKey, defaultAPIPort)
	v.SetDefault(commonConfig.MetricsPortKey, defaultMetricsPort)
	v.SetDefault(DBWriteIntervalSecondsKey, defaultIntervalSeconds)
	v.SetDefault(
		commonConfig.SignatureCacheSizeKey,
		defaultSignatureCacheSize,
	)
	v.SetDefault(InitialConnectionTimeoutSecondsKey, defaultInitialConnectionTimeoutSeconds)
	v.SetDefault(MaxConcurrentMessagesKey, defaultMaxConcurrentMessages)
	v.SetDefault(commonConfig.ValidatorRefreshPeriodSecondsKey, defaultValidatorRefreshPeriodSeconds)
}

// BuildConfig constructs the relayer config using Viper.
// The following precedence order is used. Each item takes precedence over the item below it:
//  1. Flags
//  2. Environment variables
//  3. Config file
//
// Returns the Config
func BuildConfig(v *viper.Viper) (Config, error) {
	// Set default values
	setDefaultConfigValues(v)

	// Build the config from Viper
	var cfg Config

	if err := v.UnmarshalExact(&cfg); err != nil {
		return cfg, fmt.Errorf("failed to unmarshal viper config: %w", err)
	}

	// Collect global private keys that will be available for all destination blockchains
	accountPrivateKeys := v.GetStringSlice(AccountPrivateKeysKey)
	accountPrivateKey := v.GetString(AccountPrivateKeyKey)
	if accountPrivateKey != "" {
		accountPrivateKeys = append(accountPrivateKeys, accountPrivateKey)
	}

	// Fetch destination chain private keys from the environment variables
	for i, subnet := range cfg.DestinationBlockchains {
		privateKeys := make([]string, len(accountPrivateKeys))
		copy(privateKeys, accountPrivateKeys)
		if privateKeyFromEnv := os.Getenv(fmt.Sprintf(
			"%s_%s",
			accountPrivateKeyEnvVarName,
			subnet.BlockchainID,
		)); privateKeyFromEnv != "" {
			privateKeys = append(privateKeys, privateKeyFromEnv)
		}
		if privateKeysFromEnv := os.Getenv(fmt.Sprintf(
			"%s_%s",
			accountPrivateKeyListEnvVarName,
			subnet.BlockchainID,
		)); privateKeysFromEnv != "" {
			privateKeys = append(privateKeys, strings.Split(privateKeysFromEnv, " ")...)
		}

		for i, privateKey := range privateKeys {
			privateKeys[i] = utils.SanitizeHexString(privateKey)
		}

		// Append keys provided via flag or environment variable to the config
		cfg.DestinationBlockchains[i].AccountPrivateKeys = append(
			cfg.DestinationBlockchains[i].AccountPrivateKeys,
			privateKeys...,
		)
	}

	cert, err := commonConfig.GetTLSCertFromFile(v)
	if err != nil {
		return cfg, fmt.Errorf("failed to initialize TLS certificate: %w", err)
	}
	cfg.tlsCert = cert

	return cfg, nil
}
