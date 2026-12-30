package utils

import (
	"context"
	"crypto/ecdsa"

	proxyadmin "github.com/ava-labs/icm-services/abi-bindings/go/ProxyAdmin"
	transparentupgradeableproxy "github.com/ava-labs/icm-services/abi-bindings/go/TransparentUpgradeableProxy"
	testinfo "github.com/ava-labs/icm-services/icm-contracts/tests/test-info"
	"github.com/ava-labs/libevm/common"
	"github.com/ava-labs/libevm/crypto"
	. "github.com/onsi/gomega"
)

func DeployTransparentUpgradeableProxy(
	ctx context.Context,
	l1 testinfo.L1TestInfo,
	senderKey *ecdsa.PrivateKey,
	implAddress common.Address,
) (common.Address, *proxyadmin.ProxyAdmin) {
	proxyAddress, tx, proxy, err := transparentupgradeableproxy.DeployTransparentUpgradeableProxy(
		NewTransactOpts(l1.EVMTestInfo, senderKey),
		l1.EthClient,
		implAddress,
		crypto.PubkeyToAddress(senderKey.PublicKey),
		[]byte{},
	)
	Expect(err).Should(BeNil())
	receipt := WaitForTransactionSuccess(ctx, l1.EthClient, tx.Hash())
	proxyAdminEvent := MustContainEvent(receipt, proxy.ParseAdminChanged)

	proxyAdmin, err := proxyadmin.NewProxyAdmin(proxyAdminEvent.NewAdmin, l1.EthClient)
	Expect(err).Should(BeNil())

	return proxyAddress, proxyAdmin
}
