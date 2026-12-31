// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package utils

import (
	"context"
	"crypto/ecdsa"
	"math"
	"math/big"

	"github.com/ava-labs/avalanchego/ids"
	erc20tokenhome "github.com/ava-labs/icm-services/abi-bindings/go/ictt/TokenHome/ERC20TokenHome"
	nativetokenhome "github.com/ava-labs/icm-services/abi-bindings/go/ictt/TokenHome/NativeTokenHome"
	tokenhome "github.com/ava-labs/icm-services/abi-bindings/go/ictt/TokenHome/TokenHome"
	erc20tokenremote "github.com/ava-labs/icm-services/abi-bindings/go/ictt/TokenRemote/ERC20TokenRemote"
	nativetokenremote "github.com/ava-labs/icm-services/abi-bindings/go/ictt/TokenRemote/NativeTokenRemote"
	tokenremote "github.com/ava-labs/icm-services/abi-bindings/go/ictt/TokenRemote/TokenRemote"
	wrappednativetoken "github.com/ava-labs/icm-services/abi-bindings/go/ictt/WrappedNativeToken"
	exampleerc20 "github.com/ava-labs/icm-services/abi-bindings/go/ictt/mocks/ExampleERC20Decimals"
	mockERC20SACR "github.com/ava-labs/icm-services/abi-bindings/go/ictt/mocks/MockERC20SendAndCallReceiver"
	testinfo "github.com/ava-labs/icm-services/icm-contracts/tests/test-info"
	"github.com/ava-labs/icm-services/log"
	"github.com/ava-labs/libevm/accounts/abi/bind"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/core/types"
	"github.com/ava-labs/libevm/crypto"
	. "github.com/onsi/gomega"
	"go.uber.org/zap"
)

// Deployer keys set in the genesis file in order to determine the deployed address in advance.
// The deployed address is set as an admin for the Native Minter precompile.

var nativeTokenRemoteDeployerKeys = []string{
	// Deployer address: 			   0x1337cfd2dCff6270615B90938aCB1efE79801704
	// NativeTokenRemote address: 0xAcB633F5B00099c7ec187eB00156c5cd9D854b5B
	"aad7440febfc8f9d73a58c3cb1f1754779a566978f9ebffcd4f4698e9b043985",

	// Deployer address: 			   0xFcec6c0674037f99fa473de09609B4b6D8158863
	// NativeTokenRemote address: 0x962c62B01529ecc0561D85d3fe395921ddC3665B
	"81e5e98c89023dabbe43e1081314eaae174330aae6b44c9d1371b6c0bb7ae74a",

	// Deployer address:			   0x2e1533d976A675bCD6306deC3B05e9f73e6722Fb
	// NativeTokenRemote address: 0x1549B96D9D97F435CA9b25000FEDE3A7e54C0bb9
	"5ded9cacaca7b88d6a3dc24641cfe41ef00186f98e7fa65135eac50fd5977f7a",

	// Deployer address:			   0xA638b0a597dc0520e2f20E83cFbeBBCd45a79990
	// NativeTokenRemote address: 0x190110D1228EB2cDd36559b2215A572Dc8592C3d
	"a6c530cb407778d10e1f70be6624aa57d0c724f6f9cb585e9744052d7f48ba19",

	// Deployer address:			   0x787C079cB0d5A7AA1Cae95d991F76Dce771A432D
	// NativeTokenRemote address: 0xf9EF017A764F265A1fD0975bfc200725E41d860E
	"e95fa6fd1d2a6b02890b75062bed583ce6256c5b473b3323b93ac4cbf20dbe7a",

	// Deployer address:			   0x741D536f5B07bcD43727CD8435389CA36aE5A4Ae
	// NativeTokenRemote address: 0x4f3663be6d22B0F19F8617f1A9E9485aB0144Bff
	"8a92f3f468ce5b0d99f9aaa55695f93e03dbbb6d5e3faba80f92a7876be740d6",
	// Deployer address:			   0xd466f12795BA59d0fef389c21fA63c287956fb18
	// NativeTokenRemote address: 0x463a6bE7a5098A5f06435c6c468adD338F15B93A
	"ebb7f0cf71e0b6fd880326e5f5061b8456b0aef81901566cbe578b5024852ec9",
}

var (
	nativeTokenRemoteDeployerKeyIndex = 0
)

const NativeTokenDecimals = 18

