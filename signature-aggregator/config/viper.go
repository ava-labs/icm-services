// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package config

import (
	"fmt"

	commonConfig "github.com/ava-labs/icm-services/config"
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
	v.SetDefault(commonConfig.APIPortKey, defaultAPIPort)
	v.SetDefault(commonConfig.MetricsPortKey, defaultMetricsPort)
	v.SetDefault(
		commonConfig.SignatureCacheSizeKey,
		DefaultSignatureCacheSize,
	)
	v.SetDefault(
		MaxPChainLookbackKey,
		DefaultMaxPChainLookback,
	)
	v.SetDefault(
		commonConfig.ValidatorRefreshPeriodSecondsKey,
		DefaultValidatorRefreshPeriodSeconds,
	)
}

// BuildConfig constructs the signature aggregator config using Viper.
// The following precedence order is used. Each item takes precedence over the item below it:
//  1. Flags
//  2. Config file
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

	cert, err := commonConfig.GetTLSCertFromFile(v)
	if err != nil {
		return cfg, fmt.Errorf("failed to initialize TLS certificate: %w", err)
	}
	cfg.tlsCert = cert

	return cfg, nil
}
