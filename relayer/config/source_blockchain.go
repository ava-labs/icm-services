package config

import (
	"errors"
	"fmt"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/set"
	basecfg "github.com/ava-labs/icm-services/config"
	"github.com/ava-labs/icm-services/utils"
	"github.com/ava-labs/libevm/common"
)

const (
	defaultMaxBlocksPerRequest = 200
	// maxBlocksPerRequestLimit is the largest log range the relayer already queries elsewhere
	// (destinationBlockRange in relayer/messages/zk). A larger value is almost certainly a mistake,
	// such as a negative number that the weakly typed config decoder turns into a huge uint64.
	maxBlocksPerRequestLimit = 10_000
)

var errMaxBlocksPerRequestTooLarge = errors.New("max-blocks-per-request is too large")

// Source blockchain configuration.
// Specifies how to connect to and listen for messages on the source blockchain.
// Specifies the message protocols supported by the relayer for this blockchain.
// Specifies the supported source addresses, and destination blockchains and addresses.
// Specifies the height from which to start processing historical blocks.
type SourceBlockchain struct {
	SubnetID                          string                           `mapstructure:"subnet-id" json:"subnet-id"`
	BlockchainID                      string                           `mapstructure:"blockchain-id" json:"blockchain-id"`                                                 //nolint:lll
	RPCEndpoint                       basecfg.APIConfig                `mapstructure:"rpc-endpoint" json:"rpc-endpoint"`                                                   //nolint:lll
	WSEndpoint                        basecfg.APIConfig                `mapstructure:"ws-endpoint" json:"ws-endpoint"`                                                     //nolint:lll
	MessageContracts                  map[string]MessageProtocolConfig `mapstructure:"message-contracts" json:"message-contracts"`                                         //nolint:lll
	SupportedDestinations             []*SupportedDestination          `mapstructure:"supported-destinations" json:"supported-destinations"`                               //nolint:lll
	ProcessHistoricalBlocksFromHeight uint64                           `mapstructure:"process-historical-blocks-from-height" json:"process-historical-blocks-from-height"` //nolint:lll
	MaxBlocksPerRequest               uint64                           `mapstructure:"max-blocks-per-request" json:"max-blocks-per-request,omitempty"`                     //nolint:lll
	AllowedOriginSenderAddresses      []string                         `mapstructure:"allowed-origin-sender-addresses" json:"allowed-origin-sender-addresses"`             //nolint:lll

	// convenience fields to access parsed data after initialization
	protocols                    []Protocol
	subnetID                     ids.ID
	blockchainID                 ids.ID
	allowedOriginSenderAddresses []common.Address
}

