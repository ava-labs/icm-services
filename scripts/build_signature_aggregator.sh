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

source "$BASE_PATH"/scripts/constants.sh
source "$BASE_PATH"/scripts/versions.sh
source "$BASE_PATH"/scripts/build_go_binary.sh

build_go_binary "$SIGNATURE_AGGREGATOR_PATH" signature-aggregator "Signature Aggregator" \
    "$signature_aggregator_path" "$@"
