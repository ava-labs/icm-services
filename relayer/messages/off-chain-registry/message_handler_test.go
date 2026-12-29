// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package offchainregistry

import (
	"context"
	"math/big"
	"testing"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/constants"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/avalanchego/vms/platformvm/warp"
	"github.com/ava-labs/avalanchego/vms/platformvm/warp/payload"
	teleporterregistry "github.com/ava-labs/icm-services/abi-bindings/go/teleporter/registry/TeleporterRegistry"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/icm-services/relayer/messages"
	"github.com/ava-labs/icm-services/relayer/messages/mocks"
	mock_evm "github.com/ava-labs/icm-services/vms/evm/mocks"
	mock_vms "github.com/ava-labs/icm-services/vms/mocks"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/core/types"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

var (
	messageProtocolAddress    = common.HexToAddress("0x0000000000000000000000000000000000000000")
	teleporterRegistryAddress = common.HexToAddress("0xd81545385803bCD83bd59f58Ba2d2c0562387F83")
	messageProtocolConfig     = config.MessageProtocolConfig{
		MessageFormat: config.OFF_CHAIN_REGISTRY.String(),
		Settings: map[string]interface{}{
			"teleporter-registry-address": teleporterRegistryAddress.Hex(),
		},
	}
	destinationBlockchainIDString = "S4mMqUXe7vHsGiRAma6bv3CKnyaLssyAxmQ2KvFpX1KEvfFCD"
	destinationBlockchainID       ids.ID
)

// sourceMessage returns the source chain message that [unsignedMessage] was provided to the
// relayer as, in the protocol agnostic form the message handler factory receives.
func toSourceMessage(unsignedMessage *warp.UnsignedMessage) *messages.SourceMessage {
	return &messages.SourceMessage{
		SourceBlockchainID: unsignedMessage.SourceChainID,
		ProtocolAddress:    messageProtocolAddress,
		Payload:            unsignedMessage.Bytes(),
	}
}

func init() {
	var err error
	destinationBlockchainID, err = ids.FromString(destinationBlockchainIDString)
	if err != nil {
		panic(err)
	}
}

type CallContractChecker struct {
	expectedAddress common.Address
	expectedError   error
	times           int
}

func TestShouldSendMessage(t *testing.T) {
	testCases := []struct {
		name                      string
		destinationBlockchainID   ids.ID
		entry                     teleporterregistry.ProtocolRegistryEntry
		isMessageInvalid          bool
		clientTimes               int
		getAddressFromVersionCall *CallContractChecker
		expectedError             bool
		expectedResult            bool
	}{
		{
			name:                    "address/version not registered",
			destinationBlockchainID: destinationBlockchainID,
			entry: teleporterregistry.ProtocolRegistryEntry{
				Version:         big.NewInt(1),
				ProtocolAddress: common.HexToAddress("0x0123456789abcdef0123456789abcdef01234567"),
			},
			clientTimes: 1,
			getAddressFromVersionCall: &CallContractChecker{
				expectedError: errors.New(revertVersionNotFoundString),
				times:         1,
			},
			expectedError:  false,
			expectedResult: true,
		},
		{
			name:                    "address already registered under the same version",
			destinationBlockchainID: destinationBlockchainID,
			entry: teleporterregistry.ProtocolRegistryEntry{
				Version:         big.NewInt(1),
				ProtocolAddress: common.HexToAddress("0x0123456789abcdef0123456789abcdef01234567"),
			},
			clientTimes: 1,
			getAddressFromVersionCall: &CallContractChecker{
				expectedAddress: common.HexToAddress("0x0123456789abcdef0123456789abcdef01234567"), // same as test.entry
				times:           1,
			},
			expectedError:  false,
			expectedResult: false,
		},
		{
			name:                    "address not registered, version already registered",
			destinationBlockchainID: destinationBlockchainID,
			entry: teleporterregistry.ProtocolRegistryEntry{
				Version:         big.NewInt(1),
				ProtocolAddress: common.HexToAddress("0x0123456789abcdef0123456789abcdef01234567"),
			},
			clientTimes: 1,
			getAddressFromVersionCall: &CallContractChecker{
				expectedAddress: common.HexToAddress("0x1123456789abcdef0123456789abcdef01234567"), // different than test.entry
				times:           1,
			},
			expectedError:  false,
			expectedResult: false,
		},
		{
			name:                    "invalid message",
			destinationBlockchainID: destinationBlockchainID,
			entry: teleporterregistry.ProtocolRegistryEntry{
				Version:         big.NewInt(1),
				ProtocolAddress: common.HexToAddress("0x0123456789abcdef0123456789abcdef01234567"),
			},
			isMessageInvalid: true,
			clientTimes:      1,
			getAddressFromVersionCall: &CallContractChecker{
				expectedError: errors.New("unknown error"),
				times:         1,
			},
			expectedError:  true,
			expectedResult: false,
		},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)

			mockClient := mock_vms.NewMockDestinationClient(ctrl)

			factory, err := NewMessageHandlerFactory(messageProtocolConfig)
			require.NoError(t, err)
			ethClient := mock_evm.NewMockClient(ctrl)
			mockClient.EXPECT().
				Client().
				Return(ethClient).
				Times(test.clientTimes)
			mockClient.EXPECT().DestinationBlockchainID().Return(test.destinationBlockchainID).AnyTimes()
			if test.getAddressFromVersionCall != nil {
				output, err := packGetAddressFromVersionOutput(test.getAddressFromVersionCall.expectedAddress)
				require.NoError(t, err)
				ethClient.EXPECT().
					CallContract(gomock.Any(), gomock.Any(), gomock.Any()).
					Return(output, test.getAddressFromVersionCall.expectedError).
					Times(test.getAddressFromVersionCall.times)
			}

			// construct the signed message
			var unsignedMessage *warp.UnsignedMessage
			if test.isMessageInvalid {
				unsignedMessage = createInvalidRegistryUnsignedWarpMessage(
					t,
					test.entry,
					teleporterRegistryAddress,
					test.destinationBlockchainID,
				)
			} else {
				unsignedMessage = createRegistryUnsignedWarpMessage(
					t,
					test.entry,
					teleporterRegistryAddress,
					test.destinationBlockchainID,
				)
			}
			handler, err := factory.NewMessageHandler(
				logging.NoLog{},
				toSourceMessage(unsignedMessage),
				mockClient,
				nil,
				mocks.NewMockMetrics(ctrl),
				ids.Empty,
				0,
			)
			require.NoError(t, err)
			result, err := handler.(*messageHandler).ShouldSendMessage()
			if test.expectedError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, test.expectedResult, result)
			}
		})
	}
}