func DeployERC20TokenHome(
	ctx context.Context,
	teleporter TeleporterTestInfo,
	senderKey *ecdsa.PrivateKey,
	l1 testinfo.L1TestInfo,
	teleporterManager common.Address,
	tokenAddress common.Address,
	tokenHomeDecimals uint8,
) (common.Address, *erc20tokenhome.ERC20TokenHome) {
	return Deploy(ctx, l1.EVMTestInfo, senderKey, func(
		opts *bind.TransactOpts, backend bind.ContractBackend,
	) (common.Address, *types.Transaction, *erc20tokenhome.ERC20TokenHome, error) {
		return erc20tokenhome.DeployERC20TokenHome(
			opts,
			backend,
			teleporter.TeleporterRegistryAddress(l1.BlockchainID),
			teleporterManager,
			teleporter.GetLatestTeleporterVersion(l1),
			tokenAddress,
			tokenHomeDecimals,
		)
	})
}

func DeployERC20TokenRemote(
	ctx context.Context,
	teleporter TeleporterTestInfo,
	senderKey *ecdsa.PrivateKey,
	l1 testinfo.L1TestInfo,
	teleporterManager common.Address,
	tokenHomeBlockchainID ids.ID,
	tokenHomeAddress common.Address,
	tokenHomeDecimals uint8,
	tokenName string,
	tokenSymbol string,
	tokenDecimals uint8,
) (common.Address, *erc20tokenremote.ERC20TokenRemote) {
	return Deploy(ctx, l1.EVMTestInfo, senderKey, func(
		opts *bind.TransactOpts, backend bind.ContractBackend,
	) (common.Address, *types.Transaction, *erc20tokenremote.ERC20TokenRemote, error) {
		return erc20tokenremote.DeployERC20TokenRemote(
			opts,
			backend,
			erc20tokenremote.TokenRemoteSettings{
				TeleporterRegistryAddress: teleporter.TeleporterRegistryAddress(l1.BlockchainID),
				TeleporterManager:         teleporterManager,
				MinTeleporterVersion:      teleporter.GetLatestTeleporterVersion(l1),
				TokenHomeBlockchainID:     tokenHomeBlockchainID,
				TokenHomeAddress:          tokenHomeAddress,
				TokenHomeDecimals:         tokenHomeDecimals,
			},
			tokenName,
			tokenSymbol,
			tokenDecimals,
		)
	})
}

func DeployNativeTokenRemote(
	ctx context.Context,
	teleporter TeleporterTestInfo,
	l1 testinfo.L1TestInfo,
	symbol string,
	teleporterManager common.Address,
	tokenHomeBlockchainID ids.ID,
	tokenHomeAddress common.Address,
	tokenHomeDecimals uint8,
	initialReserveImbalance *big.Int,
	burnedFeesReportingRewardPercentage *big.Int,
) (common.Address, *nativetokenremote.NativeTokenRemote) {
	// The NativeTokenRemote needs a unique deployer key, whose nonce 0 is used to deploy the contract.
	// The resulting contract address has been added to the genesis file as an admin for the Native Minter precompile.
	Expect(nativeTokenRemoteDeployerKeyIndex).Should(BeNumerically("<", len(nativeTokenRemoteDeployerKeys)))
	deployerKeyStr := nativeTokenRemoteDeployerKeys[nativeTokenRemoteDeployerKeyIndex]
	deployerPK, err := crypto.HexToECDSA(deployerKeyStr)
	Expect(err).Should(BeNil())

	implAddress, nativeTokenRemote := Deploy(ctx, l1.EVMTestInfo, deployerPK, func(
		opts *bind.TransactOpts, backend bind.ContractBackend,
	) (common.Address, *types.Transaction, *nativetokenremote.NativeTokenRemote, error) {
		return nativetokenremote.DeployNativeTokenRemote(
			opts,
			backend,
			nativetokenremote.TokenRemoteSettings{
				TeleporterRegistryAddress: teleporter.TeleporterRegistryAddress(l1.BlockchainID),
				TeleporterManager:         teleporterManager,
				MinTeleporterVersion:      teleporter.GetLatestTeleporterVersion(l1),
				TokenHomeBlockchainID:     tokenHomeBlockchainID,
				TokenHomeAddress:          tokenHomeAddress,
				TokenHomeDecimals:         tokenHomeDecimals,
			},
			symbol,
			initialReserveImbalance,
			burnedFeesReportingRewardPercentage,
		)
	})

	// Increment to the next deployer key so that the next contract deployment succeeds
	nativeTokenRemoteDeployerKeyIndex++

	return implAddress, nativeTokenRemote
}

