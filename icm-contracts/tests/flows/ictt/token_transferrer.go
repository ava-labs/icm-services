package ictt

import (
	"context"
	"crypto/ecdsa"
	"math/big"

	erc20tokenhome "github.com/ava-labs/icm-services/abi-bindings/go/ictt/TokenHome/ERC20TokenHome"
	nativetokenhome "github.com/ava-labs/icm-services/abi-bindings/go/ictt/TokenHome/NativeTokenHome"
	tokenhome "github.com/ava-labs/icm-services/abi-bindings/go/ictt/TokenHome/TokenHome"
	erc20tokenremote "github.com/ava-labs/icm-services/abi-bindings/go/ictt/TokenRemote/ERC20TokenRemote"
	nativetokenremote "github.com/ava-labs/icm-services/abi-bindings/go/ictt/TokenRemote/NativeTokenRemote"
	wrappednativetoken "github.com/ava-labs/icm-services/abi-bindings/go/ictt/WrappedNativeToken"
	exampleerc20 "github.com/ava-labs/icm-services/abi-bindings/go/ictt/mocks/ExampleERC20Decimals"
	testinfo "github.com/ava-labs/icm-services/icm-contracts/tests/test-info"
	"github.com/ava-labs/icm-services/icm-contracts/tests/utils"
	"github.com/ava-labs/libevm/accounts/abi/bind"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/core/types"
	"github.com/ava-labs/libevm/crypto"
	. "github.com/onsi/gomega"
)

// TokenKind says whether a token home or a token remote holds an ERC20 token or the native token
// of its chain.
type TokenKind int

const (
	ERC20Token TokenKind = iota
	NativeToken
)

// The parameters of the token transferrers that the flows deploy.
var (
	decimalsShift           = uint8(1)
	tokenMultiplier         = utils.GetTokenMultiplier(decimalsShift)
	initialReserveImbalance = new(big.Int).Mul(big.NewInt(1e18), big.NewInt(1e6))

	// These two should be changed together
	multiplyOnRemote       = true
	erc20TokenHomeDecimals = utils.NativeTokenDecimals - decimalsShift

	burnedFeesReportingRewardPercentage = big.NewInt(1)
)

// sendTokensInput is the input of a token transfer. The binding of each token home and token
// remote declares an identical struct of its own, which this one converts to.
type sendTokensInput = tokenhome.SendTokensInput

// tokenTransferrer is a token home or a token remote deployed for a test. Its methods do what
// depends on the kind of token the contract holds, so that one flow covers every pairing of an
// ERC20 or native home with an ERC20 or native remote.
type tokenTransferrer interface {
	// l1 returns the chain that the transferrer is deployed on.
	l1() testinfo.L1TestInfo
	address() common.Address
	// feeTokenAddress returns the ERC20 token that send takes its primary fee in.
	feeTokenAddress() common.Address
	// requiredGas returns the gas limit to require for delivering a transfer to the transferrer.
	requiredGas() *big.Int
	// send transfers [amount] of the tokens of [senderKey] as [input] describes, and pays
	// input.PrimaryFee on top of that. It returns the receipt of the transaction and the amount
	// sent, in the denomination of the remote's token.
	send(
		ctx context.Context,
		input sendTokensInput,
		amount *big.Int,
		senderKey *ecdsa.PrivateKey,
	) (*types.Receipt, *big.Int)
	// balanceOf returns the balance that [account] has of the token that the transferrer pays out.
	balanceOf(ctx context.Context, account common.Address) *big.Int
	// checkWithdrawal checks that delivering the transfer in [receipt] paid [amount] out to
	// [recipient].
	checkWithdrawal(ctx context.Context, receipt *types.Receipt, recipient common.Address, amount *big.Int)
}

type tokenHome interface {
	tokenTransferrer
	// token returns the token that the home transfers: its ERC20 token, or the wrapped form of the
	// native token.
	token() erc20Metadata
	// addCollateral adds [amount] of the home's token as collateral for [remote].
	addCollateral(ctx context.Context, remote tokenRemote, amount *big.Int, senderKey *ecdsa.PrivateKey)
}

type tokenRemote interface {
	tokenTransferrer
	// homeAmount converts an amount of the remote's token to the denomination of the home's token.
	homeAmount(amount *big.Int) *big.Int
}

// erc20Metadata is the part of an ERC20 token binding that describes the token.
type erc20Metadata interface {
	Name(opts *bind.CallOpts) (string, error)
	Symbol(opts *bind.CallOpts) (string, error)
	Decimals(opts *bind.CallOpts) (uint8, error)
}

// deployedAt is where a token transferrer is deployed.
type deployedAt struct {
	chain testinfo.L1TestInfo
	addr  common.Address
}

func (d deployedAt) l1() testinfo.L1TestInfo { return d.chain }
func (d deployedAt) address() common.Address { return d.addr }

func (d deployedAt) nativeBalanceOf(ctx context.Context, account common.Address) *big.Int {
	balance, err := d.chain.EthClient.BalanceAt(ctx, account, nil)
	Expect(err).Should(BeNil())
	return balance
}

