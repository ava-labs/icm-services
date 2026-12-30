package utils

import (
	"context"
	"crypto/ecdsa"
	"fmt"

	"github.com/ava-labs/avalanchego/graft/subnet-evm/precompile/contracts/warp"
	"github.com/ava-labs/avalanchego/vms/evm/predicate"
	testinfo "github.com/ava-labs/icm-services/icm-contracts/tests/test-info"
	"github.com/ava-labs/icm-services/log"
	"github.com/ava-labs/libevm/accounts/abi/bind"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/core/types"
	. "github.com/onsi/gomega"
	"go.uber.org/zap"
)

// NewTransactOpts returns transaction options that sign with [key] for [chain].
func NewTransactOpts(chain testinfo.EVMTestInfo, key *ecdsa.PrivateKey) *bind.TransactOpts {
	opts, err := bind.NewKeyedTransactorWithChainID(key, chain.EVMChainID)
	ExpectWithOffset(1, err).Should(BeNil())
	return opts
}

// Transact sends the transaction that [send] submits with options signing for [key], waits for
// it to be mined on [chain], and fails the test unless it succeeded. [send] is normally a single
// call to a contract binding method. It may set fields such as Value on the options first.
func Transact(
	ctx context.Context,
	chain testinfo.EVMTestInfo,
	key *ecdsa.PrivateKey,
	send func(opts *bind.TransactOpts) (*types.Transaction, error),
) *types.Receipt {
	tx, err := send(NewTransactOpts(chain, key))
	ExpectWithOffset(1, err).Should(BeNil())
	return WaitForTransactionSuccess(ctx, chain.EthClient, tx.Hash())
}

// Deploy deploys a contract with options signing for [key], waits for the deployment to be mined
// on [chain], and fails the test unless it succeeded. [deploy] is a generated binding's Deploy
// function, or a closure around one that supplies its constructor arguments.
func Deploy[C any](
	ctx context.Context,
	chain testinfo.EVMTestInfo,
	key *ecdsa.PrivateKey,
	deploy func(opts *bind.TransactOpts, backend bind.ContractBackend) (common.Address, *types.Transaction, *C, error),
) (common.Address, *C) {
	address, tx, contract, err := deploy(NewTransactOpts(chain, key), chain.EthClient)
	ExpectWithOffset(1, err).Should(BeNil())
	WaitForTransactionSuccess(ctx, chain.EthClient, tx.Hash())
	log.Info("Deployed contract",
		zap.String("contract", fmt.Sprintf("%T", contract)),
		zap.Stringer("address", address),
		zap.Stringer("txHash", tx.Hash()),
	)
	return address, contract
}

// MustContainEvent returns the first log in [receipt] that [parse] accepts, and fails the test if
// there is none.
func MustContainEvent[E any](receipt *types.Receipt, parse func(log types.Log) (E, error)) E {
	event, err := GetEventFromLogs(receipt.Logs, parse)
	ExpectWithOffset(1, err).Should(BeNil())
	return event
}

// CreatePredicateTransaction returns a transaction signed by [senderKey] that calls [contract]
// with [callData], and carries [signedMessageBytes] in its access list as a Warp predicate for
// the contract to read.
func CreatePredicateTransaction(
	ctx context.Context,
	chain testinfo.EVMTestInfo,
	senderKey *ecdsa.PrivateKey,
	contract common.Address,
	gasLimit uint64,
	callData []byte,
	signedMessageBytes []byte,
) *types.Transaction {
	gasFeeCap, gasTipCap, nonce := CalculateTxParams(ctx, chain.EthClient, PrivateKeyToAddress(senderKey))

	tx := types.NewTx(&types.DynamicFeeTx{
		ChainID:   chain.EVMChainID,
		Nonce:     nonce,
		To:        &contract,
		Gas:       gasLimit,
		GasFeeCap: gasFeeCap,
		GasTipCap: gasTipCap,
		Value:     common.Big0,
		Data:      callData,
		AccessList: types.AccessList{
			{
				Address:     warp.ContractAddress,
				StorageKeys: predicate.New(signedMessageBytes),
			},
		},
	})

	return SignTransaction(tx, senderKey, chain.EVMChainID)
}