func DeployNativeTokenHome(
	ctx context.Context,
	teleporter TeleporterTestInfo,
	senderKey *ecdsa.PrivateKey,
	l1 testinfo.L1TestInfo,
	teleporterManager common.Address,
	tokenAddress common.Address,
) (common.Address, *nativetokenhome.NativeTokenHome) {
	return Deploy(ctx, l1.EVMTestInfo, senderKey, func(
		opts *bind.TransactOpts, backend bind.ContractBackend,
	) (common.Address, *types.Transaction, *nativetokenhome.NativeTokenHome, error) {
		return nativetokenhome.DeployNativeTokenHome(
			opts,
			backend,
			teleporter.TeleporterRegistryAddress(l1.BlockchainID),
			teleporterManager,
			teleporter.GetLatestTeleporterVersion(l1),
			tokenAddress,
		)
	})
}

func DeployWrappedNativeToken(
	ctx context.Context,
	senderKey *ecdsa.PrivateKey,
	l1 testinfo.L1TestInfo,
	tokenSymbol string,
) (common.Address, *wrappednativetoken.WrappedNativeToken) {
	// Deploy mock WAVAX contract
	return Deploy(ctx, l1.EVMTestInfo, senderKey, func(
		opts *bind.TransactOpts, backend bind.ContractBackend,
	) (common.Address, *types.Transaction, *wrappednativetoken.WrappedNativeToken, error) {
		return wrappednativetoken.DeployWrappedNativeToken(opts, backend, tokenSymbol)
	})
}

func DeployMockERC20SendAndCallReceiver(
	ctx context.Context,
	senderKey *ecdsa.PrivateKey,
	l1 testinfo.L1TestInfo,
) (common.Address, *mockERC20SACR.MockERC20SendAndCallReceiver) {
	return Deploy(ctx, l1.EVMTestInfo, senderKey, mockERC20SACR.DeployMockERC20SendAndCallReceiver)
}

func DeployExampleERC20Decimals(
	ctx context.Context,
	senderKey *ecdsa.PrivateKey,
	l1 testinfo.L1TestInfo,
	tokenDecimals uint8,
) (common.Address, *exampleerc20.ExampleERC20Decimals) {
	// Deploy Mock ERC20 contract
	address, token := Deploy(ctx, l1.EVMTestInfo, senderKey, func(
		opts *bind.TransactOpts, backend bind.ContractBackend,
	) (common.Address, *types.Transaction, *exampleerc20.ExampleERC20Decimals, error) {
		return exampleerc20.DeployExampleERC20Decimals(opts, backend, tokenDecimals)
	})

	// Check that the deployer has the expected initial balance
	senderAddress := crypto.PubkeyToAddress(senderKey.PublicKey)
	balance, err := token.BalanceOf(&bind.CallOpts{}, senderAddress)
	Expect(err).Should(BeNil())
	Expect(balance).Should(Equal(ExpectedExampleERC20DeployerBalance))

	return address, token
}

func RegisterERC20TokenRemoteOnHome(
	ctx context.Context,
	teleporter TeleporterTestInfo,
	homeL1 testinfo.L1TestInfo,
	homeAddress common.Address,
	remoteL1 testinfo.L1TestInfo,
	remoteAddress common.Address,
	fundedKey *ecdsa.PrivateKey,
	signatureAggregator *SignatureAggregator,
) {
	RegisterTokenRemoteOnHome(
		ctx,
		teleporter,
		homeL1,
		homeAddress,
		remoteL1,
		remoteAddress,
		big.NewInt(0),
		big.NewInt(1),
		false,
		fundedKey,
		signatureAggregator,
	)
}

