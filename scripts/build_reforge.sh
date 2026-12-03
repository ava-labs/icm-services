#!/usr/bin/env bash
# Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
# See the file LICENSE for licensing terms.

set -e

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO_ROOT=$(cd "$SCRIPT_DIR/.." && pwd)
ICM_MACROS_DIR="$REPO_ROOT/tools/icm-macros"
INSTALL_DIR="$HOME/.local/bin"

# rustup picks the toolchain from the working directory, not from --manifest-path, so build
# from inside the crate for the pin in its rust-toolchain.toml to apply.
(cd "$ICM_MACROS_DIR" && cargo build --release --locked)

mkdir -p "$INSTALL_DIR"
cp "$ICM_MACROS_DIR/target/release/icm-macros" "$INSTALL_DIR/reforge"
chmod +x "$INSTALL_DIR/reforge"

export PATH="$INSTALL_DIR:$PATH"