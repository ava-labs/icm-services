// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func writeConfigFile(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	return path
}

func TestBuildViperFromArgs(t *testing.T) {
	const (
		name      = "test-service"
		version   = "v0.0.0"
		usageText = "usage"
	)
	flagFile := writeConfigFile(t, `{"log-level": "debug", "api-port": 1234}`)
	envFile := writeConfigFile(t, `{"log-level": "warn"}`)

	t.Run("reads the config file named by the flag", func(t *testing.T) {
		v, err := BuildViperFromArgs(name, version, usageText, []string{"--" + ConfigFileKey, flagFile})
		require.NoError(t, err)
		require.Equal(t, "debug", v.GetString(LogLevelKey))
		require.Equal(t, 1234, v.GetInt(APIPortKey))
	})

	t.Run("the environment variable takes precedence over the flag", func(t *testing.T) {
		t.Setenv(ConfigFileEnvKey, envFile)
		v, err := BuildViperFromArgs(name, version, usageText, []string{"--" + ConfigFileKey, flagFile})
		require.NoError(t, err)
		require.Equal(t, "warn", v.GetString(LogLevelKey))
	})

	t.Run("an environment variable overrides a key of the config file", func(t *testing.T) {
		t.Setenv("LOG_LEVEL", "error")
		v, err := BuildViperFromArgs(name, version, usageText, []string{"--" + ConfigFileKey, flagFile})
		require.NoError(t, err)
		require.Equal(t, "error", v.GetString(LogLevelKey))
	})

	t.Run("fails if the config file does not exist", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing.json")
		_, err := BuildViperFromArgs(name, version, usageText, []string{"--" + ConfigFileKey, missing})
		require.ErrorContains(t, err, "couldn't build viper")
	})

	t.Run("fails if no config file is named", func(t *testing.T) {
		_, err := BuildViperFromArgs(name, version, usageText, nil)
		require.ErrorContains(t, err, "couldn't build viper")
	})

	t.Run("fails on an unknown flag", func(t *testing.T) {
		_, err := BuildViperFromArgs(name, version, usageText, []string{"--not-a-flag"})
		require.ErrorContains(t, err, "couldn't parse flags")
	})
}
