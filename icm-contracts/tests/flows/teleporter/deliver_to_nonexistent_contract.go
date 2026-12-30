package teleporter

import (
	"context"
	"math/big"

	testmessenger "github.com/ava-labs/icm-services/abi-bindings/go/teleporter/tests/TestMessenger"
	localnetwork "github.com/ava-labs/icm-services/icm-contracts/tests/network"
	"github.com/ava-labs/icm-services/icm-contracts/tests/utils"
	"github.com/ava-labs/icm-services/log"
	"github.com/ava-labs/libevm/accounts/abi/bind"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/core/types"
	"github.com/ava-labs/libevm/crypto"
	. "github.com/onsi/gomega"
	"go.uber.org/zap"
)

const HELLO_WORLD = "Hello, world!"

func DeliverToNonExistentContract(
	ctx context.Context,
	network *localnetwork.LocalAvalancheNetwork,
	teleporter utils.TeleporterTestInfo,
) {
	l1AInfo := network.GetPrimaryNetworkInfo()
	l1BInfo, _ := network.GetTwoL1s()
	fundedAddress, fundedKey := network.GetFundedAccountInfo()

	deployerKey, err := crypto.GenerateKey()
	Expect(err).Should(BeNil())
	deployerAddress := crypto.PubkeyToAddress(deployerKey.PublicKey)

	//
	// Fund the deployer address on L1 B
	//
	log.Info("Funding address on L1 B", zap.String("address", deployerAddress.Hex()))

	fundAmount := big.NewInt(0).Mul(big.NewInt(1e18), big.NewInt(10)) // 10eth
	fundDeployerTx := utils.CreateNativeTransferTransaction(
		ctx, &l1BInfo.EVMTestInfo, fundedKey, deployerAddress, fundAmount,
	)
	utils.SendTransactionAndWaitForSuccess(ctx, l1BInfo.EthClient, fundDeployerTx)

	//
	// Deploy ExampleMessenger to L1 A, but not to L1 B
	// Send a message that should fail to be executed on L1 B
	//
	log.Info("Deploying ExampleMessenger to L1 A")
	_, L1AExampleMessenger := utils.DeployTestMessenger(
		ctx,
		fundedKey,
		fundedAddress,
		teleporter.TeleporterRegistryAddress(l1AInfo.BlockchainID),
		l1AInfo.EVMTestInfo,
	)

	// Derive the eventual address of the destination contract on L1 B
	nonce, err := l1BInfo.EthClient.NonceAt(ctx, deployerAddress, nil)
	Expect(err).Should(BeNil())
	destinationContractAddress := crypto.CreateAddress(deployerAddress, nonce)

	//
	// Call the example messenger contract on L1 A
	//
	log.Info("Calling ExampleMessenger on L1 A")
	receipt := utils.Transact(
		ctx, l1AInfo.EVMTestInfo, fundedKey, func(opts *bind.TransactOpts) (*types.Transaction, error) {
			return L1AExampleMessenger.SendMessage(
				opts,
				l1BInfo.BlockchainID,
				destinationContractAddress,
				common.BigToAddress(common.Big0),
				big.NewInt(0),
				testmessenger.SendMessageRequiredGas,
				HELLO_WORLD,
			)
		},
	)

	sendEvent := utils.MustContainEvent(receipt, teleporter.TeleporterMessenger(&l1AInfo).ParseSendCrossChainMessage)
	Expect(sendEvent.DestinationBlockchainID[:]).Should(Equal(l1BInfo.BlockchainID[:]))

	teleporterMessageID := sendEvent.MessageID

	//
	// Relay the message to the destination
	//

	aggregator := network.GetSignatureAggregator()
	defer aggregator.Shutdown()

	log.Info("Relaying the message to the destination")
	receipt = teleporter.RelayTeleporterMessage(
		ctx,
		receipt,
		l1AInfo,
		l1BInfo,
		true,
		fundedKey,
		nil,
		aggregator,
	)
	receiveEvent := utils.MustContainEvent(receipt, teleporter.TeleporterMessenger(&l1AInfo).ParseReceiveCrossChainMessage)

	//
	// Check that the message was successfully relayed
	//
	log.Info("Checking the message was successfully relayed")
	delivered, err := teleporter.TeleporterMessenger(&l1BInfo).MessageReceived(
		&bind.CallOpts{},
		teleporterMessageID,
	)
	Expect(err).Should(BeNil())
	Expect(delivered).Should(BeTrue())

	//
	// Check that the message was not successfully executed
	//
	log.Info("Checking the message was not successfully executed")
	executionFailedEvent := utils.MustContainEvent(
		receipt, teleporter.TeleporterMessenger(&l1AInfo).ParseMessageExecutionFailed,
	)
	Expect(executionFailedEvent.MessageID).Should(Equal(receiveEvent.MessageID))

	//
	// Deploy the contract on L1 B
	//
	log.Info("Deploying the contract on L1 B")
	exampleMessengerContractB, L1BExampleMessenger := utils.DeployTestMessenger(
		ctx,
		deployerKey,
		deployerAddress,
		teleporter.TeleporterRegistryAddress(l1BInfo.BlockchainID),
		l1BInfo.EVMTestInfo,
	)

	// Confirm that it was deployed at the expected address
	Expect(exampleMessengerContractB).Should(Equal(destinationContractAddress))

	//
	// Call retryMessageExecution on L1 B
	//
	log.Info("Calling retryMessageExecution on L1 B")
	receipt = utils.RetryMessageExecutionAndWaitForAcceptance(
		ctx,
		l1AInfo.BlockchainID,
		teleporter.TeleporterMessenger(&l1BInfo),
		l1BInfo,
		receiveEvent.Message,
		fundedKey,
	)
	log.Info("Checking the message was successfully executed")
	messageExecutedEvent := utils.MustContainEvent(receipt, teleporter.TeleporterMessenger(&l1AInfo).ParseMessageExecuted)
	Expect(messageExecutedEvent.MessageID).Should(Equal(receiveEvent.MessageID))

	//
	// Verify we received the expected string
	//
	log.Info("Verifying we received the expected string")
	_, currMessage, err := L1BExampleMessenger.GetCurrentMessage(&bind.CallOpts{}, l1AInfo.BlockchainID)
	Expect(err).Should(BeNil())
	Expect(currMessage).Should(Equal(HELLO_WORLD))
}
