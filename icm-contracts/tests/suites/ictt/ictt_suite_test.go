package ictt_test

import (
	"context"
	"encoding/json"
	"flag"
	"io/fs"
	"os"
	"testing"
	"time"

	"github.com/ava-labs/avalanchego/tests/fixture/e2e"
	icttFlows "github.com/ava-labs/icm-services/icm-contracts/tests/flows/ictt"
	localnetwork "github.com/ava-labs/icm-services/icm-contracts/tests/network"
	"github.com/ava-labs/icm-services/icm-contracts/tests/utils"
	"github.com/ava-labs/icm-services/log"
	"github.com/ava-labs/libevm/common"
	"github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const (
	warpGenesisTemplateFile = "./tests/utils/warp-genesis-template.json"

	icttLabel              = "ICTT"
	erc20TokenHomeLabel    = "ERC20TokenHome"
	erc20TokenRemoteLabel  = "ERC20TokenRemote"
	nativeTokenHomeLabel   = "NativeTokenHome"
	nativeTokenRemoteLabel = "NativeTokenRemote"
	multiHopLabel          = "MultiHop"
	sendAndCallLabel       = "SendAndCall"
	registrationLabel      = "Registration"
	upgradabilityLabel     = "upgradability"

	teleporterRegistryAddressFile = "TeleporterRegistryAddress.json"
)

var (
	localNetworkInstance *localnetwork.LocalAvalancheNetwork
	teleporterInfo       utils.TeleporterTestInfo
	e2eFlags             *e2e.FlagVars
)

func TestMain(m *testing.M) {
	e2eFlags = e2e.RegisterFlags()
	flag.Parse()
	os.Exit(m.Run())
}

func TestICTT(t *testing.T) {
	if os.Getenv("RUN_E2E") == "" {
		t.Skip("Environment variable RUN_E2E not set; skipping E2E tests")
	}

	RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "ICTT e2e test")
}

// Define the Teleporter before and after suite functions.
var _ = ginkgo.BeforeSuite(func(ctx context.Context) {
	teleporterContractAddress,
		teleporterDeployerAddress,
		teleporterDeployedByteCode := utils.TeleporterDeploymentValues()

	teleporterDeployerTransaction := utils.TeleporterDeployerTransaction()

	// Create the local network instance
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	localNetworkInstance = localnetwork.NewLocalAvalancheNetwork(
		ctx,
		"teleporter-test-local-network",
		warpGenesisTemplateFile,
		[]localnetwork.L1Spec{
			{
				Name:                       "A",
				EVMChainID:                 12345,
				TeleporterContractAddress:  teleporterContractAddress,
				TeleporterDeployedBytecode: teleporterDeployedByteCode,
				TeleporterDeployerAddress:  teleporterDeployerAddress,
				NodeCount:                  2,
			},
			{
				Name:                       "B",
				EVMChainID:                 54321,
				TeleporterContractAddress:  teleporterContractAddress,
				TeleporterDeployedBytecode: teleporterDeployedByteCode,
				TeleporterDeployerAddress:  teleporterDeployerAddress,
				NodeCount:                  2,
			},
		},
		2,
		2,
		e2eFlags,
	)
	teleporterInfo = localnetwork.NewTeleporterTestInfo(localNetworkInstance)
	log.Info("Started local network")

	// Only need to deploy Teleporter on the C-Chain since it is included in the genesis of the L1 chains.
	_, fundedKey := localNetworkInstance.GetFundedAccountInfo()

	if e2eFlags.NetworkDir() == "" {
		primaryNetworkInfo := localNetworkInstance.GetPrimaryNetworkInfo()
		// Only deploy Teleporter if we are not reusing an existing network
		utils.DeployWithNicksMethod(
			ctx,
			&primaryNetworkInfo,
			teleporterDeployerTransaction,
			teleporterDeployerAddress,
			teleporterContractAddress,
			fundedKey,
		)

		for _, l1 := range localNetworkInstance.GetAllL1Infos() {
			teleporterInfo.SetTeleporter(teleporterContractAddress, l1.BlockchainID)
			teleporterInfo.DeployTeleporterRegistry(ctx, &l1, fundedKey)
		}

		jsonData, err := json.Marshal(teleporterInfo.StringifyRegistryAddresses())
		Expect(err).Should(BeNil())
		err = os.WriteFile(teleporterRegistryAddressFile, jsonData, fs.ModePerm)
		Expect(err).Should(BeNil())

	} else {
		// Read the Teleporter registry address from the file
		registryAddresseses := make(map[string]string)
		data, err := os.ReadFile(teleporterRegistryAddressFile)
		Expect(err).Should(BeNil())
		err = json.Unmarshal(data, &registryAddresseses)
		Expect(err).Should(BeNil())

		for _, l1 := range localNetworkInstance.GetAllL1Infos() {
			teleporterInfo.SetTeleporter(teleporterContractAddress, l1.BlockchainID)
			teleporterInfo.SetTeleporterRegistry(
				common.HexToAddress(registryAddresseses[l1.BlockchainID.Hex()]),
				l1.BlockchainID,
			)
		}
	}

})

