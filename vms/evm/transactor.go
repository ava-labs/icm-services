// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package evm

import (
	"context"
	"fmt"
	"time"

	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/icm-services/utils"
	"github.com/ava-labs/libevm/accounts/abi/bind"
	"github.com/ava-labs/libevm/crypto"
	"github.com/ava-labs/libevm/ethclient"
)

// DialKeyedTransactor connects to the EVM at [rpcEndpoint] and returns the client together with
// transaction options that sign with [privateKeyHex] for the chain ID the endpoint reports. The
// key may carry a "0x" prefix. Credentials in [rpcEndpoint] are redacted from returned errors.
//
// Connecting and reading the chain ID are bounded by [utils.DefaultRPCTimeout], so an endpoint
// that accepts the connection but never answers fails the call instead of blocking it for as
// long as [ctx] lives. The returned client is not bound by that timeout.
func DialKeyedTransactor(
	ctx context.Context,
	rpcEndpoint string,
	privateKeyHex string,
) (*ethclient.Client, *bind.TransactOpts, error) {
	return dialKeyedTransactor(ctx, rpcEndpoint, privateKeyHex, utils.DefaultRPCTimeout)
}

// dialKeyedTransactor is [DialKeyedTransactor] with the bound on its setup calls as a parameter.
func dialKeyedTransactor(
	ctx context.Context,
	rpcEndpoint string,
	privateKeyHex string,
	setupTimeout time.Duration,
) (*ethclient.Client, *bind.TransactOpts, error) {
	// Validate the key before dialing, so a bad key fails without a network round trip.
	privateKey, err := crypto.HexToECDSA(utils.SanitizeHexString(privateKeyHex))
	if err != nil {
		return nil, nil, fmt.Errorf("invalid private key: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()
	ethClient, err := ethclient.DialContext(ctx, rpcEndpoint)
	if err != nil {
		return nil, nil, fmt.Errorf(
			"failed to connect to EVM at %s: %w",
			config.RedactURLCredentials(rpcEndpoint), config.RedactURLError(err),
		)
	}
	chainID, err := ethClient.ChainID(ctx)
	if err != nil {
		ethClient.Close()
		return nil, nil, fmt.Errorf("failed to get chain ID: %w", config.RedactURLError(err))
	}
	txOpts, err := bind.NewKeyedTransactorWithChainID(privateKey, chainID)
	if err != nil {
		ethClient.Close()
		return nil, nil, fmt.Errorf("failed to create transactor: %w", err)
	}
	return ethClient, txOpts, nil
}
