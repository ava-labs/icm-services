// (c) 2023, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package evm

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/avalanchego/utils/set"
	avalancheWarp "github.com/ava-labs/avalanchego/vms/platformvm/warp"
	basecfg "github.com/ava-labs/icm-services/config"
	"github.com/ava-labs/icm-services/peers/clients"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/icm-services/utils"
	mock_ethclient "github.com/ava-labs/icm-services/vms/evm/mocks"
	"github.com/ava-labs/icm-services/vms/evm/signer"
	ethereum "github.com/ava-labs/libevm"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/core/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

var destinationSubnet = config.DestinationBlockchain{
	SubnetID:     "2TGBXcnwx5PqiXWiqxAKUaNSqDguXNh1mxnp82jui68hxJSZAx",
	BlockchainID: "S4mMqUXe7vHsGiRAma6bv3CKnyaLssyAxmQ2KvFpX1KEvfFCD",
	RPCEndpoint: basecfg.APIConfig{
		BaseURL: "https://subnets.avax.network/mysubnet/rpc",
	},
	AccountPrivateKeys: []string{"56289e99c94b6912bfc12adc093c9b51124f0dc54ac7a766b2bc5ccf558d8027"},
}

func TestGetFeePerGas(t *testing.T) {
	testCases := []struct {
		name                       string
		maxBaseFee                 *big.Int
		suggestedPriorityFeeBuffer *big.Int
		maxPriorityFeePerGas       *big.Int
		estimateBaseFee            *big.Int
		estimateBaseFeeErr         error
		suggestGasTipCap           *big.Int
		suggestGasTipCapErr        error
		expectedGasFeeCap          *big.Int
		expectedGasTipCap          *big.Int
		expectedError              error
	}{
		{
			name:                       "use configured max base fee",
			maxBaseFee:                 big.NewInt(1),
			suggestedPriorityFeeBuffer: big.NewInt(0),
			maxPriorityFeePerGas:       big.NewInt(0),
			suggestGasTipCap:           big.NewInt(0),
			expectedGasFeeCap:          big.NewInt(1),
			expectedGasTipCap:          big.NewInt(0),
		},
		{
			name:                       "error estimate base fee",
			maxBaseFee:                 big.NewInt(0),
			suggestedPriorityFeeBuffer: big.NewInt(0),
			maxPriorityFeePerGas:       big.NewInt(0),
			estimateBaseFee:            nil,
			estimateBaseFeeErr:         context.DeadlineExceeded,
			expectedError:              context.DeadlineExceeded,
		},
		{
			name:                       "use base fee estimate multiple",
			maxBaseFee:                 big.NewInt(0),
			suggestedPriorityFeeBuffer: big.NewInt(0),
			maxPriorityFeePerGas:       big.NewInt(0),
			estimateBaseFee:            big.NewInt(1),
			suggestGasTipCap:           big.NewInt(0),
			expectedGasFeeCap:          big.NewInt(1 * defaultBaseFeeFactor),
			expectedGasTipCap:          big.NewInt(0),
		},
		{
			name:                "error suggest gas tip cap",
			maxBaseFee:          big.NewInt(1),
			suggestGasTipCapErr: context.DeadlineExceeded,
			expectedError:       context.DeadlineExceeded,
		},
		{
			name:                       "suggest gas tip cap + buffer > max priority fee per gas",
			maxBaseFee:                 big.NewInt(1),
			suggestedPriorityFeeBuffer: big.NewInt(2),
			maxPriorityFeePerGas:       big.NewInt(3),
			suggestGasTipCap:           big.NewInt(2),
			expectedGasFeeCap:          big.NewInt(4),
			expectedGasTipCap:          big.NewInt(3),
		},
		{
			name:                       "suggest gas tip cap + buffer < max priority fee per gas",
			maxBaseFee:                 big.NewInt(1),
			suggestedPriorityFeeBuffer: big.NewInt(2),
			maxPriorityFeePerGas:       big.NewInt(10),
			suggestGasTipCap:           big.NewInt(2),
			expectedGasFeeCap:          big.NewInt(5),
			expectedGasTipCap:          big.NewInt(4),
		},
	}

	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockClient := mock_ethclient.NewMockDestinationRPCClient(ctrl)
			gasFeeConfig := GasFeeConfig{
				maxBaseFee:                 test.maxBaseFee,
				suggestedPriorityFeeBuffer: test.suggestedPriorityFeeBuffer,
				maxPriorityFeePerGas:       test.maxPriorityFeePerGas,
			}
			destClient := destinationClient{
				logger:       logging.NoLog{},
				avaRPCClient: mockClient,
				gasFeeConfig: &gasFeeConfig,
			}

			estimatedBaseFeeTimes := 0
			if test.maxBaseFee.Cmp(big.NewInt(0)) == 0 {
				estimatedBaseFeeTimes = 1
			}
			suggestGasTipCapTimes := 0
			if test.estimateBaseFeeErr == nil {
				suggestGasTipCapTimes = 1
			}

			gomock.InOrder(
				mockClient.EXPECT().EstimateBaseFee(gomock.Any()).Return(
					test.estimateBaseFee,
					test.estimateBaseFeeErr,
				).Times(estimatedBaseFeeTimes),
				mockClient.EXPECT().SuggestGasTipCap(gomock.Any()).Return(
					test.suggestGasTipCap,
					test.suggestGasTipCapErr,
				).Times(suggestGasTipCapTimes),
			)

			gasFeeCap, gasTipCap, err := getFeePerGas(destClient.avaRPCClient, destClient.gasFeeConfig)
			require.ErrorIs(t, err, test.expectedError)
			require.Equal(t, test.expectedGasFeeCap, gasFeeCap)
			require.Equal(t, test.expectedGasTipCap, gasTipCap)
		})
	}
}