var _ = ginkgo.AfterSuite(func() {
	localNetworkInstance.TearDownNetwork()
	localNetworkInstance = nil
})

var _ = ginkgo.Describe("[ICTT integration tests]", func() {
	// ICTT tests
	ginkgo.It("Transfer an ERC20 token between two L1s",
		ginkgo.Label(icttLabel, erc20TokenHomeLabel, erc20TokenRemoteLabel),
		func(ctx context.Context) {
			icttFlows.TokenTransfer(
				ctx, localNetworkInstance, teleporterInfo, icttFlows.ERC20Token, icttFlows.ERC20Token,
			)
		})
	ginkgo.It("Transfer a native token to an ERC20 token",
		ginkgo.Label(icttLabel, nativeTokenHomeLabel, erc20TokenRemoteLabel),
		func(ctx context.Context) {
			icttFlows.TokenTransfer(
				ctx, localNetworkInstance, teleporterInfo, icttFlows.NativeToken, icttFlows.ERC20Token,
			)
		})
	ginkgo.It("Transfer a native token to a native token",
		ginkgo.Label(icttLabel, nativeTokenHomeLabel, nativeTokenRemoteLabel),
		func(ctx context.Context) {
			icttFlows.TokenTransfer(
				ctx, localNetworkInstance, teleporterInfo, icttFlows.NativeToken, icttFlows.NativeToken,
			)
		})
	ginkgo.It("Transfer an ERC20 token with ERC20TokenHome multi-hop",
		ginkgo.Label(icttLabel, erc20TokenHomeLabel, erc20TokenRemoteLabel, multiHopLabel),
		func(ctx context.Context) {
			icttFlows.TokenTransferMultiHop(
				ctx, localNetworkInstance, teleporterInfo, icttFlows.ERC20Token, icttFlows.ERC20Token,
			)
		})
	ginkgo.It("Transfer a native token with NativeTokenHome multi-hop",
		ginkgo.Label(icttLabel, nativeTokenHomeLabel, erc20TokenRemoteLabel, multiHopLabel),
		func(ctx context.Context) {
			icttFlows.TokenTransferMultiHop(
				ctx, localNetworkInstance, teleporterInfo, icttFlows.NativeToken, icttFlows.ERC20Token,
			)
		})
	ginkgo.It("Transfer an ERC20 token to a native token",
		ginkgo.Label(icttLabel, erc20TokenHomeLabel, nativeTokenRemoteLabel),
		func(ctx context.Context) {
			icttFlows.TokenTransfer(
				ctx, localNetworkInstance, teleporterInfo, icttFlows.ERC20Token, icttFlows.NativeToken,
			)
		})
	ginkgo.It("Transfer a native token with ERC20TokenHome multi-hop",
		ginkgo.Label(icttLabel, erc20TokenHomeLabel, nativeTokenRemoteLabel, multiHopLabel),
		func(ctx context.Context) {
			icttFlows.TokenTransferMultiHop(
				ctx, localNetworkInstance, teleporterInfo, icttFlows.ERC20Token, icttFlows.NativeToken,
			)
		})
	ginkgo.It("Transfer a native token to a native token multi-hop",
		ginkgo.Label(icttLabel, nativeTokenHomeLabel, nativeTokenRemoteLabel, multiHopLabel),
		func(ctx context.Context) {
			icttFlows.TokenTransferMultiHop(
				ctx, localNetworkInstance, teleporterInfo, icttFlows.NativeToken, icttFlows.NativeToken,
			)
		})
	ginkgo.It("Transfer an ERC20 token using sendAndCall",
		ginkgo.Label(icttLabel, erc20TokenHomeLabel, erc20TokenRemoteLabel, sendAndCallLabel),
		func(ctx context.Context) {
			icttFlows.ERC20TokenHomeERC20TokenRemoteSendAndCall(ctx, localNetworkInstance, teleporterInfo)
		})
	ginkgo.It("Registration and collateral checks",
		ginkgo.Label(icttLabel, erc20TokenHomeLabel, nativeTokenRemoteLabel, registrationLabel),
		func(ctx context.Context) {
			icttFlows.RegistrationAndCollateralCheck(ctx, localNetworkInstance, teleporterInfo)
		})
	ginkgo.It("Transparent proxy upgrade",
		ginkgo.Label(icttLabel, erc20TokenHomeLabel, erc20TokenRemoteLabel, upgradabilityLabel),
		func(ctx context.Context) {
			icttFlows.TransparentUpgradeableProxy(ctx, localNetworkInstance, teleporterInfo)
		})
})
