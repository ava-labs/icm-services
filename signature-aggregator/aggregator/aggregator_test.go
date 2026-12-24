package aggregator

import (
	"bytes"
	"context"
	"crypto/rand"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/message"
	"github.com/ava-labs/avalanchego/network/peer"
	"github.com/ava-labs/avalanchego/proto/pb/sdk"
	avagocommon "github.com/ava-labs/avalanchego/snow/engine/common"
	"github.com/ava-labs/avalanchego/snow/validators"
	"github.com/ava-labs/avalanchego/subnets"
	"github.com/ava-labs/avalanchego/utils"
	"github.com/ava-labs/avalanchego/utils/constants"
	"github.com/ava-labs/avalanchego/utils/crypto/bls"
	"github.com/ava-labs/avalanchego/utils/crypto/bls/signer/localsigner"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/avalanchego/utils/set"
	"github.com/ava-labs/avalanchego/vms/platformvm"
	pchainapi "github.com/ava-labs/avalanchego/vms/platformvm/api"
	"github.com/ava-labs/avalanchego/vms/platformvm/warp"
	"github.com/ava-labs/icm-services/peers"
	avago_mocks "github.com/ava-labs/icm-services/peers/avago_mocks"
	client_mocks "github.com/ava-labs/icm-services/peers/clients/mocks"
	"github.com/ava-labs/icm-services/signature-aggregator/metrics"
	icmutils "github.com/ava-labs/icm-services/utils"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/proto"
)

const defaultSignatureRequestTimeout = 20 * time.Second

func instantiateDefaultAggregator(t *testing.T) (
	*SignatureAggregator,
	*peers.AppRequestNetwork,
	*peers.RelayerExternalHandler,
	*avago_mocks.MockNetwork,
	*client_mocks.MockCanonicalValidatorState,
) {
	return instantiateAggregator(t, defaultSignatureRequestTimeout)
}

func instantiateAggregator(
	t *testing.T,
	signatureRequestTimeout time.Duration,
) (
	*SignatureAggregator,
	*peers.AppRequestNetwork,
	*peers.RelayerExternalHandler, // handler for test access
	*avago_mocks.MockNetwork,
	*client_mocks.MockCanonicalValidatorState,
) {
	mockController := gomock.NewController(t)
	mockNetwork := avago_mocks.NewMockNetwork(mockController)
	mockValidatorClient := client_mocks.NewMockCanonicalValidatorState(mockController)

	// Create a new registry for each test to avoid duplicate registration errors
	registry := prometheus.NewRegistry()

	// Create fresh metrics for each test
	testSigAggMetrics := metrics.NewSignatureAggregatorMetrics(registry)
	testMessageCreator, err := message.NewCreator(
		registry,
		constants.DefaultNetworkCompressionType,
		constants.DefaultNetworkMaximumInboundTimeout,
	)
	require.NoError(t, err)

	// Create handler for AppRequestNetwork
	peerMetrics := peers.NewAppRequestNetworkMetrics(registry)
	handler, err := peers.NewRelayerExternalHandler(
		logging.NoLog{},
		peerMetrics,
		registry,
	)
	require.NoError(t, err)

	// Create a real AppRequestNetwork with mocked dependencies
	manager := validators.NewManager()
	appRequestNetwork := peers.NewAppRequestNetworkForTesting(
		mockNetwork,
		handler,
		logging.NoLog{},
		peerMetrics,
		mockValidatorClient,
		manager,
	)

	aggregator, err := NewSignatureAggregator(
		appRequestNetwork,
		testMessageCreator,
		1024,
		testSigAggMetrics,
		mockValidatorClient,
		signatureRequestTimeout,
	)
	require.NoError(t, err)
	// Fail fast when a quorum of validators cannot be connected to. The production default
	// (utils.ConnectToValidatorsTimeout) is 30s, which would exceed the unit test timeout.
	aggregator.connectToValidatorsTimeout = 5 * time.Second

	// Return the AppRequestNetwork, handler (for injecting responses), and mocks so tests can set expectations
	return aggregator, appRequestNetwork, handler, mockNetwork, mockValidatorClient
}

// Generate the validator values.
type validatorInfo struct {
	nodeID            ids.NodeID
	blsSigner         *localsigner.LocalSigner
	blsPublicKey      *bls.PublicKey
	blsPublicKeyBytes []byte
	weight            uint64
}

func (v validatorInfo) Compare(o validatorInfo) int {
	return bytes.Compare(v.blsPublicKeyBytes, o.blsPublicKeyBytes)
}

func makeConnectedValidators(validatorCount int) (*peers.CanonicalValidators, []*localsigner.LocalSigner) {
	weights := make([]uint64, validatorCount)
	for i := range weights {
		weights[i] = 1
	}
	return makeConnectedValidatorsWithWeights(weights)
}

func TestCreateSignedMessageFailsWithNoValidators(t *testing.T) {
	aggregator, _, _, mockNetwork, mockValidatorClient := instantiateDefaultAggregator(t)
	msg, err := warp.NewUnsignedMessage(0, ids.Empty, []byte{})
	require.NoError(t, err)
	mockValidatorClient.EXPECT().GetSubnetID(gomock.Any(), ids.Empty).Return(ids.Empty, nil).AnyTimes()
	// TrackSubnet is on AppRequestNetwork - no mock needed
	mockValidatorClient.EXPECT().GetProposedValidators(gomock.Any(), ids.Empty).Return(
		validators.WarpSet{
			Validators:  []*validators.Warp{},
			TotalWeight: 0,
		},
		nil,
	).AnyTimes()
	mockValidatorClient.EXPECT().GetAllValidatorSets(gomock.Any(), gomock.Any()).Return(
		map[ids.ID]validators.WarpSet{
			ids.Empty: validators.WarpSet{
				Validators:  []*validators.Warp{},
				TotalWeight: 0,
			},
		},
		nil,
	).AnyTimes()
	mockNetwork.EXPECT().PeerInfo(gomock.Any()).Return([]peer.Info{}).AnyTimes()
	_, err = aggregator.CreateSignedMessage(
		t.Context(), logging.NoLog{}, msg, nil, ids.Empty, 80, pchainapi.ProposedHeight)
	require.ErrorContains(t, err, "no signatures")
}

// A request that cannot fit in a p2p message must be rejected before the signing subnet is
// resolved or any validator is contacted. The mocks carry no expectations, so any lookup or
// send would fail the test.
func TestCreateSignedMessageRejectsOversizedRequest(t *testing.T) {
	aggregator, _, _, _, _ := instantiateDefaultAggregator(t)
	msg, err := warp.NewUnsignedMessage(constants.UnitTestID, ids.GenerateTestID(), utils.RandomBytes(1234))
	require.NoError(t, err)

	// The justification alone fills the limit, so with the message and framing the request exceeds it.
	justification := utils.RandomBytes(MaxRequestSize)
	_, err = aggregator.CreateSignedMessage(
		t.Context(), logging.NoLog{}, msg, justification, ids.Empty, 67, pchainapi.ProposedHeight)
	require.ErrorIs(t, err, ErrRequestTooLarge)
}

func TestCreateSignedMessageFailsWithoutSufficientConnectedStake(t *testing.T) {
	aggregator, _, _, mockNetwork, mockValidatorClient := instantiateDefaultAggregator(t)
	msg, err := warp.NewUnsignedMessage(0, ids.Empty, []byte{})
	require.NoError(t, err)
	mockValidatorClient.EXPECT().GetSubnetID(gomock.Any(), ids.Empty).Return(ids.Empty, nil)
	// TrackSubnet is on AppRequestNetwork - no mock needed
	mockValidatorClient.EXPECT().GetAllValidatorSets(gomock.Any(), gomock.Any()).Return(
		map[ids.ID]validators.WarpSet{
			ids.Empty: validators.WarpSet{
				Validators:  []*validators.Warp{},
				TotalWeight: 1,
			},
		},
		nil,
	).AnyTimes()
	mockValidatorClient.EXPECT().GetProposedValidators(gomock.Any(), ids.Empty).Return(
		validators.WarpSet{
			Validators:  []*validators.Warp{},
			TotalWeight: 1,
		},
		nil,
	).AnyTimes()
	mockNetwork.EXPECT().PeerInfo(gomock.Any()).Return([]peer.Info{}).AnyTimes()
	_, err = aggregator.CreateSignedMessage(
		t.Context(), logging.NoLog{}, msg, nil, ids.Empty, 80, pchainapi.ProposedHeight)
	require.ErrorContains(
		t,
		err,
		"failed to connect to a threshold of stake",
	)
}

