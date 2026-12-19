#!/usr/bin/env bash
# Rebuild the fixtures in this directory: codestreams written by OpenJPEG's
# opj_compress, and OpenJPEG's own decode of each as the reference raster.
#
#   bash testdata/truncated/regen.sh
#
# Needs opj_compress and opj_decompress (the committed files came from OpenJPEG
# 2.5.4) and python3. README.md lists what each fixture is for. A different
# OpenJPEG version may allocate rate differently and so write different bytes;
# the tests only need each codestream and its references to come from the same
# run.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

python3 "$here/mksrc.py" "$work"
rm -f "$here"/*.j2k "$here"/*.pgx

# quiet runs a command, showing what it printed only if it fails.
quiet() {
	if ! "$@" >"$work/log" 2>&1; then
		cat "$work/log" >&2
		echo "failed: $*" >&2
		exit 1
	fi
}

# fixture <name> <source> <layers> <opj_compress arguments...>
#
# Writes <name>.j2k, the reference of the whole codestream as <name>_<c>.pgx,
# one file per component, and for a codestream with several quality layers the
# reference of its first k layers as <name>.l<k>_<c>.pgx, which is
# "opj_decompress -l k".
fixture() {
	local name=$1 src=$2 layers=$3
	shift 3
	quiet opj_compress -i "$work/$src" -o "$here/$name.j2k" "$@"
	quiet opj_decompress -i "$here/$name.j2k" -o "$here/$name.pgx"
	local k
	for ((k = 1; k < layers; k++)); do
		quiet opj_decompress -i "$here/$name.j2k" -l "$k" -o "$here/$name.l$k.pgx"
	done
	printf '%-22s %6d bytes  opj_compress -i %s %s\n' "$name.j2k" \
		"$(wc -c <"$here/$name.j2k")" "$src" "$*"
}

# 8-bit gray, irreversible 9/7. The first keeps every coding pass and is the
# control: it decoded correctly before truncated passes were handled.
fixture g8_i gray8.pgm 1 -I
fixture g8_i_r10 gray8.pgm 1 -I -r 10
fixture g8_i_q40 gray8.pgm 1 -I -q 40
fixture g8_i_r20_8_2 gray8.pgm 3 -I -r 20,8,2
fixture g8_i_q30_40_50 gray8.pgm 3 -I -q 30,40,50

# 8-bit gray, reversible 5/3. The first returns the source exactly when all
# three layers are decoded, though OpenJPEG still leaves out the trailing
# passes that code nothing; the second is cut short as written.
fixture g8_r_r20_8_2 gray8.pgm 3 -r 20,8,2
fixture g8_r_r12 gray8.pgm 1 -r 12

# Code-block styles that change what the arithmetic decoder is asked: reset of
# the contexts (2), vertically causal contexts (8) and segmentation symbols
# (32), with predictable termination (16) in the second. A decoder has to honor
# the style and stop at the last coded pass at once: 5/3 in three layers, 9/7
# cut short.
fixture g8_r_m42_r20_8_2 gray8.pgm 3 -r 20,8,2 -M 42
fixture g8_i_m58_r10 gray8.pgm 1 -I -r 10 -M 58

# Four tiles of 48x32, 5/3 and 9/7.
fixture g8_r_t48x32_r12 gray8.pgm 1 -r 12 -t 48,32
fixture g8_i_t48x32_r8 gray8.pgm 1 -I -r 8 -t 48,32

# Three 8-bit components: 5/3 with the reversible color transform in three
# layers, 9/7 with no color transform in three layers with the layers
# innermost (RLCP), and 9/7 with the irreversible color transform.
fixture rgb8_r_r24_12_6 rgb8.ppm 3 -r 24,12,6
fixture rgb8_i_q28_34_40_rlcp_nomct rgb8.ppm 3 -I -q 28,34,40 -p RLCP -mct 0
fixture rgb8_i_r12 rgb8.ppm 1 -I -r 12

# 16-bit gray over the whole range, and signed 12-bit.
fixture g16_i_r6 gray16.pgm 1 -I -r 6
fixture s12_i_r4 s12.raw 1 -I -r 4 -F 48,40,1,12,s

# Control: OpenJPEG returns the source exactly from the fixture that is
# lossless, so a reference that disagrees with a decode is not the oracle's own
# error.
#
# The rasters are compared, not the files: OpenJPEG writes a comment line into
# the PGM header.
quiet opj_decompress -i "$here/g8_r_r20_8_2.j2k" -o "$work/ctl.pgm"
cmp <(tail -c 6144 "$work/ctl.pgm") <(tail -c 6144 "$work/gray8.pgm")
echo "control: OpenJPEG decodes g8_r_r20_8_2.j2k to the source exactly"
opj_compress -h 2>&1 | grep 'openjp2 library' || true
