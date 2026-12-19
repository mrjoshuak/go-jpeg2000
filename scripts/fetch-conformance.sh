#!/usr/bin/env bash
#
# Fetch the ISO/IEC 15444-4 conformance codestreams and their reference images.
#
#   scripts/fetch-conformance.sh [destination]
#
# They live in the OpenJPEG project's test data repository and are not copied
# into this one: their COPYRIGHT file grants use for testing conformance to the
# standard and asks that the notice travel with every copy, which a fetch of
# the original keeps true without anyone having to remember it. Only the two
# conformance directories are fetched, about 150 MB of the repository's 420.
#
# The commit is pinned, so the files the known-failure list in
# conformance_iso_test.go was measured against are the files every run sees.
# The destination defaults to reference/openjpeg-data, which is where the test
# and scripts/validate.sh look and which .gitignore excludes.

set -euo pipefail

COMMIT=39524bd3a601d90ed8e0177559400d23945f96a9
URL=https://github.com/uclouvain/openjpeg-data.git

REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
DEST=${1:-$REPO/reference/openjpeg-data}

if [ -d "$DEST/.git" ] && [ "$(git -C "$DEST" rev-parse HEAD 2>/dev/null)" = "$COMMIT" ] &&
	[ -f "$DEST/input/conformance/p0_01.j2k" ] && [ -f "$DEST/baseline/conformance/c1p0_01_0.pgx" ]; then
	echo "conformance data already at $COMMIT in $DEST"
	exit 0
fi
if [ -e "$DEST" ]; then
	echo "$DEST exists and is not the pinned conformance data; move it aside and run this again" >&2
	exit 1
fi

mkdir -p "$(dirname "$DEST")"
git clone --quiet --filter=blob:none --no-checkout "$URL" "$DEST"
git -C "$DEST" sparse-checkout set input/conformance baseline/conformance
git -C "$DEST" checkout --quiet "$COMMIT"
echo "conformance data at $COMMIT in $DEST"
