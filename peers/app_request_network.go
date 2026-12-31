// Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

//go:generate go run go.uber.org/mock/mockgen -destination=./avago_mocks/mock_network.go -package=avago_mocks github.com/ava-labs/avalanchego/network Network

package peers

import (
	"context"
	"crypto"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/ava-labs/avalanchego/api/info"
	"github.com/ava-labs/avalanchego/graft/subnet-evm/precompile/contracts/warp"
	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/message"
	"github.com/ava-labs/avalanchego/network"
	"github.com/ava-labs/avalanchego/network/peer"
	"github.com/ava-labs/avalanchego/snow/engine/common"
	snowVdrs "github.com/ava-labs/avalanchego/snow/validators"
	"github.com/ava-labs/avalanchego/staking"
	"github.com/ava-labs/avalanchego/subnets"
	"github.com/ava-labs/avalanchego/utils/constants"
	"github.com/ava-labs/avalanchego/utils/linked"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/avalanchego/utils/sampler"
	"github.com/ava-labs/avalanchego/utils/set"
	pchainapi "github.com/ava-labs/avalanchego/vms/platformvm/api"
	avalancheWarp "github.com/ava-labs/avalanchego/vms/platformvm/warp"
	"github.com/ava-labs/icm-services/peers/clients"
	"github.com/ava-labs/icm-services/utils"
	"github.com/prometheus/client_golang/prometheus"
	"go.uber.org/zap"
)

const (
	ValidatorPreFetchPeriod = time.Second * 5
	NumBootstrapNodes       = 5
	// Maximum number of subnets that can be tracked by the app request network
	// This value is defined in avalanchego peers package
	// TODO: use the avalanchego constant when it is exported
	maxNumSubnets = 16
)

var (
	ErrNotEnoughConnectedStake = errors.New("failed to connect to a threshold of stake")
	errTrackingTooManySubnets  = fmt.Errorf("cannot track more than %d subnets", maxNumSubnets)
)

type AppRequestNetwork struct {
	network network.Network
	nodeID  ids.NodeID
	handler *RelayerExternalHandler
	logger  logging.Logger

	// The set of subnetIDs to track, besides the Primary Network. Access must be protected
	// by the trackedSubnetsLock
	trackedSubnets set.Set[ids.ID]
	// invariant: members of lruSubnets should always be exactly the same as trackedSubnets
	// and the size of lruSubnets should be less than or equal to maxNumSubnets
	lruSubnets         *linked.Hashmap[ids.ID, interface{}]
	trackedSubnetsLock *sync.RWMutex

	// validatorRefreshPeriod is the interval between tracked-validator refreshes
	validatorRefreshPeriod time.Duration

	validatorManager *ValidatorManager
}