// A request that is abandoned while the aggregator is retrying to connect to a quorum of
// validators must stop retrying, rather than run for the rest of the retry period. Over the API
// it would otherwise keep holding a connection that its client has already given up.
func TestCreateSignedMessageStopsConnectingWhenContextIsDone(t *testing.T) {
	aggregator, _, _, mockNetwork, mockValidatorClient := instantiateDefaultAggregator(t)
	msg, err := warp.NewUnsignedMessage(0, ids.Empty, []byte{})
	require.NoError(t, err)
	mockValidatorClient.EXPECT().GetSubnetID(gomock.Any(), ids.Empty).Return(ids.Empty, nil)

	// Abandon the request once the aggregator has found too little connected stake at least
	// once, so that it is retrying.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	attempts := 0
	mockValidatorClient.EXPECT().GetAllValidatorSets(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, uint64) (map[ids.ID]validators.WarpSet, error) {
			attempts++
			if attempts == 2 {
				cancel()
			}
			return map[ids.ID]validators.WarpSet{
				ids.Empty: {
					Validators:  []*validators.Warp{},
					TotalWeight: 1,
				},
			}, nil
		},
	).AnyTimes()
	mockValidatorClient.EXPECT().GetProposedValidators(gomock.Any(), ids.Empty).Return(
		validators.WarpSet{
			Validators:  []*validators.Warp{},
			TotalWeight: 1,
		},
		nil,
	).AnyTimes()
	mockNetwork.EXPECT().PeerInfo(gomock.Any()).Return([]peer.Info{}).AnyTimes()

	_, err = aggregator.CreateSignedMessage(
		ctx, logging.NoLog{}, msg, nil, ids.Empty, 80, pchainapi.ProposedHeight)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 2, attempts)
}

func makeAppRequests(
	chainID ids.ID,
	requestID uint32,
	connectedValidators *peers.CanonicalValidators,
) []ids.RequestID {
	var appRequests []ids.RequestID
	for _, validator := range connectedValidators.ValidatorSet.Validators {
		for _, nodeID := range validator.NodeIDs {
			appRequests = append(
				appRequests,
				ids.RequestID{
					NodeID:    nodeID,
					ChainID:   chainID,
					RequestID: requestID,
					Op: byte(
						message.AppResponseOp,
					),
				},
			)
		}
	}
	return appRequests
}

func TestCreateSignedMessageRetriesAndFailsWithoutP2PResponses(t *testing.T) {
	aggregator, _, _, mockNetwork, mockValidatorClient := instantiateAggregator(t, 100*time.Millisecond)

	var (
		connectedValidators, _ = makeConnectedValidators(2)
		requestID              = aggregator.currentRequestID.Load() + 2
	)

	chainID := ids.GenerateTestID()

	msg, err := warp.NewUnsignedMessage(0, chainID, []byte{})
	require.NoError(t, err)

	subnetID := ids.GenerateTestID()
	mockValidatorClient.EXPECT().GetSubnetID(gomock.Any(), chainID).Return(
		subnetID,
		nil,
	).AnyTimes()

	// TrackSubnet is on AppRequestNetwork - no mock needed
	mockValidatorClient.EXPECT().GetProposedValidators(
		gomock.Any(), subnetID,
	).Return(
		connectedValidators.ValidatorSet,
		nil,
	).AnyTimes()

	mockValidatorClient.EXPECT().GetAllValidatorSets(gomock.Any(), gomock.Any()).Return(
		map[ids.ID]validators.WarpSet{
			subnetID: connectedValidators.ValidatorSet,
		},
		nil,
	).AnyTimes()

	// Mock PeerInfo to return connected peers
	var peerInfos []peer.Info
	for nodeID := range connectedValidators.ConnectedNodes {
		peerInfos = append(peerInfos, peer.Info{ID: nodeID})
	}
	mockNetwork.EXPECT().PeerInfo(gomock.Any()).Return(peerInfos).AnyTimes()

	appRequests := makeAppRequests(chainID, requestID, connectedValidators)
	var nodeIDs set.Set[ids.NodeID]
	for _, appRequest := range appRequests {
		nodeIDs.Add(appRequest.NodeID)
	}

	mockNetwork.EXPECT().Send(
		gomock.Any(),
		gomock.Any(),
		subnetID,
		subnets.NoOpAllower,
	).AnyTimes()

	mockValidatorClient.EXPECT().GetSubnet(gomock.Any(), subnetID).Return(
		platformvm.GetSubnetClientResponse{},
		nil,
	).Times(1)

	_, err = aggregator.CreateSignedMessage(
		t.Context(), logging.NoLog{}, msg, nil, subnetID, 80, pchainapi.ProposedHeight)
	require.ErrorIs(
		t,
		err,
		ErrNotEnoughSignatures,
	)
}

func TestCreateSignedMessageSucceeds(t *testing.T) {
	// The test sets up valid signature responses from 4 of 5 equally weighted validators.
	testCases := []struct {
		name                     string
		requiredQuorumPercentage uint64
	}{
		{
			name:                     "Succeeds with buffer",
			requiredQuorumPercentage: 67,
		},
		{
			name:                     "Succeeds without buffer",
			requiredQuorumPercentage: 80,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var msg *warp.UnsignedMessage // to be signed
			chainID := ids.GenerateTestID()
			networkID := constants.UnitTestID
			msg, err := warp.NewUnsignedMessage(
				networkID,
				chainID,
				utils.RandomBytes(1234),
			)
			require.NoError(t, err)

			// the signers:
			connectedValidators, validatorSigners := makeConnectedValidators(5)

			// prime the aggregator:

			aggregator, _, handler, mockNetwork, mockValidatorClient := instantiateDefaultAggregator(t)

			subnetID := ids.GenerateTestID()
			mockValidatorClient.EXPECT().GetSubnetID(gomock.Any(), chainID).Return(
				subnetID,
				nil,
			).AnyTimes()

			// TrackSubnet is on AppRequestNetwork - no mock needed
			mockValidatorClient.EXPECT().GetProposedValidators(gomock.Any(), subnetID).Return(
				connectedValidators.ValidatorSet,
				nil,
			).AnyTimes()

			mockValidatorClient.EXPECT().GetAllValidatorSets(gomock.Any(), gomock.Any()).Return(
				map[ids.ID]validators.WarpSet{
					subnetID: connectedValidators.ValidatorSet,
				},
				nil,
			).AnyTimes()

			// Mock PeerInfo to return connected peers
			var peerInfos []peer.Info
			for nodeID := range connectedValidators.ConnectedNodes {
				peerInfos = append(peerInfos, peer.Info{ID: nodeID})
			}
			mockNetwork.EXPECT().PeerInfo(gomock.Any()).Return(peerInfos).AnyTimes()

			mockValidatorClient.EXPECT().GetSubnet(gomock.Any(), subnetID).Return(
				platformvm.GetSubnetClientResponse{},
				nil,
			).Times(1)

			// prime the signers' responses:

			requestID := aggregator.currentRequestID.Load() + 2

			appRequests := makeAppRequests(chainID, requestID, connectedValidators)

			var nodeIDs set.Set[ids.NodeID]
			for _, appRequest := range appRequests {
				nodeIDs.Add(appRequest.NodeID)
			}

			// Set up mock to inject responses when Send is called
			mockNetwork.EXPECT().Send(
				gomock.Any(),
				gomock.Any(), // common.SendConfig
				subnetID,
				subnets.NoOpAllower,
			).Times(1).DoAndReturn(
				func(
					outboundMsg *message.OutboundMessage,
					config interface{},
					subnetID ids.ID,
					allower interface{},
				) set.Set[ids.NodeID] {
					// Inject responses in a goroutine after Send is called
					// This simulates the network receiving responses from validators
					go func() {
						// Small delay to ensure the aggregator has registered and is waiting
						time.Sleep(10 * time.Millisecond)

						// Send responses through the handler
						for i, appRequest := range appRequests {
							validatorSigner := validatorSigners[connectedValidators.NodeValidatorIndexMap[appRequest.NodeID]]

							// Simulate 1 of 5 validators responding with an invalid signature
							var signatureBytes []byte
							if i == len(appRequests)-1 {
								signatureBytes = make([]byte, 0)
							} else {
								signature, signErr := validatorSigner.Sign(msg.Bytes())
								if signErr != nil {
									t.Logf("Failed to sign: %v", signErr)
									continue
								}
								signatureBytes = bls.SignatureToBytes(signature)
							}

							responseBytes, marshalErr := proto.Marshal(
								&sdk.SignatureResponse{
									Signature: signatureBytes,
								},
							)
							if marshalErr != nil {
								t.Logf("Failed to marshal: %v", marshalErr)
								continue
							}

							// Create an inbound app response message and send it through the handler
							inboundMsg := message.InboundAppResponse(
								chainID,
								requestID,
								responseBytes,
								appRequest.NodeID,
							)
							// Call the handler directly to inject the response
							handler.HandleInbound(context.Background(), inboundMsg)
						}
					}()
					return nodeIDs
				})

			// aggregate the signatures:
			// This should still succeed because we have 4 out of 5 valid signatures,
			// even though we're not able to get the quorum percentage buffer.
			signedMessage, err := aggregator.CreateSignedMessage(
				t.Context(),
				logging.NoLog{},
				msg,
				nil,
				subnetID,
				tc.requiredQuorumPercentage,
				pchainapi.ProposedHeight, // Use ProposedHeight for current validators
			)
			require.NoError(t, err)

			verifyErr := signedMessage.Signature.Verify(
				msg,
				networkID,
				connectedValidators.ValidatorSet,
				tc.requiredQuorumPercentage,
				100,
			)
			require.NoError(t, verifyErr)
		})
	}
}

