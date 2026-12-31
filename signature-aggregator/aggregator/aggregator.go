// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package aggregator

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ava-labs/avalanchego/graft/subnet-evm/precompile/contracts/warp"
	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/message"
	networkP2P "github.com/ava-labs/avalanchego/network/p2p"
	"github.com/ava-labs/avalanchego/proto/pb/p2p"
	"github.com/ava-labs/avalanchego/proto/pb/sdk"
	"github.com/ava-labs/avalanchego/snow/validators"
	"github.com/ava-labs/avalanchego/subnets"
	"github.com/ava-labs/avalanchego/utils/constants"
	"github.com/ava-labs/avalanchego/utils/crypto/bls"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/avalanchego/utils/set"
	"github.com/ava-labs/avalanchego/utils/units"
	avalancheWarp "github.com/ava-labs/avalanchego/vms/platformvm/warp"
	"github.com/ava-labs/icm-services/cache"
	"github.com/ava-labs/icm-services/peers"
	"github.com/ava-labs/icm-services/peers/clients"
	"github.com/ava-labs/icm-services/signature-aggregator/metrics"
	"github.com/ava-labs/icm-services/utils"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

type blsSignatureBuf [bls.SignatureLen]byte

const (
	// When selecting which validators to query for signatures, validators are taken in
	// descending weight order until their cumulative weight covers this percentage of the
	// total stake, leaving a buffer above the quorum threshold for non-responding validators.
	queryStakePercentage = 95

	// Once [queryStakePercentage] of stake is covered, validators below this percentage of
	// total stake are skipped, to avoid querying a long tail of tiny validators.
	minQueryWeightPercentage = 1

	// The minimum balance that an L1 validator must maintain in order to participate
	// in the aggregate signature.
	minimumL1ValidatorBalance = 2048 * units.NanoAvax

	// The amount of time to cache L1 validator balances
	l1ValidatorBalanceTTL = 2 * time.Second
)

// MaxRequestSize is the largest serialized ACP-118 signature request that can be sent to a
// validator. avalanchego refuses to build an outbound p2p message larger than
// constants.DefaultMaxMessageSize, so a larger request could never reach any validator.
// CreateSignedMessage rejects such a request up front, before the signing subnet is resolved or
// any validator is contacted, so an attacker-sized payload costs no network work.
const MaxRequestSize = constants.DefaultMaxMessageSize

// ErrRequestTooLarge is returned by CreateSignedMessage when the unsigned message and
// justification serialize to a signature request larger than MaxRequestSize.
var ErrRequestTooLarge = errors.New("signature request exceeds the maximum p2p message size")

var (
	// Errors
	// ErrNotEnoughSignatures is returned when the validators that responded do not hold enough
	// stake to meet the requested quorum.
	ErrNotEnoughSignatures = errors.New("failed to collect a threshold of signatures")
	// ErrNotEnoughConnectedStake is returned when the aggregator could not connect to validators
	// holding enough stake to possibly meet the requested quorum.
	ErrNotEnoughConnectedStake = errors.New("failed to connect to a threshold of stake")
	errInvalidSignatureLength  = errors.New("signature response has incorrect length")
)

type SignatureAggregator struct {
	network                 *peers.AppRequestNetwork
	messageCreator          message.Creator
	currentRequestID        atomic.Uint32
	metrics                 *metrics.SignatureAggregatorMetrics
	signatureCache          *SignatureCache
	validatorClient         clients.CanonicalValidatorState
	underfundedL1NodeCache  *cache.TTLCache[ids.ID, set.Set[ids.NodeID]]
	signatureRequestTimeout time.Duration
	// Maximum time to spend retrying to connect to a quorum of validators.
	// Defaults to utils.ConnectToValidatorsTimeout; overridden in tests.
	connectToValidatorsTimeout time.Duration

	subnetMapsLock sync.Mutex

	// following block of fields is protected by the subnetMapsLock
	subnetIDsByBlockchainID map[ids.ID]ids.ID
	subnetIDIsL1            map[ids.ID]bool
}

func NewSignatureAggregator(
	network *peers.AppRequestNetwork,
	messageCreator message.Creator,
	signatureCacheSize uint64,
	metrics *metrics.SignatureAggregatorMetrics,
	validatorClient clients.CanonicalValidatorState,
	signatureRequestTimeout time.Duration,
) (*SignatureAggregator, error) {
	signatureCache, err := NewSignatureCache(signatureCacheSize)
	if err != nil {
		return nil, fmt.Errorf("failed to create signature cache: %w", err)
	}
	sa := SignatureAggregator{
		network:                    network,
		subnetIDsByBlockchainID:    map[ids.ID]ids.ID{},
		subnetIDIsL1:               map[ids.ID]bool{},
		metrics:                    metrics,
		currentRequestID:           atomic.Uint32{},
		signatureCache:             signatureCache,
		messageCreator:             messageCreator,
		validatorClient:            validatorClient,
		underfundedL1NodeCache:     cache.NewTTLCache[ids.ID, set.Set[ids.NodeID]](l1ValidatorBalanceTTL),
		signatureRequestTimeout:    signatureRequestTimeout,
		connectToValidatorsTimeout: utils.ConnectToValidatorsTimeout,
	}
	// invariant: requestIDs for AppRequests must be odd numbered
	sa.currentRequestID.Store(rand.Uint32() | 1)
	return &sa, nil
}

