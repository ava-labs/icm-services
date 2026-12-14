// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package peers

import (
	"crypto/tls"
	"time"

	"github.com/ava-labs/icm-services/config"
)

// Config defines a common interface necessary for standing up an AppRequestNetwork.
type Config interface {
	GetInfoAPI() *config.APIConfig
	GetPChainAPI() *config.APIConfig
	GetAllowPrivateIPs() bool
	GetTLSCert() *tls.Certificate
	GetMaxPChainLookback() int64
	GetValidatorRefreshPeriod() time.Duration
}