// NewNetwork creates a P2P network client for interacting with validators
func NewNetwork(
	ctx context.Context,
	logger logging.Logger,
	relayerRegistry prometheus.Registerer,
	peerNetworkRegistry prometheus.Registerer,
	timeoutManagerRegistry prometheus.Registerer,
	trackedSubnets set.Set[ids.ID],
	manuallyTrackedPeers []info.Peer,
	cfg Config,
	validatorSetsCacheSize uint64,
) (*AppRequestNetwork, error) {
	// The Primary Network must not be explicitly tracked, so leave it out of the set given to
	// TestNetworkConfig. That set is a copy: [trackedSubnets] belongs to the caller, which may go
	// on using it, for example to pick the subnets its health check covers.
	networkSubnets := maps.Clone(trackedSubnets)
	networkSubnets.Remove(constants.PrimaryNetworkID)
	if networkSubnets.Len() > maxNumSubnets {
		return nil, errTrackingTooManySubnets
	}

	metrics := NewAppRequestNetworkMetrics(relayerRegistry)

	// Create the handler for handling inbound app responses
	handler, err := NewRelayerExternalHandler(logger, metrics, timeoutManagerRegistry)
	if err != nil {
		return nil, fmt.Errorf("failed to create p2p network handler: %w", err)
	}

	infoAPI, err := clients.NewInfoAPI(cfg.GetInfoAPI())
	if err != nil {
		return nil, fmt.Errorf("failed to create info API: %w", err)
	}
	networkID, err := infoAPI.GetNetworkID(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get network ID: %w", err)
	}

	manager := snowVdrs.NewManager()

	testNetworkConfig, err := network.NewTestNetworkConfig(
		peerNetworkRegistry,
		networkID,
		manager,
		networkSubnets,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create test network config: %w", err)
	}
	testNetworkConfig.AllowPrivateIPs = cfg.GetAllowPrivateIPs()
	testNetworkConfig.ConnectToAllValidators = true
	// Set the TLS config if exists
	var cert *tls.Certificate
	if cert = cfg.GetTLSCert(); cert != nil {
		testNetworkConfig.TLSConfig = peer.TLSConfig(*cert, nil)
		testNetworkConfig.TLSKey = cert.PrivateKey.(crypto.Signer)
	} else {
		cert = &testNetworkConfig.TLSConfig.Certificates[0]
	}
	parsedCert, err := staking.ParseCertificate(cert.Leaf.Raw)
	if err != nil {
		return nil, fmt.Errorf("failed to parse cert: %w", err)
	}
	nodeID := ids.NodeIDFromCert(parsedCert)

	testNetwork, err := network.NewTestNetwork(
		logger,
		peerNetworkRegistry,
		testNetworkConfig,
		handler,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create test network: %w", err)
	}

	for _, peer := range manuallyTrackedPeers {
		logger.Info(
			"Manually Tracking peer (startup)",
			zap.Stringer("ID", peer.ID),
			zap.Stringer("IP", peer.PublicIP),
		)
		testNetwork.ManuallyTrack(peer.ID, peer.PublicIP)
	}

	// Connect to a sample of the primary network validators, with connection
	// info pulled from the info API
	peers, err := infoAPI.Peers(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get peers: %w", err)
	}
	peersMap := make(map[ids.NodeID]info.Peer)
	for _, peer := range peers {
		peersMap[peer.ID] = peer
	}

	pClient := clients.NewCanonicalValidatorClient(cfg.GetPChainAPI())

	vdrs, err := pClient.GetCurrentValidators(ctx, constants.PrimaryNetworkID)
	if err != nil {
		return nil, fmt.Errorf("failed to get current validators: %w", err)
	}

	// Sample until we've connected to the target number of bootstrap nodes
	s := sampler.NewUniform()
	s.Initialize(uint64(len(vdrs)))
	numConnected := 0
	for numConnected < NumBootstrapNodes {
		i, ok := s.Next()
		if !ok {
			// If we've sampled all the nodes and still haven't connected to the target number of bootstrap nodes,
			// then warn and stop sampling by either returning an error or breaking
			logger.Warn(
				"Failed to connect to enough bootstrap nodes",
				zap.Int("targetBootstrapNodes", NumBootstrapNodes),
				zap.Int("numAvailablePeers", len(peers)),
				zap.Int("connectedBootstrapNodes", numConnected),
			)
			if numConnected == 0 {
				return nil, fmt.Errorf("failed to connect to any bootstrap nodes")
			}
			break
		}
		if peer, ok := peersMap[vdrs[i].NodeID]; ok {
			logger.Info(
				"Manually tracking bootstrap node",
				zap.Stringer("ID", peer.ID),
				zap.Stringer("IP", peer.PublicIP),
			)
			testNetwork.ManuallyTrack(peer.ID, peer.PublicIP)
			numConnected++
		}
	}

	go logger.RecoverAndPanic(func() {
		if err := testNetwork.Dispatch(); err != nil {
			logger.Error("Network dispatch stopped with an error", zap.Error(err))
		}
	})
	// The network reads [networkSubnets] without the trackedSubnetsLock, so the set that
	// TrackSubnet changes has to be another copy.
	lruSubnets := linked.NewHashmapWithSize[ids.ID, interface{}](maxNumSubnets)
	localTrackedSubnets := set.NewSet[ids.ID](maxNumSubnets)
	for subnetID := range networkSubnets {
		lruSubnets.Put(subnetID, nil)
		localTrackedSubnets.Add(subnetID)
	}

	validatorManager := NewValidatorManager(cfg, logger, metrics, int(validatorSetsCacheSize), manager)

	arNetwork := &AppRequestNetwork{
		network:                testNetwork,
		nodeID:                 nodeID,
		handler:                handler,
		logger:                 logger,
		trackedSubnets:         localTrackedSubnets,
		trackedSubnetsLock:     new(sync.RWMutex),
		lruSubnets:             lruSubnets,
		validatorRefreshPeriod: cfg.GetValidatorRefreshPeriod(),
		validatorManager:       validatorManager,
	}

	go arNetwork.startUpdateTrackedValidators(ctx)

	return arNetwork, nil
}

