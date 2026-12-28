#!/usr/bin/env bash
#
# go-jpeg2000 validation gate.
#
# Builds, lints, runs the suite under the race detector, and then checks
# interoperability against implementations this project did not write.
#
# The external checks are the point. Every codec defect this library carried was
# self-inverse: encoder and decoder shared a convention no one else implements,
# so every round-trip test passed while no conforming decoder could read the
# output and nothing conforming could be read. A round trip cannot detect that;
# only another implementation can.
#
# Oracles used, all installed separately from this repo:
#   ojph_compress / ojph_expand   OpenJPH, the HTJ2K reference (ISO/IEC 15444-15)
#   opj_compress / opj_decompress OpenJPEG, the Part 1 reference
#
# Exits non-zero on the first failure.

set -uo pipefail

REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$REPO" || exit 1

# Nothing here runs without a fuse. Every go build, test binary, helper and
# oracle this script starts is one tree of processes, and the tree is held to
# a ceiling on what it holds and on how long it runs: scripts/fused, which
# says what it watches and why that is not the resident size. It sets FUSED,
# to its two ceilings, for what it runs, so a fuse that is around this script
# already is not doubled.
if ! [[ "${FUSED:-}" =~ ^[0-9]+:[0-9]+$ ]]; then
	exec python3 "$REPO/scripts/fused" --for gate -- bash "$REPO/scripts/validate.sh" "$@"
fi

FAILURES=0
CHECKS=0
GAPS=0

# STRICT=1 turns a gap into a failure.
#
# A gap is "this could not be measured" — an oracle that is not installed, or a
# fixture the oracle would not produce. Locally that is information. In CI it is
# a way for the gate to pass while measuring nothing, so the conformance job
# sets STRICT=1 and a missing oracle fails the build instead of shrinking it.
STRICT=${STRICT:-0}

pass() { CHECKS=$((CHECKS + 1)); printf '  ok   - %s\n' "$*"; }
fail() {
	CHECKS=$((CHECKS + 1))
	FAILURES=$((FAILURES + 1))
	printf '  FAIL - %s\n' "$*"
}
note() { printf '  ..   - %s\n' "$*"; }
gap() {
	if [ "$STRICT" = "1" ]; then
		CHECKS=$((CHECKS + 1))
		FAILURES=$((FAILURES + 1))
		printf '  FAIL - (strict) %s\n' "$*"
		return
	fi
	GAPS=$((GAPS + 1))
	printf '  gap  - %s\n' "$*"
}

# skip is a gap: a check that did not run because its tool is not installed.
#
# Five checks called skip before anything defined it. With the tool missing
# each printed "skip: command not found" and was counted as neither a gap nor a
# failure, so STRICT=1 passed a gate that had measured nothing there.
skip() { gap "$@"; }

# has PATTERN: does standard input hold a line that matches? It reads to the
# end, where `grep -q` stops at the first match. Whatever is still writing a
# long output into the pipe is then cut off, and under pipefail the pipeline
# has failed though the line was there. In December 2026 that failed the row
# for the header sweep on one CI runner, on `main` and on a change to a
# document, once the sweep's verbose output had outgrown a pipe.
has() { grep "$@" >/dev/null; }

echo "go-jpeg2000 validation gate"
echo "repo: $REPO"
echo "go:   $(go version)"
echo

echo "=== build and static analysis ==="
if out=$(go build ./... 2>&1) && [ -z "$out" ]; then pass "go build ./..."; else
	fail "go build ./..."
	echo "$out" | head -20
fi
if [ -z "$(gofmt -l . 2>/dev/null)" ]; then pass "gofmt -l ."; else
	fail "gofmt: $(gofmt -l . | tr '\n' ' ')"
fi
if out=$(go vet ./... 2>&1) && [ -z "$out" ]; then pass "go vet ./..."; else
	fail "go vet ./..."
	echo "$out" | head -20
fi

# A 32-bit target is run nowhere, so it is at least type-checked here, tests
# included. An untyped constant that needs more than 32 bits compiles on every
# machine CI has and does not compile for 386 or arm, which is how a test file
# in internal/box stopped building there without anything noticing.
if out=$(GOOS=linux GOARCH=386 go vet ./... 2>&1) && [ -z "$out" ]; then
	pass "go vet ./... for linux/386"
else
	fail "go vet ./... for linux/386"
	echo "$out" | head -20
fi

# No result depends on the architecture's own rounding. The compiler may fuse
# x*y+z into one operation that rounds once, and does for some architectures
# and not for others, so the arm64 build wrote other lossy files than amd64's
# (defect 80). scripts/nofma.sh reads the assembly of every build it fuses in:
# arm64, ppc64le, s390x, riscv64 and loong64, and amd64 at GOAMD64=v3 where Go
# is 1.25 or later, since an older one does not fuse for amd64. ppc64 is left
# out, since it has ppc64le's rules, and so are the targets the compiler
# never fuses for: amd64 below v3, 386, arm, mips and wasm. The programs under
# scripts/ are not looked at: they are this gate's tools, and three of them
# (halfpgm, int16gen and layercmp) do hold such an instruction. Then the same
# check on a copy with one product put back as it was.
if out=$(bash scripts/nofma.sh 2>&1); then
	pass "$(printf '%s\n' "$out" | tail -1)"
else
	fail "a build of the library holds a fused multiply-add, or its assembly could not be read"
	printf '%s\n' "$out" | head -20
fi
if out=$(bash scripts/nofma.sh --self-test 2>&1); then
	pass "$(printf '%s\n' "$out" | tail -1)"
else
	fail "fused multiply-adds: the check does not fail on a planted product"
	printf '%s\n' "$out" | head -5
fi

# Everything that ships is Go the compiler checks: no unsafe, no symbol taken
# from another package by //go:linkname, no cgo. An image codec is where an
# attacker looks first, and each of the three takes memory safety out of the
# language's hands. The block encoder read and wrote two arrays through
# unsafe.Pointer until December 2026; the same loops with bounds checks
# measured within 2.4% of that on amd64 and faster on arm64. Test files are
# left out, since nothing in them ships. The files are found by name and not
# through `go list`, which would leave out one that only another
# architecture or a build tag compiles.
#
# gofmt, which a row above holds the tree to, puts every import on a line of
# its own with its path in double quotes, so a pattern on lines is enough.
# The row goes by what grep prints and not by its exit status: xargs may run
# it more than once, and one run that finds nothing would hide one that did.
# Its errors are printed with its matches, so a file it could not read fails
# the row too, and so does a search that found no files to look in.
shipped_go() {
	find . \( -path './.*' -o -path ./reference \) -prune -o \
		-type f -name '*.go' ! -name '*_test.go' -print0
}
shipped=$(shipped_go | tr -cd '\0' | wc -c | tr -d ' ')
out=$(shipped_go | xargs -0 grep -nE \
	'^[[:space:]]*(import[[:space:]]+)?([[:alnum:]_.]+[[:space:]]+)?"(unsafe|C)"([[:space:]]|$)|^//go:linkname([[:space:]]|$)' /dev/null 2>&1)
if [ "$shipped" -gt 0 ] && [ -z "$out" ]; then
	pass "no unsafe, no //go:linkname and no cgo in the $shipped Go files that are not tests"
else
	fail "unsafe, //go:linkname or cgo in a Go file that is not a test ($shipped files looked at)"
	echo "$out" | head -20
fi

# Assembly is held to an exact list for the same reason, and a prebuilt
# object with it, which the linker takes without anything having read it. A
# file that joins the list is a decision someone made here, and one that
# leaves has to be taken off. The list is empty: the last four files went in
# December 2026, two that cleared an array no faster than the builtin does and
# two that nothing called.
ASSEMBLY=""
found=$(find . \( -path './.*' -o -path ./reference \) -prune -o \
	-type f \( -name '*.s' -o -name '*.S' -o -name '*.syso' \) -print | sed 's|^\./||' | LC_ALL=C sort | tr '\n' ' ')
if [ "${found% }" = "$ASSEMBLY" ] && [ -z "$ASSEMBLY" ]; then
	pass "no assembly and no prebuilt object anywhere in the tree"
elif [ "${found% }" = "$ASSEMBLY" ]; then
	pass "assembly and prebuilt objects: the $(echo "$ASSEMBLY" | wc -w | tr -d ' ') files listed here and no other"
else
	fail "assembly and prebuilt objects are not the files listed here: found ${found:-none}"
fi

# A built program is not source. Four of the gate's own helpers, built at the
# root by `go build ./scripts/<name>` and committed with everything else, were
# tracked from August to December 2026 and went out in every release's module
# archive: 12.9 MB of arm64 executables beside a library of 26,000 lines. The
# check reads the first bytes of each tracked file outside the fixtures.
if git rev-parse --git-dir >/dev/null 2>&1; then
	built=$(git ls-files -z | python3 -c '
import sys
magic = (b"\x7fELF", b"\xcf\xfa\xed\xfe", b"\xce\xfa\xed\xfe", b"\xfe\xed\xfa\xcf",
         b"\xfe\xed\xfa\xce", b"\xca\xfe\xba\xbe", b"MZ")
for name in sys.stdin.buffer.read().split(b"\0"):
    if not name or name.startswith((b"testdata/", b"reference/")) or b"/testdata/" in name:
        continue
    try:
        with open(name, "rb") as f:
            head = f.read(4)
    except OSError:
        continue
    if head.startswith(magic):
        print(name.decode("utf-8", "replace"))
' | tr '\n' ' ')
	if [ -z "$built" ]; then
		pass "no compiled program is tracked outside the fixtures"
	else
		fail "compiled programs are tracked: ${built% }"
	fi
else
	gap "not a git checkout: cannot say whether a compiled program is tracked"
fi

# named_tests PREFIX...: run the root package's tests whose names begin with
# any of the prefixes, leaving the verbose output in $out. It succeeds only if
# the run passed and every prefix has at least one top-level test that printed
# its own "--- PASS" line. Where the run failed it prints the failing tests and
# what they said, above the row that calls it.
#
# The second condition is the point. `go test -run` of a name that matches
# nothing prints "no tests to run" and exits 0, so a row that trusted the exit
# status went on passing after the test it names was renamed or deleted, and
# said in its pass line that something had been measured.
named_tests() {
	local prefix missing=""
	out=$(go test ./ -v -run "^($(
		IFS='|'
		echo "$*"
	))" 2>&1) || {
		echo "$out" | bash scripts/failing-tests
		return 1
	}
	for prefix in "$@"; do
		if ! printf '%s\n' "$out" | has "^--- PASS: $prefix"; then
			missing="$missing $prefix"
		fi
	done
	if [ -n "$missing" ]; then
		note "no test ran and passed for:$missing"
		return 1
	fi
}

echo
echo "=== the gate's own helpers ==="
long=$(
	printf -- '--- PASS: TestPlanted\n'
	head -c 400000 /dev/zero | tr '\0' 'x'
)
if printf '%s\n' "$long" | has '^--- PASS: TestPlanted'; then
	pass "a line at the head of an output longer than a pipe holds is found"
else
	fail "a line at the head of a long output was not found: a reader that stops early breaks the pipe"
fi
unset long

# And no script decides on a grep -q at the end of a pipe, which is how the
# row above came to be needed: it stops at the first match, and the writer
# it leaves is ended, so under pipefail the line was there and the pipeline
# failed. The matcher is shown a planted line first, and a "||" before a
# grep -q that reads a file, which is fine, has to be let through.
quiet_grep_in_pipe() {
	grep -nE '(^|[^|])\|[[:space:]]*grep([[:space:]]+-[[:alnum:]]+)*[[:space:]]+(-[[:alpha:]]*q|--quiet|--silent)' "$@" |
		grep -vE '^([^:]*:)?[0-9]+:[[:space:]]*#'
}
qg_dir=$(mktemp -d "${TMPDIR:-/tmp}/go-jpeg2000-quietgrep.XXXXXX")
bar='|'
printf 'if go test ./... %s grep -Eq "^ok"; then :; fi\n[ -s f ] %s%s grep -q x f\n# a comment may say %s grep -q\n' "$bar" "$bar" "$bar" "$bar" >"$qg_dir/planted.sh"
planted=$(quiet_grep_in_pipe "$qg_dir/planted.sh" | grep -c .)
found=$(quiet_grep_in_pipe scripts/*.sh)
if [ "$planted" != 1 ]; then
	fail "the matcher for a grep -q at the end of a pipe found $planted of the one planted line"
elif [ -n "$found" ]; then
	fail "a script decides on a grep -q at the end of a pipe; use has: $(printf '%s\n' "$found" | head -1 | cut -c1-100)"
else
	pass "no script decides on a grep -q at the end of a pipe, and the matcher finds one that is planted"
fi

# Every row that runs tests names the ones that failed, with what they said, so
# that a test that fails one run in a hundred is known the first time.
if out=$(bash scripts/failing-tests --self-test 2>&1); then
	pass "$out"
else
	fail "${out:-failing-tests: the self-test said nothing}"
fi

echo
echo "=== test suite ==="
if out=$(go test ./... 2>&1); then
	pass "go test ./... ($(echo "$out" | grep -c '^ok') packages)"
else
	fail "go test ./..."
	echo "$out" | bash scripts/failing-tests
fi
# -race also turns on the poisoning of pooled buffers (poison_on.go in
# internal/entropy and internal/dwt), so a read after a Put fails here in one
# goroutine.
# The timeout is twice go test's default. The row has taken between 8 and 16
# minutes in CI, nearly all of it the root package, and takes more on a busy
# machine. A test that sweeps many files, cuts or encodes reads a part of them
# under the detector (underRaceDetector) and all of them in the row above.
if out=$(go test -race -timeout 20m ./... 2>&1); then
	pass "go test -race ./... ($(echo "$out" | grep -c '^ok') packages)"
else
	fail "go test -race ./..."
	echo "$out" | bash scripts/failing-tests
fi

echo
echo "=== fuses ==="

# Nothing is run on a developer's machine without a fuse, and a fuse nobody
# has seen blow is a wire. On 2026-12-22 a test binary run with nothing
# around it came to hold about 515 GiB before the machine gave out, while its
# resident size, which is what was being watched, said 36 GB. So a planted
# runaway is ended here by each fuse there is, as a child process, every time
# the gate runs.
#
# Every test binary of the module has one: each package's TestMain arms it
# (internal/testfuse), it reads the Go runtime's own account of what it has
# taken from the system, and it ends the binary at a ceiling, naming the
# tests that were running. The child is the test binary itself with a ceiling
# of 64 MiB and a test that allocates without end. Then every package that
# has tests is asked whether its binary is under the fuse, by a test that
# fails where no TestMain armed it; a package that has tests and no such test
# is one a runaway could start in.
out=$(go test ./internal/testfuse -count=1 -v -run '^(TestTheFuseStopsARunaway|TestTheFuseLeavesAloneWhatIsWithinItsCeiling|TestTheCeilingIsWhatTheEnvironmentSays)$' 2>&1)
if printf '%s\n' "$out" | has '^ok' && [ "$(printf '%s\n' "$out" | grep -c '^--- PASS: ')" = 3 ]; then
	tested=$(go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./... | grep -c .)
	out=$(go test ./... -count=1 -v -run '^TestTheFuseIsArmed$' 2>&1)
	armed=$(printf '%s\n' "$out" | grep -c '^--- PASS: TestTheFuseIsArmed')
	if [ "$tested" -gt 0 ] && [ "$armed" = "$tested" ] && ! printf '%s\n' "$out" | has '^FAIL'; then
		pass "fuse, test binaries: a planted runaway in a test binary is ended at its ceiling with the test's name, and the binary of each of the $tested packages that have tests is under it"
	else
		fail "fuse, test binaries: $tested packages have tests and $armed of their binaries are under the fuse: $(printf '%s\n' "$out" | grep -E '^(FAIL|ok .*no tests to run)' | head -3 | tr '\n\t' '  ' | cut -c1-200)"
		printf '%s\n' "$out" | bash scripts/failing-tests
	fi
else
	fail "fuse, test binaries: a planted runaway was not ended as it should be, or what is within the ceiling was"
	printf '%s\n' "$out" | bash scripts/failing-tests
fi

# What is not a test binary is run under scripts/fused: it runs a command in
# a process group of its own and adds up what the whole group holds, the
# footprint with compressed pages counted on macOS and the resident set with
# swap on Linux. The runaway writes to every page it takes, 16 MiB every five
# milliseconds, and stops by itself at 2 GiB, so that a fuse that does not
# work is a failed row and not a machine out of memory. The files this writes
# stay in a directory of their own for the system to clear: nothing here
# removes anything. The sleeps carry this script's process number, so that
# two gates on one machine do not see each other's.
fuse_bad=""
fuse_dir=$(mktemp -d "${TMPDIR:-/tmp}/go-jpeg2000-fuse.XXXXXX")
FUSED_REPORT= python3 scripts/fused --memory 256M --time 60 -- python3 -c '
import time
keep, held = [], 0
while held < 2048 << 20:
    b = bytearray(16 << 20); b[::4096] = bytes([1]) * (len(b) // 4096); keep.append(b); held += len(b)
    time.sleep(0.005)
print("the runaway came to its own end")' >"$fuse_dir/runaway.out" 2>"$fuse_dir/runaway.err"
st=$?
if [ "$st" != 125 ] || ! grep -q '^fused: memory: ' "$fuse_dir/runaway.err" || grep -q 'its own end' "$fuse_dir/runaway.out"; then
	fuse_bad="a runaway past a ceiling of 256 MiB ended with status $st: $(head -1 "$fuse_dir/runaway.err" | cut -c1-80)"
fi
if [ -z "$fuse_bad" ]; then
	# The time, and the children with the parent. A command past its time
	# is asked to end before it is killed, which is what lets the mutation
	# harness put back the source it has changed: this one leaves a file
	# when it is asked.
	FUSED_REPORT= python3 scripts/fused --memory 1G --time 2 -- bash -c "trap 'echo asked >\"$fuse_dir/asked\"; exit 0' TERM; sleep 31557.$$ & sleep 31558.$$ & wait" 2>"$fuse_dir/time.err"
	st=$?
	sleep 0.3
	if [ "$st" != 124 ] || ! grep -q '^fused: time: ' "$fuse_dir/time.err"; then
		fuse_bad="a command past a ceiling of 2 seconds ended with status $st"
	elif [ ! -s "$fuse_dir/asked" ]; then
		fuse_bad="a command past its time was killed without being asked to end"
	elif pgrep -f "sleep 3155[78]\.$$" >/dev/null 2>&1; then
		fuse_bad="the children of a command that was ended are still running"
	fi
fi
if [ -z "$fuse_bad" ]; then
	FUSED_REPORT= python3 scripts/fused --memory 1G --time 30 -- sh -c 'exit 7'
	[ $? = 7 ] || fuse_bad="a command's own status did not come through"
fi
if [ -z "$fuse_bad" ]; then
	# A fuse that is killed takes what it was watching with it. Whatever ends
	# a command by killing what it started, a timeout or a person, reaches
	# the fuse and not the command, which is in a group of its own; left
	# running, the command would be past every ceiling with nothing looking.
	FUSED_REPORT= python3 scripts/fused --memory 1G --time 120 -- bash -c "sleep 31561.$$ & sleep 31562.$$ & wait" 2>/dev/null &
	fuse_pid=$!
	sleep 1
	if ! pgrep -f "sleep 3156[12]\.$$" >/dev/null 2>&1; then
		fuse_bad="the command a fuse was given did not start"
	else
		kill -KILL "$fuse_pid" 2>/dev/null
		wait "$fuse_pid" 2>/dev/null
		sleep 0.5
		if pgrep -f "sleep 3156[12]\.$$" >/dev/null 2>&1; then
			fuse_bad="a command outlived the fuse that was killed over it"
			# Nothing else will end it now.
			pkill -f "sleep 3156[12]\.$$" 2>/dev/null
		fi
	fi
fi
if [ -z "$fuse_bad" ]; then
	pass "fuse, scripts: scripts/fused ends a runaway at its memory ceiling (status 125) and a command at its time (124), asking that one first, kills their children, passes a status through, and takes its command with it when it is killed"
else
	fail "fuse, scripts: $fuse_bad"
fi

# And everything goes through one or the other. This script is under
# scripts/fused, or it would have started itself there; so are the mutation
# harness and the inventory runner when they are run by themselves, which is
# asked of each here with nothing around it, and the coverage script, which
# is read. The ceilings are in one table, and the one CONTRIBUTING.md prints
# is that table.
fuse_bad=""
[[ "${FUSED:-}" =~ ^[0-9]+:[0-9]+$ ]] || fuse_bad="this script"
for s in "python3 scripts/mutation/run.py --check" "python3 scripts/capabilities.py --check"; do
	# shellcheck disable=SC2086
	out=$(env -u FUSED FUSED_REPORT=1 $s 2>&1)
	printf '%s\n' "$out" | has '^fused: .* reached .* under a ceiling of' || fuse_bad="$fuse_bad ${s#python3 }"
done
grep -q 'scripts/fused" --for coverage' scripts/coverage.sh || fuse_bad="$fuse_bad scripts/coverage.sh"
if [ -n "$fuse_bad" ]; then
	fail "fuse, everything through it: not under a fuse: $fuse_bad"
elif ! python3 scripts/fused --ceilings >"$fuse_dir/ceilings.txt" 2>&1; then
	fail "fuse, everything through it: scripts/fused --ceilings: $(head -1 "$fuse_dir/ceilings.txt" | cut -c1-120)"
elif ! awk '/^<!-- ceilings: the output of scripts\/fused --ceilings -->$/ {on = 1; next} on && /^```/ {n++; next} on && n == 1 {print} n == 2 {exit}' CONTRIBUTING.md | cmp -s - "$fuse_dir/ceilings.txt"; then
	fail "fuse, everything through it: the ceilings CONTRIBUTING.md prints are not the ones scripts/fused --ceilings prints"
else
	pass "fuse, everything through it: the gate (${FUSED%%:*} bytes, ${FUSED##*:} seconds), the mutation harness, the inventory runner and the coverage script start themselves under scripts/fused, at the ceilings CONTRIBUTING.md prints"
fi

echo
echo "=== coverage floor ==="
# Every package at or above 90% on its own tests. This is a floor, not a
# measure of the tests: see scripts/coverage.sh for what it does not say. It is
# checked because the README once claimed 91 to 100% for every package while
# one stood at 74%, and nothing here would have noticed.
if out=$(bash scripts/coverage.sh 2>&1); then
	pass "coverage: $(echo "$out" | tail -1 | sed 's/^coverage: //')"
else
	fail "coverage floor"
	echo "$out" | grep -vE '^(package|[^ ]+) +(coverage|[0-9.]+%)$' | head -70
fi

echo
echo "=== unreachable code ==="
# Nothing the public API cannot reach, nothing the library does not refer to
# and no struct field it does not read, except what scripts/deadcode-known.txt
# lists, and that list has to be exact. In December 2026 a third of the
# functions in the first release were found never to have had a caller,
# eleven months on. See scripts/deadcode.sh, which also says why it takes
# three passes. The analyser is fetched and built on first use; if that
# cannot be done the check is a gap, not a pass.
if out=$(bash scripts/deadcode.sh 2>&1); then
	pass "$(echo "$out" | tail -1)"
elif echo "$out" | has 'could not build'; then
	gap "unreachable code: the analyser could not be built ($(echo "$out" | sed -n 2p | cut -c1-70))"
else
	fail "unreachable code"
	echo "$out" | head -20
fi

echo
echo "=== documents ==="
# What the documents point at has to exist, and the conformance count they
# state has to be the one the conformance test holds. See scripts/checkdocs.py.
if out=$(python3 scripts/checkdocs.py 2>&1); then
	pass "$(echo "$out" | tail -1)"
else
	fail "documents: $(echo "$out" | tail -1 | sed 's/^checkdocs: //')"
	echo "$out" | head -20
fi
# Its rules on defects, Go blocks and what holds each bullet, on texts planted
# for them: a fixed defect, a block that does not build and a bullet nothing
# holds are reported, and what is right is not.
if out=$(python3 scripts/checkdocs.py --self-test 2>&1); then
	pass "$(echo "$out" | tail -1)"
else
	fail "documents: their check does not fail on what is planted for it"
	echo "$out" | head -20
fi

# The defect register: one record a defect under defects/, and DEFECTS.md
# generated from them. A record that is fixed, refused or held names the test
# that holds it and the commit that did it, and both have to exist: the test
# in the tree, the commit behind HEAD. See scripts/defects.py. The history is
# what a shallow clone does not have, so there that half is a gap; CI's gate
# job fetches all of it.
out=$(STRICT=0 python3 scripts/defects.py --check 2>&1)
defrc=$?
if echo "$out" | has '^gap: '; then
	gap "defect register: $(echo "$out" | sed -n 's/^gap: //p')"
fi
if [ "$defrc" -eq 0 ]; then
	pass "$(echo "$out" | tail -1)"
else
	fail "defect register: a record does not hold together, or DEFECTS.md is not what the records generate"
	echo "$out" | grep '^FAIL: ' | head -20
fi
# The same check on a register made for it, with one fault planted at a time:
# a test that does not exist, a stale DEFECTS.md, a fix rebased away. A check
# that passes those is not a check.
if out=$(python3 scripts/defects.py --self-test 2>&1); then
	pass "$(echo "$out" | tail -1)"
else
	fail "defect register: its check does not fail on a planted fault"
	echo "$out" | head -20
fi

echo
echo "=== public API ==="
# Nothing exported is removed or changed in v1. scripts/apicompat.sh has the
# pinned gorelease compare the tree with the newest release tag; an addition
# passes. It needs the tags and the module proxy, so without them it is a
# gap. Then the same check on a copy with one exported name taken away.
out=$(bash scripts/apicompat.sh 2>&1)
case $? in
0) pass "$(printf '%s\n' "$out" | tail -1)" ;;
3) gap "public API: $(printf '%s\n' "$out" | tail -1 | sed 's/^apicompat: //')" ;;
*)
	fail "public API: an exported name was removed or changed"
	printf '%s\n' "$out" | head -20
	;;
esac
out=$(bash scripts/apicompat.sh --self-test 2>&1)
case $? in
0) pass "$(printf '%s\n' "$out" | tail -1)" ;;
3) gap "public API, its check: $(printf '%s\n' "$out" | tail -1 | sed 's/^apicompat: //')" ;;
*)
	fail "public API: its check does not fail on a planted removal"
	printf '%s\n' "$out" | head -5
	;;
esac

echo
echo "=== external oracles ==="

WORK=$(mktemp -d "${TMPDIR:-/tmp}/go-jpeg2000-validate.XXXXXX")
trap 'rm -rf "$WORK"' EXIT

have() { command -v "$1" >/dev/null 2>&1; }

# Which oracles the results below are statements about. CI builds the pinned
# releases (scripts/build-oracles.sh). Locally it is whatever is installed, and
# a different release is not a failure, but it is the first thing to rule out
# when a result here differs from CI's. OpenJPH's tools do not report their
# version, so its release is known only when scripts/build-oracles.sh built it
# and left a record beside it.
if have opj_compress; then
	pinned=$(bash scripts/build-oracles.sh --versions | sed -n 's/^openjpeg //p')
	opjv=$(opj_compress -h 2>&1 | sed -n 's/.*openjp2 library v\([0-9.]*[0-9]\).*/\1/p')
	if [ "$opjv" = "$pinned" ]; then
		note "OpenJPEG $opjv, the pinned release, at $(command -v opj_compress)"
	else
		note "OpenJPEG ${opjv:-of an unknown version} at $(command -v opj_compress); CI runs $pinned"
	fi
fi
if have ojph_compress; then
	built=$(dirname "$(command -v ojph_compress)")/../oracle-versions
	ojphv=$(sed -n 's/^openjph \([0-9.]*\).*/\1/p' "$built" 2>/dev/null)
	note "OpenJPH ${ojphv:-of a release its tools do not report} at $(command -v ojph_compress)"
fi

# Source rasters both oracles read back. Written once so the Part 1 checks still
# run when OpenJPH is absent.
python3 - "$WORK/src.pgm" "$WORK/src32.pgm" <<'PYEOF'
import sys
for path, n in ((sys.argv[1], 8), (sys.argv[2], 32)):
    px = bytes([20 + ((x*13 + y*3) % 200) for y in range(n) for x in range(n)])
    open(path, 'wb').write(b'P5\n%d %d\n255\n' % (n, n) + px)
PYEOF

# Float source rasters, in the one format either oracle carries binary32 on.
#
# The content is deliberately hostile: both zeros, both infinities, NaNs
# including the all-ones pattern, the smallest and largest denormals, FLT_MAX
# and a spread of exponents and signs. Small positive integers are what hid the
# 32-bit overflow on this path -- they occupy a handful of magnitude bits, so no
# coefficient ever needed the 33rd.
python3 - "$WORK/src.pfm" "$WORK/src3.pfm" "$WORK/srcb.pfm" <<'PYEOF'
import struct, sys

N = 32
SPECIAL = [0x00000000, 0x80000000, 0x7f800000, 0xff800000, 0x7fc00000,
           0xffc00000, 0x7fffffff, 0xffffffff, 0x00000001, 0x80000001,
           0x007fffff, 0x807fffff, 0x7f7fffff, 0xff7fffff, 0x3f800000,
           0xbf800000]

def bits(i, c):
    if i < len(SPECIAL):
        return SPECIAL[i]
    s = (i * 1664525 + c * 1013904223 + 22695477) & 0xFFFFFFFF
    s = (s * 1664525 + 1013904223) & 0xFFFFFFFF
    return s ^ (s >> 15)

for path, nc in ((sys.argv[1], 1), (sys.argv[2], 3)):
    out = [b'PF\n' if nc == 3 else b'Pf\n', b'%d %d\n-1.0\n' % (N, N)]
    for row in range(N):
        y = N - 1 - row
        for x in range(N):
            for c in range(nc):
                out.append(struct.pack('<I', bits(y * N + x, c)))
    open(path, 'wb').write(b''.join(out))

# The same content with every magnitude held under 2^30.
#
# It exists for the reduced-resolution checks and nowhere else. A reduced
# decode returns an LL band, whose coefficients are a lowpass of the NLT words
# rather than the words themselves, so content using the extremes of that word
# produces coefficients with no float bit pattern to map back to. That is not a
# resolution the format defines an answer for, and comparing two decoders'
# handling of it measures which way each overflows. Bounding the magnitudes
# keeps every coefficient representable at every level, so the comparison is
# about the decode. The unbounded fixture is still used, to check that such a
# coefficient comes back as the nearest finite value.
out = [b'Pf\n', b'%d %d\n-1.0\n' % (N, N)]
for row in range(N):
    y = N - 1 - row
    for x in range(N):
        b = bits(y * N + x, 0)
        out.append(struct.pack('<I', (b & 0x80000000) | (b & 0x3FFFFFFF)))
open(sys.argv[3], 'wb').write(b''.join(out))
PYEOF

# Compare a decoded PGM/PPM against the reference raster, tolerating the
# comment line opj_decompress writes into its header. Prints "exact" or a
# description of the difference.
cmp_raster() {
	python3 - "$1" "$2" <<'PYEOF'
import sys

def rd(p):
    d = open(p, 'rb').read()
    i, t = 0, []
    while len(t) < 4:
        while d[i:i+1] in b' \n\t\r':
            i += 1
        if d[i:i+1] == b'#':
            while d[i:i+1] != b'\n':
                i += 1
            continue
        s = i
        while d[i:i+1] not in b' \n\t\r':
            i += 1
        t.append(d[s:i])
    return t, d[i+1:]

ta, a = rd(sys.argv[1])
tb, b = rd(sys.argv[2])
if ta[0] != tb[0]:
    print("format %s where the reference raster is %s" % (ta[0].decode(), tb[0].decode()))
    sys.exit(1)
if ta[3] != tb[3]:
    print("maxval %s where the reference raster says %s" % (ta[3].decode(), tb[3].decode()))
    sys.exit(1)
if len(a) != len(b):
    print("raster %d bytes vs %d" % (len(a), len(b)))
    sys.exit(1)
n = sum(1 for x, y in zip(a, b) if x != y)
if n:
    print("%d/%d samples differ, max delta %d"
          % (n, len(b), max(abs(x - y) for x, y in zip(a, b))))
    sys.exit(1)
print("exact")
PYEOF
}

if ! have ojph_compress || ! have ojph_expand; then
	gap "OpenJPH not installed; HTJ2K interoperability unchecked"
else

	# Build the probe that writes a codestream through the public API.
	cat >"$WORK/enc.go" <<'GOEOF'
//go:build ignore

package main

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"strconv"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

func main() {
	size, _ := strconv.Atoi(os.Args[2])
	nres, _ := strconv.Atoi(os.Args[3])
	tile := 0
	if len(os.Args) > 4 {
		tile, _ = strconv.Atoi(os.Args[4])
	}
	img := image.NewGray(image.Rect(0, 0, size, size))
	raw := make([]byte, size*size)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			v := uint8(20 + ((x*13 + y*3) % 200))
			img.Set(x, y, color.Gray{Y: v})
			raw[y*size+x] = v
		}
	}
	f, err := os.Create(os.Args[1])
	if err != nil {
		panic(err)
	}
	defer f.Close()
	opts := &jp2.Options{
		HighThroughput: true, Lossless: true,
		Format: jp2.FormatJ2K, NumResolutions: nres,
	}
	if tile > 0 {
		opts.TileSize = image.Point{X: tile, Y: tile}
	}
	if err := jp2.Encode(f, img, opts); err != nil {
		fmt.Fprintln(os.Stderr, "encode:", err)
		os.Exit(1)
	}
	ref, _ := os.Create(os.Args[1] + ".pgm")
	fmt.Fprintf(ref, "P5\n%d %d\n255\n", size, size)
	ref.Write(raw)
	ref.Close()
}
GOEOF

	# Compare a decoded PGM against the reference raster.
	cmp_pgm() {
		python3 - "$1" "$2" <<'PYEOF'
import sys
def rd(p):
    d=open(p,'rb').read(); i=0; t=[]
    while len(t)<4:
        while d[i] in b' \n\t\r': i+=1
        s=i
        while d[i] not in b' \n\t\r': i+=1
        t.append(d[s:i])
    return d[i+1:]
a=rd(sys.argv[1]); b=rd(sys.argv[2])
n=sum(1 for x,y in zip(a,b) if x!=y)
print(f"{n}/{len(b)}")
sys.exit(0 if n==0 and len(a)==len(b) else 1)
PYEOF
	}

	# WRITE side: does the HTJ2K reference read what we produce, exactly?
	# Every resolution count from 1 (no wavelet levels) to 4 (three levels of
	# decomposition) is asserted: the forward 5/3 pass order only shows up
	# above zero levels, and it grows worse with each further level.
	for size in 32 64 128 200; do
		for nres in 1 2 3 4; do
			f="$WORK/w_${size}_$nres.j2c"
			if ! go run "$WORK/enc.go" "$f" "$size" "$nres" >/dev/null 2>&1; then
				fail "write ${size}px ${nres} resolutions: our encoder failed"
				continue
			fi
			if ! ojph_expand -i "$f" -o "$WORK/w_${size}_$nres.out.pgm" >/dev/null 2>&1; then
				fail "write ${size}px ${nres} resolutions: OpenJPH refused our codestream"
				continue
			fi
			if d=$(cmp_pgm "$WORK/w_${size}_$nres.out.pgm" "$f.pgm"); then
				pass "write ${size}px ${nres} resolutions HTJ2K: OpenJPH decodes it exactly ($d differ)"
			else
				fail "write ${size}px ${nres} resolutions HTJ2K: OpenJPH decoded $d samples differently"
			fi
		done
	done


	# WRITE side, irreversible 9/7. Two things are asserted: that OpenJPH
	# accepts the file at all — it refuses a QCD that declares scalar derived
	# quantization, which is what this encoder used to emit — and that the
	# samples it reconstructs are inside the error the step sizes imply.
	#
	# That tolerance is derived, not fitted. It is computed from the QCD marker
	# in the file under test: Σ_b Δ_b·A_b, where Δ_b = 2^(R_b − ε_b)(1 + μ_b/2^11)
	# is Equation E-3 read straight out of the marker and A_b is the peak L1
	# synthesis gain of the subband, so nothing about the measurement enters it.
	cat >"$WORK/enclossy.go" <<'GOEOF'
//go:build ignore

package main

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"strconv"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

