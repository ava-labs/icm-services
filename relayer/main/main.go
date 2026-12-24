// Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package main

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"github.com/ava-labs/avalanchego/graft/subnet-evm/plugin/evm"
	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/message"
	"github.com/ava-labs/avalanchego/utils/constants"
	"github.com/ava-labs/avalanchego/utils/logging"
	basecfg "github.com/ava-labs/icm-services/config"
	metricsServer "github.com/ava-labs/icm-services/metrics"
	"github.com/ava-labs/icm-services/peers"
	"github.com/ava-labs/icm-services/peers/clients"
	"github.com/ava-labs/icm-services/relayer"
	"github.com/ava-labs/icm-services/relayer/api"
	"github.com/ava-labs/icm-services/relayer/checkpoint"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/icm-services/relayer/database"
	"github.com/ava-labs/icm-services/relayer/validatorupdater"
	"github.com/ava-labs/icm-services/signature-aggregator/aggregator"
	sigAggMetrics "github.com/ava-labs/icm-services/signature-aggregator/metrics"
	"github.com/ava-labs/icm-services/utils"
	"github.com/ava-labs/icm-services/vms"
	"go.uber.org/atomic"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

var version = "v0.0.0-dev"

const (
	serviceName = "icm-relayer"

	relayerMetricsPrefix        = "app"
	peerNetworkMetricsPrefix    = "peers"
	msgCreatorMetricsPrefix     = "msgcreator"
	timeoutManagerMetricsPrefix = "timeoutmanager"

	// The size of the FIFO cache for epoched validator sets
	// The Cache will store validator sets for the most recent N P-Chain heights.
	validatorSetCacheSize = 100
)

