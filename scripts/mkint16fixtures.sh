#!/usr/bin/env bash
#
# Build the oracle-written signed fixtures in testdata/int16.
#
#   scripts/mkint16fixtures.sh [directory]
#
# The files are committed, so tests read them without any tool installed; this
# script is how they were made and how to remake them. Made with OpenJPEG
# 2.5.4 and OpenJPH 0.33.
#
# Each raster is 24x20 signed samples as little-endian int16: the two ends of
# the range for its depth, the values either side of zero, and a ramp with a
# little noise between. Each oracle encodes it losslessly and must then decode
# its own file back to the same bytes, or the script stops.
set -euo pipefail
out=${1:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/testdata/int16}
mkdir -p "$out"
W=24
H=20
# same <decoded.raw> <source.raw> <depth>: the oracle's raw output equals the
# source once each sample is sign-extended from its top bit. OpenJPEG writes a
# signed sample narrower than 16 bits zero-extended, so a byte comparison
# would fail the control on a file it decoded perfectly.
same() {
	python3 -I -c '
import struct, sys
a = open(sys.argv[1], "rb").read(); b = open(sys.argv[2], "rb").read(); d = int(sys.argv[3])
if len(a) != len(b): sys.exit("size differs")
n = len(a) // 2
A = struct.unpack("<%dH" % n, a); B = struct.unpack("<%dh" % n, b)
m = (1 << d) - 1
ext = lambda v: (v & m) - (1 << d) if (v & m) >> (d - 1) else (v & m)
bad = sum(1 for x, y in zip(A, B) if ext(x) != y)
if bad: sys.exit("%d samples differ" % bad)
' "$1" "$2" "$3"
}
for depth in 12 13 16; do
	python3 -I - "$out/s$depth.raw" "$depth" "$W" "$H" <<'PY'
import struct, sys
path, depth, w, h = sys.argv[1], int(sys.argv[2]), int(sys.argv[3]), int(sys.argv[4])
lo, hi = -(1 << (depth - 1)), (1 << (depth - 1)) - 1
probes = [lo, hi, -1, 0, 1, lo + 1, hi - 1]
state = 0x9E3779B9 ^ depth
vals = []
for i in range(w * h):
    if i < len(probes):
        vals.append(probes[i]); continue
    state ^= (state << 13) & 0xFFFFFFFF; state ^= state >> 17; state ^= (state << 5) & 0xFFFFFFFF
    x, y = i % w, i // w
    ramp = lo + (hi - lo) * (x + y * 3) // (w + h * 3)
    v = ramp + (state % 31) - 15
    vals.append(max(lo, min(hi, v)))
open(path, "wb").write(struct.pack("<%dh" % len(vals), *vals))
PY
	raw=$out/s$depth.raw

	cp "$raw" "$out/tmp.rawl"
	opj_compress -i "$out/tmp.rawl" -F "$W,$H,1,$depth,s" -o "$out/opj_s$depth.j2k" -n 3 >/dev/null 2>&1
	opj_decompress -i "$out/opj_s$depth.j2k" -o "$out/tmp.back.rawl" >/dev/null 2>&1
	same "$out/tmp.back.rawl" "$raw" "$depth"

	ojph_compress -i "$raw" -o "$out/ojph_s$depth.j2c" -dims "{$W,$H}" -num_comps 1 \
		-signed true -bit_depth "$depth" -downsamp "{1,1}" -reversible true -num_decomps 2 >/dev/null 2>&1
	ojph_expand -i "$out/ojph_s$depth.j2c" -o "$out/tmp.back.raw" >/dev/null 2>&1
	same "$out/tmp.back.raw" "$raw" "$depth"
	rm -f "$out"/tmp.*
done

# One irreversible file, from the 12-bit raster. Its samples at the ends of the
# range ring past them once quantized, so a decoder has to saturate, and the
# range to saturate at is the one the codestream declares. OpenJPEG decodes
# it to exactly -2048..2047.
cp "$out/s12.raw" "$out/tmp.rawl"
opj_compress -i "$out/tmp.rawl" -F "$W,$H,1,12,s" -o "$out/opj_lossy_s12.j2k" -I -r 4 -n 3 >/dev/null 2>&1
rm -f "$out"/tmp.*
ls -la "$out" | awk 'NR>1 {print $5, $9}'