func TestCopyValidatorsSortedByWeight(t *testing.T) {
	// Three connected validators with distinct weights.
	connected, _ := makeConnectedValidatorsWithWeights([]uint64{5, 10, 1})

	sorted := copyValidatorsSortedByWeight(connected.ValidatorSet.Validators)
	require.Len(t, sorted, 3)
	// Sorted by descending weight.
	require.Equal(t, uint64(10), sorted[0].Weight)
	require.Equal(t, uint64(5), sorted[1].Weight)
	require.Equal(t, uint64(1), sorted[2].Weight)
}

// validatorByWeight returns the canonical validator with the given weight.
func validatorByWeight(t *testing.T, connected *peers.CanonicalValidators, weight uint64) *validators.Warp {
	t.Helper()
	for _, v := range connected.ValidatorSet.Validators {
		if v.Weight == weight {
			return v
		}
	}
	t.Fatalf("no validator with weight %d", weight)
	return nil
}

func TestNodesToQuery(t *testing.T) {
	noneSigned := set.NewSet[PublicKeyBytes](0)
	// Each validator has a single node, so the returned set size equals the number of
	// selected validators.
	t.Run("single dominant validator covers the stake", func(t *testing.T) {
		connected, _ := makeConnectedValidatorsWithWeights([]uint64{1000, 1, 1, 1, 1, 1, 1, 1})
		sorted := copyValidatorsSortedByWeight(connected.ValidatorSet.Validators)
		total := connected.ValidatorSet.TotalWeight
		nodes := nodesToQuery(sorted, noneSigned, connected.ConnectedNodes, total, queryStakePercentage)
		// The dominant validator alone exceeds the coverage goal and the rest fall below the
		// tiny-validator threshold, so only the dominant validator is queried.
		require.Equal(t, 1, nodes.Len())
	})

	t.Run("queries multiple validators to cover the stake", func(t *testing.T) {
		connected, _ := makeConnectedValidatorsWithWeights([]uint64{40, 30, 20, 10})
		sorted := copyValidatorsSortedByWeight(connected.ValidatorSet.Validators)
		total := connected.ValidatorSet.TotalWeight
		nodes := nodesToQuery(sorted, noneSigned, connected.ConnectedNodes, total, queryStakePercentage)
		// No proper subset covers 95% of stake, so every validator is queried.
		require.Equal(t, 4, nodes.Len())
	})

	t.Run("skips the long tail of tiny validators", func(t *testing.T) {
		connected, _ := makeConnectedValidatorsWithWeights([]uint64{500, 400, 50, 1, 1, 1, 1, 1})
		sorted := copyValidatorsSortedByWeight(connected.ValidatorSet.Validators)
		total := connected.ValidatorSet.TotalWeight
		nodes := nodesToQuery(sorted, noneSigned, connected.ConnectedNodes, total, queryStakePercentage)
		// The three largest validators cover 95% of stake; the five 1-weight validators are
		// each below 1% of total stake and are skipped.
		require.Equal(t, 3, nodes.Len())
	})

	t.Run("a higher coverage goal queries further into the tail", func(t *testing.T) {
		connected, _ := makeConnectedValidatorsWithWeights([]uint64{500, 400, 50, 1, 1, 1, 1, 1})
		sorted := copyValidatorsSortedByWeight(connected.ValidatorSet.Validators)
		// A coverage goal of 100% forces every validator to be queried.
		nodes := nodesToQuery(sorted, noneSigned, connected.ConnectedNodes, connected.ValidatorSet.TotalWeight, 100)
		require.Equal(t, 8, nodes.Len())
	})

	t.Run("skips validators with no connected node", func(t *testing.T) {
		connected, _ := makeConnectedValidatorsWithWeights([]uint64{10, 5, 1})
		sorted := copyValidatorsSortedByWeight(connected.ValidatorSet.Validators)
		// Disconnect the highest-weight validator's only node.
		require.Equal(t, uint64(10), sorted[0].Weight)
		connected.ConnectedNodes.Remove(sorted[0].NodeIDs[0])

		nodes := nodesToQuery(sorted, noneSigned, connected.ConnectedNodes, connected.ValidatorSet.TotalWeight, 100)
		// The disconnected validator is skipped; only the two connected ones are queried.
		require.Equal(t, 2, nodes.Len())
		require.False(t, nodes.Contains(sorted[0].NodeIDs[0]))
	})

	t.Run("cached validator is not re-queried", func(t *testing.T) {
		connected, _ := makeConnectedValidatorsWithWeights([]uint64{5, 10, 1})
		sorted := copyValidatorsSortedByWeight(connected.ValidatorSet.Validators)
		top := validatorByWeight(t, connected, 10)
		signed := set.NewSet[PublicKeyBytes](1)
		signed.Add(PublicKeyBytes(top.PublicKeyBytes))

		nodes := nodesToQuery(sorted, signed, connected.ConnectedNodes, connected.ValidatorSet.TotalWeight, 100)
		// The cached validator's node is not queried; the other two are.
		require.Equal(t, 2, nodes.Len())
		require.False(t, nodes.Contains(top.NodeIDs[0]))
	})

	t.Run("cached weight counts toward the coverage goal", func(t *testing.T) {
		connected, _ := makeConnectedValidatorsWithWeights([]uint64{1000, 1, 1, 1, 1, 1, 1, 1})
		sorted := copyValidatorsSortedByWeight(connected.ValidatorSet.Validators)
		dominant := validatorByWeight(t, connected, 1000)
		signed := set.NewSet[PublicKeyBytes](1)
		signed.Add(PublicKeyBytes(dominant.PublicKeyBytes))

		total := connected.ValidatorSet.TotalWeight
		nodes := nodesToQuery(sorted, signed, connected.ConnectedNodes, total, queryStakePercentage)
		// The cached dominant validator already covers >95% of stake, so the tiny-validator
		// tail is skipped and no node is queried.
		require.Equal(t, 0, nodes.Len())
	})
}

