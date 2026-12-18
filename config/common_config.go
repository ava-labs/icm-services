// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package config

import (
	"crypto/tls"
	"fmt"
	"os"

	"github.com/ava-labs/avalanchego/staking"
	"github.com/spf13/viper"
)

// Top-level configuration keys that the services share
const (
	LogLevelKey                      = "log-level"
	APIPortKey                       = "api-port"
	MetricsPortKey                   = "metrics-port"
	SignatureCacheSizeKey            = "signature-cache-size"
	ValidatorRefreshPeriodSecondsKey = "validator-refresh-period-seconds"
	TLSCertPathKey                   = "tls-cert-path"
	TLSKeyPathKey                    = "tls-key-path"
)

// GetTLSCertFromFile returns the TLS certificate at the key and cert paths set in [v], creating
// the pair if neither file exists yet. It returns nil if neither path is set.
func GetTLSCertFromFile(v *viper.Viper) (*tls.Certificate, error) {
	keyPathSet, certPathSet := v.IsSet(TLSKeyPathKey), v.IsSet(TLSCertPathKey)
	if !keyPathSet && !certPathSet {
		return nil, nil
	}
	if !keyPathSet || !certPathSet {
		return nil, fmt.Errorf("TLS key or cert path not set")
	}
	// Parse the staking key/cert paths and expand environment variables
	keyPath := getExpandedPath(v, TLSKeyPathKey)
	certPath := getExpandedPath(v, TLSCertPathKey)

	var keyMissing, certMissing bool

	if _, err := os.Stat(keyPath); os.IsNotExist(err) {
		keyMissing = true
	}
	if _, err := os.Stat(certPath); os.IsNotExist(err) {
		certMissing = true
	}
	if keyMissing != certMissing {
		// If only one of the key/cert pair is missing return an error
		return nil, fmt.Errorf("TLS key or cert file is missing from configured path.")
	} else if keyMissing && certMissing {
		// Create the key/cert pair if [TLSKeyPath] and [TLSCertPath] are set but the files are missing
		if err := staking.InitNodeStakingKeyPair(keyPath, certPath); err != nil {
			return nil, fmt.Errorf("couldn't generate TLS key/cert: %w", err)
		}
	}

	// Load and parse the staking key/cert
	cert, err := staking.LoadTLSCertFromFiles(keyPath, certPath)
	if err != nil {
		return nil, fmt.Errorf("couldn't read staking certificate: %w", err)
	}
	return cert, nil
}

// getExpandedPath gets the string in viper corresponding to [key] and expands
// any variables using the OS env.
func getExpandedPath(v *viper.Viper, key string) string {
	return os.Expand(
		v.GetString(key),
		func(strVar string) string {
			return os.Getenv(strVar)
		},
	)
}