func TestSendTx(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_ethclient.NewMockDestinationRPCClient(ctrl)
	txSigners, err := signer.NewTxSigners(destinationSubnet.AccountPrivateKeys)
	require.NoError(t, err)

	signer := &concurrentSigner{
		logger:             logging.NoLog{},
		signer:             txSigners[0],
		currentNonce:       0,
		messageChan:        make(chan txData),
		queuedTxSemaphore:  make(chan struct{}, poolTxsPerAccount),
		txInclusionTimeout: 30 * time.Second,
		destinationClient:  mockClient,
	}
	go signer.processIncomingTransactions()

	testError := fmt.Errorf("call errored")
	testCases := []struct {
		name                  string
		chainIDErr            error
		chainIDTimes          int
		maxBaseFee            *big.Int
		estimateBaseFeeErr    error
		estimateBaseFeeTimes  int
		suggestGasTipCapErr   error
		suggestGasTipCapTimes int
		sendTransactionErr    error
		sendTransactionTimes  int
		txReceiptTimes        int
		expectError           bool
	}{
		{
			name:                  "valid - use base fee estimate",
			chainIDTimes:          1,
			maxBaseFee:            big.NewInt(0),
			estimateBaseFeeTimes:  1,
			suggestGasTipCapTimes: 1,
			sendTransactionTimes:  1,
			txReceiptTimes:        1,
		},
		{
			name:                  "valid - max base fee",
			chainIDTimes:          1,
			maxBaseFee:            big.NewInt(100),
			estimateBaseFeeTimes:  0,
			suggestGasTipCapTimes: 1,
			sendTransactionTimes:  1,
			txReceiptTimes:        1,
		},
		{
			name:                 "invalid estimateBaseFee",
			maxBaseFee:           big.NewInt(0),
			estimateBaseFeeErr:   testError,
			estimateBaseFeeTimes: 1,
			expectError:          true,
		},
		{
			name:                  "invalid suggestGasTipCap",
			maxBaseFee:            big.NewInt(0),
			estimateBaseFeeTimes:  1,
			suggestGasTipCapErr:   testError,
			suggestGasTipCapTimes: 1,
			expectError:           true,
		},
		{
			name:                  "invalid sendTransaction",
			chainIDTimes:          1,
			maxBaseFee:            big.NewInt(0),
			estimateBaseFeeTimes:  1,
			suggestGasTipCapTimes: 1,
			sendTransactionErr:    testError,
			sendTransactionTimes:  1,
			expectError:           true,
		},
	}

	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			gasFeeConfig := GasFeeConfig{
				maxBaseFee:                 test.maxBaseFee,
				suggestedPriorityFeeBuffer: big.NewInt(0),
				maxPriorityFeePerGas:       big.NewInt(0),
			}
			destClient := destinationClient{
				readonlyConcurrentSigners: []*readonlyConcurrentSigner{
					(*readonlyConcurrentSigner)(signer),
				},
				logger:             logging.NoLog{},
				avaRPCClient:       mockClient,
				evmChainID:         big.NewInt(5),
				gasFeeConfig:       &gasFeeConfig,
				blockGasLimit:      0,
				txInclusionTimeout: 30 * time.Second,
			}
			warpMsg := &avalancheWarp.Message{}
			toAddress := common.HexToAddress("0x27aE10273D17Cd7e80de8580A51f476960626e5f")

			gomock.InOrder(
				mockClient.EXPECT().EstimateBaseFee(gomock.Any()).Return(
					big.NewInt(100_000),
					test.estimateBaseFeeErr,
				).Times(test.estimateBaseFeeTimes),
				mockClient.EXPECT().SuggestGasTipCap(gomock.Any()).Return(
					big.NewInt(0),
					test.suggestGasTipCapErr,
				).Times(test.suggestGasTipCapTimes),
				mockClient.EXPECT().SendTransaction(gomock.Any(), gomock.Any()).Return(
					test.sendTransactionErr,
				).Times(test.sendTransactionTimes),
				mockClient.EXPECT().
					TransactionReceipt(gomock.Any(), gomock.Any()).
					Return(
						&types.Receipt{
							Status: types.ReceiptStatusSuccessful,
						},
						nil,
					).Times(test.txReceiptTimes),
			)

			accessList := utils.SignedWarpMessageToAccessList(warpMsg)

			_, err := destClient.SendTx(logging.NoLog{}, accessList, nil, toAddress, 0, []byte{})
			if test.expectError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestSendTxTimeoutDoesNotDeadlockSigner is a regression test for a deadlock where
// SendTx returned on its own timeout and abandoned an unbuffered result channel, leaving
// the signer worker goroutine blocked forever on its write to that channel. The worker
// must remain able to serve subsequent transactions after a caller times out.
//
// This test takes a little over utils.DefaultRPCTimeout to run, because SendTx's wait
// for a result is bounded by txInclusionTimeout + utils.DefaultRPCTimeout.
func TestSendTxTimeoutDoesNotDeadlockSigner(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_ethclient.NewMockDestinationRPCClient(ctrl)
	txSigners, err := signer.NewTxSigners(destinationSubnet.AccountPrivateKeys)
	require.NoError(t, err)

	const txInclusionTimeout = 10 * time.Millisecond

	signer := &concurrentSigner{
		logger:             logging.NoLog{},
		signer:             txSigners[0],
		currentNonce:       0,
		messageChan:        make(chan txData),
		queuedTxSemaphore:  make(chan struct{}, poolTxsPerAccount),
		txInclusionTimeout: txInclusionTimeout,
		destinationClient:  mockClient,
	}
	go signer.processIncomingTransactions()

	gasFeeConfig := GasFeeConfig{
		maxBaseFee:                 big.NewInt(100),
		suggestedPriorityFeeBuffer: big.NewInt(0),
		maxPriorityFeePerGas:       big.NewInt(0),
	}
	destClient := destinationClient{
		readonlyConcurrentSigners: []*readonlyConcurrentSigner{
			(*readonlyConcurrentSigner)(signer),
		},
		logger:             logging.NoLog{},
		avaRPCClient:       mockClient,
		evmChainID:         big.NewInt(5),
		gasFeeConfig:       &gasFeeConfig,
		blockGasLimit:      0,
		txInclusionTimeout: txInclusionTimeout,
	}
	toAddress := common.HexToAddress("0x27aE10273D17Cd7e80de8580A51f476960626e5f")
	accessList := utils.SignedWarpMessageToAccessList(&avalancheWarp.Message{})

	// Both SendTx calls fetch the gas tip cap.
	mockClient.EXPECT().SuggestGasTipCap(gomock.Any()).Return(big.NewInt(0), nil).Times(2)

	// The first SendTransaction call blocks (ignoring its context) until the test
	// releases it, which is after the caller has already timed out and returned.
	// It then fails, forcing the worker to write the error to the result channel.
	release := make(chan struct{})
	mockClient.EXPECT().SendTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, *types.Transaction) error {
			<-release
			return fmt.Errorf("send failed after caller gave up")
		},
	).Times(1)
	// The second SendTransaction call succeeds and is followed by a receipt.
	mockClient.EXPECT().SendTransaction(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	mockClient.EXPECT().TransactionReceipt(gomock.Any(), gomock.Any()).Return(
		&types.Receipt{Status: types.ReceiptStatusSuccessful},
		nil,
	).Times(1)

	// First call: the caller times out while the worker is still stuck in SendTransaction.
	_, err = destClient.SendTx(logging.NoLog{}, accessList, nil, toAddress, 0, []byte{})
	require.ErrorContains(t, err, "timed out waiting for transaction result")

	// Let the worker's SendTransaction fail. Nobody is reading the abandoned result
	// channel anymore, so the worker's write must not block.
	close(release)

	// Second call: must be picked up and completed by the same worker. If the worker
	// were deadlocked on the abandoned channel, this would never return.
	type sendResult struct {
		receipt *types.Receipt
		err     error
	}
	done := make(chan sendResult, 1)
	go func() {
		receipt, err := destClient.SendTx(logging.NoLog{}, accessList, nil, toAddress, 0, []byte{})
		done <- sendResult{receipt: receipt, err: err}
	}()

	select {
	case res := <-done:
		require.NoError(t, res.err)
		require.NotNil(t, res.receipt)
		require.Equal(t, types.ReceiptStatusSuccessful, res.receipt.Status)
	case <-time.After(utils.DefaultRPCTimeout):
		require.FailNow(t, "signer worker deadlocked: second SendTx never completed after first timed out")
	}
}

