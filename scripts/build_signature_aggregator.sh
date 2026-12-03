#!/usr/bin/env bash
# Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
# See the file LICENSE for licensing terms.

set -o errexit
set -o nounset
set -o pipefail

BASE_PATH=$(
    cd "$(dirname "${BASH_SOURCE[0]}")"
    cd .. && pwd
)

source "$BASE_PATH"/scripts/build_go_binary.sh

build_go_binary signature-aggregator signature-aggregator "Signature Aggregator" "$@"