type erc20Home struct {
	deployedAt
	contract     *erc20tokenhome.ERC20TokenHome
	erc20Address common.Address
	erc20        *exampleerc20.ExampleERC20Decimals
}

func (h erc20Home) feeTokenAddress() common.Address { return h.erc20Address }
func (h erc20Home) requiredGas() *big.Int           { return utils.DefaultERC20RequiredGas }
func (h erc20Home) token() erc20Metadata            { return h.erc20 }

func (h erc20Home) send(
	ctx context.Context,
	input sendTokensInput,
	amount *big.Int,
	senderKey *ecdsa.PrivateKey,
) (*types.Receipt, *big.Int) {
	return utils.SendERC20TokenHome(
		ctx, h.chain, h.contract, h.addr, h.erc20, erc20tokenhome.SendTokensInput(input), amount, senderKey,
	)
}

func (h erc20Home) balanceOf(ctx context.Context, account common.Address) *big.Int {
	balance, err := h.erc20.BalanceOf(&bind.CallOpts{Context: ctx}, account)
	Expect(err).Should(BeNil())
	return balance
}

func (h erc20Home) checkWithdrawal(
	ctx context.Context,
	receipt *types.Receipt,
	recipient common.Address,
	amount *big.Int,
) {
	utils.CheckERC20TokenHomeWithdrawal(ctx, h.addr, h.erc20, receipt, recipient, amount)
}

func (h erc20Home) addCollateral(
	ctx context.Context,
	remote tokenRemote,
	amount *big.Int,
	senderKey *ecdsa.PrivateKey,
) {
	utils.AddCollateralToERC20TokenHome(
		ctx, h.chain, h.contract, h.addr, h.erc20, remote.l1().BlockchainID, remote.address(), amount, senderKey,
	)
}

type nativeHome struct {
	deployedAt
	contract     *nativetokenhome.NativeTokenHome
	wavaxAddress common.Address
	wavax        *wrappednativetoken.WrappedNativeToken
}

func (h nativeHome) feeTokenAddress() common.Address { return h.wavaxAddress }
func (h nativeHome) requiredGas() *big.Int           { return utils.DefaultNativeTokenRequiredGas }
func (h nativeHome) token() erc20Metadata            { return h.wavax }

func (h nativeHome) send(
	ctx context.Context,
	input sendTokensInput,
	amount *big.Int,
	senderKey *ecdsa.PrivateKey,
) (*types.Receipt, *big.Int) {
	return utils.SendNativeTokenHome(
		ctx, h.chain, h.contract, h.addr, h.wavax, nativetokenhome.SendTokensInput(input), amount, senderKey,
	)
}

func (h nativeHome) balanceOf(ctx context.Context, account common.Address) *big.Int {
	return h.nativeBalanceOf(ctx, account)
}

func (h nativeHome) checkWithdrawal(
	ctx context.Context,
	receipt *types.Receipt,
	_ common.Address,
	amount *big.Int,
) {
	utils.CheckNativeTokenHomeWithdrawal(ctx, h.addr, h.wavax, receipt, amount)
}

func (h nativeHome) addCollateral(
	ctx context.Context,
	remote tokenRemote,
	amount *big.Int,
	senderKey *ecdsa.PrivateKey,
) {
	utils.AddCollateralToNativeTokenHome(
		ctx, h.chain, h.contract, h.addr, remote.l1().BlockchainID, remote.address(), amount, senderKey,
	)
}

type erc20Remote struct {
	deployedAt
	contract *erc20tokenremote.ERC20TokenRemote
}

func (r erc20Remote) feeTokenAddress() common.Address     { return r.addr }
func (r erc20Remote) requiredGas() *big.Int               { return utils.DefaultERC20RequiredGas }
func (r erc20Remote) homeAmount(amount *big.Int) *big.Int { return amount }

func (r erc20Remote) send(
	ctx context.Context,
	input sendTokensInput,
	amount *big.Int,
	senderKey *ecdsa.PrivateKey,
) (*types.Receipt, *big.Int) {
	return utils.SendERC20TokenRemote(
		ctx, r.chain, r.contract, r.addr, erc20tokenremote.SendTokensInput(input), amount, senderKey,
	)
}

func (r erc20Remote) balanceOf(ctx context.Context, account common.Address) *big.Int {
	balance, err := r.contract.BalanceOf(&bind.CallOpts{Context: ctx}, account)
	Expect(err).Should(BeNil())
	return balance
}

func (r erc20Remote) checkWithdrawal(
	ctx context.Context,
	receipt *types.Receipt,
	recipient common.Address,
	amount *big.Int,
) {
	utils.CheckERC20TokenRemoteWithdrawal(ctx, r.contract, receipt, recipient, amount)
}

type nativeRemote struct {
	deployedAt
	contract *nativetokenremote.NativeTokenRemote
	// multiplier is the factor between amounts of the home's token and of the remote's.
	multiplier *big.Int
}

// The remote is the wrapped form of its own native token, so it can take its fee in itself.
func (r nativeRemote) feeTokenAddress() common.Address { return r.addr }
func (r nativeRemote) requiredGas() *big.Int           { return utils.DefaultNativeTokenRequiredGas }

