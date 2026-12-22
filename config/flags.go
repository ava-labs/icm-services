// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

const (
	// Command line option keys
	ConfigFileKey = "config-file"
	VersionKey    = "version"
	HelpKey       = "help"

	// Environment variable keys
	ConfigFileEnvKey = "CONFIG_FILE"
)

// BuildViperFromArgs parses [args], the command line arguments of the service called [name], and
// builds the viper instance from the config file they name. If the version or the help flag is
// set, it prints [version] or [usageText] and exits the process.
func BuildViperFromArgs(name, version, usageText string, args []string) (*viper.Viper, error) {
	fs := buildFlagSet(name)
	if err := fs.Parse(args); err != nil {
		fmt.Printf("%s\n", usageText)
		return nil, fmt.Errorf("couldn't parse flags: %w", err)
	}

	// If the version flag is set, display the version then exit
	displayVersion, err := fs.GetBool(VersionKey)
	if err != nil {
		return nil, fmt.Errorf("error reading flag value: %s: %w", VersionKey, err)
	}
	if displayVersion {
		fmt.Printf("%s\n", version)
		os.Exit(0)
	}

	// If the help flag is set, output the usage text then exit
	help, err := fs.GetBool(HelpKey)
	if err != nil {
		return nil, fmt.Errorf("error reading flag value: %s: %w", HelpKey, err)
	}
	if help {
		fmt.Printf("%s\n", usageText)
		os.Exit(0)
	}

	v, err := buildViper(fs)
	if err != nil {
		return nil, fmt.Errorf("couldn't build viper: %w", err)
	}
	return v, nil
}

func buildFlagSet(name string) *pflag.FlagSet {
	fs := pflag.NewFlagSet(name, pflag.ContinueOnError)
	fs.String(ConfigFileKey, "", fmt.Sprintf("Specifies the %s config file", name))
	fs.BoolP(VersionKey, "", false, fmt.Sprintf("Display %s version", name))
	fs.BoolP(HelpKey, "", false, fmt.Sprintf("Display %s usage", name))
	return fs
}

// Build the viper instance. The config file must be provided via the command line flag or environment variable.
// All config keys may be provided via config file or environment variable.
func buildViper(fs *pflag.FlagSet) (*viper.Viper, error) {
	v := viper.New()
	v.AutomaticEnv()
	// Map flag names to env var names. Flags are capitalized, and hyphens are replaced with underscores.
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))

	var err error
	var filename = os.Getenv(ConfigFileEnvKey)
	if filename == "" {
		filename, err = fs.GetString(ConfigFileKey)
		if err != nil {
			return nil, fmt.Errorf("config file not set via flag or environment variable: %w", err)
		}
	}

	v.SetConfigFile(filename)
	v.SetConfigType("json")
	if err := v.ReadInConfig(); err != nil {
		return nil, err
	}

	return v, nil
}