func RegisterTokenRemoteOnHome(
	ctx context.Context,
	teleporter TeleporterTestInfo,
	homeL1 testinfo.L1TestInfo,
	homeAddress common.Address,
	remoteL1 testinfo.L1TestInfo,
	remoteAddress common.Address,
	expectedInitialReserveBalance *big.Int,
	expectedTokenMultiplier *big.Int,
	expectedmultiplyOnRemote bool,
	fundedKey *ecdsa.PrivateKey,
	signatureAggregator *SignatureAggregator,
) *big.Int {
	// Call the remote to send a register message to the home
	tokenRemote, err := tokenremote.NewTokenRemote(
		remoteAddress,
		remoteL1.EthClient,
	)
	Expect(err).Should(BeNil())

	// Deploy a new ERC20 token for testing registering with fees
	feeTokenAddress, feeToken := DeployExampleERC20Decimals(
		ctx,
		fundedKey,
		remoteL1,
		18,
	)

	// Approve the ERC20TokenHome to spend the tokens
	feeAmount := big.NewInt(1e18)
	ERC20DecimalsApprove(
		ctx,
		feeToken,
		remoteAddress,
		feeAmount,
		remoteL1,
		fundedKey,
	)

	receipt := Transact(ctx, remoteL1.EVMTestInfo, fundedKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		return tokenRemote.RegisterWithHome(
			opts,
			tokenremote.TeleporterFeeInfo{
				FeeTokenAddress: feeTokenAddress,
				Amount:          feeAmount,
			},
		)
	})

	// Relay the register message to the home
	receipt = teleporter.RelayTeleporterMessage(
		ctx,
		receipt,
		remoteL1,
		homeL1,
		true,
		fundedKey,
		nil,
		signatureAggregator,
	)

	err = teleporter.CheckMessageExecuted(homeL1, receipt)
	if err != nil {
		TraceTransactionAndExit(ctx, homeL1.EthClient, receipt.TxHash)
	}

	// Check that the remote registered event was emitted
	tokenHome, err := tokenhome.NewTokenHome(homeAddress, homeL1.EthClient)
	Expect(err).Should(BeNil())
	registerEvent := MustContainEvent(receipt, tokenHome.ParseRemoteRegistered)
	Expect(registerEvent.RemoteBlockchainID[:]).Should(Equal(remoteL1.BlockchainID[:]))
	Expect(registerEvent.RemoteTokenTransferrerAddress).Should(Equal(remoteAddress))

	// Based on the initial reserve balance of the TokenRemote instance,
	// calculate the collateral amount of home tokens needed to collateralize the remote.
	collateralNeeded := calculateCollateralNeeded(
		expectedInitialReserveBalance,
		expectedTokenMultiplier,
		expectedmultiplyOnRemote,
	)
	ExpectBigEqual(registerEvent.InitialCollateralNeeded, collateralNeeded)

	return collateralNeeded
}

// AddCollateralToERC20TokenHome adds collateral to the ERC20TokenHome contract
// and verifies the collateral was added successfully. Any excess amount
// is returned to the caller.
func AddCollateralToERC20TokenHome(
	ctx context.Context,
	l1 testinfo.L1TestInfo,
	erc20TokenHome *erc20tokenhome.ERC20TokenHome,
	erc20TokenHomeAddress common.Address,
	exampleERC20 *exampleerc20.ExampleERC20Decimals,
	remoteBlockchainID ids.ID,
	remoteAddress common.Address,
	collateralAmount *big.Int,
	senderKey *ecdsa.PrivateKey,
) {
	// Approve the ERC20TokenHome to spend the collateral
	ERC20DecimalsApprove(
		ctx,
		exampleERC20,
		erc20TokenHomeAddress,
		collateralAmount,
		l1,
		senderKey,
	)

	// Add collateral to the ERC20TokenHome
	receipt := Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		return erc20TokenHome.AddCollateral(opts, remoteBlockchainID, remoteAddress, collateralAmount)
	})
	event := MustContainEvent(receipt, erc20TokenHome.ParseCollateralAdded)
	Expect(event.RemoteBlockchainID[:]).Should(Equal(remoteBlockchainID[:]))
	Expect(event.RemoteTokenTransferrerAddress).Should(Equal(remoteAddress))

	remoteSettings, err := erc20TokenHome.GetRemoteTokenTransferrerSettings(
		&bind.CallOpts{},
		remoteBlockchainID,
		remoteAddress)
	Expect(err).Should(BeNil())
	if collateralAmount.Cmp(remoteSettings.CollateralNeeded) > 0 {
		collateralAmount.Sub(collateralAmount, remoteSettings.CollateralNeeded)
	}
	ExpectBigEqual(event.Amount, collateralAmount)
	ExpectBigEqual(event.Remaining, big.NewInt(0))
}

