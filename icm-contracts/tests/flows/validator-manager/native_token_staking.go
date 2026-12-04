package staking

import (
	"context"
	"math/big"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/units"
	nativetokenstakingmanager "github.com/ava-labs/icm-services/abi-bindings/go/validator-manager/NativeTokenStakingManager"
	istakingmanager "github.com/ava-labs/icm-services/abi-bindings/go/validator-manager/interfaces/IStakingManager"
	localnetwork "github.com/ava-labs/icm-services/icm-contracts/tests/network"
	"github.com/ava-labs/icm-services/icm-contracts/tests/utils"
	"github.com/ava-labs/icm-services/log"
	"github.com/ava-labs/libevm/accounts/abi/bind"
	. "github.com/onsi/gomega"
)

/*
 * Registers a native token staking validator on a L1. The steps are as follows:
 * - Deploy the NativeTokenStakingManager
 * - Initiate validator registration
 * - Deliver the Warp message to the P-Chain (not implemented)
 * - Aggregate P-Chain signatures on the response Warp message
 * - Deliver the Warp message to the L1
 * - Verify that the validator is registered in the staking contract
 *
 * Delists the validator from the L1. The steps are as follows:
 * - Initiate validator delisting
 * - Deliver the Warp message to the P-Chain (not implemented)
 * - Aggregate P-Chain signatures on the response Warp message
 * - Deliver the Warp message to the L1
 * - Verify that the validator is delisted from the staking contract
 */
func NativeTokenStakingManager(ctx context.Context, network *localnetwork.LocalAvalancheNetwork) {
	// Get the L1s info
	cChainInfo := network.GetPrimaryNetworkInfo()
	l1AInfo, _ := network.GetTwoL1s()
	_, fundedKey := network.GetFundedAccountInfo()
	pChainInfo := utils.GetPChainInfo(cChainInfo)

	balance := 100 * units.Avax
	nodes, initialValidationIDs := network.ConvertSubnet(
		ctx,
		l1AInfo,
		utils.NativeTokenStakingManager,
		[]uint64{units.Schmeckle, 1000 * units.Schmeckle}, // Choose weights to avoid validator churn limits
		[]uint64{balance, balance},
		fundedKey,
		false,
	)
	validatorManagerProxy, stakingManagerProxy := network.GetValidatorManager(l1AInfo.SubnetID)
	nativeStakingManager, err := nativetokenstakingmanager.NewNativeTokenStakingManager(
		stakingManagerProxy.Address,
		l1AInfo.EthClient,
	)
	Expect(err).Should(BeNil())
	utils.AddNativeMinterAdmin(ctx, l1AInfo, fundedKey, stakingManagerProxy.Address)

	signatureAggregator := utils.NewSignatureAggregator(
		cChainInfo.NodeURIs[0],
		[]ids.ID{
			l1AInfo.SubnetID,
		},
	)
	defer signatureAggregator.Shutdown()

	//
	// Delist one initial validator
	//
	posStakingManager, err := istakingmanager.NewIStakingManager(stakingManagerProxy.Address, l1AInfo.EthClient)
	Expect(err).Should(BeNil())
	utils.InitiateAndCompleteEndInitialPoSValidation(
		ctx,
		signatureAggregator,
		fundedKey,
		l1AInfo,
		pChainInfo,
		posStakingManager,
		stakingManagerProxy.Address,
		validatorManagerProxy.Address,
		initialValidationIDs[0],
		0,
		nodes[0].Weight,
		network.GetPChainWallet(),
		network.GetNetworkID(),
	)

	//
	// Register the validator as PoS
	//
	registrationInitiatedEvent := utils.InitiateAndCompleteNativeValidatorRegistration(
		ctx,
		signatureAggregator,
		fundedKey,
		l1AInfo,
		pChainInfo,
		nativeStakingManager,
		stakingManagerProxy.Address,
		validatorManagerProxy.Address,
		nodes[0],
		network.GetPChainWallet(),
		network.GetNetworkID(),
	)
	validationID := ids.ID(registrationInitiatedEvent.ValidationID)

	//
	// Register a delegator
	//
	var delegationID ids.ID
	{
		log.Info("Registering delegator")
		delegatorStake, err := nativeStakingManager.WeightToValue(
			&bind.CallOpts{},
			nodes[0].Weight,
		)
		Expect(err).Should(BeNil())
		delegatorStake.Div(delegatorStake, big.NewInt(10))
		delegatorWeight, err := nativeStakingManager.ValueToWeight(
			&bind.CallOpts{},
			delegatorStake,
		)
		Expect(err).Should(BeNil())

		receipt := utils.InitiateNativeDelegatorRegistration(
			ctx,
			fundedKey,
			l1AInfo,
			validationID,
			delegatorStake,
			nativeStakingManager,
		)
		delegationID = utils.CompleteDelegatorRegistrationOnPChain(
			ctx,
			signatureAggregator,
			fundedKey,
			l1AInfo,
			pChainInfo,
			stakingManagerProxy.Address,
			validationID,
			receipt,
			1,
			nodes[0].Weight+delegatorWeight,
			network.GetPChainWallet(),
			network.GetNetworkID(),
		)
	}
	//
	// Delist the delegator
	//
	{
		log.Info("Delisting delegator")
		utils.InitiateAndCompleteDelegatorRemoval(
			ctx,
			signatureAggregator,
			fundedKey,
			l1AInfo,
			pChainInfo,
			stakingManagerProxy.Address,
			validationID,
			delegationID,
			2,
			nodes[0].Weight,
			network.GetPChainWallet(),
			network.GetNetworkID(),
		)
	}

	//
	// Delist the validator
	//
	utils.InitiateAndCompleteEndPoSValidation(
		ctx,
		signatureAggregator,
		fundedKey,
		l1AInfo,
		pChainInfo,
		posStakingManager,
		stakingManagerProxy.Address,
		validatorManagerProxy.Address,
		validationID,
		registrationInitiatedEvent.RegistrationExpiry,
		nodes[0],
		1,
		true,
		nodes,
		network.GetPChainWallet(),
		network.GetNetworkID(),
	)
}