func TestWeightAtLeastPercent(t *testing.T) {
	tests := []struct {
		name        string
		weight      uint64
		totalWeight uint64
		percent     uint64
		expected    bool
	}{
		{name: "exactly at threshold", weight: 67, totalWeight: 100, percent: 67, expected: true},
		{name: "above threshold", weight: 80, totalWeight: 100, percent: 67, expected: true},
		{name: "below threshold", weight: 66, totalWeight: 100, percent: 67, expected: false},
		{name: "exactly one percent", weight: 1, totalWeight: 100, percent: 1, expected: true},
		{name: "below one percent", weight: 1, totalWeight: 101, percent: 1, expected: false},
		{name: "ceil boundary", weight: 5, totalWeight: 7, percent: 67, expected: true}, // 5*100 >= 7*67 -> 500 >= 469
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, weightAtLeastPercent(tc.weight, tc.totalWeight, tc.percent))
		})
	}
}

// TestCreateSignedMessagePrioritizesHighWeightValidators verifies that the aggregator
// prioritizes the highest-weight validators and does not fan out to the entire validator
// set when a small batch already covers quorum.
func TestCreateSignedMessagePrioritizesHighWeightValidators(t *testing.T) {
	// One dominant validator at weight 1000 and seven small validators at weight 1 each.
	// The dominant validator alone covers >95% of stake and the rest fall below the
	// tiny-validator threshold, so the aggregator should query only the dominant validator
	// rather than fanning out to the whole set.
	weights := append([]uint64{1000}, make([]uint64, 7)...)
	for i := 1; i < len(weights); i++ {
		weights[i] = 1
	}
	connectedValidators, validatorSigners := makeConnectedValidatorsWithWeights(weights)
	require.Greater(t, len(connectedValidators.ValidatorSet.Validators), 1)

	// Locate the dominant validator's canonical index.
	dominantIdx := -1
	for i, v := range connectedValidators.ValidatorSet.Validators {
		if v.Weight == 1000 {
			dominantIdx = i
			break
		}
	}
	require.NotEqual(t, -1, dominantIdx)
	dominantNodeID := connectedValidators.ValidatorSet.Validators[dominantIdx].NodeIDs[0]

	chainID := ids.GenerateTestID()
	networkID := constants.UnitTestID
	msg, err := warp.NewUnsignedMessage(networkID, chainID, utils.RandomBytes(64))
	require.NoError(t, err)

	aggregator, _, handler, mockNetwork, mockValidatorClient := instantiateDefaultAggregator(t)

	subnetID := ids.GenerateTestID()
	mockValidatorClient.EXPECT().GetSubnetID(gomock.Any(), chainID).Return(subnetID, nil).AnyTimes()
	mockValidatorClient.EXPECT().GetProposedValidators(gomock.Any(), subnetID).Return(
		connectedValidators.ValidatorSet, nil,
	).AnyTimes()
	mockValidatorClient.EXPECT().GetAllValidatorSets(gomock.Any(), gomock.Any()).Return(
		map[ids.ID]validators.WarpSet{subnetID: connectedValidators.ValidatorSet}, nil,
	).AnyTimes()

	var peerInfos []peer.Info
	for nodeID := range connectedValidators.ConnectedNodes {
		peerInfos = append(peerInfos, peer.Info{ID: nodeID})
	}
	mockNetwork.EXPECT().PeerInfo(gomock.Any()).Return(peerInfos).AnyTimes()
	mockValidatorClient.EXPECT().GetSubnet(gomock.Any(), subnetID).Return(
		platformvm.GetSubnetClientResponse{}, nil,
	).Times(1)

	// The aggregator should issue a single request to just the dominant validator, rather
	// than fanning out to the whole set.
	mockNetwork.EXPECT().Send(
		gomock.Any(), gomock.Any(), subnetID, subnets.NoOpAllower,
	).Times(1).DoAndReturn(
		func(
			outboundMsg *message.OutboundMessage,
			config interface{},
			subnetID ids.ID,
			allower interface{},
		) set.Set[ids.NodeID] {
			sendConfig, ok := config.(avagocommon.SendConfig)
			require.True(t, ok)
			require.Equal(t, 1, sendConfig.NodeIDs.Len())
			require.True(t, sendConfig.NodeIDs.Contains(dominantNodeID))

			currentRequestID := aggregator.currentRequestID.Load()
			go func() {
				time.Sleep(10 * time.Millisecond)
				signature, err := validatorSigners[dominantIdx].Sign(msg.Bytes())
				if err != nil {
					t.Logf("failed to sign: %v", err)
					return
				}
				responseBytes, err := proto.Marshal(&sdk.SignatureResponse{
					Signature: bls.SignatureToBytes(signature),
				})
				if err != nil {
					t.Logf("failed to marshal: %v", err)
					return
				}
				handler.HandleInbound(
					context.Background(),
					message.InboundAppResponse(chainID, currentRequestID, responseBytes, dominantNodeID),
				)
			}()
			return sendConfig.NodeIDs
		},
	)

	signedMessage, err := aggregator.CreateSignedMessage(
		t.Context(), logging.NoLog{}, msg, nil, subnetID,
		51, // 51% required quorum.
		pchainapi.ProposedHeight,
	)
	require.NoError(t, err)
	require.NoError(t, signedMessage.Signature.Verify(
		msg, networkID, connectedValidators.ValidatorSet, 51, 100,
	))
}

// TestCreateSignedMessageReachesQuorumWhenAQueriedValidatorIsSilent verifies that, after
// issuing its single weight-prioritized request, the aggregator still reaches quorum from
// the validators that do respond even if one of the queried validators stays silent.
func TestCreateSignedMessageReachesQuorumWhenAQueriedValidatorIsSilent(t *testing.T) {
	// Two equal-weight validators. Both are needed to cover 95% of stake, so both are
	// queried in the single request. A 40% quorum is met by either one alone, so the
	// aggregator should succeed even though one validator never responds.
	connectedValidators, validatorSigners := makeConnectedValidatorsWithWeights([]uint64{50, 50})
	require.Len(t, connectedValidators.ValidatorSet.Validators, 2)

	silentNodeID := connectedValidators.ValidatorSet.Validators[0].NodeIDs[0]

	chainID := ids.GenerateTestID()
	networkID := constants.UnitTestID
	msg, err := warp.NewUnsignedMessage(networkID, chainID, utils.RandomBytes(64))
	require.NoError(t, err)

	aggregator, _, handler, mockNetwork, mockValidatorClient := instantiateDefaultAggregator(t)

	subnetID := ids.GenerateTestID()
	mockValidatorClient.EXPECT().GetSubnetID(gomock.Any(), chainID).Return(subnetID, nil).AnyTimes()
	mockValidatorClient.EXPECT().GetProposedValidators(gomock.Any(), subnetID).Return(
		connectedValidators.ValidatorSet, nil,
	).AnyTimes()
	mockValidatorClient.EXPECT().GetAllValidatorSets(gomock.Any(), gomock.Any()).Return(
		map[ids.ID]validators.WarpSet{subnetID: connectedValidators.ValidatorSet}, nil,
	).AnyTimes()

	var peerInfos []peer.Info
	for nodeID := range connectedValidators.ConnectedNodes {
		peerInfos = append(peerInfos, peer.Info{ID: nodeID})
	}
	mockNetwork.EXPECT().PeerInfo(gomock.Any()).Return(peerInfos).AnyTimes()
	mockValidatorClient.EXPECT().GetSubnet(gomock.Any(), subnetID).Return(
		platformvm.GetSubnetClientResponse{}, nil,
	).Times(1)

	// A single request is sent to both validators.
	mockNetwork.EXPECT().Send(
		gomock.Any(), gomock.Any(), subnetID, subnets.NoOpAllower,
	).Times(1).DoAndReturn(
		func(
			outboundMsg *message.OutboundMessage,
			config interface{},
			subnetID ids.ID,
			allower interface{},
		) set.Set[ids.NodeID] {
			sendConfig, ok := config.(avagocommon.SendConfig)
			require.True(t, ok)
			require.Equal(t, 2, sendConfig.NodeIDs.Len())
			currentRequestID := aggregator.currentRequestID.Load()

			// Respond on behalf of every queried validator except the silent one.
			go func() {
				time.Sleep(10 * time.Millisecond)
				for nodeID := range sendConfig.NodeIDs {
					if nodeID == silentNodeID {
						continue
					}
					idx := connectedValidators.NodeValidatorIndexMap[nodeID]
					signature, err := validatorSigners[idx].Sign(msg.Bytes())
					if err != nil {
						t.Logf("failed to sign: %v", err)
						continue
					}
					responseBytes, err := proto.Marshal(&sdk.SignatureResponse{
						Signature: bls.SignatureToBytes(signature),
					})
					if err != nil {
						t.Logf("failed to marshal: %v", err)
						continue
					}
					handler.HandleInbound(
						context.Background(),
						message.InboundAppResponse(chainID, currentRequestID, responseBytes, nodeID),
					)
				}
			}()
			return sendConfig.NodeIDs
		},
	)

	signedMessage, err := aggregator.CreateSignedMessage(
		t.Context(), logging.NoLog{}, msg, nil, subnetID,
		40, // 40% required quorum.
		pchainapi.ProposedHeight,
	)
	require.NoError(t, err)
	require.NoError(t, signedMessage.Signature.Verify(
		msg, networkID, connectedValidators.ValidatorSet, 40, 100,
	))
}

