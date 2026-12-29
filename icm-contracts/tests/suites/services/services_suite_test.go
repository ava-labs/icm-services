// Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package services_test

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/ava-labs/avalanchego/tests/fixture/e2e"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/avalanchego/utils/units"
	servicesFlows "github.com/ava-labs/icm-services/icm-contracts/tests/flows/services"
	"github.com/ava-labs/icm-services/icm-contracts/tests/network"
	"github.com/ava-labs/icm-services/icm-contracts/tests/utils"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/ginkgo/v2/types"
	. "github.com/onsi/gomega"
	"go.uber.org/zap"
)

const (
	warpGenesisTemplateFile = "./tests/utils/warp-genesis-template.json"
	servicesLabel           = "ICMServices"
	// CI runs this suite as two jobs, one per label below. ethereumLabel marks the specs that
	// use the local Ethereum network, which needs geth; avalancheLabel marks all the others.
	avalancheLabel            = "Avalanche"
	ethereumLabel             = "Ethereum"
	minimumL1ValidatorBalance = 2048 * units.NanoAvax
	defaultBalance            = 100 * units.Avax
)

var (
	log logging.Logger

	localNetworkInstance         *network.LocalAvalancheNetwork
	localEthereumNetworkInstance *network.LocalEthereumNetwork
	teleporterInfo               utils.TeleporterTestInfo

	e2eFlags *e2e.FlagVars
)

func TestMain(m *testing.M) {
	e2eFlags = e2e.RegisterFlags()
	flag.Parse()
	os.Exit(m.Run())
}

func TestServices(t *testing.T) {
	// Handle SIGINT and SIGTERM signals.
	signalChan := make(chan os.Signal, 2)
	signal.Notify(signalChan, os.Interrupt, syscall.SIGTERM)
	go func() {
		sig := <-signalChan
		fmt.Printf("Caught signal %s: Shutting down...\n", sig)
		cleanup()
		os.Exit(1)
	}()

	if os.Getenv("RUN_E2E") == "" {
		t.Skip("Environment variable RUN_E2E not set; skipping E2E tests")
	}

	RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Relayer e2e test")
}