// newTestConcurrentSigners returns running signers with [numSlots] queued transaction slots each.
func newTestConcurrentSigners(
	t *testing.T,
	client DestinationRPCClient,
	privateKeys []string,
	numSlots int,
	txInclusionTimeout time.Duration,
) []*readonlyConcurrentSigner {
	t.Helper()
	txSigners, err := signer.NewTxSigners(privateKeys)
	require.NoError(t, err)

	signers := make([]*readonlyConcurrentSigner, len(txSigners))
	for i, txSigner := range txSigners {
		s := &concurrentSigner{
			logger:             logging.NoLog{},
			signer:             txSigner,
			messageChan:        make(chan txData),
			queuedTxSemaphore:  make(chan struct{}, numSlots),
			exhausted:          make(chan struct{}),
			txInclusionTimeout: txInclusionTimeout,
			destinationClient:  client,
		}
		go s.processIncomingTransactions()
		signers[i] = (*readonlyConcurrentSigner)(s)
	}
	return signers
}

// A transaction that is not confirmed in time keeps its slot, so a signer whose slots are all held
// by such transactions never sends again. SendTx must report that. If it waited for the signer
// instead, the relayer would neither deliver messages nor exit and restart.
func TestSendTxExhaustedSigners(t *testing.T) {
	const (
		numSlots           = 2
		txInclusionTimeout = 10 * time.Millisecond
	)
	privateKeys := []string{
		destinationSubnet.AccountPrivateKeys[0],
		"0000000000000000000000000000000000000000000000000000000000000042",
	}

	for _, numSigners := range []int{1, 2} {
		t.Run(fmt.Sprintf("%d signers", numSigners), func(t *testing.T) {
			mockClient := mock_ethclient.NewMockDestinationRPCClient(gomock.NewController(t))
			mockClient.EXPECT().SuggestGasTipCap(gomock.Any()).Return(big.NewInt(0), nil).AnyTimes()
			mockClient.EXPECT().TransactionReceipt(gomock.Any(), gomock.Any()).
				Return(nil, ethereum.NotFound).AnyTimes()
			// Every slot of every signer is used before SendTx gives up, and no more than that.
			mockClient.EXPECT().SendTransaction(gomock.Any(), gomock.Any()).
				Return(nil).Times(numSigners * numSlots)

			signers := newTestConcurrentSigners(
				t, mockClient, privateKeys[:numSigners], numSlots, txInclusionTimeout,
			)
			sendTx := func(deliverers set.Set[common.Address]) error {
				_, err := SendTx(
					logging.NoLog{},
					mockClient,
					&GasFeeConfig{
						maxBaseFee:                 big.NewInt(100),
						suggestedPriorityFeeBuffer: big.NewInt(0),
						maxPriorityFeePerGas:       big.NewInt(0),
					},
					signers,
					nil,
					big.NewInt(5),
					deliverers,
					common.Address{},
					0,
					nil,
					txInclusionTimeout,
				)
				return err
			}

			// Exhaust the signers one at a time. The next one must be usable next to the exhausted ones.
			for i := range signers {
				eligible := set.Of(SenderAddresses(signers[:i+1])...)
				for range numSlots {
					require.ErrorIs(t, sendTx(eligible), ethereum.NotFound)
				}
				require.ErrorIs(t, sendTx(eligible), errNoUsableSigner)
			}
			require.ErrorIs(t, sendTx(nil), errNoUsableSigner)
		})
	}
}

