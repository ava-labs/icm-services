package utils

import (
	"context"
	"crypto/ecdsa"
	"math/big"

	exampleerc20 "github.com/ava-labs/icm-services/abi-bindings/go/mocks/ExampleERC20"
	testinfo "github.com/ava-labs/icm-services/icm-contracts/tests/test-info"
	"github.com/ava-labs/icm-services/log"
	"github.com/ava-labs/libevm/accounts/abi/bind"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/core/types"
	"github.com/ava-labs/libevm/crypto"
	. "github.com/onsi/gomega"
	"go.uber.org/zap"
)

var (
	ExpectedExampleERC20DeployerBalance = new(big.Int).Mul(big.NewInt(1e18), big.NewInt(1e10))
)

func DeployExampleERC20(
	ctx context.Context,
	senderKey *ecdsa.PrivateKey,
	source testinfo.L1TestInfo,
) (common.Address, *exampleerc20.ExampleERC20) {
	// Deploy Mock ERC20 contract
	address, token := Deploy(ctx, source.EVMTestInfo, senderKey, exampleerc20.DeployExampleERC20)

	// Check that the deployer has the expected initial balance
	senderAddress := crypto.PubkeyToAddress(senderKey.PublicKey)
	balance, err := token.BalanceOf(&bind.CallOpts{}, senderAddress)
	Expect(err).Should(BeNil())
	Expect(balance).Should(Equal(ExpectedExampleERC20DeployerBalance))

	return address, token
}

func ERC20Approve(
	ctx context.Context,
	token *exampleerc20.ExampleERC20,
	spender common.Address,
	amount *big.Int,
	source testinfo.L1TestInfo,
	senderKey *ecdsa.PrivateKey,
) {
	receipt := Transact(ctx, source.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		return token.Approve(opts, spender, amount)
	})
	log.Info("Approved ERC20",
		zap.String("spender", spender.Hex()),
		zap.String("txHash", receipt.TxHash.Hex()),
	)
}