// NodeID returns the NodeID derived from the TLS certificate the network connects with.
func (n *AppRequestNetwork) NodeID() ids.NodeID {
	return n.nodeID
}

// trackSubnet adds the subnetID to the set of tracked subnets. Returns true iff the subnet was already being tracked.
func (n *AppRequestNetwork) trackSubnet(subnetID ids.ID) bool {
	n.trackedSubnetsLock.Lock()
	defer n.trackedSubnetsLock.Unlock()
	if n.trackedSubnets.Contains(subnetID) {
		// update the access to keep it in the LRU
		n.lruSubnets.Put(subnetID, nil)
		return true
	}
	if n.lruSubnets.Len() >= maxNumSubnets {
		oldestSubnetID, _, _ := n.lruSubnets.Oldest()
		if !n.trackedSubnets.Contains(oldestSubnetID) {
			panic(fmt.Sprintf("SubnetID present in LRU but not in trackedSubnets: %s", oldestSubnetID))
		}
		n.trackedSubnets.Remove(oldestSubnetID)
		n.lruSubnets.Delete(oldestSubnetID)
		n.logger.Info("Removing LRU subnetID from tracked subnets", zap.Stringer("subnetID", oldestSubnetID))
	}
	n.logger.Info("Tracking subnet", zap.Stringer("subnetID", subnetID))
	n.lruSubnets.Put(subnetID, nil)
	n.trackedSubnets.Add(subnetID)
	return false
}

// TrackSubnet adds the subnet to the list of tracked subnets
// and initiates the connections to the subnet's validators asynchronously
func (n *AppRequestNetwork) TrackSubnet(ctx context.Context, subnetID ids.ID) {
	// The Primary Network is always tracked (see getAllSubnets), and callers do pass it: the
	// signature aggregator tracks the signing subnet of every message. It must not take one of
	// the maxNumSubnets slots, where it could evict a subnet that needs one.
	if subnetID == constants.PrimaryNetworkID {
		// The periodic refresh normally loads its validators. If the refresh at startup failed,
		// none are loaded until the next one, so fetch them here in the meantime.
		if !n.validatorManager.hasTrackedValidators(subnetID) {
			// If this fails as well, the next periodic refresh loads them.
			if err := n.validatorManager.UpdateTrackedValidatorSet(ctx, subnetID); err != nil {
				n.logger.Warn("Failed to update validators of the Primary Network", zap.Error(err))
			}
		}
		return
	}
	// Track the subnet. Update the validator set if we weren't already tracking it.
	if !n.trackSubnet(subnetID) {
		// The subnet stays tracked if this fails, so the next periodic refresh loads its validators.
		if err := n.validatorManager.UpdateTrackedValidatorSet(ctx, subnetID); err != nil {
			n.logger.Warn("Failed to update validators of newly tracked subnet",
				zap.Stringer("subnetID", subnetID),
				zap.Error(err),
			)
		}
	}
}

func (n *AppRequestNetwork) startUpdateTrackedValidators(ctx context.Context) {
	// Fetch validators immediately when called, then refresh every validatorRefreshPeriod
	utils.RunPeriodically(ctx, n.validatorRefreshPeriod, n.updateTrackedValidatorSets)
	n.logger.Info("Stopping updating validator process...")
}

// getAllSubnets returns the tracked subnets plus the primary network.
func (n *AppRequestNetwork) getAllSubnets() []ids.ID {
	n.trackedSubnetsLock.RLock()
	defer n.trackedSubnetsLock.RUnlock()
	return append(n.trackedSubnets.List(), constants.PrimaryNetworkID)
}

func (n *AppRequestNetwork) StartCacheValidatorSets(ctx context.Context) {
	n.validatorManager.StartCacheValidatorSets(ctx)
}