// A caller that is already waiting for a slot when the last one is lost must be told too.
func TestSendTxSignerExhaustedWhileWaiting(t *testing.T) {
	const (
		numSlots           = 2
		numCallers         = 4 * numSlots
		txInclusionTimeout = 10 * time.Millisecond
	)
	mockClient := mock_ethclient.NewMockDestinationRPCClient(gomock.NewController(t))
	mockClient.EXPECT().SuggestGasTipCap(gomock.Any()).Return(big.NewInt(0), nil).AnyTimes()
	mockClient.EXPECT().SendTransaction(gomock.Any(), gomock.Any()).Return(nil).Times(numSlots)

	// No receipt lookup is answered until every caller has called SendTx.
	allCalled := make(chan struct{})
	mockClient.EXPECT().TransactionReceipt(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, common.Hash) (*types.Receipt, error) {
			<-allCalled
			return nil, ethereum.NotFound
		},
	).AnyTimes()

	destClient := destinationClient{
		readonlyConcurrentSigners: newTestConcurrentSigners(
			t, mockClient, destinationSubnet.AccountPrivateKeys, numSlots, txInclusionTimeout,
		),
		avaRPCClient: mockClient,
		evmChainID:   big.NewInt(5),
		gasFeeConfig: &GasFeeConfig{
			maxBaseFee:                 big.NewInt(100),
			suggestedPriorityFeeBuffer: big.NewInt(0),
			maxPriorityFeePerGas:       big.NewInt(0),
		},
		txInclusionTimeout: txInclusionTimeout,
	}

	errs := make(chan error, numCallers)
	var calling sync.WaitGroup
	for range numCallers {
		calling.Add(1)
		go func() {
			calling.Done()
			_, err := destClient.SendTx(logging.NoLog{}, nil, nil, common.Address{}, 0, nil)
			errs <- err
		}()
	}
	calling.Wait()
	close(allCalled)

	var unconfirmed, noSigner int
	for range numCallers {
		select {
		case err := <-errs:
			if errors.Is(err, errNoUsableSigner) {
				noSigner++
			} else {
				require.ErrorIs(t, err, ethereum.NotFound)
				unconfirmed++
			}
		case <-time.After(utils.DefaultRPCTimeout):
			require.FailNow(t, "SendTx is still waiting for a signer that can never send again")
		}
	}
	require.Equal(t, numSlots, unconfirmed)
	require.Equal(t, numCallers-numSlots, noSigner)
}

