#!/usr/bin/env bash
#
# Hold every package at or above a statement-coverage floor.
#
#   scripts/coverage.sh [floor]
#
# The floor is 90 unless given. Each package is measured on its own tests, which
# is what `go test -cover ./...` reports, so a package cannot borrow coverage
# from the tests of the package that calls it. The commands under cmd/ ship to
# users and are held like the library. The scripts under scripts/ are commands
# with no tests and are left out.
#
# This is a floor and nothing more. In December 2026 the root package stood at
# 88% while seven of eight deliberately planted defects passed its tests, every
# one on a line the tests executed; a covered line is one that ran, not one
# whose result anything checked. The README had also claimed 91 to 100% for
# every package while one of them was at 74%, because nothing measured it. This
# script is the measurement. What says whether the tests can fail is
# scripts/mutation/run.py and the conformance gate.

set -uo pipefail

FLOOR=${1:-90}
REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$REPO" || exit 2

# Nothing here runs without a fuse. Every go build, test binary, helper and
# oracle this script starts is one tree of processes, and the tree is held to
# a ceiling on what it holds and on how long it runs: scripts/fused, which
# says what it watches and why that is not the resident size. It sets FUSED,
# to its two ceilings, for what it runs, so a fuse that is around this script
# already is not doubled.
if ! [[ "${FUSED:-}" =~ ^[0-9]+:[0-9]+$ ]]; then
	exec python3 "$REPO/scripts/fused" --for coverage -- bash "$REPO/scripts/coverage.sh" "$@"
fi

out=$(go test -count=1 -cover . ./internal/... ./cmd/... 2>&1)
status=$?
if [ $status -ne 0 ]; then
	echo "$out" | grep -E '^(---|FAIL|ok)' | head -20
	echo "coverage: the tests do not pass, so there is nothing to measure"
	exit 1
fi

bad=0
printf '%-28s %s\n' "package" "coverage"
while read -r pkg pct; do
	name=${pkg#github.com/mrjoshuak/go-jpeg2000}
	name=${name#/}
	[ -z "$name" ] && name="(root)"
	mark=""
	if awk -v p="$pct" -v f="$FLOOR" 'BEGIN { exit !(p + 0 < f + 0) }'; then
		mark="  below the floor of $FLOOR%"
		bad=1
	fi
	printf '%-28s %s%%%s\n' "$name" "$pct" "$mark"
done < <(echo "$out" | awk '$1 == "ok" { for (i = 1; i <= NF; i++) if ($i == "coverage:") { sub("%", "", $(i + 1)); print $2, $(i + 1) } }')

if [ $bad -ne 0 ]; then
	echo "coverage: at least one package is below $FLOOR%"
	exit 1
fi
echo "coverage: every package is at or above $FLOOR%"