// A transaction that is mined but reverts registered nothing, so SendMessage must report it as a
// failure rather than return its hash as a successful delivery.
func TestSendMessageChecksReceiptStatus(t *testing.T) {
	txHash := common.HexToHash("0x1234")
	testCases := []struct {
		name          string
		status        uint64
		gasUsed       uint64
		expectedHash  common.Hash
		expectedError bool
		// nonRetryable is whether the error must stop the relayer from re-broadcasting.
		nonRetryable bool
	}{
		{
			name:         "successful transaction",
			status:       types.ReceiptStatusSuccessful,
			gasUsed:      100_000,
			expectedHash: txHash,
		},
		{
			// A revert with gas to spare may succeed on a resend, for example once a fresh
			// signature accounts for validator churn.
			name:          "reverted transaction",
			status:        types.ReceiptStatusFailed,
			gasUsed:       100_000,
			expectedError: true,
		},
		{
			// The gas limit is fixed, so a resend would run out of gas again.
			name:          "reverted out of gas",
			status:        types.ReceiptStatusFailed,
			gasUsed:       addProtocolVersionGasLimit,
			expectedError: true,
			nonRetryable:  true,
		},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)

			mockClient := mock_vms.NewMockDestinationClient(ctrl)
			mockClient.EXPECT().DestinationBlockchainID().Return(destinationBlockchainID).AnyTimes()
			mockClient.EXPECT().
				SendTx(
					gomock.Any(),
					gomock.Any(),
					gomock.Any(),
					teleporterRegistryAddress,
					addProtocolVersionGasLimit,
					gomock.Any(),
				).
				Return(&types.Receipt{Status: test.status, GasUsed: test.gasUsed, TxHash: txHash}, nil).
				Times(1)

			factory, err := NewMessageHandlerFactory(messageProtocolConfig)
			require.NoError(t, err)
			unsignedMessage := createRegistryUnsignedWarpMessage(
				t,
				teleporterregistry.ProtocolRegistryEntry{
					Version:         big.NewInt(1),
					ProtocolAddress: common.HexToAddress("0x1"),
				},
				teleporterRegistryAddress,
				destinationBlockchainID,
			)
			handler, err := factory.NewMessageHandler(
				logging.NoLog{},
				toSourceMessage(unsignedMessage),
				mockClient,
				nil,
				mocks.NewMockMetrics(ctrl),
				ids.Empty,
				0,
			)
			require.NoError(t, err)
			signedMessage, err := warp.NewMessage(unsignedMessage, &warp.BitSetSignature{})
			require.NoError(t, err)

			hash, err := handler.(*messageHandler).SendMessage(context.Background(), signedMessage)
			require.Equal(t, test.expectedHash, hash)
			if !test.expectedError {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			if test.nonRetryable {
				require.ErrorIs(t, err, messages.ErrDeliveryOutOfGas)
				require.ErrorIs(t, err, messages.ErrNonRetryable)
			} else {
				require.NotErrorIs(t, err, messages.ErrNonRetryable)
				require.ErrorContains(t, err, txHash.Hex())
			}
		})
	}
}