// TestGetPChainHeightForDestinationEpochCache verifies that the current epoch is fetched from the
// ProposerVM once and then served from the cache until the epoch's duration has elapsed.
func TestGetPChainHeightForDestinationEpochCache(t *testing.T) {
	const (
		epochDuration = time.Hour
		pChainHeight  = uint64(100)
		calls         = 3
	)
	testCases := []struct {
		name string
		// epochStart is when the epoch that the ProposerVM reports started.
		epochStart      time.Time
		expectedFetches int64
	}{
		{
			name:            "epoch within its duration is fetched once",
			epochStart:      time.Now(),
			expectedFetches: 1,
		},
		{
			name:            "epoch past its duration is fetched every time",
			epochStart:      time.Now().Add(-2 * epochDuration),
			expectedFetches: calls,
		},
	}

	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			var fetches atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fetches.Add(1)

				// The ProposerVM reports the epoch's start time in seconds.
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(
					w,
					`{"jsonrpc":"2.0","id":1,"result":{"number":"7","startTime":"%d","pChainHeight":"%d"}}`,
					test.epochStart.Unix(),
					pChainHeight,
				)
			}))
			t.Cleanup(server.Close)

			destClient := destinationClient{
				logger:         logging.NoLog{},
				proposerClient: clients.NewProposerVMAPI(server.URL, "test-chain", &basecfg.APIConfig{}),
				epochDuration:  epochDuration,
			}
			for i := 0; i < calls; i++ {
				height, err := destClient.GetPChainHeightForDestination(context.Background())
				require.NoError(t, err)
				require.Equal(t, pChainHeight, height)
			}
			require.Equal(t, test.expectedFetches, fetches.Load())
		})
	}
}