func (s *SignatureAggregator) connectToQuorumValidators(
	ctx context.Context,
	logger logging.Logger,
	signingSubnet ids.ID,
	quorumPercentage uint64,
	pchainHeight uint64,
) (*peers.CanonicalValidators, error) {
	s.network.TrackSubnet(ctx, signingSubnet)

	var vdrs *peers.CanonicalValidators
	var err error
	connectOp := func() error {
		vdrs, err = s.network.GetCanonicalValidators(ctx, signingSubnet, pchainHeight)
		if err != nil {
			msg := "Failed to fetch connected canonical validators"
			logger.Warn(msg, zap.Error(err))
			s.metrics.FailuresToGetValidatorSet.Inc()
			return fmt.Errorf("%s: %w", msg, err)
		}
		s.metrics.ConnectedStakeWeightPercentage.WithLabelValues(
			signingSubnet.String(),
		).Set(
			float64(vdrs.ConnectedWeight) /
				float64(vdrs.ValidatorSet.TotalWeight) * 100,
		)
		if err := avalancheWarp.VerifyWeight(
			vdrs.ConnectedWeight,
			vdrs.ValidatorSet.TotalWeight,
			quorumPercentage,
			warp.WarpQuorumDenominator,
		); err != nil {
			// Log details of each connected validator for troubleshooting
			if logger.Enabled(logging.Debug) {
				for _, nodeID := range vdrs.ConnectedNodes.List() {
					vdr, _ := vdrs.GetValidator(nodeID)
					logger.Debug(
						"Connected validator details",
						zap.Stringer("signingSubnet", signingSubnet),
						zap.Stringer("nodeID", nodeID),
						zap.Uint64("weight", vdr.Weight),
					)
				}
			}
			logger.Info(
				"Failed to connect to a threshold of stake",
				zap.Error(err),
				zap.Stringer("signingSubnet", signingSubnet),
				zap.Uint64("connectedWeight", vdrs.ConnectedWeight),
				zap.Uint64("totalValidatorWeight", vdrs.ValidatorSet.TotalWeight),
				zap.Uint64("quorumPercentage", quorumPercentage),
				zap.Int("numConnectedPeers", vdrs.ConnectedNodes.Len()),
			)
			s.metrics.FailuresToConnectToSufficientStake.Inc()
			return ErrNotEnoughConnectedStake
		}
		return nil
	}
	notify := func(err error, duration time.Duration) {
		logger.Debug(
			"connect to validators failed, retrying...",
			zap.Duration("retryIn", duration),
			zap.Error(err),
		)
	}
	// Stop retrying once the request is abandoned or out of time, rather than holding its
	// resources, such as an API connection, for the rest of the retry period.
	err = utils.WithRetriesTimeoutContext(ctx, connectOp, notify, s.connectToValidatorsTimeout)
	if err != nil {
		return nil, err
	}
	return vdrs, nil
}

// getUnderfundedL1Nodes fetches the set of L1 nodes that are underfunded
// It uses the underfundedL1NodeCache to avoid fetching the same data multiple times
func (s *SignatureAggregator) getUnderfundedL1Nodes(
	ctx context.Context,
	log logging.Logger,
	signingSubnet ids.ID,
) (set.Set[ids.NodeID], error) {
	fetchUnderfundedL1Nodes := func(subnetID ids.ID) (set.Set[ids.NodeID], error) {
		// This fetch is single-flighted by the cache and its result (or error) is shared with
		// every concurrent caller for [subnetID], so it must not run under any one caller's
		// request-scoped context.
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), utils.DefaultRPCTimeout)
		defer cancel()
		validators, err := s.validatorClient.GetCurrentValidators(fetchCtx, subnetID)
		if err != nil {
			log.Error("Failed to fetch current L1 validators", zap.Error(err))
			return nil, err
		}

		underfundedL1Nodes := set.NewSet[ids.NodeID](0)
		for _, v := range validators {
			// Shadow the logger rather than reassign it, so that each validator's logs carry
			// only its own node ID and not those of every validator before it.
			log := log.With(zap.Stringer("nodeID", v.NodeID))
			if v.ClientL1Validator.ValidationID == nil {
				log.Debug("Skipping non-L1 validator")
				continue
			}

			l1Validator := v.ClientL1Validator

			if l1Validator.Balance == nil {
				underfundedL1Nodes.Add(v.NodeID)
				log.Warn("Node has nil balance")
				continue
			}

			if *l1Validator.Balance < minimumL1ValidatorBalance {
				underfundedL1Nodes.Add(v.NodeID)
				log.Debug(
					"Node has insufficient balance",
					zap.Uint64("balance", *l1Validator.Balance),
				)
			}
		}

		return underfundedL1Nodes, nil
	}

	underfundedL1Nodes, err := s.underfundedL1NodeCache.Get(
		signingSubnet,
		fetchUnderfundedL1Nodes,
		false,
	)
	if err != nil {
		log.Error("Failed to get underfunded L1 nodes", zap.Error(err))
		return nil, err
	}

	return underfundedL1Nodes, nil
}

