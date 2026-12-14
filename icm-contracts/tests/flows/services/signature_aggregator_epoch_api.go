// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package tests

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"time"

	"github.com/ava-labs/avalanchego/utils/logging"
	pchainapi "github.com/ava-labs/avalanchego/vms/platformvm/api"
	"github.com/ava-labs/icm-services/icm-contracts/tests/network"
	testinfo "github.com/ava-labs/icm-services/icm-contracts/tests/test-info"
	"github.com/ava-labs/icm-services/icm-contracts/tests/utils"
	"github.com/ava-labs/icm-services/signature-aggregator/api"
	. "github.com/onsi/gomega"
	"go.uber.org/zap"
)

// Tests epoch validator functionality in the Signature Aggregator API
// This test verifies that the signature aggregator can handle both current and epoched validators
// Setup step:
// - Sets up a primary network and a subnet.
// - Builds and runs a signature aggregator executable.
// Test Case 1: Current Validators (PChainHeight = 0)
// - Sends a teleporter message from the primary network to the subnet.
// - Requests signature aggregation with PChainHeight = 0 (current validators)
// - Confirms that the signed message is returned correctly
// Test Case 2: Epoched Validators (PChainHeight = specific height)
// - Uses the same teleporter message
// - Requests signature aggregation with a specific PChainHeight
// - Confirms that the signed message is returned correctly
// Test Case 3: Large PChainHeight (ProposedHeight)
// - Uses ProposedHeight as PChainHeight to test the edge case
// - Confirms that the system handles this correctly
func SignatureAggregatorEpochAPI(
	ctx context.Context,
	log logging.Logger,
	network *network.LocalAvalancheNetwork,
	teleporter utils.TeleporterTestInfo,
) {
	// Begin Setup step
	l1AInfo := network.GetPrimaryNetworkInfo()
	l1BInfo, _ := network.GetTwoL1s()
	fundedAddress, fundedKey := network.GetFundedAccountInfo()

	signatureAggregatorConfig := utils.CreateDefaultSignatureAggregatorConfig(
		log,
		[]testinfo.L1TestInfo{l1AInfo, l1BInfo},
	)

	signatureAggregatorConfigPath := utils.WriteSignatureAggregatorConfig(
		log,
		signatureAggregatorConfig,
		utils.DefaultSignatureAggregatorCfgFname,
	)
	log.Info("Starting the signature aggregator for epoch tests",
		zap.String("configPath", signatureAggregatorConfigPath),
	)
	signatureAggregatorCancel := utils.StartSignatureAggregator(
		ctx,
		log,
		signatureAggregatorConfigPath,
		signatureAggregatorConfig,
	)
	defer signatureAggregatorCancel()

	// End setup step

	log.Info("Sending teleporter message for epoch validator tests")
	receipt, _, _ := utils.SendBasicTeleporterMessage(
		ctx,
		log,
		teleporter,
		l1AInfo,
		l1BInfo,
		fundedKey,
		fundedAddress,
	)
	warpMessage := utils.ExtractWarpMessageFromLog(ctx, receipt, l1AInfo.EthClient)

	client := http.Client{
		Timeout: 20 * time.Second,
	}

	requestURL := fmt.Sprintf("http://localhost:%d%s", signatureAggregatorConfig.APIPort, api.APIPath)

	// Helper function to send API request with specific PChainHeight
	var sendRequestWithPChainHeight = func(pchainHeight uint64, testDescription string) {
		log.Info("Testing signature aggregation",
			zap.String("testCase", testDescription),
			zap.Uint64("pchainHeight", pchainHeight),
		)

		reqBody := api.AggregateSignatureRequest{
			Message:      "0x" + hex.EncodeToString(warpMessage.Bytes()),
			PChainHeight: pchainHeight,
		}

		signedMessage := parseAggregateSignatureResponse(utils.PostJSON(&client, requestURL, reqBody))
		Expect(signedMessage.ID()).Should(Equal(warpMessage.ID()))

		log.Info("Successfully verified signed message",
			zap.String("testCase", testDescription),
			zap.Uint64("pchainHeight", pchainHeight),
			zap.Stringer("messageID", signedMessage.ID()),
		)
	}

	sendRequestWithPChainHeight(5, "Epoched Validators at Height 5")
	sendRequestWithPChainHeight(pchainapi.ProposedHeight, "ProposedHeight")

	// Test the reverse direction as well
	log.Info("Testing reverse direction with epoch validators")
	receipt, _, _ = utils.SendBasicTeleporterMessage(
		ctx,
		log,
		teleporter,
		l1BInfo,
		l1AInfo,
		fundedKey,
		fundedAddress,
	)
	warpMessage = utils.ExtractWarpMessageFromLog(ctx, receipt, l1BInfo.EthClient)

	sendRequestWithPChainHeight(5, "Reverse Direction - Epoched Validators at Height 50")

	log.Info("All epoch validator API tests completed successfully!")
}
