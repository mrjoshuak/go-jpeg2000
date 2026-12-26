#!/usr/bin/env bash
#
# No build of the library holds a fused multiply-add.
#
#   scripts/nofma.sh               compile for every architecture below and look
#   scripts/nofma.sh --self-test   show that a product planted in a copy fails
#
# The Go specification lets a compiler round x*y+z once instead of twice, and
# whether it does depends on the architecture. Results then differ from one
# platform to the next in their last bits, and a lossy file with them: the
# arm64 build used to write other files than amd64's. An explicit conversion,
# float64(x*y) + z, prevents it. The tests hold results to stored hashes
# (platform_hashes_test.go), but a hash sees a fused product only where its
# inputs happen to show it, so this reads the compiler's own assembly instead.
#
# Every architecture for which the Go compiler fuses by itself is compiled:
# arm64, ppc64le, s390x, riscv64 and loong64, and amd64 at GOAMD64=v3 with Go
# 1.25 or later. An older Go does not fuse for amd64 at all, so with one there
# is nothing to find in that build and it is not made. Left out: ppc64, which has ppc64le's rules; amd64 below
# v3, 386, arm, mips and wasm, which the compiler does not fuse for. It is a
# cross-compile without cgo, so any machine can run it, and nothing is run.
#
# It covers every package of the module except the programs under scripts/,
# which are the gate's own tools and compute no result of the library.
#
# The self-test needs Go 1.24 or later, which is what CI's gate runs: Go 1.21
# does not fuse for riscv64 and loong64 either, so it finds nothing there.
#
# Exit status: 0 none, 1 one was found or the assembly could not be read. What
# it writes is left in a directory of its own for the system to clear.

set -uo pipefail

REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$REPO" || exit 1
if ! [[ "${FUSED:-}" =~ ^[0-9]+:[0-9]+$ ]]; then
	exec python3 "$REPO/scripts/fused" --memory 3G --time 15m -- bash "$REPO/scripts/nofma.sh" "$@"
fi

MODULE=github.com/mrjoshuak/go-jpeg2000
BUILDS="arm64 ppc64le s390x riscv64 loong64"
minor=$(go env GOVERSION | sed -E 's/^go1\.([0-9]+).*/\1/')
if ! [ "$minor" -lt 25 ] 2>/dev/null; then
	BUILDS="$BUILDS amd64/v3"
fi
WORK=$(mktemp -d "${TMPDIR:-/tmp}/go-jpeg2000-nofma.XXXXXX")
PACKAGES=$(go list ./... | grep -v "^$MODULE/scripts/")
if [ -z "$PACKAGES" ]; then
	echo "nofma: go list names no package to look at"
	exit 1
fi

# look BUILD FLAGS [go build arguments...]: compile the packages for one
# build with the given compiler flags and print each fused instruction with
# its line. It returns 1 if there is one, and 2 if the build failed or printed
# no assembly for some package, since a listing that is not there holds none.
look() {
	local build=$1 flags=$2 level=v1 asm
	shift 2
	case $build in */*) level=${build#*/} ;; esac
	asm="$WORK/${build%%/*}.s"
	# shellcheck disable=SC2086
	if ! GOOS=linux GOARCH=${build%%/*} GOAMD64=$level CGO_ENABLED=0 \
		go build -gcflags="$MODULE/...=$flags" "$@" $PACKAGES >"$asm" 2>&1; then
		echo "$build: does not build: $(grep -m1 '\.go:' "$asm")"
		return 2
	fi
	# An instruction is printed as: offset, offset, (file:line), mnemonic.
	PACKAGES=$PACKAGES awk -v build="$build" -v repo="$REPO/" '
		$1 == "#" {pkg = $2; next}
		$2 == "STEXT" {seen[pkg] = 1; next}
		$1 ~ /^0x/ && $4 ~ /^(V?FN?M(ADD|SUB)|WFN?M[AS])/ {
			at = $3
			if ((i = index(at, repo)) > 0) at = "(" substr(at, i + length(repo))
			print build ": " $4 " " at " in " pkg
			found = 1
		}
		END {
			n = split(ENVIRON["PACKAGES"], want, "\n")
			for (i = 1; i <= n; i++) if (!(want[i] in seen)) {
				print build ": the compiler printed no assembly for " want[i]
				blind = 1
			}
			exit blind ? 2 : found
		}' "$asm"
}

if [ "${1:-}" = --self-test ]; then
	# One product of the inverse color transform without its conversion, in a
	# copy the compiler is given in place of the file.
	file=internal/mct/mct.go
	sed 's/float64(1\.772\*cb\[i\])/1.772*cb[i]/' "$file" >"$WORK/mct.go"
	if cmp -s "$file" "$WORK/mct.go"; then
		echo "nofma: self-test: $file has no float64(1.772*cb[i]) to take the conversion from"
		exit 1
	fi
	printf '{"Replace": {"%s": "%s"}}\n' "$REPO/$file" "$WORK/mct.go" >"$WORK/overlay.json"
	for build in $BUILDS; do
		out=$(look "$build" -S -overlay "$WORK/overlay.json")
		if [ $? -ne 1 ] || ! printf '%s\n' "$out" | grep "in $MODULE/internal/mct\$" >/dev/null; then
			echo "nofma: self-test: a product planted in a copy was not found for $build: ${out:-nothing}" | head -3
			exit 1
		fi
	done
	look arm64 "" >/dev/null
	if [ $? -ne 2 ]; then
		echo "nofma: self-test: a build that prints no assembly passed"
		exit 1
	fi
	echo "nofma: a product planted in a copy without its conversion fails the check in each of the $(echo "$BUILDS" | wc -w | tr -d ' ') builds, and so does a build that prints no assembly"
	exit 0
fi

bad=0
for build in $BUILDS; do
	look "$build" -S || bad=1
done
if [ "$bad" -ne 0 ]; then
	echo "nofma: convert each product to float64 before it is added: float64(x*y) + z"
	exit 1
fi
echo "nofma: no fused multiply-add in the $(printf '%s\n' "$PACKAGES" | wc -l | tr -d ' ') packages outside scripts/, compiled for ${BUILDS// /, }"
