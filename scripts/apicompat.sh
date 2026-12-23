#!/usr/bin/env bash
#
# The public API holds everything the last release exported.
#
#   scripts/apicompat.sh               compare the tree with the newest vX.Y.Z tag
#   scripts/apicompat.sh --self-test   show that a removal planted in a copy fails
#
# Nothing exported is removed or changed in v1: there is no v2, and a caller
# who takes a minor or a patch has nothing to rewrite. gorelease, pinned
# below, compares the packages of the module with those of the newest release
# tag, fetched from the module proxy, and names every change that would break
# a caller. An addition passes. A command (a main package under scripts/ or
# cmd/) is not API: one may come and go. internal/ is not reported at all.
#
# It runs on a copy of the tree's Go files, tests left out, because gorelease
# refuses a repository with uncommitted changes and the gate is run on one.
# The newest release tag is read from git, so the clone needs its tags (CI's
# gate job fetches the whole history); the module at that tag comes from the
# proxy, so the run needs the network the analyser is fetched over too.
#
# Exit status: 0 compatible, 1 an incompatible change, 3 not measured (no
# release tag here, or gorelease could not be built or run), with the reason.
# The copies are left in a directory of their own for the system to clear.

set -uo pipefail

REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$REPO" || exit 3
if ! [[ "${FUSED:-}" =~ ^[0-9]+:[0-9]+$ ]]; then
	exec python3 "$REPO/scripts/fused" --memory 3G --time 15m -- bash "$REPO/scripts/apicompat.sh" "$@"
fi

# x/exp has no releases; this is the newest whose go.mod asks for no more
# than the Go 1.24 CI's gate job runs, and it reads Go 1.27's library too.
GORELEASE=${GORELEASE:-golang.org/x/exp/cmd/gorelease@v0.0.0-20251023183803-a4bb9ffd2546}
MODULE=github.com/mrjoshuak/go-jpeg2000

WORK=$(mktemp -d "${TMPDIR:-/tmp}/go-jpeg2000-apicompat.XXXXXX")
if ! GOBIN="$WORK/bin" go install "$GORELEASE" 2>"$WORK/install.err"; then
	echo "apicompat: could not build $GORELEASE: $(head -1 "$WORK/install.err")"
	exit 3
fi
BASE=$(git tag --list 'v*' --sort=v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | tail -1)
if [ -z "$BASE" ]; then
	echo "apicompat: no release tag vX.Y.Z here to compare with (a clone without its tags?)"
	exit 3
fi
# Any version gorelease is told of has to allow what it finds; the next minor
# allows any addition and no removal, which is the rule here for a patch too.
minor=${BASE#v*.}
minor=${minor%%.*}
NEXT=${BASE%%.*}.$((minor + 1)).0

# copy DIR: the module's Go files as they are in the working tree, tests and
# the reference data left out.
copy() {
	mkdir -p "$1"
	git ls-files -z -co --exclude-standard -- go.mod go.sum '*.go' |
		grep -zv -e '_test\.go$' -e '^reference/' |
		tar --null -T - -cf - | tar -xf - -C "$1"
}

# judge DIR NAME: run gorelease in DIR and say what it found. The verdict is
# read from the per-package sections, since gorelease's own exit status also
# counts a command that was removed.
judge() {
	local out="$WORK/$2.out"
	(cd "$1" && "$WORK/bin/gorelease" -base="$BASE" -version="$NEXT") >"$out" 2>&1
	local st=$?
	local broken
	broken=$(awk -v cmd="^# $MODULE/(scripts|cmd)/" '
		/^# / {pkg = $2; command = ($0 ~ cmd); next}
		/^## / {incompatible = ($0 == "## incompatible changes") && !command; next}
		incompatible && NF {print pkg ": " $0}' "$out")
	if [ -n "$broken" ]; then
		echo "apicompat: incompatible with $BASE:"
		printf '%s\n' "$broken" | sed 's/^/  /'
		return 1
	fi
	if [ "$st" -ne 0 ] && ! grep -q '^There are incompatible changes' "$out"; then
		echo "apicompat: gorelease did not finish: $(grep -v '^$' "$out" | tail -1)"
		return 3
	fi
	local added
	added=$(awk '/^## compatible changes/ {on = 1; next} /^#/ {on = 0} on && NF' "$out" | grep -vc '^package added$')
	echo "apicompat: the public API holds everything $BASE exported, and adds $added name(s)"
}

if [ "${1:-}" = --self-test ]; then
	# A name v1.5.12 exported, made unexported in a copy: a removal. Every
	# name a release exported stays, so this one is there to plant.
	copy "$WORK/planted"
	files=$(grep -rl --include='*.go' 'ErrSampleNotRepresentable' "$WORK/planted")
	if [ -z "$files" ]; then
		echo "apicompat: self-test: ErrSampleNotRepresentable is not in the tree to plant a removal of"
		exit 1
	fi
	# shellcheck disable=SC2086
	sed -i.orig 's/ErrSampleNotRepresentable/errSampleNotRepresentable/g' $files
	out=$(judge "$WORK/planted" planted)
	st=$?
	if [ "$st" -eq 1 ] && printf '%s\n' "$out" | grep -E "^  $MODULE: ErrSampleNotRepresentable: removed$" >/dev/null; then
		echo "apicompat: a removal planted in a copy (ErrSampleNotRepresentable) fails the check against $BASE"
		exit 0
	fi
	[ "$st" -eq 3 ] && { printf '%s\n' "$out"; exit 3; }
	echo "apicompat: self-test: a planted removal was not found: status $st"
	printf '%s\n' "$out" | head -5
	exit 1
fi

copy "$WORK/tree"
judge "$WORK/tree" tree