// Validates the source subnet configuration, including verifying that the supported destinations are present in
// destinationBlockchainIDs. Fills in defaults for unset optional public fields, and initializes private fields
// available through getters.
func (s *SourceBlockchain) Validate(destinationBlockchainIDs *set.Set[string]) error {
	if s.MaxBlocksPerRequest == 0 {
		s.MaxBlocksPerRequest = defaultMaxBlocksPerRequest
	}
	if s.MaxBlocksPerRequest > maxBlocksPerRequestLimit {
		return fmt.Errorf(
			"%w: %d, the maximum is %d",
			errMaxBlocksPerRequestTooLarge,
			s.MaxBlocksPerRequest,
			maxBlocksPerRequestLimit,
		)
	}
	if err := s.RPCEndpoint.Validate(); err != nil {
		return fmt.Errorf("invalid rpc-endpoint in source subnet configuration: %w", err)
	}
	if err := s.WSEndpoint.Validate(); err != nil {
		return fmt.Errorf("invalid ws-endpoint in source subnet configuration: %w", err)
	}

	// Validate the EVM settings and message protocol for each contract
	for messageContractAddress, messageConfig := range s.MessageContracts {
		if !common.IsHexAddress(messageContractAddress) {
			return fmt.Errorf("invalid message contract address in EVM source subnet: %s", messageContractAddress)
		}
		protocol := ParseMessageProtocol(messageConfig.MessageFormat)
		if protocol == UNKNOWN_MESSAGE_PROTOCOL {
			return fmt.Errorf("unsupported message protocol for source subnet: %s", messageConfig.MessageFormat)
		}
		s.protocols = append(s.protocols, Protocol{
			Address: common.HexToAddress(messageContractAddress),
			Type:    protocol,
		})
	}

	// Validate and store the subnet and blockchain IDs for future use
	blockchainID, err := utils.HexOrCB58ToID(s.BlockchainID)
	if err != nil {
		return fmt.Errorf("invalid blockchainID '%s' in configuration. error: %w", s.BlockchainID, err)
	}
	s.blockchainID = blockchainID
	subnetID, err := utils.HexOrCB58ToID(s.SubnetID)
	if err != nil {
		return fmt.Errorf("invalid subnetID '%s' in configuration. error: %w", s.SubnetID, err)
	}
	s.subnetID = subnetID

	// Destinations are matched by ID rather than by string, since the same ID may be written
	// cb58-encoded in one place and hex-encoded in another.
	destinationIDs := set.NewSet[ids.ID](destinationBlockchainIDs.Len())
	for blockchainIDStr := range *destinationBlockchainIDs {
		destinationID, err := utils.HexOrCB58ToID(blockchainIDStr)
		if err != nil {
			return fmt.Errorf("invalid destination blockchainID '%s' in configuration. error: %w", blockchainIDStr, err)
		}
		destinationIDs.Add(destinationID)
	}

	// If the list of supported destinations is empty, populate with all of the configured destinations
	if len(s.SupportedDestinations) == 0 {
		for _, destinationID := range destinationIDs.List() {
			s.SupportedDestinations = append(s.SupportedDestinations, &SupportedDestination{
				BlockchainID: destinationID.String(),
			})
		}
	}
	// Each address of a destination may be listed once, whichever encoding the destination's ID
	// is written in each time. A repeat would create a second relayer under the same relayer ID.
	// A destination listed without addresses allows any address, which the zero address stands
	// for here: it is not a valid address to list.
	type destinationAddress struct {
		blockchainID ids.ID
		address      common.Address
	}
	listed := set.Set[destinationAddress]{}
	for _, dest := range s.SupportedDestinations {
		blockchainID, err := utils.HexOrCB58ToID(dest.BlockchainID)
		if err != nil {
			return fmt.Errorf("invalid blockchainID in configuration. error: %w", err)
		}
		if !destinationIDs.Contains(blockchainID) {
			return fmt.Errorf(
				"configured source subnet %s has a supported destination blockchain ID %s that is not configured as a destination blockchain", //nolint:lll
				s.SubnetID,
				blockchainID,
			)
		}
		dest.blockchainID = blockchainID
		for _, addressStr := range dest.Addresses {
			if !common.IsHexAddress(addressStr) {
				return fmt.Errorf(
					"invalid allowed destination address in source blockchain configuration: %s",
					addressStr,
				)
			}
			address := common.HexToAddress(addressStr)
			if address == utils.ZeroAddress {
				return fmt.Errorf(
					"invalid allowed destination address in source blockchain configuration: %s",
					addressStr,
				)
			}
			dest.addresses = append(dest.addresses, address)
		}

		addresses := dest.addresses
		if len(addresses) == 0 {
			addresses = []common.Address{utils.ZeroAddress}
		}
		for _, address := range addresses {
			key := destinationAddress{blockchainID: blockchainID, address: address}
			if listed.Contains(key) {
				if address == utils.ZeroAddress {
					return fmt.Errorf(
						"supported destination blockchain ID %s is listed more than once without addresses",
						blockchainID,
					)
				}
				return fmt.Errorf(
					"supported destination blockchain ID %s lists address %s more than once",
					blockchainID,
					address,
				)
			}
			listed.Add(key)
		}
	}

	// Validate and store the allowed origin source addresses
	allowedOriginSenderAddresses := make([]common.Address, len(s.AllowedOriginSenderAddresses))
	for i, addressStr := range s.AllowedOriginSenderAddresses {
		if !common.IsHexAddress(addressStr) {
			return fmt.Errorf(
				"invalid allowed origin sender address in source blockchain configuration: %s",
				addressStr,
			)
		}
		address := common.HexToAddress(addressStr)
		if address == utils.ZeroAddress {
			return fmt.Errorf(
				"invalid allowed origin sender address in source blockchain configuration: %s",
				addressStr,
			)
		}
		allowedOriginSenderAddresses[i] = address
	}
	s.allowedOriginSenderAddresses = allowedOriginSenderAddresses

	return nil
}

func (s *SourceBlockchain) GetSubnetID() ids.ID {
	return s.subnetID
}

func (s *SourceBlockchain) GetBlockchainID() ids.ID {
	return s.blockchainID
}

func (s *SourceBlockchain) GetAllowedOriginSenderAddresses() []common.Address {
	return s.allowedOriginSenderAddresses
}

func (s *SourceBlockchain) Protocols() []Protocol {
	return s.protocols
}

// IsZKOnly reports whether every message protocol on the source is ZK. ZK messages are attested
// by a zero-knowledge consensus proof, not Warp signatures, so such a source (e.g. Ethereum) has
// no Avalanche subnet whose validators must be tracked or reachable. A source with any other
// protocol still needs them.
func (s *SourceBlockchain) IsZKOnly() bool {
	if len(s.protocols) == 0 {
		return false
	}
	for _, p := range s.protocols {
		if p.Type != ZK {
			return false
		}
	}
	return true
}

// Specifies a supported destination blockchain and addresses for a source blockchain.
type SupportedDestination struct {
	BlockchainID string   `mapstructure:"blockchain-id" json:"blockchain-id"`
	Addresses    []string `mapstructure:"addresses" json:"addresses"`

	// convenience fields to access parsed data after initialization
	blockchainID ids.ID
	addresses    []common.Address
}

func (s *SupportedDestination) GetBlockchainID() ids.ID {
	return s.blockchainID
}

func (s *SupportedDestination) GetAddresses() []common.Address {
	return s.addresses
}

// The generic configuration for a message protocol.
type MessageProtocolConfig struct {
	MessageFormat string                 `mapstructure:"message-format" json:"message-format"`
	Settings      map[string]interface{} `mapstructure:"settings" json:"settings"`
}
