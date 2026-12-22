#!/usr/bin/env bash
#
# Fail if the library holds a function its own public API cannot reach.
#
#   scripts/deadcode.sh            the gate's check
#   scripts/deadcode.sh --release  also refuses anything still marked for deletion
#   scripts/deadcode.sh --list     print what is unreachable now, and stop
#
# In December 2026 this library had 649 functions and 124 of them could not be
# reached from anything it exports. 108 had been that way since the first
# release eleven months before, about 230 tests existed only to keep them
# covered, and one of the four fixes a contributor sent that month was to a
# function nothing had ever called. Unreachable code is not harmless: it is
# read, maintained, tested and reasoned about as if it mattered.
#
# golang.org/x/tools/cmd/deadcode does the analysis. It needs a main to start
# from, so scripts/deadroots writes one that calls every exported function and
# method of the root package. The analysis is repeated for each build
# configuration, because a function is only dead if no configuration that
# compiles it can reach it.
#
# What it finds is compared with scripts/deadcode-known.txt, and the two must
# match exactly:
#
#   - unreachable and not listed: delete it, call it, or (for a helper only
#     tests use) move it into a _test.go file;
#   - listed and no longer unreachable, or gone: take it off the list.
#
# The list has two kinds of entry. "held" needs a reason and is code kept on
# purpose. "delete" is code on its way out; the gate tolerates it so that a
# removal can be staged, and --release does not, so nothing ships with it.

set -uo pipefail

# The analyser has to be new enough to read the standard library of the Go
# that runs it, and old enough to build with that Go: x/tools v0.38.0 panics on
# Go 1.27's library, and v0.54.0 does not build with the Go 1.24 that CI runs.
# The two give the same answer on this repository, measured on the day this
# was written. Set DEADCODE to override.
if [ -z "${DEADCODE:-}" ]; then
	minor=$(go env GOVERSION | sed -E 's/^go1\.([0-9]+).*/\1/')
	if [ "${minor:-0}" -ge 27 ] 2>/dev/null; then
		DEADCODE=golang.org/x/tools/cmd/deadcode@v0.54.0
	else
		DEADCODE=golang.org/x/tools/cmd/deadcode@v0.38.0
	fi
fi
MODULE=github.com/mrjoshuak/go-jpeg2000
# GOARCH and build tags, as arch:tags. riscv64 stands for every architecture
# that has no files of its own. No tag is tried: the one that changed what the
# library is built from, purego, which swapped the block encoder for a second
# one that nothing tested, went in December 2026.
CONFIGS=${DEADCODE_CONFIGS:-"amd64: arm64: riscv64:"}

MODE=${1:-check}
REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
KNOWN=$REPO/scripts/deadcode-known.txt
cd "$REPO" || exit 2

WORK=$(mktemp -d "${TMPDIR:-/tmp}/go-jpeg2000-deadcode.XXXXXX")
trap 'rm -rf "$WORK"' EXIT

mkdir -p "$WORK/roots"
if ! go run ./scripts/deadroots >"$WORK/roots/main.go" 2>"$WORK/roots.err"; then
	echo "deadcode: could not write the roots program:"
	head -5 "$WORK/roots.err"
	exit 1
fi
if [ -s "$WORK/roots.err" ]; then
	echo "deadcode: part of the public API could not be used as a root, so the analysis would be unsound:"
	head -10 "$WORK/roots.err"
	exit 1
fi
printf 'module roots\n\ngo 1.21\n\nrequire %s v0.0.0\n\nreplace %s => %s\n' "$MODULE" "$MODULE" "$REPO" >"$WORK/roots/go.mod"

# Build the tool for this machine once. Setting GOARCH below is about the code
# being analysed, and must not reach the build of the analyser.
if ! GOBIN="$WORK/bin" go install "$DEADCODE" 2>"$WORK/install.err"; then
	echo "deadcode: could not build $DEADCODE:"
	head -5 "$WORK/install.err"
	exit 1
fi

: >"$WORK/found.all"
for cfg in $CONFIGS; do
	arch=${cfg%%:*}
	tags=${cfg#*:}
	if ! (cd "$WORK/roots" && GOOS=linux GOARCH=$arch GOFLAGS=-mod=mod "$WORK/bin/deadcode" ${tags:+-tags "$tags"} \
		-filter "$MODULE" . >"$WORK/out.$arch.$tags" 2>"$WORK/err.$arch.$tags"); then
		echo "deadcode: the analysis failed for linux/$arch ${tags:+with -tags $tags}:"
		head -5 "$WORK/err.$arch.$tags"
		exit 1
	fi
	# "<path>:<line>:<col>: unreachable func: <Name>" becomes "<path>: <Name>",
	# so an entry survives the function moving within its file.
	sed -E "s|^.*$REPO/||; s|:[0-9]+:[0-9]+: unreachable func: |: |" "$WORK/out.$arch.$tags" |
		grep -v '^scripts/' >>"$WORK/found.all"
done
sort -u "$WORK/found.all" >"$WORK/found"

if [ "$MODE" = "--list" ]; then
	cat "$WORK/found"
	exit 0
fi

# The list: "held <path>: <Func>  # reason" or "delete <path>: <Func>".
grep -vE '^[[:space:]]*(#|$)' "$KNOWN" >"$WORK/known.raw"
bad=0
if grep -vnE '^(held|delete) [^ ]+: [^ ]+( +# .+)?$' "$WORK/known.raw" >"$WORK/malformed"; then
	echo "deadcode: scripts/deadcode-known.txt has lines that are neither 'held <path>: <Func>  # reason' nor 'delete <path>: <Func>':"
	head -5 "$WORK/malformed"
	bad=1
fi
if grep -E '^held ' "$WORK/known.raw" | grep -vE ' # .{10,}$' >"$WORK/noreason"; then
	echo "deadcode: a held entry needs a reason after '#':"
	head -5 "$WORK/noreason"
	bad=1
fi
sed -E 's/^(held|delete) //; s/ +# .*$//' "$WORK/known.raw" | sort -u >"$WORK/known"

comm -23 "$WORK/found" "$WORK/known" >"$WORK/new"
comm -13 "$WORK/found" "$WORK/known" >"$WORK/stale"
if [ -s "$WORK/new" ]; then
	echo "deadcode: $(wc -l <"$WORK/new" | tr -d ' ') function(s) nothing in the public API can reach. Delete each, call it, or move a test-only helper into a _test.go file:"
	sed 's/^/  /' "$WORK/new"
	bad=1
fi
if [ -s "$WORK/stale" ]; then
	echo "deadcode: $(wc -l <"$WORK/stale" | tr -d ' ') entry(ies) in scripts/deadcode-known.txt are no longer unreachable, or are gone. Remove them from the list:"
	sed 's/^/  /' "$WORK/stale"
	bad=1
fi
held=$(grep -cE '^held ' "$WORK/known.raw")
todelete=$(grep -cE '^delete ' "$WORK/known.raw")
if [ "$MODE" = "--release" ] && [ "$todelete" -gt 0 ]; then
	echo "deadcode: $todelete function(s) are still marked for deletion. A release does not ship them:"
	grep -E '^delete ' "$WORK/known.raw" | head -10 | sed 's/^/  /'
	bad=1
fi
[ $bad -ne 0 ] && exit 1
echo "deadcode: $(wc -l <"$WORK/found" | tr -d ' ') unreachable function(s), all listed: $held held with a reason, $todelete marked for deletion"
