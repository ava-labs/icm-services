// (c) 2025, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package evm

import (
	"context"
	"fmt"

	"github.com/ava-labs/avalanchego/graft/subnet-evm/params"
	"github.com/ava-labs/avalanchego/graft/subnet-evm/precompile/contracts/warp"
	_ "github.com/ava-labs/avalanchego/graft/subnet-evm/precompile/registry" // Force-load precompiles to trigger registration
	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/constants"
	"github.com/ava-labs/icm-services/relayer/config"
	"github.com/ava-labs/libevm/core/types"
	"github.com/ava-labs/libevm/rpc"
)

const warpConfigKey = "warpConfig"

var _ chainConfigClient = (*rpcChainConfigClient)(nil)

// chainConfigClient reads what is needed to find a chain's active Warp config.
type chainConfigClient interface {
	ChainConfig(ctx context.Context) (*params.ChainConfigWithUpgradesJSON, error)
	LatestHeader(ctx context.Context) (*types.Header, error)
}

type rpcChainConfigClient struct {
	c *rpc.Client
}

func (rc *rpcChainConfigClient) ChainConfig(ctx context.Context) (*params.ChainConfigWithUpgradesJSON, error) {
	var result *params.ChainConfigWithUpgradesJSON
	err := rc.c.CallContext(ctx, &result, "eth_getChainConfig")
	if err != nil {
		return nil, err
	}
	return result, err
}

func (rc *rpcChainConfigClient) LatestHeader(ctx context.Context) (*types.Header, error) {
	var header *types.Header
	err := rc.c.CallContext(ctx, &header, "eth_getBlockByNumber", "latest", false)
	return header, err
}

// fetchWarpConfig returns the Warp config of a destination blockchain validated by [subnetID].
// [client] is only called for a blockchain that is not on the Primary Network.
func fetchWarpConfig(subnetID ids.ID, client chainConfigClient) (config.WarpConfig, error) {
	// If the destination blockchain is the primary network, use the default quorum
	// primary network signers here are irrelevant and can be left at default value
	if subnetID == constants.PrimaryNetworkID {
		return config.WarpConfig{
			QuorumNumerator: warp.WarpDefaultQuorumNumerator,
		}, nil
	}
	subnetWarpConfig, err := getWarpConfig(client)
	if err != nil {
		return config.WarpConfig{}, err
	}
	return warpConfigFromSubnetWarpConfig(*subnetWarpConfig), nil
}

// If the numerator in the Warp config is 0, use the default value
func warpConfigFromSubnetWarpConfig(inputConfig warp.Config) config.WarpConfig {
	if inputConfig.QuorumNumerator == 0 {
		return config.WarpConfig{
			QuorumNumerator:              warp.WarpDefaultQuorumNumerator,
			RequirePrimaryNetworkSigners: inputConfig.RequirePrimaryNetworkSigners,
		}
	}
	return config.WarpConfig{
		QuorumNumerator:              inputConfig.QuorumNumerator,
		RequirePrimaryNetworkSigners: inputConfig.RequirePrimaryNetworkSigners,
	}
}

func getWarpConfig(client chainConfigClient) (*warp.Config, error) {
	// Fetch the subnet's chain config
	chainConfig, err := client.ChainConfig(context.Background())
	if err != nil {
		return nil, fmt.Errorf("failed to fetch chain config")
	}

	latestHeader, err := client.LatestHeader(context.Background())
	if err != nil {
		return nil, fmt.Errorf("failed to fetch latest block")
	}

	// First, check the list of precompile upgrades to get the most up to date Warp config
	// We only need to consider the most recent activated Warp config, since the QuorumNumerator is used
	// at signature verification time on the receiving chain, regardless of the Warp config at the
	// time of the message's creation
	var warpConfig *warp.Config
	for _, precompile := range chainConfig.UpgradeConfig.PrecompileUpgrades {
		cfg, ok := precompile.Config.(*warp.Config)
		if !ok {
			continue
		}

		// If the upgrade is scheduled in the future, skip it. If it activates during the lifetime of the relayer
		// it will become unhealthy and restart and pick up the new config on next startup.
		if cfg.Timestamp() != nil && *cfg.Timestamp() > latestHeader.Time {
			continue
		}

		// This is the first non-future config found, so use it for now.
		if warpConfig == nil {
			warpConfig = cfg
			continue
		}
		// Do the nil check to avoid a panic if the initial config has no timestamp.
		if warpConfig.Timestamp() == nil || *cfg.Timestamp() > *warpConfig.Timestamp() {
			warpConfig = cfg
		}
	}
	if warpConfig != nil {
		return warpConfig, nil
	}

	extra := params.GetExtra(&chainConfig.ChainConfig)
	// If we didn't find the Warp config in the upgrade precompile list, check the genesis config
	warpConfig, ok := extra.GenesisPrecompiles[warpConfigKey].(*warp.Config)
	if !ok {
		return nil, fmt.Errorf("no Warp config found in chain config")
	}
	return warpConfig, nil
}
