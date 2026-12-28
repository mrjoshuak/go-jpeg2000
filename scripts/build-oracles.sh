#!/usr/bin/env bash
#
# Build the two reference implementations the gate measures against, at pinned
# releases, and install them under a prefix.
#
#   scripts/build-oracles.sh PREFIX      build both into PREFIX/bin
#   scripts/build-oracles.sh --versions  print the pinned versions and exit
#
# Every result scripts/validate.sh reports is a statement about what OpenJPEG
# or OpenJPH did with a file, so the result is only reproducible if the oracle
# is. A package manager does not give that. On 2026-12-19 the same gate was
# running against three OpenJPEG builds in three places (Homebrew's 2.5.4 on
# macOS, Ubuntu 26.04's 2.5.4 on the amd64 runner, Ubuntu 24.04's 2.5.0 on the
# arm64 runner) and against whatever the head of OpenJPH's repository was that
# day, and nothing recorded which of them a result had been measured with. The
# builds were not interchangeable either: of the two at 2.5.4, only Ubuntu's
# wrote a file with -jpip that anything could read back. CI therefore builds
# both oracles here, from the commits below, and puts PREFIX/bin first on PATH.
#
# Locally the gate runs against whatever is installed (`brew install openjph
# openjpeg` gives these same versions at the time of writing). Use this script
# when a result differs between a machine and CI and the oracle has to be
# ruled out.
#
# The commits are pinned beside the tags, so a tag that is moved upstream is a
# failure here and not a silent change of oracle. Changing a version means
# changing both lines and re-running the gate: grades measured against the old
# oracle are not evidence about the new one.
#
# Both are built static, so the installed tools need no library path. OpenJPEG
# is built with BUILD_JPIP: without it (Homebrew's build) opj_compress -jpip
# writes a box with no type where the codestream box belongs, and no decoder
# reads the file; with it the file carries iptr, cidx and fidx boxes and both
# builds decode it. It links the system's libpng, libtiff and lcms2 when their
# headers are installed, as the packaged builds do (on Debian and Ubuntu:
# libpng-dev libtiff-dev liblcms2-dev zlib1g-dev). Needs git, cmake and a C and
# C++ compiler.
#
# One difference between machines that pinning does not remove: OpenJPEG's
# tools read a signed 8-bit raw or PGX sample through plain char (convert.c),
# which is unsigned on Linux arm64. opj_compress encodes the wrong samples
# there and fails its own round trip, at any release. A check must not hand it
# signed 8-bit input; the gate's signed fixtures are 12 bits and deeper.
#
# One difference between the two tools that a comparison has to allow for:
# opj_decompress writes a comment line in a PNM header ("P5", "#OpenJPEG-2.5.4",
# then the size and the maximum, 29 bytes for a 64x48 image) and ojph_expand
# does not (13 bytes). Two decodes are compared by parsing both headers, never
# from a fixed offset. A comparison of the two files from byte 13 once reported
# 3,048 of 3,072 samples of one image as different, and the decode of a kind
# of HT block was put off on the strength of it (defect 62). The gate's comparers (cmp_raster in
# scripts/validate.sh, scripts/decodecmp, scripts/layercmp) and the tests'
# readers skip comment lines.
#
# PREFIX/oracle-versions records what was built, because OpenJPH's tools do not
# report a version: a script that finds ojph_compress on PATH can read
# ../oracle-versions beside its bin directory to learn which release it is.

set -euo pipefail

OPENJPEG_URL=https://github.com/uclouvain/openjpeg.git
OPENJPEG_VERSION=2.5.4
OPENJPEG_TAG=v2.5.4
OPENJPEG_COMMIT=6c4a29b00211eb0430fa0e5e890f1ce5c80f409f

OPENJPH_URL=https://github.com/aous72/OpenJPH.git
OPENJPH_VERSION=0.33.0
OPENJPH_TAG=0.33.0
OPENJPH_COMMIT=345a8bcd1c7a3908e3870797057277660a412073

if [ "${1:-}" = "--versions" ]; then
	echo "openjpeg $OPENJPEG_VERSION"
	echo "openjph $OPENJPH_VERSION"
	exit 0
