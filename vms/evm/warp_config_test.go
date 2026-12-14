// Copyright (C) 2025, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package evm

import (
	"context"
	"testing"
	"time"

	"github.com/ava-labs/avalanchego/graft/subnet-evm/params"
	"github.com/ava-labs/avalanchego/graft/subnet-evm/params/extras"
	"github.com/ava-labs/avalanchego/graft/subnet-evm/precompile/contracts/warp"
	"github.com/ava-labs/avalanchego/graft/subnet-evm/precompile/precompileconfig"
	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/constants"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/libevm/core/types"
	"github.com/stretchr/testify/require"
)

type stubChainConfigClient struct {
	chainConfig  *params.ChainConfigWithUpgradesJSON
	latestHeader *types.Header
}

func (c *stubChainConfigClient) ChainConfig(ctx context.Context) (*params.ChainConfigWithUpgradesJSON, error) {
	return c.chainConfig, nil
}

func (c *stubChainConfigClient) LatestHeader(ctx context.Context) (*types.Header, error) {
	return c.latestHeader, nil
}

// A blockchain on the Primary Network uses the default quorum, without asking the chain: the
// client is nil.
func TestFetchWarpConfigOfPrimaryNetwork(t *testing.T) {
	warpConfig, err := fetchWarpConfig(constants.PrimaryNetworkID, nil)
	require.NoError(t, err)
	require.Equal(t, config.WarpConfig{QuorumNumerator: warp.WarpDefaultQuorumNumerator}, warpConfig)
}

