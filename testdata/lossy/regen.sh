#!/usr/bin/env bash
#
# Regenerates the fixtures in this directory: irreversible (9/7) codestreams
# written by OpenJPEG and OpenJPH, each with that tool's own decode of it as
# the reference raster. lossy_oracle_test.go reads them; ../README lists them.
#
# Written with opj_compress / opj_decompress from OpenJPEG 2.5.4 and
# ojph_compress / ojph_expand from OpenJPH 0.33.0. A different version may
# choose different step sizes, which changes the bytes and not the test: what
# is asserted is that this library decodes each file the way its writer does.
#
#	bash testdata/lossy/regen.sh

set -euo pipefail

OUT=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO=$(cd "$OUT/../.." && pwd)
TMP=$(mktemp -d "${TMPDIR:-/tmp}/go-jpeg2000-lossy.XXXXXX")
trap 'rm -rf "$TMP"' EXIT

# Source rasters. Hash noise from scripts/mkpgm.py, so every subband of every
# tile carries nonzero coefficients and about half the samples sit below
# mid-gray; a color raster is three such planes with different seeds.
pgm() { # out width height [maxval]
	python3 "$REPO/scripts/mkpgm.py" "$1" "$2" "$3" 7 "${4:-255}"
}
ppm() { # out width height
	for s in 1 2 3; do
		python3 "$REPO/scripts/mkpgm.py" "$TMP/plane$s.pgm" "$2" "$3" "$s"
	done
	python3 -c '
import sys
w, h = int(sys.argv[2]), int(sys.argv[3])
planes = [open(p, "rb").read()[-w * h:] for p in sys.argv[4:7]]
body = bytes(v for px in zip(*planes) for v in px)
open(sys.argv[1], "wb").write(b"P6\n%d %d\n255\n" % (w, h) + body)
' "$1" "$2" "$3" "$TMP/plane1.pgm" "$TMP/plane2.pgm" "$TMP/plane3.pgm"
}

# Control: the writer's own decode has to be within three counts of the source
# on every sample, or the fixture measures a broken writer and not this
# library. Three is what the color transform's rounding costs at the step sizes
# both tools default to; a gray fixture comes back within one.
#
# This is not a formality. OpenJPEG 2.5.4 fails it on any tile grid in which
# some tile is too small to have samples left at the coarsest resolution:
# `opj_compress -I -n 6 -t 40,40` on a 60x44 image decodes, by opj_decompress,
# up to 10 counts from the source. The fixtures below avoid such grids.
control() { # source decoded
	python3 -c '
import sys
def rd(p):
    d = open(p, "rb").read(); i = 0; t = []
    while len(t) < 4:
        while d[i:i+1].isspace(): i += 1
        if d[i:i+1] == b"#":
            while d[i:i+1] != b"\n": i += 1
            continue
        s = i
        while not d[i:i+1].isspace(): i += 1
        t.append(d[s:i])
    b = d[i+1:]
    return [b[k] << 8 | b[k+1] for k in range(0, len(b) - 1, 2)] if int(t[3]) > 255 else list(b)
a, b = rd(sys.argv[1]), rd(sys.argv[2])
worst = max(abs(x - y) for x, y in zip(a, b)) if len(a) == len(b) else -1
print("control: %s is at most %d from its source" % (sys.argv[2].rsplit("/", 1)[-1], worst))
sys.exit(0 if 0 <= worst <= 3 else 1)
' "$1" "$2"
}

# name source args...: the tool writes NAME.j2k (or .j2c) from the source with
# the given arguments, then decodes its own file to NAME.pgm or NAME.ppm.
opj() {
	local name=$1 src=$2
	shift 2
	opj_compress -i "$src" -o "$OUT/$name.j2k" "$@" >/dev/null
	opj_decompress -i "$OUT/$name.j2k" -o "$OUT/$name.${src##*.}" >/dev/null
	control "$src" "$OUT/$name.${src##*.}"
}
ojph() {
	local name=$1 src=$2
	shift 2
	ojph_compress -i "$src" -o "$OUT/$name.j2c" "$@" >/dev/null
	ojph_expand -i "$OUT/$name.j2c" -o "$OUT/$name.${src##*.}" >/dev/null
	control "$src" "$OUT/$name.${src##*.}"
}

pgm "$TMP/g50.pgm" 50 38
pgm "$TMP/g64.pgm" 64 48
pgm "$TMP/g40.pgm" 40 30
pgm "$TMP/w40.pgm" 40 30 65535
ppm "$TMP/c36.ppm" 36 28

# Part 1, OpenJPEG. -I selects the irreversible 9/7 transform.
opj opj_gray8_50x38_t19x13 "$TMP/g50.pgm" -I -n 4 -t 19,13
opj opj_gray8_64x48_t40x24 "$TMP/g64.pgm" -I -n 5 -t 40,24
opj opj_rgb8_36x28_t20x12 "$TMP/c36.ppm" -I -n 4 -t 20,12
# Untiled, so the color transform's rounding is measured apart from any tile.
opj opj_rgb8_36x28 "$TMP/c36.ppm" -I -n 4
# No wavelet levels and a step size of one: every nonzero sample reconstructs
# at an exact half, so this file measures the rounding rule and nothing else.
opj opj_gray8_40x30_n1 "$TMP/g40.pgm" -I -n 1

# Part 15 (HT), OpenJPH. The 16-bit fixture comes from OpenJPH because
# OpenJPEG 2.5.4 does not decode a 16-bit irreversible codestream to within a
# count of anything: its decode of its own file is up to 3 counts from the
# source where OpenJPH's, and this library's, of the same data are within 1.
ojph ojph_gray8_50x38_t19x13 "$TMP/g50.pgm" -reversible false -num_decomps 3 -tile_size '{19,13}'
ojph ojph_rgb8_36x28_t20x12 "$TMP/c36.ppm" -reversible false -num_decomps 3 -tile_size '{20,12}'
ojph ojph_gray16_40x30_t19x13 "$TMP/w40.pgm" -reversible false -num_decomps 3 -tile_size '{19,13}'
# The same source with no wavelet levels and a step size of one, as
# opj_gray8_40x30_n1 is. OpenJPEG rounds its exact halves to even. OpenJPH
# 0.33.0 rounds them away from zero in the code an arm64 build runs, and to even
# in its SSE2 and AVX2 code. Both decodes are kept, and OpenJPH's has to come
# from an arm64 build: TestExactHalvesAreRoundedByEachDecodersRule holds it to
# that rule.
ojph ojph_gray8_40x30_n1 "$TMP/g40.pgm" -reversible false -num_decomps 0 -qstep 0.00390625
opj_decompress -i "$OUT/ojph_gray8_40x30_n1.j2c" -o "$OUT/ojph_gray8_40x30_n1.opj.pgm" >/dev/null
control "$TMP/g40.pgm" "$OUT/ojph_gray8_40x30_n1.opj.pgm"
cp "$TMP/g40.pgm" "$OUT/ojph_gray8_40x30_n1.source.pgm"

ls -l "$OUT"