// AddCollateralToNativeTokenHome adds collateral to the NativeTokenHome contract
// and verifies the collateral was added successfully. Any excess amount
// is returned to the caller.
func AddCollateralToNativeTokenHome(
	ctx context.Context,
	l1 testinfo.L1TestInfo,
	nativeTokenHome *nativetokenhome.NativeTokenHome,
	nativeTokenHomeAddress common.Address,
	remoteBlockchainID ids.ID,
	remoteAddress common.Address,
	collateralAmount *big.Int,
	senderKey *ecdsa.PrivateKey,
) {
	// Add collateral to the ERC20TokenHome
	receipt := Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		opts.Value = collateralAmount
		return nativeTokenHome.AddCollateral(opts, remoteBlockchainID, remoteAddress)
	})
	event := MustContainEvent(receipt, nativeTokenHome.ParseCollateralAdded)
	Expect(event.RemoteBlockchainID[:]).Should(Equal(remoteBlockchainID[:]))
	Expect(event.RemoteTokenTransferrerAddress).Should(Equal(remoteAddress))
	remoteSettings, err := nativeTokenHome.GetRemoteTokenTransferrerSettings(
		&bind.CallOpts{},
		remoteBlockchainID,
		remoteAddress)
	Expect(err).Should(BeNil())
	if collateralAmount.Cmp(remoteSettings.CollateralNeeded) > 0 {
		collateralAmount.Sub(collateralAmount, remoteSettings.CollateralNeeded)
	}
	ExpectBigEqual(event.Amount, collateralAmount)
	ExpectBigEqual(event.Remaining, big.NewInt(0))
}

func SendERC20TokenHome(
	ctx context.Context,
	l1 testinfo.L1TestInfo,
	erc20TokenHome *erc20tokenhome.ERC20TokenHome,
	erc20TokenHomeAddress common.Address,
	token *exampleerc20.ExampleERC20Decimals,
	input erc20tokenhome.SendTokensInput,
	amount *big.Int,
	senderKey *ecdsa.PrivateKey,
) (*types.Receipt, *big.Int) {
	// Approve the ERC20TokenHome to spend the tokens
	ERC20DecimalsApprove(
		ctx,
		token,
		erc20TokenHomeAddress,
		big.NewInt(0).Add(amount, input.PrimaryFee),
		l1,
		senderKey,
	)

	// Send the tokens and verify expected events
	receipt := Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		return erc20TokenHome.Send(opts, input, amount)
	})
	event := MustContainEvent(receipt, erc20TokenHome.ParseTokensSent)
	Expect(event.Sender).Should(Equal(crypto.PubkeyToAddress(senderKey.PublicKey)))

	// Compute the scaled amount
	scaledAmount := GetScaledAmountFromERC20TokenHome(
		erc20TokenHome,
		input.DestinationBlockchainID,
		input.DestinationTokenTransferrerAddress,
		amount,
	)
	ExpectBigEqual(event.Amount, scaledAmount)

	return receipt, event.Amount
}

func SendNativeTokenHome(
	ctx context.Context,
	l1 testinfo.L1TestInfo,
	nativeTokenHome *nativetokenhome.NativeTokenHome,
	nativeTokenHomeAddress common.Address,
	wrappedToken *wrappednativetoken.WrappedNativeToken,
	input nativetokenhome.SendTokensInput,
	amount *big.Int,
	senderKey *ecdsa.PrivateKey,
) (*types.Receipt, *big.Int) {
	DepositAndApproveWrappedTokenForFees(
		ctx,
		l1,
		wrappedToken,
		input.PrimaryFee,
		nativeTokenHomeAddress,
		senderKey,
	)

	receipt := Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		opts.Value = amount
		return nativeTokenHome.Send(opts, input)
	})
	event := MustContainEvent(receipt, nativeTokenHome.ParseTokensSent)
	Expect(event.Sender).Should(Equal(crypto.PubkeyToAddress(senderKey.PublicKey)))

	// Compute the scaled amount
	scaledAmount := GetScaledAmountFromNativeTokenHome(
		nativeTokenHome,
		input.DestinationBlockchainID,
		input.DestinationTokenTransferrerAddress,
		amount,
	)
	ExpectBigEqual(event.Amount, scaledAmount)

	return receipt, event.Amount
}

func SendNativeTokenRemote(
	ctx context.Context,
	l1 testinfo.L1TestInfo,
	nativeTokenRemote *nativetokenremote.NativeTokenRemote,
	nativeTokenRemoteAddress common.Address,
	input nativetokenremote.SendTokensInput,
	amount *big.Int,
	senderKey *ecdsa.PrivateKey,
) (*types.Receipt, *big.Int) {
	DepositAndApproveWrappedTokenForFees(
		ctx,
		l1,
		nativeTokenRemote,
		input.PrimaryFee,
		nativeTokenRemoteAddress,
		senderKey,
	)

	receipt := Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		opts.Value = amount
		return nativeTokenRemote.Send(opts, input)
	})
	event := MustContainEvent(receipt, nativeTokenRemote.ParseTokensSent)
	Expect(event.Sender).Should(Equal(crypto.PubkeyToAddress(senderKey.PublicKey)))
	ExpectBigEqual(event.Amount, amount)

	return receipt, event.Amount
}