// Define the Relayer before and after suite functions.
var _ = ginkgo.BeforeSuite(func(ctx context.Context) {
	log = logging.NewLogger(
		"signature-aggregator",
		logging.NewWrappedCore(
			logging.Info,
			os.Stdout,
			logging.JSON.ConsoleEncoder(),
		),
	)

	log.Info("Building all ICM service executables")
	utils.BuildAllExecutables(ctx, log)

	teleporterContractAddress,
		teleporterDeployerAddress,
		teleporterDeployedByteCode := utils.TeleporterDeploymentValues()

	teleporterDeployerTransaction := utils.TeleporterDeployerTransaction()

	networkStartCtx, networkStartCancel := context.WithTimeout(ctx, 240*2*time.Second)
	defer networkStartCancel()
	localNetworkInstance = network.NewLocalAvalancheNetwork(
		networkStartCtx,
		"icm-off-chain-services-e2e-test",
		warpGenesisTemplateFile,
		[]network.L1Spec{
			{
				Name:                         "A",
				EVMChainID:                   12345,
				TeleporterContractAddress:    teleporterContractAddress,
				TeleporterDeployedBytecode:   teleporterDeployedByteCode,
				TeleporterDeployerAddress:    teleporterDeployerAddress,
				NodeCount:                    2,
				RequirePrimaryNetworkSigners: true,
			},
			{
				Name:                         "B",
				EVMChainID:                   54321,
				TeleporterContractAddress:    teleporterContractAddress,
				TeleporterDeployedBytecode:   teleporterDeployedByteCode,
				TeleporterDeployerAddress:    teleporterDeployerAddress,
				NodeCount:                    2,
				RequirePrimaryNetworkSigners: true,
			}, {
				Name:                         "C",
				EVMChainID:                   11223,
				TeleporterContractAddress:    teleporterContractAddress,
				TeleporterDeployedBytecode:   teleporterDeployedByteCode,
				TeleporterDeployerAddress:    teleporterDeployerAddress,
				NodeCount:                    2,
				RequirePrimaryNetworkSigners: true,
			},
		},
		6,
		17,
		e2eFlags,
	)

	// Only need to deploy Teleporter on the C-Chain since it is included in the genesis of the L1 chains.
	_, fundedKey := localNetworkInstance.GetFundedAccountInfo()
	primaryNetworkInfo := localNetworkInstance.GetPrimaryNetworkInfo()
	utils.DeployWithNicksMethod(
		networkStartCtx,
		&primaryNetworkInfo,
		teleporterDeployerTransaction,
		teleporterDeployerAddress,
		teleporterContractAddress,
		fundedKey,
	)

	teleporterInfo = network.NewTeleporterTestInfo(localNetworkInstance)
	// Deploy the Teleporter registry contracts to all subnets and the C-Chain.
	for _, subnet := range localNetworkInstance.GetAllL1Infos() {
		teleporterInfo.SetTeleporter(teleporterContractAddress, subnet.BlockchainID)
		teleporterInfo.DeployTeleporterRegistry(ctx, &subnet, fundedKey)
	}

	// Convert L1s A and B to sovereign L1s with 4 validators each
	for _, subnet := range localNetworkInstance.GetL1Infos()[:2] {
		localNetworkInstance.ConvertSubnet(
			networkStartCtx,
			subnet,
			utils.PoAValidatorManager,
			[]uint64{units.Schmeckle, units.Schmeckle, units.Schmeckle, units.Schmeckle},
			[]uint64{defaultBalance, defaultBalance, defaultBalance, minimumL1ValidatorBalance - 1},
			fundedKey,
			false,
		)
	}
	// Convert L1 C with 10 validators for MerkleUpdater
	localNetworkInstance.ConvertSubnet(
		networkStartCtx,
		localNetworkInstance.GetL1Infos()[2],
		utils.PoAValidatorManager,
		[]uint64{
			units.Schmeckle, units.Schmeckle, units.Schmeckle, units.Schmeckle, units.Schmeckle,
			units.Schmeckle, units.Schmeckle, units.Schmeckle, units.Schmeckle, units.Schmeckle,
		},
		[]uint64{
			defaultBalance, defaultBalance, defaultBalance, defaultBalance, defaultBalance,
			defaultBalance, defaultBalance, defaultBalance, defaultBalance, defaultBalance,
		},
		fundedKey,
		false,
	)

	// Restart the network to attempt to refresh TLS connections
	networkRestartCtx, cancel := context.WithTimeout(ctx, time.Duration(60*len(localNetworkInstance.Nodes))*time.Second)
	defer cancel()

	err := localNetworkInstance.Restart(networkRestartCtx)
	Expect(err).Should(BeNil())

	log.Info("Set up ginkgo before suite")

	ginkgo.AddReportEntry(
		"network directory with node logs & configs; useful in the case of failures",
		localNetworkInstance.Dir(),
		ginkgo.ReportEntryVisibilityFailureOrVerbose,
	)
})

// ethereumNetwork returns the local Ethereum network, starting it on first use. A run that
// selects no Ethereum spec therefore never starts it and does not need geth.
func ethereumNetwork(ctx context.Context) *network.LocalEthereumNetwork {
	if localEthereumNetworkInstance == nil {
		localEthereumNetworkInstance = network.StartLocalEthereumNetwork(ctx)
		log.Info("Started local Ethereum network", zap.Any("chainID", localEthereumNetworkInstance.ChainID))
	}
	return localEthereumNetworkInstance
}

// Each CI job selects specs by one of the two labels, so a spec with neither would never run
// there. This fails the suite, in either job, when such a spec exists.
var _ = ginkgo.ReportAfterSuite("Every spec belongs to one CI job", func(report ginkgo.Report) {
	for _, spec := range report.SpecReports {
		if spec.LeafNodeType != types.NodeTypeIt {
			continue
		}
		labels := spec.Labels()
		Expect(slices.Contains(labels, avalancheLabel) != slices.Contains(labels, ethereumLabel)).Should(
			BeTrue(),
			"spec %q must have exactly one of the labels %q and %q",
			spec.LeafNodeText, avalancheLabel, ethereumLabel,
		)
	}
})