func (s *SignatureAggregator) getExcludedValidators(
	ctx context.Context,
	log logging.Logger,
	signingSubnet ids.ID,
	vdrs *peers.CanonicalValidators,
) (set.Set[int], error) {
	log = log.With(zap.Stringer("signingSubnetID", signingSubnet))

	underfundedL1Nodes, err := s.getUnderfundedL1Nodes(ctx, log, signingSubnet)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch underfunded L1 nodes: %w", err)
	}

	excludedValidators := set.NewSet[int](0)
	// Only exclude a canonical validator if all of its nodes are underfunded L1 validators.
	for i, validator := range vdrs.ValidatorSet.Validators {
		exclude := true
		for _, nodeID := range validator.NodeIDs {
			// Filter out L1 validators that do not have minimumL1ValidatorBalance
			if !underfundedL1Nodes.Contains(nodeID) {
				exclude = false
				break
			}
		}
		if exclude {
			log.Debug(
				"Excluding validator",
				zap.Int("index", i),
				zap.Any("nodeIDs", validator.NodeIDs),
			)
			excludedValidators.Add(i)
		}
	}

	return excludedValidators, nil
}

func (s *SignatureAggregator) selectSigningSubnet(
	ctx context.Context,
	log logging.Logger,
	unsignedMessage *avalancheWarp.UnsignedMessage,
	inputSigningSubnet ids.ID,
) (ids.ID, ids.ID, error) {
	sourceSubnetID, err := s.getSubnetID(ctx, log, unsignedMessage.SourceChainID)
	if err != nil {
		return ids.ID{}, ids.ID{}, err
	}

	var signingSubnetID ids.ID
	if inputSigningSubnet == ids.Empty {
		signingSubnetID = sourceSubnetID
	} else {
		signingSubnetID = inputSigningSubnet
	}
	return signingSubnetID, sourceSubnetID, nil
}

// Gets all of the signatures for the given message that have been cached from the connected validators.
// Excludes previously fetched signatures from any validators now inactive.
// Returns the valid cached signatures to be used, and the total weight of the validators those signatures represent.
func (s *SignatureAggregator) getCachedSignaturesForMessage(
	log logging.Logger,
	unsignedMessage *avalancheWarp.UnsignedMessage,
	vdrs *peers.CanonicalValidators,
	excludedValidators set.Set[int],
) (map[int][bls.SignatureLen]byte, *big.Int) {
	signatureMap := make(map[int][bls.SignatureLen]byte)
	accumulatedSignatureWeight := big.NewInt(0)
	if cachedSignatures, ok := s.signatureCache.Get(unsignedMessage.ID()); ok {
		log.Debug("Found cached signatures", zap.Int("signatureCount", len(cachedSignatures)))
		for i, validator := range vdrs.ValidatorSet.Validators {
			cachedSignature, found := cachedSignatures[PublicKeyBytes(validator.PublicKeyBytes)]
			// Do not include explicitly excluded validators in the aggregation
			if found && !excludedValidators.Contains(i) {
				signatureMap[i] = cachedSignature
				accumulatedSignatureWeight.Add(
					accumulatedSignatureWeight,
					new(big.Int).SetUint64(validator.Weight),
				)
			}
		}
	}
	s.metrics.SignatureCacheHits.Add(float64(len(signatureMap)))
	return signatureMap, accumulatedSignatureWeight
}

// copyValidatorsSortedByWeight returns a copy of [vdrs] sorted by descending weight. The
// canonical validator set is already ordered by public key, so a stable sort preserves that
// order for validators of equal weight.
func copyValidatorsSortedByWeight(vdrs []*validators.Warp) []*validators.Warp {
	sorted := make([]*validators.Warp, len(vdrs))
	copy(sorted, vdrs)
	utils.SortDescending(sorted, func(v *validators.Warp) uint64 {
		return v.Weight
	})
	return sorted
}

// signedValidators returns the set of public keys for validators whose signature is already
// present in [signatureMap] (keyed by canonical validator index).
func signedValidators(
	vdrs *peers.CanonicalValidators,
	signatureMap map[int][bls.SignatureLen]byte,
) set.Set[PublicKeyBytes] {
	signed := set.NewSet[PublicKeyBytes](len(signatureMap))
	for i := range signatureMap {
		signed.Add(PublicKeyBytes(vdrs.ValidatorSet.Validators[i].PublicKeyBytes))
	}
	return signed
}

// nodesToQuery returns the node IDs to request signatures from. It walks [sorted] (validators
// in descending weight order), accumulating weight until it covers [coverageGoal] percent of
// [totalWeight], then continues only while each validator is at least [minQueryWeightPercentage]
// of [totalWeight] so the tiny-validator tail is skipped. Validators whose signature is already
// cached (those in [signed]) contribute their weight to the cumulative total but are not queried
// again, and validators with no connected node are skipped.
func nodesToQuery(
	sorted []*validators.Warp,
	signed set.Set[PublicKeyBytes],
	connectedNodes set.Set[ids.NodeID],
	totalWeight, coverageGoal uint64,
) set.Set[ids.NodeID] {
	nodes := set.NewSet[ids.NodeID](len(sorted))
	var cumulative uint64
	for _, v := range sorted {
		// A cached signature already covers this validator's weight, so count it toward the
		// coverage goal without querying the validator again.
		if signed.Contains(PublicKeyBytes(v.PublicKeyBytes)) {
			cumulative += v.Weight
			continue
		}

		// Only query validators we have a connected node for.
		var queryNodes []ids.NodeID
		for _, nodeID := range v.NodeIDs {
			if connectedNodes.Contains(nodeID) {
				queryNodes = append(queryNodes, nodeID)
			}
		}
		if len(queryNodes) == 0 {
			continue
		}

		covered := avalancheWarp.VerifyWeight(
			cumulative, totalWeight, coverageGoal, warp.WarpQuorumDenominator,
		) == nil
		tiny := avalancheWarp.VerifyWeight(
			v.Weight, totalWeight, minQueryWeightPercentage, warp.WarpQuorumDenominator,
		) != nil
		if covered && tiny {
			break
		}
		cumulative += v.Weight
		for _, nodeID := range queryNodes {
			nodes.Add(nodeID)
		}
	}
	return nodes
}