func SendERC20TokenRemote(
	ctx context.Context,
	l1 testinfo.L1TestInfo,
	erc20TokenRemote *erc20tokenremote.ERC20TokenRemote,
	erc20TokenRemoteAddress common.Address,
	input erc20tokenremote.SendTokensInput,
	amount *big.Int,
	senderKey *ecdsa.PrivateKey,
) (*types.Receipt, *big.Int) {
	Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		return erc20TokenRemote.Approve(opts, erc20TokenRemoteAddress, big.NewInt(0).Add(amount, input.PrimaryFee))
	})

	// Transfer the tokens back to l1 A
	receipt := Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		return erc20TokenRemote.Send(opts, input, amount)
	})
	event := MustContainEvent(receipt, erc20TokenRemote.ParseTokensSent)
	Expect(event.Sender).Should(Equal(crypto.PubkeyToAddress(senderKey.PublicKey)))
	ExpectBigEqual(event.Amount, amount)

	return receipt, event.Amount
}

func SendAndCallERC20TokenHome(
	ctx context.Context,
	l1 testinfo.L1TestInfo,
	erc20TokenHome *erc20tokenhome.ERC20TokenHome,
	erc20TokenHomeAddress common.Address,
	exampleToken *exampleerc20.ExampleERC20Decimals,
	input erc20tokenhome.SendAndCallInput,
	amount *big.Int,
	senderKey *ecdsa.PrivateKey,
) (*types.Receipt, *big.Int) {
	// Approve the ERC20TokenHome to spend the tokens
	ERC20DecimalsApprove(
		ctx,
		exampleToken,
		erc20TokenHomeAddress,
		big.NewInt(0).Add(amount, input.PrimaryFee),
		l1,
		senderKey,
	)

	// Send the tokens and verify expected events
	receipt := Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		return erc20TokenHome.SendAndCall(opts, input, amount)
	})
	event := MustContainEvent(receipt, erc20TokenHome.ParseTokensAndCallSent)
	Expect(event.Input.RecipientContract).Should(Equal(input.RecipientContract))

	// Computer the scaled amount
	scaledAmount := GetScaledAmountFromERC20TokenHome(
		erc20TokenHome,
		input.DestinationBlockchainID,
		input.DestinationTokenTransferrerAddress,
		amount,
	)
	ExpectBigEqual(event.Amount, scaledAmount)

	return receipt, event.Amount
}

func SendAndCallERC20TokenRemote(
	ctx context.Context,
	l1 testinfo.L1TestInfo,
	erc20TokenRemote *erc20tokenremote.ERC20TokenRemote,
	erc20TokenRemoteAddress common.Address,
	input erc20tokenremote.SendAndCallInput,
	amount *big.Int,
	senderKey *ecdsa.PrivateKey,
) (*types.Receipt, *big.Int) {
	Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		return erc20TokenRemote.Approve(opts, erc20TokenRemoteAddress, big.NewInt(0).Add(amount, input.PrimaryFee))
	})

	// Transfer the tokens back to l1 A
	receipt := Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		return erc20TokenRemote.SendAndCall(opts, input, amount)
	})
	event := MustContainEvent(receipt, erc20TokenRemote.ParseTokensAndCallSent)
	Expect(event.Input.RecipientContract).Should(Equal(input.RecipientContract))
	ExpectBigEqual(event.Amount, amount)

	return receipt, event.Amount
}