func main() {
	size, _ := strconv.Atoi(os.Args[2])
	nres, _ := strconv.Atoi(os.Args[3])
	quality, _ := strconv.Atoi(os.Args[4])
	img := image.NewGray(image.Rect(0, 0, size, size))
	raw := make([]byte, size*size)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			v := uint8((20 + ((x*13+y*3)%200) + ((x^y)%2)*70) % 256)
			img.Set(x, y, color.Gray{Y: v})
			raw[y*size+x] = v
		}
	}
	f, err := os.Create(os.Args[1])
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := jp2.Encode(f, img, &jp2.Options{
		HighThroughput: true, Lossless: false, Quality: quality,
		Format: jp2.FormatJ2K, NumResolutions: nres,
	}); err != nil {
		fmt.Fprintln(os.Stderr, "encode:", err)
		os.Exit(1)
	}
	ref, _ := os.Create(os.Args[1] + ".pgm")
	fmt.Fprintf(ref, "P5\n%d %d\n255\n", size, size)
	ref.Write(raw)
	ref.Close()
}
GOEOF

	#
	# That bound grows with the steps, so it cannot say that they are too large.
	# The error is therefore held as well to what the Quality asked for allows:
	# half a count at 8 bits and 100, doubling every ten points down.
	#
	# Prints "<max sample error> <bound> <budget>" and exits non-zero if the
	# error is outside either.
	lossy_check() {
		python3 - "$1" "$2" "$3" "$4" <<'PYEOF'
import struct, sys

def rd(p):
    d = open(p, 'rb').read(); i = 0; t = []
    while len(t) < 4:
        while d[i] in b' \n\t\r': i += 1
        s = i
        while d[i] not in b' \n\t\r': i += 1
        t.append(d[s:i])
    return d[i+1:]

# Peak L1 synthesis gains of the 9/7 filter bank, with the factor of two per
# filtered dimension that period-symmetric extension can add.
def lo(n): return 1.0 if n <= 0 else 2.0 * 1.4 * 2.0 ** n
def hi(n): return 1.0 if n <= 0 else 2.0 * 0.7 * 2.0 ** n
def gain(numres, res, detail):
    if res == 0: return lo(numres - 1) ** 2
    d = numres - res
    return hi(d) * lo(d) if detail in (0, 1) else hi(d) * hi(d)

d = open(sys.argv[1], 'rb').read()
i, prec, decomps, wav, steps = 2, None, None, None, None
while i < len(d) - 3:
    m = struct.unpack('>H', d[i:i+2])[0]
    if m in (0xff93, 0xffd9, 0xff90): break
    L = struct.unpack('>H', d[i+2:i+4])[0]
    seg = d[i+4:i+2+L]
    if m == 0xff51:
        ncomp = struct.unpack('>H', seg[34:36])[0]
        prec = max((seg[36+3*c] & 0x7f) + 1 for c in range(ncomp))
    elif m == 0xff52:
        decomps, wav = seg[5], seg[9]
    elif m == 0xff5c:
        if seg[0] & 0x1f != 2:
            print("QCD style %d, want 2 (scalar expounded)" % (seg[0] & 0x1f))
            sys.exit(2)
        steps = [struct.unpack('>H', seg[1+2*k:3+2*k])[0]
                 for k in range((len(seg)-1)//2)]
    i += 2 + L
numres = decomps + 1
bound = 0.0
for res in range(numres):
    for detail in range(1 if res == 0 else 3):
        idx = 0 if res == 0 else 1 + (res-1)*3 + detail
        v = steps[idx]
        g = 0 if res == 0 else (2 if detail == 2 else 1)
        delta = (1 + (v & 0x7ff)/2048.0) * 2.0 ** (prec + g - (v >> 11))
        bound += delta * gain(numres, res, detail)
a, b = rd(sys.argv[2]), rd(sys.argv[3])
if len(a) != len(b):
    print("raster length %d vs %d" % (len(a), len(b)))
    sys.exit(2)
err = max(abs(x - y) for x, y in zip(a, b))
budget = max(0.5, 0.5 * 2.0 ** (prec - 8) * 2.0 ** ((100 - int(sys.argv[4])) / 10.0))
print("%d %.3f %.3f" % (err, bound, budget))
sys.exit(0 if err <= min(bound, budget) + 0.5 else 1)
PYEOF
	}

	for size in 32 64 127; do
		for nres in 1 3 5; do
			for q in 100 75 40; do
				f="$WORK/l_${size}_${nres}_$q.j2c"
				if ! go run "$WORK/enclossy.go" "$f" "$size" "$nres" "$q" >/dev/null 2>&1; then
					fail "lossy ${size}px ${nres} res q$q: our encoder failed"
					continue
				fi
				if ! ojph_expand -i "$f" -o "$f.out.pgm" >"$WORK/l.err" 2>&1; then
					fail "lossy ${size}px ${nres} res q$q: OpenJPH refused our codestream: $(head -1 "$WORK/l.err")"
					continue
				fi
				if out=$(lossy_check "$f" "$f.pgm" "$f.out.pgm" "$q"); then
					read -r worst bound budget <<<"$out"
					pass "lossy 9/7 ${size}px ${nres} res q$q: OpenJPH decodes within the QCD's own bound and the Quality's budget (max error $worst of $bound and $budget)"
				else
					fail "lossy 9/7 ${size}px ${nres} res q$q: $out"
				fi
			done
		done
	done

	# At quality 100 the step sizes are sized for half a sample of error, so a
	# decoder that rounds to an integer has to return the source exactly.
	for size in 32 64 127; do
		for nres in 1 3 5; do
			f="$WORK/l_${size}_${nres}_100.j2c"
			[ -f "$f.out.pgm" ] || continue
			if d=$(cmp_pgm "$f.out.pgm" "$f.pgm"); then
				pass "lossy 9/7 ${size}px ${nres} res q100: OpenJPH decodes it exactly ($d differ)"
			else
				fail "lossy 9/7 ${size}px ${nres} res q100: OpenJPH decoded $d samples differently"
			fi
		done
	done

	# Sizes whose subbands come out with an odd width still fail, for a reason
	# that is not the wavelet: the forward transform matches Annex F and the
	# OpenJPH coefficient fixtures at these geometries (see
	# internal/dwt/conformance_test.go), so the divergence is downstream.
	for size in 17 25; do
		f="$WORK/odd_$size.j2c"
		if ! go run "$WORK/enc.go" "$f" "$size" 2 >/dev/null 2>&1; then
			gap "write ${size}px 2 resolutions: our encoder failed"
			continue
		fi
		if ! ojph_expand -i "$f" -o "$WORK/odd_$size.out.pgm" >/dev/null 2>&1; then
			gap "write ${size}px 2 resolutions: OpenJPH refused our codestream (odd subband width)"
			continue
		fi
		d=$(cmp_pgm "$WORK/odd_$size.out.pgm" "$f.pgm" || true)
		if [ "${d%%/*}" = "0" ]; then
			pass "write ${size}px 2 resolutions: OpenJPH decodes it exactly"
		else
			gap "write ${size}px 2 resolutions: OpenJPH differs on $d samples (odd subband width, not the DWT)"
		fi
	done

	# WRITE side, tiled. A tiled image is one tile-part per tile, each coded at
	# its own absolute origin, and the tile sizes below are chosen to exercise
	# both cases: 16 and 32 divide 64 evenly, while 20, 24 and 13 leave a short
	# last row and column, and 20 and 13 put whole tiles at origins that are
	# odd once halved, which splits their subbands the other way round.
	for tile in 16 32 20 24 13; do
		f="$WORK/t_$tile.j2c"
		if ! go run "$WORK/enc.go" "$f" 64 3 "$tile" >/dev/null 2>&1; then
			fail "write 64px in ${tile}x${tile} tiles: our encoder failed"
			continue
		fi
		if ! ojph_expand -i "$f" -o "$WORK/t_$tile.out.pgm" >/dev/null 2>&1; then
			fail "write 64px in ${tile}x${tile} tiles: OpenJPH refused our codestream"
			continue
		fi
		if d=$(cmp_pgm "$WORK/t_$tile.out.pgm" "$f.pgm"); then
			pass "write 64px in ${tile}x${tile} tiles: OpenJPH decodes it exactly ($d differ)"
		else
			fail "write 64px in ${tile}x${tile} tiles: OpenJPH decoded $d samples differently"
		fi
	done

	# READ side: do we read what the reference produces, exactly?
	for src in src src32; do
		for nd in 0 1 2 3; do
			f="$WORK/r_${src}_$nd.j2c"
			if ! ojph_compress -i "$WORK/$src.pgm" -o "$f" \
				-num_decomps "$nd" -reversible true >/dev/null 2>&1; then
				gap "read $src: OpenJPH could not produce a -num_decomps $nd fixture"
				continue
			fi
			# Control: the oracle must round-trip its own output, or it proves nothing.
			ojph_expand -i "$f" -o "$WORK/r_${src}_$nd.ctl.pgm" >/dev/null 2>&1
			if ! cmp -s "$WORK/r_${src}_$nd.ctl.pgm" "$WORK/$src.pgm"; then
				gap "read $src -num_decomps $nd: oracle control failed, measurement would be meaningless"
				continue
			fi
			out=$(go run ./scripts/decodecmp "$f" "$WORK/$src.pgm" 2>&1)
			if [ "$out" = "0" ]; then
				pass "read HTJ2K $src -num_decomps $nd: we decode OpenJPH's codestream exactly"
			else
				fail "read HTJ2K $src -num_decomps $nd: $out samples differ"
			fi
		done
	done

	# READ side, 16-bit. Every read check above is 8-bit, which is how this
	# decoder returned each 16-bit sample above 32768 off by one — the rescale
	# to image.Gray16 wrapped in int32 — while the gate stayed green. The
	# fixture's samples cover the whole 16-bit range, and the comparison is at
	# full width: the top byte alone would hide an off-by-one.
	if python3 scripts/mkpgm.py "$WORK/src16.pgm" 64 48 11 65535 >/dev/null 2>&1; then
		for nd in 0 3; do
			f="$WORK/r16_$nd.j2c"
			if ! ojph_compress -i "$WORK/src16.pgm" -o "$f" \
				-num_decomps "$nd" -reversible true >/dev/null 2>&1; then
				gap "read HTJ2K 16-bit -num_decomps $nd: OpenJPH could not produce a fixture"
				continue
			fi
			ojph_expand -i "$f" -o "$WORK/r16_$nd.ctl.pgm" >/dev/null 2>&1
			if ! cmp -s "$WORK/r16_$nd.ctl.pgm" "$WORK/src16.pgm"; then
				gap "read HTJ2K 16-bit -num_decomps $nd: oracle control failed, measurement would be meaningless"
				continue
			fi
			out=$(go run ./scripts/decodecmp "$f" "$WORK/src16.pgm" 2>&1)
			if [ "$out" = "0" ]; then
				pass "read HTJ2K 16-bit full range -num_decomps $nd: we decode OpenJPH's codestream exactly"
			else
				fail "read HTJ2K 16-bit full range -num_decomps $nd: $out samples differ"
			fi
		done
	else
		gap "read HTJ2K 16-bit: could not build the fixture"
	fi

	# READ side, tiled: the same geometry from the other direction. src32 is
	# 32x32, so 12 and 13 leave a short last tile and put tiles at odd origins.
	for tile in 8 16 12 13; do
		f="$WORK/rt_$tile.j2c"
		if ! ojph_compress -i "$WORK/src32.pgm" -o "$f" \
			-tile_size "{$tile,$tile}" -num_decomps 2 -reversible true >/dev/null 2>&1; then
			gap "read HTJ2K ${tile}x${tile} tiles: OpenJPH could not produce a fixture"
			continue
		fi
		ojph_expand -i "$f" -o "$WORK/rt_$tile.ctl.pgm" >/dev/null 2>&1
		if ! cmp -s "$WORK/rt_$tile.ctl.pgm" "$WORK/src32.pgm"; then
			gap "read HTJ2K ${tile}x${tile} tiles: oracle control failed, measurement would be meaningless"
			continue
		fi
		out=$(go run ./scripts/decodecmp "$f" "$WORK/src32.pgm" 2>&1)
		if [ "$out" = "0" ]; then
			pass "read HTJ2K ${tile}x${tile} tiles: we decode OpenJPH's codestream exactly"
		else
			fail "read HTJ2K ${tile}x${tile} tiles: $out samples differ"
		fi
	done

	# READ side, one tile-part per resolution. This decoder used to take only
	# the first tile-part of each tile, so OpenJPH's "-tileparts R" decoded to
	# the right dimensions holding the lowest resolution alone. The index has
	# to see the packets as the same packets whichever way the tile is split,
	# so it is compared against the index of the unsplit codestream.
	cat >"$WORK/idxcmp.go" <<'GOEOF'
//go:build ignore

package main

// idxcmp <a.j2c> <b.j2c>: prints "same" when BuildPacketIndex finds the same
// packets, in the same order and with the same bytes, in both codestreams.

import (
	"bytes"
	"fmt"
	"os"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

func main() {
	var idx [2]*jp2.PacketIndex
	for i := range idx {
		cs, err := os.ReadFile(os.Args[1+i])
		if err == nil {
			idx[i], err = jp2.BuildPacketIndex(cs)
		}
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
	}
	a, b := idx[0].AllAddresses(), idx[1].AllAddresses()
	if len(a) != len(b) {
		fmt.Printf("%d packets against %d\n", len(b), len(a))
		os.Exit(1)
	}
	for i := range a {
		pa, _ := idx[0].GetPacket(a[i])
		pb, errb := idx[1].GetPacket(b[i])
		if a[i] != b[i] || errb != nil || !bytes.Equal(pa, pb) {
			fmt.Printf("packet %d (%+v) differs\n", i, b[i])
			os.Exit(1)
		}
	}
	fmt.Printf("same %d packets\n", len(a))
}
GOEOF
	for src in src src32; do
		f="$WORK/rtp_$src.j2c"
		if ! ojph_compress -i "$WORK/$src.pgm" -o "$f" -num_decomps 3 -reversible true \
			-prog_order RPCL -tileparts R -tlm_marker true >/dev/null 2>&1 ||
			! ojph_compress -i "$WORK/$src.pgm" -o "$f.whole.j2c" -num_decomps 3 -reversible true \
				-prog_order RPCL >/dev/null 2>&1; then
			gap "read HTJ2K $src -tileparts R: OpenJPH could not produce a fixture"
			continue
		fi
		ojph_expand -i "$f" -o "$f.ctl.pgm" >/dev/null 2>&1
		if ! cmp -s "$f.ctl.pgm" "$WORK/$src.pgm"; then
			gap "read HTJ2K $src -tileparts R: oracle control failed, measurement would be meaningless"
			continue
		fi
		out=$(go run ./scripts/decodecmp "$f" "$WORK/$src.pgm" 2>&1)
		if [ "$out" != "0" ]; then
			fail "read HTJ2K $src -tileparts R: $out samples differ"
			continue
		fi
		if ! same=$(go run "$WORK/idxcmp.go" "$f.whole.j2c" "$f" 2>&1); then
			fail "read HTJ2K $src -tileparts R: the packet index differs from the unsplit codestream's: $same"
			continue
		fi
		pass "read HTJ2K $src -tileparts R -tlm_marker true: we decode OpenJPH's codestream exactly and index the $same"
	done

	# The same from OpenJPH with empty tile-parts in it: 101x101 in 50x50
	# tiles at six resolutions, where it writes six tile-parts for every tile
	# and fifteen of them hold no data. A reader that drops an empty tile-part
	# from its count takes the next one for the wrong resolution.
	f="$WORK/rtp_empty.j2c"
	if ! python3 scripts/mkpgm.py "$WORK/src101.pgm" 101 101 5 >/dev/null 2>&1 ||
		! ojph_compress -i "$WORK/src101.pgm" -o "$f" -num_decomps 5 -reversible true \
			-prog_order RPCL -tile_size '{50,50}' -tileparts R -tlm_marker true >/dev/null 2>&1; then
		gap "read HTJ2K empty tile-parts: OpenJPH could not produce a fixture"
	else
		ojph_expand -i "$f" -o "$f.ctl.pgm" >/dev/null 2>&1
		if ! cmp -s "$f.ctl.pgm" "$WORK/src101.pgm"; then
			gap "read HTJ2K empty tile-parts: oracle control failed, measurement would be meaningless"
		else
			out=$(go run ./scripts/decodecmp "$f" "$WORK/src101.pgm" 2>&1)
			if [ "$out" = "0" ]; then
				pass "read HTJ2K -tileparts R with empty tile-parts: we decode OpenJPH's codestream exactly"
			else
				fail "read HTJ2K -tileparts R with empty tile-parts: $out samples differ"
			fi
		fi
	fi

	# READ side, binary32. This is the direction the capability matrix cannot
	# cover, and until it was checked no OpenJPH float codestream could be read
	# at all: the reference writes Cnlt = 0xFFFF, the "all components" form, and
	# this parser rejected it as an out-of-range component index.
	#
	# The decomposition counts matter more here than on the integer path. Each
	# level widens the coefficients, and the codestream signals that width in
	# QCD as guard bits and exponents; a decoder that ignores it, or that holds
	# the coefficients in a word too narrow for it, reconstructs samples that
	# are shifted rather than obviously wrong.
	for src in src src3; do
		for nd in 0 1 2 3 5; do
			f="$WORK/fr_${src}_$nd.j2c"
			if ! ojph_compress -i "$WORK/$src.pfm" -o "$f" \
				-num_decomps "$nd" -reversible true >/dev/null 2>&1; then
				gap "read float $src -num_decomps $nd: OpenJPH could not produce a fixture"
				continue
			fi
			# Control: the oracle must round-trip its own output bit for bit,
			# or the comparison below says nothing about this library.
			#
			# One of these controls is expected to fail, and it is the reason
			# the control exists. At zero decomposition levels ojph_compress
			# signals Mb = 31 for a signed 32-bit component, and the float bit
			# pattern 0xFFFFFFFF becomes -2^31 under the NLT Type 3 point
			# transform, which needs 32. OpenJPH loses exactly that one sample
			# out of 1024 from its own file. This encoder measures the
			# transformed coefficients rather than assuming the nominal value,
			# signals 32, and OpenJPH reads it back exactly -- which the write
			# side below asserts.
			if ! ojph_expand -i "$f" -o "$f.ctl.pfm" >/dev/null 2>&1; then
				gap "read float $src -num_decomps $nd: the oracle could not read its own codestream"
				continue
			fi
			if ! out=$(go run ./scripts/floatpfm dec "$f" "$f.ours.pfm" 2>&1); then
				fail "read float $src -num_decomps $nd: $out"
				continue
			fi

			# What is asserted is that we read OpenJPH's codestream the way
			# OpenJPH reads it. That is the claim worth making, and unlike
			# "we recover the original samples" it does not require the
			# oracle's own round trip to be lossless.
			#
			# The distinction is not hypothetical. At zero decomposition levels
			# ojph_compress signals Mb = 31 for a signed 32-bit component,
			# while the float bit pattern 0xFFFFFFFF becomes -2^31 under the
			# NLT Type 3 point transform and needs 32. OpenJPH loses exactly
			# that one sample of 1024 from its own file. Comparing against the
			# source would blame this library for the oracle's lost sample and
			# so had to be skipped; comparing against the oracle's own reading
			# measures the thing that matters and passes.
			if out=$(go run ./scripts/floatpfm cmp "$f.ctl.pfm" "$f.ours.pfm"); then
				if go run ./scripts/floatpfm cmp "$WORK/$src.pfm" "$f.ctl.pfm" >/dev/null 2>&1; then
					pass "read float binary32 $src -num_decomps $nd: we decode OpenJPH's codestream exactly, and it round-trips the source"
				else
					pass "read float binary32 $src -num_decomps $nd: we decode OpenJPH's codestream exactly as OpenJPH does (its own round trip is lossy here; see the write check below)"
				fi
			else
				fail "read float binary32 $src -num_decomps $nd: we and OpenJPH disagree about its own codestream: $out"
			fi
		done
	done

	# READ side, binary32, tiled: the geometry and the widened coefficients at
	# once. 12 and 13 leave a short last tile and put whole tiles at origins
	# that are odd once halved.
	for tile in 8 16 12 13; do
		f="$WORK/frt_$tile.j2c"
		if ! ojph_compress -i "$WORK/src.pfm" -o "$f" \
			-tile_size "{$tile,$tile}" -num_decomps 2 -reversible true >/dev/null 2>&1; then
			gap "read float ${tile}x${tile} tiles: OpenJPH could not produce a fixture"
			continue
		fi
		if ! ojph_expand -i "$f" -o "$f.ctl.pfm" >/dev/null 2>&1 ||
			! go run ./scripts/floatpfm cmp "$WORK/src.pfm" "$f.ctl.pfm" >/dev/null 2>&1; then
			gap "read float ${tile}x${tile} tiles: oracle control failed, measurement would be meaningless"
			continue
		fi
		if ! out=$(go run ./scripts/floatpfm dec "$f" "$f.ours.pfm" 2>&1); then
			fail "read float ${tile}x${tile} tiles: $out"
			continue
		fi
		if out=$(go run ./scripts/floatpfm cmp "$WORK/src.pfm" "$f.ours.pfm"); then
			pass "read float binary32 ${tile}x${tile} tiles: we decode OpenJPH's codestream exactly"
		else
			fail "read float binary32 ${tile}x${tile} tiles: $out"
		fi
	done

	# WRITE side, binary32, round-tripped through the oracle at every
	# resolution count and a tile grid. The capability matrix covers a subset;
	# this widens it, because the magnitude budget a subband needs grows with
	# the decomposition level and it is that budget the codestream must signal.
	for src in src src3; do
		for nres in 1 2 3 5 6; do
			f="$WORK/fw_${src}_$nres.j2c"
			if ! out=$(go run ./scripts/floatpfm enc "$WORK/$src.pfm" "$f" "$nres" 2>&1); then
				fail "write float $src $nres resolutions: our encoder failed: $out"
				continue
			fi
			if ! err=$(ojph_expand -i "$f" -o "$f.out.pfm" 2>&1); then
				fail "write float $src $nres resolutions: OpenJPH refused our codestream: $(echo "$err" | grep -oE 'ojph error.*' | head -1 | cut -c1-70)"
				continue
			fi
			if out=$(go run ./scripts/floatpfm cmp "$WORK/$src.pfm" "$f.out.pfm"); then
				pass "write float binary32 $src $nres resolutions: OpenJPH decodes it exactly"
			else
				fail "write float binary32 $src $nres resolutions: $out"
			fi
		done
	done
	for tile in 8 16 12 13; do
		f="$WORK/fwt_$tile.j2c"
		if ! out=$(go run ./scripts/floatpfm enc "$WORK/src.pfm" "$f" 3 "$tile" 2>&1); then
			fail "write float ${tile}x${tile} tiles: our encoder failed: $out"
			continue
		fi
		if ! err=$(ojph_expand -i "$f" -o "$f.out.pfm" 2>&1); then
			fail "write float ${tile}x${tile} tiles: OpenJPH refused our codestream: $(echo "$err" | grep -oE 'ojph error.*' | head -1 | cut -c1-70)"
			continue
		fi
		if out=$(go run ./scripts/floatpfm cmp "$WORK/src.pfm" "$f.out.pfm"); then
			pass "write float binary32 ${tile}x${tile} tiles: OpenJPH decodes it exactly"
		else
			fail "write float binary32 ${tile}x${tile} tiles: $out"
		fi
	done
fi

if ! have opj_compress; then
	gap "OpenJPEG not installed; Part 1 interoperability unchecked"
else
	# WRITE side, Part 1 MQ: does the Part 1 reference read what we produce,
	# exactly? This is the direction that was unreachable until the encoder
	# emitted conforming packets for the MQ block coder -- it wrote a private
	# container instead, which nothing outside this repository can parse.
	#
	# The probe drives the public API, so what is measured is what a caller
	# gets: HighThroughput unset is Part 1, and the same entry point carries
	# tiles, quality layers, 16-bit samples and three components.
	cat >"$WORK/p1enc.go" <<'GOEOF'
//go:build ignore

package main

// p1enc <out.j2k> <size> <nres> [tile] [comps] [depth] [layers] [quality] [order] [precexp] [pktlen] [tileparts] [ht]
//
// Encodes a Part 1 (MQ) codestream through the public API and writes the source
// raster beside it as a PGM or PPM. A non-zero ht selects the HT block coder
// instead, for the checks that want the same fixture on both coders.

import (
	"bufio"
	"fmt"
	"image"
	"image/color"
	"os"
	"strconv"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

// rgbColor is an alpha-free colour. The encoder picks its component count from
// whether the image's colour model can represent transparency, so this is what
// makes a three-component image rather than a four-component one.
type rgbColor struct{ R, G, B uint8 }

func (c rgbColor) RGBA() (r, g, b, a uint32) {
	return uint32(c.R) * 0x101, uint32(c.G) * 0x101, uint32(c.B) * 0x101, 0xFFFF
}

var rgbModel = color.ModelFunc(func(c color.Color) color.Color {
	r, g, b, _ := c.RGBA()
	return rgbColor{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)}
})

type rgbImage struct {
	pix  []rgbColor
	rect image.Rectangle
}

func (m *rgbImage) ColorModel() color.Model { return rgbModel }
func (m *rgbImage) Bounds() image.Rectangle { return m.rect }
func (m *rgbImage) At(x, y int) color.Color {
	if !image.Pt(x, y).In(m.rect) {
		return rgbColor{}
	}
	return m.pix[(y-m.rect.Min.Y)*m.rect.Dx()+(x-m.rect.Min.X)]
}

func arg(i, def int) int {
	if i >= len(os.Args) {
		return def
	}
	v, err := strconv.Atoi(os.Args[i])
	if err != nil {
		return def
	}
	return v
}

func main() {
	out := os.Args[1]
	size := arg(2, 32)
	nres := arg(3, 3)
	tile := arg(4, 0)
	comps := arg(5, 1)
	depth := arg(6, 8)
	layers := arg(7, 1)
	quality := arg(8, 0) // 0 asks for lossless
	order := arg(9, 0)   // Table A.16: 0=LRCP, 1=RLCP, 2=RPCL, 3=PCRL, 4=CPRL
	precexp := arg(10, 0) // 0 leaves the maximal precinct; otherwise 2^n per side
	pktlen := arg(11, 0)  // non-zero writes PLT in every tile-part and TLM in the main header
	tileparts := arg(12, 0) // non-zero writes one tile-part per resolution
	ht := arg(13, 0)        // non-zero uses the HT block coder
	tlmonly := arg(14, 0)   // non-zero writes TLM without PLT

	maxv := (1 << depth) - 1
	sample := func(x, y, c int) int {
		v := (20 + ((x*13+y*3+c*57)%200))*maxv/255 + ((x^y)%3)*(maxv/32)
		if v > maxv {
			v = maxv
		}
		return v
	}

	var img image.Image
	switch {
	case comps == 3:
		m := &rgbImage{rect: image.Rect(0, 0, size, size), pix: make([]rgbColor, size*size)}
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				m.pix[y*size+x] = rgbColor{
					uint8(sample(x, y, 0)), uint8(sample(x, y, 1)), uint8(sample(x, y, 2))}
			}
		}
		img = m
	case depth > 8:
		m := image.NewGray16(image.Rect(0, 0, size, size))
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				m.SetGray16(x, y, color.Gray16{Y: uint16(sample(x, y, 0))})
			}
		}
		img = m
	default:
		m := image.NewGray(image.Rect(0, 0, size, size))
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				m.SetGray(x, y, color.Gray{Y: uint8(sample(x, y, 0))})
			}
		}
		img = m
	}

	opts := &jp2.Options{
		HighThroughput: false, // Part 1: the MQ block coder
		Lossless:       quality == 0,
		Format:         jp2.FormatJ2K,
		NumResolutions: nres,
		NumLayers:      layers,

		ProgressionOrder: jp2.ProgressionOrder(order),
	}
	if precexp > 0 {
		for i := 0; i < nres; i++ {
			opts.PrecinctSizes = append(opts.PrecinctSizes,
				jp2.PrecinctSize{WidthExp: uint8(precexp), HeightExp: uint8(precexp)})
		}
	}
	opts.WritePacketLengths = pktlen != 0
	opts.TilePartsPerResolution = tileparts != 0
	opts.HighThroughput = ht != 0
	opts.WriteTilePartLengths = tlmonly != 0
	if quality > 0 {
		opts.Quality = quality
	}
	if tile > 0 {
		opts.TileSize = image.Point{X: tile, Y: tile}
	}
	f, err := os.Create(out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := jp2.Encode(f, img, opts); err != nil {
		fmt.Fprintln(os.Stderr, "encode:", err)
		os.Exit(1)
	}
	f.Close()

	magic, ext := "P5", ".pgm"
	if comps == 3 {
		magic, ext = "P6", ".ppm"
	}
	rf, err := os.Create(out + ext)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	w := bufio.NewWriter(rf)
	fmt.Fprintf(w, "%s\n%d %d\n%d\n", magic, size, size, maxv)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			for c := 0; c < comps; c++ {
				v := sample(x, y, c)
				if depth > 8 {
					w.WriteByte(byte(v >> 8))
				}
				w.WriteByte(byte(v))
			}
		}
	}
	w.Flush()
	rf.Close()
	fmt.Println(out + ext)
}
GOEOF

	# name size nres tile comps depth layers quality
	p1_write() {
		local name=$1
		shift
		local ext=pgm
		[ "${4:-1}" = 3 ] && ext=ppm
		local f="$WORK/p1w_$name.j2k"
		if ! ref=$(go run "$WORK/p1enc.go" "$f" "$@" 2>&1); then
			fail "write Part 1 MQ $name: our encoder failed: $(echo "$ref" | head -1)"
			return
		fi
		if ! err=$(opj_decompress -i "$f" -o "$f.out.$ext" 2>&1); then
			fail "write Part 1 MQ $name: OpenJPEG refused our codestream: $(echo "$err" | grep -i error | head -1 | cut -c1-70)"
			return
		fi
		if d=$(cmp_raster "$f.out.$ext" "$ref"); then
			pass "write Part 1 MQ $name: OpenJPEG decodes it exactly"
		else
			fail "write Part 1 MQ $name: $d"
		fi
	}

	# Control: the oracle must round-trip its own output, or a failure below
	# says nothing about this library.
	if opj_compress -i "$WORK/src32.pgm" -o "$WORK/p1ctl.j2k" -n 3 -r 1 >/dev/null 2>&1 &&
		opj_decompress -i "$WORK/p1ctl.j2k" -o "$WORK/p1ctl.pgm" >/dev/null 2>&1 &&
		cmp_raster "$WORK/p1ctl.pgm" "$WORK/src32.pgm" >/dev/null; then
		pass "Part 1 oracle control: OpenJPEG round-trips its own codestream exactly"
	else
		gap "Part 1 oracle control failed; the write checks below would be meaningless"
	fi

	# Sizes and decomposition depths. 17 and 25 leave subbands with an odd
	# width, and six resolutions on a 17-pixel image reduces the LL band to a
	# single sample.
	for size in 17 25 32 64 127 200; do
		for nres in 1 2 3 6; do
			p1_write "${size}px_${nres}res" "$size" "$nres"
		done
	done

	# Tiled: 16 and 32 divide 64 evenly, while 20, 24 and 13 leave a short last
	# row and column, and 20 and 13 put whole tiles at origins that are odd
	# once halved.
	for tile in 16 32 20 24 13; do
		p1_write "tile$tile" 64 3 "$tile"
	done

	# Three components (the reversible colour transform) and 16-bit samples.
	p1_write "rgb8" 64 3 0 3 8
	p1_write "gray16" 64 3 0 1 16

	# Real quality layers. Every layer is decoded here, so what is asserted is
	# that splitting a block's coding passes across packets loses nothing.
	for layers in 2 3 8; do
		p1_write "layers$layers" 64 3 0 1 8 "$layers"
	done
	p1_write "layers4_tiled" 64 3 16 1 8 4

	# Decoder configuration options that ask for less than the whole image.
	#
	# A decoder that silently ignores such an option is worse than one that
	# lacks it: a caller sizing a buffer for a 32x16 region and receiving the
	# whole 64x32 image gets no indication the request was dropped.
	# Config.DecodeArea was documented as "specifies a region to decode" and
	# read by nothing; both it and ReduceResolution now do what they say, and
	# both are measured for what they save rather than only that they run.
	#
	# ReduceResolution was refused for a while on the strength of a comparison
	# against a downsample of the full decode — "off by 175 on a ramp spanning
	# 0 to 2". That was the wrong oracle: the LL band at resolution r is the
	# image the wavelet reconstructs at that scale, not an arithmetic average
	# of the finer one, so the two disagree by construction. Against the
	# reference's own reduced decode, checked below, this library was already
	# bit-exact. The refusal cost a real capability for a measurement error,
	# which is why the external check now runs rather than a refusal assertion.
	# Region decode, both halves: the samples must be the ones a full decode
	# produces for that rectangle, exactly, and getting them must cost less
	# than decoding everything. A region decode that produced the right pixels
	# by decoding the whole image and cropping would satisfy the first and none
	# of the point.
	#
	# The half and float paths are checked separately from the image.Image one
	# because they are different functions, and they are the only ones an EXR
	# HTJ2K chunk ever reaches: a region correct on DecodeConfigCost and broken
	# on DecodeFloatConfig would pass every check written against image.Image
	# and fail the only caller there is.
	if named_tests TestReduceResolution TestDecodeArea TestRegionDecode; then
		cost=$(printf '%s\n' "$out" | sed -n 's/.*\(64x64 of .*\)$/\1/p' | head -1)
		pass "decoder options: a region decodes exactly and costs less (${cost:-measured}), and an unhonourable request is refused"
		for path in float half; do
			line=$(printf '%s\n' "$out" | sed -n "s/.*\($path path, .*\)\$/\1/p" | head -1)
			if [ -n "$line" ]; then
				pass "decoder options: $line"
			else
				fail "decoder options: the $path path reported no region measurement"
			fi
		done
	else
		fail "decoder options: $(printf '%s\n' "$out" | grep -E 'config_(options|int)_test|region_(cost|planes)_test' | head -1 | cut -c1-110)"
	fi

	# Reduced-resolution decode against the reference's own reduced decode.
	#
	# This is the oracle the refusal never used. ojph_expand -skip_res N and
	# opj_decompress -r N each reconstruct the same resolution this library is
	# asked for, so the comparison is between two decoders reading one
	# codestream — which is the claim worth making, and the only one that does
	# not require agreeing first on what a "downsample" means.
	#
	# Both entry points are covered because an EXR HTJ2K chunk is float or
	# half and they are different functions. The half path refused this
	# outright until it was measured, so it has never been compared to anything.
	if ! command -v ojph_expand >/dev/null 2>&1; then
		gap "reduced resolution float: ojph_expand is not installed"
	else
		rr_fail=0
		rr_ran=0
		rr_last=""
		for nd in 2 3 5; do
			rf="$WORK/rr_$nd.j2c"
			if ! ojph_compress -i "$WORK/srcb.pfm" -o "$rf" \
				-num_decomps "$nd" -reversible true >/dev/null 2>&1; then
				gap "reduced resolution float -num_decomps $nd: no fixture"
				continue
			fi
			for r in 1 2 3; do
				[ "$r" -gt "$nd" ] && continue
				if ! ojph_expand -i "$rf" -o "$rf.ref$r.pfm" -skip_res "$r" >/dev/null 2>&1; then
					gap "reduced resolution float nd=$nd r=$r: the oracle would not produce it"
					continue
				fi
				if ! out=$(go run ./scripts/floatpfm dec "$rf" "$rf.ours$r.pfm" "$r" 2>&1); then
					fail "reduced resolution float nd=$nd r=$r: $out"
					rr_fail=1
					continue
				fi
				rr_ran=$((rr_ran + 1))
				if out=$(go run ./scripts/floatpfm cmp "$rf.ref$r.pfm" "$rf.ours$r.pfm" 2>&1); then
					rr_last="nd=$nd r=$r"
				else
					fail "reduced resolution float nd=$nd r=$r: $out"
					rr_fail=1
				fi
			done
		done
		if [ "$rr_ran" -eq 0 ]; then
			fail "reduced resolution float: nothing was compared"
		elif [ "$rr_fail" -eq 0 ]; then
			pass "reduced resolution float: $rr_ran decodes bit-identical to ojph_expand -skip_res, up to $rr_last"
		fi
	fi

	# The half entry point, against OpenJPEG.
	#
	# It is a different function from the float one and it refused a reduced
	# decode outright until this was measured, so it had never been compared
	# with anything. It is also the one an EXR chunk of half channels reaches,
	# which is most of them.
	if ! command -v opj_decompress >/dev/null 2>&1; then
		gap "reduced resolution half: opj_decompress is not installed"
	elif ! go build -o "$WORK/halfpgm" ./scripts/halfpgm/ 2>"$WORK/halfpgm.err"; then
		fail "reduced resolution half: could not build scripts/halfpgm: $(head -1 "$WORK/halfpgm.err")"
	elif ! "$WORK/halfpgm" enc "$WORK/hp.j2c" "$WORK/hp_src.pgm" 4 >/dev/null 2>&1; then
		fail "reduced resolution half: could not write a fixture"
	else
		hp_fail=0
		hp_ran=0
		for r in 0 1 2 3; do
			if ! opj_decompress -i "$WORK/hp.j2c" -o "$WORK/hp_ref$r.pgm" -r "$r" >/dev/null 2>&1; then
				gap "reduced resolution half r=$r: the oracle would not produce it"
				continue
			fi
			if ! out=$("$WORK/halfpgm" dec "$WORK/hp.j2c" "$WORK/hp_ours$r.pgm" "$r" 2>&1); then
				fail "reduced resolution half r=$r: $out"
				hp_fail=1
				continue
			fi
			hp_ran=$((hp_ran + 1))
			if ! d=$(cmp_raster "$WORK/hp_ref$r.pgm" "$WORK/hp_ours$r.pgm"); then
				fail "reduced resolution half r=$r: $d"
				hp_fail=1
			fi
		done
		if [ "$hp_ran" -eq 0 ]; then
			fail "reduced resolution half: nothing was compared"
		elif [ "$hp_fail" -eq 0 ]; then
			pass "reduced resolution half: $hp_ran decodes bit-identical to opj_decompress -r, full resolution through 8x8"
		fi
	fi

	# A reduced decode where the geometry does not start at the origin.
	#
	# A rectangle of the reference grid goes down n resolution levels corner by
	# corner, each to its ceiling over 2^n (ISO/IEC 15444-1 Equation B-14). The
	# rows above all start at (0, 0), where a ceiling and a length are the same
	# thing, and so none of them could see what these do: the image area
	# reduced as a length, which is a sample too many wherever the image
	# starts off a multiple of 2^n.
	#
	# opj_decompress -r is the oracle, and its own unreduced decode returning
	# the source is the control.
	if ! have opj_compress || ! have opj_decompress; then
		gap "reduced resolution, offsets: opj_compress and opj_decompress are not installed"
	else
		# rg_row <label> <source WxH> <levels> <opj_compress args...>
		rg_row() {
			label=$1
			rg_w=${2%x*}
			rg_h=${2#*x}
			rg_r=$3
			shift 3
			rg_src="$WORK/rg_$rg_w.$rg_h.pgm"
			rg_f="$WORK/rg.j2k"
			rm -f "$rg_f" "$WORK/rg_full.pgm" "$WORK/rg_ref.pgm"
			if ! python3 scripts/mkpgm.py "$rg_src" "$rg_w" "$rg_h" 7 >/dev/null 2>&1 ||
				! opj_compress -i "$rg_src" -o "$rg_f" "$@" >/dev/null 2>&1 ||
				! opj_decompress -i "$rg_f" -o "$WORK/rg_full.pgm" >/dev/null 2>&1 ||
				! opj_decompress -i "$rg_f" -o "$WORK/rg_ref.pgm" -r "$rg_r" >/dev/null 2>&1; then
				gap "$label, $rg_r down: OpenJPEG could not produce the fixture or its reduced decode"
				return
			fi
			if ! cmp_raster "$WORK/rg_full.pgm" "$rg_src" >/dev/null; then
				gap "$label, $rg_r down: OpenJPEG does not round-trip its own fixture, so it is no reference"
				return
			fi
			out=$(go run ./scripts/decodecmp "$rg_f" "$WORK/rg_ref.pgm" "$rg_r" 2>&1)
			if [ "$out" = "0" ]; then
				pass "$label, $rg_r down: we decode what opj_decompress -r does"
			else
				fail "$label, $rg_r down: $(echo "$out" | head -1 | cut -c1-120)"
			fi
		}
		rg_row "reduced resolution, image at (7,5)" 61x43 1 -d 7,5
		rg_row "reduced resolution, image at (7,5)" 61x43 2 -d 7,5
		rg_row "reduced resolution, image at (7,5), in tiles" 61x43 1 -d 7,5 -t 32,32 -n 3
		# A tile-component can hold nothing at a lower resolution: its corners
		# are ceilings, and two of them can meet. The tile decoder refused one
		# ("empty bounds"), so these failed where OpenJPEG decodes.
		rg_row "reduced resolution, image at (7,5), tiles from (3,2)" 61x43 1 -d 7,5 -T 3,2 -t 32,32 -n 3
		rg_row "reduced resolution, image at (7,5), tiles from (3,2)" 61x43 2 -d 7,5 -T 3,2 -t 32,32 -n 3
		rg_row "reduced resolution, a row of tiles one line high" 61x33 1 -d 0,1 -T 0,1 -t 32,32 -n 3

		# A decode area at a reduced resolution, where the image does not start
		# at the origin. The area is counted from the image's corner, as
		# Config.DecodeArea takes it, and each of its corners goes down a level
		# on the reference grid, where the image's corner is at its offset. The
		# decoder reduced the corners as they were given, which is right only
		# where the offset is a multiple of 2^n: elsewhere the output was a
		# column or a row out of place, or the wrong size.
		#
		# opj_decompress -d counts from the grid's origin, so it is given the
		# area moved by the offset. Its unreduced decode of the whole image
		# returning the source is the control.
		#
		# rg_area <label> <source WxH> <levels> <XOsiz> <YOsiz> <x0> <y0> <x1> <y1> <opj_compress args...>
		rg_area() {
			label="$1, ($6,$7)-($8,$9) $3 down"
			rg_w=${2%x*}
			rg_h=${2#*x}
			rg_r=$3
			rg_d="$(($4 + $6)),$(($5 + $7)),$(($4 + $8)),$(($5 + $9))"
			rg_a="$6 $7 $8 $9"
			shift 9
			rg_src="$WORK/rg_$rg_w.$rg_h.pgm"
			rg_f="$WORK/rga.j2k"
			rm -f "$rg_f" "$WORK/rga_full.pgm" "$WORK/rga_ref.pgm"
			if ! python3 scripts/mkpgm.py "$rg_src" "$rg_w" "$rg_h" 7 >/dev/null 2>&1 ||
				! opj_compress -i "$rg_src" -o "$rg_f" "$@" >/dev/null 2>&1 ||
				! opj_decompress -i "$rg_f" -o "$WORK/rga_full.pgm" >/dev/null 2>&1 ||
				! opj_decompress -i "$rg_f" -o "$WORK/rga_ref.pgm" -d "$rg_d" -r "$rg_r" >/dev/null 2>&1; then
				gap "$label: OpenJPEG could not produce the fixture or its decode of the area"
				return
			fi
			if ! cmp_raster "$WORK/rga_full.pgm" "$rg_src" >/dev/null; then
				gap "$label: OpenJPEG does not round-trip its own fixture, so it is no reference"
				return
			fi
			# shellcheck disable=SC2086  # the area is four arguments
			out=$(go run ./scripts/decodecmp "$rg_f" "$WORK/rga_ref.pgm" "$rg_r" $rg_a 2>&1)
			if [ "$out" = "0" ]; then
				pass "$label: we decode what opj_decompress -d -r does"
			else
				fail "$label: $(echo "$out" | head -1 | cut -c1-120)"
			fi
		}
		rg_area "decode area at a reduced resolution, image at (97,61)" 128x96 2 97 61 20 30 100 90 -d 97,61 -n 3
		rg_area "decode area at a reduced resolution, image at (97,61)" 128x96 1 97 61 21 31 101 91 -d 97,61 -n 3
		rg_area "decode area at a reduced resolution, image at (97,61), tiles from (65,35)" 128x96 2 97 61 20 30 100 90 -d 97,61 -T 65,35 -t 40,36 -n 3
		rg_area "decode area at a reduced resolution, image at (97,61), tiles from (65,35)" 128x96 1 97 61 21 31 101 91 -d 97,61 -T 65,35 -t 40,36 -n 3
	fi

	# The progressive decoder chooses its own reduction, the lowest resolution
	# every tile has the first packet of. A resolution of a tile-component with
	# no samples has no precinct and so no packet (B.6), and the decoder waited
	# for it: an image with a tile too narrow to reach its coarsest resolution
	# never left the lowest one, however many packets were fed, and failed
	# there on the tile that held nothing. The first test feeds every packet
	# of an OpenJPH file in 19x13 tiles and wants the source back; the second
	# holds back one tile's highest resolution of an OpenJPEG file whose last
	# row of tiles is nothing one level down, and wants what opj_decompress -r 1
	# returns; the third reads the committed fixture that used to be left out
	# for this.
	if named_tests TestProgressiveDecoderReconstructsNarrowTilesInFull TestProgressiveDecoderReconstructsWhereATileReducesToNothing TestLossyOracleFixturesOtherEntryPoints; then
		pass "progressive decoder, narrow tiles: it reconstructs the whole image with every packet fed, and OpenJPEG's reduced decode with one resolution of one tile held back, where a tile has no samples at its coarsest resolutions"
	else
		fail "progressive decoder, narrow tiles: $(printf '%s\n' "$out" | grep -E '_test\.go' | head -1 | cut -c1-120)"
	fi

	# ---- Decode, then Encode at the file's depth ---------------------------
	#
	# Decode returns an 8-bit image, or a 16-bit one for a file deeper than 8
	# bits, whatever depth the file has, and Options.Precision takes an image
	# back down to a depth. A caller who reads a file and writes it again at
	# its depth has to get its samples back, at every depth a file can have
	# and not only at 8 and 16.
	#
	# It did not at 3 bits, 5 to 7 and 9 to 15: the encoder scaled down by a
	# truncating division, which is one count short wherever the depth's
	# largest value does not divide 255 or 65535. OpenJPEG scales up as Decode
	# does and down by a shift, and its pair returns every sample.
	#
	# At each depth from 1 to 16 bits, on one component and on three, with a
	# source that uses the whole range of the depth (scripts/mkraw.py; a PGM
	# cannot tell opj_compress a depth between 8 and 16, so the source goes in
	# raw):
	#
	#   control   opj_decompress returns the source from the file opj_compress
	#             wrote, and OpenJPEG's own pair returns it too: its decode
	#             scaled to 8 or 16 bits (-p 8S, -p 16S), compressed as it
	#             stands, and decompressed scaled back (-p <depth>S)
	#   up        Decode returns what OpenJPEG's scaling up does
	#   round     the file decoded and encoded again by this library
	#             (scripts/reencode), read by opj_decompress, is the source
	#
	# A file of three components on one grid decodes to an image with an
	# alpha channel, so the file written from it has four; the first three are
	# held to the source.
	if ! have opj_compress || ! have opj_decompress; then
		gap "decode then re-encode: opj_compress and opj_decompress are not installed"
	elif ! go build -o "$WORK/reencode" ./scripts/reencode >/dev/null 2>&1 ||
		! go build -o "$WORK/rt_decodecmp" ./scripts/decodecmp >/dev/null 2>&1; then
		fail "decode then re-encode: scripts/reencode or scripts/decodecmp does not build"
	else
		# rt_planes <file> <stem> <components> [opj_decompress args...]: have
		# opj_decompress write the file a component at a time and print the
		# files it wrote, in order. One component comes out as <stem>.ppm,
		# more as <stem>_<n>.pgm.
		rt_planes() {
			rt_in=$1
			rt_stem=$2
			rt_k=$3
			shift 3
			rm -f "$rt_stem".ppm "$rt_stem"_?.pgm
			opj_decompress -i "$rt_in" -o "$rt_stem.ppm" -split-pnm "$@" >/dev/null 2>&1 || return 1
			if [ "$rt_k" = 1 ]; then
				[ -s "$rt_stem.ppm" ] && echo "$rt_stem.ppm"
				return
			fi
			rt_c=0
			while [ "$rt_c" -lt "$rt_k" ]; do
				[ -s "${rt_stem}_$rt_c.pgm" ] || return 1
				echo "${rt_stem}_$rt_c.pgm"
				rt_c=$((rt_c + 1))
			done
		}
		# rt_same <source stem> <components> <plane files...>: the first
		# planes are the source's.
		rt_same() {
			rt_src=$1
			rt_k=$2
			shift 2
			rt_c=0
			while [ "$rt_c" -lt "$rt_k" ]; do
				[ $# -gt 0 ] || return 1
				cmp_raster "$1" "${rt_src}_$rt_c.pgm" >/dev/null || return 1
				shift
				rt_c=$((rt_c + 1))
			done
		}
		for rt_nc in 1 3; do
			rt_gap=""
			rt_up=""
			rt_round=""
			for rt_p in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16; do
				rt_n=8
				[ "$rt_p" -gt 8 ] && rt_n=16
				rt_d="$WORK/rt_$rt_nc.$rt_p"
				mkdir -p "$rt_d"
				if ! python3 scripts/mkraw.py "$rt_d/s" 40 24 "$rt_nc" "$rt_p" 7 >/dev/null 2>&1 ||
					! opj_compress -i "$rt_d/s.raw" -o "$rt_d/a.j2k" -F "40,24,$rt_nc,$rt_p,u" -n 3 >/dev/null 2>&1; then
					rt_gap="$rt_gap $rt_p"
					continue
				fi
				# The two controls.
				# shellcheck disable=SC2046  # the plane files are separate arguments
				if ! rt_files=$(rt_planes "$rt_d/a.j2k" "$rt_d/ctl" "$rt_nc") ||
					! rt_same "$rt_d/s" "$rt_nc" $rt_files ||
					! rt_files=$(rt_planes "$rt_d/a.j2k" "$rt_d/up" "$rt_nc" -p "${rt_n}S") ||
					! python3 scripts/mkraw.py --join "$rt_d/up.raw" $rt_files >/dev/null 2>&1 ||
					! opj_compress -i "$rt_d/up.raw" -o "$rt_d/c.j2k" -F "40,24,$rt_nc,$rt_n,u" -n 3 >/dev/null 2>&1 ||
					! rt_files=$(rt_planes "$rt_d/c.j2k" "$rt_d/pair" "$rt_nc" -p "${rt_p}S") ||
					! rt_same "$rt_d/s" "$rt_nc" $rt_files; then
					rt_gap="$rt_gap $rt_p"
					continue
				fi
				# Decode's scaling up against OpenJPEG's, as one image.
				rt_ref="$rt_d/scaled.pgm"
				[ "$rt_nc" = 3 ] && rt_ref="$rt_d/scaled.ppm"
				if ! opj_decompress -i "$rt_d/a.j2k" -o "$rt_ref" -p "${rt_n}S" >/dev/null 2>&1 ||
					[ "$("$WORK/rt_decodecmp" "$rt_d/a.j2k" "$rt_ref" 2>&1)" != "0" ]; then
					rt_up="$rt_up $rt_p"
				fi
				# The round trip.
				# shellcheck disable=SC2086
				if ! "$WORK/reencode" "$rt_d/a.j2k" "$rt_d/b.j2k" >/dev/null 2>&1 ||
					! rt_files=$(rt_planes "$rt_d/b.j2k" "$rt_d/back" $((rt_nc == 3 ? 4 : 1))) ||
					! rt_same "$rt_d/s" "$rt_nc" $rt_files; then
					rt_round="$rt_round $rt_p"
				fi
			done
			if [ -n "$rt_gap" ]; then
				gap "decode then re-encode, $rt_nc component(s): OpenJPEG does not return the source, by itself or through its own scaling up and down, at depth(s)$rt_gap, so it is no reference there"
				continue
			fi
			if [ -z "$rt_up" ]; then
				pass "decode of a file at any depth, $rt_nc component(s): Decode returns what opj_decompress scaled to 8 or 16 bits does, at all 16 depths from 1 to 16 bits"
			else
				fail "decode of a file at any depth, $rt_nc component(s): Decode is not what opj_decompress scaled to 8 or 16 bits returns at depth(s)$rt_up"
			fi
			if [ -z "$rt_round" ]; then
				pass "decode then re-encode at the file's depth, $rt_nc component(s): opj_decompress reads back the source at all 16 depths from 1 to 16 bits"
			else
				fail "decode then re-encode at the file's depth, $rt_nc component(s): opj_decompress does not read back the source at depth(s)$rt_round"
			fi
		done
	fi

	# A reduced decode of content that uses the extremes of the NLT word passes
	# the largest finite value: its samples are a lowpass of the words. Each has
	# to be the nearest finite value, at 32 bits and as halves. This row used to
	# require an error at 32 bits, and halves came back with the low 16 bits of
	# the word. ojph_expand returns the low bits at both widths, so what each
	# sample has to be is worked out here from the source, by the lowpass of
	# ISO/IEC 15444-1 F.4.8.1.
	#
	# The full decode of each file has to be exact, infinities and NaNs
	# included, or this has been "fixed" by changing the content.
	ovf="$WORK/rr_ovf"
	if ! command -v ojph_compress >/dev/null 2>&1; then
		gap "reduced resolution overflow: ojph_compress is not installed"
	elif ! ojph_compress -i "$WORK/src.pfm" -o "$ovf.32.j2c" -num_decomps 2 -reversible true >/dev/null 2>&1 ||
		! ojph_compress -i "$WORK/src.pfm" -o "$ovf.16.j2c" -num_decomps 2 -reversible true -bit_depth 16 >/dev/null 2>&1; then
		gap "reduced resolution overflow: no fixture"
	elif ! out=$(go build -o "$ovf.pfm" ./scripts/floatpfm 2>&1 && go build -o "$ovf.pgm" ./scripts/halfpgm 2>&1); then
		fail "reduced resolution overflow: could not build the readers: $(printf '%s\n' "$out" | head -1)"
	else
		rr_bad=""
		for r in 0 1 2; do
			if ! out=$("$ovf.pfm" dec "$ovf.32.j2c" "$ovf.32.$r" "$r" 2>&1); then
				rr_bad="32 bits, $r down: $out"
			elif ! out=$("$ovf.pgm" dec "$ovf.16.j2c" "$ovf.16.$r" "$r" 2>&1); then
				rr_bad="16 bits, $r down: $out"
			fi
			[ -z "$rr_bad" ] || break
		done
		if [ -n "$rr_bad" ]; then
			fail "reduced resolution overflow: $(printf '%s\n' "$rr_bad" | head -1 | cut -c1-120)"
		elif out=$(python3 - "$WORK/src.pfm" "$ovf" 2>&1 <<'PYEOF'
import struct, sys


def raster(path):
    """(width, height, samples from the top) of a one-component PFM, as bits, or of a 16-bit PGM."""
    data = open(path, 'rb').read()
    head = data.split(b'\n', 3)
    w, h = map(int, head[1].split())
    if head[0] == b'Pf':
        v = struct.unpack('<%dI' % (w * h), head[3])
        return w, h, [v[(h - 1 - y) * w + x] for y in range(h) for x in range(w)]
    # halfpgm writes a pattern as a signed number plus 2^15.
    return w, h, [(v - 32768) & 0xFFFF for v in struct.unpack('>%dH' % (w * h), head[3])]


def word(b, bits):
    v = b - (1 << bits) if b >> (bits - 1) else b
    return v ^ ((1 << (bits - 1)) - 1) if v < 0 else v


def low(x):
    n = len(x)
    if n == 1:
        return x
    at = lambda i: x[-i if i < 0 else 2 * (n - 1) - i if i >= n else i]
    high = lambda k: at(2 * k + 1) - ((at(2 * k) + at(2 * k + 2)) >> 1)
    return [x[2 * k] + ((high(k - 1) + high(k) + 2) >> 2) for k in range((n + 1) // 2)]


w, h, src = raster(sys.argv[1])
said = []
for bits, most in ((32, 0x7F7FFFFF), (16, 0x7BFF)):
    # -bit_depth 16 keeps the high 16 bits of each pattern.
    whole = [v >> (32 - bits) for v in src]
    rows = [[word(v, bits) for v in whole[y * w:(y + 1) * w]] for y in range(h)]
    over = 0
    for r in range(3):
        if r:
            rows = list(zip(*[low(c) for c in zip(*rows)]))
            rows = [low(row) for row in rows]
        gw, gh, got = raster('%s.%d.%d' % (sys.argv[2], bits, r))
        if (gw, gh) != (len(rows[0]), len(rows)):
            sys.exit('%d bits, %d down: %dx%d' % (bits, r, gw, gh))
        if r == 0:
            if got != whole:
                sys.exit('%d bits: the full decode is not exact' % bits)
            continue
        for i, (v, g) in enumerate(zip([v for row in rows for v in row], got)):
            want = min(max(v, -most - 1), most)
            over += want != v
            if word(g, bits) != want:
                sys.exit('%d bits, %d down: sample %d is the word %d, not %d (the lowpass is %d)'
                         % (bits, r, i, word(g, bits), want, v))
    if not over:
        sys.exit('%d bits: no sample passes the largest finite value, so nothing was tested' % bits)
    said.append('%d at %d bits' % (over, bits))
print(' and '.join(said))
PYEOF
		); then
			pass "reduced resolution overflow: every sample of the reduced decodes is finite, those past the largest finite value ($out) are that value with their sign, and the full decode of each file is exact"
		else
			fail "reduced resolution overflow: $(printf '%s\n' "$out" | tail -1 | cut -c1-140)"
		fi
	fi

	# And it must cost less, or it is a full decode with a smaller output —
	# which is exactly what it was until the resolutions above the target
	# stopped being entropy-decoded.
	if named_tests TestReduceResolutionCostsLess; then
		line=$(printf '%s\n' "$out" | sed -n 's/.*\(reduce 1: .*\)$/\1/p' | head -1)
		deep=$(printf '%s\n' "$out" | sed -n 's/.*\(reduce 5: .*\)$/\1/p' | head -1)
		pass "reduced resolution costs less: $line; $deep"
	else
		fail "reduced resolution costs less: $(printf '%s\n' "$out" | grep -E 'config_options_test' | head -1 | cut -c1-110)"
	fi

	# The other half of PLT, and the half an external oracle cannot see.
	#
	# Everything above asks OpenJPEG whether our PLT codestream is valid. It
	# said yes, and this library still could not read its own output: the tile
	# index required SOD immediately after SOT, which holds only for an empty
	# tile-part header, so a codestream carrying PLT had every tile indexed as
	# absent and decoded to DC-shifted nothing — 99.6% of samples wrong while
	# the reference read the same bytes correctly.
	#
	# A defect that lives only on this side of the round trip is invisible to
	# an oracle by construction. The check below is against the source image,
	# not against a decode of a PLT-free codestream, since those two could
	# agree on being wrong.
	if named_tests TestPacketLengthMarkers; then
		n=$(printf '%s\n' "$out" | grep -cE '^\s*--- PASS')
		if [ "$n" -lt 4 ]; then
			fail "read our own PLT: only $n assertions ran"
		else
			pass "read our own PLT: a codestream we wrote with packet lengths is one we can read, with and without precincts, and the markers change no sample"
		fi
	else
		fail "read our own PLT: $(printf '%s\n' "$out" | grep -E '^\s+plt_roundtrip_test' | head -1 | cut -c1-110)"
	fi

	# The ends of every option's range. The last valid value of each is in the
	# file as it was asked for, and OpenJPEG returns the samples; the value past
	# it is an error that names the field, with nothing written.
	if ! command -v opj_compress >/dev/null 2>&1 || ! command -v opj_decompress >/dev/null 2>&1; then
		gap "option limits: OpenJPEG is not installed"
	elif named_tests TestOpenJPEGReadsTheLastValidValueOfEachOption TestOpenJPEGReadsComponentsOnUnequalGrids; then
		pass "option limits: OpenJPEG returns the samples of a file at the last valid value of each option, and of components on unequal grids"
	else
		fail "option limits: $(printf '%s\n' "$out" | grep -E '^\s+encode_[a-z]+_test' | head -1 | cut -c1-160)"
	fi
	if named_tests TestEncodeWritesTheLastValidValueOfEachOption TestEncodeRefusesOptionsPastTheirFields \
		TestEncodeRefusesABlockSizeOrPrecisionItWouldReplace TestEncodeRefusesOptionsNotImplemented \
		TestEncodeInt16RefusesPrecision \
		TestEncodeFloatAndHalfRefuseWhatWouldChangeSamples TestEncodeRefusesSubsamplingSIZCannotHold \
		TestEncodeRefusesAnImageNoFileHolds TestColorTransformNeedsOneGrid \
		TestOptionsAreCheckedInEveryOrder TestPositionOrdersTakePowersOfTwoOnly \
		TestCommentIsStoredUnderATrueLabel TestEncodeLabelsAFileThatMeetsItsProfile \
		TestEncodeRefusesAProfileTheFileDoesNotMeet TestCinemaProfilesAreRefusedForWhatTheyRequire; then
		pass "option limits: a value past a field's range, and a field that is not implemented, is an error that names it, with nothing written"
	else
		fail "option limits: $(printf '%s\n' "$out" | grep -E '^\s+encode_[a-z]+_test' | head -1 | cut -c1-160)"
	fi

	# Quality under 8 bits: the difference it allows stops at half a count, and
	# a reference decoder returns no sample further out than that.
	if ! command -v opj_compress >/dev/null 2>&1 || ! command -v opj_decompress >/dev/null 2>&1 ||
		! command -v ojph_expand >/dev/null 2>&1; then
		gap "quality under 8 bits: OpenJPEG or OpenJPH is not installed"
	elif named_tests TestOpenJPEGFindsNoSampleUnder8BitsFurtherThanQualityAllows \
		TestOpenJPHFindsNoSampleUnder8BitsFurtherThanQualityAllows; then
		pass "quality under 8 bits: OpenJPEG and OpenJPH return lossy files of 1 to 7 bits within what Quality allows, and exactly where that is half a count"
	else
		fail "quality under 8 bits: $(printf '%s\n' "$out" | grep -E '^\s+quality_depth_test' | head -1 | cut -c1-160)"
	fi

	# The color transform is for red, green and blue (defect 133, T.800
	# I.5.3.6): it is applied with no label and under the labels that are RGB
	# colorspaces, and left out under every other, for the inks of an
	# image.CMYK and by Options.DisableColorTransform, and a reference decoder
	# returns the samples of those files.
	if named_tests TestEveryColorSpaceIsOnOneSideOfTheColorTransform TestTheColorTransformIsLeftOffLumaAndChroma \
		TestALumaChromaLabelMakesTheFileSmaller TestDisableColorTransformInEveryEncoder \
		TestDisableColorTransformGoesWithEveryProfile TestTheColorTransformStaysOnRGBEncodeMade; then
		pass "color transform: left out under every label that is no RGB colorspace and by Options.DisableColorTransform, in every Encode function and with every profile"
	else
		fail "color transform: $(printf '%s\n' "$out" | grep -E '^\s+color_transform_test' | head -1 | cut -c1-160)"
	fi
	if ! command -v opj_compress >/dev/null 2>&1 || ! command -v opj_decompress >/dev/null 2>&1; then
		gap "color transform: OpenJPEG is not installed"
	elif named_tests TestOpenJPEGReadsFilesWithoutTheColorTransform TestTheColorTransformIsLeftOffInks; then
		pass "color transform: OpenJPEG returns the samples of files written without it, the inks of an image.CMYK among them"
	else
		fail "color transform: $(printf '%s\n' "$out" | grep -E '^\s+color_transform_test' | head -1 | cut -c1-160)"
	fi

	# An image.YCbCr is stored in a JP2 file as its Y, Cb and Cr, on its own
	# chroma grid and labeled sYCC, and a file of that kind, whoever wrote it,
	# is returned as an image.YCbCr of its samples by every reader (defect
	# 148).
	if named_tests TestAnImageYCbCrComesBackFromALosslessFile TestAnImageNYCbCrAComesBackFromALosslessFile \
		TestAnImageOfYCbCrColorsIsStoredAsThem TestTheChromaGridIsTheImagesWhereTheFileHoldsIt \
		TestAnImageYCbCrIsStoredAsRGBWhereItsPlanesAreNotAskedFor TestEncodeTakesNoImageOffsetForAnImageYCbCr \
		TestComponentSubsamplingOfAnImageYCbCrIsTheCallers TestQualityBoundsTheYCbCrOfAnImageYCbCr; then
		pass "YCbCr planes: a JP2 file holds the Y, Cb and Cr of an image.YCbCr or image.NYCbCrA on the image's grid, and a lossless one returns every pixel's"
	else
		fail "YCbCr planes: $(printf '%s\n' "$out" | grep -E '^\s+ycbcr_planes_test' | head -1 | cut -c1-160)"
	fi
	if named_tests TestDecodeReturnsAnSYCCFileAsItsPlanes TestAnAreaOrAReductionOfAnSYCCFileIsItsPlanes \
		TestEveryReaderGivesAnSYCCFileOneVerdict TestAnSYCCFilePastTheSampleLimitIsRefusedBeforeItsPlanes; then
		pass "YCbCr planes: an sYCC file of 8-bit planes is an image.YCbCr of its samples from every reader, whole, reduced or in part, and any other sYCC file is RGB as before"
	else
		fail "YCbCr planes: $(printf '%s\n' "$out" | grep -E '^\s+ycbcr_decode_test' | head -1 | cut -c1-160)"
	fi
	if ! command -v opj_decompress >/dev/null 2>&1 || ! command -v ojph_expand >/dev/null 2>&1; then
		gap "YCbCr planes: OpenJPEG or OpenJPH is not installed"
	elif named_tests TestOpenJPEGReadsThePlanesOfAnImageYCbCr TestOpenJPHReadsThePlanesOfAnImageYCbCr \
		TestOpenJPEGReturnsThePlanesOfAnSYCCFile; then
		pass "YCbCr planes: OpenJPEG and OpenJPH return the planes Encode stored, and Decode returns the planes of their files at every resolution"
	else
		fail "YCbCr planes: $(printf '%s\n' "$out" | grep -E '^\s+ycbcr_(planes|decode)_test' | head -1 | cut -c1-160)"
	fi

	# An image.YCbCr says what its samples are by its type (defect 188): a JP2
	# file of one says sYCC over its planes or sRGB over the RGB of its
	# colors, and is refused under any other label, where it used to hold the
	# RGB under whichever label was asked for.
	if named_tests TestEncodeRefusesAnImageYCbCrUnderAnyOtherLabel; then
		pass "YCbCr label: a JP2 file of an image.YCbCr or image.NYCbCrA is refused by name under every label but sYCC and sRGB"
	else
		fail "YCbCr label: $(printf '%s\n' "$out" | grep -E '^\s+ycbcr_labels_test' | head -1 | cut -c1-160)"
	fi
	if ! command -v opj_decompress >/dev/null 2>&1; then
		gap "YCbCr label: OpenJPEG is not installed"
	elif named_tests TestOpenJPEGShowsAnImageYCbCrWrittenUnderSYCCInItsColors; then
		pass "YCbCr label: OpenJPEG converts an image.YCbCr written under sYCC to the image's colors within 1, and Decode returns its planes"
	else
		fail "YCbCr label: $(printf '%s\n' "$out" | grep -E '^\s+ycbcr_labels_test' | head -1 | cut -c1-160)"
	fi

	# A file that names no colorspace is read by the shape of its components
	# (defect 190): three of which the second and third are subsampled alike
	# under a first that is not are sYCC, as OpenJPEG reads a codestream of
	# them, and came back as red, green and blue. Nothing else with no label
	# changes, and a label is believed over the shape.
	if named_tests TestACodestreamOfLumaAndChromaIsReadAsSYCC TestAnAreaOrAReductionOfAnUnlabeledCodestreamIsItsPlanes \
		TestWhatIsNotLumaAndChromaWithNoLabelIsReadAsBefore TestEveryReaderGivesAnSYCCFileOneVerdict \
		TestMatchOpenJPEGReadsAFileWhoseColorBoxItIgnoresByItsShape; then
		pass "unlabeled chroma: a codestream of a luma and two subsampled color differences is within 1 of OpenJPEG's image from every reader, and no other file with no label changes"
	else
		fail "unlabeled chroma: $(printf '%s\n' "$out" | grep -E '^\s+(unlabeled_chroma|ycbcr_decode)_test' | head -1 | cut -c1-160)"
	fi
	if ! command -v opj_decompress >/dev/null 2>&1; then
		gap "unlabeled chroma: OpenJPEG is not installed"
	elif named_tests TestOpenJPEGReadsACodestreamOfLumaAndChromaAsHere; then
		pass "unlabeled chroma: OpenJPEG writes each fixture and its image again, and returns the planes Decode returns at every resolution"
	else
		fail "unlabeled chroma: $(printf '%s\n' "$out" | grep -E '^\s+unlabeled_chroma_test' | head -1 | cut -c1-160)"
	fi

	# Config.MatchOpenJPEG reads three channels at 4:2:2 or 4:2:0 as sYCC
	# whatever the file calls them (defect 193), as opj_decompress does: it
	# returned them as the label had them, which is not what OpenJPEG returns.
	# Without the option a label is believed, and of any other shape the
	# option goes by the label as it did.
	if named_tests TestMatchOpenJPEGReadsLumaAndChromaAsSYCCWhateverTheLabel TestMatchOpenJPEGGoesByTheLabelWhereOpenJPEGConvertsNothing \
		TestMatchOpenJPEGReadsTheChannelsByTheirShapeNotTheComponents TestAnAreaOrAReductionWithMatchOpenJPEGIsTheConversionOfItsPlanes; then
		pass "labeled chroma: with MatchOpenJPEG, 4:2:0 and 4:2:2 are OpenJPEG's image with no sample differing under every label but CMYK, YCCK and CIELab, which are refused, and no decode without the option changes"
	else
		fail "labeled chroma: $(printf '%s\n' "$out" | grep -E '^\s+(labeled_chroma|unlabeled_chroma)_test' | head -1 | cut -c1-160)"
	fi
	if ! command -v opj_decompress >/dev/null 2>&1; then
		gap "labeled chroma: OpenJPEG is not installed"
	elif named_tests TestOpenJPEGReadsLumaAndChromaAsSYCCWhateverTheLabel; then
		pass "labeled chroma: OpenJPEG writes the codestream's image of 4:2:0 and 4:2:2 under every colorspace number but CIELab's, and converts nothing by shape of the others"
	else
		fail "labeled chroma: $(printf '%s\n' "$out" | grep -E '^\s+labeled_chroma_test' | head -1 | cut -c1-160)"
	fi

	# What Config.MatchOpenJPEG converts it computes as OpenJPEG does (defect
	# 193, widened): its coefficients, its floating-point types, its order
	# and its cut toward zero, so that a lossless file is its picture with no
	# sample differing at 8, 12 and 16 bits, where the standard's conversion
	# was a count away at 8 and as many as 8 at 16. The pictures are those of
	# a build that evaluates the source as it is written; one that fuses a
	# product, or adds in another order, is a count away in the pixels
	# chosen for it.
	# Three channels that are all subsampled, on one grid, are returned as
	# stored, which is the one picture OpenJPEG writes of them, and a lossy
	# file is the conversion of this package's own components.
	if named_tests TestMatchOpenJPEGConvertsWithOpenJPEGsArithmetic TestTheStandardsSYCCAndOpenJPEGsPartWithTheDepth \
		TestMatchOpenJPEGOfALossyFileConvertsItsOwnComponents TestMatchOpenJPEGOfAnSYCCFileIsOpenJPEGsPicture; then
		pass "OpenJPEG's arithmetic: with MatchOpenJPEG a lossless sYCC or e-sYCC file at 8, 12 and 16 bits is OpenJPEG's picture with no sample differing, a lossy one the conversion of its own components, and without the option the standard's conversion stays"
	else
		fail "OpenJPEG's arithmetic: $(printf '%s\n' "$out" | grep -E '^\s+openjpeg_arith_test' | head -1 | cut -c1-160)"
	fi
	# What a build of OpenJPEG may write otherwise is worked out, not listed:
	# a sample whose exact value is within the rounding of its operations of
	# the place it is cut, and then one of two values a count apart. The
	# bound is held from both sides with no tool: it passes each picture
	# kept and refuses each one count from it in a sample it does not
	# reach, and every order of the sums, with a product fused or not, is
	# inside it. The tool subtests hold the opj_decompress installed by it.
	if named_tests TestABuildOfOpenJPEGIsHeldToWhatItsSourceCanGive TestEveryOrderOfOpenJPEGsSumsIsWithinItsBand \
		TestABuildOfOpenJPEGMayCutTheGreenOf131PairsAt8BitsEitherWay TestTheRoundingOfOpenJPEGsConversionsReachesThisFar; then
		pass "a build of OpenJPEG: the samples a build may cut the other way than its source as written are worked out from each expression's rounding, 38 of the 4,596 kept and the green of 131 of 65,536 pairs at 8 bits; the checker passes the 30 pictures kept and refuses each a count away in any other sample"
	else
		fail "a build of OpenJPEG: $(printf '%s\n' "$out" | grep -E '^\s+openjpeg_(band|arith)_test' | head -1 | cut -c1-160)"
	fi
	# A decode area with the option is opj_decompress -d's picture of that
	# area, which makes the area the image: at an odd column or row its own
	# first column or row has a Cb and Cr of 0, and it is not that part of
	# the picture of the whole file. Without the option the same area is.
	if named_tests TestMatchOpenJPEGOfAnAreaIsOpenJPEGsPictureOfIt; then
		pass "an area as OpenJPEG pairs it: with MatchOpenJPEG a decode area of 4:2:0 or 4:2:2 is opj_decompress -d's picture of it with no sample differing, at full size and reduced, paired from the area's own corner; without the option the same area is that part of the whole image"
	else
		fail "an area as OpenJPEG pairs it: $(printf '%s\n' "$out" | grep -E '^\s+labeled_chroma_test' | head -1 | cut -c1-160)"
	fi
	# An area of HT code-blocks is paired as an area of a Part 1 codestream
	# is. That is held on twins, the same samples coded without loss by both
	# block coders, and not to OpenJPEG, whose -d of HT code-blocks returns
	# the middle of the range for a tile the area holds only a part of.
	if named_tests TestMatchOpenJPEGPairsAnAreaOfHTCodeBlocksAsOneOfPart1; then
		pass "an area of HT code-blocks: with MatchOpenJPEG each area of three codestreams of OpenJPH's is the image of the same area of the Part 1 codestream that holds the same samples, from corners of each parity; not held to OpenJPEG, which has no picture of such an area"
	else
		fail "an area of HT code-blocks: $(printf '%s\n' "$out" | grep -E '^\s+labeled_chroma_test' | head -1 | cut -c1-160)"
	fi
	# A luma and color differences that are not of one depth: no image type
	# holds them and opj_decompress writes the components apart, so the
	# option changes nothing and every decode that returns an image refuses
	# the file in Decode's words, of Part 1 and of HT code-blocks alike.
	if named_tests TestMatchOpenJPEGRefusesLumaAndChromaOfUnlikeDepthsAsDecodeDoes; then
		pass "unlike depths under the option: with MatchOpenJPEG a luma and color differences of two depths at 4:2:0 or 4:2:2 are refused by name as without it, by every decode that returns an image, of both block coders; the planar decode and the metadata read them"
	else
		fail "unlike depths under the option: $(printf '%s\n' "$out" | grep -E '^\s+labeled_chroma_test' | head -1 | cut -c1-160)"
	fi
	# At a reduced resolution OpenJPEG's loops ask the corner at full size
	# and go through samples of the reduced grid, and the option pairs as
	# they do: its image of an image with an offset is opj_decompress -r's
	# picture. Where they read past the color differences they decoded
	# there is no picture, and the decode is refused by name; where there is
	# no color difference sample to decode, the option returns the
	# conversion of what a decode without it has.
	if named_tests TestMatchOpenJPEGPairsAsOpenJPEGsLoopsDo TestMatchOpenJPEGOfAReducedImageIsOpenJPEGsPictureOfIt \
		TestMatchOpenJPEGRefusesAReductionOpenJPEGReadsPastItsChromaFor TestMatchOpenJPEGConvertsWhereOpenJPEGDecodesNoChroma; then
		pass "a reduction as OpenJPEG pairs it: with MatchOpenJPEG a reduced decode of an image with an offset is opj_decompress -r 1's picture with no sample differing, the pairing is that of a port of its loops over 34,829 images, and a decode it reads past its chroma for is refused by name"
	else
		fail "a reduction as OpenJPEG pairs it: $(printf '%s\n' "$out" | grep -E '^\s+(labeled_chroma|openjpeg_arith)_test' | head -1 | cut -c1-160)"
	fi
	if named_tests TestMatchOpenJPEGReturnsOneSubsampledGridAsStored TestMatchOpenJPEGAndAFourthChannelOnAnotherGrid; then
		pass "one subsampled grid: with MatchOpenJPEG channels that are all subsampled alike are returned as stored at the image's size, which is OpenJPEG's one picture of them, and a fourth channel on another grid sends the option back to the label"
	else
		fail "one subsampled grid: $(printf '%s\n' "$out" | grep -E '^\s+labeled_chroma_test' | head -1 | cut -c1-160)"
	fi
	# A decode with no row or no column of the color differences: the option
	# returns one image of it, the conversion of what a decode without it
	# has. opj_decompress writes nothing of most, and of some areas of 4:2:0
	# one row that can go by the order of the tile-parts in the codestream,
	# which the option is not held to; where the tools are installed the
	# test holds them to writing only there and to changing with the order.
	if named_tests TestMatchOpenJPEGWithNoChromaSampleReturnsItsImageWhateverOpenJPEGWrites; then
		pass "no sample of the color differences: with MatchOpenJPEG each of 2,245 decodes of four codestreams with no row or no column of them returns the conversion of the planes a decode without it has, and so does each of 1,696 of a fifth with two of its tile-parts in each other's place"
	else
		fail "no sample of the color differences: $(printf '%s\n' "$out" | grep -E '^\s+openjpeg_nochroma_test' | head -1 | cut -c1-160)"
	fi
	# Pairing the color differences as OpenJPEG's loops do is done in the
	# plane of the decode, which is charged: the option holds no memory of
	# its own.
	if named_tests TestMatchOpenJPEGPairsInThePlaneItIsGiven; then
		pass "pairing in the plane: with MatchOpenJPEG the color differences of 16 shapes of 4:2:0 and 4:2:2 are paired with no allocation"
	else
		fail "pairing in the plane: $(printf '%s\n' "$out" | grep -E '^\s+openjpeg_arith_test' | head -1 | cut -c1-160)"
	fi
	# OpenJPEG's two conversions are computed in an int of 32 bits, which
	# holds their sums to 30 bits: the option converts to there, the same
	# on every processor, and refuses 31 by name.
	if named_tests TestOpenJPEGsConversionsAreItsSourceAsWrittenToTheDepthItsIntHolds TestMatchOpenJPEGRefusesChannelsDeeperThanOpenJPEGsIntHolds; then
		pass "OpenJPEG's int: with MatchOpenJPEG its two conversions are its source as written at 1 to 30 bits, in arithmetic of whole numbers, and channels of 31 bits, whose sums its int does not hold, are refused by name by every decode that converts them"
	else
		fail "OpenJPEG's int: $(printf '%s\n' "$out" | grep -E '^\s+openjpeg_deep_test' | head -1 | cut -c1-160)"
	fi

	# A decode area over a grid of tiles with offsets: only the tiles it
	# reaches are built, and the samples are OpenJPEG's.
	if ! command -v opj_compress >/dev/null 2>&1 || ! command -v opj_decompress >/dev/null 2>&1; then
		gap "area over tiles: OpenJPEG is not installed"
	elif named_tests TestOpenJPEGDecodesTheSameAreaInTiles; then
		pass "area over tiles: OpenJPEG returns the same samples of an area at every reduction, with offsets, subsampling, both wavelets and HT"
	else
		fail "area over tiles: $(printf '%s\n' "$out" | grep -E '^\s+area_tiles_test' | head -1 | cut -c1-160)"
	fi

	# What an HT file says of itself in Rsiz, CAP and COD (ISO/IEC 15444-15
	# Annex A). No reference looks at Ccap15, so the value is worked out from
	# the QCD beside it, and OpenJPH is asked to read the same files.
	if ! command -v ojph_compress >/dev/null 2>&1 || ! command -v ojph_expand >/dev/null 2>&1; then
		gap "HT capabilities: OpenJPH is not installed"
	elif named_tests TestCAPSaysWhatAnHTFileHolds TestOpenJPHReadsTheHTFiles; then
		pass "HT capabilities: Ccap15 names the transform and the magnitude bound the file has, lossless and lossy, and OpenJPH reads the files"
	else
		fail "HT capabilities: $(printf '%s\n' "$out" | grep -E '^\s+encode_ht_test' | head -1 | cut -c1-160)"
	fi

	# Component subsampling (XRsiz, YRsiz above 1).
	#
	# The components of a subsampled image sit on different grids, and one
	# sample of a subsampled component covers XRsiz by YRsiz samples of the
	# reference grid (A.5.1). This library used to write every component into
	# the output plane at its own index, so a half-resolution component landed
	# in a quarter of the plane and the rest stayed zero — 4091 of 4096 samples
	# wrong on the chroma of a 4:2:0 fixture, while the full-resolution
	# component beside it was exact.
	#
	# The comparison is against the fixture's own planes rather than against
	# opj_decompress's output, deliberately. The reference writes a subsampled
	# image through its own upsampling and layout convention, and comparing
	# against that reported 4075 of 4096 samples wrong for a component that was
	# in fact bit-exact. A control below establishes that the fixture is sound
	# before anything is concluded from it.
	#
	# scripts/subsampcmp reads the components with DecodeFloatConfig, which
	# returns them as stored, and holds the image DecodeConfig returns to the
	# same samples by the planes or bytes it holds. It does not read a color:
	# three components subsampled like a luma and two color differences come
	# back as an image.YCbCr where the codestream names no colorspace (defect
	# 190), and the colors of one are a conversion. Read through them, 23 rows
	# failed on planes that were exact: the two here, and after them every
	# row that reads three such components.
	if ! python3 - "$WORK/yuv420.raw" "$WORK/yuv422.raw" <<'SUBEOF'; then
import sys
w = h = 64
luma = bytes([(x * 3 + y) % 256 for y in range(h) for x in range(w)])
cw, ch = w // 2, h // 2
u = bytes([(x * 5 + y * 7) % 256 for y in range(ch) for x in range(cw)])
v = bytes([(x * 11 + y * 3) % 256 for y in range(ch) for x in range(cw)])
open(sys.argv[1], 'wb').write(luma + u + v)
u2 = bytes([(x * 5 + y * 7) % 256 for y in range(h) for x in range(cw)])
v2 = bytes([(x * 11 + y * 3) % 256 for y in range(h) for x in range(cw)])
open(sys.argv[2], 'wb').write(luma + u2 + v2)
SUBEOF
		gap "component subsampling: the fixture planes could not be written"
	else
		for spec in "420:2:2:1x1:2x2:2x2" "422:2:1:1x1:2x1:2x1"; do
			name=${spec%%:*}
			rest=${spec#*:}
			sdx=${rest%%:*}
			rest=${rest#*:}
			sdy=${rest%%:*}
			subs=${rest#*:}
			f="$WORK/sub_$name.j2k"
			if ! opj_compress -i "$WORK/yuv$name.raw" -o "$f" \
				-F "64,64,3,8,u@$subs" -n 3 -r 1 >/dev/null 2>&1; then
				gap "read subsampling $name: OpenJPEG could not produce a fixture"
				continue
			fi
			# Control: the reference must accept the fixture as the geometry it
			# was meant to be, or a disagreement below says nothing.
			geom=$(opj_dump -i "$f" 2>/dev/null | grep -cE "dx=$sdx, dy=$sdy")
			if [ "${geom:-0}" -lt 2 ]; then
				gap "read subsampling $name: the fixture does not declare two components at ${sdx}x${sdy}"
				continue
			fi
			if out=$(go run ./scripts/subsampcmp "$f" "$WORK/yuv$name.raw" "$sdx" "$sdy" 2>&1); then
				pass "read subsampling $name: every component lands on the reference grid exactly ($out)"
			else
				fail "read subsampling $name: $out"
			fi
		done
	fi

	# Writing subsampled components, read back by OpenJPEG.
	#
	# -upsample is what makes this measurable: it puts every component on the
	# reference grid, so one raw file carries all of them at a known size and
	# the expected value at each position is a closed form. Without it the
	# reference writes only the first component to a PGM, or refuses a raw file
	# whose components differ in size.
	#
	# A subsampled component also rules out the multiple component transform,
	# which mixes the first three sample by sample and so needs them on one
	# grid. Applying it anyway read past the end of the shorter plane.
	sub_write() {
		name=$1
		dx=$2
		dy=$3
		f="$WORK/subw_$name.j2k"
		shift 3
		if ! err=$(go run ./scripts/subsampgen "$f" 64 "$dx" "$dy" "$@" 2>&1); then
			fail "write subsampling $name: our encoder failed: $(echo "$err" | head -1 | cut -c1-90)"
			return
		fi
		if ! err=$(opj_decompress -i "$f" -o "$f.raw" -upsample 2>&1); then
			fail "write subsampling $name: OpenJPEG refused our codestream: $(echo "$err" | grep -i error | head -1 | cut -c1-70)"
			return
		fi
		if out=$(python3 - "$f.raw" "$dx" "$dy" <<'SUBWEOF'
import sys
d = open(sys.argv[1], 'rb').read()
dx, dy = int(sys.argv[2]), int(sys.argv[3])
w = h = 64
n = w * h
if len(d) < 4 * n:
    print("reference wrote %d bytes, expected %d" % (len(d), 4 * n))
    sys.exit(1)

def sample(c, x, y):
    if c == 0: return (x * 3 + y) % 256
    if c == 1: return (x + y * 5) % 256
    if c == 2: return (x * x + y * y) // 32 % 256
    return 255

bad = [0, 0, 0, 0]
for c in range(4):
    sx, sy = (dx, dy) if c in (1, 2) else (1, 1)
    for y in range(h):
        for x in range(w):
            want = sample(c, (x // sx) * sx, (y // sy) * sy)
            if d[c * n + y * w + x] != want:
                bad[c] += 1
print("per component %s of %d" % (bad, n))
sys.exit(1 if sum(bad) else 0)
SUBWEOF
		); then
			pass "write subsampling $name: OpenJPEG places every component exactly ($out)"
		else
			fail "write subsampling $name: $out"
		fi
	}

	sub_write "420" 2 2
	sub_write "422" 2 1
	sub_write "420_tiled" 2 2 32
	sub_write "422_tiled" 2 1 32
	sub_write "420_lossy" 2 2 0 1
	sub_write "411" 4 1

	# ---- positional progression orders over subsampled components ----------
	#
	# RPCL, PCRL and CPRL walk positions on the reference grid (B.12.1.3 to
	# B.12.1.5), and a component's precincts sit on that grid at a spacing
	# that depends on its subsampling. With chroma subsampled and more than
	# one precinct at a resolution, the packets of the components interleave
	# in a sequence that has to be computed from each component's own grid.
	# The encoder computed it as if no component were subsampled, and
	# OpenJPEG decoded the file to another image with no error: 3,623 of the
	# 4,608 samples of a 64x48 PCRL file with 4:2:0 chroma, and for CPRL 6,078
	# of 24,576 at 128x128. Nothing here wrote that combination. The rows
	# above subsample in LRCP with one precinct per resolution, where there is
	# no order to get wrong.
	#
	# A group is one subsampling, one order and one tiling, at each of three
	# precinct partitions, in both directions:
	#   - the oracle writes the image and has to return it, which is the
	#     control: where it does not, nothing is concluded and the group has a
	#     gap;
	#   - this library decodes the oracle's file;
	#   - the oracle decodes this library's file.
	# OpenJPEG is the oracle for the Part 1 block coder, on four components:
	# given three with subsampled chroma, opj_decompress takes them for YCbCr
	# and converts them. It reads this library's HT files too. It writes no
	# HT, so there its control is its own Part 1 file of the same geometry.
	# OpenJPH is the oracle for the HT block coder, on three components:
	# ojph_expand writes no raster of four.
	#
	# Reading was put right earlier (defect 40), and one row of the codestream
	# features section already holds it for RPCL on 4:2:0 planes from
	# OpenJPEG. The read rows here add PCRL and CPRL, 4:2:2, tiles, and
	# OpenJPH's files.
	#
	# The image is 128x128, so a 4:2:0 chroma component has four rows of 16x16
	# precincts at its highest resolution and two at the next. CPRL needs the
	# two: with one, the defect wrote it in the right sequence by coincidence.
	# The tiles are 80x80, so the second column and row of them begin inside a
	# precinct of every component at some resolution, which is the other half
	# of the standard's test for where a precinct starts: one starts at the
	# tile's own corner when the corner is not on the precinct grid.
	#
	# And they are 63x63, which is the case that half was wrong in, reading
	# and writing (defect 52). The standard's test is whether the resolution's
	# own first column, trx0, is on its precinct grid. The walk tested it
	# against the grid's spacing on the reference grid, which has the
	# component's subsampling in it, so the two parted where trx0 is a
	# multiple of the precinct size and not of twice it: no precinct starts
	# at such a tile's corner, the walk took one to start there, and came to
	# the same precinct again at the next multiple of the spacing. A chroma
	# component of the tile that begins at 63 begins at 32 at its highest
	# resolution and 16 at the next, and of the one that begins at 126 at 16
	# at its lowest, so every partition here has such a resolution: 32 is one
	# precinct of 32 and not two, and 16 one of 16. In 30x30 tiles of
	# this image this library decoded 9,972 of the 16,384 luma samples of
	# OpenJPEG's RPCL file wrong, and OpenJPEG refused most of what it wrote.
	# The last column and row of 63x63 tiles are two samples across, and one
	# of chroma.
	#
	# A tiling reaches this only through a corner of a particular kind, and
	# whoever changes the tile size has to keep one. For a component with
	# XRsiz above 1 and a resolution r of it, let S be XRsiz*2^(NL-r), the
	# reference grid samples to one sample of that resolution. The corner tx0
	# has to be less than S short of S*m*2^PPx for an m that is not a multiple
	# of XRsiz (the same for rows, with YRsiz and PPy). 63 and 126 are, as
	# above. 80 is not, nor is any multiple of XRsiz*2^NL, 8 here, nor the
	# origin, which is all that the rows before these had: every file of the
	# 63x63 groups meets the condition and no file of the other groups does.
	# pos_corner computes it, and a group in POS_CORNER tiles that does not
	# meet it is a gap.
	POS="$WORK/position"
	POSN=128
	POS_CORNER=63
	mkdir -p "$POS"

	# pos_corner TILE DX DY EXPONENTS: whether some tile of the image begins
	# at a corner of that kind, for a component subsampled by DX and DY, two
	# decomposition levels and the precinct exponents given as this library's
	# option has them: lowest resolution first, WIDTHxHEIGHT or one number,
	# the last entry holding for the resolutions above it.
	pos_corner() {
		python3 - "$POSN" "$1" "$2" "$3" "$4" <<'POSEOF'
import sys
n, tile, dx, dy = (int(v) for v in sys.argv[1:5])
exps = [tuple(int(e) for e in (s.split('x') * 2)[:2]) for s in sys.argv[5].split(',')]
levels = 2

def reached(sub, axis):
    if sub <= 1 or tile <= 0:
        return False
    for t0 in range(tile, n, tile):
        for r in range(levels + 1):
            pp = exps[min(r, len(exps) - 1)][axis]
            s = sub << (levels - r)
            first, last = -(-t0 // s), -(-min(t0 + tile, n) // s)
            if last > first and first % (1 << pp) == 0 and first % (sub << pp) != 0 and t0 % (s << pp) != 0:
                return True
    return False

sys.exit(0 if reached(dx, 0) or reached(dy, 1) else 1)
POSEOF
	}
	# name | this library's exponents, lowest resolution first | opj_compress
	# -c, highest first | ojph_compress -precincts, lowest first | the
	# exponents as opj_dump prints them
	POS_PRECINCTS='16|4|[16,16],[16,16],[16,16]|{16,16},{16,16},{16,16}|(4,4) (4,4) (4,4)
32x16|5x4|[32,16],[32,16],[32,16]|{32,16},{32,16},{32,16}|(5,4) (5,4) (5,4)
8-16-32|3,4,5|[32,32],[16,16],[8,8]|{8,8},{16,16},{32,32}|(3,3) (4,4) (5,5)'

	# pos_declares FILE ORDER EXPONENTS DX DY TILE: whether a codestream's
	# main header declares the geometry its group is about, as opj_dump reads
	# it: the progression order, the precinct exponents for at least three
	# components, two components subsampled by DX and DY, and the tile size.
	#
	# Every order is the same sequence over one precinct per resolution, and
	# over components on one grid the defect did not show. A tool that
	# dropped an option would leave a file every row here passes on, having
	# measured nothing, so the oracle's file is held to this before it is a
	# control and this library's before its decode is a result.
	pos_declares() {
		local d prg tile=$6
		# opj_dump prints the order with C's %#x, which writes zero as "0"
		# and every other value with "0x" before it.
		case $2 in LRCP) prg=0 ;; RLCP) prg=0x1 ;; RPCL) prg=0x2 ;; PCRL) prg=0x3 ;; CPRL) prg=0x4 ;; *) return 1 ;; esac
		[ "$tile" -gt 0 ] || tile=$POSN
		d=$(opj_dump -i "$1" 2>/dev/null) || return 1
		[ "$(grep -c "prg=$prg\$" <<<"$d")" -ge 1 ] &&
			[ "$(grep -cF "preccintsize (w,h)=$3 " <<<"$d")" -ge 3 ] &&
			[ "$(grep -c "dx=$4, dy=$5\$" <<<"$d")" -eq 2 ] &&
			grep -q "tdx=$tile, tdy=$tile\$" <<<"$d"
	}

	# pos_planes NAME DX DY: the planes of scripts/subsampgen's image, with
	# components 1 and 2 decimated. p4 holds all four on their own grids, p3
	# the first three, and up4 all four with the decimated ones replicated
	# back onto the reference grid, which is what opj_decompress -upsample
	# writes.
	pos_planes() {
		python3 - "$POSN" "$2" "$3" "$POS/p4_$1.raw" "$POS/p3_$1.yuv" "$POS/up4_$1.raw" <<'POSEOF'
import sys
n, dx, dy = int(sys.argv[1]), int(sys.argv[2]), int(sys.argv[3])

def sample(c, x, y):
    if c == 0: return (x * 3 + y) % 256
    if c == 1: return (x + y * 5) % 256
    if c == 2: return (x * x + y * y) // 32 % 256
    return 255

own, up = [], []
for c in range(4):
    sx, sy = (dx, dy) if c in (1, 2) else (1, 1)
    own.append(bytes(sample(c, x, y) for y in range(0, n, sy) for x in range(0, n, sx)))
    up.append(bytes(sample(c, x // sx * sx, y // sy * sy) for y in range(n) for x in range(n)))
open(sys.argv[4], 'wb').write(b''.join(own))
open(sys.argv[5], 'wb').write(b''.join(own[:3]))
open(sys.argv[6], 'wb').write(b''.join(up))
POSEOF
	}

	# pos_differ GOT WANT: how many bytes of two rasters differ, as text.
	pos_differ() {
		if [ "$(wc -c <"$1" | tr -d ' ')" != "$(wc -c <"$2" | tr -d ' ')" ]; then
			echo "a raster of $(wc -c <"$1" | tr -d ' ') bytes where the source is $(wc -c <"$2" | tr -d ' ')"
		else
			echo "$(cmp -l "$1" "$2" | wc -l | tr -d ' ') of $(wc -c <"$2" | tr -d ' ') samples differ"
		fi
	}

	# pos_row DIRECTION LABEL WHAT TESTED FAILURES: one row for one direction
	# of one group. TESTED lists the precinct partitions measured, and
	# FAILURES what went wrong at any of them. A row with nothing measured is
	# not printed: its control failed, and the gap has said so.
	pos_row() {
		if [ -n "$5" ]; then
			fail "$1 $poskind $2: $3:$5"
		elif [ -n "$4" ]; then
			pass "$1 $poskind $2: $3, at precincts$4"
		fi
	}

	# pos_group NAME DX DY ORDER TILE
	pos_group() {
		sub=$1
		dx=$2
		dy=$3
		po=$4
		tile=$5
		# What a row calls its order: the three that walk positions are
		# what this block is about, and LRCP and RLCP are here beside them.
		poskind="position order"
		case $po in LRCP | RLCP) poskind="progression order" ;; esac
		label="$sub $po"
		stem="${sub}_${po}_$tile"
		opjtile=""
		ojphtile=""
		if [ "$tile" -gt 0 ]; then
			label="$label in ${tile}x$tile tiles"
			opjtile="-t $tile,$tile"
			ojphtile="-tile_size {$tile,$tile}"
		fi

		if [ "$tile" = "$POS_CORNER" ]; then
			ctlbad=""
			while IFS='|' read -r vname ours _ <&3; do
				pos_corner "$tile" "$dx" "$dy" "$ours" || ctlbad="$ctlbad $vname"
			done 3<<<"$POS_PRECINCTS"
			if [ -n "$ctlbad" ]; then
				gap "position order $label: no tile begins where defect 52 showed at precincts$ctlbad, so the rows that are here to hold it would not"
				return
			fi
		fi

		ctlbad="" tested="" rd="" wr="" wrht=""
		while IFS='|' read -r vname ours opjc _ declared <&3; do
			f="$POS/opj_${stem}_$vname"
			# shellcheck disable=SC2086  # the tile option is two words or none
			if ! opj_compress -i "$POS/p4_$sub.raw" -o "$f.j2k" \
				-F "$POSN,$POSN,4,8,u@1x1:${dx}x$dy:${dx}x$dy:1x1" \
				-n 3 -r 1 -mct 0 -p "$po" -c "$opjc" $opjtile >/dev/null 2>&1 ||
				! pos_declares "$f.j2k" "$po" "$declared" "$dx" "$dy" "$tile" ||
				! opj_decompress -i "$f.j2k" -o "$f.raw" -upsample >/dev/null 2>&1 ||
				! cmp -s "$f.raw" "$POS/up4_$sub.raw"; then
				ctlbad="$ctlbad $vname"
				continue
			fi
			tested="$tested $vname"
			if ! out=$("$POS/subsampcmp" "$f.j2k" "$POS/p4_$sub.raw" "$dx" "$dy" 2>&1); then
				rd="$rd $vname: $(echo "$out" | head -1 | cut -c1-60);"
			fi
			for coder in 0 1; do
				g="$POS/ours_${stem}_${vname}_$coder"
				bad=""
				if ! err=$("$POS/subsampgen" "$g.j2k" "$POSN" "$dx" "$dy" "$tile" 0 \
					"order=$po" "precincts=$ours" "ht=$coder" 2>&1); then
					bad="our encoder failed: $(echo "$err" | head -1 | cut -c1-60)"
				elif ! pos_declares "$g.j2k" "$po" "$declared" "$dx" "$dy" "$tile"; then
					bad="the file does not declare the order, precincts, subsampling and tiles asked for"
				elif ! err=$(opj_decompress -i "$g.j2k" -o "$g.raw" -upsample 2>&1); then
					bad="OpenJPEG refused it: $(echo "$err" | grep -i error | head -1 | cut -c1-60)"
				elif ! cmp -s "$g.raw" "$POS/up4_$sub.raw"; then
					bad=$(pos_differ "$g.raw" "$POS/up4_$sub.raw")
				fi
				if [ -n "$bad" ] && [ "$coder" = 0 ]; then
					wr="$wr $vname: $bad;"
				elif [ -n "$bad" ]; then
					wrht="$wrht $vname: $bad;"
				fi
			done
		done 3<<<"$POS_PRECINCTS"
		if [ -n "$ctlbad" ]; then
			gap "$poskind $label: OpenJPEG does not write this geometry and return it at precincts$ctlbad, so nothing is concluded from it there"
		fi
		pos_row read "$label, Part 1" "we decode OpenJPEG's file exactly" "$tested" "$rd"
		pos_row write "$label, Part 1" "OpenJPEG decodes it exactly" "$tested" "$wr"
		pos_row write "$label, HT" "OpenJPEG decodes it exactly" "$tested" "$wrht"

		if ! have ojph_compress || ! have ojph_expand; then
			gap "$poskind $label: OpenJPH not installed; the HT rows against it are unchecked"
			return
		fi
		ctlbad="" tested="" rd="" wr=""
		while IFS='|' read -r vname ours _ ojphc declared <&3; do
			f="$POS/ojph_${stem}_$vname"
			# shellcheck disable=SC2086  # the tile option is two words or none
			if ! ojph_compress -i "$POS/p3_$sub.yuv" -o "$f.j2c" -dims "{$POSN,$POSN}" \
				-num_comps 3 -signed false -bit_depth 8 -downsamp "{1,1},{$dx,$dy},{$dx,$dy}" \
				-num_decomps 2 -reversible true -prog_order "$po" -precincts "$ojphc" \
				$ojphtile >/dev/null 2>&1 ||
				! pos_declares "$f.j2c" "$po" "$declared" "$dx" "$dy" "$tile" ||
				! ojph_expand -i "$f.j2c" -o "$f.yuv" >/dev/null 2>&1 ||
				! cmp -s "$f.yuv" "$POS/p3_$sub.yuv"; then
				ctlbad="$ctlbad $vname"
				continue
			fi
			tested="$tested $vname"
			if ! out=$("$POS/subsampcmp" "$f.j2c" "$POS/p3_$sub.yuv" "$dx" "$dy" 2>&1); then
				rd="$rd $vname: $(echo "$out" | head -1 | cut -c1-60);"
			fi
			g="$POS/ours3_${stem}_$vname"
			if ! err=$("$POS/subsampgen" "$g.j2c" "$POSN" "$dx" "$dy" "$tile" 0 \
				"order=$po" "precincts=$ours" ht=1 comps=3 2>&1); then
				wr="$wr $vname: our encoder failed: $(echo "$err" | head -1 | cut -c1-60);"
			elif ! pos_declares "$g.j2c" "$po" "$declared" "$dx" "$dy" "$tile"; then
				wr="$wr $vname: the file does not declare the order, precincts, subsampling and tiles asked for;"
			elif ! err=$(ojph_expand -i "$g.j2c" -o "$g.yuv" 2>&1); then
				wr="$wr $vname: OpenJPH refused it: $(echo "$err" | grep -oE 'ojph error.*' | head -1 | cut -c1-60);"
			elif ! cmp -s "$g.yuv" "$POS/p3_$sub.yuv"; then
				wr="$wr $vname: $(pos_differ "$g.yuv" "$POS/p3_$sub.yuv");"
			fi
		done 3<<<"$POS_PRECINCTS"
		if [ -n "$ctlbad" ]; then
			gap "$poskind $label: OpenJPH does not write this geometry and return it at precincts$ctlbad, so nothing is concluded from it there"
		fi
		pos_row read "$label, HT" "we decode OpenJPH's file exactly" "$tested" "$rd"
		pos_row write "$label, HT" "OpenJPH decodes it exactly" "$tested" "$wr"
	}

	if ! go build -o "$POS/subsampgen" ./scripts/subsampgen >/dev/null 2>&1 ||
		! go build -o "$POS/subsampcmp" ./scripts/subsampcmp >/dev/null 2>&1; then
		fail "position orders over subsampled components: the generator and the comparer do not build"
	elif ! pos_planes 420 2 2 || ! pos_planes 422 2 1; then
		gap "position orders over subsampled components: the fixture planes could not be written"
	else
		for spec in "420 2 2" "422 2 1"; do
			for po in RPCL PCRL CPRL; do
				for tile in 0 80 "$POS_CORNER"; do
					# shellcheck disable=SC2086  # the spec is three words on purpose
					pos_group $spec "$po" "$tile"
				done
			done
		done

		# LRCP and RLCP put position innermost, so they do not walk it and
		# neither defect above was in them. They are here because nothing
		# else in the gate codes subsampled components with a precinct
		# partition in those two orders, in either direction: the
		# subsampling rows before this block have one precinct a resolution.
		# Measured once by hand they were exact, which is not the same as
		# being held.
		for po in LRCP RLCP; do
			pos_group 420 2 2 "$po" 0
		done

		# ---- a decode area where the grids differ ------------------------
		#
		# Config.DecodeArea is a rectangle of the reference grid, counted
		# from the image's corner. To leave out the code-blocks that cannot
		# reach it, the decoder compared it with each block's place on its
		# own component's grid, in the codestream's coordinates, as if those
		# were the same thing (defect 55). They are for a component that is
		# not subsampled in an image at the origin, which is all any region
		# check had. With 4:2:0 chroma a block was taken to end at half of
		# where it does, and with an image offset every block was displaced
		# by the offset: the rectangle came back with other samples and no
		# error, 772 and 784 of the 784 chroma samples of the bottom right
		# 28x28 of the first file here and 1,592 of 1,600 of the top left
		# 40x40 of the second.
		#
		# Each file is OpenJPEG's and lossless, and the control is that
		# OpenJPEG returns its source. A rectangle of the source is then
		# what a rectangle of the file has to decode to, whoever decodes it.
		# The rectangles are the four corners and the middle.
		f="$POS/area_420.j2k"
		if ! opj_compress -i "$POS/p4_420.raw" -o "$f" -F "$POSN,$POSN,4,8,u@1x1:2x2:2x2:1x1" \
			-n 3 -r 1 -mct 0 >/dev/null 2>&1 ||
			! opj_decompress -i "$f" -o "$f.raw" -upsample >/dev/null 2>&1 ||
			! cmp -s "$f.raw" "$POS/up4_420.raw"; then
			gap "decode area over subsampled components: OpenJPEG does not write the file and return it"
		else
			bad=""
			for area in "0 0 40 40" "100 0 128 30" "0 96 36 128" "100 100 128 128" "40 44 100 90"; do
				# shellcheck disable=SC2086  # the rectangle is four words on purpose
				if ! out=$("$POS/subsampcmp" "$f" "$POS/p4_420.raw" 2 2 $area 2>&1); then
					bad="$bad ($area): $(echo "$out" | head -1 | cut -c1-50);"
				fi
			done
			if [ -n "$bad" ]; then
				fail "read a decode area of OpenJPEG's file with 4:2:0 components:$bad"
			else
				pass "read a decode area of OpenJPEG's file with 4:2:0 components: five rectangles, each component exact"
			fi
		fi
		f="$POS/area_offset"
		if ! python3 scripts/mkpgm.py "$f.pgm" 128 96 7 >/dev/null 2>&1 ||
			! opj_compress -i "$f.pgm" -o "$f.j2k" -n 3 -d 97,61 >/dev/null 2>&1 ||
			! opj_decompress -i "$f.j2k" -o "$f.ref.pgm" >/dev/null 2>&1 ||
			[ "$(cmp_raster "$f.ref.pgm" "$f.pgm")" != "exact" ] ||
			[ "$(opj_dump -i "$f.j2k" 2>/dev/null | grep -c 'x0=97, y0=61$')" -lt 1 ]; then
			gap "decode area of an image with an offset: OpenJPEG does not write the file at (97,61) and return it"
		else
			bad=""
			for area in "0 0 40 40" "100 0 128 30" "0 70 36 96" "100 70 128 96" "40 30 100 70"; do
				# shellcheck disable=SC2086  # the rectangle is four words on purpose
				out=$(go run ./scripts/decodecmp "$f.j2k" "$f.ref.pgm" $area 2>&1 | head -1)
				[ "$out" = "0" ] || bad="$bad ($area): ${out:0:50};"
			done
			if [ -n "$bad" ]; then
				fail "read a decode area of OpenJPEG's file with an image offset of (97,61):$bad"
			else
				pass "read a decode area of OpenJPEG's file with an image offset of (97,61): five rectangles, counted from the image's corner, each exact"
			fi
		fi
	fi

	# Packet length markers: PLT in every tile-part header, TLM in the main
	# header.
	#
	# These do not change the image, so a decode check alone is close to
	# vacuous: a decoder that ignores both markers returns the right pixels
	# whatever they contain. The marker that is present but malformed is the
	# real risk, and it is silent — OpenJPEG reported our first TLM as "not of
	# expected size" and carried on decoding perfectly, because Stlm claimed a
	# two-byte tile index (0x60) where a one-byte one was written (0x50). So
	# what is asserted here is that the reference parses the main header with
	# no diagnostic at all, not merely that the pixels survive.
	plt_write() {
		name=$1
		shift
		# Three components come back as P6; anything else as P5. The reference
		# raster's own format is what the comparison is against.
		local ext=pgm
		[ "${4:-1}" = 3 ] && ext=ppm
		f="$WORK/plt_$name.j2k"
		if ! ref=$(go run "$WORK/p1enc.go" "$f" "$@" 2>&1); then
			fail "write PLT/TLM $name: our encoder failed: $(echo "$ref" | head -1)"
			return
		fi
		if ! err=$(opj_decompress -i "$f" -o "$f.out.$ext" 2>&1); then
			fail "write PLT/TLM $name: OpenJPEG refused our codestream: $(echo "$err" | grep -i error | head -1 | cut -c1-70)"
			return
		fi
		if ! d=$(cmp_raster "$f.out.$ext" "$ref"); then
			fail "write PLT/TLM $name: $d"
			return
		fi
		if command -v opj_dump >/dev/null 2>&1; then
			diag=$(opj_dump -i "$f" 2>&1 | grep -iE "warning|error" | head -1)
			if [ -n "$diag" ]; then
				fail "write PLT/TLM $name: the reference decodes it but complains: $(echo "$diag" | cut -c1-95)"
				return
			fi
			pass "write PLT/TLM $name: OpenJPEG decodes it exactly and parses both markers without complaint"
		else
			pass "write PLT/TLM $name: OpenJPEG decodes it exactly (opj_dump absent, markers not inspected)"
		fi
	}

	# p1enc argument 11 turns the markers on.
	plt_write "plain" 64 3 0 1 8 1 0 0 0 1
	plt_write "precincts" 64 3 0 1 8 1 0 0 5 1
	plt_write "tiled" 128 3 64 1 8 1 0 0 5 1
	plt_write "rgb" 64 3 0 3 8 1 0 0 5 1
	plt_write "layers3" 64 3 0 1 8 3 0 0 5 1
	# Past the limits of the smallest TLM. 289 tiles is the first count whose
	# indices do not fit the one-byte Ttlm this library always wrote: tile 256
	# was listed as tile 0, and opj_dump said "tile 256 has no registered
	# tile-part in TLM marker segments" while decoding every pixel correctly.
	# 13225 tiles is more entries than one segment holds, where TLM used to be
	# left out without a word; it now continues into a second segment. Every
	# case above has at most four tiles.
	plt_write "289_tiles" 136 2 8 1 8 1 0 0 0 1
	plt_write "13225_tiles" 230 1 2 1 8 1 0 0 0 1

	# One tile-part per resolution: Options.TilePartsPerResolution, OpenJPH's
	# "-tileparts R". DICOM HTJ2K Lossless RPCL relies on TLM marking where
	# each resolution ends, so the structure is asserted from the bytes, not
	# only the pixels: every tile is as many tile-parts as it has
	# resolutions, TPsot counts up from zero, TNsot gives the count, and TLM
	# lists every tile-part with its tile index and Psot, in order. A decoder
	# that reads only the first tile-part of a tile -- which this library's
	# did -- returns the right dimensions holding the lowest resolution, so
	# the pixel check matters as much.
	tp_structure() {
		python3 - "$1" "$2" <<'PYEOF'
import struct, sys
cs = open(sys.argv[1], 'rb').read(); nres = int(sys.argv[2])
p = 2; tlm = []
while struct.unpack('>H', cs[p:p+2])[0] != 0xFF90:
    m, n = struct.unpack('>HH', cs[p:p+4])
    if m == 0xFF55:
        body = cs[p+4:p+2+n]; stlm = body[1]
        st = (stlm >> 4) & 3; sp = 4 if stlm & 0x40 else 2
        q = 2
        while q + st + sp <= len(body):
            t = int.from_bytes(body[q:q+st], 'big') if st else 0
            tlm.append((t, int.from_bytes(body[q+st:q+st+sp], 'big'))); q += st + sp
        if q != len(body):
            print("TLM body is not a whole number of %d-byte entries" % (st + sp)); sys.exit(1)
    p += 2 + n
sots = []
while struct.unpack('>H', cs[p:p+2])[0] == 0xFF90:
    isot, psot, tp, tn = struct.unpack('>HIBB', cs[p+4:p+12])
    sots.append((isot, psot, tp, tn)); p += psot
if cs[p:] != b'\xff\xd9':
    print("Psot does not walk the codestream to EOC"); sys.exit(1)
seen = {}
for isot, psot, tp, tn in sots:
    if tp != seen.get(isot, 0) or tn != nres:
        print("tile %d tile-part TPsot=%d TNsot=%d, want %d of %d" % (isot, tp, tn, seen.get(isot, 0), nres)); sys.exit(1)
    seen[isot] = tp + 1
if any(v != nres for v in seen.values()):
    print("a tile has %s tile-parts, want %d" % (sorted(set(seen.values())), nres)); sys.exit(1)
if [(i, l) for i, l, _, _ in sots] != tlm:
    print("TLM lists %d tile-parts that disagree with the %d SOT segments" % (len(tlm), len(sots))); sys.exit(1)
print("%d tile-parts, %d in TLM" % (len(sots), len(tlm)))
PYEOF
	}
	tp_write() {
		name=$1
		shift
		local f="$WORK/tp_$name.j2k" nres=$2 ht=${12:-0} ext=pgm
		[ "${4:-1}" = 3 ] && ext=ppm
		if ! ref=$(go run "$WORK/p1enc.go" "$f" "$@" 2>&1); then
			fail "write tile-parts per resolution $name: our encoder failed: $(echo "$ref" | head -1)"
			return
		fi
		if ! st=$(tp_structure "$f" "$nres"); then
			fail "write tile-parts per resolution $name: $st"
			return
		fi
		if ! err=$(opj_decompress -i "$f" -o "$f.out.$ext" 2>&1); then
			fail "write tile-parts per resolution $name: OpenJPEG refused our codestream: $(echo "$err" | grep -i error | head -1 | cut -c1-70)"
			return
		fi
		if ! d=$(cmp_raster "$f.out.$ext" "$ref"); then
			fail "write tile-parts per resolution $name: OpenJPEG: $d"
			return
		fi
		if have opj_dump; then
			diag=$(opj_dump -i "$f" 2>&1 | grep -iE "warning|error" | head -1)
			if [ -n "$diag" ]; then
				fail "write tile-parts per resolution $name: the reference decodes it but complains: $(echo "$diag" | cut -c1-95)"
				return
			fi
		fi
		local who="OpenJPEG decodes"
		if [ "$ht" != 0 ] && have ojph_expand; then
			if ! ojph_expand -i "$f" -o "$f.ojph.$ext" >/dev/null 2>&1; then
				fail "write tile-parts per resolution $name: OpenJPH refused our codestream"
				return
			fi
			if ! d=$(cmp_raster "$f.ojph.$ext" "$ref"); then
				fail "write tile-parts per resolution $name: OpenJPH: $d"
				return
			fi
			who="OpenJPEG and OpenJPH decode"
		fi
		pass "write tile-parts per resolution $name ($st): $who it exactly"
	}

	# Arguments as p1enc: size nres tile comps depth layers quality order
	# precexp pktlen tileparts ht. Order 2 is RPCL, 1 RLCP, 0 LRCP.
	tp_write "ht_rpcl_tlm" 64 4 0 1 8 1 0 2 0 1 1 1
	tp_write "ht_rpcl_16bit" 64 5 0 1 16 1 0 2 0 1 1 1
	tp_write "ht_rpcl_precincts" 64 4 0 1 8 1 0 2 4 1 1 1
	tp_write "ht_rpcl_tiled" 128 3 64 1 8 1 0 2 0 1 1 1
	tp_write "ht_rpcl_rgb" 64 4 0 3 8 1 0 2 0 1 1 1
	tp_write "p1_rlcp_layers3" 64 4 0 1 8 3 0 1 0 1 1 0
	tp_write "p1_lrcp" 64 3 0 1 8 1 0 0 0 1 1 0
	# Tiles too small to have samples at their lowest resolutions. 101 pixels
	# in 50-pixel tiles leaves a last row and column one pixel wide, and at six
	# resolutions those tiles hold nothing at the three lowest. tp_structure
	# wants as many tile-parts as resolutions for every tile, so this fails
	# unless an empty resolution gets an empty tile-part -- which is what
	# keeps tile-part k meaning resolution k, and what OpenJPH writes. Every
	# fixture above is big enough that no resolution is empty.
	tp_write "ht_rpcl_empty_resolutions" 101 6 50 1 8 1 0 2 0 1 1 1
	tp_write "p1_rlcp_empty_resolutions" 101 6 50 1 8 1 0 1 0 1 1 0

	# TLM without PLT: Options.WriteTilePartLengths, OpenJPH's "-tlm_marker"
	# on its own. tp_write checks that TLM lists every tile-part as the SOT
	# segments have it and that both references decode the file; what is added
	# here is that no tile-part header carries a PLT, which is the point of
	# asking for one marker and not the other. Argument 11 (PLT and TLM) is 0
	# and argument 14 (TLM only) is 1.
	no_plt() {
		python3 - "$1" <<'PYEOF'
import struct, sys
cs = open(sys.argv[1], 'rb').read(); p = 2
while struct.unpack('>H', cs[p:p+2])[0] != 0xFF90:
    p += 2 + struct.unpack('>H', cs[p+2:p+4])[0]
n = 0
while cs[p:p+2] == b'\xff\x90':
    psot = struct.unpack('>I', cs[p+6:p+10])[0]; q = p + 12
    while cs[q:q+2] != b'\xff\x93':
        if cs[q:q+2] == b'\xff\x58':
            print("tile-part %d carries a PLT" % n); sys.exit(1)
        q += 2 + struct.unpack('>H', cs[q+2:q+4])[0]
    n += 1; p += psot
PYEOF
	}
	for spec in "ht_rpcl:64 4 0 1 8 1 0 2 0 0 1 1 1" "ht_rpcl_tiled:128 3 64 1 8 1 0 2 0 0 1 1 1" "p1_rlcp:64 4 0 1 8 1 0 1 0 0 1 0 1"; do
		# tp_write sets $name itself, so the case is kept under another one.
		tlmcase=${spec%%:*}
		# shellcheck disable=SC2086
		tp_write "tlm_only_$tlmcase" ${spec#*:}
		if [ ! -f "$WORK/tp_tlm_only_$tlmcase.j2k" ]; then
			fail "write TLM without PLT $tlmcase: no codestream was written"
		elif out=$(no_plt "$WORK/tp_tlm_only_$tlmcase.j2k"); then
			pass "write TLM without PLT $tlmcase: no tile-part header carries a PLT"
		else
			fail "write TLM without PLT $tlmcase: $out"
		fi
	done

	# The split of a tile-part's packet lengths into PLT segments, at the
	# one size where it can be held to a reference: 65,536 packets in one
	# tile-part, four more than a segment holds when every length takes one
	# byte (A.7.3: Lplt is at most 65,535). OpenJPEG writes Zplt 0 with as
	# many lengths as fit and Zplt 1 with the rest, each segment ending on a
	# completed length, and so must this encoder: the same number in each
	# segment, the lengths adding up to the packet data, and OpenJPEG
	# returning the image from the file. Past 256 segments, which no encode
	# here reaches, the writer is held where the segments are made.
	f="$WORK/plt2.j2k"
	if ! ref=$(go run "$WORK/p1enc.go" "$f" 2048 1 0 1 8 1 0 0 3 1 2>&1); then
		fail "PLT in two segments: our encoder failed: $(echo "$ref" | head -1)"
	elif ! opj_compress -i "$ref" -o "$WORK/plt2_opj.j2k" -n 1 -c "[8,8]" -PLT >/dev/null 2>&1; then
		gap "PLT in two segments: OpenJPEG could not write the control"
	elif ! out=$(
		python3 - "$f" "$WORK/plt2_opj.j2k" 2>&1 <<'PYEOF'
import struct, sys

def segments(path):
    d = open(path, 'rb').read()
    p = 2
    while d[p:p+2] != b'\xff\x90':
        p += 2 + struct.unpack('>H', d[p+2:p+4])[0]
    psot = struct.unpack('>I', d[p+6:p+10])[0]
    end = p + psot if psot else len(d) - 2
    q, segs, total = p + 12, [], 0
    while d[q:q+2] != b'\xff\x93':
        n = struct.unpack('>H', d[q+2:q+4])[0]
        if d[q:q+2] == b'\xff\x58':
            body, count, v = d[q+5:q+2+n], 0, 0
            if body[-1] & 0x80:
                sys.exit("%s: a PLT segment ends inside a length" % path)
            for b in body:
                v = v << 7 | (b & 0x7F)
                if not b & 0x80:
                    count, total, v = count + 1, total + v, 0
            segs.append((d[q+4], count))
        q += 2 + n
    if total != end - q - 2:
        sys.exit("%s: the lengths add up to %d and the tile-part holds %d bytes of packets" % (path, total, end - q - 2))
    return segs

ours, theirs = segments(sys.argv[1]), segments(sys.argv[2])
if sum(n for _, n in theirs) != 65536 or len(theirs) < 2:
    sys.exit("the control lists %s, which is not 65,536 packets in several segments" % theirs)
if ours != theirs:
    sys.exit("our segments are %s (Zplt, lengths) and OpenJPEG's %s" % (ours, theirs))
print(", ".join("Zplt %d with %d lengths" % s for s in ours))
PYEOF
	); then
		fail "PLT in two segments: $(echo "$out" | head -1 | cut -c1-120)"
	elif ! opj_decompress -i "$f" -o "$f.out.pgm" >/dev/null 2>&1 || [ "$(cmp_raster "$f.out.pgm" "$ref")" != exact ]; then
		fail "PLT in two segments: OpenJPEG does not return the image from our file"
	else
		pass "PLT in two segments: 65,536 packets in a tile-part are listed as OpenJPEG lists them ($out), and OpenJPEG returns the image"
	fi

	# An index built from the markers must name the same packets, at the same
	# byte ranges, as one built by parsing every packet header; and it must
	# cost the headers rather than the file.
	if named_tests TestPLTIndex; then
		cost=$(printf '%s\n' "$out" | sed -n 's/.*size *\([0-9]* *: indexed .*\)$/\1/p' | tail -1)
		pass "PLT index: built from the markers, identical to the walked index (${cost:-measured})"
	else
		fail "PLT index: $(printf '%s\n' "$out" | grep -E 'lengthmarkers_index_test' | head -1 | cut -c1-110)"
	fi

	# The same with SOP segments in front of the packets, which the check
	# above never had. A PLT length has to count the segment, or the lengths do
	# not add up to where the packets are: OpenJPEG counts it, and this library
	# left it out in v1.5.9 to v1.5.12, so that the index of its own file had
	# every packet after the first six bytes early for each SOP before it.
	# Neither reference decoder uses the lengths, so nothing else noticed.
	#
	# The first test reads the bytes of OpenJPEG's file and of this library's:
	# the lengths lead from one SOP to the next and add up to the data. The
	# second holds the index to the SOP segments and to the packets as found
	# by parsing them, and the progressive decoder to the full decode. The
	# third reads two files v1.5.12 wrote in the old form, which are told apart
	# by their bytes; the fourth works that judgement case by case, and the
	# fifth cuts files of both forms at every byte, OpenJPEG's with an SOP in
	# front of some packets only among them, and holds the index of each
	# prefix to the index of the whole. The inventory measures the first two
	# properties on files written on the spot.
	if named_tests TestPLTLengthsLeadFromSOPToSOP TestPacketIndexOfSOPAndPLTFilesIsThePackets TestPLTOfReleases159To1512IsRead TestPLTOnTheData TestPLTFormIsToldAtEveryCut; then
		pass "PLT with SOP: the lengths count the SOP segment as OpenJPEG's do, the index is the packets' own boundaries, and files of v1.5.9 to v1.5.12 are still read"
	else
		fail "PLT with SOP: $(printf '%s\n' "$out" | grep -E '_test\.go' | head -1 | cut -c1-120)"
	fi

	# What one tile-part header can list. Zplt is one byte and counts the PLT
	# segments of a header, so 256 of them are all there can be, and the
	# writer used to stop there and return a list short of the packets it was
	# given. It is an error now, as it is in OpenJPEG's writer. The count is
	# millions of packets in one tile-part, which no encode here builds, so
	# the test calls the writer as the encoder does: 256 full segments read
	# back whole, and one length more refused.
	if named_tests TestGeneratePLTRefusesWhatItCannotWrite TestPLTSegmentsSplit; then
		pass "PLT segments: 256 of them are written whole and read back, and a tile-part whose packets need more is an error, not a short list"
	else
		fail "PLT segments: $(printf '%s\n' "$out" | grep -E '_test\.go' | head -1 | cut -c1-120)"
	fi

	# The order of a header's PLT segments. They are one list, "concatenated,
	# in the order of increasing Zplt" (A.7.3), which need not be the order
	# they are written in. The packet index joined them as they came: with
	# Zplt 1 written before Zplt 0 it gave every packet the length of another,
	# with no error. Neither reference writes them so, and neither uses the
	# lengths, so the test is held to the clause: OpenJPEG's own file, each
	# tile-part's list cut in two, in order and the other way round, against
	# the SOP segments in the file. The inventory makes the same file on the
	# spot and has OpenJPEG decode it.
	if named_tests TestPLTSegmentsAreJoinedByZplt; then
		pass "PLT segments by Zplt: the packet index joins a header's segments in the order of their index, whichever is written first, and refuses two with one index"
	else
		fail "PLT segments by Zplt: $(printf '%s\n' "$out" | grep -E '_test\.go' | head -1 | cut -c1-120)"
	fi

	# A PLT that A.7.3 does not allow. The decodes read past it with no word and
	# the packet index refused the file (defect 192). OpenJPEG refuses the one
	# that ends inside a length, which the test holds in a subtest where it is
	# installed. The Lplt of 3 it writes for a tile-part with no packets is read.
	if named_tests TestAMalformedPLTIsRefusedByEveryReader TestATolerantReaderReadsPastAMalformedPLT TestEachMalformedPLTIsListed TestAPLTThatListsNothingIsRead; then
		pass "malformed PLT: every reader of the tile-parts refuses it in the same words, and a tolerant one reads on by the packet headers"
	else
		fail "malformed PLT: $(printf '%s\n' "$out" | grep -E '_test\.go' | head -1 | cut -c1-120)"
	fi

	# The order of a tile's tile-parts. They "shall appear in order (see
	# TPsot)" (A.4.2); the decoder refuses a file where they do not, and so do
	# OpenJPEG and OpenJPH. The packet index did not look: it indexed such a
	# file with no error, and a file that repeated one tile-part thousands of
	# times cost it seconds. It refuses in the decoder's words now. The
	# inventory makes the same file from OpenJPEG's on the spot.
	if named_tests TestPacketIndexRefusesTilePartsOutOfOrder TestDecodeRefusesTilePartsOutOfOrder; then
		pass "tile-part order: the packet index refuses tile-parts out of TPsot order as the decoder does, and takes them in order, whole or as a prefix"
	else
		fail "tile-part order: $(printf '%s\n' "$out" | grep -E '_test\.go' | head -1 | cut -c1-120)"
	fi

	# Explicit precinct partitions, written by us and read by OpenJPEG.
	#
	# The read direction is checked further down; this is the other half. A
	# partition is only useful if other implementations accept it, and the two
	# halves fail differently: writing a partition the COD does not describe
	# produces a codestream nothing can read, while reading one is a decode
	# problem alone.
	#
	# 2^4 is smaller than the 64x64 code-block, so the code-block partition is
	# clipped to the precinct (B.7); 2^8 is larger than the image, which is the
	# degenerate single-precinct case reached through the explicit path rather
	# than the default one.
	for pexp in 4 5 6 8; do
		p1_write "prec2e$pexp" 64 3 0 1 8 1 0 0 "$pexp"
	done
	p1_write "prec_odd" 127 3 0 1 8 1 0 0 5
	p1_write "prec_tiled" 64 3 32 1 8 1 0 0 5
	p1_write "prec_rgb" 64 3 0 3 8 1 0 0 5
	p1_write "prec_layers3" 64 3 0 1 8 3 0 0 5

	# Every progression order carrying a real precinct partition. With one
	# precinct the five orders emit the same sequence, so this is the first
	# check that can tell them apart at all.
	#
	# The three axes are crossed rather than checked one at a time: the orders
	# differ only when precinct, layer and component all have more than one
	# value, and an implementation that permutes two of the three correctly can
	# still emit the third in the wrong place.
	for po in 0 1 2 3 4; do
		p1_write "prec_order$po" 64 3 0 1 8 1 0 "$po" 5
		p1_write "prec_order${po}_rgb" 64 3 0 3 8 1 0 "$po" 5
		p1_write "prec_order${po}_layers3" 64 3 0 1 8 3 0 "$po" 5
		p1_write "prec_order${po}_rgb_layers3" 64 3 0 3 8 3 0 "$po" 5
	done

	# Quality layers as an external decoder sees them, one prefix at a time.
	# Decoding every layer being exact says the split loses nothing; it does not
	# say the split means anything, because a single layer holding everything
	# would pass it too. This asserts that each further layer of ours improves
	# what OpenJPEG reconstructs, which only holds if the coding passes really
	# are distributed across the packets.
	f="$WORK/p1w_layers8.j2k"
	if [ -f "$f" ]; then
		prev=""
		monotone=1
		detail=""
		for l in 1 2 4 6 8; do
			opj_decompress -i "$f" -o "$f.l$l.pgm" -l "$l" >/dev/null 2>&1
			mse=$(python3 - "$f.l$l.pgm" "$f.pgm" <<'PYEOF'
import sys

def rd(p):
    d = open(p, 'rb').read()
    i, t = 0, []
    while len(t) < 4:
        while d[i:i+1] in b' \n\t\r':
            i += 1
        if d[i:i+1] == b'#':
            while d[i:i+1] != b'\n':
                i += 1
            continue
        s = i
        while d[i:i+1] not in b' \n\t\r':
            i += 1
        t.append(d[s:i])
    return d[i+1:]

a, b = rd(sys.argv[1]), rd(sys.argv[2])
print("%.3f" % (sum((x - y) ** 2 for x, y in zip(a, b)) / max(len(b), 1)))
PYEOF
			)
			detail="$detail l$l=$mse"
			if [ -n "$prev" ] && ! python3 -c "import sys; sys.exit(0 if float('$mse') <= float('$prev') + 1e-9 else 1)"; then
				monotone=0
			fi
			prev=$mse
		done
		if [ "$monotone" = 1 ] && [ "$prev" = "0.000" ]; then
			pass "write Part 1 MQ 8 quality layers: each prefix OpenJPEG decodes improves, and all eight are exact ($detail )"
		else
			fail "write Part 1 MQ 8 quality layers: prefixes do not improve monotonically to exact ($detail )"
		fi
	fi

	# Every progression order, with four layers and three components so that
	# each of layer, resolution and component takes a turn as the outermost
	# index. A single layer and a single component collapse all five orders
	# onto the same sequence, which is what let a layer-major walk pass for
	# every one of them.
	for order in 0 1 2 3 4; do
		p1_write "order${order}_layers4" 64 3 0 3 8 4 0 "$order"
	done

	# Irreversible 9/7 at quality 100, where the step sizes are sized for half
	# a sample of error, so a decoder that rounds to an integer must return the
	# source exactly.
	for nres in 1 3 5; do
		p1_write "lossy_${nres}res_q100" 64 "$nres" 0 1 8 1 100
		p1_write "lossy_rgb_${nres}res_q100" 64 "$nres" 0 3 8 1 100
	done

	# How many bytes a lossy file takes, against the reference encoder of the
	# same block coder at the same PSNR. OpenJPEG truncates each block by
	# rate-distortion optimization and this library does not, which is what the
	# 5% is for (measured, up to 4.3% here); OpenJPH does what this library
	# does, and 1% is for that (measured, under 0.1%). The division of the
	# error between subbands this library had before was 8 to 26% over on this
	# picture, and its files at these qualities were exact, so that there was
	# nothing to compare (defect 75).
	if go build -o "$WORK/ratecmp" ./scripts/ratecmp >/dev/null 2>&1; then
		for kind in gray rgb; do
			for c in p1 ht; do
				reference="opj_compress" most=1.05
				[ "$c" = ht ] && reference="ojph_compress" most=1.01
				if ! have "$reference"; then
					gap "size at equal PSNR, $kind $c: $reference not installed"
					continue
				fi
				for q in 65 50; do
					if ! out=$("$WORK/ratecmp" "$WORK" "$kind" "$c" "$q" 2>&1); then
						fail "size at equal PSNR, $kind $c q$q: $(echo "$out" | head -1 | cut -c1-160)"
						continue
					fi
					read -r ours theirs ratio psnr <<<"$out"
					what="size at equal PSNR, $kind $c q$q: $ours bytes, and $reference needs $theirs for the same $psnr dB (ratio $ratio, at most $most)"
					if python3 -c 'import sys; sys.exit(0 if float(sys.argv[1]) <= float(sys.argv[2]) else 1)' "$ratio" "$most"; then
						pass "$what"
					else
						fail "$what"
					fi
				done
			done
		done
	else
		fail "size at equal PSNR: could not build scripts/ratecmp"
	fi

	for src in src src32; do
		for n in 1 2 3; do
			f="$WORK/p_${src}_$n.j2k"
			if ! opj_compress -i "$WORK/$src.pgm" -o "$f" -n "$n" -r 1 >/dev/null 2>&1; then
				gap "read Part 1 $src -n $n: OpenJPEG could not produce a fixture"
				continue
			fi
			out=$(go run ./scripts/decodecmp "$f" "$WORK/$src.pgm" 2>&1)
			if [ "$out" = "0" ]; then
				pass "read Part 1 MQ $src -n $n: we decode OpenJPEG's codestream exactly"
			else
				fail "read Part 1 MQ $src -n $n: $out samples differ"
			fi
		done
	done

	# The same 16-bit read through the Part 1 coder; see the HTJ2K 16-bit check.
	if python3 scripts/mkpgm.py "$WORK/src16.pgm" 64 48 11 65535 >/dev/null 2>&1; then
		f="$WORK/p16.j2k"
		if ! opj_compress -i "$WORK/src16.pgm" -o "$f" -n 4 -r 1 >/dev/null 2>&1; then
			gap "read Part 1 16-bit: OpenJPEG could not produce a fixture"
		elif ! opj_decompress -i "$f" -o "$WORK/p16.ctl.pgm" >/dev/null 2>&1 ||
			[ "$(cmp_raster "$WORK/p16.ctl.pgm" "$WORK/src16.pgm")" != "exact" ]; then
			gap "read Part 1 16-bit: oracle control failed, measurement would be meaningless"
		else
			out=$(go run ./scripts/decodecmp "$f" "$WORK/src16.pgm" 2>&1)
			if [ "$out" = "0" ]; then
				pass "read Part 1 MQ 16-bit full range: we decode OpenJPEG's codestream exactly"
			else
				fail "read Part 1 MQ 16-bit full range: $out samples differ"
			fi
		fi
	else
		gap "read Part 1 16-bit: could not build the fixture"
	fi

	# WRITE side, HT with quality layers. Multiple layers used to be written as
	# a private per-layer length table rather than as packets; they are real
	# packets now, one per (layer, resolution, component), with each block's
	# coding passes split across them.
	#
	# OpenJPH is not the oracle here: it refuses any codestream with more than
	# one quality layer ("The current implementation supports 1 quality layer
	# only"). OpenJPEG reads both HT block coding and multiple layers, so it is
	# what gates this corner.
	cat >"$WORK/enclayers.go" <<'GOEOF'
//go:build ignore

package main

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"strconv"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

func main() {
	size, _ := strconv.Atoi(os.Args[2])
	layers, _ := strconv.Atoi(os.Args[3])
	img := image.NewGray(image.Rect(0, 0, size, size))
	raw := make([]byte, size*size)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			v := uint8(20 + ((x*13 + y*3) % 200))
			img.Set(x, y, color.Gray{Y: v})
			raw[y*size+x] = v
		}
	}
	f, err := os.Create(os.Args[1])
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := jp2.Encode(f, img, &jp2.Options{
		HighThroughput: true, Lossless: true, NumLayers: layers,
		Format: jp2.FormatJ2K, NumResolutions: 3,
	}); err != nil {
		fmt.Fprintln(os.Stderr, "encode:", err)
		os.Exit(1)
	}
	ref, _ := os.Create(os.Args[1] + ".pgm")
	fmt.Fprintf(ref, "P5\n%d %d\n255\n", size, size)
	ref.Write(raw)
	ref.Close()
}
GOEOF

	for layers in 2 3 8; do
		f="$WORK/wl_$layers.j2c"
		if ! go run "$WORK/enclayers.go" "$f" 64 "$layers" >/dev/null 2>&1; then
			fail "write HTJ2K $layers quality layers: our encoder failed"
			continue
		fi
		if ! err=$(opj_decompress -i "$f" -o "$f.out.pgm" 2>&1); then
			fail "write HTJ2K $layers quality layers: OpenJPEG refused our codestream: $(echo "$err" | grep -i error | head -1 | cut -c1-70)"
			continue
		fi
		if d=$(cmp_raster "$f.out.pgm" "$f.pgm"); then
			pass "write HTJ2K $layers quality layers: OpenJPEG decodes it exactly"
		else
			fail "write HTJ2K $layers quality layers: $d"
		fi
	done

	# Quality layers in the read direction: a prefix of someone else's
	# codestream must reconstruct a complete image at lower quality.
	#
	# The write direction above asserts the mirror of this. Agreement with
	# OpenJPEG at every layer count is asserted by the truncated-pass checks
	# below; what is asserted here are three properties that agreement alone
	# does not show: each further layer improves the result, the image is
	# complete at every layer count rather than partial, and decoding every
	# layer is exact.
	#
	# This comment used to say the two libraries reconstruct a coefficient
	# with untransmitted low bits differently and so could not be compared.
	# They could not be compared because this decoder ran coding passes the
	# codestream did not hold. The errors printed here are now OpenJPEG's own
	# at every layer count.
	#
	# Decoding every layer alone would be a weak check: a codestream whose
	# first layer held everything would pass it. The monotone improvement is
	# what says the coding passes are really distributed across the packets.
	if ! opj_compress -i "$WORK/src32.pgm" -o "$WORK/rl.j2k" -n 3 -r 20,10,5,2,1 >/dev/null 2>&1; then
		gap "read quality layers: OpenJPEG could not produce a multi-layer fixture"
	elif [ "$(opj_dump -i "$WORK/rl.j2k" 2>/dev/null | grep -c 'numlayers=5')" -lt 1 ]; then
		gap "read quality layers: the fixture does not declare five layers"
	else
		prev=""
		monotone=1
		detail=""
		bad=""
		for l in 1 2 3 4 5; do
			out=$(go run ./scripts/layercmp "$WORK/rl.j2k" "$WORK/src32.pgm" "$l" 2>&1)
			mse=$(printf '%s' "$out" | awk '{print $1}')
			dim=$(printf '%s' "$out" | awk '{print $2}')
			case "$mse" in
			''|*[!0-9.]*) bad="layer $l: $out"; break ;;
			esac
			if [ "$dim" != "32x32" ]; then
				bad="layer $l reconstructed $dim, not the whole 32x32 image"
				break
			fi
			detail="$detail l$l=$mse"
			if [ -n "$prev" ] && ! python3 -c "import sys; sys.exit(0 if float('$mse') <= float('$prev') + 1e-9 else 1)"; then
				monotone=0
			fi
			prev=$mse
		done
		if [ -n "$bad" ]; then
			fail "read quality layers: $bad"
		elif [ "$monotone" = "0" ]; then
			fail "read quality layers: a further layer of OpenJPEG's codestream made our reconstruction worse ($detail )"
		elif ! python3 -c "import sys; sys.exit(0 if float('$prev') == 0 else 1)"; then
			fail "read quality layers: all five layers of OpenJPEG's codestream still leave error $prev"
		else
			pass "read quality layers: each prefix of OpenJPEG's codestream improves our reconstruction and all five are exact ($detail )"
		fi
	fi

	# ---- truncated coding passes, written by the reference --------------------
	#
	# A rate or quality target makes an encoder discard the trailing coding passes
	# of most code-blocks, and each prefix of a file's quality layers holds fewer
	# still. That is every lossy JPEG 2000 file there is. Until the pass count in
	# the packet headers reached the block decoder, this library decoded such a
	# file as if every pass were present and read the arithmetic decoder's
	# end-of-data fill as coded bits: 5660 of 6144 samples of "opj_compress -I
	# -r 10" came back different from OpenJPEG's.
	#
	# Each check has OpenJPEG write a file and decode it, whole and with "-l k"
	# for each prefix of its layers, and holds this library's decode of the same
	# thing, with Config.QualityLayers = k, to OpenJPEG's: exactly for a reversible
	# file, where every step of the decode is integer arithmetic, and within one
	# count for an irreversible one, where OpenJPEG works in 32-bit floats and this
	# library in 64-bit. The 16-bit irreversible file is allowed three: beside a
	# 16-bit sample a 32-bit float has about eight fractional bits left, and
	# OpenJPEG's decode of the untruncated file is itself 0.84 counts RMS from the
	# source where this library's is 0.18.
	#
	# The comparison is scripts/pgxcmp and not decodecmp. decodecmp counts samples
	# that are not equal, which is the wrong question for a lossy file, and reads
	# the decode through image.Image, which scales a 12-bit sample to 16 bits and
	# has no signed sample. pgxcmp reads every component at its own precision and
	# sign through DecodeFloatConfig and compares it with the PGX files
	# opj_decompress writes, so a 12- or 16-bit sample is compared at full width.
	#
	# Three controls stand between a result and a pass, and failing one is a gap:
	#   oracle   OpenJPEG returns the source exactly from a lossless file with the
	#            same tiling and component settings.
	#   signal   OpenJPEG's decode of the truncated file is not its decode of the
	#            same file written with nothing discarded. A target OpenJPEG can
	#            meet without discarding anything writes a file any decoder passes.
	#   teeth    for a layered file, this library's decode of two layers is not
	#            within the tolerance of OpenJPEG's decode of one.
	if ! have opj_compress || ! have opj_decompress; then
		gap "read truncated passes: OpenJPEG is not installed"
	elif ! mkdir -p "$WORK/trunc" || ! python3 testdata/truncated/mksrc.py "$WORK/trunc" >/dev/null 2>&1; then
		gap "read truncated passes: could not build the source rasters"
	elif ! go build -o "$WORK/trunc/pgxcmp" ./scripts/pgxcmp >/dev/null 2>&1; then
		fail "read truncated passes: scripts/pgxcmp does not build"
	else
		TRD="$WORK/trunc"

		# trunc_check <name> <source> <tolerance> <layers> <geometry> <transform> <target>
		#
		# The fixture is "opj_compress <geometry> <transform> <target>". Without
		# the target nothing is discarded, which is the signal control; without
		# the transform as well it is lossless, which is the oracle control.
		trunc_check() {
			local name=$1 src=$2 tol=$3 layers=$4 geom=$5 xf=$6 target=$7
			local f="$TRD/$name.j2k" ext=${src##*.} k out stem first detail="" bad=""
			local beyond peak differ total

			# A raw source is compared with the raster of the PGX OpenJPEG decodes
			# to, which is the same big-endian sign-extended words. OpenJPEG's own
			# raw writer masks a signed sample to its precision, so its raw output
			# is not the file it was given even when nothing was lost.
			[ "$ext" = raw ] && ext=pgx
			# shellcheck disable=SC2086  # the three argument strings are word lists
			if ! opj_compress -i "$TRD/$src" -o "$TRD/$name.ctl.j2k" $geom >/dev/null 2>&1 ||
				! opj_decompress -i "$TRD/$name.ctl.j2k" -o "$TRD/$name.ctl.$ext" >/dev/null 2>&1; then
				gap "read truncated $name: OpenJPEG could not round-trip the source"
				return
			fi
			if [ "$ext" = pgx ]; then
				cmp -s <(tail -c "$(wc -c <"$TRD/$src" | tr -d ' ')" "$TRD/$name.ctl_0.pgx") "$TRD/$src" || bad=1
			elif [ "$(cmp_raster "$TRD/$name.ctl.$ext" "$TRD/$src")" != "exact" ]; then
				bad=1
			fi
			if [ -n "$bad" ]; then
				gap "read truncated $name: oracle control failed, measurement would be meaningless"
				return
			fi

			# shellcheck disable=SC2086
			if ! opj_compress -i "$TRD/$src" -o "$TRD/$name.whole.j2k" $geom $xf >/dev/null 2>&1 ||
				! opj_decompress -i "$TRD/$name.whole.j2k" -o "$TRD/$name.whole.pgx" >/dev/null 2>&1 ||
				! opj_compress -i "$TRD/$src" -o "$f" $geom $xf $target >/dev/null 2>&1 ||
				! opj_decompress -i "$f" -o "$TRD/$name.pgx" >/dev/null 2>&1; then
				gap "read truncated $name: OpenJPEG could not produce a fixture"
				return
			fi
			for ((k = 1; k < layers; k++)); do
				if ! opj_decompress -i "$f" -l "$k" -o "$TRD/$name.l$k.pgx" >/dev/null 2>&1; then
					gap "read truncated $name: OpenJPEG could not decode $k of $layers layers"
					return
				fi
			done

			first="$TRD/$name"
			[ "$layers" -gt 1 ] && first="$TRD/$name.l1"
			if cmp -s "${first}_0.pgx" "$TRD/$name.whole_0.pgx"; then
				gap "read truncated $name: OpenJPEG discarded nothing, so the file has no signal"
				return
			fi
			if [ "$layers" -gt 1 ]; then
				out=$("$TRD/pgxcmp" "$f" "$TRD/$name.l1" 2 "$tol" 2>&1)
				if [ "${out%% *}" = "0" ]; then
					gap "read truncated $name: two layers pass against the reference for one, so the comparison has no teeth"
					return
				fi
			fi

			for ((k = 0; k < layers; k++)); do
				stem="$TRD/$name"
				[ "$k" -gt 0 ] && stem="$TRD/$name.l$k"
				out=$("$TRD/pgxcmp" "$f" "$stem" "$k" "$tol" 2>&1)
				beyond="" total=""
				read -r beyond peak differ total <<<"$out"
				if [ "$beyond" != "0" ] || [ -z "$total" ]; then
					if [ "$k" = 0 ]; then
						bad="all layers: $out"
					else
						bad="first $k of $layers layers: $out"
					fi
					break
				fi
				detail="$detail $differ/$total"
			done
			# shellcheck disable=SC2086  # joined with single spaces for the message
			local args scope="of its own file"
			args=$(echo $geom $xf $target)
			[ "$layers" -gt 1 ] && scope="of its own file, whole and at each prefix of its $layers layers"
			if [ -n "$bad" ]; then
				fail "read truncated $name ($args): not within $tol of OpenJPEG's decode; $bad (beyond, peak, differing, samples)"
			elif [ "$tol" = 0 ]; then
				pass "read truncated $name ($args): equal to OpenJPEG's decode $scope"
			else
				pass "read truncated $name ($args): within $tol of OpenJPEG's decode $scope (samples differing:$detail )"
			fi
		}

		# Irreversible, 8-bit gray: one layer cut by rate and by quality, then
		# three layers by each.
		trunc_check irrev_r10 gray8.pgm 1 1 "" "-I" "-r 10"
		trunc_check irrev_q40 gray8.pgm 1 1 "" "-I" "-q 40"
		trunc_check irrev_r20_8_2 gray8.pgm 1 3 "" "-I" "-r 20,8,2"
		trunc_check irrev_q30_40_50 gray8.pgm 1 3 "" "-I" "-q 30,40,50"

		# Reversible: cut as written, cut at every layer count, and in four tiles.
		trunc_check rev_r12 gray8.pgm 0 1 "" "" "-r 12"
		trunc_check rev_r40_20_10 gray8.pgm 0 3 "" "" "-r 40,20,10"
		trunc_check rev_tiles_r12 gray8.pgm 0 1 "-t 48,32" "" "-r 12"

		# Code-block styles that change what the arithmetic decoder is asked:
		# reset, vertically causal context and segmentation symbols, with
		# predictable termination as well in the second. The block decoder has
		# to honor the style and stop at the last coded pass in the same loop.
		trunc_check rev_style42_r20_8_2 gray8.pgm 0 3 "-M 42" "" "-r 20,8,2"
		trunc_check irrev_style58_r10 gray8.pgm 1 1 "-M 58" "-I" "-r 10"

		# Three components: the reversible color transform, and 9/7 with no
		# color transform and the layers innermost.
		trunc_check rgb_rev_r24_12_6 rgb8.ppm 0 3 "" "" "-r 24,12,6"
		trunc_check rgb_irrev_rlcp rgb8.ppm 1 3 "-mct 0 -p RLCP" "-I" "-q 28,34,40"

		# Past 8 bits, compared at full width: signed 12-bit, and 16-bit over the
		# whole range through both transforms.
		trunc_check s12_irrev_r4 s12.raw 1 1 "-F 48,40,1,12,s" "-I" "-r 4"
		trunc_check g16_rev_r6 gray16.pgm 0 1 "" "" "-r 6"
		trunc_check g16_irrev_r6 gray16.pgm 3 1 "" "-I" "-r 6"
	fi

	# ---- a codestream cut short (defects 30 and 63) ------------------------
	#
	# A decode refuses a codestream cut short by default, as both references
	# do, and a tolerant one returns what a reference's partial mode returns.
	# testdata/cut holds the cut files and each reference's partial decode of
	# each. Here the references on PATH are held to those files, in both modes,
	# and then the tests hold this library to them.
	#
	#   control   OpenJPH decodes the whole HT file to its source, and OpenJPEG
	#             reads its own whole Part 1 file.
	#   default   each reference refuses every cut file.
	#   partial   each reference's partial decode is the committed raster.
	if ! have opj_compress || ! have opj_decompress || ! have ojph_compress || ! have ojph_expand; then
		gap "codestream cut short: OpenJPEG or OpenJPH is not installed"
	else
		CUT="$WORK/cut"
		mkdir -p "$CUT"
		python3 testdata/truncated/mksrc.py "$CUT" >/dev/null 2>&1
		if ! opj_compress -i "$CUT/gray8.pgm" -o "$CUT/p1.j2k" -n 3 -r 20,5,1 >/dev/null 2>&1 ||
			! opj_decompress -i "$CUT/p1.j2k" -o "$CUT/p1.pgm" >/dev/null 2>&1 ||
			! ojph_compress -i "$CUT/gray8.pgm" -o "$CUT/ht.j2c" -reversible true -num_decomps 2 >/dev/null 2>&1 ||
			! ojph_expand -i "$CUT/ht.j2c" -o "$CUT/ht.pgm" >/dev/null 2>&1 ||
			! cmp -s <(tail -c 6144 "$CUT/ht.pgm") <(tail -c 6144 "$CUT/gray8.pgm"); then
			gap "codestream cut short: oracle control failed, measurement would be meaningless"
		else
			cut_bad=""
			for f in testdata/cut/*.j2k testdata/cut/*.j2c; do
				name=${f##*/}
				if opj_decompress -i "$f" -o "$CUT/strict.pgm" >/dev/null 2>&1; then
					cut_bad="$cut_bad $name:opj-default-decodes"
				fi
				if [ "${name##*.}" = j2c ] && ojph_expand -i "$f" -o "$CUT/strict.pgm" >/dev/null 2>&1; then
					cut_bad="$cut_bad $name:ojph-default-decodes"
				fi
				if [ -f "$f.opj.pgm" ]; then
					if ! opj_decompress -allow-partial -i "$f" -o "$CUT/o.pgm" >/dev/null 2>&1 ||
						! cmp -s <(tail -c 6144 "$CUT/o.pgm") <(tail -c 6144 "$f.opj.pgm"); then
						cut_bad="$cut_bad $name:opj-partial"
					fi
				elif opj_decompress -allow-partial -i "$f" -o "$CUT/o.pgm" >/dev/null 2>&1; then
					cut_bad="$cut_bad $name:opj-partial-has-no-reference"
				fi
				if [ -f "$f.ojph.pgm" ]; then
					if ! ojph_expand -resilient true -i "$f" -o "$CUT/h.pgm" >/dev/null 2>&1 ||
						! cmp -s <(tail -c 6144 "$CUT/h.pgm") <(tail -c 6144 "$f.ojph.pgm"); then
						cut_bad="$cut_bad $name:ojph-resilient"
					fi
				fi
			done
			if [ -n "$cut_bad" ]; then
				fail "codestream cut short: the references on PATH do not give testdata/cut's results:$cut_bad"
			else
				pass "codestream cut short: OpenJPEG and OpenJPH refuse each cut in testdata/cut by default, and their partial decodes are its rasters"
			fi
		fi
	fi
	# The tests need no oracle: the rasters are committed.
	if named_tests TestACodestreamCutShortIsRefusedByDefault TestACodestreamCutShortIsRefusedAtEachPlaceItCanEnd \
		TestEveryCutIsRefusedByDefaultAndDecodedOnRequest TestACodestreamTruncatedAsTheStandardAllowsDecodesByDefault \
		TestSetDefaultTolerance TestAReportIsEmptiedByEachDecode; then
		pass "codestream cut short: refused by default at every entry point and at every byte, a truncation the standard allows decodes, Strict holds under a tolerant default"
	else
		fail "codestream cut short, default: $(printf '%s\n' "$out" | grep -E '^\s+tolerance_test' | head -1 | cut -c1-200)"
	fi
	if named_tests TestATolerantDecodeOfACutCodestreamIsTheReferencesPartialDecode \
		TestATolerantDecodeKeepsWhatACutPacketDelivered TestATolerantDecodeReadsNoByteTwice; then
		pass "codestream cut short, tolerant: equal to OpenJPEG's and OpenJPH's partial decodes at 8 references; a cut packet gives only what it delivered whole"
	else
		fail "codestream cut short, tolerant: $(printf '%s\n' "$out" | grep -E '^\s+tolerance_test' | head -1 | cut -c1-200)"
	fi

	# Tiled Part 1: same geometry, MQ-coded rather than HT.
	for tile in 8 16 12 13; do
		f="$WORK/pt_$tile.j2k"
		if ! opj_compress -i "$WORK/src32.pgm" -o "$f" -t "$tile,$tile" -n 3 -r 1 >/dev/null 2>&1; then
			gap "read Part 1 ${tile}x${tile} tiles: OpenJPEG could not produce a fixture"
			continue
		fi
		out=$(go run ./scripts/decodecmp "$f" "$WORK/src32.pgm" 2>&1)
		if [ "$out" = "0" ]; then
			pass "read Part 1 MQ ${tile}x${tile} tiles: we decode OpenJPEG's codestream exactly"
		else
			fail "read Part 1 MQ ${tile}x${tile} tiles: $out samples differ"
		fi
	done


	# Explicit precinct partitions.
	#
	# Scod bit 0 declares a precinct partition, which makes a resolution hold
	# many packets instead of one and makes each of them cover a region of the
	# image rather than all of it. This library used to ignore the declaration
	# entirely and read every such codestream against a single maximal
	# precinct, so from the second packet on it was parsing packet headers at
	# the wrong offsets: 65114 of 65536 samples wrong on the first fixture
	# below. Nothing in this gate measured it, while the roadmap claimed it did.
	#
	# Three things are varied because each broke separately while the others
	# worked: the precinct size (a precinct smaller than the declared
	# code-block clips the code-block partition, B.7), the progression order
	# (PCRL and CPRL put position outside resolution, so precinct index means a
	# different region at each resolution and B.12.1.4's coordinate walk is the
	# only correct one), and tiling (the precinct grid is anchored in the
	# resolution's absolute coordinates, not the tile's).
	prec_read() {
		name=$1
		shift
		f="$WORK/prc_$name.j2k"
		if ! opj_compress -i "$WORK/src32.pgm" -o "$f" -r 1 "$@" >/dev/null 2>&1; then
			gap "read precincts $name: OpenJPEG could not produce a fixture"
			return
		fi
		out=$(go run ./scripts/decodecmp "$f" "$WORK/src32.pgm" 2>&1)
		if [ "$out" = "0" ]; then
			pass "read precincts $name: we decode OpenJPEG's codestream exactly"
		else
			fail "read precincts $name: $out samples differ"
		fi
	}

	# Control first: the oracle must round-trip a precinct codestream of its
	# own, or none of the rows below mean anything.
	if opj_compress -i "$WORK/src32.pgm" -o "$WORK/prcctl.j2k" -n 3 -r 1 \
		-c "[64,64],[64,64],[64,64]" >/dev/null 2>&1 &&
		opj_decompress -i "$WORK/prcctl.j2k" -o "$WORK/prcctl.pgm" >/dev/null 2>&1 &&
		cmp_raster "$WORK/prcctl.pgm" "$WORK/src32.pgm" >/dev/null; then
		pass "precinct oracle control: OpenJPEG round-trips its own precinct codestream exactly"

		# Sizes, including 8x8 and 16x16, which are smaller than the default
		# 64x64 code-block and so exercise the clipping.
		for sz in 128 64 32 16 8; do
			prec_read "${sz}x${sz}" -n 3 -c "[$sz,$sz],[$sz,$sz],[$sz,$sz]"
		done
		# Sizes that differ per resolution, which is what the marker allows and
		# a single-size implementation gets right by accident.
		prec_read "mixed" -n 3 -c "[128,128],[64,64],[32,32]"

		# Every progression order over a multi-precinct image. With one
		# precinct all five agree, which is exactly why this was never caught.
		for po in LRCP RLCP RPCL PCRL CPRL; do
			prec_read "order_$po" -n 3 -c "[32,32],[32,32],[32,32]" -p "$po"
			prec_read "order_${po}_layers4" -n 3 -c "[32,32],[32,32],[32,32]" -p "$po" -l 4
		done

		# Precincts inside tiles, and precincts with several quality layers.
		prec_read "tiled" -n 3 -c "[32,32],[32,32],[32,32]" -t 64,64
		prec_read "tiled_odd" -n 3 -c "[32,32],[32,32],[32,32]" -t 13,13
		prec_read "layers4" -n 3 -c "[32,32],[32,32],[32,32]" -l 4

		# A packet index over a multi-precinct codestream must resolve an
		# image region to the byte ranges covering it. This is the point of
		# the partition: without it a resolution is one packet spanning the
		# whole image, so every viewport query returns the whole file.
		if named_tests TestPacketsForRegion TestPacketRangesAreTheRealBytes; then
			ratio=$(printf '%s\n' "$out" | sed -n 's/.*viewport \(.*\)$/\1/p' | head -1)
			pass "precinct byte ranges: a viewport resolves to a subset of the codestream (${ratio:-measured})"
		else
			fail "precinct byte ranges: $(printf '%s\n' "$out" | grep -E '^\s+packets_region_test' | head -1 | cut -c1-110)"
		fi

		# The index answers for every packet a file's headers describe,
		# present or not. It used to make a record for each and set up every
		# precinct, with the count taken one precinct to a resolution and for
		# each tile by itself (defect 56): OpenJPH's 3,901-byte file, its SIZ
		# rewritten to declare 16384x16384, was given an index of 2,064,384
		# packets and 4.7 GiB, and declaring 2^31-1 square it stopped the
		# program. It builds a precinct when a packet names it and keeps the
		# packets a codestream does not reach as a count, so such a header is
		# indexed for what the codestream costs, Len is the header's count,
		# and a codestream cut short answers for the packets past the cut.
		if named_tests TestThePacketIndexCountsWhatAHeaderDescribesAndCostsWhatTheCodestreamHolds \
			TestTheIndexAnswersForThePacketsACodestreamDoesNotReach \
			TestTheIndexCountsWhatAProgressionOrderChangeReaches TestAPrefixIndexesWhatItHolds; then
			pass "packet index: a header that describes more than its codestream holds is counted from the header and costs what the codestream holds, a cut codestream's index answers for the packets past the cut, and every prefix of the smallest-precinct files is indexed"
		else
			fail "packet index: $(printf '%s\n' "$out" | grep -E '^\s+(packets_bound|lazy_precincts)_test|^panic:|^heap guard' | head -1 | cut -c1-160)"
		fi

		# What a header alone can make a reader build. Every reader used to
		# set up every precinct a tile's header describes before it read a
		# packet, and the sample limit does not bound that (defect 57): a
		# 210-byte file declaring 4096x4096 under the smallest precincts cost
		# every decode entry point 10.5 GiB. A precinct is built when a
		# packet names it: a header with no packets sets up none, a packet
		# sets up its own and no other, the walk ends where the data does
		# (defect 60), and the headers that push each field to the most the
		# checks admit are each held, at every entry point, to their samples.
		# What is still set up from a header is a tile's resolutions, and an
		# incomplete codestream is held to a budget of those, a complete one
		# not. A component count an image.Image cannot hold is refused from
		# the header, where it used to be refused after the decode (defect
		# 64), and a progression order change over a huge partition is gone
		# through, or refused where it has no addresses, before its precincts
		# are looked at.
		if named_tests TestAHeaderWithNoPacketsSetsUpNoPrecinct TestAPacketSetsUpItsOwnPrecinctAndNoOther \
			TestAnIncompleteCodestreamIsHeldToTheResolutionBudget TestACompleteCodestreamIsNotHeldToTheResolutionBudget \
			TestTheTileWalkEndsWhereTheDataDoes TestHeaderExtremesCostNoMoreThanTheyDeclare \
			TestAComponentCountAnImageCannotHoldIsRefusedBeforeTheWork \
			TestAProgressionOrderChangeOverAHugePartitionIsGoneThroughAtOnce; then
			pass "header-only codestreams: a header with no packets sets up no precinct, a packet sets up its own and no other, an incomplete codestream is held to the resolution budget and a complete one is not, the extreme headers cost each entry point no more than their samples, and a component count an image cannot hold is refused before the work"
		else
			fail "header-only codestreams: $(printf '%s\n' "$out" | grep -E '^\s+(precinct_cost|walk_end|header_extremes|component_count|lazy_precincts)_test|^panic:|^heap guard' | head -1 | cut -c1-160)"
		fi

		# A reader builds a precinct when it first reads a packet for it
		# that is not empty, and not from the header. That this changes
		# nothing a reader returns is an argument from B.10.3, and these are
		# what holds it to the code: every codestream in testdata, whole and
		# cut to eighths, the headers of the sweep, and the layered files cut
		# after and inside every packet, each read both ways and held to the
		# same samples, errors and index. Each is read a third way besides,
		# with packet headers read along the grid: see the row after the
		# positional orders.
		if named_tests TestAPrecinctBuiltOnItsFirstPacketAnswersAsOneBuiltFromTheHeader \
			TestAPrecinctBuiltOnItsFirstPacketAnswersAsOneBuiltFromTheHeaderAtEveryCut \
			TestTheLayeredFixturesAreWhatTheyAreKeptFor; then
			pass "precincts built as their packets arrive: every fixture, cut and whole, and the sweep's headers answer as with every precinct built from the header"
		else
			fail "precincts built as their packets arrive: $(printf '%s\n' "$out" | grep -E '^\s+lazy_precincts_test|^panic:|^heap guard' | head -1 | cut -c1-200)"
		fi

		# The case that reading turns on is a precinct whose packet in the
		# first layer is empty and whose first packet that is not comes
		# later. No encoder here writes one, so the test builds a codestream
		# with ten of them; OpenJPEG decoding it to its source is the control
		# that what was built is a codestream and means what the test says.
		LATE="$WORK/late"
		mkdir -p "$LATE"
		if J2K_WRITE_LATE_LAYER="$LATE/late.j2k" named_tests TestAPrecinctWhoseFirstPacketIsInALateLayerDecodesToItsSource &&
			opj_decompress -i "$LATE/late.j2k" -o "$LATE/late.pgm" >/dev/null 2>&1 &&
			python3 -c 'import sys; d = open(sys.argv[1], "rb").read()[-1024:]; sys.exit(d != bytes((x*7 + y*13 + (x*y) % 11 * 17) % 256 for y in range(32) for x in range(32)))' "$LATE/late.pgm"; then
			pass "read a precinct whose first packet is in a late layer: we decode the codestream the test builds exactly, both ways, and OpenJPEG decodes it exactly"
		else
			fail "read a precinct whose first packet is in a late layer: this decoder or OpenJPEG does not return the source of the codestream the test builds"
		fi

		# The positional orders are written in the standard as loops over
		# every position of a tile, with a test at each of whether a precinct
		# starts there (B.12.1.3 to B.12.1.5). The walk goes from one start to
		# the next, and these hold it to those loops written out, on 607
		# tiles, and to the time LRCP, which has no position in it, takes for
		# as many packets on tiles where the lattice PCRL and CPRL used to
		# step is nearly empty (defect 67): 87
		# bytes kept ExtractPackets 4.3 s, and 131 KB the index 8.7.
		if named_tests TestThePositionWalkVisitsWhatTheStandardsLoopsVisit TestThePositionWalkStopsWhenItIsTold \
			TestThePositionWalkTakesTheTimeOfWhatItVisits TestAPositionalOrderIsReadInTheTimeOfItsPackets; then
			pass "positional orders: the walk visits what the loops of B.12.1.3 to B.12.1.5 visit, and RPCL, PCRL and CPRL take the time LRCP takes for as many packets"
		else
			fail "positional orders: $(printf '%s\n' "$out" | grep -E '^\s+position_walk_test|^panic:|^heap guard' | head -1 | cut -c1-200)"
		fi

		# A packet header is read by going down the inclusion tag tree to the
		# code-blocks it lets the reading reach, and a code-block has a state,
		# and a tag tree a node, from the packet that first comes to it. A
		# reader used to look at every code-block of every band for each
		# packet that was not empty, with a state and its share of two trees
		# built for each (defect 59): one byte that names the largest
		# precinct there can be cost the index 6,144 MiB, and a thousand
		# packets of a byte each on a precinct of 2048x2048 code-blocks 26.6
		# s. That the reading down the tree reads the same is an argument
		# from B.10.2, and these hold it to the code: the reading as it was is
		# kept in a test and both are given the same bytes, written and
		# drawn, whole and cut at every byte, and compared state by state and
		# node by node; a tile-part that ends inside a packet with another
		# after it ends its tile both ways at every entry point; the
		# code-blocks are decoded in the order of the grid; and a packet costs
		# what it includes, in bytes and in time.
		if named_tests TestAPacketHeaderReadDownTheTreeIsTheOneReadAlongTheGrid \
			TestATilePartThatEndsInsideAPacketEndsTheTileBothWays \
			TestAPrecinctIsNotReadAgainAfterAPacketRanOut \
			TestOfTwoCodeBlocksADecodeCannotReadTheFirstInTheGridIsTheOneNamed \
			TestAPacketCostsWhatItIncludes TestAPacketThatIncludesNothingIsReadInNoTime; then
			pass "packet headers read down the tag tree: what is read and what is left behind are what looking at every code-block read and left, on written and drawn packets and on tile-parts cut short, and a packet costs what it includes"
		else
			fail "packet headers read down the tag tree: $(printf '%s\n' "$out" | grep -E '^\s+lazy_(blocks|precincts)_test|^panic:|^heap guard' | head -1 | cut -c1-200)"
		fi

		# Signal: the comparison must be able to report a difference. The
		# reference here is the same size as the real one and differs in a
		# single sample, so what is proved is that values are compared rather
		# than dimensions.
		python3 - "$WORK/src32.pgm" "$WORK/src32alt.pgm" <<'PRCEOF'
import sys
d = bytearray(open(sys.argv[1], 'rb').read())
d[-1] ^= 0xFF
open(sys.argv[2], 'wb').write(bytes(d))
PRCEOF
		sig=$(go run ./scripts/decodecmp "$WORK/prcctl.j2k" "$WORK/src32alt.pgm" 2>&1)
		if [ "$sig" = "0" ]; then
			fail "precinct signal check: comparing a precinct codestream against a different image reported no difference"
		else
			pass "precinct signal check: the comparison reports a difference when the images differ"
		fi
	else
		gap "precinct oracle control failed; the precinct rows would be meaningless"
	fi

	# SOP and EPH packet markers. A decoder that reads through an SOP segment
	# takes six bytes of marker as packet header and recovers nothing after it,
	# so these are worth asserting rather than assuming: with the coding-style
	# detection disabled every sample of these fixtures comes back wrong.
	for opt in "-SOP -EPH:sopeph" "-SOP:sop" "-EPH:eph"; do
		flags=${opt%%:*}
		name=${opt##*:}
		f="$WORK/pm_$name.j2k"
		if ! opj_compress -i "$WORK/src32.pgm" -o "$f" -n 4 $flags -r 1 >/dev/null 2>&1; then
			gap "read Part 1 $name: OpenJPEG could not produce a fixture"
			continue
		fi
		out=$(go run ./scripts/decodecmp "$f" "$WORK/src32.pgm" 2>&1)
		if [ "$out" = "0" ]; then
			pass "read Part 1 $name markers: we decode OpenJPEG's codestream exactly"
		else
			fail "read Part 1 $name markers: $out samples differ"
		fi
	done

	# ---- Irreversible 9/7 on tiled images, both directions ------------------
	#
	# Everything above that is irreversible is untiled, and everything above
	# that is tiled is reversible. The combination was broken in both
	# directions for as long as that was true:
	#
	#   - written: QCD carried step sizes nothing had been quantized with, and
	#     each tile was quantized with a private step of 1/Quality. A smooth
	#     96x64 image at Quality 75 in 32x32 tiles decoded through OpenJPEG
	#     101 counts out, and through this library identically.
	#   - read: the tile decoder dequantized every tile as if it began at the
	#     origin, so a tile whose origin is odd at some decomposition level got
	#     the neighboring band's step size along its band edges. On OpenJPEG's
	#     own 96x64 codestream in 40x40 tiles, 3222 of 6144 samples differed
	#     from OpenJPEG's decode.
	#
	# A round trip through this library saw neither.

	# Probes, built once: the encoder probe is p1enc from above, and ltdec
	# decodes a codestream with this library to a PGM or PPM, so that a decode
	# can be compared with a reference sample by sample and not only counted.
	cat >"$WORK/ltdec.go" <<'GOEOF'
//go:build ignore

package main

import (
	"bufio"
	"fmt"
	"image"
	"os"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

func main() {
	f, err := os.Open(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	img, err := jp2.Decode(f)
	f.Close()
	if err != nil {
		fmt.Fprintln(os.Stderr, "decode:", err)
		os.Exit(1)
	}
	chans, wide := 3, false
	switch img.(type) {
	case *image.Gray:
		chans = 1
	case *image.Gray16:
		chans, wide = 1, true
	case *image.RGBA64:
		wide = true
	}
	out, err := os.Create(os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	w := bufio.NewWriter(out)
	magic, maxv := "P5", 255
	if chans == 3 {
		magic = "P6"
	}
	if wide {
		maxv = 65535
	}
	b := img.Bounds()
	fmt.Fprintf(w, "%s\n%d %d\n%d\n", magic, b.Dx(), b.Dy(), maxv)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			px := [3]uint32{r, g, bl}
			for _, v := range px[:chans] {
				if wide {
					w.WriteByte(byte(v >> 8))
				} else {
					v >>= 8
				}
				w.WriteByte(byte(v))
			}
		}
	}
	w.Flush()
	out.Close()
}
GOEOF
	lt_ready=1
	go build -o "$WORK/ltenc" "$WORK/p1enc.go" >/dev/null 2>&1 || lt_ready=0
	go build -o "$WORK/ltdec" "$WORK/ltdec.go" >/dev/null 2>&1 || lt_ready=0

	# lt_stat A B [codestream]
	#
	# Prints "<max |A-B|> <mean signed A-B> <percent differing> <mean |A-B|>"
	# for two rasters of 8- or 16-bit samples. Given a codestream as well, a
	# fifth field: the reconstruction error its own markers bound, Σ_b Δ_b·A_b
	# with Δ_b read from QCD (Equation E-3) and A_b the peak synthesis gain of
	# subband b, times 1 + 1.772 when COD signals the color transform — the
	# largest row sum of the inverse ICT, which is how far it can carry one
	# count of error in each of Y, Cb and Cr.
	lt_stat() {
		python3 - "$@" <<'PYEOF'
import struct, sys

def rd(p):
    d = open(p, 'rb').read(); i = 0; t = []
    while len(t) < 4:
        while d[i:i+1].isspace(): i += 1
        if d[i:i+1] == b'#':
            while d[i:i+1] != b'\n': i += 1
            continue
        s = i
        while not d[i:i+1].isspace(): i += 1
        t.append(d[s:i])
    b = d[i+1:]
    if int(t[3]) > 255:
        return [b[k] << 8 | b[k+1] for k in range(0, len(b) - 1, 2)]
    return list(b)

def lo(n): return 1.0 if n <= 0 else 2.0 * 1.4 * 2.0 ** n
def hi(n): return 1.0 if n <= 0 else 2.0 * 0.7 * 2.0 ** n
def gain(numres, res, detail):
    if res == 0: return lo(numres - 1) ** 2
    d = numres - res
    return hi(d) * lo(d) if detail in (0, 1) else hi(d) * hi(d)

def bound(path):
    d = open(path, 'rb').read()
    i, prec, decomps, mct, ncomp, steps = 2, None, None, 0, 1, None
    while i < len(d) - 3:
        m = struct.unpack('>H', d[i:i+2])[0]
        if m in (0xff93, 0xffd9, 0xff90): break
        L = struct.unpack('>H', d[i+2:i+4])[0]
        seg = d[i+4:i+2+L]
        if m == 0xff51:
            ncomp = struct.unpack('>H', seg[34:36])[0]
            prec = max((seg[36+3*c] & 0x7f) + 1 for c in range(ncomp))
        elif m == 0xff52:
            mct, decomps = seg[4], seg[5]
        elif m == 0xff5c:
            if seg[0] & 0x1f != 2:
                print("QCD style %d, want 2 (scalar expounded)" % (seg[0] & 0x1f))
                sys.exit(2)
            steps = [struct.unpack('>H', seg[1+2*k:3+2*k])[0] for k in range((len(seg)-1)//2)]
        i += 2 + L
    numres = decomps + 1
    total = 0.0
    for res in range(numres):
        for detail in range(1 if res == 0 else 3):
            idx = 0 if res == 0 else 1 + (res-1)*3 + detail
            v = steps[idx]
            g = 0 if res == 0 else (2 if detail == 2 else 1)
            total += (1 + (v & 0x7ff)/2048.0) * 2.0 ** (prec + g - (v >> 11)) * gain(numres, res, detail)
    return total * (1 + 1.772) if mct and ncomp >= 3 else total

a, b = rd(sys.argv[1]), rd(sys.argv[2])
if len(a) != len(b) or not a:
    print("raster length %d vs %d" % (len(a), len(b)))
    sys.exit(2)
diff = [x - y for x, y in zip(a, b)]
n = len(diff)
out = "%d %.4f %.2f %.4f" % (max(abs(v) for v in diff), sum(diff) / n,
                             100.0 * sum(1 for v in diff if v) / n,
                             sum(abs(v) for v in diff) / n)
if len(sys.argv) > 3:
    out += " %.3f" % bound(sys.argv[3])
print(out)
PYEOF
	}

	# WRITE side: lt_write name size nres tile comps depth quality ht
	#
	# A tiled irreversible codestream from this library, read by OpenJPEG and,
	# for HT, by OpenJPH as well. Three assertions per decoder:
	#
	#   1. it decodes the file at all;
	#   2. the error against the source is inside the bound the file's own QCD
	#      implies, and inside what the Quality asked for allows, with half a
	#      count for the decoder's rounding;
	#   3. tiling cost nothing: the mean error is no more than a quarter above
	#      that of the same image written untiled at the same Quality and read
	#      by the same decoder (measured, the ratio runs from 0.96 to 1.10; the
	#      0.05 is for the case where both are a handful of samples).
	lt_write() {
		local name=$1 size=$2 nres=$3 tile=$4 comps=$5 depth=$6 q=$7 ht=$8
		local ext=pgm
		[ "$comps" = 3 ] && ext=ppm
		local f="$WORK/ltw_$name.j2k" u="$WORK/ltw_${name}_u.j2k" ref
		if ! ref=$("$WORK/ltenc" "$f" "$size" "$nres" "$tile" "$comps" "$depth" 1 "$q" 0 0 0 0 "$ht" 2>&1) ||
			! "$WORK/ltenc" "$u" "$size" "$nres" 0 "$comps" "$depth" 1 "$q" 0 0 0 0 "$ht" >/dev/null 2>&1; then
			fail "write lossy tiled $name: our encoder failed: $(echo "$ref" | head -1)"
			return
		fi
		local decoders="opj_decompress" dec t="" ut="" budget
		[ "$ht" = 1 ] && have ojph_expand && decoders="opj_decompress ojph_expand"
		for dec in $decoders; do
			if ! "$dec" -i "$f" -o "$f.$dec.$ext" >/dev/null 2>&1; then
				fail "write lossy tiled $name: $dec refused our codestream"
				continue
			fi
			if ! "$dec" -i "$u" -o "$u.$dec.$ext" >/dev/null 2>&1; then
				fail "write lossy tiled $name: $dec refused the untiled twin"
				continue
			fi
			if ! t=$(lt_stat "$f.$dec.$ext" "$ref" "$f") || ! ut=$(lt_stat "$u.$dec.$ext" "$ref"); then
				fail "write lossy tiled $name: $dec: $t $ut"
				continue
			fi
			# t: max bias pct mae bound    ut: max bias pct mae
			set -- $t $ut
			budget=$(python3 -c 'import sys; print("%.3f" % (0.5 * 2.0 ** (int(sys.argv[1]) - 8) * 2.0 ** ((100 - int(sys.argv[2])) / 10.0)))' "$depth" "$q")
			if python3 -c 'import sys; mx, mae, bound, umae, budget = (float(v) for v in sys.argv[1:]); sys.exit(0 if mx <= min(bound, budget) + 0.5 and mae <= 1.25 * umae + 0.05 else 1)' "$1" "$4" "$5" "$9" "$budget"; then
				pass "write lossy tiled $name: $dec decodes it within the QCD's own bound and the Quality's budget (max error $1 of $5 and $budget) and no worse than untiled (mean error $4 against $9)"
			else
				fail "write lossy tiled $name: $dec: max error $1 against a bound of $5 and a budget of $budget, mean error $4 against $9 untiled"
			fi
		done
	}

	# READ side: lt_read name source ext oracle args...
	#
	# An irreversible tiled codestream written by a reference encoder, decoded
	# by this library and by that reference, and the two decodes compared. The
	# reference is its writer's own decode, not the source: the coding is
	# lossy, and the question is whether these bytes reconstruct here to what
	# they reconstruct to there.
	#
	# The limits are those of TestLossyOracleFixturesDecode, for its reasons:
	# one count; at most 1% of samples close enough to a half to round the
	# other way (0.23% is the most measured on the sixteen files); and a mean
	# signed difference under 0.01, where truncating instead of rounding gave
	# 0.5. A row whose name ends in _n1 is held to every sample: with no
	# wavelet and a unit step both decoders round the same exact halves by the
	# same rule.
	#
	# The control is the reference's own round trip, and it is not a
	# formality: OpenJPEG 2.5.4 writes a damaged irreversible codestream for a
	# tile grid in which some tile has no samples at the coarsest resolution
	# (`-I -n 6 -t 40,40` on 96x64 decodes, by opj_decompress, 61 counts from
	# the source). A fixture that fails it is a gap, not a result.
	lt_read() {
		local name=$1 src=$2 ext=$3 oracle=$4
		shift 4
		local f="$WORK/ltr_$name.j2k" ok=1 ctl="" got=""
		if [ "$oracle" = opj ]; then
			opj_compress -i "$src" -o "$f" "$@" >/dev/null 2>&1 &&
				opj_decompress -i "$f" -o "$f.ref.$ext" >/dev/null 2>&1 || ok=0
		else
			f="$WORK/ltr_$name.j2c"
			ojph_compress -i "$src" -o "$f" "$@" >/dev/null 2>&1 &&
				ojph_expand -i "$f" -o "$f.ref.$ext" >/dev/null 2>&1 || ok=0
		fi
		if [ "$ok" = 0 ] || [ ! -s "$f.ref.$ext" ]; then
			gap "read lossy tiled $name: the reference could not produce a fixture"
			return
		fi
		if ! ctl=$(lt_stat "$f.ref.$ext" "$src") || [ "${ctl%% *}" -gt 3 ]; then
			gap "read lossy tiled $name: oracle control failed (its own decode is ${ctl%% *} counts from the source), measurement would be meaningless"
			return
		fi
		if ! "$WORK/ltdec" "$f" "$f.ours.$ext" >"$WORK/lt.err" 2>&1; then
			fail "read lossy tiled $name: we refused the reference's codestream: $(head -1 "$WORK/lt.err")"
			return
		fi
		if ! got=$(lt_stat "$f.ours.$ext" "$f.ref.$ext"); then
			fail "read lossy tiled $name: $got"
			return
		fi
		set -- $got
		local most=1
		case $name in *_n1) most=0 ;; esac
		if python3 -c 'import sys; mx, bias, pct, most = (float(v) for v in sys.argv[1:]); sys.exit(0 if mx <= most and abs(bias) <= 0.01 and pct <= most else 1)' "$1" "$2" "$3" "$most"; then
			pass "read lossy tiled $name: we decode the reference's codestream as it does ($3% of samples one count apart, mean signed difference $2; its own round trip is ${ctl%% *} from the source)"
		else
			fail "read lossy tiled $name: max difference $1, mean signed difference $2, $3% of samples differ from the reference's own decode"
		fi
	}

	# The rows, in a function so that its loop variables are its own. This
	# gate has already lost a check to a variable a helper called in between
	# had overwritten.
	lt_rows() {
		local ht c tile nres name ext f d rgbsrc dec decs twin kind
		if [ "$lt_ready" = 0 ]; then
			fail "lossy tiled: could not build the encode and decode probes"
		else
			# Control for the write side: each reference round-trips its own tiled
			# codestream exactly when the coding is reversible, on a grid that
			# does not divide the image.
			python3 scripts/mkpgm.py "$WORK/lt96.pgm" 96 64 7 >/dev/null 2>&1
			if opj_compress -i "$WORK/lt96.pgm" -o "$WORK/ltctl.j2k" -n 4 -t 40,40 >/dev/null 2>&1 &&
				opj_decompress -i "$WORK/ltctl.j2k" -o "$WORK/ltctl.pgm" >/dev/null 2>&1 &&
				cmp_raster "$WORK/ltctl.pgm" "$WORK/lt96.pgm" >/dev/null; then
				pass "lossy tiled oracle control: OpenJPEG round-trips its own tiled codestream exactly"
			else
				gap "lossy tiled oracle control failed; the write checks below would be meaningless"
			fi
			if have ojph_compress && have ojph_expand; then
				if ojph_compress -i "$WORK/lt96.pgm" -o "$WORK/ltctl.j2c" -reversible true -num_decomps 3 -tile_size '{40,40}' >/dev/null 2>&1 &&
					ojph_expand -i "$WORK/ltctl.j2c" -o "$WORK/ltctl.ojph.pgm" >/dev/null 2>&1 &&
					cmp_raster "$WORK/ltctl.ojph.pgm" "$WORK/lt96.pgm" >/dev/null; then
					pass "lossy tiled oracle control: OpenJPH round-trips its own tiled codestream exactly"
				else
					gap "lossy tiled OpenJPH control failed; the HT write checks below would be meaningless"
				fi
			fi

			# name size nres tile comps depth quality ht
			#
			# 32 divides 64. 20 and 13 do not, and put tiles at origins that are
			# odd once halved; 13 leaves a 12-sample last row and column.
			for ht in 0 1; do
				c=p1
				[ "$ht" = 1 ] && c=ht
				for tile in 32 20 13; do
					lt_write "${c}_gray8_t${tile}_q75" 64 3 "$tile" 1 8 75 "$ht"
				done
				# One to five resolutions, on the grid with odd origins.
				for nres in 1 2 4 5; do
					lt_write "${c}_gray8_t20_${nres}res_q75" 64 "$nres" 20 1 8 75 "$ht"
				done
				# Quality: the top of the range, and well below it.
				lt_write "${c}_gray8_t20_q100" 64 3 20 1 8 100 "$ht"
				lt_write "${c}_gray8_t20_q40" 64 3 20 1 8 40 "$ht"
				# Three components under the irreversible color transform, and
				# 16-bit samples.
				lt_write "${c}_rgb8_t20_q75" 64 3 20 3 8 75 "$ht"
				lt_write "${c}_rgb8_t13_q100" 64 4 13 3 8 100 "$ht"
				lt_write "${c}_rgb8_t20_1res_q100" 64 1 20 3 8 100 "$ht"
				lt_write "${c}_gray16_t20_q75" 64 3 20 1 16 75 "$ht"
				lt_write "${c}_gray16_t13_q100" 64 4 13 1 16 100 "$ht"
			done

			# At Quality 100 the steps are sized for half a count, so an 8-bit
			# image has to come back exactly, tiled and untiled (the _u twin
			# lt_write makes), and from every decoder that reads the file. A
			# decode that is not there is a failure: lt_write has reported why,
			# and a row that vanishes with it would leave the count short.
			for c in p1 ht; do
				decs="opj_decompress"
				[ "$c" = ht ] && have ojph_expand && decs="opj_decompress ojph_expand"
				for name in "${c}_gray8_t20_q100" "${c}_rgb8_t13_q100" "${c}_rgb8_t20_1res_q100"; do
					ext=pgm
					case $name in *rgb8*) ext=ppm ;; esac
					for dec in $decs; do
						for twin in "" _u; do
							f="$WORK/ltw_$name$twin.j2k"
							kind=tiled
							[ -n "$twin" ] && kind="untiled twin of"
							if [ ! -f "$f.$dec.$ext" ]; then
								fail "write lossy $kind $name at Quality 100: no decode by $dec to compare"
							elif d=$(cmp_raster "$f.$dec.$ext" "$WORK/ltw_$name.j2k.$ext"); then
								pass "write lossy $kind $name: $dec decodes it exactly"
							else
								fail "write lossy $kind $name at Quality 100: $dec: $d"
							fi
						done
					done
				done
			done

			# READ side. The RGB source is the raster the encoder probe writes
			# beside a codestream; the gray ones are hash noise.
			rgbsrc=$("$WORK/ltenc" "$WORK/ltsrc.j2k" 64 3 0 3 8 2>/dev/null)
			python3 scripts/mkpgm.py "$WORK/lt96w.pgm" 96 64 7 65535 >/dev/null 2>&1

			# OpenJPEG, Part 1. 40x40 on 96x64 puts the second column at an origin
			# that is odd only at the fourth level; 23x19 is odd from the first.
			lt_read "opj_gray8_t40_n5" "$WORK/lt96.pgm" pgm opj -I -n 5 -t 40,40
			lt_read "opj_gray8_t23x19_n3" "$WORK/lt96.pgm" pgm opj -I -n 3 -t 23,19
			lt_read "opj_gray8_t32_n6" "$WORK/lt96.pgm" pgm opj -I -n 6 -t 32,32
			lt_read "opj_gray8_t17x64_n4" "$WORK/lt96.pgm" pgm opj -I -n 4 -t 17,64
			# Untiled, as the baseline the tiled rows are held to.
			lt_read "opj_gray8_untiled_n6" "$WORK/lt96.pgm" pgm opj -I -n 6
			# No wavelet levels and a unit step: every nonzero sample reconstructs
			# at an exact half, so this row measures the rule for halves, which
			# OpenJPEG's lrintf settles as round-half-to-even.
			lt_read "opj_gray8_untiled_n1" "$WORK/lt96.pgm" pgm opj -I -n 1
			if [ -n "$rgbsrc" ] && [ -s "$rgbsrc" ]; then
				# The irreversible color transform: untiled measures its
				# rounding alone, tiled measures it with the geometry.
				lt_read "opj_rgb8_untiled_n4" "$rgbsrc" ppm opj -I -n 4
				lt_read "opj_rgb8_t22_n4" "$rgbsrc" ppm opj -I -n 4 -t 22,22
				lt_read "opj_rgb8_t40x24_n5" "$rgbsrc" ppm opj -I -n 5 -t 40,24
			else
				gap "read lossy tiled RGB: could not build the source raster"
			fi

			# OpenJPH, HT. Sixteen-bit comes from here: OpenJPEG 2.5.4's own
			# decode of a 16-bit irreversible codestream is up to three counts
			# from OpenJPH's of the same bytes, and this library agrees with
			# OpenJPH.
			if have ojph_compress && have ojph_expand; then
				lt_read "ojph_gray8_t40_d5" "$WORK/lt96.pgm" pgm ojph -reversible false -num_decomps 5 -tile_size '{40,40}'
				lt_read "ojph_gray8_t23x19_d3" "$WORK/lt96.pgm" pgm ojph -reversible false -num_decomps 3 -tile_size '{23,19}'
				lt_read "ojph_gray8_t96x9_d2" "$WORK/lt96.pgm" pgm ojph -reversible false -num_decomps 2 -tile_size '{96,9}'
				lt_read "ojph_gray16_t23x19_d3" "$WORK/lt96w.pgm" pgm ojph -reversible false -num_decomps 3 -tile_size '{23,19}'
				lt_read "ojph_gray16_t40_d5" "$WORK/lt96w.pgm" pgm ojph -reversible false -num_decomps 5 -tile_size '{40,40}'
				if [ -n "$rgbsrc" ] && [ -s "$rgbsrc" ]; then
					lt_read "ojph_rgb8_untiled_d3" "$rgbsrc" ppm ojph -reversible false -num_decomps 3
					lt_read "ojph_rgb8_t20x12_d3" "$rgbsrc" ppm ojph -reversible false -num_decomps 3 -tile_size '{20,12}'
				fi
			else
				gap "read lossy tiled HT: OpenJPH not installed"
			fi
		fi
	}
	lt_rows

	# Subsampled components, tiled and irreversible at once. Each
	# tile-component is cut from its own component's plane and quantized at
	# that component's own origin, which is a second grid for the subband walk
	# to get wrong: 20 and 13 put chroma tiles at origins the luma tiles do not
	# have. sub_write holds the result to the exact source samples, which
	# Quality 100 delivers here.
	sub_write "420_lossy_tiled20" 2 2 20 1
	sub_write "422_lossy_tiled13" 2 1 13 1

	# ---- Lossless coding of full-range samples --------------------------------
	#
	# A reversible QCD marker promises how many magnitude bit-planes each
	# subband occupies, Mb = G + exponent - 1, and a code-block with more than
	# that cannot be described in a packet header. This encoder's exponents
	# were not the standard's (precision + i/3 over the subband's index, where
	# the standard has precision + the band's gain) and nothing measured
	# whether two guard bits were enough. A 16x16 image of 0 and 65535 at three
	# resolutions decoded through OpenJPEG with 181 of 256 samples wrong and no
	# error, and this library's decoder returned the same 181; the HT form of
	# the same file was refused by OpenJPEG and by OpenJPH. Every lossless
	# check above uses content that never reaches the limit.
	#
	# frenc writes the cases: content at the two ends of the sample range, each
	# beside its source as a PGM or PPM, or as planar little-endian int16 for
	# the signed ones, which go through EncodeInt16. It prints
	# "name coder components stream reference" per case.
	cat >"$WORK/frenc.go" <<'GOEOF'
//go:build ignore

package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

// adversarial is the 16x16 arrangement found by search: with the two ends of
// the range where it is true and false, a 5/3 highpass band's lowpass grows a
// bit past the band's nominal range.
func adversarial(x, y int) bool {
	const hx = "------+--+++--+-"
	const vy = "--+--+++++++--+-"
	x, y = x%16, y%16
	return y >= 2 && y <= 14 && (hx[x] == '+') == (vy[y] == '+')
}

type rgbColor struct{ r, g, b uint8 }

func (c rgbColor) RGBA() (uint32, uint32, uint32, uint32) {
	return uint32(c.r) * 0x101, uint32(c.g) * 0x101, uint32(c.b) * 0x101, 0xffff
}

type rgbImage struct {
	w, h int
	pix  []uint8
}

func (m *rgbImage) ColorModel() color.Model {
	return color.ModelFunc(func(c color.Color) color.Color {
		r, g, b, _ := c.RGBA()
		return rgbColor{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)}
	})
}
func (m *rgbImage) Bounds() image.Rectangle { return image.Rect(0, 0, m.w, m.h) }
func (m *rgbImage) At(x, y int) color.Color {
	i := 3 * (y*m.w + x)
	return rgbColor{m.pix[i], m.pix[i+1], m.pix[i+2]}
}

type fcase struct {
	kind, content string // gray8, gray16, rgb8, int16x1, int16x3; adversarial, lasttile, noise, binary
	w, h, tile    int
	nres          int
}

func main() {
	dir := os.Args[1]
	var cases []fcase
	// One component at 16 bits, unsigned and signed, at the resolution count
	// that failed and the one on each side of it. The exponents of the
	// coarsest level's detail bands were a bit-plane short at every count
	// from two up; three is where this pattern needs the plane.
	for _, n := range []int{2, 3, 4} {
		cases = append(cases,
			fcase{"gray16", "adversarial", 16, 16, 0, n},
			fcase{"int16x1", "adversarial", 16, 16, 0, n})
	}
	cases = append(cases,
		fcase{"gray8", "adversarial", 16, 16, 0, 3},
		// p, not-p, p: the color transform's differences span twice the range.
		fcase{"rgb8", "adversarial", 16, 16, 0, 3},
		fcase{"rgb8", "adversarial", 8, 8, 0, 2},
		fcase{"int16x3", "adversarial", 8, 8, 0, 2},
		// Signed, three components, each sample at one end of the range.
		fcase{"int16x3", "binary", 8, 8, 0, 2},
		// The demanding content in the last tile only: the guard bits are one
		// number for the codestream, so every tile has to be measured.
		fcase{"gray16", "lasttile", 32, 32, 16, 3},
		fcase{"int16x1", "lasttile", 32, 32, 16, 3},
		fcase{"rgb8", "lasttile", 32, 32, 16, 3})
	// Noise over the whole range never needed more planes than were declared.
	// It is here for the other half of the change: every lossless QCD is
	// different now, and these are the files that show it is still read.
	for _, n := range []int{1, 3, 6} {
		cases = append(cases, fcase{"gray16", "noise", 48, 40, 0, n})
	}
	for _, n := range []int{3, 5} {
		cases = append(cases, fcase{"gray16", "noise", 48, 40, 20, n})
	}
	for _, ht := range []bool{false, true} {
		for _, c := range cases {
			comps, lo, hi := 1, 0, 255
			switch c.kind {
			case "gray16":
				hi = 65535
			case "rgb8":
				comps = 3
			case "int16x1":
				lo, hi = -32768, 32767
			case "int16x3":
				comps, lo, hi = 3, -32768, 32767
			}
			seed := uint32(99 + c.nres)
			rnd := func() uint32 { seed = seed*1664525 + 1013904223; return seed >> 8 }
			planes := make([][]int, comps)
			for ci := range planes {
				planes[ci] = make([]int, c.w*c.h)
			}
			for i := 0; i < c.w*c.h; i++ {
				x, y := i%c.w, i/c.w
				for ci := 0; ci < comps; ci++ {
					v := lo
					switch c.content {
					case "adversarial", "lasttile":
						on := adversarial(x, y)
						if ci == 1 {
							on = !on
						}
						if c.content == "lasttile" && (x < c.w/2 || y < c.h/2) {
							on = false
						}
						if on {
							v = hi
						}
					case "noise":
						v = lo + int(rnd()%uint32(hi-lo+1))
					default:
						if rnd()&1 == 1 {
							v = hi
						}
					}
					planes[ci][i] = v
				}
			}

			o := &jp2.Options{Format: jp2.FormatJ2K, Lossless: true, HighThroughput: ht, NumResolutions: c.nres}
			if c.tile > 0 {
				o.TileSize = image.Pt(c.tile, c.tile)
			}
			coder := "p1"
			if ht {
				coder = "ht"
			}
			name := fmt.Sprintf("%s_%s_%s_%dx%d_t%d_r%d", coder, c.kind, c.content, c.w, c.h, c.tile, c.nres)
			var buf bytes.Buffer
			var err error
			var ref []byte
			ext := ".pgm"
			switch c.kind {
			case "gray8":
				m := image.NewGray(image.Rect(0, 0, c.w, c.h))
				for i, v := range planes[0] {
					m.Pix[i] = uint8(v)
				}
				err = jp2.Encode(&buf, m, o)
				ref = append([]byte(fmt.Sprintf("P5\n%d %d\n255\n", c.w, c.h)), m.Pix...)
			case "gray16":
				m := image.NewGray16(image.Rect(0, 0, c.w, c.h))
				for i, v := range planes[0] {
					m.Pix[2*i], m.Pix[2*i+1] = uint8(v>>8), uint8(v)
				}
				err = jp2.Encode(&buf, m, o)
				ref = append([]byte(fmt.Sprintf("P5\n%d %d\n65535\n", c.w, c.h)), m.Pix...)
			case "rgb8":
				m := &rgbImage{w: c.w, h: c.h, pix: make([]uint8, 3*c.w*c.h)}
				for ci := 0; ci < 3; ci++ {
					for i, v := range planes[ci] {
						m.pix[3*i+ci] = uint8(v)
					}
				}
				err = jp2.Encode(&buf, m, o)
				ref = append([]byte(fmt.Sprintf("P6\n%d %d\n255\n", c.w, c.h)), m.pix...)
				ext = ".ppm"
			default:
				m := &jp2.Int16Image{Width: c.w, Height: c.h}
				for _, p := range planes {
					comp := make([]int16, len(p))
					for i, v := range p {
						comp[i] = int16(v)
						ref = append(ref, byte(v), byte(v>>8))
					}
					m.Components = append(m.Components, comp)
				}
				err = jp2.EncodeInt16(&buf, m, o)
				ext = ".rawl"
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, name+":", err)
				os.Exit(1)
			}
			stream := filepath.Join(dir, "fr_"+name+".j2k")
			source := filepath.Join(dir, "fr_"+name+".src"+ext)
			if err := os.WriteFile(stream, buf.Bytes(), 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			if err := os.WriteFile(source, ref, 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			fmt.Printf("%s\t%s\t%d\t%s\t%s\n", name, coder, comps, stream, source)
		}
	}
}
GOEOF

	# fr_same <decoded> <reference>: the same samples. Rasters go through
	# cmp_raster, which reads the header. The signed cases are planar
	# little-endian int16 on both sides, which is what opj_decompress writes
	# to .rawl and ojph_expand to .raw, so the bytes are compared.
	fr_same() {
		case "$2" in
		*.rawl) cmp -s "$1" "$2" ;;
		*) cmp_raster "$1" "$2" >/dev/null ;;
		esac
	}

	# In a function so that its loop variables are its own; see lt_rows.
	fr_rows() {
		local name coder comps stream ref ext out n f prec

		# Controls. Each reference round-trips its own lossless encode of the
		# reported pattern, unsigned and signed, so a refusal or a wrong sample
		# below is not the reference's doing. The signed raster is the same
		# pattern at the two ends of the int16 range.
		#
		# The controls have one component, and in the rows below OpenJPEG only
		# ever reads this library's files. That is deliberate, and it is not
		# to be simplified into having opj_compress write a three-component
		# control or fixture: OpenJPEG 2.5.4's own lossless encoder has the
		# fault these rows are here for. It writes the standard's exponents
		# with two guard bits and measures nothing, and the reversible color
		# transform's extra bit overruns them. Given the three-component form
		# of this pattern (planes p, not-p, p at 0 and 255, 16x16, -n 3),
		# opj_compress writes a file that opj_decompress, and this library,
		# decode with 527 of 768 samples wrong, by up to 158; with -mct 0 the
		# round trip is exact. OpenJPH round-trips that image, and writes and
		# reads HT only.
		python3 -c '
import struct, sys
hx, vy = "------+--+++--+-", "--+--+++++++--+-"
on = [2 <= y <= 14 and (hx[x] == "+") == (vy[y] == "+") for y in range(16) for x in range(16)]
open(sys.argv[1], "wb").write(b"P5\n16 16\n65535\n" + b"".join(struct.pack(">H", 65535 if v else 0) for v in on))
open(sys.argv[2], "wb").write(b"".join(struct.pack("<h", 32767 if v else -32768) for v in on))
' "$WORK/fr_ctl.pgm" "$WORK/fr_ctl.rawl"
		cp "$WORK/fr_ctl.rawl" "$WORK/fr_ctl.raw"
		if opj_compress -i "$WORK/fr_ctl.pgm" -o "$WORK/fr_ctl.j2k" -n 3 >/dev/null 2>&1 &&
			opj_decompress -i "$WORK/fr_ctl.j2k" -o "$WORK/fr_ctl.opj.pgm" >/dev/null 2>&1 &&
			cmp_raster "$WORK/fr_ctl.opj.pgm" "$WORK/fr_ctl.pgm" >/dev/null &&
			opj_compress -i "$WORK/fr_ctl.rawl" -F 16,16,1,16,s -o "$WORK/fr_ctls.j2k" -n 3 >/dev/null 2>&1 &&
			opj_decompress -i "$WORK/fr_ctls.j2k" -o "$WORK/fr_ctls.opj.rawl" >/dev/null 2>&1 &&
			cmp -s "$WORK/fr_ctls.opj.rawl" "$WORK/fr_ctl.rawl"; then
			pass "lossless full range oracle control: OpenJPEG round-trips the adversarial 16-bit pattern exactly, unsigned and signed"
		else
			gap "lossless full range: OpenJPEG does not round-trip the adversarial pattern; the checks below would be meaningless"
			return
		fi
		local ojph_ok=0
		if have ojph_compress && have ojph_expand; then
			if ojph_compress -i "$WORK/fr_ctl.pgm" -o "$WORK/fr_ctl.j2c" -reversible true -num_decomps 2 >/dev/null 2>&1 &&
				ojph_expand -i "$WORK/fr_ctl.j2c" -o "$WORK/fr_ctl.ojph.pgm" >/dev/null 2>&1 &&
				cmp_raster "$WORK/fr_ctl.ojph.pgm" "$WORK/fr_ctl.pgm" >/dev/null &&
				ojph_compress -i "$WORK/fr_ctl.raw" -o "$WORK/fr_ctls.j2c" -dims "{16,16}" -num_comps 1 \
					-signed true -bit_depth 16 -downsamp "{1,1}" -reversible true -num_decomps 2 >/dev/null 2>&1 &&
				ojph_expand -i "$WORK/fr_ctls.j2c" -o "$WORK/fr_ctls.ojph.raw" >/dev/null 2>&1 &&
				cmp -s "$WORK/fr_ctls.ojph.raw" "$WORK/fr_ctl.rawl"; then
				pass "lossless full range oracle control: OpenJPH round-trips the adversarial 16-bit pattern exactly, unsigned and signed"
				ojph_ok=1
			else
				gap "lossless full range: OpenJPH does not round-trip the adversarial pattern; its checks are skipped"
			fi
		fi

		# The marker itself, against the reference's: for an ordinary image
		# OpenJPEG and this library have to write the same guard bits and the
		# same exponent for every subband. opj_dump prints both files' QCD the
		# same way, so the two lines are compared as text.
		for n in "8 3" "8 6" "16 3" "16 6"; do
			prec=${n% *}
			f="$WORK/fr_qcd_${prec}_${n#* }"
			if ! go run "$WORK/p1enc.go" "$f.j2k" 64 "${n#* }" 0 1 "$prec" >"$WORK/fr.src" 2>/dev/null ||
				! opj_compress -i "$(cat "$WORK/fr.src")" -o "$f.ref.j2k" -n "${n#* }" >/dev/null 2>&1; then
				gap "lossless QCD $prec-bit ${n#* } resolutions: could not write both codestreams"
				continue
			fi
			out=$(opj_dump -i "$f.j2k" 2>/dev/null | grep -E 'numgbits|stepsizes' | head -2 | tr -s ' \t\n' ' ')
			if [ -n "$out" ] && [ "$out" = "$(opj_dump -i "$f.ref.j2k" 2>/dev/null | grep -E 'numgbits|stepsizes' | head -2 | tr -s ' \t\n' ' ')" ]; then
				pass "lossless QCD $prec-bit ${n#* } resolutions: the guard bits and exponents are the ones OpenJPEG writes ($(echo "$out" | cut -c1-60)...)"
			else
				fail "lossless QCD $prec-bit ${n#* } resolutions: we write $out"
			fi
		done

		if ! go run "$WORK/frenc.go" "$WORK" >"$WORK/fr_cases.tsv" 2>"$WORK/fr.err"; then
			fail "lossless full range: our encoder failed: $(head -1 "$WORK/fr.err")"
			return
		fi
		while IFS=$'\t' read -r name coder comps stream ref; do
			ext=${ref##*.}
			if ! opj_decompress -i "$stream" -o "$stream.opj.$ext" >/dev/null 2>&1; then
				fail "lossless full range $name: OpenJPEG refused our codestream"
			elif fr_same "$stream.opj.$ext" "$ref"; then
				pass "lossless full range $name: OpenJPEG decodes it exactly"
			else
				fail "lossless full range $name: OpenJPEG decodes different samples"
			fi
			# OpenJPH reads HT only. Its tool writes signed samples to .raw, one
			# component at a time, and has no raster for three: its TIFF clips
			# them at zero. Those rows are OpenJPEG's alone.
			[ "$coder" = ht ] && [ "$ojph_ok" = 1 ] || continue
			if [ "$ext" = rawl ]; then
				[ "$comps" = 1 ] || continue
				ext=raw
			fi
			if ! ojph_expand -i "$stream" -o "$stream.ojph.$ext" >/dev/null 2>&1; then
				fail "lossless full range $name: OpenJPH refused our codestream"
			elif fr_same "$stream.ojph.$ext" "$ref"; then
				pass "lossless full range $name: OpenJPH decodes it exactly"
			else
				fail "lossless full range $name: OpenJPH decodes different samples"
			fi
		done <"$WORK/fr_cases.tsv"
	}
	fr_rows
fi

echo
echo "=== capability matrix ==="
#
# The checks above cover 8-bit greyscale. This section covers the rest of what
# the format supports, because a gate that only exercises one corner is how
# every defect outside that corner survived: the lossy path, tiled images and
# float components were all non-conforming while the greyscale gate was green.
#
if ! have ojph_expand; then
	gap "OpenJPH not installed; capability matrix unchecked"
else
	MX="$WORK/matrix"
	# ---- speed against OpenJPEG and OpenJPH -------------------------------
	#
	# Reported, not thresholded. A threshold on a shared machine is a check
	# that gets excused later; the only assertion is a loose sanity bound that
	# no amount of machine noise reaches and a broken inner loop would.
	#
	# The reference tools are command-line programs, so their timings carry
	# process start and file I/O — about 5.5 ms here — that an in-process Go
	# call does not pay. That is stated rather than subtracted: at 512x512 the
	# overhead dominated and made this library look eleven times faster than
	# OpenJPH, which reversed at 2048x2048 into a 1.6x win on encode and a 1.6x
	# loss on decode. The fixture is large for that reason.
	if ! command -v ojph_compress >/dev/null 2>&1; then
		skip "codec speed: ojph_compress is not installed"
	elif ! go build -o "$WORK/j2kbench" ./scripts/j2kbench/ 2>/dev/null; then
		fail "codec speed: could not build scripts/j2kbench"
	else
		SPD="$WORK/speed"
		mkdir -p "$SPD"
		if ! python3 scripts/mkpgm.py "$SPD/s.pgm" 1024 1024 5 >/dev/null 2>&1; then
			gap "codec speed: could not build the fixture"
		else
			ours=$("$WORK/j2kbench" "$SPD/s.pgm" 2 ht 2>/dev/null | awk '$1=="encode"{print $2}')
			refs=$(bash scripts/j2kcmp.sh "$SPD" "$SPD/s.pgm" 2 2>/dev/null | awk -F'\t' '$1=="openjph"{print $2}')
			if [ -z "$ours" ] || [ -z "$refs" ]; then
				gap "codec speed: one of the timings did not produce a number"
			else
				ratio=$(awk -v a="$ours" -v b="$refs" 'BEGIN{if(b<=0){print "0"}else{printf "%.2f", a/b}}')
				over=$(awk -v r="$ratio" 'BEGIN{print (r>20)?1:0}')
				if [ "$over" = "1" ]; then
					fail "codec speed: HT encode is ${ratio}x OpenJPH's including its process start; an inner loop is broken, not merely slow"
				else
					pass "codec speed: HT encode ${ours}ms against OpenJPH's ${refs}ms wall clock (process start included, about 5.5ms of it) — reported, not thresholded, beyond a 20x sanity bound"
				fi
			fi
		fi
	fi

	# ---- codestream features: decoded exactly, or refused by name ------------
	#
	# A codestream may use a good deal an encoder rarely chooses, and for each
	# such feature the decoder now does one of two things: reads it as the
	# reference decoder does, or returns an error wrapping
	# ErrUnsupportedFeature that names it. It used to do a third, which was to
	# parse the marker, ignore it and return an image. Run against the decoder
	# as it was, every row below fails but the two for predictable termination,
	# which asks nothing of a decoder: more than 6000 of 6144 samples wrong for
	# each code-block style and for POC, 2637 to 3420 of 4096 in each component
	# for RPCL, and no error from any of them.
	#
	# OpenJPEG writes the features and decodes them; a row is exact when our
	# decode equals its decode, and the control is that its decode equals the
	# source. Refusals are checked on the error text, since a refusal that
	# does not say what it refuses cannot be told from a parse failure.
	if ! have opj_compress || ! have opj_decompress; then
		gap "codestream features: opj_compress and opj_decompress are not installed"
	else
		FEAT="$WORK/features"
		mkdir -p "$FEAT"
		python3 scripts/mkpgm.py "$FEAT/src.pgm" 96 64 7 >/dev/null 2>&1

		# feature_exact <label> <opj_compress args...>
		feature_exact() {
			label=$1
			shift
			f="$FEAT/x.j2k"
			rm -f "$f" "$FEAT/x.pgm"
			if ! opj_compress -i "$FEAT/src.pgm" -o "$f" "$@" >/dev/null 2>&1 ||
				! opj_decompress -i "$f" -o "$FEAT/x.pgm" >/dev/null 2>&1; then
				gap "$label: OpenJPEG could not produce the fixture"
				return
			fi
			if ! cmp_raster "$FEAT/x.pgm" "$FEAT/src.pgm" >/dev/null; then
				gap "$label: OpenJPEG does not round-trip its own fixture, so it is no reference"
				return
			fi
			out=$(go run ./scripts/decodecmp "$f" "$FEAT/src.pgm" 2>&1)
			if [ "$out" = "0" ]; then
				pass "$label: we decode OpenJPEG's codestream exactly"
			else
				fail "$label: $(echo "$out" | head -1 | cut -c1-120)"
			fi
		}
		# feature_refused <label> <text the error must contain> <opj_compress args...>
		feature_refused() {
			label=$1
			want=$2
			shift 2
			f="$FEAT/x.j2k"
			rm -f "$f"
			if ! opj_compress -i "$FEAT/src.pgm" -o "$f" "$@" >/dev/null 2>&1; then
				gap "$label: OpenJPEG could not produce the fixture"
				return
			fi
			out=$(go run ./scripts/decodecmp "$f" "$FEAT/src.pgm" 2>&1)
			case "$out" in
			*"$want"*"is not supported"*) pass "$label: refused by name" ;;
			*) fail "$label: expected a refusal naming \"$want\", got: $(echo "$out" | head -1 | cut -c1-120)" ;;
			esac
		}

		# Code-block style (Table A.19). Reset, vertically causal context and
		# segmentation symbols change what the arithmetic decoder is asked and
		# are decoded; predictable termination changes nothing for a decoder.
		# Bypass and termination on each pass divide the data into codeword
		# segments the packet reader does not read, and are refused.
		for m in 2 8 16 32 10 34 40 58; do
			feature_exact "code-block style $m" -M "$m"
			feature_exact "code-block style $m, 16x16 blocks, tiles" -M "$m" -b 16,16 -t 40,24 -n 3
		done
		feature_refused "code-block style 1 (bypass)" "selective arithmetic coding bypass (0x01)" -M 1
		feature_refused "code-block style 4 (termination on each pass)" "termination on each coding pass (0x04)" -M 4
		feature_refused "code-block style 63" "selective arithmetic coding bypass (0x01) and termination on each coding pass (0x04)" -M 63

		# Progression order changes (A.6.6). With one component and one precinct
		# a resolution every order is the same sequence, so the fixtures have a
		# precinct partition and two layers, where they are not.
		feature_exact "POC, two progressions" -n 3 -b 16,16 -c "[16,16]" \
			-POC T1=0,0,1,2,1,PCRL/T1=2,0,1,3,1,RPCL
		feature_exact "POC, two progressions over two layers" -n 3 -b 16,16 -c "[16,16]" -r 2,1 \
			-POC T1=0,0,2,2,1,PCRL/T1=2,0,2,3,1,CPRL

		# RPCL over components on different grids (B.12.1.3): position is an
		# image position, not a precinct index.
		if python3 -c "import sys; w, h = 64, 64; sys.stdout.buffer.write(bytes((x*3+y) % 256 for y in range(h) for x in range(w)) + bytes((x*5+y*7) % 256 for y in range(h//2) for x in range(w//2)) + bytes((x*11+y*3) % 256 for y in range(h//2) for x in range(w//2)))" >"$FEAT/yuv420.raw" 2>/dev/null &&
			opj_compress -i "$FEAT/yuv420.raw" -o "$FEAT/rpcl.j2k" -F "64,64,3,8,u@1x1:2x2:2x2" \
				-n 3 -r 1 -p RPCL -c "[16,16]" >/dev/null 2>&1; then
			if out=$(go run ./scripts/subsampcmp "$FEAT/rpcl.j2k" "$FEAT/yuv420.raw" 2 2 2>&1); then
				pass "RPCL with a precinct partition on 4:2:0 components: every component exact ($out)"
			else
				fail "RPCL with a precinct partition on 4:2:0 components: $out"
			fi
		else
			gap "RPCL on subsampled components: OpenJPEG could not produce the fixture"
		fi

		# An HT code-block whose cleanup pass ends above its lowest bit-plane,
		# which is how an HT encoder working to a rate leaves a block. No
		# encoder here writes one, so OpenJPH's file has every exponent of its
		# QCD raised: each block then has that many more bit-planes than its
		# cleanup pass reaches, and nothing else of the file changes. Where the
		# pass sits is in ISO/IEC 15444-15 7.6 and B.3, and the decode is
		# written from them (entropy.HTDecoder.DecodePlaced); here it is held
		# to what both references return for the same edited file.
		#
		# The two are one check and not two: their HT block decoders carry one
		# notice. They agree on these files. It was once recorded that they do
		# not, from a comparison of their PGM files made at one offset, where
		# opj_decompress writes a comment line in the header and ojph_expand
		# does not; every comparison here parses the header.
		#
		# The reversible file has to come back as each reference's samples.
		# For the irreversible one the edit also halves every step size, so
		# the image is the unedited file's, and the decode has to be as near
		# each reference as the unedited file is.
		if have ojph_compress && have ojph_expand; then
			python3 - "$WORK/htp.pgm" <<'PYEOF'
import sys
w, h = 48, 40
pix = bytes(128 + (((x * 7 + y * 13) ^ (x * y)) % 29) - 14 for y in range(h) for x in range(w))
open(sys.argv[1], 'wb').write(b'P5\n%d %d\n255\n' % (w, h) + pix)
PYEOF
			htp_up() {
				python3 - "$1" "$2" "$3" <<'PYEOF'
import struct, sys
d = bytearray(open(sys.argv[1], 'rb').read())
p = 2
while d[p:p+2] != b'\xff\x5c':
    p += 2 + struct.unpack('>H', d[p+2:p+4])[0]
length = struct.unpack('>H', d[p+2:p+4])[0]
stride = {0: 1, 2: 2}[d[p+4] & 0x1f]
for i in range(p + 5, p + 2 + length, stride):
    d[i] += int(sys.argv[3]) << 3
open(sys.argv[2], 'wb').write(d)
PYEOF
			}
			for kind in reversible irreversible; do
				htp_args="-reversible true"
				[ "$kind" = irreversible ] && htp_args="-reversible false -qstep 0.01"
				f="$WORK/htp_$kind.j2c"
				# shellcheck disable=SC2086
				if ! ojph_compress -i "$WORK/htp.pgm" -o "$f" $htp_args -num_decomps 2 >/dev/null 2>&1; then
					gap "HT cleanup pass above the lowest bit-plane, $kind: OpenJPH could not write the fixture"
					continue
				fi
				bad=""
				base_j=0
				base_o=0
				for up in 0 1 2 3; do
					g="$WORK/htp_${kind}_up$up.j2c"
					if [ "$up" = 0 ]; then
						cp "$f" "$g"
					else
						htp_up "$f" "$g" "$up"
					fi
					if ! ojph_expand -i "$g" -o "$g.ojph.pgm" >/dev/null 2>&1 ||
						! opj_decompress -i "$g" -o "$g.opj.pgm" >/dev/null 2>&1; then
						bad="$up planes up: a reference does not decode the edited file"
						break
					fi
					nj=$(go run ./scripts/decodecmp "$g" "$g.ojph.pgm" 2>&1)
					no=$(go run ./scripts/decodecmp "$g" "$g.opj.pgm" 2>&1)
					case "$nj$no" in
					*[!0-9]*)
						bad="$up planes up: $(echo "$nj $no" | head -1 | cut -c1-90)"
						break
						;;
					esac
					if [ "$up" = 0 ]; then
						base_j=$nj
						base_o=$no
						continue
					fi
					if [ "$kind" = reversible ]; then
						if [ "$nj" != 0 ] || [ "$no" != 0 ]; then
							bad="$up planes up: $nj samples differ from OpenJPH's and $no from OpenJPEG's"
							break
						fi
						if [ "$(cmp_raster "$g.ojph.pgm" "$WORK/htp.pgm")" = exact ]; then
							bad="$up planes up: the edited file decodes to the source, so the edit reached nothing"
							break
						fi
					elif [ "$nj" -gt "$base_j" ] || [ "$no" -gt "$base_o" ]; then
						bad="$up planes up: $nj samples differ from OpenJPH's and $no from OpenJPEG's, where the unedited file has $base_j and $base_o"
						break
					fi
				done
				if [ -n "$bad" ]; then
					fail "HT cleanup pass above the lowest bit-plane, $kind: $bad"
				elif [ "$kind" = reversible ]; then
					pass "HT cleanup pass above the lowest bit-plane, reversible: one, two and three planes up decode to OpenJPH's samples and to OpenJPEG's"
				else
					pass "HT cleanup pass above the lowest bit-plane, irreversible: one, two and three planes up are as near both references as the unedited file ($base_j samples from OpenJPH's, $base_o from OpenJPEG's)"
				fi
			done
		else
			skip "HT cleanup pass above the lowest bit-plane: OpenJPH is not installed"
		fi

		# The hand-edited inputs: every refusal, every legal neighbor of one,
		# and the features no encoder here writes. Each test has to be seen to
		# run and pass: "go test -run" of a name that matches nothing exits 0.
		feature_tests="
			TestUnsupportedFeaturesAreRefusedByName TestHalfDecodeRefusesUnsupportedFeatures
			TestInt16DecodeRefusesUnsupportedFeatures TestHTRefinementPassesAreRefused
			TestDecodeRefusesMixedPrecisionAsAnImage
			TestProgressiveDecoderRefusesWhatItDoesNotReconstruct TestOracleWrittenRefusals
			TestSupportedNeighborsDecodeAsBefore TestCodeBlockStylesDecodeExactly
			TestPOCReplacesTheCODProgression TestPOCFromOpenJPEG TestTilePartQuantizationIsApplied
			TestRPCLWalksImagePositions TestDequantizationUsesEachComponentsPrecision
			TestProgressiveDecoderReadsLayersInOrder TestProgressiveDecoderPlacesClippedCodeBlocks
			TestBlockCoderFollowsTheCodeBlockStyle TestEditedCodestreamsNeverPanic
			TestNLTTypesOtherThanThreeAreRefused TestHTCleanupPassAboveTheLowestBitPlaneIsPlaced
			TestHTCodeBlockLeftNoBitPlaneIsRefused TestPart1CodeBlockLeftNoBitPlaneIsZeros"
		# shellcheck disable=SC2086  # the list is split into names on purpose
		feature_want=$(echo $feature_tests | wc -w | tr -d ' ')
		# shellcheck disable=SC2086
		out=$(go test ./ -count=1 -v -run "^($(echo $feature_tests | tr ' ' '|'))\$" 2>&1)
		feature_ran=$(echo "$out" | grep -c '^--- PASS: ')
		if echo "$out" | has '^ok' && [ "$feature_ran" = "$feature_want" ]; then
			pass "codestream features: every unimplemented one is refused by name at every entry point, and every implemented neighbor decodes to the unedited samples ($feature_ran tests)"
		else
			fail "codestream features: $feature_ran of the $feature_want refusal and neighbor tests ran and passed"
			echo "$out" | bash scripts/failing-tests
		fi
	fi

	# ---- NLT: which non-linearity, over which depth ------------------------
	#
	# An NLT marker segment (ISO/IEC 15444-2 A.3.10) names its non-linearity
	# in Tnlt and the depth and sign it is defined over in BDnlt. The decoder
	# stored both and read neither: it applied type 3, the sign-magnitude
	# transform floats need, to a component with an NLT segment of any type.
	# Run against the decoder as it was, every row below fails, each with a
	# decode that returns samples and no error.
	#
	# OpenJPH is the only tool here that writes the marker, and it writes one
	# form of it: type 3, for every component. The rest is reached by changing
	# one byte of its file, and what ojph_expand does with the changed file is
	# both the expectation and the control that the byte means what the row
	# says: it refuses types 1, 2 and 4 and a BDnlt that is not Ssiz, and it
	# decodes type 0, "no non-linearity", to other samples than the source.
	if ! have ojph_compress || ! have ojph_expand; then
		gap "NLT types: ojph_compress and ojph_expand are not installed"
	else
		nf="$WORK/nlt.j2c"
		if ! ojph_compress -i "$WORK/src.pfm" -o "$nf" -num_decomps 2 -reversible true >/dev/null 2>&1 ||
			! ojph_expand -i "$nf" -o "$nf.ctl.pfm" >/dev/null 2>&1 ||
			! go run ./scripts/floatpfm cmp "$WORK/src.pfm" "$nf.ctl.pfm" >/dev/null 2>&1; then
			gap "NLT types: OpenJPH does not round-trip its own float fixture, so it is no reference"
		elif ! go run ./scripts/floatpfm dec "$nf" "$nf.ours.pfm" >/dev/null 2>&1 ||
			! go run ./scripts/floatpfm cmp "$WORK/src.pfm" "$nf.ours.pfm" >/dev/null 2>&1; then
			fail "NLT types: the unedited file, type 3, does not decode to the source"
		else
			# nlt_refused <label> <byte of the segment> <value> <the oracle: refuses|differs> <text the error must contain> [<text after it>]
			nlt_refused() {
				label=$1
				e="$WORK/nlt-edit.j2c"
				rm -f "$e" "$e.pfm" "$e.ours.pfm"
				if ! python3 -c '
import struct, sys
d = bytearray(open(sys.argv[1], "rb").read())
p = 2
while d[p:p + 2] != b"\xff\x76":
    if d[p:p + 2] == b"\xff\x90":
        sys.exit("no NLT marker segment in the main header")
    p += 2 + struct.unpack(">H", d[p + 2:p + 4])[0]
d[p + int(sys.argv[3])] = int(sys.argv[4], 0)
open(sys.argv[2], "wb").write(d)' "$nf" "$e" "$2" "$3" 2>/dev/null; then
					gap "$label: the fixture has no NLT segment to edit"
					return
				fi
				if ojph_expand -i "$e" -o "$e.pfm" >/dev/null 2>&1; then
					oracle=reads
					go run ./scripts/floatpfm cmp "$nf.ctl.pfm" "$e.pfm" >/dev/null 2>&1 || oracle=differs
				else
					oracle=refuses
				fi
				if [ "$oracle" != "$4" ]; then
					gap "$label: OpenJPH $oracle the edited file where the row expects it $4, so the edit is not what the row says"
					return
				fi
				out=$(go run ./scripts/floatpfm dec "$e" "$e.ours.pfm" 2>&1)
				case "$out" in
				*"$5"*"${6:-is not supported}"*) pass "$label: refused by name (OpenJPH $oracle)" ;;
				*) fail "$label: expected a refusal naming \"$5\", got: $(echo "${out:-a decode with no error}" | head -1 | cut -c1-120)" ;;
				esac
			}
			nlt_refused "NLT type 0 (no non-linearity)" 7 0 differs "NLT type 0,"
			nlt_refused "NLT type 1 (gamma)" 7 1 refuses "NLT type 1,"
			nlt_refused "NLT type 2 (lookup table)" 7 2 refuses "NLT type 2,"
			nlt_refused "NLT type 4 (reserved)" 7 4 refuses "NLT type 4,"
			nlt_refused "NLT type 3 with a BDnlt that is not Ssiz" 6 0x1f refuses "NLT type 3 over a depth or sign other than the component's" "K.2.3 does not allow"
		fi
	fi

	# ---- the RGN region-of-interest marker --------------------------------
	#
	# RGN is parsed rather than skipped, and an ROI style the standard does not
	# define is refused. The max-shift reconstruction behind it is NOT
	# implemented, and the reason is measured rather than asserted: no encoder
	# available here writes a stream where the shift is applied.
	#
	# opj_compress -ROI c=0,U=n emits the marker with SPrgn=n and shifts
	# nothing. Its with-ROI and without-ROI streams decode to identical samples
	# — 0 of 1536 differ — and the files differ by exactly seven bytes, which is
	# the RGN segment itself. The check below re-establishes that every run, so
	# the day an oracle does produce a real ROI this stops passing for the
	# stated reason and starts being a gap that can be closed.
	if ! command -v opj_compress >/dev/null 2>&1; then
		skip "RGN marker: opj_compress is not installed"
	else
		RGND="$WORK/rgn"
		mkdir -p "$RGND"
		rgn_ok=1
		python3 scripts/mkpgm.py "$RGND/src.pgm" 48 32 7 >/dev/null 2>&1 || rgn_ok=0
		opj_compress -i "$RGND/src.pgm" -o "$RGND/roi.j2k" -ROI c=0,U=8 -r 10 >/dev/null 2>&1 || rgn_ok=0
		opj_compress -i "$RGND/src.pgm" -o "$RGND/plain.j2k" -r 10 >/dev/null 2>&1 || rgn_ok=0
		if [ "$rgn_ok" = "0" ]; then
			gap "RGN marker: the reference encoder would not build the fixtures"
		else
			opj_decompress -i "$RGND/roi.j2k" -o "$RGND/roi.pgm" >/dev/null 2>&1
			opj_decompress -i "$RGND/plain.j2k" -o "$RGND/plain.pgm" >/dev/null 2>&1
			sz_roi=$(wc -c <"$RGND/roi.j2k" | tr -d ' ')
			sz_plain=$(wc -c <"$RGND/plain.j2k" | tr -d ' ')
			delta=$((sz_roi - sz_plain))
			if cmp -s "$RGND/roi.pgm" "$RGND/plain.pgm" && [ "$delta" = "7" ]; then
				pass "RGN marker: the parser reads it and refuses an undefined ROI style; the reconstruction stays unimplemented because the only encoder here writes the marker without shifting anything — its ROI and non-ROI streams decode identically and differ by exactly the 7-byte segment"
			else
				fail "RGN marker: opj_compress -ROI now changes the samples (size delta $delta); an oracle for the max-shift reconstruction exists and the reconstruction should be implemented against it"
			fi
		fi
		if named_tests TestRGNMarkerIsParsed; then
			pass "RGN marker: a well-formed segment is accepted, an undefined ROI style and an out-of-range component are refused by name"
		else
			fail "RGN marker: the parser test fails"
		fi
	fi

	# ---- SOP and EPH error resilience markers -----------------------------
	#
	# EnableSOP and EnableEPH set their bits in the COD's Scod field and wrote
	# no markers at all until v1.5.9, so the codestream declared a structure it
	# did not have. OpenJPEG refused an EnableEPH file outright — it expects
	# EPH after each packet header when Scod says so — while this library
	# round-tripped the same file perfectly, because our decoder skips the
	# marker only when present and never minded that it never was.
	#
	# The check is the reference decoding all four combinations to exactly the
	# fixture, plus the reference's own SOP/EPH stream decoding here.
	if ! command -v opj_compress >/dev/null 2>&1; then
		skip "error resilience markers: opj_compress is not installed"
	else
		SOPD="$WORK/sop"
		mkdir -p "$SOPD"
		if ! go run ./scripts/sopgen "$SOPD" >"$WORK/sop.tsv" 2>"$WORK/sop.err"; then
			fail "error resilience markers: generator failed: $(head -1 "$WORK/sop.err")"
		else
			sop_fail=0
			sop_n=0
			while IFS=$'\t' read -r name nsop neph path; do
				if [ "$nsop" = "ENCODE_FAIL" ]; then
					fail "error resilience $name: encoder failed"
					sop_fail=1
					continue
				fi
				out="$SOPD/$name.out.pgm"
				if ! opj_decompress -i "$path" -o "$out" >/dev/null 2>&1; then
					fail "error resilience $name: the reference refused a file declaring SOP=$nsop EPH=$neph"
					sop_fail=1
					continue
				fi
				if d=$(python3 scripts/jp2cmp.py "$out" 1 8); then
					sop_n=$((sop_n + 1))
				else
					fail "error resilience $name: $d"
					sop_fail=1
				fi
			done <"$WORK/sop.tsv"
			if [ "$sop_fail" = "0" ] && [ "$sop_n" -gt 0 ]; then
				pass "error resilience markers: $sop_n combinations of SOP and EPH decode through the reference to exactly the fixture, markers present as the coding style declares"
			fi
		fi

		# And the other direction: the reference's own SOP/EPH stream read here.
		if python3 scripts/mkpgm.py "$SOPD/src.pgm" 48 32 3 >/dev/null 2>&1 &&
			opj_compress -i "$SOPD/src.pgm" -o "$SOPD/ref.j2k" -SOP -EPH >/dev/null 2>&1 &&
			opj_decompress -i "$SOPD/ref.j2k" -o "$SOPD/ref.pgm" >/dev/null 2>&1; then
			d=$(go run ./scripts/decodecmp "$SOPD/ref.j2k" "$SOPD/ref.pgm" 2>&1 | head -1)
			if [ "$d" = "0" ]; then
				pass "error resilience markers: a codestream the reference wrote with SOP and EPH decodes here sample for sample"
			else
				fail "error resilience markers: $d samples differ reading the reference's SOP/EPH stream"
			fi
		else
			gap "error resilience markers: could not build the reference's SOP/EPH fixture"
		fi

		# Resynchronisation, which is the third of the item's conditions and
		# the one that needed a positive check rather than a fallback: a
		# damaged packet header parses into a different-but-readable header
		# instead of failing, so waiting for an error recovers nothing. The Go
		# test asserts the recovery count, not merely that the decode survived.
		if named_tests TestSOPResynchronisesAfterCorruption TestErrorResilienceMarkersAreWritten \
			TestDamageInAFileWithSOPIsRefusedOrLeftOut; then
			pass "error resilience markers: a decode that loses its place is refused by default, a tolerant one goes on at the next SOP marker without the damaged packet and what depends on it, and an undamaged stream resynchronises zero times"
		else
			fail "error resilience markers: the resynchronisation test fails"
		fi

		# What tells a lost place from a packet that has no SOP. A.8.1 lets
		# each packet have a segment or not and numbers every packet either
		# way, so a packet without one says nothing; a segment with the number
		# of another packet than the walk expects does. The decoder used to
		# take the first for the second: OpenJPEG's own file with a segment in
		# front of every other packet came back with 1,914 of 1,920 samples
		# wrong and no error. The first test reads that file and three more,
		# every third, the first of each tile-part, and none, at every entry
		# point; the second takes two packets out of a tile and requires the
		# decode of the same tile with the two empty, and one
		# resynchronization. The inventory makes the four files from
		# OpenJPEG's on the spot and has OpenJPEG decode them.
		if named_tests TestSOPInFrontOfSomePacketsIsRead TestSOPInFrontOfSomePacketsOfAnHTFileIsRead TestSOPNumberShowsLostPackets; then
			pass "SOP on some packets: a packet with no segment is read where the walk stands, and a segment with another packet's number is where the walk goes on"
		else
			fail "SOP on some packets: $(printf '%s\n' "$out" | grep -E '_test\.go' | head -1 | cut -c1-120)"
		fi
	fi

	# ---- the JP2 container, read by another implementation ----------------
	#
	# The codestreams this library writes have been checked against two oracles
	# across the whole capability matrix. The JP2 boxes around them had never
	# been read by anything else: a codestream is the payload of a JP2, not the
	# container, and every box was validated only by the parser in this same
	# repository — a wrapper both halves of one library agree on, which is the
	# shape of defect an external oracle exists to catch.
	#
	# The comparison recomputes the expected samples from the ramp rather than
	# reading a reference file the generator wrote, so a generator that built
	# its fixture and its image from one wrong expression cannot agree with
	# itself. A one-resolution RGB case is included because its codestream is
	# trivial, so anything the reference objects to there is the container.
	if ! command -v opj_decompress >/dev/null 2>&1; then
		skip "JP2 container: opj_decompress is not installed"
	else
		J2D="$WORK/jp2"
		mkdir -p "$J2D"
		if ! go run ./scripts/jp2gen "$J2D" >"$WORK/jp2.tsv" 2>"$WORK/jp2.err"; then
			fail "JP2 container: generator failed: $(head -1 "$WORK/jp2.err")"
		else
			jp2_fail=0
			jp2_n=0
			while IFS=$'\t' read -r name comps depth path; do
				if [ "$comps" = "ENCODE_FAIL" ]; then
					fail "JP2 container $name: encoder failed"
					jp2_fail=1
					continue
				fi
				ext=pgm
				[ "$comps" = "3" ] && ext=ppm
				out="$J2D/$name.out.$ext"
				if ! opj_decompress -i "$path" -o "$out" >/dev/null 2>&1; then
					fail "JP2 container $name: the reference refused the file this library wrote"
					jp2_fail=1
					continue
				fi
				if d=$(python3 scripts/jp2cmp.py "$out" "$comps" "$depth"); then
					jp2_n=$((jp2_n + 1))
				else
					fail "JP2 container $name: $d"
					jp2_fail=1
				fi
			done <"$WORK/jp2.tsv"
			if [ "$jp2_fail" = "0" ] && [ "$jp2_n" -gt 0 ]; then
				pass "JP2 container: $jp2_n files this library wrapped decode through the reference to exactly the fixture — greyscale 8 and 16 bit and sRGB, including a one-resolution case whose codestream is trivial"
			fi
		fi
	fi

	# ---- the colorspace a JP2 file names -----------------------------------
	#
	# Options.ColorSpace chooses the EnumCS of the color specification box.
	# ISO/IEC 15444-1 I.5.3.3 gives a JP2 file three: 16 for sRGB, 17 for
	# grayscale and 18 for sYCC. ColorSpaceSYCC wrote 1, which is YCbCr(1) of
	# ISO/IEC 15444-2 and nothing a JP2 file can name (defect 46). This library
	# read 1 back as sYCC, so its round trip passed. OpenJPEG read the file as
	# of unknown colorspace and returned Y, Cb and Cr as they were stored,
	# where it converts an sYCC file to RGB.
	#
	# opj_dump prints nothing about a file's colorspace, and the library's
	# answer (opj_image_t.color_space) reaches no tool's output. What shows
	# which colorspace OpenJPEG took a file to be in is what opj_decompress
	# does with the samples: it converts sYCC, e-sYCC and CMYK to RGB
	# (opj_decompress.c, color.c) and returns everything else as stored. So a
	# file this library labels is held to a file OpenJPEG coded from the same
	# planes and labeled itself: opj_decompress has to return the same samples
	# from both, and they have to differ from the stored ones, or two files it
	# did not understand would agree as well.
	#
	# opj_compress labels a file sYCC when it is given raw planes and no
	# component transform, so the sYCC reference is entirely OpenJPEG's. It
	# writes e-sYCC and CMYK only from TIFF input, which not every build
	# reads, so those two references are the sYCC one with the four bytes of
	# EnumCS replaced: 24 and 12, the numbers jp2.c reads as OPJ_CLRSPC_EYCC
	# and OPJ_CLRSPC_CMYK.
	#
	# Controls: OpenJPEG returns each plane of its own file when asked for one
	# component at a time, which converts nothing, and so do the files this
	# library wrote. Without the first, nothing is concluded.
	#
	# The CMYK file is coded from an image.CMYK, so its row holds the four inks
	# as stored as well as the label.
	#
	# The other constants write numbers OpenJPEG does not know. YCCK is not
	# among them: Decode refuses it, and so Encode does. That is a
	# statement about the file and not a failure of either: the last write
	# row holds what OpenJPEG does with each, so a change to any shows.
	# ColorSpaceCIELab is left out of it: OpenJPEG converts 14 only where it
	# was built with lcms2 (opj_decompress.c), which the pinned build links
	# on a machine that has its headers and not on one that has not
	# (scripts/build-oracles.sh). Homebrew's converts it.
	CLR="$WORK/colr"
	CLRN=$((32 * 24))
	mkdir -p "$CLR"

	# colr_enum FILE: the EnumCS of the first colr box in a JP2 file's header,
	# or "none" if the box is missing or its method is not the enumerated one.
	colr_enum() {
		python3 - "$1" <<'CLREOF'
import struct, sys
d = open(sys.argv[1], 'rb').read()

def boxes(b):
    p = 0
    while p + 8 <= len(b):
        n, kind = struct.unpack('>I4s', b[p:p + 8])
        if n == 0:
            n = len(b) - p
        if n < 8:
            return
        yield kind, b[p + 8:p + n]
        p += n

for kind, body in boxes(d):
    if kind == b'jp2h':
        for sub, inner in boxes(body):
            if sub == b'colr':
                print(struct.unpack('>I', inner[3:7])[0] if inner[0] == 1 and len(inner) >= 7 else 'none')
                sys.exit(0)
print('none')
CLREOF
	}

	# colr_relabel IN OUT N: IN with the EnumCS of its colr box set to N and
	# nothing else changed. The box is found by its length, type and
	# enumerated method, which occur together once in a file this small.
	colr_relabel() {
		python3 - "$1" "$2" "$3" <<'CLREOF'
import struct, sys
d = open(sys.argv[1], 'rb').read()
head = struct.pack('>I4s', 15, b'colr') + b'\x01'
if d.count(head) != 1:
    sys.exit(1)
p = d.index(head) + len(head) + 2
open(sys.argv[2], 'wb').write(d[:p] + struct.pack('>I', int(sys.argv[3])) + d[p + 4:])
CLREOF
	}

	# colr_decode FILE STEM [opj_decompress options]: decode to PGX and leave
	# the samples of every plane OpenJPEG wrote, in order, in STEM.all. It
	# fails if OpenJPEG refuses the file or warns about it.
	colr_decode() {
		local f=$1 stem=$2 k=0 log
		shift 2
		log=$(opj_decompress -i "$f" -o "$stem.pgx" "$@" 2>&1) || return 1
		if grep -qE 'WARNING|ERROR' <<<"$log"; then
			return 1
		fi
		: >"$stem.all"
		while [ -f "${stem}_$k.pgx" ]; do
			tail -c "$CLRN" "${stem}_$k.pgx" >>"$stem.all"
			k=$((k + 1))
		done
		[ "$k" -gt 0 ]
	}

	# colr_stored FILE STEM COMPONENTS: the planes a file stores, in
	# STEM.stored: each component decoded alone, which opj_decompress does
	# not convert whatever the colorspace.
	colr_stored() {
		local c
		: >"$2.stored"
		for c in $(seq 0 $(($3 - 1))); do
			colr_decode "$1" "$2.c$c" -c "$c" || return 1
			cat "$2.c$c.all" >>"$2.stored"
		done
	}

	if ! have opj_compress || ! have opj_decompress; then
		gap "JP2 colorspace: OpenJPEG is not installed"
	elif ! go run ./scripts/colrgen "$CLR" >"$CLR/files.tsv" 2>"$CLR/err"; then
		fail "JP2 colorspace: the generator failed: $(head -1 "$CLR/err")"
	elif ! opj_compress -i "$CLR/planes3.raw" -o "$CLR/ref3.jp2" -F 32,24,3,8,u -n 3 -mct 0 >/dev/null 2>&1 ||
		! opj_compress -i "$CLR/planes4.raw" -o "$CLR/ref4.jp2" -F 32,24,4,8,u -n 3 -mct 0 >/dev/null 2>&1 ||
		[ "$(colr_enum "$CLR/ref3.jp2")" != 18 ] || [ "$(colr_enum "$CLR/ref4.jp2")" != 18 ] ||
		! colr_stored "$CLR/ref3.jp2" "$CLR/ref3" 3 || ! cmp -s "$CLR/ref3.stored" "$CLR/planes3.raw" ||
		! colr_stored "$CLR/ref4.jp2" "$CLR/ref4" 4 || ! cmp -s "$CLR/ref4.stored" "$CLR/planes4.raw"; then
		gap "JP2 colorspace: OpenJPEG does not write raw planes as an sYCC file and return them a component at a time, so nothing is concluded"
	else
		# Writing, where OpenJPEG knows the colorspace:
		# constant | components | EnumCS | where the number is from | reference
		while IFS='|' read -r name comps want source ref; do
			ours="$CLR/${name}_$comps.jp2"
			if [ "$want" != 18 ] && ! colr_relabel "$CLR/ref$comps.jp2" "$CLR/$ref.jp2" "$want"; then
				gap "JP2 colorspace $name: OpenJPEG's file could not be relabeled $want"
			elif ! colr_decode "$CLR/$ref.jp2" "$CLR/$ref.whole" ||
				cmp -s "$CLR/$ref.whole.all" "$CLR/planes$comps.raw"; then
				gap "JP2 colorspace $name: OpenJPEG does not convert its own file with EnumCS $want, so nothing shows what it takes this library's for"
			elif ! colr_relabel "$ours" "$CLR/ours_$name.srgb.jp2" 16 ||
				! colr_decode "$CLR/ours_$name.srgb.jp2" "$CLR/ours_$name.srgb" ||
				! cmp -s "$CLR/ours_$name.srgb.all" "$CLR/planes$comps.raw"; then
				# This library codes with the component transform, so its
				# components cannot be had one at a time. The same file with
				# its EnumCS set to 16 is one OpenJPEG has nothing to convert
				# in, and it has to return the planes.
				fail "write JP2 colorspace $name: the file does not hold the planes it was coded from: OpenJPEG does not return them when the file is relabeled sRGB"
			elif ! colr_decode "$ours" "$CLR/ours_$name.whole"; then
				fail "write JP2 colorspace $name: OpenJPEG refuses the file or warns about it"
			elif ! cmp -s "$CLR/ours_$name.whole.all" "$CLR/$ref.whole.all"; then
				fail "write JP2 colorspace $name: the colr box holds EnumCS $(colr_enum "$ours"), and OpenJPEG does not convert the file as it converts its own with EnumCS $want: $(cmp -l "$CLR/ours_$name.whole.all" "$CLR/$ref.whole.all" 2>/dev/null | wc -l | tr -d ' ') of $(wc -c <"$CLR/$ref.whole.all" | tr -d ' ') samples differ"
			elif [ "$(colr_enum "$ours")" != "$want" ]; then
				fail "write JP2 colorspace $name: the colr box holds EnumCS $(colr_enum "$ours"), and $source is $want"
			else
				pass "write JP2 colorspace $name: EnumCS $want, and OpenJPEG converts the file to RGB exactly as it converts its own"
			fi
		done <<'CLREOF'
ColorSpaceSYCC|3|18|sYCC in ISO/IEC 15444-1 I.5.3.3|ref3
ColorSpaceEYCC|3|24|what OpenJPEG reads as e-sYCC|ref3_24
ColorSpaceCMYK|4|12|what OpenJPEG reads as CMYK|ref4_12
CLREOF

		# Writing, where there is nothing for OpenJPEG to convert: the number
		# in the box, and the stored samples back. For sRGB and grayscale the
		# number is the standard's. For the rest it is recorded as it is.
		plain="" bad=""
		while IFS='|' read -r name want comps planes; do
			ours="$CLR/${name}_${comps:-3}.jp2"
			got=$(colr_enum "$ours")
			if [ "$got" != "$want" ]; then
				bad="$bad $name holds EnumCS $got, expected $want;"
			elif ! colr_decode "$ours" "$CLR/ours_$name.whole"; then
				bad="$bad $name: OpenJPEG refuses the file or warns about it;"
			elif ! cmp -s "$CLR/ours_$name.whole.all" "$CLR/${planes:-planes3}.raw"; then
				bad="$bad $name: OpenJPEG does not return the stored samples;"
			else
				plain="${plain:+$plain, }${name#ColorSpace} $want"
			fi
		done <<'CLREOF'
ColorSpaceSRGB|16
ColorSpaceGray|17|1|planes1
ColorSpaceUnspecified|16
ColorSpaceUnknown|16
ColorSpaceBilevel|15|1|planes1_1
ColorSpaceYCbCr2|3
ColorSpaceYCbCr3|4
ColorSpaceCMY|11
ColorSpaceYPbPr60|22
ColorSpaceYPbPr50|23
CLREOF
		if [ -n "$bad" ]; then
			fail "write JP2 colorspace, nothing to convert:$bad"
		else
			pass "write JP2 colorspace: sRGB is EnumCS 16 and grayscale 17 (I.5.3.3), and OpenJPEG returns the stored samples of those and of every number it does not know ($plain)"
		fi

		# e-sRGB the same way, at 16 bits: PIMA 7667 defines it at 10, 12
		# and 16 bits only, Encode refuses another depth, and so colrgen
		# writes it once, from four 16-bit planes. opj_decompress writes each
		# to PGX as big-endian 16-bit samples, as planes4_16.raw holds them.
		ours="$CLR/ColorSpaceESRGB_16.jp2"
		got=$(colr_enum "$ours")
		if [ "$got" != 20 ]; then
			fail "write JP2 colorspace ColorSpaceESRGB: the file holds EnumCS $got, expected 20"
		elif ! esrgb_log=$(opj_decompress -i "$ours" -o "$CLR/ours_esrgb16.pgx" 2>&1) || grep -qE 'WARNING|ERROR' <<<"$esrgb_log"; then
			fail "write JP2 colorspace ColorSpaceESRGB: OpenJPEG refuses the 16-bit file or warns about it"
		else
			: >"$CLR/ours_esrgb16.all"
			for k in 0 1 2 3; do
				tail -c $((2 * CLRN)) "$CLR/ours_esrgb16_$k.pgx" >>"$CLR/ours_esrgb16.all" 2>/dev/null
			done
			if ! cmp -s "$CLR/ours_esrgb16.all" "$CLR/planes4_16.raw"; then
				fail "write JP2 colorspace ColorSpaceESRGB: OpenJPEG does not return the stored 16-bit samples"
			else
				pass "write JP2 colorspace: e-sRGB is EnumCS 20, written at 16 bits, a depth PIMA 7667 defines, and OpenJPEG returns its stored samples"
			fi
		fi

		# Reading: what DecodeMetadata reports for OpenJPEG's files.
		rd="" seen=""
		if ! opj_compress -i "$CLR/planes3.raw" -o "$CLR/ref_srgb.jp2" -F 32,24,3,8,u -n 3 >/dev/null 2>&1 ||
			[ "$(colr_enum "$CLR/ref_srgb.jp2")" != 16 ] ||
			! head -c "$CLRN" "$CLR/planes3.raw" >"$CLR/plane1.raw" ||
			! opj_compress -i "$CLR/plane1.raw" -o "$CLR/ref_gray.jp2" -F 32,24,1,8,u -n 3 >/dev/null 2>&1 ||
			[ "$(colr_enum "$CLR/ref_gray.jp2")" != 17 ]; then
			gap "read JP2 colorspace: OpenJPEG does not write an sRGB file with EnumCS 16 and a grayscale one with 17"
		else
			while IFS='|' read -r file want; do
				if [ ! -f "$CLR/$file.jp2" ]; then
					rd="$rd $file was not made;"
					continue
				fi
				got=$(go run ./scripts/colrgen -read "$CLR/$file.jp2" 2>&1 | head -1)
				if [ "$got" != "$want" ]; then
					rd="$rd EnumCS $(colr_enum "$CLR/$file.jp2") is reported as ${got:-nothing}, expected $want;"
				else
					seen="${seen:+$seen, }$(colr_enum "$CLR/$file.jp2") as ${want#ColorSpace}"
				fi
			done <<'CLREOF'
ref_srgb|ColorSpaceSRGB
ref_gray|ColorSpaceGray
ref3|ColorSpaceSYCC
ref3_24|ColorSpaceEYCC
ref4_12|ColorSpaceCMYK
CLREOF
			if [ -n "$rd" ]; then
				fail "read JP2 colorspace:$rd"
			else
				pass "read JP2 colorspace: DecodeMetadata reports OpenJPEG's files by the colorspace they name ($seen); 24 and 12 are its sYCC file relabeled"
			fi
		fi
	fi

	# ---- a non-zero image offset, written by the reference ----------------
	#
	# XOsiz and YOsiz shift the image origin on the reference grid, and every
	# tile and code-block rectangle is computed relative to them. A decoder
	# that ignores the offset produces a plausible image of the right size
	# holding the wrong samples, which no round trip through this library can
	# see: our encoder does not write a non-zero offset, so the codestream has
	# to come from somewhere else. opj_compress -d writes one.
	#
	# This axis was added when the matrix was widened. It found nothing, which
	# is recorded rather than quietly dropped: an axis that passes is evidence,
	# and one that is removed after passing is evidence thrown away.
	if ! command -v opj_compress >/dev/null 2>&1; then
		skip "image offset: opj_compress is not installed"
	else
		OFFD="$WORK/imgoffset"
		mkdir -p "$OFFD"
		if ! python3 scripts/mkpgm.py "$OFFD/src.pgm" 48 32 7 >/dev/null 2>&1; then
			gap "image offset: could not build the source raster"
		elif ! opj_compress -i "$OFFD/src.pgm" -o "$OFFD/off.j2k" -d 7,5 >/dev/null 2>&1; then
			fail "image offset: the reference encoder would not write a non-zero XOsiz/YOsiz"
		elif ! opj_decompress -i "$OFFD/off.j2k" -o "$OFFD/off.ref.pgm" >/dev/null 2>&1; then
			fail "image offset: the reference cannot decode its own offset codestream"
		else
			d=$(go run ./scripts/decodecmp "$OFFD/off.j2k" "$OFFD/off.ref.pgm" 2>&1 | head -1)
			if [ "$d" = "0" ]; then
				pass "image offset: a codestream the reference wrote with XOsiz=7 YOsiz=5 decodes here sample for sample"
			else
				fail "image offset: $d samples differ from the reference's own decode of its offset codestream"
			fi
		fi
	fi

	# ---- signed 16-bit samples -------------------------------------------
	#
	# image.Image is unsigned, so before EncodeInt16 a signed source -- CT in
	# Hounsfield units is the common one -- had to be offset into an unsigned
	# range and the codestream described something other than the data. These
	# codestreams declare Ssiz 0x8F and carry the samples as they are, and both
	# references are asked for them back as signed raw samples. The fixtures
	# include the DICOM HTJ2K Lossless RPCL parameters at a real CT frame size,
	# and the two ends of the int16 range, which no CT slice reaches.
	#
	# Controls first: each reference must round-trip a signed raw raster
	# through its own codec, or a mismatch would measure its raw I/O, not us.
	I16="$WORK/int16"
	mkdir -p "$I16"
	# raw_same <decoded.raw> <reference.raw> <depth>: the two rasters hold the
	# same signed samples. A byte comparison is not enough below 16 bits,
	# because OpenJPEG writes a narrower signed sample zero-extended (-1 at 12
	# bits comes out as 0x0FFF) and the references here are sign-extended, so
	# each sample is sign-extended from its own top bit before comparing.
	raw_same() {
		python3 - "$1" "$2" "$3" <<'PYEOF'
import struct, sys
a = open(sys.argv[1], 'rb').read(); b = open(sys.argv[2], 'rb').read(); d = int(sys.argv[3])
if len(a) != len(b) or len(a) % 2:
    sys.exit(1)
n = len(a) // 2; m = (1 << d) - 1
ext = lambda v: (v & m) - (1 << d) if (v & m) >> (d - 1) else (v & m)
A = struct.unpack('<%dH' % n, a); B = struct.unpack('<%dH' % n, b)
sys.exit(0 if all(ext(x) == ext(y) for x, y in zip(A, B)) else 1)
PYEOF
	}
	if ! go run ./scripts/int16gen "$I16" >"$I16/cases.tsv" 2>"$I16/err"; then
		fail "signed 16-bit: generator failed: $(head -1 "$I16/err")"
	else
		IFS=$'\t' read -r _ _ cw ch _ cref _ <"$I16/cases.tsv"
		ojph_ok=0
		if ojph_compress -i "$cref" -o "$I16/ctl.j2c" -dims "{$cw,$ch}" -num_comps 1 \
			-signed true -bit_depth 16 -downsamp "{1,1}" -reversible true >/dev/null 2>&1 &&
			ojph_expand -i "$I16/ctl.j2c" -o "$I16/ctl.raw" >/dev/null 2>&1 &&
			cmp -s "$I16/ctl.raw" "$cref"; then
			ojph_ok=1
		else
			gap "signed 16-bit: OpenJPH does not round-trip a signed raw raster, measurement would be meaningless"
		fi
		opj_ok=0
		if ! have opj_decompress; then
			gap "signed 16-bit: OpenJPEG is not installed"
		elif cp "$cref" "$I16/ctl.rawl" &&
			opj_compress -i "$I16/ctl.rawl" -F "$cw,$ch,1,16,s" -o "$I16/ctl.j2k" >/dev/null 2>&1 &&
			opj_decompress -i "$I16/ctl.j2k" -o "$I16/ctl.out.rawl" >/dev/null 2>&1 &&
			cmp -s "$I16/ctl.out.rawl" "$cref"; then
			opj_ok=1
		else
			gap "signed 16-bit: OpenJPEG does not round-trip a signed raw raster, measurement would be meaningless"
		fi
		while IFS=$'\t' read -r name coder w h stream ref depth; do
			if [ "$coder" = ht ] && [ "$ojph_ok" = 1 ]; then
				if ! err=$(ojph_expand -i "$stream" -o "$I16/$name.ojph.raw" 2>&1); then
					fail "signed $depth-bit $name: OpenJPH refused our codestream: $(echo "$err" | grep -oE 'ojph error.*' | head -1 | cut -c1-70)"
				elif raw_same "$I16/$name.ojph.raw" "$ref" "$depth"; then
					pass "signed $depth-bit $name (${w}x${h}): OpenJPH decodes it exactly"
				else
					fail "signed $depth-bit $name: OpenJPH decodes different samples"
				fi
			fi
			if [ "$opj_ok" = 1 ]; then
				# The header has to say signed too: a reader that took Ssiz for
				# unsigned would apply the DC shift and get every sample wrong
				# by 32768, which the sample comparison would catch, but the
				# dump says why.
				if have opj_dump && ! opj_dump -i "$stream" 2>/dev/null | has 'sgnd=1'; then
					fail "signed $depth-bit $name: OpenJPEG does not read the component as signed"
				elif have opj_dump && ! opj_dump -i "$stream" 2>/dev/null | has "prec=$depth\$"; then
					fail "signed $depth-bit $name: OpenJPEG does not read the component as $depth-bit"
				elif ! opj_decompress -i "$stream" -o "$I16/$name.opj.rawl" >/dev/null 2>&1; then
					fail "signed $depth-bit $name: OpenJPEG refused our codestream"
				elif raw_same "$I16/$name.opj.rawl" "$ref" "$depth"; then
					pass "signed $depth-bit $name (${w}x${h}, $coder): OpenJPEG decodes it exactly and reads it as signed $depth-bit"
				else
					fail "signed $depth-bit $name: OpenJPEG decodes different samples"
				fi
			fi
		done <"$I16/cases.tsv"

		# READ side. Everything above is this library writing. The other
		# direction had no check at all: DecodeInt16 had only ever been shown
		# its own encoder's output, so a sign or level-shift convention the two
		# shared, and nobody else did, would have passed everything. Each
		# reference encodes a signed raster, decodes its own file back to it
		# (the control), and then DecodeInt16 has to return the same samples
		# and report the depth the file declares. At 16 bits the rasters are
		# the first case's; at 12 and 13 they are the narrower cases' own.
		while IFS=$'\t' read -r name coder w h stream ref depth; do
			case "$name" in ct_dicom_rpcl | ct_12bit_ht | ct_13bit_part1 | ends_12bit_part1) ;; *) continue ;; esac
			if have ojph_compress; then
				f="$I16/read_$name.j2c"
				if ! ojph_compress -i "$ref" -o "$f" -dims "{$w,$h}" -num_comps 1 -signed true \
					-bit_depth "$depth" -downsamp "{1,1}" -reversible true >/dev/null 2>&1 ||
					! ojph_expand -i "$f" -o "$f.ctl.raw" >/dev/null 2>&1 ||
					! raw_same "$f.ctl.raw" "$ref" "$depth"; then
					gap "read signed $depth-bit $name: OpenJPH does not round-trip the raster, measurement would be meaningless"
				elif ! out=$(go run ./scripts/int16dec "$f" "$f.ours.raw" 2>&1); then
					fail "read signed $depth-bit $name from OpenJPH: $(echo "$out" | head -1 | cut -c1-80)"
				elif ! cmp -s "$f.ours.raw" "$ref"; then
					fail "read signed $depth-bit $name from OpenJPH: DecodeInt16 returns different samples"
				elif [ "${out##*depth=}" != "$depth" ]; then
					fail "read signed $depth-bit $name from OpenJPH: DecodeInt16 reports depth ${out##*depth=}"
				else
					pass "read signed $depth-bit $name (${w}x${h}): DecodeInt16 reads OpenJPH's codestream exactly"
				fi
			fi
			if have opj_compress; then
				f="$I16/read_$name.j2k"
				cp "$ref" "$I16/read_$name.rawl"
				if ! opj_compress -i "$I16/read_$name.rawl" -F "$w,$h,1,$depth,s" -o "$f" >/dev/null 2>&1 ||
					! opj_decompress -i "$f" -o "$f.ctl.rawl" >/dev/null 2>&1 ||
					! raw_same "$f.ctl.rawl" "$ref" "$depth"; then
					gap "read signed $depth-bit $name: OpenJPEG does not round-trip the raster, measurement would be meaningless"
				elif ! out=$(go run ./scripts/int16dec "$f" "$f.ours.raw" 2>&1); then
					fail "read signed $depth-bit $name from OpenJPEG: $(echo "$out" | head -1 | cut -c1-80)"
				elif ! cmp -s "$f.ours.raw" "$ref"; then
					fail "read signed $depth-bit $name from OpenJPEG: DecodeInt16 returns different samples"
				elif [ "${out##*depth=}" != "$depth" ]; then
					fail "read signed $depth-bit $name from OpenJPEG: DecodeInt16 reports depth ${out##*depth=}"
				else
					pass "read signed $depth-bit $name (${w}x${h}): DecodeInt16 reads OpenJPEG's codestream exactly"
				fi
			fi
		done <"$I16/cases.tsv"
	fi

	if ! go run ./scripts/matrixgen "$MX" >"$WORK/matrix.tsv" 2>"$WORK/matrix.err"; then
		fail "capability matrix: generator failed"
		head -5 "$WORK/matrix.err"
	else
		while IFS=$'\t' read -r name kind comps depth stream ref; do
			if [ "$comps" = "ENCODE_FAIL" ]; then
				fail "matrix $name: encoder failed"
				continue
			fi
			out="$MX/$name.out.$kind"

			# A binary32 component cannot be compared through PGM or PPM.
			# ojph_expand writes an all-zero raster with maxval 0 for one --
			# for its own codestreams as much as for ours -- so the float rows
			# of this matrix used to assert nothing whatever. PFM is the only
			# raster either oracle carries binary32 on, and the control below
			# is what distinguishes "the oracle cannot carry this content" from
			# "our codestream is wrong".
			if [ "$kind" = pfm ]; then
				ctl="$MX/$name.ctl"
				if ! ojph_compress -i "$ref" -o "$ctl.j2c" \
					-num_decomps 2 -reversible true >/dev/null 2>&1 ||
					! ojph_expand -i "$ctl.j2c" -o "$ctl.pfm" >/dev/null 2>&1 ||
					! go run ./scripts/floatpfm cmp "$ref" "$ctl.pfm" >/dev/null 2>&1; then
					gap "matrix $name: oracle does not round-trip this float raster, measurement would be meaningless"
					continue
				fi
				if ! err=$(ojph_expand -i "$stream" -o "$out" 2>&1); then
					fail "matrix $name: reference refused our codestream: $(echo "$err" | grep -oE 'ojph error.*' | head -1 | cut -c1-70)"
					continue
				fi
				if d=$(go run ./scripts/floatpfm cmp "$out" "$ref"); then
					pass "matrix $name: the reference decodes it exactly"
				else
					fail "matrix $name: $d"
				fi
				continue
			fi

			if ! err=$(ojph_expand -i "$stream" -o "$out" 2>&1); then
				fail "matrix $name: reference refused our codestream: $(echo "$err" | grep -oE 'ojph error.*' | head -1 | cut -c1-70)"
				continue
			fi
			# Compare header and raster separately: a wrong maxval means the
			# precision we signalled is nonsensical even when the samples decode.
			if d=$(python3 - "$out" "$ref" <<'PYEOF'
import sys
def rd(p):
    d=open(p,'rb').read(); i=0; t=[]
    while len(t)<4:
        while d[i] in b' \n\t\r': i+=1
        s=i
        while d[i] not in b' \n\t\r': i+=1
        t.append(d[s:i])
    return t, d[i+1:]
ta,a = rd(sys.argv[1]); tb,b = rd(sys.argv[2])
if ta[3] != tb[3]:
    print(f"maxval {ta[3].decode()} where the reference raster says {tb[3].decode()}"); sys.exit(1)
if len(a) != len(b):
    print(f"raster {len(a)} bytes vs {len(b)}"); sys.exit(1)
n = sum(1 for x,y in zip(a,b) if x!=y)
print("exact" if n==0 else f"{n}/{len(b)} samples differ")
sys.exit(0 if n==0 else 1)
PYEOF
			); then
				pass "matrix $name: the reference decodes it exactly"
			else
				fail "matrix $name: $d"
			fi
		done <"$WORK/matrix.tsv"
	fi