// TestCreateSignedMessageCountsResponsesDeliveredDuringSend verifies that response tracking is
// registered before the AppRequest is sent: responses that arrive while Send is still executing
// (the fastest a real validator could possibly reply) must be attributed and counted, and nodes
// the send did not reach must be dropped from the expected-response set so the request still
// completes.
func TestCreateSignedMessageCountsResponsesDeliveredDuringSend(t *testing.T) {
	connectedValidators, validatorSigners := makeConnectedValidators(5)
	unreachedNodeID := connectedValidators.ValidatorSet.Validators[0].NodeIDs[0]

	chainID := ids.GenerateTestID()
	networkID := constants.UnitTestID
	msg, err := warp.NewUnsignedMessage(networkID, chainID, utils.RandomBytes(64))
	require.NoError(t, err)

	aggregator, _, handler, mockNetwork, mockValidatorClient := instantiateDefaultAggregator(t)

	subnetID := ids.GenerateTestID()
	mockValidatorClient.EXPECT().GetSubnetID(gomock.Any(), chainID).Return(subnetID, nil).AnyTimes()
	mockValidatorClient.EXPECT().GetProposedValidators(gomock.Any(), subnetID).Return(
		connectedValidators.ValidatorSet, nil,
	).AnyTimes()
	mockValidatorClient.EXPECT().GetAllValidatorSets(gomock.Any(), gomock.Any()).Return(
		map[ids.ID]validators.WarpSet{subnetID: connectedValidators.ValidatorSet}, nil,
	).AnyTimes()

	var peerInfos []peer.Info
	for nodeID := range connectedValidators.ConnectedNodes {
		peerInfos = append(peerInfos, peer.Info{ID: nodeID})
	}
	mockNetwork.EXPECT().PeerInfo(gomock.Any()).Return(peerInfos).AnyTimes()
	mockValidatorClient.EXPECT().GetSubnet(gomock.Any(), subnetID).Return(
		platformvm.GetSubnetClientResponse{}, nil,
	).Times(1)

	mockNetwork.EXPECT().Send(
		gomock.Any(), gomock.Any(), subnetID, subnets.NoOpAllower,
	).Times(1).DoAndReturn(
		func(
			outboundMsg *message.OutboundMessage,
			config interface{},
			subnetID ids.ID,
			allower interface{},
		) set.Set[ids.NodeID] {
			sendConfig, ok := config.(avagocommon.SendConfig)
			require.True(t, ok)
			require.True(t, sendConfig.NodeIDs.Contains(unreachedNodeID))
			currentRequestID := aggregator.currentRequestID.Load()

			// Deliver every reached validator's response synchronously, i.e. before Send has
			// even returned to the aggregator. One node is reported as not reached.
			sentTo := set.NewSet[ids.NodeID](sendConfig.NodeIDs.Len())
			for nodeID := range sendConfig.NodeIDs {
				if nodeID == unreachedNodeID {
					continue
				}
				sentTo.Add(nodeID)
				idx := connectedValidators.NodeValidatorIndexMap[nodeID]
				signature, err := validatorSigners[idx].Sign(msg.Bytes())
				require.NoError(t, err)
				responseBytes, err := proto.Marshal(&sdk.SignatureResponse{
					Signature: bls.SignatureToBytes(signature),
				})
				require.NoError(t, err)
				handler.HandleInbound(
					context.Background(),
					message.InboundAppResponse(chainID, currentRequestID, responseBytes, nodeID),
				)
			}
			return sentTo
		},
	)

	signedMessage, err := aggregator.CreateSignedMessage(
		t.Context(), logging.NoLog{}, msg, nil, subnetID, 67, pchainapi.ProposedHeight,
	)
	require.NoError(t, err)
	require.NoError(t, signedMessage.Signature.Verify(
		msg, networkID, connectedValidators.ValidatorSet, 67, 100,
	))
}

func TestUnmarshalResponse(t *testing.T) {
	aggregator, _, _, _, _ := instantiateDefaultAggregator(t)

	emptySignatureResponse, err := proto.Marshal(&sdk.SignatureResponse{Signature: []byte{}})
	require.NoError(t, err)

	randSignature := make([]byte, bls.SignatureLen)
	_, err = rand.Read(randSignature)
	require.NoError(t, err)
	var expectedRandSignature blsSignatureBuf
	copy(expectedRandSignature[:], randSignature)

	randSignatureResponse, err := proto.Marshal(&sdk.SignatureResponse{Signature: randSignature})
	require.NoError(t, err)

	shortSignatureResponse, err := proto.Marshal(&sdk.SignatureResponse{Signature: randSignature[:bls.SignatureLen-1]})
	require.NoError(t, err)

	longSignatureResponse, err := proto.Marshal(&sdk.SignatureResponse{
		Signature: append(slices.Clone(randSignature), 0xff),
	})
	require.NoError(t, err)

	testCases := []struct {
		name              string
		appResponseBytes  []byte
		expectedSignature blsSignatureBuf
		expectedErr       error
	}{
		{
			name:              "empty slice",
			appResponseBytes:  []byte{},
			expectedSignature: blsSignatureBuf{},
		},
		{
			name:              "nil slice",
			appResponseBytes:  nil,
			expectedSignature: blsSignatureBuf{},
		},
		{
			name:              "empty signature",
			appResponseBytes:  emptySignatureResponse,
			expectedSignature: blsSignatureBuf{},
		},
		{
			name:              "random signature",
			appResponseBytes:  randSignatureResponse,
			expectedSignature: expectedRandSignature,
		},
		{
			// A non-empty protobuf carrying only an unknown field leaves the signature
			// absent, which must be treated like an empty response rather than converted.
			name:              "absent signature with unknown field",
			appResponseBytes:  []byte{0x78, 0x01},
			expectedSignature: blsSignatureBuf{},
		},
		{
			name:              "single byte signature",
			appResponseBytes:  []byte{0x0a, 0x01, 0xff},
			expectedSignature: blsSignatureBuf{},
			expectedErr:       errInvalidSignatureLength,
		},
		{
			name:              "short signature",
			appResponseBytes:  shortSignatureResponse,
			expectedSignature: blsSignatureBuf{},
			expectedErr:       errInvalidSignatureLength,
		},
		{
			name:              "long signature",
			appResponseBytes:  longSignatureResponse,
			expectedSignature: blsSignatureBuf{},
			expectedErr:       errInvalidSignatureLength,
		},
		{
			name:              "malformed protobuf",
			appResponseBytes:  []byte{0xff, 0xff, 0xff},
			expectedSignature: blsSignatureBuf{},
			expectedErr:       proto.Error,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// A peer-controlled response must never panic the aggregation goroutine.
			signature, err := aggregator.unmarshalResponse(tc.appResponseBytes)
			if tc.expectedErr != nil {
				require.ErrorIs(t, err, tc.expectedErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.expectedSignature, signature)
		})
	}
}

