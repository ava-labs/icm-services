// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

// THIS IS AN EXAMPLE OF UNAUDITED CODE. DO NOT USE THIS IN PRODUCTION.

package validatorupdater

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"testing"

	"github.com/ava-labs/avalanchego/utils/logging"
	zkadapter "github.com/ava-labs/icm-services/abi-bindings/go/verifiers/ethereum/ZKAdapter"
	mock_evm "github.com/ava-labs/icm-services/vms/evm/mocks"
	ethereum "github.com/ava-labs/libevm"
	"github.com/ava-labs/libevm/accounts/abi/bind"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/core/types"
	"github.com/ava-labs/libevm/crypto"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// slotsPerEpoch matches ZKStateManager's SLOT_PER_EPOCH.
const slotsPerEpoch = 32

// testState returns a distinct consensus state whose head is the first slot of epoch.
func testState(epoch uint64) zkadapter.ConsensusState {
	return zkadapter.ConsensusState{
		Head:              epoch * slotsPerEpoch,
		Header:            [32]byte{byte(epoch)},
		SyncCommitteeHash: [32]byte{0xc0, byte(epoch)},
	}
}

// testOutputs returns public values for a transition from pre to post.
func testOutputs(pre, post zkadapter.ConsensusState) proofOutputs {
	return proofOutputs{
		PrevHeader:            pre.Header,
		PrevHead:              new(big.Int).SetUint64(pre.Head),
		PrevSyncCommitteeHash: pre.SyncCommitteeHash,
		NewHead:               new(big.Int).SetUint64(post.Head),
		NewHeader:             post.Header,
		ExecutionStateRoot:    [32]byte{0xee},
		ExecutionBlockNumber:  big.NewInt(1),
		SyncCommitteeHash:     post.SyncCommitteeHash,
		NextSyncCommitteeHash: [32]byte{0xc1},
		StorageSlots:          []storageSlot{{Key: [32]byte{1}, Value: [32]byte{2}, ContractAddress: common.Address{3}}},
	}
}

// testProof returns a proof whose public values transition pre to post.
func testProof(t *testing.T, pre, post zkadapter.ConsensusState) *ConsensusProof {
	t.Helper()
	publicValues, err := proofOutputsArguments.Pack(testOutputs(pre, post))
	require.NoError(t, err)
	return &ConsensusProof{NewHead: post.Head, PublicValues: publicValues}
}

func TestDecodePublicValues(t *testing.T) {
	pre, post := testState(100), testState(101)
	proof := testProof(t, pre, post)

	transition, err := decodePublicValues(proof.PublicValues)
	require.NoError(t, err)
	require.Equal(t, pre, transition.PreState)
	require.Equal(t, post, transition.PostState)

	_, err = decodePublicValues([]byte{1, 2, 3})
	require.Error(t, err)

	// The contract reverts on a head that does not fit in uint64, so such a proof is undecodable.
	outputs := testOutputs(pre, post)
	outputs.NewHead = new(big.Int).Lsh(big.NewInt(1), 64)
	publicValues, err := proofOutputsArguments.Pack(outputs)
	require.NoError(t, err)
	_, err = decodePublicValues(publicValues)
	require.ErrorContains(t, err, "uint64")
}