// sendRequest issues a single AppRequest to [queryNodes]. Response and timeout tracking is
// registered for every queried node before the request is sent, and nodes the send fails to
// reach are unregistered afterwards. It returns the response channel and the number of
// responses to expect, or a nil channel and 0 if no node was reached.
func (s *SignatureAggregator) sendRequest(
	log logging.Logger,
	unsignedMessage *avalancheWarp.UnsignedMessage,
	reqBytes []byte,
	sourceSubnet ids.ID,
	queryNodes set.Set[ids.NodeID],
) (chan message.InboundMessage, int, error) {
	if queryNodes.Len() == 0 {
		return nil, 0, nil
	}
	requestID := s.currentRequestID.Add(2)
	outMsg, err := s.messageCreator.AppRequest(
		unsignedMessage.SourceChainID,
		requestID,
		utils.DefaultAppRequestTimeout,
		reqBytes,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to create app request message: %w", err)
	}

	// Register response and timeout tracking for every node we are about to query BEFORE
	// sending. Send enqueues the message for immediate asynchronous transmission, so a fast
	// validator's response could otherwise reach the handler before it knows about the
	// request: the response would be dropped, and if that node's timeout had already been
	// registered the response would cancel it, orphaning the node's expected-response slot so
	// the response channel is never closed.
	responseChan := s.network.RegisterRequestID(requestID, queryNodes)
	if responseChan == nil {
		return nil, 0, fmt.Errorf("failed to register request ID %d", requestID)
	}
	for nodeID := range queryNodes {
		s.network.RegisterAppRequest(ids.RequestID{
			NodeID:    nodeID,
			ChainID:   unsignedMessage.SourceChainID,
			RequestID: requestID,
			Op:        byte(message.AppResponseOp),
		})
	}

	sentTo := s.network.Send(outMsg, queryNodes, sourceSubnet, subnets.NoOpAllower)
	s.metrics.AppRequestCount.Inc()

	var failedSendNodes []ids.NodeID
	for nodeID := range queryNodes {
		if !sentTo.Contains(nodeID) {
			failedSendNodes = append(failedSendNodes, nodeID)
			s.metrics.FailuresSendingToNode.Inc()
		}
	}
	if len(failedSendNodes) > 0 {
		log.Info(
			"Failed to make async request to some nodes",
			zap.Uint32("requestID", requestID),
			zap.Int("numSent", sentTo.Len()),
			zap.Int("numFailures", len(failedSendNodes)),
			zap.Stringers("failedNodes", failedSendNodes),
		)
		// Nodes the request never reached can never respond: drop them (and their timeouts)
		// so the handler's expected response count matches the count returned to the caller.
		s.network.UnregisterRequestedNodes(requestID, unsignedMessage.SourceChainID, failedSendNodes)
	}

	if sentTo.Len() == 0 {
		// Every node was unregistered above, so the handler has already closed [responseChan]
		// and released the request's tracking state.
		return nil, 0, nil
	}

	log.Debug(
		"Sent signature request to network",
		zap.Uint32("requestID", requestID),
		zap.Int("expectedResponses", sentTo.Len()),
	)

	return responseChan, sentTo.Len(), nil
}

// finishResponses releases any responses the caller didn't process (e.g. after quorum was
// reached or the context expired). It returns once the handler closes [responseChan], i.e.
// once all outstanding requests have responded or timed out.
func finishResponses(responseChan <-chan message.InboundMessage) {
	for resp := range responseChan {
		resp.OnFinishedHandling()
	}
}

// collectSignatures sends a single signature request to the highest-weight validators (see
// [nodesToQuery]) and aggregates the responses. It returns once the accumulated weight meets
// the required quorum. The collection is bounded by [signatureRequestTimeout].
func (s *SignatureAggregator) collectSignatures(
	ctx context.Context,
	logger logging.Logger,
	unsignedMessage *avalancheWarp.UnsignedMessage,
	reqBytes []byte,
	sourceSubnet, signingSubnet ids.ID,
	vdrs *peers.CanonicalValidators,
	signatureMap map[int][bls.SignatureLen]byte,
	excludedValidators set.Set[int],
	accumulatedSignatureWeight *big.Int,
	requiredQuorumPercentage uint64,
) (*avalancheWarp.Message, error) {
	log := logger.With(
		zap.Stringer("sourceBlockchainID", unsignedMessage.SourceChainID),
		zap.Stringer("signingSubnetID", signingSubnet),
	)

	ctx, cancel := context.WithTimeout(ctx, s.signatureRequestTimeout)
	defer cancel()

	totalWeight := vdrs.ValidatorSet.TotalWeight

	// Cover enough stake to reach the quorum if everyone responds, but never less than
	// [queryStakePercentage], which leaves a buffer for non-responding validators.
	sortedValidators := copyValidatorsSortedByWeight(vdrs.ValidatorSet.Validators)
	signed := signedValidators(vdrs, signatureMap)
	coverageGoal := max(queryStakePercentage, requiredQuorumPercentage)
	queryNodes := nodesToQuery(sortedValidators, signed, vdrs.ConnectedNodes, totalWeight, coverageGoal)

	log.Debug(
		"Aggregator collecting signatures from weight-prioritized validators.",
		zap.Int("validatorSetSize", len(vdrs.ValidatorSet.Validators)),
		zap.Int("signatureMapSize", len(signatureMap)),
		zap.Int("queryNodes", queryNodes.Len()),
	)

	return s.requestSignatures(
		ctx,
		log,
		unsignedMessage,
		reqBytes,
		sourceSubnet,
		queryNodes,
		vdrs,
		signatureMap,
		excludedValidators,
		accumulatedSignatureWeight,
		requiredQuorumPercentage,
	)
}