func TestGetWarpConfig(t *testing.T) {
	blockchainID, err := ids.FromString("p433wpuXyJiDhyazPYyZMJeaoPSW76CBZ2x7wrVPLgvokotXz")
	require.NoError(t, err)
	subnetID, err := ids.FromString("2PsShLjrFFwR51DMcAh8pyuwzLn1Ym3zRhuXLTmLCR1STk2mL6")
	require.NoError(t, err)

	beforeCurrentBlockTime1 := uint64(time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC).Unix())
	beforeCurrentBlockTime2 := uint64(time.Date(2025, 9, 10, 0, 0, 0, 0, time.UTC).Unix())
	afterCurrentBlockTime := uint64(time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC).Unix())

	currentBlockTime := uint64(time.Date(2025, 9, 15, 0, 0, 0, 0, time.UTC).Unix())
	currentBlock := types.NewBlock(&types.Header{
		Time: currentBlockTime,
	}, nil, nil, nil, nil)

	testCases := []struct {
		name                string
		blockchainID        ids.ID
		subnetID            ids.ID
		chainConfig         params.ChainConfigWithUpgradesJSON
		getChainConfigCalls int
		expectedError       error
		expectedWarpConfig  config.WarpConfig
	}{
		{
			name:                "subnet genesis precompile",
			blockchainID:        blockchainID,
			subnetID:            subnetID,
			getChainConfigCalls: 1,
			chainConfig: params.ChainConfigWithUpgradesJSON{
				ChainConfig: *params.WithExtra(
					&params.ChainConfig{},
					&extras.ChainConfig{
						GenesisPrecompiles: extras.Precompiles{
							warpConfigKey: &warp.Config{
								QuorumNumerator: 0,
							},
						},
					},
				),
			},
			expectedError: nil,
			expectedWarpConfig: config.WarpConfig{
				QuorumNumerator:              warp.WarpDefaultQuorumNumerator,
				RequirePrimaryNetworkSigners: false,
			},
		},
		{
			name:                "subnet genesis precompile non-default",
			blockchainID:        blockchainID,
			subnetID:            subnetID,
			getChainConfigCalls: 1,
			chainConfig: params.ChainConfigWithUpgradesJSON{
				ChainConfig: *params.WithExtra(
					&params.ChainConfig{},
					&extras.ChainConfig{
						GenesisPrecompiles: extras.Precompiles{
							warpConfigKey: &warp.Config{
								QuorumNumerator: 50,
							},
						},
					},
				),
			},
			expectedError: nil,
			expectedWarpConfig: config.WarpConfig{
				QuorumNumerator:              50,
				RequirePrimaryNetworkSigners: false,
			},
		},
		{
			name:                "subnet upgrade precompile",
			blockchainID:        blockchainID,
			subnetID:            subnetID,
			getChainConfigCalls: 1,
			chainConfig: params.ChainConfigWithUpgradesJSON{
				UpgradeConfig: extras.UpgradeConfig{
					PrecompileUpgrades: []extras.PrecompileUpgrade{
						{
							Config: &warp.Config{
								QuorumNumerator: 0,
							},
						},
					},
				},
			},
			expectedError: nil,
			expectedWarpConfig: config.WarpConfig{
				QuorumNumerator:              warp.WarpDefaultQuorumNumerator,
				RequirePrimaryNetworkSigners: false,
			},
		},
		{
			name:                "subnet upgrade precompile non-default",
			blockchainID:        blockchainID,
			subnetID:            subnetID,
			getChainConfigCalls: 1,
			chainConfig: params.ChainConfigWithUpgradesJSON{
				UpgradeConfig: extras.UpgradeConfig{
					PrecompileUpgrades: []extras.PrecompileUpgrade{
						{
							Config: &warp.Config{
								QuorumNumerator: 50,
							},
						},
					},
				},
			},
			expectedError: nil,
			expectedWarpConfig: config.WarpConfig{
				QuorumNumerator:              50,
				RequirePrimaryNetworkSigners: false,
			},
		},
		{
			name:                "subnet multiple already activated upgrades",
			blockchainID:        blockchainID,
			subnetID:            subnetID,
			getChainConfigCalls: 1,
			chainConfig: params.ChainConfigWithUpgradesJSON{
				UpgradeConfig: extras.UpgradeConfig{
					PrecompileUpgrades: []extras.PrecompileUpgrade{
						{
							Config: &warp.Config{
								Upgrade: precompileconfig.Upgrade{
									BlockTimestamp: &beforeCurrentBlockTime1,
								},
								QuorumNumerator: 50,
							},
						},
						{
							Config: &warp.Config{
								Upgrade: precompileconfig.Upgrade{
									BlockTimestamp: &beforeCurrentBlockTime2,
								},
								QuorumNumerator:              60,
								RequirePrimaryNetworkSigners: true,
							},
						},
					},
				},
			},
			expectedError: nil,
			expectedWarpConfig: config.WarpConfig{
				QuorumNumerator:              60,
				RequirePrimaryNetworkSigners: true,
			},
		},
		{
			name:                "require primary network signers",
			blockchainID:        blockchainID,
			subnetID:            subnetID,
			getChainConfigCalls: 1,
			chainConfig: params.ChainConfigWithUpgradesJSON{
				ChainConfig: *params.WithExtra(
					&params.ChainConfig{},
					&extras.ChainConfig{
						GenesisPrecompiles: extras.Precompiles{
							warpConfigKey: &warp.Config{
								QuorumNumerator:              0,
								RequirePrimaryNetworkSigners: true,
							},
						},
					},
				),
			},
			expectedError: nil,
			expectedWarpConfig: config.WarpConfig{
				QuorumNumerator:              warp.WarpDefaultQuorumNumerator,
				RequirePrimaryNetworkSigners: true,
			},
		},
		{
			name:                "require primary network signers explicit false",
			blockchainID:        blockchainID,
			subnetID:            subnetID,
			getChainConfigCalls: 1,
			chainConfig: params.ChainConfigWithUpgradesJSON{
				ChainConfig: *params.WithExtra(
					&params.ChainConfig{},
					&extras.ChainConfig{
						GenesisPrecompiles: extras.Precompiles{
							warpConfigKey: &warp.Config{
								QuorumNumerator:              0,
								RequirePrimaryNetworkSigners: false,
							},
						},
					},
				),
			},
			expectedError: nil,
			expectedWarpConfig: config.WarpConfig{
				QuorumNumerator:              warp.WarpDefaultQuorumNumerator,
				RequirePrimaryNetworkSigners: false,
			},
		},
		{
			name:                "require primary network signers true in future",
			blockchainID:        blockchainID,
			subnetID:            subnetID,
			getChainConfigCalls: 1,
			chainConfig: params.ChainConfigWithUpgradesJSON{
				ChainConfig: *params.WithExtra(
					&params.ChainConfig{},
					&extras.ChainConfig{
						GenesisPrecompiles: extras.Precompiles{
							warpConfigKey: &warp.Config{
								QuorumNumerator:              0,
								RequirePrimaryNetworkSigners: false,
							},
						},
					},
				),
				UpgradeConfig: extras.UpgradeConfig{
					PrecompileUpgrades: []extras.PrecompileUpgrade{
						{
							Config: &warp.Config{
								Upgrade: precompileconfig.Upgrade{
									BlockTimestamp: &beforeCurrentBlockTime1,
								},
								QuorumNumerator:              80,
								RequirePrimaryNetworkSigners: false,
							},
						},
						{
							Config: &warp.Config{
								Upgrade: precompileconfig.Upgrade{
									BlockTimestamp: &afterCurrentBlockTime,
								},
								QuorumNumerator:              67,
								RequirePrimaryNetworkSigners: true,
							},
						},
					},
				},
			},
			expectedError: nil,
			expectedWarpConfig: config.WarpConfig{
				QuorumNumerator:              80,
				RequirePrimaryNetworkSigners: false,
			},
		},
		{
			name:                "upgrades listed out of order",
			blockchainID:        blockchainID,
			subnetID:            subnetID,
			getChainConfigCalls: 1,
			chainConfig: params.ChainConfigWithUpgradesJSON{
				ChainConfig: *params.WithExtra(
					&params.ChainConfig{},
					&extras.ChainConfig{
						GenesisPrecompiles: extras.Precompiles{
							warpConfigKey: &warp.Config{
								QuorumNumerator:              0,
								RequirePrimaryNetworkSigners: false,
							},
						},
					},
				),
				UpgradeConfig: extras.UpgradeConfig{
					PrecompileUpgrades: []extras.PrecompileUpgrade{
						{
							Config: &warp.Config{
								Upgrade: precompileconfig.Upgrade{
									BlockTimestamp: &afterCurrentBlockTime,
								},
								QuorumNumerator:              80,
								RequirePrimaryNetworkSigners: true,
							},
						},
						{
							Config: &warp.Config{
								Upgrade: precompileconfig.Upgrade{
									BlockTimestamp: &beforeCurrentBlockTime2,
								},
								QuorumNumerator:              90,
								RequirePrimaryNetworkSigners: true,
							},
						},
						{
							Config: &warp.Config{
								Upgrade: precompileconfig.Upgrade{
									BlockTimestamp: &beforeCurrentBlockTime1,
								},
								QuorumNumerator:              80,
								RequirePrimaryNetworkSigners: false,
							},
						},
					},
				},
			},
			expectedError: nil,
			expectedWarpConfig: config.WarpConfig{
				QuorumNumerator:              90,
				RequirePrimaryNetworkSigners: true,
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			client := stubChainConfigClient{
				chainConfig:  &testCase.chainConfig,
				latestHeader: currentBlock.Header(),
			}

			subnetWarpConfig, err := getWarpConfig(&client)
			require.Equal(t, testCase.expectedError, err)
			expectedWarpConfig := warpConfigFromSubnetWarpConfig(*subnetWarpConfig)
			require.Equal(t, testCase.expectedWarpConfig, expectedWarpConfig)
		})
	}
}
