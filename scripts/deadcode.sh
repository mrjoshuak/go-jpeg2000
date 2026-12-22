#!/usr/bin/env bash
#
# Fail if the library holds a function its own public API cannot reach, one
# that nothing in the library refers to, or a struct field nothing in it reads.
#
#   scripts/deadcode.sh            the gate's check
#   scripts/deadcode.sh --release  also refuses anything still marked for deletion
#   scripts/deadcode.sh --list     print what the passes find now, and stop
#
# In December 2026 this library had 649 functions and 124 of them could not be
# reached from anything it exports. 108 had been that way since the first
# release eleven months before, about 230 tests existed only to keep them
# covered, and one of the four fixes a contributor sent that month was to a
# function nothing had ever called. Unreachable code is not harmless: it is
# read, maintained, tested and reasoned about as if it mattered.
#
# Two passes, because neither sees everything.
#
# The first is golang.org/x/tools/cmd/deadcode, which follows calls. It needs
# a main to start from, so scripts/deadroots writes one that calls every
# exported function and method of the root package.
#
# deadcode has to assume reflection: once a value of a type is converted to an
# interface, every exported method of that type, and of the types its fields
# reach, counts as called. A sync.Pool is such a conversion, and the block
# coder goes through one. So a second block encoder sat on it as an exported
# method that nothing called, with eleven functions only it used, and this
# script passed for as long as it had existed. The second pass is
# scripts/unreferenced, which follows nothing and assumes nothing: it reports
# every function and method that no file of the library refers to.
#
# The two are complementary, and neither is enough alone. Reachability from
# the public API misses an exported method of a type that reaches an
# interface, for the reason above. Counting references is one level deep, so
# it misses dead code that only other dead code refers to: of the 131
# functions the first pass had listed when the second was written, the second
# reports 89, because something dead calls each of the other 42.
#
# A third pass, scripts/unreadfields, is for what those two cannot hold at
# all: a struct field nothing in the library reads. With every function
# accounted for, the library still built a tree of records for every tile of
# every decode that nothing read, and stored a marker segment's type without
# reading it, which made a defect. That program's header says what counts as a
# read and what it cannot see.
#
# All three are repeated for each build configuration, because a function is
# only dead if no configuration that compiles it can reach it.
#
# What they find is compared with scripts/deadcode-known.txt, and the two must
# match exactly:
#
#   - found and not listed: delete it, call it or read it, or (for a helper
#     only tests use) move it into a _test.go file;
#   - listed and no longer found, or gone: take it off the list.
#
# The list has two kinds of entry. "held" needs a reason and is code kept on
# purpose. "delete" is code on its way out; the gate tolerates it so that a
# removal can be staged, and --release does not, so nothing ships with it.
#
# A method that is only ever called through an interface (an Error, a Read, a
# String that fmt calls) has no reference the second pass can see. It is held,
# and its reason names the interface. That is the price of a pass that assumes
# nothing, and it is paid where it can be read.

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

# Build both tools for this machine once. Setting GOARCH below is about the
# code being analysed, and must not reach the build of the analysers.
if ! GOBIN="$WORK/bin" go install "$DEADCODE" 2>"$WORK/install.err"; then
	echo "deadcode: could not build $DEADCODE:"
	head -5 "$WORK/install.err"
	exit 1
fi
if ! go build -o "$WORK/bin/unreferenced" ./scripts/unreferenced 2>"$WORK/unreferenced.err"; then
	echo "deadcode: could not build scripts/unreferenced:"
	head -5 "$WORK/unreferenced.err"
	exit 1
fi
if ! go build -o "$WORK/bin/unreadfields" ./scripts/unreadfields 2>"$WORK/unreadfields.err"; then
	echo "deadcode: could not build scripts/unreadfields:"
	head -5 "$WORK/unreadfields.err"
	exit 1
fi

: >"$WORK/dead.all"
: >"$WORK/unref.all"
: >"$WORK/fields.all"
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
		grep -v '^scripts/' >>"$WORK/dead.all"

	# The second pass prints "<path>: <Name>" itself.
	if ! "$WORK/bin/unreferenced" -goarch "$arch" ${tags:+-tags "$tags"} \
		>"$WORK/unref.$arch.$tags" 2>"$WORK/unreferr.$arch.$tags"; then
		echo "deadcode: scripts/unreferenced failed for linux/$arch ${tags:+with -tags $tags}:"
		head -5 "$WORK/unreferr.$arch.$tags"
		exit 1
	fi
	cat "$WORK/unref.$arch.$tags" >>"$WORK/unref.all"

	# The third pass prints "<path>: <Type>.<field>".
	if ! "$WORK/bin/unreadfields" -goarch "$arch" ${tags:+-tags "$tags"} \
		>"$WORK/fields.$arch.$tags" 2>"$WORK/fieldserr.$arch.$tags"; then
		echo "deadcode: scripts/unreadfields failed for linux/$arch ${tags:+with -tags $tags}:"
		head -5 "$WORK/fieldserr.$arch.$tags"
		exit 1
	fi
	cat "$WORK/fields.$arch.$tags" >>"$WORK/fields.all"