// recordedRequest is the part of an HTTP request the forwarding tests look at.
type recordedRequest struct {
	query  url.Values
	header http.Header
}

// recordedRequests collects the requests received by the RPC server behind
// newRecordingDestinationClient.
type recordedRequests struct {
	lock     sync.Mutex
	requests []recordedRequest
}

func (r *recordedRequests) record(request *http.Request) {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.requests = append(r.requests, recordedRequest{
		query:  request.URL.Query(),
		header: request.Header.Clone(),
	})
}

// reset forgets every request recorded so far, so that the next call to
// requireForwarded only sees requests received after this point.
func (r *recordedRequests) reset() {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.requests = nil
}

// requireForwarded requires that at least one request was received since the
// last reset (or since the server started), and that every one of them carries
// all of the given query parameters and HTTP headers.
func (r *recordedRequests) requireForwarded(t *testing.T, queryParams, httpHeaders map[string]string) {
	t.Helper()
	r.lock.Lock()
	defer r.lock.Unlock()

	require.NotEmpty(t, r.requests, "no request reached the server")
	for i, request := range r.requests {
		for key, expectedValue := range queryParams {
			require.Equal(t, expectedValue, request.query.Get(key),
				"request %d: query param %s not forwarded correctly", i, key)
		}
		for key, expectedValue := range httpHeaders {
			require.Equal(t, expectedValue, request.header.Get(key),
				"request %d: header %s not forwarded correctly", i, key)
		}
	}
}

// newRecordingDestinationClient creates a destination client whose RPC endpoint
// is a test server that records every request it receives, and that is
// configured with the given query parameters and HTTP headers.
//
// Creating the client already sends requests (the chain ID and nonce lookups),
// so the returned recorder is not empty.
func newRecordingDestinationClient(
	t *testing.T,
	queryParams map[string]string,
	httpHeaders map[string]string,
) (*destinationClient, *recordedRequests) {
	t.Helper()

	recorded := &recordedRequests{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorded.record(r)

		// A hex quantity is a valid JSON-RPC result for every call these tests
		// make: the chain ID, nonce, block number and gas price lookups.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x1"}`))
	}))
	t.Cleanup(server.Close)

	destinationBlockchain := config.DestinationBlockchain{
		SubnetID:     "2TGBXcnwx5PqiXWiqxAKUaNSqDguXNh1mxnp82jui68hxJSZAx",
		BlockchainID: "S4mMqUXe7vHsGiRAma6bv3CKnyaLssyAxmQ2KvFpX1KEvfFCD",
		RPCEndpoint: basecfg.APIConfig{
			BaseURL:     server.URL,
			QueryParams: queryParams,
			HTTPHeaders: httpHeaders,
		},
		AccountPrivateKeys: []string{"56289e99c94b6912bfc12adc093c9b51124f0dc54ac7a766b2bc5ccf558d8027"},
	}

	client, err := NewDestinationClient(logging.NoLog{}, &destinationBlockchain, time.Minute)
	require.NoError(t, err)

	return client, recorded
}

