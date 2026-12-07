#!/usr/bin/env bash
# Copyright (C) 2023, Ava Labs, Inc. All rights reserved.
# See the file LICENSE for licensing terms.

# Compares the gas snapshots with an earlier copy of them, such as the ones on the base branch,
# and exits 1 if the mean gas (μ) of any test went up. A test that is new, or has no earlier
# snapshot to compare with, passes. The snapshots are exact, since the fuzz seed is pinned, so
# there is no tolerance.
#
# Tests are matched by their Suite:test key, which comes from module and type names, so a
# rename shows up as one test removed and one added. A snapshot that both removes and adds tests
# also exits 1, since the renamed test could have gone up unseen. Removed tests are always
# listed. Adding the allow-gas-regression label to the PR accepts it.
#
#   ./scripts/compare_gas_snapshots.sh <base-dir> [<head-dir>]
#
# <head-dir> defaults to gas-snapshots/ in the repo.

set -o errexit
set -o nounset
set -o pipefail

if [ $# -lt 1 ] || [ $# -gt 2 ] || [ "$1" = "-h" ] || [ "$1" = "--help" ]; then
    echo "Usage: ./scripts/compare_gas_snapshots.sh <base-dir> [<head-dir>]"
    echo "Fail if the gas of any test in <head-dir> is higher than in <base-dir>."
    exit 1
fi

REPO_PATH=$(
    cd "$(dirname "${BASH_SOURCE[0]}")"
    cd .. && pwd
)
BASE_DIR="$1"
HEAD_DIR="${2:-$REPO_PATH/gas-snapshots}"

failed=
for head_snap in "$HEAD_DIR"/*.snap; do
    name=$(basename "$head_snap")
    base_snap="$BASE_DIR/$name"
    if [ ! -f "$base_snap" ]; then
        echo "$name: no earlier snapshot, nothing to compare with"
        continue
    fi
    echo "$name:"
    # A line is `Suite:test (runs: N, μ: MEAN, ~: MEDIAN)`. The first file read is the earlier
    # snapshot, the second the current one.
    if ! awk '
        function key(line) { sub(/ \(runs:.*/, "", line); return line }
        function mean(line) { sub(/.*μ: /, "", line); sub(/,.*/, "", line); return line + 0 }
        NF == 0 { next }
        FNR == NR { before[key($0)] = mean($0); next }
        {
            k = key($0); now = mean($0)
            seen[k] = 1
            if (!(k in before)) {
                printf "  new        %s: %d\n", k, now
                added++
            } else if (now > before[k]) {
                printf "  REGRESSED  %s: %d -> %d (+%d)\n", k, before[k], now, now - before[k]
                bad = 1
            } else if (now < before[k]) {
                printf "  improved   %s: %d -> %d (%d)\n", k, before[k], now, now - before[k]
            } else {
                printf "  unchanged  %s: %d\n", k, now
            }
        }
        END {
            # A test that disappeared has no gas to compare. Alone that is a deletion, but a
            # removal together with an addition looks like a rename, which would dodge the
            # comparison above: the new key is "new" and the old key is never looked at.
            for (k in before) {
                if (!(k in seen)) {
                    printf "  removed    %s: %d\n", k, before[k]
                    gone++
                }
            }
            if (gone > 0 && added > 0) {
                printf "  %d test(s) removed and %d added: a rename escapes the gas comparison\n", gone, added
                bad = 1
            }
            exit bad
        }
    ' "$base_snap" "$head_snap"; then
        failed=true
    fi
done

if [ "$failed" = true ]; then
    echo "Gas went up for at least one generated test." >&2
    exit 1
fi