done
sort -u "$WORK/dead.all" >"$WORK/dead"
sort -u "$WORK/unref.all" >"$WORK/unref"
sort -u "$WORK/fields.all" >"$WORK/fields"
sort -u "$WORK/dead" "$WORK/unref" >"$WORK/funcs"
sort -u "$WORK/funcs" "$WORK/fields" >"$WORK/found"

if [ "$MODE" = "--list" ]; then
	cat "$WORK/found"
	exit 0
fi

# The list: "held <path>: <Name>  # reason" or "delete <path>: <Name>", where
# a name is a function, a Type.Method or a Type.field.
grep -vE '^[[:space:]]*(#|$)' "$KNOWN" >"$WORK/known.raw"
bad=0
if grep -vnE '^(held|delete) [^ ]+: [^ ]+( +# .+)?$' "$WORK/known.raw" >"$WORK/malformed"; then
	echo "deadcode: scripts/deadcode-known.txt has lines that are neither 'held <path>: <Name>  # reason' nor 'delete <path>: <Name>':"
	head -5 "$WORK/malformed"
	bad=1
fi
if grep -E '^held ' "$WORK/known.raw" | grep -vE ' # .{10,}$' >"$WORK/noreason"; then
	echo "deadcode: a held entry needs a reason after '#':"
	head -5 "$WORK/noreason"
	bad=1
fi
sed -E 's/^(held|delete) //; s/ +# .*$//' "$WORK/known.raw" | sort -u >"$WORK/known"

# What is found and not listed, said once for each pass that found it: a
# function the first pass reports is unreachable whatever refers to it, and
# one only the second reports is reachable as far as deadcode can tell and
# has no reference all the same. A field is the third pass's alone.
comm -23 "$WORK/dead" "$WORK/known" >"$WORK/new.dead"
comm -23 "$WORK/unref" "$WORK/known" | comm -23 - "$WORK/dead" >"$WORK/new.unref"
comm -23 "$WORK/fields" "$WORK/known" >"$WORK/new.fields"
comm -13 "$WORK/found" "$WORK/known" >"$WORK/stale"
if [ -s "$WORK/new.dead" ]; then
	echo "deadcode: $(wc -l <"$WORK/new.dead" | tr -d ' ') function(s) nothing in the public API can reach. Delete each, call it, or move a test-only helper into a _test.go file:"
	sed 's/^/  /' "$WORK/new.dead"
	bad=1
fi
if [ -s "$WORK/new.unref" ]; then
	echo "deadcode: $(wc -l <"$WORK/new.unref" | tr -d ' ') function(s) no file of the library refers to. Delete each, call it, move a test-only helper into a _test.go file, or, for a method called only through an interface, hold it in scripts/deadcode-known.txt with the interface as the reason:"
	sed 's/^/  /' "$WORK/new.unref"
	bad=1
fi
if [ -s "$WORK/new.fields" ]; then
	echo "deadcode: $(wc -l <"$WORK/new.fields" | tr -d ' ') struct field(s) nothing in the library reads. Delete each with whatever only fills it, or give it the reader it was written for. A field read only by a test, or one that is a slice of another's memory, can be held in scripts/deadcode-known.txt with that as the reason:"
	sed 's/^/  /' "$WORK/new.fields"
	bad=1
fi
if [ -s "$WORK/stale" ]; then
	echo "deadcode: $(wc -l <"$WORK/stale" | tr -d ' ') entry(ies) in scripts/deadcode-known.txt are found by no pass any more, or are gone. Remove them from the list:"
	sed 's/^/  /' "$WORK/stale"
	bad=1
fi
held=$(grep -cE '^held ' "$WORK/known.raw")
todelete=$(grep -cE '^delete ' "$WORK/known.raw")
if [ "$MODE" = "--release" ] && [ "$todelete" -gt 0 ]; then
	echo "deadcode: $todelete entry(ies) are still marked for deletion. A release does not ship them:"
	grep -E '^delete ' "$WORK/known.raw" | head -10 | sed 's/^/  /'
	bad=1
fi
[ $bad -ne 0 ] && exit 1
echo "deadcode: $(wc -l <"$WORK/funcs" | tr -d ' ') unreachable or unreferenced function(s) and $(wc -l <"$WORK/fields" | tr -d ' ') unread field(s), all listed: $held held with a reason, $todelete marked for deletion"
