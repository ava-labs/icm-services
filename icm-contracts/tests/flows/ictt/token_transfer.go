package ictt

import (
	"context"
	"crypto/ecdsa"
	"math/big"

	localnetwork "github.com/ava-labs/icm-services/icm-contracts/tests/network"
	testinfo "github.com/ava-labs/icm-services/icm-contracts/tests/test-info"
	"github.com/ava-labs/icm-services/icm-contracts/tests/utils"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/core/types"
	"github.com/ava-labs/libevm/crypto"
	. "github.com/onsi/gomega"
)

/**
 * Deploys a token home of homeKind on the primary network
 * Deploys a token remote of remoteKind to L1 A
 * Transfers tokens from the C-Chain to L1 A
 * Transfers tokens back from L1 A to the C-Chain
 */
func TokenTransfer(
	ctx context.Context,
	network *localnetwork.LocalAvalancheNetwork,
	teleporter utils.TeleporterTestInfo,
	homeKind TokenKind,
	remoteKind TokenKind,
) {
	cChainInfo := network.GetPrimaryNetworkInfo()
	l1AInfo, _ := network.GetTwoL1s()
	_, fundedKey := network.GetFundedAccountInfo()

	aggregator := network.GetSignatureAggregator()
	defer aggregator.Shutdown()

	home := deployTokenHome(ctx, teleporter, fundedKey, cChainInfo, homeKind)
	remote := deployTokenRemote(ctx, teleporter, fundedKey, l1AInfo, home, remoteKind, aggregator)

	// Generate new recipient to receive transferred tokens
	recipientKey, err := crypto.GenerateKey()
	Expect(err).Should(BeNil())
	recipientAddress := crypto.PubkeyToAddress(recipientKey.PublicKey)

	// Send tokens from the C-Chain to the recipient on L1 A
	receivedAmount := sendFromHome(ctx, teleporter, home, remote, recipientAddress, fundedKey, aggregator)

	// Send half of them back to the recipient on the C-Chain.
	// Fund the recipient with gas tokens on L1 A first.
	utils.SendNativeTransfer(ctx, l1AInfo, fundedKey, recipientAddress, big.NewInt(1e18))
	input := sendTokensInput{
		DestinationBlockchainID:            cChainInfo.BlockchainID,
		DestinationTokenTransferrerAddress: home.address(),
		Recipient:                          recipientAddress,
		PrimaryFeeTokenAddress:             remote.feeTokenAddress(),
		PrimaryFee:                         big.NewInt(1e10),
		SecondaryFee:                       big.NewInt(0),
		RequiredGasLimit:                   home.requiredGas(),
	}
	receipt, sentAmount := remote.send(
		ctx,
		input,
		new(big.Int).Div(receivedAmount, big.NewInt(2)),
		recipientKey,
	)
	relayAndCheckWithdrawal(
		ctx,
		teleporter,
		receipt,
		l1AInfo,
		home,
		recipientAddress,
		remote.homeAmount(sentAmount),
		fundedKey,
		aggregator,
	)
}

/**
 * Deploys a token home of homeKind on the primary network
 * Deploys token remotes of remoteKind to L1 A and L1 B
 * Transfers tokens from the C-Chain to L1 A
 * Transfers tokens from L1 A to L1 B through multi-hop
 * Transfers tokens back from L1 B to L1 A through multi-hop
 */
func TokenTransferMultiHop(
	ctx context.Context,
	network *localnetwork.LocalAvalancheNetwork,
	teleporter utils.TeleporterTestInfo,
	homeKind TokenKind,
	remoteKind TokenKind,
) {
	cChainInfo := network.GetPrimaryNetworkInfo()
	l1AInfo, l1BInfo := network.GetTwoL1s()
	_, fundedKey := network.GetFundedAccountInfo()

	aggregator := network.GetSignatureAggregator()
	defer aggregator.Shutdown()

	home := deployTokenHome(ctx, teleporter, fundedKey, cChainInfo, homeKind)
	remoteA := deployTokenRemote(ctx, teleporter, fundedKey, l1AInfo, home, remoteKind, aggregator)
	remoteB := deployTokenRemote(ctx, teleporter, fundedKey, l1BInfo, home, remoteKind, aggregator)

	// Generate new recipient to receive transferred tokens
	recipientKey, err := crypto.GenerateKey()
	Expect(err).Should(BeNil())
	recipientAddress := crypto.PubkeyToAddress(recipientKey.PublicKey)

	// Send tokens from the C-Chain to the recipient on L1 A
	receivedAmount := sendFromHome(ctx, teleporter, home, remoteA, recipientAddress, fundedKey, aggregator)

	// Multi-hop transfer of half of them to L1 B, without a fee for the second hop
	amount := new(big.Int).Div(receivedAmount, big.NewInt(2))
	sendMultiHop(
		ctx, teleporter, home, remoteA, remoteB, recipientKey, amount, big.NewInt(0), fundedKey, aggregator,
	)

	// Multi-hop transfer of half of those back to L1 A, with a fee for the second hop
	amount = new(big.Int).Div(amount, big.NewInt(2))
	secondaryFeeAmount := new(big.Int).Div(amount, big.NewInt(4))
	sendMultiHop(
		ctx, teleporter, home, remoteB, remoteA, recipientKey, amount, secondaryFeeAmount, fundedKey, aggregator,
	)
}

