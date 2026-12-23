#!/usr/bin/env bash
#
# What has to be true before a version is tagged. RELEASING.md says how the
# tags follow one another; this says whether the next one may be made.
#
#   scripts/release-check.sh [--quick] [vX.Y.Z-beta.N | vX.Y.Z-rc.N | vX.Y.Z]
#
# With no version, or a beta's, it runs what a commit on main has to pass,
# in order and all of them whatever fails:
#
#   1. the working tree is clean and HEAD is the commit origin/main holds,
#      whatever branch, or none, is checked out;
#   2. `go mod tidy` changes nothing;
#   3. the gate, STRICT: build, vet, the suite, the suite under -race, the
#      coverage floor, the unreachable-code and document checks, the public
#      API against the last release, both reference implementations in both
#      directions, and the ISO conformance codestreams;
#   4. the mutation harness;
#   5. no function is unreachable from the public API, none is left that
#      nothing in the library refers to, and no struct field is left that
#      nothing in it reads, except those held with a written reason
#      (scripts/deadcode.sh --release);
#   6. given a version, its tag does not exist, here or on origin.
#
# A candidate, vX.Y.Z-rc.N, is frozen and is what the release will be, so it
# also needs what the release says: CHANGELOG.md has a dated section for
# X.Y.Z and nothing under Unreleased, and the defect register passes with
# every record stamped (scripts/defects.py --stamped vX.Y.Z).
#
# A release, vX.Y.Z, is its newest candidate with nothing added, and that
# candidate passed all of the above on the same commit. So only two things
# are asked: HEAD is the commit of the newest vX.Y.Z-rc.N, and vX.Y.Z does
# not exist. scripts/defects.py holds the tags to the same rule afterwards.
#
# --quick runs everything but 3, 4 and 5, to see whether the long run is worth
# starting, and never says READY.
#
# It tags nothing and pushes nothing.

set -uo pipefail

QUICK=0
if [ "${1:-}" = --quick ]; then
	QUICK=1
	shift
fi
VERSION=${1:-}
REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$REPO" || exit 2

case "$VERSION" in
"") KIND=commit ;;
v*-beta.*) KIND=beta ;;
v*-rc.*) KIND=candidate ;;
*) KIND=release ;;
esac
if [ -n "$VERSION" ] && ! [[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-(beta|rc)\.[1-9][0-9]*)?$ ]]; then
	echo "release check: '$VERSION' is not vX.Y.Z-beta.N, vX.Y.Z-rc.N or vX.Y.Z"
	exit 2
fi
XYZ=${VERSION%%-*}

bad=0
ok() { printf '  ok   - %s\n' "$*"; }
no() {
	printf '  FAIL - %s\n' "$*"
	bad=1
}

echo "release check${VERSION:+ for $VERSION, a $KIND}"

# The tags are origin's: a tag made here and not pushed, or pushed from
# elsewhere and not fetched, would answer for the wrong repository.
if [ -n "$VERSION" ] && ! git fetch --quiet --tags origin 2>/dev/null; then
	no "could not fetch the tags from origin"
fi

if [ "$KIND" = release ]; then
	rc=$(git tag --list "$XYZ-rc.*" | sed -n 's/^.*-rc\.\([1-9][0-9]*\)$/\1/p' | sort -n | tail -1)
	if [ -z "$rc" ]; then
		no "there is no candidate $XYZ-rc.N: a release is a candidate promoted unchanged"
	elif [ "$(git rev-parse HEAD)" != "$(git rev-parse "refs/tags/$XYZ-rc.$rc^{commit}")" ]; then
		no "HEAD ($(git rev-parse --short HEAD)) is not the commit of $XYZ-rc.$rc, the newest candidate ($(git rev-parse --short "refs/tags/$XYZ-rc.$rc^{commit}"))"
	else
		ok "HEAD is the commit of $XYZ-rc.$rc, the newest candidate ($(git rev-parse --short HEAD))"
	fi
fi

