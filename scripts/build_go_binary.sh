#!/usr/bin/env bash
# Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
# See the file LICENSE for licensing terms.

# Shared by build_relayer.sh and build_signature_aggregator.sh. Source this file, do not run it.

BASE_PATH=$(
    cd "$(dirname "${BASH_SOURCE[0]}")"
    cd .. && pwd
)

# versions.sh sets GO_VERSION. constants.sh exports the CGO flags that the build needs.
source "$BASE_PATH"/scripts/versions.sh
source "$BASE_PATH"/scripts/constants.sh

go_version() {
    go version | sed -nE -e 's/[^0-9.]+([0-9.]+).+/\1/p'
}

version_lt() {
    # Return true if $1 is a lower version than $2,
    local ver1=$1
    local ver2=$2
    # Reverse sort the versions, if the 1st item != ver1 then ver1 < ver2
    if [[ $(echo -e -n "$ver1\n$ver2\n" | sort -rV | head -n1) != "$ver1" ]]; then
        return 0
    else
        return 1
    fi
}

# Builds the Go binary whose main package is in the main/ directory of a service, which is run as
# a standalone process. The binary's version is the latest git tag that starts with its name.
#
# Usage: build_go_binary <service directory> <binary name> <display name> [binary path]
#
# The service directory is relative to the repository root. The optional last argument is where to
# write the binary, which defaults to build/<binary name> in the repository root. Pass the calling
# script's own arguments there, so that it is validated as zero or one argument.
build_go_binary() {
    local service_directory=$1
    local binary_name=$2
    local display_name=$3
    shift 3

    local go_version_minimum=$GO_VERSION
    if version_lt "$(go_version)" "$go_version_minimum"; then
        echo "$binary_name requires Go >= $go_version_minimum, Go $(go_version) found." >&2
        exit 1
    fi

    local binary_path
    if [[ $# -eq 1 ]]; then
        binary_path=$1
    elif [[ $# -eq 0 ]]; then
        binary_path=$BASE_PATH/build/$binary_name
    else
        echo "Invalid arguments to build $binary_name. Requires zero (default location) or one argument to specify binary location."
        exit 1
    fi

    cd "$BASE_PATH/$service_directory" || exit 1
    local last_git_tag
    last_git_tag=$(git describe --tags --match "$binary_name*" --abbrev=0 2>/dev/null) || last_git_tag="v0.0.0-dev"
    echo "Building $display_name Version: $last_git_tag at $binary_path"
    go build -ldflags "-X 'main.version=$last_git_tag'" -o "$binary_path" "main/"*.go
}
