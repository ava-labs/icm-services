// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ava-labs/avalanchego/api/info"
	"github.com/ava-labs/avalanchego/graft/subnet-evm/plugin/evm"
	"github.com/ava-labs/avalanchego/message"
	"github.com/ava-labs/avalanchego/network/peer"
	"github.com/ava-labs/avalanchego/utils/constants"
	"github.com/ava-labs/avalanchego/utils/logging"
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
	sigAggMetricsPrefix         = "signature-aggregator"
	msgCreatorPrefix            = "msgcreator"
	timeoutManagerMetricsPrefix = "timeoutmanager"

	// The size of the FIFO cache for epoched validator sets
	// The Cache will store validator sets for the most recent N P-Chain heights.
	validatorSetCacheSize = 750

	apiReadHeaderTimeout = 10 * time.Second
	// A request body is at most api.MaxRequestBodySize, so a sender that has not delivered a whole
	// request within apiReadTimeout is dropped rather than holding its connection and buffered
	// bytes open, as is a keep-alive connection that stays idle for apiIdleTimeout.
	apiReadTimeout = 30 * time.Second
	apiIdleTimeout = 2 * time.Minute
	// The write deadline starts once a request's headers have been read, so it has to cover reading
	// the body and aggregating the signatures before any of the response is written. Aggregation is
	// allowed twice its timeout, because some of its steps, such as retrying connections to
	// validators, do not stop when the request's context expires. Past the deadline, a client that
	// does not read its response no longer holds the connection.
	apiWriteTimeout = apiReadTimeout + 2*utils.DefaultCreateSignedMessageTimeout
	// The most API connections held open at once. Further connections wait to be accepted until
	// one closes. The API shares the process's file descriptors and memory with the connections to
	// validators. Each open connection takes a descriptor and can carry a body of up to
	// api.MaxRequestBodySize, which takes about twice its size to decode, so at this limit request
	// bodies account for at most about 1 GiB.
	apiMaxConnections = 128
)

func main() {
	// Register all libevm extras in order to be able to get pre-compile information from the genesis block
	evm.RegisterAllLibEVMExtras()

	logger := logging.NewLogger(
		"signature-aggregator",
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
	// The app request network generates P2P networking logs that are verbose at the info level.
	// Unless the log level is debug or lower, set the network log level to error to avoid spamming the logs.
	// We do not collect metrics for the network.
	networkLogLevel := logging.Error
	if logLevel <= logging.Debug {
		networkLogLevel = logLevel
	}
	networkLogger := logging.NewLogger(
		"p2p-network",
		logging.NewWrappedCore(
			networkLogLevel,
			os.Stdout,
			logging.JSON.ConsoleEncoder(),
		),
	)

	registries, err := metricsServer.StartMetricsServer(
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

	var manuallyTrackedPeers []info.Peer
	for _, p := range cfg.ManuallyTrackedPeers {
		manuallyTrackedPeers = append(manuallyTrackedPeers, info.Peer{
			Info: peer.Info{
				PublicIP: p.GetIP(),
				ID:       p.GetID(),
			},
		})
	}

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

	healthCheckSubnets := cfg.GetTrackedSubnets().List()
	healthCheckSubnets = append(healthCheckSubnets, constants.PrimaryNetworkID)
	networkHealthcheckFunc := network.GetNetworkHealthFunc(healthCheckSubnets)
	healthcheck.HandleHealthCheckRequest(apiMux, networkHealthcheckFunc)

	errGroup.Go(func() error {
		httpServer := &http.Server{
			Addr:              fmt.Sprintf(":%d", cfg.APIPort),
			Handler:           apiMux,
			ReadHeaderTimeout: apiReadHeaderTimeout,
			ReadTimeout:       apiReadTimeout,
			WriteTimeout:      apiWriteTimeout,
			IdleTimeout:       apiIdleTimeout,
		}
		// Handle graceful shutdown
		go func() {
			<-ctx.Done()
			if err := httpServer.Shutdown(context.Background()); err != nil {
				logger.Error("Failed to shutdown server", zap.Error(err))
			}
		}()

		listener, err := utils.ListenWithConnLimit(httpServer.Addr, apiMaxConnections)
		if err != nil {
			return fmt.Errorf("Failed to start server: %w", err)
		}
		if err := httpServer.Serve(listener); err != nil && err != http.ErrServerClosed {
			return fmt.Errorf("Failed to start server: %w", err)
		}

		return nil
	})

	// Handle os signal
	go func() {
		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, os.Interrupt, syscall.SIGINT, syscall.SIGTERM)

		select {
		case sig := <-sigChan:
			logger.Info("Received os signal", zap.Stringer("signal", sig))
			// Cancel the parent context
			// This will cascade to errgroup context
			cancel()
		case <-ctx.Done():
		}
	}()

	logger.Info("Initialization complete")

	if err := errGroup.Wait(); err != nil {
		logger.Fatal("Exited with error", zap.Error(err))
		os.Exit(1)
	}

	logger.Info("Exited gracefully")
}

// buildConfig parses the flags and builds the config
// Errors here should call log.Fatalf to exit the program
// since these errors are prior to building the logger struct
func buildConfig() (*config.Config, error) {
	fs := config.BuildFlagSet()
	if err := fs.Parse(os.Args[1:]); err != nil {
		config.DisplayUsageText()
		return nil, fmt.Errorf("Failed to parse flags: %w", err)
	}

	displayVersion, err := fs.GetBool(config.VersionKey)
	if err != nil {
		return nil, fmt.Errorf("error reading flag: %s: %w", config.VersionKey, err)
	}
	if displayVersion {
		fmt.Printf("%s\n", version)
		os.Exit(0)
	}

	help, err := fs.GetBool(config.HelpKey)
	if err != nil {
		return nil, fmt.Errorf("error reading flag: %s: %w", config.HelpKey, err)
	}
	if help {
		config.DisplayUsageText()
		os.Exit(0)
	}
	v, err := config.BuildViper(fs)
	if err != nil {
		return nil, fmt.Errorf("couldn't configure flags: %w", err)
	}

	cfg, err := config.NewConfig(v)
	if err != nil {
		return nil, fmt.Errorf("couldn't build config: %w", err)
	}
	return &cfg, nil
}