fi

echo
echo "=== capability inventory ==="
# Every capability the standard defines, every option OpenJPEG and OpenJPH
# offer, and everything this package exports, with a measured grade for
# reading and for writing: capabilities/ holds the records and CAPABILITIES.md
# is generated from them. The feature list this project kept before was
# written from its own menu, so nothing outside the menu could say what was
# missing; the conformance suite then found that 18 of 23 files carried
# features that had never been on any list.
#
# scripts/capabilities.py measures every record that names a probe and fails
# if a grade differs from the recorded one in either direction: a fix has to
# update its record, and a regression cannot hide. It also fails if an
# installed tool prints an option no record covers, so a new release of
# either tool shows up here instead of passing unnoticed. What it cannot
# measure, because a tool or the conformance data is missing, is a gap.
CAPOUT=$(STRICT=0 J2K_CONFORMANCE_DIR="${J2K_CONFORMANCE_DIR:-$REPO/reference/openjpeg-data}" \
	python3 scripts/capabilities.py 2>&1)
caprc=$?
capgaps=$(echo "$CAPOUT" | grep -c '^gap: ')
if [ "$capgaps" -gt 0 ]; then
	# Every one, whole: a red run has to be diagnosable from its log. They
	# are one gap to the count, so that a missing oracle is not fifty.
	gap "capability inventory: $capgaps grade(s) could not be measured, or were measured with an oracle that is not the pinned one:"
	echo "$CAPOUT" | grep '^gap: ' | sed 's/^gap: /         /'
