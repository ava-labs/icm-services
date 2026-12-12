#!/usr/bin/env bash
# Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
# See the file LICENSE for licensing terms.

# Profiles the gas of the fuzz tests the macros generate (*.fuzz.t.sol) and writes one snapshot
# per foundry profile to gas-snapshots/<profile>.snap. The snapshots are committed, so a change
# in gas, such as a regression in the code the macros generate, shows up in review.
#
#   ./scripts/gas_snapshot.sh          Rewrite the snapshots.
#   ./scripts/gas_snapshot.sh --check  Compare with the committed snapshots, exiting 1 if any differ.
#
# The fuzz seed is pinned, so a fuzz test makes the same runs every time, and the same input
# gives the same gas. Ordinary `reforge test` runs are not pinned and keep exploring.

set -o errexit
set -o nounset
set -o pipefail

# Changing this changes the gas of every fuzz test, so the snapshots must be rewritten with it.
FUZZ_SEED=1

# Without this the fuzzer draws some of its inputs from the values `setUp` touched, and the
# generated tests' `setUp` touches different values when it builds its seeds than when it loads
# them from fuzz-cache/. The same seed would then give different gas on a cold and a warm cache.
export FOUNDRY_FUZZ_DICTIONARY_WEIGHT=0

# The files the macros generate their fuzz tests into.
GENERATED_TESTS='**/*.fuzz.t.sol'

CHECK=
HELP=
while [ $# -gt 0 ]; do
    case "$1" in
        --check) CHECK=true ;;
        -h | --help) HELP=true ;;
        *)
            echo "Unknown option: $1" >&2
            exit 1
            ;;
    esac
    shift
done

if [ "$HELP" = true ]; then
    echo "Usage: ./scripts/gas_snapshot.sh [OPTIONS]"
    echo "Profile the gas of the generated fuzz tests."
    echo ""
    echo "Options:"
    echo "  --check                           Compare with gas-snapshots/ instead of rewriting it"
    echo "  -h, --help                        Print this help message"
    exit 0
fi

REPO_PATH=$(
    cd "$(dirname "${BASH_SOURCE[0]}")"
    cd .. && pwd
)

if ! command -v reforge &>/dev/null; then
    echo "reforge not found. Run $REPO_PATH/scripts/build_reforge.sh to install." >&2
    exit 1
fi

SNAPSHOT_DIR="$REPO_PATH/gas-snapshots"
mkdir -p "$SNAPSHOT_DIR"
cd "$REPO_PATH"

# The profiles that have generated tests. The default profile has none.
# A check writes the snapshots to a temporary directory and diffs it with the committed one.
# `reforge snapshot --check` is not used, because it ignores an entry for a test that no longer
# exists, and the diff also catches a stale snapshot file.
OUT_DIR="$SNAPSHOT_DIR"
if [ "$CHECK" = true ]; then
    OUT_DIR=$(mktemp -d)
    trap 'rm -rf "$OUT_DIR"' EXIT
fi

for profile in common ethereum; do
    echo "Profiling gas: $profile"
    FOUNDRY_PROFILE="$profile" reforge snapshot --match-path "$GENERATED_TESTS" \
        --fuzz-seed "$FUZZ_SEED" --snap "$OUT_DIR/$profile.snap"
done

if [ "$CHECK" = true ] && ! diff -ru "$SNAPSHOT_DIR" "$OUT_DIR"; then
    echo "The gas snapshots are out of date. If that is intended, run ./scripts/gas_snapshot.sh and commit gas-snapshots/." >&2
    exit 1
fi