func (n *AppRequestNetwork) updateTrackedValidatorSets(ctx context.Context) {
	allValidators, err := n.validatorManager.GetLatestValidatorSets(ctx)
	// If we fail to get the validator sets, log and return
	if err != nil {
		n.logger.Warn("Failed to get latest validators", zap.Error(err))
		return
	}

	// Update the validators for each tracked subnet for the most recent height
	for _, subnetID := range n.getAllSubnets() {
		vdrs, ok := allValidators[subnetID]
		if !ok {
			n.logger.Warn("No validator set found for tracked subnet",
				zap.Stringer("subnetID", subnetID),
				zap.Uint64("pchainHeight", n.validatorManager.GetLatestSyncedPChainHeight()),
			)
			continue
		}
		// If we fail to get the validator sets for this subnet, log and continue to the next subnet
		err := n.validatorManager.updatedTrackedValidators(subnetID, vdrs)
		if err != nil {
			n.logger.Error("Failed to update tracked validators",
				zap.Stringer("subnetID", subnetID),
				zap.Error(err),
			)
		}
	}
}

func (n *AppRequestNetwork) Shutdown() {
	n.network.StartClose()
}

// Helper struct to hold connected validator information
// Warp Validators sharing the same BLS key may consist of multiple nodes,
// so we need to track the node ID to validator index mapping
type CanonicalValidators struct {
	ConnectedWeight uint64
	ConnectedNodes  set.Set[ids.NodeID]
	// ValidatorSet is the full canonical validator set for the subnet
	// and not only the connected nodes.
	ValidatorSet          snowVdrs.WarpSet
	NodeValidatorIndexMap map[ids.NodeID]int
}

// Returns the Warp Validator and its index in the canonical Validator ordering for a given nodeID
func (c *CanonicalValidators) GetValidator(nodeID ids.NodeID) (*snowVdrs.Warp, int) {
	return c.ValidatorSet.Validators[c.NodeValidatorIndexMap[nodeID]], c.NodeValidatorIndexMap[nodeID]
}

// GetCanonicalValidators returns the validator information in canonical ordering for the given subnet
// at the specified P-Chain height, as well as the total weight of the validators that this network is connected to
// The caller determines the appropriate P-Chain height (ProposedHeight for current, specific height for epoched)
func (n *AppRequestNetwork) GetCanonicalValidators(
	ctx context.Context,
	subnetID ids.ID,
	pchainHeight uint64,
) (*CanonicalValidators, error) {
	allValidators, err := n.validatorManager.GetAllValidatorSets(ctx, pchainHeight)
	if err != nil {
		return nil, fmt.Errorf("failed to get all validators at P-Chain height %d: %w", pchainHeight, err)
	}

	validatorSet, ok := allValidators[subnetID]
	if !ok {
		return nil, fmt.Errorf("no validators for subnet %s at P-Chain height %d", subnetID, pchainHeight)
	}

	return n.buildCanonicalValidators(validatorSet), nil
}

// buildCanonicalValidators builds the CanonicalValidators struct from a validator set
func (n *AppRequestNetwork) buildCanonicalValidators(
	validatorSet snowVdrs.WarpSet,
) *CanonicalValidators {
	// We make queries to node IDs, not unique validators as represented by a BLS pubkey, so we need this map to track
	// responses from nodes and populate the signatureMap with the corresponding validator signature
	// This maps node IDs to the index in the canonical validator set
	nodeValidatorIndexMap := make(map[ids.NodeID]int)
	nodeIDs := set.NewSet[ids.NodeID](len(validatorSet.Validators))
	for i, vdr := range validatorSet.Validators {
		for _, nodeID := range vdr.NodeIDs {
			nodeValidatorIndexMap[nodeID] = i
			nodeIDs.Add(nodeID)
		}
	}

	peerInfo := n.network.PeerInfo(nodeIDs.List())
	connectedPeers := set.NewSet[ids.NodeID](len(nodeIDs))
	for _, peer := range peerInfo {
		if nodeIDs.Contains(peer.ID) {
			connectedPeers.Add(peer.ID)
		}
	}

	// Calculate the total weight of connected validators.
	connectedWeight := calculateConnectedWeight(
		validatorSet.Validators,
		nodeValidatorIndexMap,
		connectedPeers,
	)

	return &CanonicalValidators{
		ConnectedWeight:       connectedWeight,
		ConnectedNodes:        connectedPeers,
		ValidatorSet:          validatorSet,
		NodeValidatorIndexMap: nodeValidatorIndexMap,
	}
}

