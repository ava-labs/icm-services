// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package main

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"

	"github.com/ava-labs/avalanchego/graft/subnet-evm/plugin/evm"
	"github.com/ava-labs/avalanchego/message"
	"github.com/ava-labs/avalanchego/utils/constants"
	"github.com/ava-labs/avalanchego/utils/logging"
	basecfg "github.com/ava-labs/icm-services/config"
	metricsServer "github.com/ava-labs/icm-services/metrics"
	"github.com/ava-labs/icm-services/peers"
	"github.com/ava-labs/icm-services/peers/clients"
	"github.com/ava-labs/icm-services/signature-aggregator/aggregator"
	"github.com/ava-labs/icm-services/signature-aggregator/api"
	"github.com/ava-labs/icm-services/signature-aggregator/config"
	"github.com/ava-labs/icm-services/signature-aggregator/healthcheck"
	"github.com/ava-labs/icm-services/signature-aggregator/metrics"
	"github.com/ava-labs/icm-services/utils"
	"github.com/prometheus/client_golang/prometheus"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

var version = "v0.0.0-dev"

const (
	serviceName = "signature-aggregator"

	sigAggMetricsPrefix         = "signature-aggregator"
	msgCreatorPrefix            = "msgcreator"
	timeoutManagerMetricsPrefix = "timeoutmanager"

	// The size of the FIFO cache for epoched validator sets
	// The Cache will store validator sets for the most recent N P-Chain heights.
	validatorSetCacheSize = 750

	// The write deadline starts once a request's headers have been read, so it has to cover reading
	// the body and aggregating the signatures before any of the response is written. Aggregation is
	// allowed twice its timeout, because some of its steps, such as a fetch of L1 validator
	// balances that requests share, do not stop when the request's context expires. Past the
	// deadline, a client that does not read its response no longer holds the connection.
	apiWriteTimeout = utils.APIReadTimeout + 2*utils.DefaultCreateSignedMessageTimeout
	// The most API connections held open at once. They are shared between clients, so that one
	// client cannot hold them all (see utils.ListenWithConnLimit). The API shares the process's
	// file descriptors and memory with the connections to validators. Each open connection takes a
	// descriptor and can carry a body of up to api.MaxRequestBodySize, which takes about twice its
	// size to decode, so at this limit request bodies account for at most about 1 GiB. Requests
	// whose connections were closed in favor of other clients can account for as much again
	// until they return.
	apiMaxConnections = 128
)