func cleanup() {
	if localEthereumNetworkInstance != nil {
		localEthereumNetworkInstance.TearDownNetwork()
		localEthereumNetworkInstance = nil
	}
	if localNetworkInstance != nil {
		localNetworkInstance.TearDownNetwork()
		localNetworkInstance = nil
	}
}

var _ = ginkgo.AfterSuite(cleanup)

var _ = ginkgo.Describe("[ICM Relayer & Signature Aggregator Integration Tests", func() {
	ginkgo.It("Basic Relay",
		ginkgo.Label(servicesLabel, avalancheLabel),
		func(ctx context.Context) {
			servicesFlows.BasicRelay(ctx, log, localNetworkInstance, teleporterInfo)
		})
	ginkgo.It("Manually Provided Message",
		ginkgo.Label(servicesLabel, avalancheLabel),
		func(ctx context.Context) {
			servicesFlows.ManualMessage(ctx, log, localNetworkInstance, teleporterInfo)
		})
	ginkgo.It("Shared Database",
		ginkgo.Label(servicesLabel, avalancheLabel),
		func(ctx context.Context) {
			servicesFlows.SharedDatabaseAccess(ctx, log, localNetworkInstance, teleporterInfo)
		})
	ginkgo.It("Allowed Addresses",
		ginkgo.Label(servicesLabel, avalancheLabel),
		func(ctx context.Context) {
			servicesFlows.AllowedAddresses(ctx, log, localNetworkInstance, teleporterInfo)
		})
	ginkgo.It("Batch Message",
		ginkgo.Label(servicesLabel, avalancheLabel),
		func(ctx context.Context) {
			servicesFlows.BatchRelay(ctx, log, localNetworkInstance, teleporterInfo)
		})
	ginkgo.It("Relay Message API",
		ginkgo.Label(servicesLabel, avalancheLabel),
		func(ctx context.Context) {
			servicesFlows.RelayMessageAPI(ctx, log, localNetworkInstance, teleporterInfo)
		})
	ginkgo.It("Signature Aggregator",
		ginkgo.Label(servicesLabel, avalancheLabel),
		func(ctx context.Context) {
			servicesFlows.SignatureAggregatorAPI(ctx, log, localNetworkInstance, teleporterInfo)
		})
	ginkgo.It("Signature Aggregator Epoch Validators",
		ginkgo.Label(servicesLabel, avalancheLabel),
		func(ctx context.Context) {
			servicesFlows.SignatureAggregatorEpochAPI(ctx, log, localNetworkInstance, teleporterInfo)
		})
	ginkgo.It("MerkleUpdater",
		ginkgo.Label(servicesLabel, ethereumLabel),
		func(ctx context.Context) {
			servicesFlows.MerkleUpdater(ctx, log, localNetworkInstance, ethereumNetwork(ctx), teleporterInfo)
		})
	ginkgo.It("MerkleMessageRelay",
		ginkgo.Label(servicesLabel, ethereumLabel),
		func(ctx context.Context) {
			servicesFlows.MerkleMessageRelay(ctx, log, localNetworkInstance, ethereumNetwork(ctx), teleporterInfo)
		})
	ginkgo.It("ZKMessageRelay",
		ginkgo.Label(servicesLabel, ethereumLabel),
		func(ctx context.Context) {
			servicesFlows.ZKMessageRelay(ctx, log, localNetworkInstance, ethereumNetwork(ctx), teleporterInfo)
		})
	// ValidatorsOnlyNetwork runs last: it puts a subnet in validator-only mode, so any following
	// test that dials all L1s (e.g. GetL1Infos) would fail until nodes are restarted with the
	// normal chain config again. Running this spec last avoids that extra restore/restart pass for
	// the rest of the suite—less code to depend on and a shorter total run than cycling nodes
	// back for more tests.
	ginkgo.It("Validators Only Network",
		ginkgo.Label(servicesLabel, avalancheLabel),
		func(ctx context.Context) {
			servicesFlows.ValidatorsOnlyNetwork(ctx, log, localNetworkInstance, teleporterInfo)
		})
})