func (n *AppRequestNetwork) Send(
	msg *message.OutboundMessage,
	nodeIDs set.Set[ids.NodeID],
	subnetID ids.ID,
	allower subnets.Allower,
) set.Set[ids.NodeID] {
	return n.network.Send(msg, common.SendConfig{NodeIDs: nodeIDs}, subnetID, allower)
}

func (n *AppRequestNetwork) RegisterAppRequest(requestID ids.RequestID) {
	n.handler.RegisterAppRequest(requestID)
}

func (n *AppRequestNetwork) RegisterRequestID(
	requestID uint32,
	requestedNodes set.Set[ids.NodeID],
) chan message.InboundMessage {
	return n.handler.RegisterRequestID(requestID, requestedNodes)
}

// UnregisterRequestedNodes drops [nodeIDs] from the responses expected for [requestID] and
// cancels their timeouts. See RelayerExternalHandler.UnregisterRequestedNodes.
func (n *AppRequestNetwork) UnregisterRequestedNodes(
	requestID uint32,
	chainID ids.ID,
	nodeIDs []ids.NodeID,
) {
	n.handler.UnregisterRequestedNodes(requestID, chainID, nodeIDs)
}

func (n *AppRequestNetwork) GetSubnetID(ctx context.Context, blockchainID ids.ID) (ids.ID, error) {
	return n.validatorManager.GetSubnetID(ctx, blockchainID)
}

// GetNetworkHealthFunc returns a health check function for the network
func (n *AppRequestNetwork) GetNetworkHealthFunc(subnetIDs []ids.ID) func(context.Context) error {
	return func(ctx context.Context) error {
		return n.checkConnectedStake(ctx, subnetIDs)
	}
}

// checkConnectedStake returns an error if the network is not connected to a default quorum of
// stake for any of the given subnets, at the proposed P-Chain height.
func (n *AppRequestNetwork) checkConnectedStake(ctx context.Context, subnetIDs []ids.ID) error {
	allValidatorSets, err := n.validatorManager.GetAllValidatorSets(
		ctx,
		uint64(pchainapi.ProposedHeight),
	)
	if err != nil {
		n.logger.Error("Failed to get all validator sets", zap.Error(err))
		return fmt.Errorf("failed to get all validator sets: %w", err)
	}

	for _, subnetID := range subnetIDs {
		vdrs, ok := allValidatorSets[subnetID]
		if !ok {
			n.logger.Error("No validators for subnet", zap.Stringer("subnetID", subnetID))
			return fmt.Errorf("no validators for subnet %s", subnetID)
		}
		canonicalSet := n.buildCanonicalValidators(vdrs)

		if err := avalancheWarp.VerifyWeight(
			canonicalSet.ConnectedWeight,
			canonicalSet.ValidatorSet.TotalWeight,
			warp.WarpDefaultQuorumNumerator,
			warp.WarpQuorumDenominator,
		); err != nil {
			n.logger.Error("Not enough connected stake for subnet",
				zap.Error(err),
				zap.Stringer("subnetID", subnetID),
				zap.Uint64("connectedWeight", canonicalSet.ConnectedWeight),
				zap.Uint64("totalWeight", canonicalSet.ValidatorSet.TotalWeight),
			)
			return ErrNotEnoughConnectedStake
		}
	}
	return nil
}

// Non-receiver util functions

func calculateConnectedWeight(
	validatorSet []*snowVdrs.Warp,
	nodeValidatorIndexMap map[ids.NodeID]int,
	connectedNodes set.Set[ids.NodeID],
) uint64 {
	connectedBLSPubKeys := set.NewSet[string](len(validatorSet))
	connectedWeight := uint64(0)
	for node := range connectedNodes {
		vdr := validatorSet[nodeValidatorIndexMap[node]]
		blsPubKey := hex.EncodeToString(vdr.PublicKeyBytes)
		if connectedBLSPubKeys.Contains(blsPubKey) {
			continue
		}
		connectedWeight += vdr.Weight
		connectedBLSPubKeys.Add(blsPubKey)
	}
	return connectedWeight
}