fi
if [ "$caprc" -eq 0 ]; then
	pass "$(echo "$CAPOUT" | tail -1)"
else
	fail "capability inventory: a measured grade differs from its record, or the inventory no longer covers what the tools and the API offer"
	echo "$CAPOUT" | grep -E '^(MISMATCH|FAIL): ' | sed 's/^/         /'
fi
if out=$(python3 scripts/capabilities.py --check 2>&1); then
	pass "$(echo "$out" | tail -1)"
else
	fail "capability inventory: CAPABILITIES.md or the records behind it do not hold together"
	echo "$out" | grep '^FAIL: ' | head -20
fi

echo
echo "=== ISO/IEC 15444-4 conformance ==="
# The standard's own codestreams, with its own reference images and limits.
# Everything above compares this library with two encoders run at the settings
# this script thought to ask for. These files were written by neither, and
# carry what an encoder rarely chooses: code-block styles, progression order
# changes, packed packet headers, per-component coding styles, regions of
# interest, signed and odd-depth samples. The first time they were run, in
# December 2026, this decoder was inside the limits on 4 of 23 while OpenJPEG
# was inside them on all 23.
#
# The test holds a list of the files that fail and why, checked both ways: a
# file that starts failing fails here, and so does one that starts passing
# without being taken off the list. Fetch the data with
# scripts/fetch-conformance.sh; without it this is a gap, and under STRICT a
# failure.
CONF=${J2K_CONFORMANCE_DIR:-$REPO/reference/openjpeg-data}
if [ -f "$CONF/input/conformance/p0_01.j2k" ]; then
	if out=$(J2K_CONFORMANCE=required J2K_CONFORMANCE_DIR="$CONF" \
		go test -count=1 -run 'TestISOConformanceClass1$' -v . 2>&1); then
		n=$(echo "$out" | grep -o '[0-9]* of [0-9]* class 1 conformance codestreams' | head -1)
		pass "ISO conformance: $n decode within the limits, and the known-failure list is exact"
	else
		fail "ISO conformance: the known-failure list no longer matches what the decoder does"
		echo "$out" | grep -E 'does not conform|now conforms|conformance data' | head -20
		echo "$out" | bash scripts/failing-tests
	fi
else
	gap "ISO conformance: the codestreams are not here; run scripts/fetch-conformance.sh"
fi

echo
echo "=== result ==="
echo "checks run: $CHECKS, failures: $FAILURES, known gaps: $GAPS"
if [ "$FAILURES" -ne 0 ]; then
	echo "VALIDATION FAILED"
	exit 1
fi
echo "VALIDATION PASSED"