// TestDestinationClient_QueryParamsForwarding verifies that query parameters are forwarded correctly
func TestDestinationClient_QueryParamsForwarding(t *testing.T) {
	tests := []struct {
		name        string
		queryParams map[string]string
	}{
		{
			name: "single query param",
			queryParams: map[string]string{
				"token": "test-token-123",
			},
		},
		{
			name: "multiple query params",
			queryParams: map[string]string{
				"token":   "test-token-456",
				"api-key": "secret-key-789",
			},
		},
		{
			name: "query params with special characters",
			queryParams: map[string]string{
				"token": "token-with-dashes_and_underscores",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, recorded := newRecordingDestinationClient(t, tt.queryParams, nil)
			recorded.requireForwarded(t, tt.queryParams, nil)
		})
	}
}

// TestDestinationClient_HTTPHeadersForwarding verifies that HTTP headers are forwarded correctly
func TestDestinationClient_HTTPHeadersForwarding(t *testing.T) {
	tests := []struct {
		name        string
		httpHeaders map[string]string
	}{
		{
			name: "authorization header",
			httpHeaders: map[string]string{
				"Authorization": "Bearer test-token",
			},
		},
		{
			name: "multiple headers",
			httpHeaders: map[string]string{
				"Authorization": "Bearer test-token",
				"X-API-Key":     "secret-key",
				"X-Custom":      "custom-value",
			},
		},
		{
			name: "headers with special values",
			httpHeaders: map[string]string{
				"X-Token": "token-with-dashes-123",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, recorded := newRecordingDestinationClient(t, nil, tt.httpHeaders)
			recorded.requireForwarded(t, nil, tt.httpHeaders)
		})
	}
}

// TestDestinationClient_CombinedQueryParamsAndHeaders verifies both work together
func TestDestinationClient_CombinedQueryParamsAndHeaders(t *testing.T) {
	queryParams := map[string]string{
		"token":   "query-token",
		"api-key": "query-key",
	}
	httpHeaders := map[string]string{
		"Authorization": "Bearer header-token",
		"X-API-Key":     "header-key",
	}

	_, recorded := newRecordingDestinationClient(t, queryParams, httpHeaders)
	recorded.requireForwarded(t, queryParams, httpHeaders)
}

// requireAllRPCCallsForward verifies that ALL RPC calls made by the EVM client,
// both while it is created and through it afterwards, forward the given query
// parameters and HTTP headers.
func requireAllRPCCallsForward(t *testing.T, queryParams, httpHeaders map[string]string) {
	t.Helper()

	client, recorded := newRecordingDestinationClient(t, queryParams, httpHeaders)
	// The requests sent while creating the client.
	recorded.requireForwarded(t, queryParams, httpHeaders)

	ethClient := client.Client()
	rpcCalls := []struct {
		name string
		call func(ctx context.Context) error
	}{
		{
			name: "BlockNumber",
			call: func(ctx context.Context) error {
				_, err := client.avaRPCClient.BlockNumber(ctx)
				return err
			},
		},
		{
			name: "SuggestGasPrice",
			call: func(ctx context.Context) error {
				_, err := ethClient.SuggestGasPrice(ctx)
				return err
			},
		},
		{
			name: "SuggestGasTipCap",
			call: func(ctx context.Context) error {
				_, err := ethClient.SuggestGasTipCap(ctx)
				return err
			},
		},
	}

	for _, rpcCall := range rpcCalls {
		t.Run(rpcCall.name, func(t *testing.T) {
			// Start from an empty recorder, so that the requests sent while
			// creating the client or by an earlier call cannot satisfy the
			// assertions for this one.
			recorded.reset()
			require.NoError(t, rpcCall.call(t.Context()))
			recorded.requireForwarded(t, queryParams, httpHeaders)
		})
	}
}

// TestDestinationClient_AllRPCCallsForwardQueryParams verifies that ALL RPC calls
// made by the EVM client correctly forward query parameters
func TestDestinationClient_AllRPCCallsForwardQueryParams(t *testing.T) {
	requireAllRPCCallsForward(t, map[string]string{
		"token":   "test-token-123",
		"api-key": "secret-key-789",
	}, nil)
}

// TestDestinationClient_AllRPCCallsForwardHTTPHeaders verifies that ALL RPC calls
// made by the EVM client correctly forward HTTP headers
func TestDestinationClient_AllRPCCallsForwardHTTPHeaders(t *testing.T) {
	requireAllRPCCallsForward(t, nil, map[string]string{
		"Authorization": "Bearer test-token",
		"X-API-Key":     "secret-key",
	})
}