// sendFromHome sends tokens of the funded account on the home's chain to [recipient] on the chain
// of [remote]. It returns the amount that the recipient received, in the remote's token.
func sendFromHome(
	ctx context.Context,
	teleporter utils.TeleporterTestInfo,
	home tokenHome,
	remote tokenRemote,
	recipient common.Address,
	fundedKey *ecdsa.PrivateKey,
	aggregator *utils.SignatureAggregator,
) *big.Int {
	input := sendTokensInput{
		DestinationBlockchainID:            remote.l1().BlockchainID,
		DestinationTokenTransferrerAddress: remote.address(),
		Recipient:                          recipient,
		PrimaryFeeTokenAddress:             home.feeTokenAddress(),
		PrimaryFee:                         big.NewInt(1e18),
		SecondaryFee:                       big.NewInt(0),
		RequiredGasLimit:                   remote.requiredGas(),
	}
	amount := new(big.Int).Mul(big.NewInt(1e18), big.NewInt(13))

	receipt, receivedAmount := home.send(ctx, input, amount, fundedKey)
	relayAndCheckWithdrawal(
		ctx, teleporter, receipt, home.l1(), remote, recipient, receivedAmount, fundedKey, aggregator,
	)
	return receivedAmount
}

// sendMultiHop sends [amount] of the tokens that [senderKey] has on the chain of [from] to the same
// account on the chain of [to]. The transfer takes two hops: from the first remote to [home], and
// from there to the second remote, less [secondaryFeeAmount]. Both remotes must scale the home's
// token the same way.
func sendMultiHop(
	ctx context.Context,
	teleporter utils.TeleporterTestInfo,
	home tokenHome,
	from tokenRemote,
	to tokenRemote,
	senderKey *ecdsa.PrivateKey,
	amount *big.Int,
	secondaryFeeAmount *big.Int,
	fundedKey *ecdsa.PrivateKey,
	aggregator *utils.SignatureAggregator,
) {
	senderAddress := crypto.PubkeyToAddress(senderKey.PublicKey)

	// Fund the sender with gas tokens for the send transaction
	utils.SendNativeTransfer(ctx, from.l1(), fundedKey, senderAddress, big.NewInt(1e18))
	input := sendTokensInput{
		DestinationBlockchainID:            to.l1().BlockchainID,
		DestinationTokenTransferrerAddress: to.address(),
		Recipient:                          senderAddress,
		PrimaryFeeTokenAddress:             from.feeTokenAddress(),
		PrimaryFee:                         big.NewInt(0),
		SecondaryFee:                       secondaryFeeAmount,
		RequiredGasLimit:                   to.requiredGas(),
		MultiHopFallback:                   senderAddress,
	}
	originReceipt, sentAmount := from.send(ctx, input, amount, senderKey)

	// Relay the first message back to the home chain, which then performs the multi-hop transfer
	// to the destination token remote.
	intermediateReceipt := teleporter.RelayTeleporterMessage(
		ctx, originReceipt, from.l1(), home.l1(), true, fundedKey, nil, aggregator,
	)
	expectMessageExecuted(ctx, teleporter, home.l1(), intermediateReceipt)

	// Relay the message that the home sent on to the destination token remote.
	relayAndCheckWithdrawal(
		ctx,
		teleporter,
		intermediateReceipt,
		home.l1(),
		to,
		senderAddress,
		new(big.Int).Sub(sentAmount, secondaryFeeAmount),
		fundedKey,
		aggregator,
	)
}

// relayAndCheckWithdrawal relays the token transfer that [sourceReceipt] sent from [source] to the
// chain of [to], and checks that [to] paid [amount] out to [recipient].
func relayAndCheckWithdrawal(
	ctx context.Context,
	teleporter utils.TeleporterTestInfo,
	sourceReceipt *types.Receipt,
	source testinfo.L1TestInfo,
	to tokenTransferrer,
	recipient common.Address,
	amount *big.Int,
	fundedKey *ecdsa.PrivateKey,
	aggregator *utils.SignatureAggregator,
) {
	initialBalance := to.balanceOf(ctx, recipient)

	receipt := teleporter.RelayTeleporterMessage(
		ctx, sourceReceipt, source, to.l1(), true, fundedKey, nil, aggregator,
	)
	expectMessageExecuted(ctx, teleporter, to.l1(), receipt)

	to.checkWithdrawal(ctx, receipt, recipient, amount)
	utils.ExpectBigEqual(to.balanceOf(ctx, recipient), new(big.Int).Add(initialBalance, amount))
}

// expectMessageExecuted fails the test, with a trace of the transaction, unless the Teleporter
// message delivered in [receipt] executed successfully.
func expectMessageExecuted(
	ctx context.Context,
	teleporter utils.TeleporterTestInfo,
	l1 testinfo.L1TestInfo,
	receipt *types.Receipt,
) {
	if err := teleporter.CheckMessageExecuted(l1, receipt); err != nil {
		utils.TraceTransactionAndExit(ctx, l1.EthClient, receipt.TxHash)
	}
}