// The proof source may hold proofs of other states, which can never be applied. nextProof must
// pick the proof extending the contract's actual state, then chain from its post-state.
func TestNextProof(t *testing.T) {
	startingState := testState(100)
	firstPost := testState(101)
	secondPost := testState(102)

	unrelated := testProof(t, testState(5), testState(6))
	first := testProof(t, startingState, firstPost)
	second := testProof(t, firstPost, secondPost)
	undecodable := &ConsensusProof{NewHead: 1, PublicValues: []byte{1, 2, 3}}

	t.Run("chains from the current state", func(t *testing.T) {
		u := &ConsensusUpdater{logger: logging.NoLog{}, currentState: startingState}
		proofs := []*ConsensusProof{undecodable, unrelated, first, second}

		proof, transition := u.nextProof(proofs)
		require.Same(t, first, proof)
		require.Equal(t, firstPost, transition.PostState)

		// As after applying it: the next proof must extend the first proof's post-state.
		u.currentState, u.lastAppliedSlot = transition.PostState, proof.NewHead
		proof, _ = u.nextProof(proofs)
		require.Same(t, second, proof)
	})

	t.Run("matching state at a stale slot is skipped", func(t *testing.T) {
		u := &ConsensusUpdater{
			logger:          logging.NoLog{},
			currentState:    startingState,
			lastAppliedSlot: firstPost.Head,
		}
		proof, transition := u.nextProof([]*ConsensusProof{first})
		require.Nil(t, proof)
		require.Nil(t, transition)
	})

	t.Run("no proof extends the state", func(t *testing.T) {
		u := &ConsensusUpdater{logger: logging.NoLog{}, currentState: startingState}
		proof, _ := u.nextProof([]*ConsensusProof{unrelated, second})
		require.Nil(t, proof)
	})

	// A proof the contract rejects must not block a valid proof from the same state indexed
	// after it.
	t.Run("failed proof is skipped for the same state", func(t *testing.T) {
		alternative := testProof(t, startingState, testState(103))
		u := &ConsensusUpdater{logger: logging.NoLog{}, currentState: startingState}
		proofs := []*ConsensusProof{first, alternative}

		u.markProofFailed(first)
		proof, _ := u.nextProof(proofs)
		require.Same(t, alternative, proof)

		// Once the contract's state moves, earlier failures no longer apply.
		u.currentState = testState(99)
		u.markProofFailed(alternative)
		u.currentState = startingState
		proof, _ = u.nextProof(proofs)
		require.Same(t, first, proof)
	})
}

// mockProofSource serves a fixed list of proofs and records the slot it was last queried after.
type mockProofSource struct {
	proofs    []*ConsensusProof
	afterSlot *uint64
}

func (s *mockProofSource) ConsensusProofsAfterSlot(
	_ context.Context,
	afterSlot uint64,
	_ int,
) ([]*ConsensusProof, error) {
	s.afterSlot = &afterSlot
	return s.proofs, nil
}

const testLastAppliedSlot = uint64(100)

var testZKAdapterAddress = common.HexToAddress("0x00000000000000000000000000000000000000bb")

// newTestConsensusUpdater returns an updater that assumes the contract is at
// testLastAppliedSlot and whose transactions are followed by [tracker]. It has
// no proof source or contract, so a test in which the updater reaches for one
// of them panics: the paths that must not apply a proof are held to that by
// construction.
func newTestConsensusUpdater(tracker *fakeTxTracker) *ConsensusUpdater {
	return &ConsensusUpdater{
		logger:          logging.NoLog{},
		txTracker:       tracker,
		maxGasPriceWei:  new(big.Int),
		lastAppliedSlot: testLastAppliedSlot,
	}
}

// newZKAdapterBackend returns a chain client on which the ZKAdapter's consensus
// position reads as [slot] and [state], which is what the updater syncs to
// before it applies a proof.
func newZKAdapterBackend(t *testing.T, slot uint64, state zkadapter.ConsensusState) *mock_evm.MockClient {
	t.Helper()
	adapterABI, err := zkadapter.ZKAdapterMetaData.GetAbi()
	require.NoError(t, err)

	backend := mock_evm.NewMockClient(gomock.NewController(t))
	backend.EXPECT().
		CallContract(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, call ethereum.CallMsg, _ *big.Int) ([]byte, error) {
			method, err := adapterABI.MethodById(call.Data)
			if err != nil {
				return nil, err
			}
			switch method.Name {
			case "lastConfirmedSlot":
				return method.Outputs.Pack(slot)
			case "getCurrentState":
				return method.Outputs.Pack(state)
			default:
				return nil, fmt.Errorf("unexpected call to %s", method.Name)
			}
		}).
		AnyTimes()
	return backend
}