// requestSignatures sends a single request to [queryNodes] and processes responses as they
// arrive, returning a signed message once [quorumPercentage] of stake is accumulated, or
// [ErrNotEnoughSignatures] if the threshold isn't reached before all responses are in.
func (s *SignatureAggregator) requestSignatures(
	ctx context.Context,
	log logging.Logger,
	unsignedMessage *avalancheWarp.UnsignedMessage,
	reqBytes []byte,
	sourceSubnet ids.ID,
	queryNodes set.Set[ids.NodeID],
	vdrs *peers.CanonicalValidators,
	signatureMap map[int][bls.SignatureLen]byte,
	excludedValidators set.Set[int],
	accumulatedSignatureWeight *big.Int,
	quorumPercentage uint64,
) (*avalancheWarp.Message, error) {
	responseChan, expectedResponses, err := s.sendRequest(
		log,
		unsignedMessage,
		reqBytes,
		sourceSubnet,
		queryNodes,
	)
	if err != nil {
		return nil, err
	}
	if responseChan == nil {
		return nil, ErrNotEnoughSignatures
	}
	// Drain unprocessed responses in the background so returning early (on quorum or
	// timeout) doesn't block, while still finishing every response's handler.
	defer func() { go finishResponses(responseChan) }()

	for i := 0; i < expectedResponses; i++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case response, ok := <-responseChan:
			if !ok {
				return nil, ErrNotEnoughSignatures
			}
			signedMsg, err := s.handleResponse(
				log,
				response,
				vdrs,
				unsignedMessage,
				signatureMap,
				excludedValidators,
				accumulatedSignatureWeight,
				quorumPercentage,
			)
			if err != nil {
				return nil, fmt.Errorf("failed to handle response: %w", err)
			}
			if signedMsg != nil {
				log.Info(
					"Created signed message.",
					zap.Uint64("signatureWeight", accumulatedSignatureWeight.Uint64()),
					zap.Uint64("totalValidatorWeight", vdrs.ValidatorSet.TotalWeight),
				)
				return signedMsg, nil
			}
		}
	}
	return nil, ErrNotEnoughSignatures
}