func (r nativeRemote) homeAmount(amount *big.Int) *big.Int {
	return utils.RemoveTokenScaling(r.multiplier, multiplyOnRemote, amount)
}

func (r nativeRemote) send(
	ctx context.Context,
	input sendTokensInput,
	amount *big.Int,
	senderKey *ecdsa.PrivateKey,
) (*types.Receipt, *big.Int) {
	return utils.SendNativeTokenRemote(
		ctx, r.chain, r.contract, r.addr, nativetokenremote.SendTokensInput(input), amount, senderKey,
	)
}

func (r nativeRemote) balanceOf(ctx context.Context, account common.Address) *big.Int {
	return r.nativeBalanceOf(ctx, account)
}

func (r nativeRemote) checkWithdrawal(
	_ context.Context,
	receipt *types.Receipt,
	recipient common.Address,
	amount *big.Int,
) {
	event := utils.MustContainEvent(receipt, r.contract.ParseTokensWithdrawn)
	Expect(event.Recipient).Should(Equal(recipient))
	utils.ExpectBigEqual(event.Amount, amount)
}

// deployTokenHome deploys a token home of [kind] on [l1], along with the token that it transfers.
func deployTokenHome(
	ctx context.Context,
	teleporter utils.TeleporterTestInfo,
	fundedKey *ecdsa.PrivateKey,
	l1 testinfo.L1TestInfo,
	kind TokenKind,
) tokenHome {
	fundedAddress := crypto.PubkeyToAddress(fundedKey.PublicKey)
	if kind == NativeToken {
		wavaxAddress, wavax := utils.DeployWrappedNativeToken(ctx, fundedKey, l1, "AVAX")
		address, contract := utils.DeployNativeTokenHome(ctx, teleporter, fundedKey, l1, fundedAddress, wavaxAddress)
		return nativeHome{deployedAt{l1, address}, contract, wavaxAddress, wavax}
	}

	erc20Address, erc20 := utils.DeployExampleERC20Decimals(ctx, fundedKey, l1, erc20TokenHomeDecimals)
	address, contract := utils.DeployERC20TokenHome(
		ctx, teleporter, fundedKey, l1, fundedAddress, erc20Address, erc20TokenHomeDecimals,
	)
	return erc20Home{deployedAt{l1, address}, contract, erc20Address, erc20}
}

// deployTokenRemote deploys a token remote of [kind] for [home] on [l1] and registers it with the
// home. It also adds the collateral that the home requires before it sends tokens to the remote,
// which is the case for a native remote.
func deployTokenRemote(
	ctx context.Context,
	teleporter utils.TeleporterTestInfo,
	fundedKey *ecdsa.PrivateKey,
	l1 testinfo.L1TestInfo,
	home tokenHome,
	kind TokenKind,
	aggregator *utils.SignatureAggregator,
) tokenRemote {
	fundedAddress := crypto.PubkeyToAddress(fundedKey.PublicKey)
	homeL1 := home.l1()
	homeDecimals, err := home.token().Decimals(&bind.CallOpts{Context: ctx})
	Expect(err).Should(BeNil())

	if kind == NativeToken {
		address, contract := utils.DeployNativeTokenRemote(
			ctx,
			teleporter,
			l1,
			"SUB",
			fundedAddress,
			homeL1.BlockchainID,
			home.address(),
			homeDecimals,
			initialReserveImbalance,
			burnedFeesReportingRewardPercentage,
		)

		// The token of an ERC20 home has decimalsShift fewer decimals than the remote's native
		// token. A native home has as many.
		multiplier := big.NewInt(1)
		if homeDecimals != utils.NativeTokenDecimals {
			multiplier = tokenMultiplier
		}
		remote := nativeRemote{deployedAt{l1, address}, contract, multiplier}

		collateralAmount := utils.RegisterTokenRemoteOnHome(
			ctx,
			teleporter,
			homeL1,
			home.address(),
			l1,
			address,
			initialReserveImbalance,
			multiplier,
			multiplyOnRemote,
			fundedKey,
			aggregator,
		)
		home.addCollateral(ctx, remote, collateralAmount, fundedKey)
		return remote
	}

	// The token on the remote has the same name, symbol and decimals as the home's.
	name, err := home.token().Name(&bind.CallOpts{Context: ctx})
	Expect(err).Should(BeNil())
	symbol, err := home.token().Symbol(&bind.CallOpts{Context: ctx})
	Expect(err).Should(BeNil())

	address, contract := utils.DeployERC20TokenRemote(
		ctx,
		teleporter,
		fundedKey,
		l1,
		fundedAddress,
		homeL1.BlockchainID,
		home.address(),
		homeDecimals,
		name,
		symbol,
		homeDecimals,
	)
	utils.RegisterERC20TokenRemoteOnHome(
		ctx, teleporter, homeL1, home.address(), l1, address, fundedKey, aggregator,
	)
	return erc20Remote{deployedAt{l1, address}, contract}
}