func TestGetExcludedValidators(t *testing.T) {
	underFunded := minimumL1ValidatorBalance - 1
	funded := minimumL1ValidatorBalance

	nodeID1 := ids.GenerateTestNodeID()
	validationID1 := ids.GenerateTestID()
	nodeID2 := ids.GenerateTestNodeID()
	validationID2 := ids.GenerateTestID()
	nodeID3 := ids.GenerateTestNodeID()
	validationID3 := ids.GenerateTestID()

	testCases := []struct {
		name         string
		l1Validators []platformvm.ClientPermissionlessValidator
		connected    *peers.CanonicalValidators
		excludedIdx  []int // Indices of validators that should be excluded
	}{
		{
			name: "all underfunded",
			l1Validators: []platformvm.ClientPermissionlessValidator{
				{
					ClientStaker: platformvm.ClientStaker{NodeID: nodeID1},
					ClientL1Validator: platformvm.ClientL1Validator{
						ValidationID: &validationID1,
						Balance:      &underFunded,
					},
				},
				{
					ClientStaker: platformvm.ClientStaker{NodeID: nodeID2},
					ClientL1Validator: platformvm.ClientL1Validator{
						ValidationID: &validationID2,
						Balance:      &underFunded,
					},
				},
			},
			connected: &peers.CanonicalValidators{
				ValidatorSet: validators.WarpSet{
					Validators: []*validators.Warp{
						{NodeIDs: []ids.NodeID{nodeID1}},
						{NodeIDs: []ids.NodeID{nodeID2}},
					},
				},
			},
			excludedIdx: []int{0, 1},
		},
		{
			name: "all funded",
			l1Validators: []platformvm.ClientPermissionlessValidator{
				{
					ClientStaker: platformvm.ClientStaker{NodeID: nodeID1},
					ClientL1Validator: platformvm.ClientL1Validator{
						ValidationID: &validationID1,
						Balance:      &funded,
					},
				},
				{
					ClientStaker: platformvm.ClientStaker{NodeID: nodeID2},
					ClientL1Validator: platformvm.ClientL1Validator{
						ValidationID: &validationID2,
						Balance:      &funded,
					},
				},
			},
			connected: &peers.CanonicalValidators{
				ValidatorSet: validators.WarpSet{
					Validators: []*validators.Warp{
						{NodeIDs: []ids.NodeID{nodeID1}},
						{NodeIDs: []ids.NodeID{nodeID2}},
					},
				},
			},
			excludedIdx: []int{},
		},
		{
			name: "one underfunded, one funded",
			l1Validators: []platformvm.ClientPermissionlessValidator{
				{
					ClientStaker: platformvm.ClientStaker{NodeID: nodeID1},
					ClientL1Validator: platformvm.ClientL1Validator{
						ValidationID: &validationID1,
						Balance:      &funded,
					},
				},
				{
					ClientStaker: platformvm.ClientStaker{NodeID: nodeID2},
					ClientL1Validator: platformvm.ClientL1Validator{
						ValidationID: &validationID2,
						Balance:      &funded,
					},
				},
				{
					ClientStaker: platformvm.ClientStaker{NodeID: nodeID3},
					ClientL1Validator: platformvm.ClientL1Validator{
						ValidationID: &validationID3,
						Balance:      &underFunded,
					},
				},
			},
			connected: &peers.CanonicalValidators{
				ValidatorSet: validators.WarpSet{
					Validators: []*validators.Warp{
						{NodeIDs: []ids.NodeID{nodeID1}},
						{NodeIDs: []ids.NodeID{nodeID2, nodeID3}},
					},
				},
			},
			excludedIdx: []int{},
		},
		{
			name: "mixed L1/non-L1",
			l1Validators: []platformvm.ClientPermissionlessValidator{
				{
					ClientStaker: platformvm.ClientStaker{NodeID: nodeID1},
					ClientL1Validator: platformvm.ClientL1Validator{
						ValidationID: &validationID1,
						Balance:      &funded,
					},
				},
				{
					// non-L1
					ClientStaker: platformvm.ClientStaker{
						NodeID: nodeID2,
					},
				},
			},
			connected: &peers.CanonicalValidators{
				ValidatorSet: validators.WarpSet{
					Validators: []*validators.Warp{
						{NodeIDs: []ids.NodeID{nodeID1}},
						{NodeIDs: []ids.NodeID{nodeID2}},
					},
				},
			},
			excludedIdx: []int{},
		},
		{
			name: "nil balance",
			l1Validators: []platformvm.ClientPermissionlessValidator{
				{
					ClientStaker: platformvm.ClientStaker{NodeID: nodeID1},
					ClientL1Validator: platformvm.ClientL1Validator{
						ValidationID: &validationID1,
						Balance:      nil,
					},
				},
			},
			connected: &peers.CanonicalValidators{
				ValidatorSet: validators.WarpSet{
					Validators: []*validators.Warp{
						{NodeIDs: []ids.NodeID{nodeID1}},
					},
				},
			},
			excludedIdx: []int{0},
		},
		{
			name: "multiple nodeIDs per validator",
			l1Validators: []platformvm.ClientPermissionlessValidator{
				{
					ClientStaker: platformvm.ClientStaker{NodeID: nodeID1},
					ClientL1Validator: platformvm.ClientL1Validator{
						ValidationID: &validationID1,
						Balance:      &funded},
				},
				{
					ClientStaker: platformvm.ClientStaker{NodeID: nodeID2},
					ClientL1Validator: platformvm.ClientL1Validator{
						ValidationID: &validationID2,
						Balance:      &funded},
				},
			},
			connected: &peers.CanonicalValidators{
				ValidatorSet: validators.WarpSet{
					Validators: []*validators.Warp{
						{NodeIDs: []ids.NodeID{nodeID1, nodeID2}},
					},
				},
			},
			excludedIdx: []int{},
		},
		{
			name:         "no L1 validators",
			l1Validators: []platformvm.ClientPermissionlessValidator{},
			connected: &peers.CanonicalValidators{
				ValidatorSet: validators.WarpSet{
					Validators: []*validators.Warp{
						{NodeIDs: []ids.NodeID{nodeID3}},
					},
				},
			},
			excludedIdx: []int{},
		},
		{
			name:         "empty validator set",
			l1Validators: []platformvm.ClientPermissionlessValidator{},
			connected: &peers.CanonicalValidators{
				ValidatorSet: validators.WarpSet{
					Validators: []*validators.Warp{},
				},
			},
			excludedIdx: []int{},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			aggregator, _, _, _, mockValidatorClient := instantiateDefaultAggregator(t)
			ctx := t.Context()
			log := logging.NoLog{}
			signingSubnet := ids.GenerateTestID()

			mockValidatorClient.EXPECT().
				GetCurrentValidators(gomock.Any(), signingSubnet).
				Return(tc.l1Validators, nil)

			excluded, err := aggregator.getExcludedValidators(ctx, log, signingSubnet, tc.connected)
			require.NoError(t, err)
			for idx := range tc.connected.ValidatorSet.Validators {
				shouldBeExcluded := slices.Contains(tc.excludedIdx, idx)
				if shouldBeExcluded {
					require.True(t, excluded.Contains(idx), "validator %d should be excluded", idx)
				} else {
					require.False(t, excluded.Contains(idx), "validator %d should NOT be excluded", idx)
				}
			}
		})
	}
}