func main() {
	// Register all libevm extras in order to be
	// able to get pre-compile information from the genesis block
	evm.RegisterAllLibEVMExtras()

	logger := logging.NewLogger(
		serviceName,
		logging.NewWrappedCore(
			logging.Info,
			os.Stdout,
			logging.JSON.ConsoleEncoder(),
		),
	)

	// logger.Fatal only logs at the fatal level. Unlike zap's Fatal it returns, so every use of
	// it in this file is followed by os.Exit.
	cfg, err := buildConfig()
	if err != nil {
		logger.Fatal("couldn't build config", zap.Error(err))
		os.Exit(1)
	}

	// Create parent context with cancel function
	parentCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Create errgroup with parent context
	errGroup, ctx := errgroup.WithContext(parentCtx)

	// Modify the default http.DefaultClient globally
	// TODO: Remove this temporary fix once the RPC clients used by the relayer
	// start accepting custom underlying http clients.
	{
		// Set the timeout conservatively to catch any potential cases where the context is not used
		// and the request hangs indefinitely.
		http.DefaultClient.Timeout = 2 * utils.DefaultRPCTimeout
		maxConns := 10_000
		http.DefaultClient.Transport = &http.Transport{
			MaxConnsPerHost:     maxConns,
			MaxIdleConns:        maxConns,
			MaxIdleConnsPerHost: maxConns,
			IdleConnTimeout:     0, // Unlimited since handled by context and timeout on the client level.
		}
	}

	logLevel, err := logging.ToLevel(cfg.LogLevel)
	if err != nil {
		logger.Error("error reading log level from config", zap.Error(err))
		os.Exit(1)
	}
	logger.SetLevel(logLevel)

	logger.Info("Initializing icm-relayer")

	// Initialize the Warp Config values and trackedSubnets by fetching via RPC
	// We do this here so that BuildConfig doesn't need to make RPC calls
	if err = cfg.Initialize(parentCtx); err != nil {
		logger.Fatal("couldn't initialize config", zap.Error(err))
		os.Exit(1)
	}

	logger.Info("Config", cfg.LogSafeField())

	// Initialize all destination clients
	logger.Info("Initializing destination clients")
	destinationClients, err := vms.CreateDestinationClients(logger, cfg)
	if err != nil {
		logger.Fatal("Failed to create destination clients", zap.Error(err))
		os.Exit(1)
	}

	// Initialize all source clients
	logger.Info("Initializing source clients")
	sourceClients, err := relayer.CreateSourceClients(ctx, logger, cfg)
	if err != nil {
		logger.Fatal("Failed to create source clients", zap.Error(err))
		os.Exit(1)
	}

	// Initialize metrics gathered through prometheus
	registries, err := metricsServer.StartMetricsServer(
		logger,
		cfg.MetricsPort,
		[]string{
			relayerMetricsPrefix,
			peerNetworkMetricsPrefix,
			msgCreatorMetricsPrefix,
			timeoutManagerMetricsPrefix,
		},
	)
	if err != nil {
		logger.Fatal("Failed to start metrics server", zap.Error(err))
		os.Exit(1)
	}
	relayerMetricsRegistry := registries[relayerMetricsPrefix]
	peerNetworkMetricsRegistry := registries[peerNetworkMetricsPrefix]
	msgCreatorMetricsRegistry := registries[msgCreatorMetricsPrefix]
	timeoutManagerMetricsRegistry := registries[timeoutManagerMetricsPrefix]

	// Initialize the global app request network
	logger.Info("Initializing app request network")
	networkLogger := peers.NewNetworkLogger(logLevel)

	// Initialize message creator passed down to relayers for creating app requests.
	// We do not collect metrics for the message creator.
	messageCreator, err := message.NewCreator(
		msgCreatorMetricsRegistry,
		constants.DefaultNetworkCompressionType,
		constants.DefaultNetworkMaximumInboundTimeout,
	)
	if err != nil {
		logger.Fatal("Failed to create message creator", zap.Error(err))
		os.Exit(1)
	}

	manuallyTrackedPeers := peers.InfoPeers(cfg.ManuallyTrackedPeers)

	network, err := peers.NewNetwork(
		ctx,
		networkLogger,
		relayerMetricsRegistry,
		peerNetworkMetricsRegistry,
		timeoutManagerMetricsRegistry,
		cfg.GetTrackedSubnets(),
		manuallyTrackedPeers,
		cfg,
		validatorSetCacheSize,
	)
	if err != nil {
		logger.Fatal("Failed to create app request network", zap.Error(err))
		os.Exit(1)
	}
	defer network.Shutdown()
	// Logged here rather than in NewNetwork, whose logger only emits errors unless log-level is debug.
	logger.Info("Network starting with NodeID", zap.Stringer("NodeID", network.NodeID()))

	err = relayer.InitializeConnectionsAndCheckStake(ctx, logger, network, cfg)
	if err != nil {
		logger.Fatal("Failed to initialize connections and check stake", zap.Error(err))
		os.Exit(1)
	}

	// Initialize the database
	db, err := database.NewDatabase(logger, cfg)
	if err != nil {
		logger.Fatal("Failed to create database", zap.Error(err))
		os.Exit(1)
	}
	defer db.Close()

	// Initialize the global write ticker
	ticker := utils.NewTicker(cfg.DBWriteIntervalSeconds)
	go ticker.Run(ctx)

	relayerHealth := createHealthTrackers(cfg)

	// Shared by the message handlers, the signature aggregator and the validator set updaters.
	pChainClient := clients.NewCanonicalValidatorClient(cfg.PChainAPI)

	messageHandlerFactories, err := relayer.CreateMessageHandlerFactories(
		cfg,
		pChainClient,
		sourceClients,
	)
	if err != nil {
		logger.Fatal("Failed to create message handler factories", zap.Error(err))
		os.Exit(1)
	}

	signatureAggregator, err := aggregator.NewSignatureAggregator(
		network,
		messageCreator,
		cfg.SignatureCacheSize,
		sigAggMetrics.NewSignatureAggregatorMetrics(
			relayerMetricsRegistry,
		),
		pChainClient,
		2*utils.DefaultAppRequestTimeout,
	)
	if err != nil {
		logger.Fatal("Failed to create signature aggregator", zap.Error(err))
		os.Exit(1)
	}

	// The network ID is only needed by the validator set updaters. It is fetched here, before
	// anything starts relaying, so that a failure ends startup like every other one does.
	merkleDeps := validatorupdater.MerkleSetUpdaterDeps{
		PChainClient:        pChainClient,
		SignatureAggregator: signatureAggregator,
	}
	if len(cfg.ExternalEVMDestinations) > 0 {
		merkleDeps.NetworkID, err = fetchNetworkID(ctx, cfg.InfoAPI)
		if err != nil {
			logger.Fatal("Failed to get network ID", zap.Error(err))
			os.Exit(1)
		}
	}

	// Limits the global number of messages that can be processed concurrently by the application
	// to avoid trying to issue too many requests at once.
	processMessageSemaphore := make(chan struct{}, cfg.MaxConcurrentMessages)

	applicationRelayers, minHeights, err := relayer.CreateApplicationRelayers(
		ctx,
		relayer.ApplicationRelayerDeps{
			Logger:                  logger,
			Metrics:                 relayer.NewApplicationRelayerMetrics(relayerMetricsRegistry),
			CheckpointMetrics:       checkpoint.NewCheckpointManagerMetrics(relayerMetricsRegistry),
			DB:                      db,
			Ticker:                  ticker,
			Config:                  cfg,
			SourceClients:           sourceClients,
			DestinationClients:      destinationClients,
			SignatureAggregator:     signatureAggregator,
			ProcessMessageSemaphore: processMessageSemaphore,
		},
	)
	if err != nil {
		logger.Fatal("Failed to create application relayers", zap.Error(err))
		os.Exit(1)
	}
	messageCoordinator := relayer.NewMessageCoordinator(
		logger,
		messageHandlerFactories,
		applicationRelayers,
		sourceClients,
	)

	networkHealthFunc := network.GetNetworkHealthFunc(cfg.GetTrackedSubnets().List())

	// The API endpoints are registered on a dedicated mux, rather than http.DefaultServeMux,
	// so that they are only reachable on the API port and not on the metrics port.
	apiMux := http.NewServeMux()

	// Each Listener goroutine will have an atomic bool that it can set to false to indicate an unrecoverable error
	api.HandleHealthCheck(apiMux, logger, relayerHealth, networkHealthFunc)
	api.HandleRelay(apiMux, logger, messageCoordinator)
	api.HandleRelayMessage(apiMux, logger, messageCoordinator)

	errGroup.Go(func() error {
		return utils.ServeAPI(ctx, logger, cfg.APIPort, apiMux, utils.APILimits{})
	})

	// Create listeners for each of the subnets configured as a source
	for _, sourceBlockchain := range cfg.SourceBlockchains {
		for _, protocol := range sourceBlockchain.Protocols() {
			if !protocol.HasListener() {
				continue
			}
			// errgroup will cancel the context when the first goroutine returns an error
			errGroup.Go(func() error {
				// runListener runs until it errors or the context is canceled by another goroutine
				return relayer.RunListener(
					ctx,
					logger,
					protocol,
					*sourceBlockchain,
					sourceClients[sourceBlockchain.GetBlockchainID()],
					relayerHealth[sourceBlockchain.GetBlockchainID()],
					minHeights[sourceBlockchain.GetBlockchainID()],
					messageCoordinator,
					cfg.MaxConcurrentMessages,
				)
			})
		}
	}

	// Start validator set updaters for configured external EVM destinations
	for _, extDest := range cfg.ExternalEVMDestinations {
		errGroup.Go(func() error {
			updater, err := validatorupdater.NewMerkleSetUpdaterForDestination(ctx, logger, merkleDeps, extDest)
			if err != nil {
				return err
			}
			return updater.Start(ctx)
		})
	}

	// Start consensus updaters for configured ZK adapters
	for _, zkCfg := range cfg.ZKConsensusUpdaters {
		errGroup.Go(func() error {
			updater, err := validatorupdater.NewConsensusUpdaterForConfig(ctx, logger, zkCfg)
			if err != nil {
				return err
			}
			return updater.Start(ctx)
		})
	}

	// Handle os signal by cancelling the parent context, which cascades to the errgroup context
	utils.CancelOnSignal(ctx, logger, cancel)

	logger.Info("Initialization complete")
	if err := errGroup.Wait(); err != nil {
		logger.Fatal("Relayer exiting with error.", zap.Error(err))
		os.Exit(1)
	}

	logger.Info("Relayer exited gracefully")
}