// Send a native token from fromTokenTransferrer to toTokenTransferrer via multi-hop through the C-Chain
// Requires that both fromTokenTransferrer and toTokenTransferrer are fully collateralized
// Requires that both fromTokenTransferrer and toTokenTransferrer have the same tokenMultiplier and multiplyOnRemote
// with respect to the original asset on the C-Chain
func SendNativeMultiHopAndVerify(
	ctx context.Context,
	teleporter TeleporterTestInfo,
	sendingKey *ecdsa.PrivateKey,
	recipientAddress common.Address,
	fromL1 testinfo.L1TestInfo,
	fromTokenTransferrer *nativetokenremote.NativeTokenRemote,
	fromTokenTransferrerAddress common.Address,
	toL1 testinfo.L1TestInfo,
	toTokenTransferrer *nativetokenremote.NativeTokenRemote,
	toTokenTransferrerAddress common.Address,
	cChainInfo testinfo.L1TestInfo,
	amount *big.Int,
	secondaryFeeAmount *big.Int,
	signatureAggregator *SignatureAggregator,
) {
	input := nativetokenremote.SendTokensInput{
		DestinationBlockchainID:            toL1.BlockchainID,
		DestinationTokenTransferrerAddress: toTokenTransferrerAddress,
		Recipient:                          recipientAddress,
		PrimaryFeeTokenAddress:             fromTokenTransferrerAddress,
		PrimaryFee:                         big.NewInt(0),
		SecondaryFee:                       secondaryFeeAmount,
		RequiredGasLimit:                   DefaultNativeTokenRequiredGas,
		MultiHopFallback:                   recipientAddress,
	}

	// Send tokens through a multi-hop transfer
	originReceipt, amount := SendNativeTokenRemote(
		ctx,
		fromL1,
		fromTokenTransferrer,
		fromTokenTransferrerAddress,
		input,
		amount,
		sendingKey,
	)

	// Relay the first message back to the home chain, in this case C-Chain,
	// which then performs the multi-hop transfer to the destination TokenRemote instance.
	intermediateReceipt := teleporter.RelayTeleporterMessage(
		ctx,
		originReceipt,
		fromL1,
		cChainInfo,
		true,
		sendingKey,
		nil,
		signatureAggregator,
	)

	initialBalance, err := toL1.EthClient.BalanceAt(ctx, recipientAddress, nil)
	Expect(err).Should(BeNil())

	// When we relay the above message to the home chain, a multi-hop transfer
	// is performed to the destination TokenRemote instance. Parse for the send tokens event
	// and relay to the destination TokenRemote instance.
	teleporter.RelayTeleporterMessage(
		ctx,
		intermediateReceipt,
		cChainInfo,
		toL1,
		true,
		sendingKey,
		nil,
		signatureAggregator,
	)

	transferredAmount := big.NewInt(0).Sub(amount, input.SecondaryFee)
	CheckBalance(
		ctx,
		recipientAddress,
		big.NewInt(0).Add(initialBalance, transferredAmount),
		toL1.EthClient,
	)
}

func SendERC20TokenMultiHopAndVerify(
	ctx context.Context,
	teleporter TeleporterTestInfo,
	fundedKey *ecdsa.PrivateKey,
	sendingKey *ecdsa.PrivateKey,
	recipientAddress common.Address,
	fromL1 testinfo.L1TestInfo,
	fromTokenTransferrer *erc20tokenremote.ERC20TokenRemote,
	fromTokenTransferrerAddress common.Address,
	toL1 testinfo.L1TestInfo,
	toTokenTransferrer *erc20tokenremote.ERC20TokenRemote,
	toTokenTransferrerAddress common.Address,
	cChainInfo testinfo.L1TestInfo,
	amount *big.Int,
	secondaryFeeAmount *big.Int,
	signatureAggregator *SignatureAggregator,
) {
	// Send tokens to the sender address to have gas for submitting the send tokens transaction
	SendNativeTransfer(
		ctx,
		fromL1,
		fundedKey,
		crypto.PubkeyToAddress(sendingKey.PublicKey),
		big.NewInt(1e18),
	)
	input := erc20tokenremote.SendTokensInput{
		DestinationBlockchainID:            toL1.BlockchainID,
		DestinationTokenTransferrerAddress: toTokenTransferrerAddress,
		Recipient:                          recipientAddress,
		PrimaryFeeTokenAddress:             common.Address{},
		PrimaryFee:                         big.NewInt(0),
		SecondaryFee:                       secondaryFeeAmount,
		RequiredGasLimit:                   DefaultERC20RequiredGas,
		MultiHopFallback:                   recipientAddress,
	}

	// Send tokens through a multi-hop transfer
	originReceipt, amount := SendERC20TokenRemote(
		ctx,
		fromL1,
		fromTokenTransferrer,
		fromTokenTransferrerAddress,
		input,
		amount,
		sendingKey,
	)

	// Relay the first message back to the home chain, in this case C-Chain,
	// which then performs the multi-hop transfer to the destination TokenRemote instance.
	intermediateReceipt := teleporter.RelayTeleporterMessage(
		ctx,
		originReceipt,
		fromL1,
		cChainInfo,
		true,
		fundedKey,
		nil,
		signatureAggregator,
	)

	err := teleporter.CheckMessageExecuted(cChainInfo, intermediateReceipt)
	if err != nil {
		TraceTransactionAndExit(ctx, cChainInfo.EthClient, intermediateReceipt.TxHash)
	}

	initialBalance, err := toTokenTransferrer.BalanceOf(&bind.CallOpts{}, recipientAddress)
	Expect(err).Should(BeNil())

	// When we relay the above message to the home chain, a multi-hop transfer
	// is performed to the destination TokenRemote instance. Parse for the send tokens event
	// and relay to the destination TokenRemote instance.
	remoteReceipt := teleporter.RelayTeleporterMessage(
		ctx,
		intermediateReceipt,
		cChainInfo,
		toL1,
		true,
		fundedKey,
		nil,
		signatureAggregator,
	)

	err = teleporter.CheckMessageExecuted(toL1, remoteReceipt)
	if err != nil {
		TraceTransactionAndExit(ctx, toL1.EthClient, remoteReceipt.TxHash)
	}

	transferredAmount := big.NewInt(0).Sub(amount, input.SecondaryFee)
	CheckERC20TokenRemoteWithdrawal(
		ctx,
		toTokenTransferrer,
		remoteReceipt,
		recipientAddress,
		transferredAmount,
	)

	balance, err := toTokenTransferrer.BalanceOf(&bind.CallOpts{}, recipientAddress)
	Expect(err).Should(BeNil())
	ExpectBigEqual(balance, big.NewInt(0).Add(initialBalance, transferredAmount))
}