// TestGetUnderfundedL1NodesDetachedFromCallerContext verifies that the single-flighted
// underfunded-validator fetch does not run under the initiating caller's request context:
// cancelling that context mid-fetch must neither fail the initiating call nor any concurrent
// call for the same subnet that joined the shared fetch.
func TestGetUnderfundedL1NodesDetachedFromCallerContext(t *testing.T) {
	aggregator, _, _, _, mockValidatorClient := instantiateDefaultAggregator(t)
	log := logging.NoLog{}
	signingSubnet := ids.GenerateTestID()

	underFunded := minimumL1ValidatorBalance - 1
	nodeID := ids.GenerateTestNodeID()
	validationID := ids.GenerateTestID()
	l1Validators := []platformvm.ClientPermissionlessValidator{
		{
			ClientStaker: platformvm.ClientStaker{NodeID: nodeID},
			ClientL1Validator: platformvm.ClientL1Validator{
				ValidationID: &validationID,
				Balance:      &underFunded,
			},
		},
	}

	initiatorCtx, cancelInitiator := context.WithCancel(t.Context())
	defer cancelInitiator()

	fetchEntered := make(chan struct{})
	releaseFetch := make(chan struct{})
	var (
		fetchEnteredAt   time.Time
		fetchDeadline    time.Time
		fetchHasDeadline bool
		fetchCtxErr      error
	)
	// Exactly one RPC must be issued: the initiator starts it and the concurrent caller joins it.
	mockValidatorClient.EXPECT().
		GetCurrentValidators(gomock.Any(), signingSubnet).
		DoAndReturn(func(ctx context.Context, _ ids.ID) ([]platformvm.ClientPermissionlessValidator, error) {
			// Record the deadline on entry, before blocking, so the hold below doesn't skew it.
			fetchEnteredAt = time.Now()
			fetchDeadline, fetchHasDeadline = ctx.Deadline()
			close(fetchEntered)
			<-releaseFetch
			// Simulate the initiating client dropping its connection while the RPC is in flight.
			cancelInitiator()
			fetchCtxErr = ctx.Err()
			if fetchCtxErr != nil {
				return nil, fetchCtxErr
			}
			return l1Validators, nil
		}).
		Times(1)

	type result struct {
		nodes set.Set[ids.NodeID]
		err   error
	}
	initiatorResult := make(chan result, 1)
	go func() {
		nodes, err := aggregator.getUnderfundedL1Nodes(initiatorCtx, log, signingSubnet)
		initiatorResult <- result{nodes: nodes, err: err}
	}()

	// Wait until the initiator's fetch is in flight, then have a second, independent caller join it.
	<-fetchEntered
	concurrentResult := make(chan result, 1)
	go func() {
		nodes, err := aggregator.getUnderfundedL1Nodes(t.Context(), log, signingSubnet)
		concurrentResult <- result{nodes: nodes, err: err}
	}()
	// Give the concurrent caller a moment to block on the shared single-flight before the fetch
	// proceeds. If it arrives later it is served from the cache instead, which is also correct.
	time.Sleep(50 * time.Millisecond)
	close(releaseFetch)

	for _, ch := range []chan result{initiatorResult, concurrentResult} {
		select {
		case res := <-ch:
			require.NoError(t, res.err)
			require.Equal(t, set.Of(nodeID), res.nodes)
		case <-time.After(5 * time.Second):
			require.Fail(t, "timed out waiting for getUnderfundedL1Nodes")
		}
	}
	require.NoError(t, fetchCtxErr, "fetch context must not be cancelled by the initiating caller")
	require.True(t, fetchHasDeadline, "fetch context must carry a service-owned deadline")
	require.WithinDuration(t, fetchEnteredAt.Add(icmutils.DefaultRPCTimeout), fetchDeadline, time.Second)
}

func TestSelectSigningSubnet(t *testing.T) {
	aggregator, _, _, _, _ := instantiateDefaultAggregator(t)
	ctx := t.Context()
	log := logging.NoLog{}
	chainID := ids.GenerateTestID()
	msg, err := warp.NewUnsignedMessage(0, chainID, []byte{})
	require.NoError(t, err)

	// Mock getSubnetID to return a specific subnet
	wantSubnet := ids.GenerateTestID()
	aggregator.subnetIDsByBlockchainID[chainID] = wantSubnet

	// Case: inputSigningSubnet is Empty
	signingSubnet, sourceSubnet, err := aggregator.selectSigningSubnet(ctx, log, msg, ids.Empty)
	require.NoError(t, err)
	require.Equal(t, wantSubnet, signingSubnet)
	require.Equal(t, wantSubnet, sourceSubnet)

	// Case: inputSigningSubnet is set
	otherSubnet := ids.GenerateTestID()
	signingSubnet, sourceSubnet, err = aggregator.selectSigningSubnet(ctx, log, msg, otherSubnet)
	require.NoError(t, err)
	require.Equal(t, otherSubnet, signingSubnet)
	require.Equal(t, wantSubnet, sourceSubnet)
}

func TestPopulateSignatureMapFromCache(t *testing.T) {
	aggregator, _, _, _, _ := instantiateDefaultAggregator(t)
	connectedValidators, signers := makeConnectedValidators(2)
	msg, err := warp.NewUnsignedMessage(0, ids.GenerateTestID(), []byte("test"))
	require.NoError(t, err)

	// Simulate a cached signature for the first validator
	sig, err := signers[0].Sign(msg.Bytes())
	require.NoError(t, err)
	pubKeyBytes := bls.PublicKeyToUncompressedBytes(signers[0].PublicKey())

	// Add the signature to the aggregator's cache
	aggregator.signatureCache.Add(
		msg.ID(),
		PublicKeyBytes(pubKeyBytes),
		SignatureBytes(bls.SignatureToBytes(sig)),
	)

	excluded := set.NewSet[int](0)
	sigMap, accWeight := aggregator.getCachedSignaturesForMessage(logging.NoLog{}, msg, connectedValidators, excluded)
	require.Len(t, sigMap, 1)
	// The expected weight is the weight of the first validator
	require.Equal(t, connectedValidators.ValidatorSet.Validators[0].Weight, accWeight.Uint64())
}

// A request must still be able to use every signature it collects, but the cache must keep no
// more than its per-message limit of them, whatever quorum the caller asked for.
func TestHandleResponseCachesAtMostTheSignatureLimit(t *testing.T) {
	const quorumPercentage = 100
	aggregator, _, _, _, _ := instantiateDefaultAggregator(t)
	connectedValidators, signers := makeConnectedValidators(maxCachedSignaturesPerMessage + 8)
	chainID := ids.GenerateTestID()
	msg, err := warp.NewUnsignedMessage(constants.UnitTestID, chainID, []byte("test"))
	require.NoError(t, err)

	signatureMap := make(map[int][bls.SignatureLen]byte)
	accumulatedWeight := big.NewInt(0)
	var signedMessage *warp.Message
	for i, validator := range connectedValidators.ValidatorSet.Validators {
		// Every validator has to sign to reach the quorum, so no earlier response completes it.
		require.Nil(t, signedMessage)

		signature, err := signers[i].Sign(msg.Bytes())
		require.NoError(t, err)
		responseBytes, err := proto.Marshal(&sdk.SignatureResponse{Signature: bls.SignatureToBytes(signature)})
		require.NoError(t, err)

		signedMessage, err = aggregator.handleResponse(
			logging.NoLog{},
			*message.InboundAppResponse(chainID, 1, responseBytes, validator.NodeIDs[0]),
			connectedValidators,
			msg,
			signatureMap,
			set.NewSet[int](0),
			accumulatedWeight,
			quorumPercentage,
		)
		require.NoError(t, err)
	}

	require.NotNil(t, signedMessage)
	require.NoError(t, signedMessage.Signature.Verify(
		msg,
		constants.UnitTestID,
		connectedValidators.ValidatorSet,
		quorumPercentage,
		100,
	))

	cached, ok := aggregator.signatureCache.Get(msg.ID())
	require.True(t, ok)
	// Compare lengths, not require.Len, which would print every signature on failure.
	require.Equal(t, maxCachedSignaturesPerMessage, len(cached))
}

// makeConnectedValidatorsWithWeights creates len(weights) connected validators,
// assigning each its corresponding weight. Validators are returned in canonical
// (pubkey) order, paired with their signers in the same order.
func makeConnectedValidatorsWithWeights(
	weights []uint64,
) (*peers.CanonicalValidators, []*localsigner.LocalSigner) {
	count := len(weights)
	infos := make([]validatorInfo, count)
	for i := 0; i < count; i++ {
		localSigner, err := localsigner.New()
		if err != nil {
			panic(err)
		}
		pubKey := localSigner.PublicKey()
		infos[i] = validatorInfo{
			nodeID:            ids.GenerateTestNodeID(),
			blsSigner:         localSigner,
			blsPublicKey:      pubKey,
			blsPublicKeyBytes: bls.PublicKeyToUncompressedBytes(pubKey),
			weight:            weights[i],
		}
	}

	// Canonical order is by uncompressed public-key bytes. Sort moves weights
	// alongside their owning validatorInfo, so post-sort indices stay aligned.
	utils.Sort(infos)

	validatorSet := make([]*validators.Warp, count)
	validatorSigners := make([]*localsigner.LocalSigner, count)
	nodeValidatorIndexMap := make(map[ids.NodeID]int, count)
	connectedNodes := set.NewSet[ids.NodeID](count)
	var totalWeight uint64
	for i, info := range infos {
		validatorSigners[i] = info.blsSigner
		validatorSet[i] = &validators.Warp{
			PublicKey:      info.blsPublicKey,
			PublicKeyBytes: info.blsPublicKeyBytes,
			Weight:         info.weight,
			NodeIDs:        []ids.NodeID{info.nodeID},
		}
		nodeValidatorIndexMap[info.nodeID] = i
		connectedNodes.Add(info.nodeID)
		totalWeight += info.weight
	}

	return &peers.CanonicalValidators{
		ConnectedWeight: totalWeight,
		ConnectedNodes:  connectedNodes,
		ValidatorSet: validators.WarpSet{
			Validators:  validatorSet,
			TotalWeight: totalWeight,
		},
		NodeValidatorIndexMap: nodeValidatorIndexMap,
	}, validatorSigners
}

