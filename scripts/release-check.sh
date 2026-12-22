#!/usr/bin/env bash
#
# What has to be true before a version is tagged.
#
#   scripts/release-check.sh [vX.Y.Z]
#
# Everything here is also true of an ordinary commit except two things a
# release adds: nothing marked for deletion may ship, and the changelog has to
# name the version. It runs, in order and all of them whatever fails:
#
#   1. the working tree is clean and is what origin/main holds;
#   2. `go mod tidy` changes nothing;
#   3. the gate, STRICT: build, vet, the suite, the suite under -race, the
#      coverage floor, the unreachable-code and document checks, both reference
#      implementations in both directions, and the ISO conformance codestreams;
#   4. the mutation harness;
#   5. no function is unreachable from the public API, none is left that
#      nothing in the library refers to, and no struct field is left that
#      nothing in it reads, except those held with a written reason
#      (scripts/deadcode.sh --release);
#   6. given a version: CHANGELOG.md has a dated section for it, the Unreleased
#      section is empty, and the tag does not exist yet.
#
# It tags nothing and pushes nothing.

set -uo pipefail

VERSION=${1:-}
REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$REPO" || exit 2

bad=0
ok() { printf '  ok   - %s\n' "$*"; }
no() {
	printf '  FAIL - %s\n' "$*"
	bad=1
}

echo "release check${VERSION:+ for $VERSION}"

# 1. The tree.
if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
	no "the working tree has uncommitted changes"
else
	ok "the working tree is clean"
fi
branch=$(git rev-parse --abbrev-ref HEAD)
if [ "$branch" != main ]; then
	no "on branch $branch; a release is cut from main"
elif ! git fetch --quiet origin main 2>/dev/null; then
	no "could not fetch origin/main to compare"
elif [ "$(git rev-parse HEAD)" != "$(git rev-parse origin/main)" ]; then
	no "main is not what origin/main holds"
else
	ok "main is what origin/main holds ($(git rev-parse --short HEAD))"
fi

# 2. The module file.
if out=$(go mod tidy -diff 2>&1) && [ -z "$out" ]; then
	ok "go mod tidy changes nothing"
else
	no "go mod tidy would change go.mod or go.sum"
fi

# 3. The gate.
if out=$(STRICT=1 bash scripts/validate.sh 2>&1); then
	ok "the gate: $(echo "$out" | grep -E '^checks run' | tail -1)"
else
	no "the gate: $(echo "$out" | grep -E '^checks run' | tail -1)"
	echo "$out" | grep -E '^  FAIL' | head -20 | sed 's/^/      /'
fi

# 4. The mutation harness.
if out=$(python3 scripts/mutation/run.py 2>&1); then
	ok "the mutation harness: $(echo "$out" | grep -E 'test runs' | tail -1)"
else
	no "the mutation harness does not meet its expectations"
	echo "$out" | tail -8 | sed 's/^/      /'
fi

# 5. Nothing on its way out.
if out=$(bash scripts/deadcode.sh --release 2>&1); then
	ok "$(echo "$out" | tail -1)"
else
	no "unreachable code: $(echo "$out" | grep -E '^deadcode:' | head -1 | sed 's/^deadcode: //')"
fi

# 6. The changelog and the tag.
if [ -n "$VERSION" ]; then
	v=${VERSION#v}
	if grep -qE "^## \[$v\] - [0-9]{4}-[0-9]{2}-[0-9]{2}$" CHANGELOG.md; then
		ok "CHANGELOG.md has a dated section for $v"
	else
		no "CHANGELOG.md has no '## [$v] - YYYY-MM-DD' section"
	fi
	if awk '/^## \[Unreleased\]/ {on = 1; next} /^## \[/ {on = 0} on && /[^[:space:]]/ {found = 1} END {exit !found}' CHANGELOG.md; then
		no "CHANGELOG.md still has entries under [Unreleased]; they belong under $v"
	else
		ok "nothing is left under [Unreleased]"
	fi
	if git rev-parse -q --verify "refs/tags/v$v" >/dev/null; then
		no "the tag v$v already exists"
	else
		ok "the tag v$v is free"
	fi
fi

if [ $bad -ne 0 ]; then
	echo "NOT READY TO RELEASE"
	exit 1
fi
echo "READY${VERSION:+ to tag $VERSION}"