// While a transition's transaction is unconfirmed, the poll does nothing but
// follow it up: it applies no further proof and leaves its position alone.
// Replacing the transaction is subject to the updater's gas price gate.
func TestConsensusUpdaterFollowsUpUnconfirmedTx(t *testing.T) {
	tracker := &fakeTxTracker{unconfirmed: newUnconfirmedTx()}
	u := newTestConsensusUpdater(tracker)

	require.NoError(t, u.checkAndUpdate(context.Background()))
	require.NotNil(t, tracker.Unconfirmed())
	require.Equal(t, testLastAppliedSlot, u.lastAppliedSlot)
	// No max gas price is configured, so the gate lets a replacement through.
	require.True(t, tracker.gateAsked)
	require.True(t, tracker.gateAllowed)

	tracker.resolveErr = errors.New("rpc down")
	require.ErrorIs(t, u.checkAndUpdate(context.Background()), tracker.resolveErr)
	require.Equal(t, testLastAppliedSlot, u.lastAppliedSlot)
}

// Once the transaction is settled, the updater cannot know whether the
// transition was applied, so it re-reads the contract's position and asks the
// proof source for the proofs after that, not after the position it had assumed.
func TestConsensusUpdaterResyncsAfterSettledTx(t *testing.T) {
	tracker := &fakeTxTracker{unconfirmed: newUnconfirmedTx(), settled: true}
	u := newTestConsensusUpdater(tracker)

	// The contract has confirmed no beacon block: its storage holds slot 0 and the
	// zero state.
	backend := newZKAdapterBackend(t, 0, zkadapter.ConsensusState{})
	contract, err := zkadapter.NewZKAdapter(testZKAdapterAddress, backend)
	require.NoError(t, err)
	u.contract = contract
	source := &mockProofSource{}
	u.proofSource = source

	require.NoError(t, u.checkAndUpdate(context.Background()))
	require.Nil(t, tracker.Unconfirmed())
	require.Zero(t, u.lastAppliedSlot)
	require.NotNil(t, source.afterSlot)
	require.Zero(t, *source.afterSlot)
}

// A transition whose transaction is not mined in time has not failed. The
// updater keeps its position and does not mark the proof as failed, and the
// proofs after it, which build on it, are not sent behind it.
func TestConsensusUpdaterStopsAtUnconfirmedTransition(t *testing.T) {
	tracker := &fakeTxTracker{notMined: true}
	u := newTestConsensusUpdater(tracker)
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	u.txOpts, err = bind.NewKeyedTransactorWithChainID(key, big.NewInt(1337))
	require.NoError(t, err)

	// The contract is where the updater assumes it is, and the proof source has two
	// proofs that extend its state, the second building on the first.
	startState, firstPost := testState(3), testState(4)
	first := testProof(t, startState, firstPost)
	second := testProof(t, firstPost, testState(5))

	backend := newZKAdapterBackend(t, testLastAppliedSlot, startState)
	// What the binding asks of the node to price, size and number the transaction.
	backend.EXPECT().
		HeaderByNumber(gomock.Any(), gomock.Any()).
		Return(&types.Header{BaseFee: big.NewInt(1)}, nil).
		AnyTimes()
	backend.EXPECT().SuggestGasTipCap(gomock.Any()).Return(big.NewInt(1), nil).AnyTimes()
	backend.EXPECT().PendingCodeAt(gomock.Any(), gomock.Any()).Return([]byte{0x01}, nil).AnyTimes()
	backend.EXPECT().EstimateGas(gomock.Any(), gomock.Any()).Return(uint64(100_000), nil).AnyTimes()
	backend.EXPECT().PendingNonceAt(gomock.Any(), gomock.Any()).Return(uint64(7), nil).AnyTimes()
	// Only the first transition is broadcast.
	backend.EXPECT().SendTransaction(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	contract, err := zkadapter.NewZKAdapter(testZKAdapterAddress, backend)
	require.NoError(t, err)
	u.contract = contract
	u.proofSource = &mockProofSource{proofs: []*ConsensusProof{first, second}}

	require.NoError(t, u.checkAndUpdate(context.Background()))
	require.NotNil(t, tracker.Unconfirmed())
	require.Equal(t, testLastAppliedSlot, u.lastAppliedSlot)
	require.Equal(t, startState, u.currentState)
	require.Empty(t, u.failedProofs)
}
