#!/usr/bin/env bash
# Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
# See the file LICENSE for licensing terms.

set -o errexit
set -o nounset
set -o pipefail

BASE_PATH=$(
    cd "$(dirname "${BASH_SOURCE[0]}")"
    cd .. && pwd
)

# Load the versions and constants
source "$BASE_PATH"/scripts/versions.sh
source "$BASE_PATH"/scripts/constants.sh
source "$BASE_PATH"/scripts/build_go_binary.sh

build_go_binary "$RELAYER_PATH" icm-relayer "ICM Relayer" "$relayer_path" "$@"
