// Copyright (C) 2025, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package evm

import (
	"os"
	"testing"

	subnetevm "github.com/ava-labs/avalanchego/graft/subnet-evm/plugin/evm"
)

func TestMain(m *testing.M) {
	// The relayer registers the libevm extras at startup. A chain config cannot be decoded, nor
	// its genesis precompiles read, without them.
	subnetevm.RegisterAllLibEVMExtras()
	os.Exit(m.Run())
}