func CheckERC20TokenHomeWithdrawal(
	ctx context.Context,
	erc20TokenHomeAddress common.Address,
	exampleERC20 *exampleerc20.ExampleERC20Decimals,
	receipt *types.Receipt,
	expectedRecipientAddress common.Address,
	expectedAmount *big.Int,
) {
	homeTransferEvent := MustContainEvent(receipt, exampleERC20.ParseTransfer)
	Expect(homeTransferEvent.From).Should(Equal(erc20TokenHomeAddress))
	Expect(homeTransferEvent.To).Should(Equal(expectedRecipientAddress))
	ExpectBigEqual(homeTransferEvent.Value, expectedAmount)
}

func CheckERC20TokenRemoteWithdrawal(
	ctx context.Context,
	erc20TokenRemote *erc20tokenremote.ERC20TokenRemote,
	receipt *types.Receipt,
	expectedRecipientAddress common.Address,
	expectedAmount *big.Int,
) {
	transferEvent := MustContainEvent(receipt, erc20TokenRemote.ParseTransfer)
	Expect(transferEvent.From).Should(Equal(common.Address{}))
	Expect(transferEvent.To).Should(Equal(expectedRecipientAddress))
	ExpectBigEqual(transferEvent.Value, expectedAmount)
}

func CheckNativeTokenHomeWithdrawal(
	ctx context.Context,
	nativeTokenHomeAddress common.Address,
	wrappedNativeToken *wrappednativetoken.WrappedNativeToken,
	receipt *types.Receipt,
	expectedAmount *big.Int,
) {
	withdrawalEvent := MustContainEvent(receipt, wrappedNativeToken.ParseWithdrawal)
	Expect(withdrawalEvent.Sender).Should(Equal(nativeTokenHomeAddress))
	ExpectBigEqual(withdrawalEvent.Amount, expectedAmount)
}

func GetTokenMultiplier(
	decimalsShift uint8,
) *big.Int {
	return big.NewInt(int64(math.Pow10(int(decimalsShift))))
}

type WrappedToken interface {
	Deposit(opts *bind.TransactOpts) (*types.Transaction, error)
	Approve(opts *bind.TransactOpts, spender common.Address, amount *big.Int) (*types.Transaction, error)
}

func DepositAndApproveWrappedTokenForFees(
	ctx context.Context,
	l1 testinfo.L1TestInfo,
	wrappedToken WrappedToken,
	amount *big.Int,
	spender common.Address,
	senderKey *ecdsa.PrivateKey,
) {
	if amount.Cmp(big.NewInt(0)) == 0 {
		return
	}

	// Deposit the native tokens for paying the fee
	Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		opts.Value = amount
		return wrappedToken.Deposit(opts)
	})

	Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		return wrappedToken.Approve(opts, spender, amount)
	})
}

func ERC20DecimalsApprove(
	ctx context.Context,
	token *exampleerc20.ExampleERC20Decimals,
	spender common.Address,
	amount *big.Int,
	l1 testinfo.L1TestInfo,
	senderKey *ecdsa.PrivateKey,
) {
	receipt := Transact(ctx, l1.EVMTestInfo, senderKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		return token.Approve(opts, spender, amount)
	})
	log.Info("Approved ERC20",
		zap.String("spender", spender.Hex()),
		zap.String("txHash", receipt.TxHash.Hex()),
	)
}