// buildConfig parses the flags and builds the config
func buildConfig() (*config.Config, error) {
	v, err := basecfg.BuildViperFromArgs(serviceName, version, config.UsageText, os.Args[1:])
	if err != nil {
		return nil, err
	}

	cfg, err := config.NewConfig(v)
	if err != nil {
		return nil, fmt.Errorf("couldn't build config: %w", err)
	}
	return &cfg, nil
}

func createHealthTrackers(cfg *config.Config) map[ids.ID]*atomic.Bool {
	healthTrackers := make(map[ids.ID]*atomic.Bool, len(cfg.SourceBlockchains))
	for _, sourceBlockchain := range cfg.SourceBlockchains {
		healthTrackers[sourceBlockchain.GetBlockchainID()] = atomic.NewBool(true)
	}
	return healthTrackers
}

// fetchNetworkID asks the info API for the network ID, sending the configured headers and query
// params. The query params may hold credentials and are part of the request URL, which a failed
// request reports in its error, so they are redacted from returned errors.
func fetchNetworkID(ctx context.Context, infoAPI *basecfg.APIConfig) (uint32, error) {
	infoClient, err := clients.NewInfoAPI(infoAPI)
	if err != nil {
		return 0, fmt.Errorf("failed to create info API client: %w", config.RedactURLError(err))
	}
	networkID, err := infoClient.GetNetworkID(ctx)
	if err != nil {
		return 0, config.RedactURLError(err)
	}
	return networkID, nil
}