func createRegistryUnsignedWarpMessage(
	t *testing.T,
	entry teleporterregistry.ProtocolRegistryEntry,
	teleporterRegistryAddress common.Address,
	blockchainID ids.ID,
) *warp.UnsignedMessage {
	payloadBytes, err := teleporterregistry.PackTeleporterRegistryWarpPayload(entry, teleporterRegistryAddress)
	require.NoError(t, err)

	addressedPayload, err := payload.NewAddressedCall(messageProtocolAddress[:], payloadBytes)
	require.NoError(t, err)

	unsignedMessage, err := warp.NewUnsignedMessage(
		constants.LocalID,
		blockchainID,
		addressedPayload.Bytes())
	require.NoError(t, err)

	return unsignedMessage
}

func createInvalidRegistryUnsignedWarpMessage(
	t *testing.T,
	entry teleporterregistry.ProtocolRegistryEntry,
	teleporterRegistryAddress common.Address,
	blockchainID ids.ID,
) *warp.UnsignedMessage {
	payloadBytes, err := teleporterregistry.PackTeleporterRegistryWarpPayload(entry, teleporterRegistryAddress)
	require.NoError(t, err)

	invalidAddressedPayload, err := payload.NewAddressedCall(
		messageProtocolAddress[:],
		append(payloadBytes, []byte{1, 2, 3, 4}...),
	)
	require.NoError(t, err)

	invalidUnsignedMessage, err := warp.NewUnsignedMessage(
		constants.LocalID,
		blockchainID,
		invalidAddressedPayload.Bytes())
	require.NoError(t, err)

	return invalidUnsignedMessage
}

func packGetAddressFromVersionOutput(address common.Address) ([]byte, error) {
	abi, err := teleporterregistry.TeleporterRegistryMetaData.GetAbi()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get abi")
	}

	return abi.PackOutput("getAddressFromVersion", address)
}