if [ "$KIND" != release ]; then
	# 1. The tree. What is asked is the commit, not the branch's name: a
	# detached checkout of exactly origin/main is what CI and a clean clone
	# have, and it is as good as main.
	if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
		no "the working tree has uncommitted changes"
	else
		ok "the working tree is clean"
	fi
	if ! git fetch --quiet origin main 2>/dev/null; then
		no "could not fetch origin/main to compare"
	elif [ "$(git rev-parse HEAD)" != "$(git rev-parse FETCH_HEAD)" ]; then
		no "HEAD ($(git rev-parse --short HEAD)) is not the commit origin/main holds ($(git rev-parse --short FETCH_HEAD))"
	else
		ok "HEAD is the commit origin/main holds ($(git rev-parse --short HEAD))"
	fi

	# 2. The module file.
	if out=$(python3 scripts/fused --memory 2G --time 10m -- go mod tidy -diff 2>&1) && [ -z "$out" ]; then
		ok "go mod tidy changes nothing"
	else
		no "go mod tidy would change go.mod or go.sum"
	fi
fi

if [ "$KIND" = candidate ]; then
	# The changelog and the register are in the candidate's commit, since
	# the release is that commit.
	if grep -qE "^## \[${XYZ#v}\] - [0-9]{4}-[0-9]{2}-[0-9]{2}$" CHANGELOG.md; then
		ok "CHANGELOG.md has a dated section for ${XYZ#v}"
	else
		no "CHANGELOG.md has no '## [${XYZ#v}] - YYYY-MM-DD' section"
	fi
	if awk '/^## \[Unreleased\]/ {on = 1; next} /^## \[/ {on = 0} on && /[^[:space:]]/ {found = 1} END {exit !found}' CHANGELOG.md; then
		no "CHANGELOG.md still has entries under [Unreleased]; they belong under ${XYZ#v}"
	else
		ok "nothing is left under [Unreleased]"
	fi
	if out=$(STRICT=1 python3 scripts/fused --memory 2G --time 10m -- python3 scripts/defects.py --stamped "$XYZ" 2>&1); then
		ok "the defect register: $(printf '%s\n' "$out" | tail -1 | sed 's/^defects: //')"
	else
		no "the defect register is not stamped for $XYZ, or does not hold together"
		printf '%s\n' "$out" | grep -E '^FAIL' | head -10 | sed 's/^/      /'
	fi
fi

if [ -n "$VERSION" ]; then
	if git rev-parse -q --verify "refs/tags/$VERSION" >/dev/null; then
		no "the tag $VERSION already exists"
	else
		ok "the tag $VERSION is free"
	fi
fi

if [ "$KIND" != release ] && [ "$QUICK" = 0 ]; then
	# 3. The gate.
	if out=$(STRICT=1 bash scripts/validate.sh 2>&1); then
		ok "the gate: $(printf '%s\n' "$out" | grep -E '^checks run' | tail -1)"
	else
		no "the gate: $(printf '%s\n' "$out" | grep -E '^checks run' | tail -1)"
		printf '%s\n' "$out" | grep -E '^  FAIL' | head -20 | sed 's/^/      /'
	fi

	# 4. The mutation harness.
	if out=$(python3 scripts/mutation/run.py 2>&1); then
		ok "the mutation harness: $(printf '%s\n' "$out" | grep -E 'test runs' | tail -1)"
	else
		no "the mutation harness does not meet its expectations"
		printf '%s\n' "$out" | tail -8 | sed 's/^/      /'
	fi

	# 5. Nothing on its way out.
	if out=$(python3 scripts/fused --memory 4G --time 20m -- bash scripts/deadcode.sh --release 2>&1); then
		ok "$(printf '%s\n' "$out" | grep -E '^deadcode:' | tail -1)"
	else
		no "unreachable code: $(printf '%s\n' "$out" | grep -E '^deadcode:' | head -1 | sed 's/^deadcode: //')"
	fi
fi

if [ $bad -ne 0 ]; then
	echo "NOT READY TO RELEASE"
	exit 1
fi
if [ "$QUICK" = 1 ] && [ "$KIND" != release ]; then
	echo "QUICK CHECK PASSED: the gate, the mutation harness and the dead-code check were not run"
	exit 0
fi
echo "READY${VERSION:+ to tag $VERSION}"
