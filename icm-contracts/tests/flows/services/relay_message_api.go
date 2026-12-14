// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package tests

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/ava-labs/icm-services/icm-contracts/tests/network"
	testinfo "github.com/ava-labs/icm-services/icm-contracts/tests/test-info"
	"github.com/ava-labs/icm-services/icm-contracts/tests/utils"
	"github.com/ava-labs/icm-services/relayer/api"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/crypto"
	. "github.com/onsi/gomega"
)

func RelayMessageAPI(
	ctx context.Context,
	log logging.Logger,
	network *network.LocalAvalancheNetwork,
	teleporter utils.TeleporterTestInfo,
) {
	l1AInfo := network.GetPrimaryNetworkInfo()
	l1BInfo, _ := network.GetTwoL1s()
	fundedAddress, fundedKey := network.GetFundedAccountInfo()
	err := utils.ClearRelayerStorage()
	Expect(err).Should(BeNil())

	log.Info("Funding relayer address on all subnets")
	relayerKey, err := crypto.GenerateKey()
	Expect(err).Should(BeNil())
	utils.FundRelayers(ctx, []testinfo.L1TestInfo{l1AInfo, l1BInfo}, fundedKey, relayerKey)

	log.Info("Sending teleporter message")
	receipt, _, teleporterMessageID := utils.SendBasicTeleporterMessage(
		ctx,
		log,
		teleporter,
		l1AInfo,
		l1BInfo,
		fundedKey,
		fundedAddress,
	)
	warpMessage := utils.ExtractWarpMessageFromLog(ctx, receipt, l1AInfo.EthClient)

	// Set up relayer config
	relayerConfig := utils.CreateDefaultRelayerConfig(
		log,
		teleporter,
		[]testinfo.L1TestInfo{l1AInfo, l1BInfo},
		[]testinfo.L1TestInfo{l1AInfo, l1BInfo},
		fundedAddress,
		relayerKey,
	)
	// Don't process missed blocks, so we can manually relay
	relayerConfig.ProcessMissedBlocks = false

	relayerConfigPath := utils.WriteRelayerConfig(
		log,
		relayerConfig,
		utils.DefaultRelayerCfgFname,
	)

	log.Info("Starting the relayer")
	relayerCleanup := utils.StartRelayer(ctx, log, relayerConfigPath, relayerConfig)
	defer relayerCleanup()

	reqBody := api.RelayMessageRequest{
		BlockchainID: l1AInfo.BlockchainID.String(),
		MessageID:    warpMessage.ID().String(),
		BlockNum:     receipt.BlockNumber.Uint64(),
	}

	client := http.Client{
		Timeout: 30 * time.Second,
	}

	requestURL := fmt.Sprintf("http://localhost:%d%s", relayerConfig.APIPort, api.RelayAPIPath)

	// Send request to API
	{
		response := utils.DecodeJSONResponse[api.RelayMessageResponse](
			utils.PostJSON(&client, requestURL, reqBody),
		)

		receipt, err := l1BInfo.EthClient.TransactionReceipt(ctx, common.HexToHash(response.TransactionHash))
		Expect(err).Should(BeNil())

		receiveEvent, err := utils.GetEventFromLogs(
			receipt.Logs,
			teleporter.TeleporterMessenger(&l1BInfo).ParseReceiveCrossChainMessage,
		)
		Expect(err).Should(BeNil())
		Expect(ids.ID(receiveEvent.MessageID)).Should(Equal(teleporterMessageID))
	}

	// Send the same request to ensure the correct response.
	{
		response := utils.DecodeJSONResponse[api.RelayMessageResponse](
			utils.PostJSON(&client, requestURL, reqBody),
		)
		Expect(response.TransactionHash).Should(Equal(
			"0x0000000000000000000000000000000000000000000000000000000000000000",
		))
	}

	// Cancel the command and stop the relayer
	relayerCleanup()
}