func (s *SignatureAggregator) CreateSignedMessage(
	ctx context.Context,
	log logging.Logger,
	unsignedMessage *avalancheWarp.UnsignedMessage,
	justification []byte,
	inputSigningSubnet ids.ID,
	requiredQuorumPercentage uint64,
	pchainHeight uint64,
) (*avalancheWarp.Message, error) {
	log = log.With(
		zap.Uint64("requiredQuorumPercentage", requiredQuorumPercentage),
		zap.Uint64("pchainHeight", pchainHeight),
		zap.Stringer("sourceBlockchainID", unsignedMessage.SourceChainID),
	)

	if requiredQuorumPercentage == 0 || requiredQuorumPercentage > 100 {
		return nil, fmt.Errorf("invalid quorum percentage: %d", requiredQuorumPercentage)
	}

	// Serialize the request first, so one that cannot fit in a p2p message is rejected before
	// the signing subnet is resolved or any validator is contacted.
	reqBytes, err := s.marshalRequest(unsignedMessage, justification)
	if err != nil {
		msg := "Failed to marshal request bytes"
		log.Error(msg, zap.Error(err))
		return nil, fmt.Errorf("%s: %w", msg, err)
	}
	if len(reqBytes) > MaxRequestSize {
		log.Warn(
			"Rejecting oversized signature request",
			zap.Int("requestBytes", len(reqBytes)),
			zap.Int("maxRequestBytes", MaxRequestSize),
		)
		return nil, fmt.Errorf("%w: %d > %d bytes", ErrRequestTooLarge, len(reqBytes), MaxRequestSize)
	}

	log.Debug("Creating signed message")
	signingSubnet, sourceSubnet, err := s.selectSigningSubnet(ctx, log, unsignedMessage, inputSigningSubnet)
	if err != nil {
		return nil, err
	}

	log = log.With(zap.Stringer("signingSubnet", signingSubnet))
	log.Debug("Creating signed message with signing subnet")

	vdrs, err := s.connectToQuorumValidators(
		ctx,
		log,
		signingSubnet,
		requiredQuorumPercentage,
		pchainHeight,
	)
	if err != nil {
		log.Error("Failed to fetch quorum of connected canonical validators", zap.Error(err))
		return nil, err
	}

	isL1 := false
	if signingSubnet != constants.PrimaryNetworkID {
		isL1, err = s.isSubnetL1(ctx, signingSubnet)
		if err != nil {
			log.Error("Failed to check if signing subnet is L1", zap.Error(err))
			return nil, err
		}
	}

	// Tracks all collected signatures.
	// For L1s, we must take care to *not* include inactive validators in the signature map.
	// Inactive validator's stake weight still contributes to the total weight, but the verifying
	// node will not be able to verify the aggregate signature if it includes an inactive validator.
	var excludedValidators set.Set[int]

	// Fetch L1 validators and find the node IDs with Balance < minimumL1ValidatorBalance
	// Find the corresponding canonical validator set index for each of these, and add to the exclusion list
	// if ALL of the node IDs for a validator have Balance < minimumL1ValidatorBalance
	if isL1 {
		log.Debug("Checking L1 validators for zero balance nodes")
		excludedValidators, err = s.getExcludedValidators(ctx, log, signingSubnet, vdrs)
		if err != nil {
			log.Error("Failed to get excluded validators", zap.Error(err))
			return nil, fmt.Errorf("failed to get excluded validators: %w", err)
		}
	}

	// Populate signature map from cache
	signatureMap, accumulatedSignatureWeight := s.getCachedSignaturesForMessage(
		log,
		unsignedMessage,
		vdrs,
		excludedValidators,
	)

	// Only return early if we have enough signatures to meet the quorum percentage.
	if signedMsg, err := s.aggregateIfSufficientWeight(
		log,
		unsignedMessage,
		signatureMap,
		accumulatedSignatureWeight,
		vdrs.ValidatorSet.Validators,
		vdrs.ValidatorSet.TotalWeight,
		requiredQuorumPercentage,
	); err != nil {
		return nil, err
	} else if signedMsg != nil {
		return signedMsg, nil
	}
	if len(signatureMap) > 0 {
		s.metrics.SignatureCacheMisses.Add(float64(
			len(vdrs.ValidatorSet.Validators) - len(signatureMap),
		))
	}

	// Collect signatures from validators in weight-prioritized batches.
	signedMsg, err := s.collectSignatures(
		ctx,
		log,
		unsignedMessage,
		reqBytes,
		sourceSubnet,
		signingSubnet,
		vdrs,
		signatureMap,
		excludedValidators,
		accumulatedSignatureWeight,
		requiredQuorumPercentage,
	)
	if err != nil {
		log.Error(
			"Failed to collect signatures",
			zap.Uint64("accumulatedWeight", accumulatedSignatureWeight.Uint64()),
			zap.Uint64("totalValidatorWeight", vdrs.ValidatorSet.TotalWeight),
			zap.Error(err),
		)
		return nil, err
	}
	return signedMsg, nil
}

func (s *SignatureAggregator) getSubnetID(
	ctx context.Context,
	log logging.Logger,
	blockchainID ids.ID,
) (ids.ID, error) {
	s.subnetMapsLock.Lock()
	defer s.subnetMapsLock.Unlock()

	subnetID, ok := s.subnetIDsByBlockchainID[blockchainID]
	if ok {
		return subnetID, nil
	}
	log.Info("Signing subnet not found, requesting from PChain", zap.Stringer("blockchainID", blockchainID))
	getSubnetIDCtx, cancel := context.WithTimeout(ctx, utils.DefaultRPCTimeout)
	defer cancel()
	subnetID, err := s.network.GetSubnetID(getSubnetIDCtx, blockchainID)
	if err != nil {
		return ids.ID{}, fmt.Errorf("source blockchain not found for chain ID %s", blockchainID)
	}
	s.subnetIDsByBlockchainID[blockchainID] = subnetID
	return subnetID, nil
}

// Looks up whether a subnet is an L1 and caches the result in the map for the lifetime of the application.
// since this value can change only once in the lifetime of the subnet.
func (s *SignatureAggregator) isSubnetL1(ctx context.Context, subnetID ids.ID) (bool, error) {
	s.subnetMapsLock.Lock()
	defer s.subnetMapsLock.Unlock()
	isL1, ok := s.subnetIDIsL1[subnetID]
	if !ok {
		subnet, err := s.validatorClient.GetSubnet(ctx, subnetID)
		if err != nil {
			return false, fmt.Errorf("failed to get subnet: %w", err)
		}
		isL1 = subnet.ConversionID != ids.Empty
		s.subnetIDIsL1[subnetID] = isL1
	}
	return isL1, nil
}

