// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package checkpoint

import (
	"errors"
	"testing"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/icm-services/relayer/database"
	mock_database "github.com/ava-labs/icm-services/relayer/database/mocks"
	"github.com/ava-labs/libevm/common"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestStartingHeight(t *testing.T) {
	currentBlock := uint64(200) // Higher than any of the test case cfg or db values
	testCases := []struct {
		name          string
		cfgBlock      uint64
		dbBlock       uint64
		found         bool
		expectedBlock uint64
	}{
		{
			name:          "value in cfg, no value in db",
			cfgBlock:      100,
			expectedBlock: 100,
		},
		{
			name:          "DB value greater than cfg value",
			cfgBlock:      100,
			dbBlock:       200,
			found:         true,
			expectedBlock: 200,
		},
		{
			name:          "cfg value greater than DB value",
			cfgBlock:      200,
			dbBlock:       100,
			found:         true,
			expectedBlock: 200,
		},
		{
			name:          "no DB value, no cfg value",
			expectedBlock: currentBlock,
		},
		{
			// A stored height of zero is still a stored height: it does not fall back to the head.
			name:          "zero DB value, no cfg value",
			found:         true,
			expectedBlock: 0,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			height := StartingHeight(logging.NoLog{}, testCase.dbBlock, testCase.found, testCase.cfgBlock, currentBlock)
			require.Equal(t, testCase.expectedBlock, height)
		})
	}
}

func TestStoredHeight(t *testing.T) {
	relayerID := database.NewRelayerID(
		common.HexToAddress("0xd81545385803bCD83bd59f58Ba2d2c0562387F83"),
		ids.GenerateTestID(),
		ids.GenerateTestID(),
		database.AllAllowedAddress,
		database.AllAllowedAddress,
	)
	historicalID := database.CalculateRelayerIDHistorical(
		relayerID.SourceBlockchainID,
		relayerID.DestinationBlockchainID,
		relayerID.OriginSenderAddress,
		relayerID.DestinationAddress,
	)
	// Stands for any failure to read a stored height, such as a value that is not a height or
	// a database that cannot be reached.
	errUnknown := errors.New("unreadable height")

	type result struct {
		height uint64
		err    error
	}
	testCases := []struct {
		name string
		// current and historical are what the database holds under the relayer's current and
		// historical IDs. A nil historical means the historical ID must not be looked up.
		current        result
		historical     *result
		expectedHeight uint64
		expectedFound  bool
		expectedErr    error
	}{
		{
			name:           "height under the current ID",
			current:        result{height: 100},
			expectedHeight: 100,
			expectedFound:  true,
		},
		{
			name:       "no height under either ID",
			current:    result{err: database.ErrKeyNotFound},
			historical: &result{err: database.ErrKeyNotFound},
		},
		{
			name:           "height only under the historical ID",
			current:        result{err: database.ErrKeyNotFound},
			historical:     &result{height: 50},
			expectedHeight: 50,
			expectedFound:  true,
		},
		{
			// JSON storage rejects IDs it was not configured with, which the historical ID is.
			name:       "historical ID not configured",
			current:    result{err: database.ErrKeyNotFound},
			historical: &result{err: database.ErrDatabaseMisconfiguration},
		},
		{
			// An unreadable height under the current ID is reported, not replaced by an older
			// one: the historical ID is not looked up.
			name:        "error under the current ID",
			current:     result{err: errUnknown},
			expectedErr: errUnknown,
		},
		{
			// An unreadable height under the historical ID is reported, not treated as missing.
			name:        "error under the historical ID",
			current:     result{err: database.ErrKeyNotFound},
			historical:  &result{err: errUnknown},
			expectedErr: errUnknown,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			db := mock_database.NewMockRelayerDatabase(gomock.NewController(t))
			db.EXPECT().
				GetLatestProcessedBlockHeight(relayerID.ID).
				Return(testCase.current.height, testCase.current.err).
				Times(1)
			if testCase.historical != nil {
				db.EXPECT().
					GetLatestProcessedBlockHeight(historicalID).
					Return(testCase.historical.height, testCase.historical.err).
					Times(1)
			}

			height, found, err := StoredHeight(db, relayerID)
			require.ErrorIs(t, err, testCase.expectedErr)
			require.Equal(t, testCase.expectedHeight, height)
			require.Equal(t, testCase.expectedFound, found)
		})
	}
}

// JSON storage has no entry for a relayer that has not run yet, and rejects the historical ID it
// was never configured with. Neither is an error: the relayer simply has no stored height, and a
// height it then stores is found.
func TestStoredHeightJSONStorage(t *testing.T) {
	relayerID := database.NewRelayerID(
		common.HexToAddress("0xd81545385803bCD83bd59f58Ba2d2c0562387F83"),
		ids.GenerateTestID(),
		ids.GenerateTestID(),
		database.AllAllowedAddress,
		database.AllAllowedAddress,
	)
	db, err := database.NewJSONFileStorage(logging.NoLog{}, t.TempDir(), []database.RelayerID{relayerID})
	require.NoError(t, err)

	height, found, err := StoredHeight(db, relayerID)
	require.NoError(t, err)
	require.False(t, found)
	require.Zero(t, height)

	require.NoError(t, db.PutLatestProcessedBlockHeight(relayerID.ID, 123))
	height, found, err = StoredHeight(db, relayerID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, uint64(123), height)
}