fi
if [ $# -ne 1 ] || [ -z "$1" ] || [ "${1#-}" != "$1" ]; then
	echo "usage: scripts/build-oracles.sh PREFIX | --versions" >&2
	exit 2
fi

mkdir -p "$1"
PREFIX=$(cd "$1" && pwd)
WORK=$(mktemp -d "${TMPDIR:-/tmp}/oracles.XXXXXX")
trap 'rm -rf "$WORK"' EXIT

# fetch NAME URL TAG COMMIT: a shallow clone of the tag, refused unless it is
# the pinned commit.
fetch() {
	git clone --quiet --depth 1 --branch "$3" "$2" "$WORK/$1" 2>/dev/null ||
		{ echo "$1: could not clone $3 from $2" >&2; exit 1; }
	local got
	got=$(git -C "$WORK/$1" rev-parse HEAD)
	if [ "$got" != "$4" ]; then
		echo "$1: tag $3 is at $got, and the pinned commit is $4" >&2
		exit 1
	fi
}

# build NAME [cmake options...]: configure, build and install into PREFIX.
# The output is kept out of the way unless a step fails.
build() {
	local name=$1
	shift
	if ! {
		cmake -S "$WORK/$name" -B "$WORK/$name-build" \
			-DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX="$PREFIX" \
			-DBUILD_SHARED_LIBS=OFF "$@" &&
			cmake --build "$WORK/$name-build" --parallel &&
			cmake --install "$WORK/$name-build"
	} >"$WORK/$name.log" 2>&1; then
		tail -40 "$WORK/$name.log" >&2
		echo "$name: build failed; the last of its log is above" >&2
		exit 1
	fi
}

fetch openjpeg "$OPENJPEG_URL" "$OPENJPEG_TAG" "$OPENJPEG_COMMIT"
build openjpeg -DBUILD_CODEC=ON -DBUILD_JPIP=ON -DBUILD_DOC=OFF -DBUILD_TESTING=OFF

fetch openjph "$OPENJPH_URL" "$OPENJPH_TAG" "$OPENJPH_COMMIT"
build openjph -DOJPH_ENABLE_TIFF_SUPPORT=OFF

# What was built has to be what was asked for, and has to run from where it
# was installed.
for tool in opj_compress opj_decompress opj_dump ojph_compress ojph_expand; do
	if [ ! -x "$PREFIX/bin/$tool" ]; then
		echo "$tool was not installed in $PREFIX/bin" >&2
		exit 1
	fi
done
# opj_compress -h exits non-zero, so its text is taken first and parsed after.
help=$("$PREFIX/bin/opj_compress" -h 2>&1 || true)
got=$(printf '%s\n' "$help" | sed -n 's/.*openjp2 library v\([0-9.]*[0-9]\).*/\1/p')
if [ "$got" != "$OPENJPEG_VERSION" ]; then
	echo "opj_compress reports openjp2 '$got', and $OPENJPEG_VERSION was built" >&2
	exit 1
fi

{
	echo "openjpeg $OPENJPEG_VERSION $OPENJPEG_COMMIT"
	echo "openjph $OPENJPH_VERSION $OPENJPH_COMMIT"
} >"$PREFIX/oracle-versions"

echo "OpenJPEG $OPENJPEG_VERSION ($OPENJPEG_COMMIT) and OpenJPH $OPENJPH_VERSION ($OPENJPH_COMMIT) in $PREFIX/bin"

# Which compiler built them is printed because a reference's floating-point
# results are its build's: OpenJPEG's build files give GCC -ffast-math in a
# release build and clang nothing, and the two can cut a sample a count apart.
compiler() {
	sed -n "/^-- The $2 compiler identification is /{s///p;q;}" "$WORK/$1.log"
}
fast=without
if grep -rqs --include=flags.make --include=build.ninja -e -ffast-math "$WORK/openjpeg-build"; then
	fast=with
fi
echo "built by: OpenJPEG with $(compiler openjpeg C), $fast -ffast-math; OpenJPH with $(compiler openjph CXX)"