// handleResponse processes a single response from a validator that the aggregator is
// awaiting. It caches any valid signature, updates [signatureMap] / [accumulatedSignatureWeight]
// if the corresponding validator is not in [excludedValidators], and returns a non-nil signed
// Warp message if [accumulatedSignatureWeight] now meets [quorumPercentage] of the validator
// set's total weight. Returns an error only if a non-recoverable error occurs, otherwise
// returns a nil error to continue processing further responses.
func (s *SignatureAggregator) handleResponse(
	log logging.Logger,
	response message.InboundMessage,
	connectedValidators *peers.CanonicalValidators,
	unsignedMessage *avalancheWarp.UnsignedMessage,
	signatureMap map[int][bls.SignatureLen]byte,
	excludedValidators set.Set[int],
	accumulatedSignatureWeight *big.Int,
	quorumPercentage uint64,
) (*avalancheWarp.Message, error) {
	// Regardless of the response's relevance, call its finished handler once this function returns.
	defer response.OnFinishedHandling()

	nodeID := response.NodeID

	// If we receive an AppRequestFailed, then the request timed out at the network layer.
	// We treat this as a relevant response, since we are no longer expecting a real response
	// from that node for this request.
	if response.Op == message.AppErrorOp {
		log.Debug("Request timed out", zap.Stringer("nodeID", nodeID))
		s.metrics.ValidatorTimeouts.Inc()
		return nil, nil
	}

	validator, vdrIndex := connectedValidators.GetValidator(nodeID)
	signature, valid := s.isValidSignatureResponse(log, unsignedMessage, response, validator.PublicKey)
	if !valid {
		log.Debug(
			"Got invalid signature response",
			zap.Stringer("nodeID", nodeID),
			zap.Uint64("stakeWeight", validator.Weight),
			zap.Stringer("sourceBlockchainID", unsignedMessage.SourceChainID),
		)
		s.metrics.InvalidSignatureResponses.Inc()
		return nil, nil
	}

	log.Debug(
		"Got valid signature response",
		zap.Stringer("nodeID", nodeID),
		zap.Uint64("stakeWeight", validator.Weight),
		zap.Stringer("sourceBlockchainID", unsignedMessage.SourceChainID),
	)
	// Cache any valid signature, but only include in the aggregation if the validator is not
	// explicitly excluded, so that we can reuse the cached signature on future requests if
	// the validator is no longer excluded.
	s.signatureCache.Add(
		unsignedMessage.ID(),
		PublicKeyBytes(validator.PublicKeyBytes),
		SignatureBytes(signature),
	)
	// A validator can be reached via multiple node IDs; don't count its weight twice.
	if _, alreadyCounted := signatureMap[vdrIndex]; !alreadyCounted && !excludedValidators.Contains(vdrIndex) {
		signatureMap[vdrIndex] = signature
		accumulatedSignatureWeight.Add(accumulatedSignatureWeight, new(big.Int).SetUint64(validator.Weight))
	}

	return s.aggregateIfSufficientWeight(
		log,
		unsignedMessage,
		signatureMap,
		accumulatedSignatureWeight,
		connectedValidators.ValidatorSet.Validators,
		connectedValidators.ValidatorSet.TotalWeight,
		quorumPercentage,
	)
}

func (s *SignatureAggregator) aggregateIfSufficientWeight(
	log logging.Logger,
	unsignedMessage *avalancheWarp.UnsignedMessage,
	signatureMap map[int][bls.SignatureLen]byte,
	accumulatedSignatureWeight *big.Int,
	canonicalValidators []*validators.Warp,
	totalWeight uint64,
	quorumPercentage uint64,
) (*avalancheWarp.Message, error) {
	// As soon as the signatures exceed the stake weight threshold we try to aggregate and send the transaction.
	// Each canonical validator is counted at most once, so the accumulated weight never
	// exceeds [totalWeight] and fits in a uint64.
	if err := avalancheWarp.VerifyWeight(
		accumulatedSignatureWeight.Uint64(),
		totalWeight,
		quorumPercentage,
		warp.WarpQuorumDenominator,
	); err != nil {
		// Not enough signatures, continue processing messages
		log.Debug("Signature weight does not yet meet quorum", zap.Error(err))
		return nil, nil
	}

	// Prune the signature map to the smallest subset whose combined weight still
	// meets quorum. Fewer signers means smaller calldata on destination chains.
	prunedSigMap := pruneSignatureMapToQuorum(
		signatureMap,
		canonicalValidators,
		totalWeight,
		quorumPercentage,
	)

	aggSig, vdrBitSet, err := s.aggregateSignatures(log, prunedSigMap)
	if err != nil {
		msg := "Failed to aggregate signature."
		log.Error(msg, zap.Error(err))
		return nil, fmt.Errorf("%s: %w", msg, err)
	}

	signedMsg, err := avalancheWarp.NewMessage(
		unsignedMessage,
		&avalancheWarp.BitSetSignature{
			Signers:   vdrBitSet.Bytes(),
			Signature: *(*[bls.SignatureLen]byte)(bls.SignatureToBytes(aggSig)),
		},
	)
	if err != nil {
		msg := "Failed to create new signed message"
		log.Error(msg, zap.Error(err))
		return nil, fmt.Errorf("%s: %w", msg, err)
	}
	return signedMsg, nil
}

// pruneSignatureMapToQuorum returns the subset of signatureMap with the
// heaviest validators (greedy by weight desc) whose combined weight is the
// minimum that still meets quorumPercentage. canonicalValidators must be the
// canonical set the signatureMap indices refer to.
func pruneSignatureMapToQuorum(
	signatureMap map[int][bls.SignatureLen]byte,
	canonicalValidators []*validators.Warp,
	totalWeight uint64,
	quorumPercentage uint64,
) map[int][bls.SignatureLen]byte {
	type signerEntry struct {
		idx    int
		weight uint64
	}
	// Build in canonical index order so SliceStable yields a deterministic
	// ordering for validators of equal weight.
	signers := make([]signerEntry, 0, len(signatureMap))
	for i, v := range canonicalValidators {
		if _, ok := signatureMap[i]; !ok {
			continue
		}
		signers = append(signers, signerEntry{idx: i, weight: v.Weight})
	}
	utils.SortDescending(signers, func(s signerEntry) uint64 {
		return s.weight
	})

	pruned := make(map[int][bls.SignatureLen]byte, len(signers))
	// The signers are distinct canonical validators, so their combined weight never exceeds
	// [totalWeight] and fits in a uint64.
	var accumulated uint64
	for _, sgn := range signers {
		pruned[sgn.idx] = signatureMap[sgn.idx]
		accumulated += sgn.weight
		if avalancheWarp.VerifyWeight(
			accumulated, totalWeight, quorumPercentage, warp.WarpQuorumDenominator,
		) == nil {
			break
		}
	}
	return pruned
}

