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
	avalancheWarp "github.com/ava-labs/avalanchego/vms/platformvm/warp"
	"github.com/ava-labs/icm-services/icm-contracts/tests/network"
	testinfo "github.com/ava-labs/icm-services/icm-contracts/tests/test-info"
	"github.com/ava-labs/icm-services/icm-contracts/tests/utils"
	"github.com/ava-labs/icm-services/signature-aggregator/api"
	. "github.com/onsi/gomega"
	"go.uber.org/zap"
)

// Tests basic functionality of the Signature Aggregator API
// Setup step:
// - Sets up a primary network and a subnet.
// - Builds and runs a signature aggregator executable.
// Test Case 1:
// - Sends a teleporter message from the primary network to the subnet.
// - Reads the warp message unsigned bytes from the log
// - Sends the unsigned message to the signature aggregator API
// - Confirms that the signed message is returned and matches the originally sent message
func SignatureAggregatorAPI(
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
	// Track l1B so the aggregator connects to its validators on startup and its readiness health
	// check requires a quorum of l1B stake to be connected. Without this, the health check only
	// covers the primary network, and the B -> A request below races the aggregator's first
	// connections to l1B's validators: a single request round against freshly connected nodes
	// can come up short of quorum and fail the request.
	signatureAggregatorConfig.TrackedSubnetIDs = []string{l1BInfo.SubnetID.String()}

	signatureAggregatorConfigPath := utils.WriteSignatureAggregatorConfig(
		log,
		signatureAggregatorConfig,
		utils.DefaultSignatureAggregatorCfgFname,
	)
	log.Info("Starting the signature aggregator",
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
	// Begin Test Case 1

	log.Info("Sending teleporter message from A -> B")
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

	reqBody := api.AggregateSignatureRequest{
		Message: "0x" + hex.EncodeToString(warpMessage.Bytes()),
	}

	client := http.Client{
		Timeout: 20 * time.Second,
	}

	requestURL := fmt.Sprintf("http://localhost:%d%s", signatureAggregatorConfig.APIPort, api.APIPath)

	var sendRequestToAPI = func() {
		signedMessage := parseAggregateSignatureResponse(utils.PostJSON(&client, requestURL, reqBody))
		Expect(signedMessage.ID()).Should(Equal(warpMessage.ID()))
	}

	sendRequestToAPI()

	// Try in the other direction
	log.Info("Sending teleporter message from B -> A")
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

	reqBody = api.AggregateSignatureRequest{
		Message: "0x" + hex.EncodeToString(warpMessage.Bytes()),
	}
	sendRequestToAPI()
}

// parseAggregateSignatureResponse checks that the signature aggregator answered [res] with a
// signed Warp message, and returns that message.
func parseAggregateSignatureResponse(res *http.Response) *avalancheWarp.Message {
	response := utils.DecodeJSONResponse[api.AggregateSignatureResponse](res)
	Expect(res.Header.Get("Content-Type")).Should(Equal("application/json"))

	decodedMessage, err := hex.DecodeString(response.SignedMessage)
	Expect(err).Should(BeNil())
	signedMessage, err := avalancheWarp.ParseMessage(decodedMessage)
	Expect(err).Should(BeNil())
	return signedMessage
}