// buildFullSignatureMap signs unsignedMessage with every signer and returns the
// resulting map keyed by canonical validator index along with the cumulative
// signed weight.
func buildFullSignatureMap(
	t *testing.T,
	unsignedMessage *warp.UnsignedMessage,
	vdrs *peers.CanonicalValidators,
	signers []*localsigner.LocalSigner,
) (map[int][bls.SignatureLen]byte, *big.Int) {
	t.Helper()
	require.Len(t, signers, len(vdrs.ValidatorSet.Validators))

	sigMap := make(map[int][bls.SignatureLen]byte, len(signers))
	totalSigned := big.NewInt(0)
	for i, signer := range signers {
		sig, err := signer.Sign(unsignedMessage.Bytes())
		require.NoError(t, err)
		sigMap[i] = [bls.SignatureLen]byte(bls.SignatureToBytes(sig))
		totalSigned.Add(totalSigned, new(big.Int).SetUint64(vdrs.ValidatorSet.Validators[i].Weight))
	}
	return sigMap, totalSigned
}

// signerIndices returns the sorted list of signer indices encoded in a BitSetSignature.
func signerIndices(t *testing.T, msg *warp.Message) []int {
	t.Helper()
	bitSetSig, ok := msg.Signature.(*warp.BitSetSignature)
	require.True(t, ok)
	bits := set.BitsFromBytes(bitSetSig.Signers)
	out := make([]int, 0, bits.Len())
	for i := 0; i < bits.BitLen(); i++ {
		if bits.Contains(i) {
			out = append(out, i)
		}
	}
	return out
}

func TestAggregateIfSufficientWeight_PrunesGreedyByWeight(t *testing.T) {
	const networkID = constants.UnitTestID
	// Weights chosen so that greedy-by-weight-desc is unambiguous:
	// total = 28; 67% threshold = 18.76 → need >=19.
	// Largest-first: 10 → 10 (insufficient), 10+8 → 18 (insufficient), 10+8+5 → 23 (ok).
	// Any subset of size 2 has weight at most 10+8 = 18 < 19. Greedy selection of
	// size 3 is the unique minimum-cardinality subset that meets quorum.
	vdrs, signers := makeConnectedValidatorsWithWeights([]uint64{10, 8, 5, 4, 1})

	aggregator, _, _, _, _ := instantiateDefaultAggregator(t)
	unsigned, err := warp.NewUnsignedMessage(networkID, ids.GenerateTestID(), []byte("greedy"))
	require.NoError(t, err)
	sigMap, signedWeight := buildFullSignatureMap(t, unsigned, vdrs, signers)

	signed, err := aggregator.aggregateIfSufficientWeight(
		logging.NoLog{},
		unsigned,
		sigMap,
		signedWeight,
		vdrs.ValidatorSet.Validators,
		vdrs.ValidatorSet.TotalWeight,
		67,
	)
	require.NoError(t, err)
	require.NotNil(t, signed)

	// Pruned set must consist of the 3 heaviest validators by weight (10, 8, 5).
	got := signerIndices(t, signed)
	require.Len(t, got, 3)
	gotWeights := make([]uint64, 0, len(got))
	for _, i := range got {
		gotWeights = append(gotWeights, vdrs.ValidatorSet.Validators[i].Weight)
	}
	slices.Sort(gotWeights)
	require.Equal(t, []uint64{5, 8, 10}, gotWeights)

	require.NoError(t, signed.Signature.Verify(
		unsigned,
		networkID,
		vdrs.ValidatorSet,
		67,
		100,
	))
}

func TestAggregateIfSufficientWeight_SingleHeavySigner(t *testing.T) {
	const networkID = constants.UnitTestID
	// Validator 0 alone exceeds 67% of total weight; pruning must keep only that signer.
	vdrs, signers := makeConnectedValidatorsWithWeights([]uint64{70, 10, 10, 10})

	aggregator, _, _, _, _ := instantiateDefaultAggregator(t)
	unsigned, err := warp.NewUnsignedMessage(networkID, ids.GenerateTestID(), []byte("heavy"))
	require.NoError(t, err)
	sigMap, signedWeight := buildFullSignatureMap(t, unsigned, vdrs, signers)

	signed, err := aggregator.aggregateIfSufficientWeight(
		logging.NoLog{},
		unsigned,
		sigMap,
		signedWeight,
		vdrs.ValidatorSet.Validators,
		vdrs.ValidatorSet.TotalWeight,
		67,
	)
	require.NoError(t, err)
	require.NotNil(t, signed)

	got := signerIndices(t, signed)
	require.Len(t, got, 1)
	require.Equal(t, uint64(70), vdrs.ValidatorSet.Validators[got[0]].Weight)

	require.NoError(t, signed.Signature.Verify(
		unsigned,
		networkID,
		vdrs.ValidatorSet,
		67,
		100,
	))
}

func TestAggregateIfSufficientWeight_NoPruningWhenAllSignersNeeded(t *testing.T) {
	const networkID = constants.UnitTestID
	// 3 equally-weighted validators at 67% quorum: 2/3 = 66.67% < 67%, so all 3 are needed.
	vdrs, signers := makeConnectedValidatorsWithWeights([]uint64{1, 1, 1})

	aggregator, _, _, _, _ := instantiateDefaultAggregator(t)
	unsigned, err := warp.NewUnsignedMessage(networkID, ids.GenerateTestID(), []byte("tight"))
	require.NoError(t, err)
	sigMap, signedWeight := buildFullSignatureMap(t, unsigned, vdrs, signers)

	signed, err := aggregator.aggregateIfSufficientWeight(
		logging.NoLog{},
		unsigned,
		sigMap,
		signedWeight,
		vdrs.ValidatorSet.Validators,
		vdrs.ValidatorSet.TotalWeight,
		67,
	)
	require.NoError(t, err)
	require.NotNil(t, signed)
	require.Len(t, signerIndices(t, signed), 3)
}

func TestAggregateIfSufficientWeight_BelowQuorumReturnsNil(t *testing.T) {
	vdrs, signers := makeConnectedValidatorsWithWeights([]uint64{1, 1, 1, 1, 1})

	aggregator, _, _, _, _ := instantiateDefaultAggregator(t)
	unsigned, err := warp.NewUnsignedMessage(constants.UnitTestID, ids.GenerateTestID(), []byte("low"))
	require.NoError(t, err)

	// Only 2/5 = 40% signed; 60% quorum is not met.
	partialMap := make(map[int][bls.SignatureLen]byte, 2)
	signedWeight := big.NewInt(0)
	for i := 0; i < 2; i++ {
		sig, err := signers[i].Sign(unsigned.Bytes())
		require.NoError(t, err)
		partialMap[i] = [bls.SignatureLen]byte(bls.SignatureToBytes(sig))
		signedWeight.Add(signedWeight, new(big.Int).SetUint64(vdrs.ValidatorSet.Validators[i].Weight))
	}

	signed, err := aggregator.aggregateIfSufficientWeight(
		logging.NoLog{},
		unsigned,
		partialMap,
		signedWeight,
		vdrs.ValidatorSet.Validators,
		vdrs.ValidatorSet.TotalWeight,
		60,
	)
	require.NoError(t, err)
	require.Nil(t, signed)
}