// isValidSignatureResponse tries to generate a signature from the peer.AsyncResponse, then verifies
// the signature against the node's public key. If we are unable to generate the signature or verify
// correctly, false will be returned to indicate no valid signature was found in response.
func (s *SignatureAggregator) isValidSignatureResponse(
	log logging.Logger,
	unsignedMessage *avalancheWarp.UnsignedMessage,
	response message.InboundMessage,
	pubKey *bls.PublicKey,
) (blsSignatureBuf, bool) {
	log = log.With(zap.Stringer("nodeID", response.NodeID))

	appResponse, ok := response.Message.(*p2p.AppResponse)
	if !ok {
		log.Debug("Relayer async response was not an AppResponse")
		return blsSignatureBuf{}, false
	}

	signature, err := s.unmarshalResponse(appResponse.GetAppBytes())
	if err != nil {
		log.Debug("Error unmarshaling signature response", zap.Error(err))
		return blsSignatureBuf{}, false
	}

	// If the node returned an empty signature, then it has not yet seen the warp message. Retry later.
	emptySignature := blsSignatureBuf{}
	if bytes.Equal(signature[:], emptySignature[:]) {
		log.Debug("Response contained an empty signature")
		return blsSignatureBuf{}, false
	}

	sig, err := bls.SignatureFromBytes(signature[:])
	if err != nil {
		log.Debug("Failed to create signature from response")
		return blsSignatureBuf{}, false
	}

	if !bls.Verify(pubKey, sig, unsignedMessage.Bytes()) {
		log.Debug(
			"Failed verification for signature",
			zap.String("pubKey", hex.EncodeToString(bls.PublicKeyToUncompressedBytes(pubKey))),
		)
		return blsSignatureBuf{}, false
	}

	return signature, true
}

// aggregateSignatures constructs a BLS aggregate signature from the collected validator signatures. Also
// returns a bit set representing the validators that are represented in the aggregate signature. The bit
// set is in canonical validator order.
func (s *SignatureAggregator) aggregateSignatures(
	log logging.Logger,
	signatureMap map[int][bls.SignatureLen]byte,
) (*bls.Signature, set.Bits, error) {
	// Aggregate the signatures
	signatures := make([]*bls.Signature, 0, len(signatureMap))
	vdrBitSet := set.NewBits()

	for i, sigBytes := range signatureMap {
		sig, err := bls.SignatureFromBytes(sigBytes[:])
		if err != nil {
			msg := "Failed to unmarshal signature"
			log.Error(msg, zap.Error(err))
			return nil, set.Bits{}, fmt.Errorf("%s: %w", msg, err)
		}
		signatures = append(signatures, sig)
		vdrBitSet.Add(i)
	}

	aggSig, err := bls.AggregateSignatures(signatures)
	if err != nil {
		msg := "Failed to aggregate signatures"
		log.Error(msg, zap.Error(err))
		return nil, set.Bits{}, fmt.Errorf("%s: %w", msg, err)
	}
	return aggSig, vdrBitSet, nil
}

func (s *SignatureAggregator) marshalRequest(
	unsignedMessage *avalancheWarp.UnsignedMessage,
	justification []byte,
) ([]byte, error) {
	messageBytes, err := proto.Marshal(
		&sdk.SignatureRequest{
			Message:       unsignedMessage.Bytes(),
			Justification: justification,
		},
	)
	if err != nil {
		return nil, err
	}
	return networkP2P.PrefixMessage(
		networkP2P.ProtocolPrefix(networkP2P.SignatureRequestHandlerID),
		messageBytes,
	), nil
}

func (s *SignatureAggregator) unmarshalResponse(responseBytes []byte) (blsSignatureBuf, error) {
	// empty responses are valid and indicate the node has not seen the message
	if len(responseBytes) == 0 {
		return blsSignatureBuf{}, nil
	}
	var sigResponse sdk.SignatureResponse
	err := proto.Unmarshal(responseBytes, &sigResponse)
	if err != nil {
		return blsSignatureBuf{}, err
	}
	// An absent signature field is equivalent to an empty response: the node has not
	// seen the message yet.
	if len(sigResponse.Signature) == 0 {
		return blsSignatureBuf{}, nil
	}
	// The signature length is chosen by the responding peer, so it must be validated before
	// the conversion below: converting a slice shorter than the array panics at runtime, and
	// converting a longer one would silently truncate.
	if len(sigResponse.Signature) != bls.SignatureLen {
		return blsSignatureBuf{}, fmt.Errorf(
			"%w: got %d, expected %d",
			errInvalidSignatureLength,
			len(sigResponse.Signature),
			bls.SignatureLen,
		)
	}
	return blsSignatureBuf(sigResponse.Signature), nil
}