func main() {
	// Register all libevm extras in order to be able to get pre-compile information from the genesis block
	evm.RegisterAllLibEVMExtras()

	logger := logging.NewLogger(
		serviceName,
		logging.NewWrappedCore(
			logging.Info,
			os.Stdout,
			logging.JSON.ConsoleEncoder(),
		),
	)

	cfg, err := buildConfig()
	if err != nil {
		logger.Fatal("couldn't build config", zap.Error(err))
		os.Exit(1)
	}

	logLevel, err := logging.ToLevel(cfg.LogLevel)
	if err != nil {
		logger.Fatal("error reading log level from config", zap.Error(err))
		os.Exit(1)
	}
	logger.SetLevel(logLevel)

	logger.Info("Initializing signature-aggregator")

	// Initialize the global app request network
	logger.Info("Initializing app request network")
	networkLogger := peers.NewNetworkLogger(logLevel)

	registries, metricsMux, err := metricsServer.StartMetricsServerWithMux(
		logger,
		cfg.MetricsPort,
		[]string{
			sigAggMetricsPrefix,
			msgCreatorPrefix,
			timeoutManagerMetricsPrefix,
		},
	)
	if err != nil {
		logger.Fatal("Failed to start metrics server", zap.Error(err))
		os.Exit(1)
	}

	// Initialize message creator passed down to relayers for creating app requests.
	// We do not collect metrics for the message creator.
	messageCreator, err := message.NewCreator(
		registries[msgCreatorPrefix],
		constants.DefaultNetworkCompressionType,
		constants.DefaultNetworkMaximumInboundTimeout,
	)
	if err != nil {
		logger.Fatal("Failed to create message creator", zap.Error(err))
		os.Exit(1)
	}

	manuallyTrackedPeers := peers.InfoPeers(cfg.ManuallyTrackedPeers)

	// Create parent context with cancel function
	parentCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Create errgroup with parent context
	errGroup, ctx := errgroup.WithContext(parentCtx)

	// Clamp the validator set cache size based on the max lookback if set. This will prevent thrashing the cache.
	var vdrCacheSize uint64
	if cfg.MaxPChainLookback > 0 && uint64(cfg.MaxPChainLookback) < validatorSetCacheSize {
		vdrCacheSize = uint64(cfg.MaxPChainLookback)
	} else {
		vdrCacheSize = validatorSetCacheSize
	}

	network, err := peers.NewNetwork(
		ctx,
		networkLogger,
		prometheus.DefaultRegisterer,
		prometheus.DefaultRegisterer,
		registries[timeoutManagerMetricsPrefix],
		cfg.GetTrackedSubnets(),
		manuallyTrackedPeers,
		cfg,
		vdrCacheSize,
	)
	if err != nil {
		logger.Fatal("Failed to create app request network", zap.Error(err))
		os.Exit(1)
	}
	defer network.Shutdown()
	// Logged here rather than in NewNetwork, whose logger only emits errors unless log-level is debug.
	logger.Info("Network starting with NodeID", zap.Stringer("NodeID", network.NodeID()))

	go network.StartCacheValidatorSets(ctx)

	metricsInstance := metrics.NewSignatureAggregatorMetrics(registries[sigAggMetricsPrefix])

	signatureAggregator, err := aggregator.NewSignatureAggregator(
		network,
		messageCreator,
		cfg.SignatureCacheSize,
		metricsInstance,
		clients.NewCanonicalValidatorClient(cfg.PChainAPI),
		2*utils.DefaultAppRequestTimeout,
	)
	if err != nil {
		logger.Fatal("Failed to create signature aggregator", zap.Error(err))
		os.Exit(1)
	}

	// The API endpoints are registered on a dedicated mux, rather than http.DefaultServeMux,
	// so that they are only reachable on the API port and not on the metrics port.
	apiMux := http.NewServeMux()

	api.HandleAggregateSignaturesByRawMsgRequest(
		apiMux,
		logger,
		metricsInstance,
		signatureAggregator,
	)

	// A set, because the tracked subnets may already contain the Primary Network.
	healthCheckSubnets := maps.Clone(cfg.GetTrackedSubnets())
	healthCheckSubnets.Add(constants.PrimaryNetworkID)
	networkHealthcheckFunc := network.GetNetworkHealthFunc(healthCheckSubnets.List())
	healthcheck.HandleHealthCheckRequest(apiMux, networkHealthcheckFunc)
	// The API's clients can take all of its connections, and a health check that went unanswered
	// then would report a healthy service as down. So the health check is also served on the
	// metrics port, whose connections the API's clients cannot take.
	healthcheck.HandleHealthCheckRequest(metricsMux, networkHealthcheckFunc)

	errGroup.Go(func() error {
		return utils.ServeAPI(ctx, logger, cfg.APIPort, apiMux, utils.APILimits{
			MaxConnections: apiMaxConnections,
			WriteTimeout:   apiWriteTimeout,
		})
	})

	// Handle os signal by cancelling the parent context, which cascades to the errgroup context
	utils.CancelOnSignal(ctx, logger, cancel)

	logger.Info("Initialization complete")

	if err := errGroup.Wait(); err != nil {
		logger.Fatal("Exited with error", zap.Error(err))
		os.Exit(1)
	}

	logger.Info("Exited gracefully")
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
