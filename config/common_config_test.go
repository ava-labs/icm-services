// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package config

import (
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestGetTLSCertFromFile(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "staker.key")
	certPath := filepath.Join(dir, "staker.crt")

	t.Run("no certificate when neither path is set", func(t *testing.T) {
		cert, err := GetTLSCertFromFile(viper.New())
		require.NoError(t, err)
		require.Nil(t, cert)
	})

	t.Run("fails when only one path is set", func(t *testing.T) {
		for key, path := range map[string]string{TLSKeyPathKey: keyPath, TLSCertPathKey: certPath} {
			v := viper.New()
			v.Set(key, path)
			_, err := GetTLSCertFromFile(v)
			require.Error(t, err, key)
		}
	})

	t.Run("creates the pair if the files are missing, then loads the same pair", func(t *testing.T) {
		v := viper.New()
		v.Set(TLSKeyPathKey, keyPath)
		v.Set(TLSCertPathKey, certPath)

		created, err := GetTLSCertFromFile(v)
		require.NoError(t, err)
		require.NotNil(t, created)
		require.FileExists(t, keyPath)
		require.FileExists(t, certPath)

		loaded, err := GetTLSCertFromFile(v)
		require.NoError(t, err)
		require.Equal(t, created.Certificate, loaded.Certificate)
	})
}
