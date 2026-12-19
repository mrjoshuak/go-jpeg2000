# Branch notes: fix/lossy-tiles

For the maintainer to fold into the files this branch was asked not to touch
(`CHANGELOG.md`, `scripts/validate.sh`, `scripts/mutation/mutations.json`,
`README.md`, `ROADMAP.md`), and then delete.

Everything below was run, on the branch rebased onto `main` at `c5587fd`, with
OpenJPEG 2.5.4 and OpenJPH 0.33.0. Section 2 was spliced into a scratch copy of
`scripts/validate.sh` and run there in full; section 3 was run through
`scripts/mutation/run.py` against a copy of the manifest with these entries
appended.

## 1. CHANGELOG.md, under [Unreleased]

### Fixed

- **A tiled lossy image was written with step sizes its QCD marker did not
  carry.** The tiles of an irreversible image were transformed while they were
  being coded, after the main header had been written, and each was quantized
  with a private step of `1/Quality`. QCD was written from step sizes nothing
  had been quantized with. A smooth 96x64 image at the default quality in 32x32
  tiles decoded through OpenJPEG with a mean error of 38 counts and a maximum
  of 101; with one resolution the tiles were not quantized at all. Part 1 and
  HT alike, any `TileSize` smaller than the image with `Lossless` unset, and
  OpenJPEG and OpenJPH refused some HT files outright (every 16-bit one tried).
  This library's decoder returned the same wrong image as the others, because
  every decoder believes the marker, so encode and decode agreed and no test
  compared a tiled lossy decode with its source. Tiles are now transformed
  before the header is written, each at its own origin; the largest coefficient
  per subband is taken over every tile and component; one set of step sizes and
  guard bits is chosen exactly as for an untiled image; and each tile-component
  is quantized subband by subband with them. Across 360 tiled configurations
  (Part 1 and HT; 8- and 16-bit gray, RGB, 16-bit RGBA; tiles that do and do
  not divide the image; 1 to 5 resolutions; Quality 100, 75 and 40) OpenJPEG
  and OpenJPH decode every file inside the bound its own QCD implies, 8-bit
  gray exactly at Quality 100, with a mean error within 10% of the untiled
  encode of the same image.
- **A tiled lossy codestream from another encoder decoded wrong in every tile
  that did not start at an even coordinate.** The tile decoder dequantized each
  tile as if it began at the origin. A subband's size depends on where the
  tile-component starts (ISO/IEC 15444-1 Equation B-15), so a tile whose origin
  is odd at some decomposition level got the neighboring band's step size along
  its band edges. On OpenJPEG's own 96x64 codestream in 40x40 tiles, 3222 of
  6144 samples differed from OpenJPEG's decode, where the untiled file differed
  on 9; a 16-bit OpenJPH file came back up to 20750 counts out. `Decode`,
  `DecodeFloat` and the `ProgressiveDecoder` all went through it. The
  dequantizer now walks the subbands at the tile-component's own coordinates
  (`codestream.ForEachSubbandAt`), which is also what the encoder quantizes
  with. Image and tile offsets are covered by the same walk. The rate-limited
  tiled fixture the truncated-pass tests held on their list of known
  shortfalls for this (`g8_i_t48x32_r8`) is within one count and off the list.
- **Lossy color decoded half a count high below mid-gray, and was rounded
  twice.** The inverse irreversible color transform converted its result with
  `int32(v + 0.5)`, which truncates toward zero and so rounds a negative value
  up; the samples are still level shifted there, so every one below mid-gray
  was affected. And it read the 9/7 output after that had been rounded to
  integers, so the first rounding went through the transform's coefficients
  before the second. Against OpenJPEG's own decode of a lossy RGB codestream
  this library was +0.50 counts on average and up to 3 on a sample. The first
  three components now stay in floating point from the wavelet through the
  color transform and are rounded once: in `Decode`, in the plane decoder that
  `DecodeFloat`, `DecodeHalf` and `DecodeInt16` share, and in
  `ProgressiveDecoder.Reconstruct`. The difference from OpenJPEG's and
  OpenJPH's decodes is then at most one count, on under 1% of samples, with
  no bias, and the truncated-pass tests' other known shortfall (`rgb8_i_r12`)
  is off their list as well.
- **A reconstructed sample that was an exact half was rounded upward.** With a
  step size of one and no wavelet levels, which is what `opj_compress -I -n 1`
  writes, every nonzero sample reconstructs at an exact half, and
  `floor(v + 0.5)` sent every positive one up and left every negative one
  alone: 599 of 1200 samples differed from OpenJPEG's decode, mean +0.50. An
  exact half is now rounded to even, which is what OpenJPEG's `lrintf` does,
  and the difference is zero. OpenJPH rounds a half away from zero, so on such
  a file from OpenJPH about half the samples still differ from its decode by
  one count, in both directions equally. With one or more wavelet levels an
  exact half all but never occurs.

### Changed

- **Lossy color is no longer rounded between the color transform and the
  wavelet.** The forward irreversible color transform's output went to the 9/7
  transform through an integer, which put up to half a count of error into each
  of Y, Cb and Cr that no step size could remove: at Quality 100, where a gray
  image decodes exactly through OpenJPEG, an RGB one came back with a mean
  absolute error of 0.32 counts. It now stays in floating point, and the same
  image (96x64, noise on a ramp) decodes exactly through OpenJPEG at Quality
  100 and 75 with two or more resolutions.
  **An untiled lossy RGB or RGBA encode therefore produces different bytes**
  from the previous release, within 0.1% of the same size. Untiled lossy gray
  output, 8- and 16-bit, is byte-identical (60 files compared), and so is
  everything lossless.

## 2. scripts/validate.sh

Insert the block below inside the OpenJPEG section, immediately before the `fi`
that closes it (the line after the SOP/EPH read rows, just above
`echo "=== capability matrix ==="`). It uses `pass`, `fail`, `gap`, `have`,
`cmp_raster`, `$WORK/p1enc.go` and `sub_write`, all defined above that point.

It adds 63 checks. On this branch all 63 pass, and the whole gate reads
`checks run: 380, failures: 0, known gaps: 0` (317 before). On `main` at
`c5587fd`, 59 of the 63 fail: the four that pass are the two oracle controls
and two read rows that reach none of the defects (untiled gray, and 32x32
tiles on 96x64, whose origins stay even at every level).

Each direction has its control. Writing: the reference round-trips its own
tiled reversible codestream exactly. Reading: the reference's own decode of
each fixture must be within three counts of the source, or the row is a gap.
That second control is load-bearing; see section 5.

```bash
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
	#      implies, with half a count for the decoder's rounding;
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
		local decoders="opj_decompress" dec t="" ut=""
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
			if python3 -c 'import sys; mx, mae, bound, umae = (float(v) for v in sys.argv[1:]); sys.exit(0 if mx <= bound + 0.5 and mae <= 1.25 * umae + 0.05 else 1)' "$1" "$4" "$5" "$9"; then
				pass "write lossy tiled $name: $dec decodes it within the QCD's own bound (max error $1 of $5) and no worse than untiled (mean error $4 against $9)"
			else
				fail "write lossy tiled $name: $dec: max error $1 against a bound of $5, mean error $4 against $9 untiled"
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
	# one count, because the references run the synthesis in single precision
	# and this library in double, so a value within about 1e-3 of a half can
	# round either way; at most 2% of samples that close to a half (0.7% is the
	# most measured); and a mean signed difference under 0.01, where
	# truncating instead of rounding gave 0.5.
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
		if python3 -c 'import sys; mx, bias, pct = (float(v) for v in sys.argv[1:]); sys.exit(0 if mx <= 1 and abs(bias) <= 0.01 and pct <= 2 else 1)' "$1" "$2" "$3"; then
			pass "read lossy tiled $name: we decode the reference's codestream as it does ($3% of samples one count apart, mean signed difference $2; its own round trip is ${ctl%% *} from the source)"
		else
			fail "read lossy tiled $name: max difference $1, mean signed difference $2, $3% of samples differ from the reference's own decode"
		fi
	}

	# The rows, in a function so that its loop variables are its own. This
	# gate has already lost a check to a variable a helper called in between
	# had overwritten.
	lt_rows() {
		local ht c tile nres name ext f d rgbsrc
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
				lt_write "${c}_gray16_t20_q75" 64 3 20 1 16 75 "$ht"
				lt_write "${c}_gray16_t13_q100" 64 4 13 1 16 100 "$ht"
			done

			# At Quality 100 the steps are sized for half a count, so an 8-bit
			# image has to come back exactly, tiled as it does untiled.
			for c in p1 ht; do
				for name in "${c}_gray8_t20_q100" "${c}_rgb8_t13_q100"; do
					ext=pgm
					case $name in *rgb8*) ext=ppm ;; esac
					f="$WORK/ltw_$name.j2k"
					[ -f "$f.opj_decompress.$ext" ] || continue
					if d=$(cmp_raster "$f.opj_decompress.$ext" "$f.$ext"); then
						pass "write lossy tiled $name: OpenJPEG decodes it exactly"
					else
						fail "write lossy tiled $name at Quality 100: $d"
					fi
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
```

## 3. scripts/mutation/mutations.json

Eight entries to append to the `mutations` array. The first, second and fourth
put back the three reported defects as they were; the others guard what the
fix added. All eight behave as declared when run through
`scripts/mutation/run.py`: every existing test named survives, every added
test named kills, and no kill is a build failure.

| mutation                               | puts back                                                            | existing tests that survive                                       | tests that kill                                                                                                        |
| -------------------------------------- | -------------------------------------------------------------------- | ----------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `lossy-tile-private-step`              | tiles quantized with `1/Quality`, not QCD's steps (reported, write)  | `TestIrreversibleRoundTripWithinBound`, `TestTiledRoundTripExact` | `TestLossyTiledIndicesAreQuantizedWithQCDSteps`, `TestLossyTiledRoundTripWithinQCDBound`                               |
| `lossy-tile-dequantize-origin-zero`    | tile decoder dequantizes at origin zero (reported, read)             | `TestIrreversibleRoundTripWithinBound`, `TestApplyInverseDWT97`   | `TestLossyOracleFixturesDecode`, `TestLossyTiledRoundTripWithinQCDBound`, `TestDequantize_OddOrigin`                   |
| `lossy-tile-origin-zero-both-ends`     | the same mistake in quantizer and dequantizer at once (self-inverse) | `TestIrreversibleRoundTripWithinBound`, `TestTiledRoundTripExact` | `TestLossyOracleFixturesDecode`, `TestLossyTiledIndicesAreQuantizedWithQCDSteps`, `TestDequantize_OddOrigin`           |
| `ict-inverse-truncates`                | `int32(v + 0.5)` on the inverse ICT's output (reported, rounding)    | `TestDecode_RGBLossy`, `TestDecodeFloat_Lossy`                    | `TestLossyOracleFixturesDecode`, `TestLossyOracleFixturesOtherEntryPoints`                                             |
| `ict-inverse-rounds-twice`             | `Decode`'s inverse ICT reads the already-rounded 9/7 output          | `TestDecode_RGBLossy`, `TestDecodeFloat_Lossy`                    | `TestLossyOracleFixturesDecode`, `TestLossyOracleFixturesOtherEntryPoints`                                             |
| `ict-inverse-rounds-twice-progressive` | the same at the progressive decoder's own copy of the loop           | `TestProgressiveDecoder_FullFeed`, `TestDecodeFloat_Lossy`        | `TestLossyOracleFixturesOtherEntryPoints`                                                                              |
| `irreversible-round-half-up`           | `floor(v + 0.5)` for an exact half                                   | `TestIrreversibleRoundTripWithinBound`, `TestApplyInverseDWT97`   | `TestLossyOracleFixturesDecode`                                                                                        |
| `ict-forward-rounds-before-wavelet`    | forward ICT rounded to integers before the 9/7                       | `TestDecode_RGBLossy`, `TestIrreversibleRoundTripWithinBound`     | `TestLossyTiledRoundTripWithinQCDBound`, `TestLossyTiledIndicesAreQuantizedWithQCDSteps`                               |

`TestDequantize_OddOrigin` is the audit's own test in
`internal/tcd/tile_spec_test.go`. It was skipped as a known defect; this branch
fixes the defect and removes the `knownDefect` call, so it runs.

The third entry is the one worth reading. With the origin-zero walk at both
ends, `TestLossyTiledRoundTripWithinQCDBound` passes 132 of its 136
configurations, including every grid with odd tile origins; it fails only for
tiles one sample wide. The round trip cannot see that defect and the oracle
fixtures and the recomputation from Equation B-15 can, which is why both exist.

```json
    {
      "id": "lossy-tile-private-step",
      "codec": "quant",
      "description": "A tiled irreversible image is quantized with a private step of 1/Quality while QCD carries the per-subband steps, as it was until this branch",
      "spec": "ISO/IEC 15444-1 Annex E: a decoder reconstructs subband b with the step size QCD or QCC carries for it (Equation E-3), so the encoder has to have quantized with that step (E-1). The tiled path transformed each tile after the main header was written and divided every coefficient by 1/Quality, a step no marker carried; QCD was written from the fallback steps nothing had been quantized with. A smooth 96x64 image at Quality 75 in 32x32 tiles decoded through OpenJPEG with a mean error of 38 and a maximum of 101, and through this library's decoder identically, because every decoder believes the marker. Encode and decode agreed with each other; only the error against the source showed it, and no test measured that for a tiled lossy image.",
      "symmetric": false,
      "edits": [
        {
          "file": "encoder.go",
          "count": 1,
          "old": "\t\t\tdelta := steps[sb.Index].Delta(prec + codestream.BandGainLog2(sb.Res, sb.Detail))\n",
          "new": "\t\t\tdelta := steps[sb.Index].Delta(prec + codestream.BandGainLog2(sb.Res, sb.Detail))\n\t\t\tif e.irrevTiles != nil {\n\t\t\t\tdelta = 1.0 / float64(max(e.options.Quality, 1))\n\t\t\t}\n"
        }
      ],
      "existing_tests": [
        {
          "pkg": "./",
          "run": "TestIrreversibleRoundTripWithinBound"
        },
        {
          "pkg": "./",
          "run": "TestTiledRoundTripExact"
        }
      ],
      "added_tests": [
        {
          "pkg": "./",
          "run": "TestLossyTiledIndicesAreQuantizedWithQCDSteps"
        },
        {
          "pkg": "./",
          "run": "TestLossyTiledRoundTripWithinQCDBound"
        }
      ],
      "expect": {
        "added": "killed",
        "existing": "survived"
      }
    },
    {
      "id": "lossy-tile-dequantize-origin-zero",
      "codec": "decoder",
      "description": "TileDecoder.dequantize walks the subbands as if the tile-component began at the origin, as it did until this branch",
      "spec": "ISO/IEC 15444-1 Equation B-15 derives a subband's coordinates from the tile-component's absolute coordinates, so a tile-component whose origin is odd at some decomposition level has detail bands one sample wider or narrower than one of the same size at the origin. The block decoder already places coefficients by those coordinates; dequantizing with the origin-zero rectangles applies the neighboring band's step size along the band edges of every such tile. Measured on OpenJPEG's own 96x64 codestream in 40x40 tiles, 3222 of 6144 samples came back different from OpenJPEG's decode where the untiled file differed on 9. The only tiled tests were reversible, where there is no step size, and the only irreversible tests were untiled.",
      "symmetric": false,
      "edits": [
        {
          "file": "internal/tcd/tcd.go",
          "count": 1,
          "old": "\tcodestream.ForEachSubbandAt(tc.X0, tc.Y0, tc.X0+width, tc.Y0+height, numLevels+1, func(sb codestream.SubbandRect) {",
          "new": "\tcodestream.ForEachSubbandAt(0, 0, width, height, numLevels+1, func(sb codestream.SubbandRect) {"
        }
      ],
      "existing_tests": [
        {
          "pkg": "./",
          "run": "TestIrreversibleRoundTripWithinBound"
        },
        {
          "pkg": "./internal/tcd",
          "run": "TestApplyInverseDWT97"
        }
      ],
      "added_tests": [
        {
          "pkg": "./",
          "run": "TestLossyOracleFixturesDecode"
        },
        {
          "pkg": "./",
          "run": "TestLossyTiledRoundTripWithinQCDBound"
        },
        {
          "pkg": "./internal/tcd",
          "run": "TestDequantize_OddOrigin"
        }
      ],
      "expect": {
        "added": "killed",
        "existing": "survived"
      }
    },
    {
      "id": "lossy-tile-origin-zero-both-ends",
      "codec": "quant",
      "description": "The encoder's quantizer and the tile decoder's dequantizer both walk the subbands of a tile as if it began at the origin",
      "spec": "ISO/IEC 15444-1 Equation B-15, as for lossy-tile-dequantize-origin-zero, applied at both ends at once. This is the self-inverse form: each coefficient is divided and multiplied by the same wrong step size, so this library's round trip stays inside the bound its QCD implies while every other decoder applies the step sizes to the rectangles the standard defines. Measured: under this mutation TestLossyTiledRoundTripWithinQCDBound passes 132 of its 136 configurations, including every grid with odd tile origins, and fails only on tiles one sample wide, where the origin-zero walk reports an empty band and leaves real coefficients unquantized. It is the shape of defect this repository's tests were blind to for three releases, and the reason the fixtures written by OpenJPEG and OpenJPH, and the recomputation of the indices from Equation B-15, exist alongside the round trip.",
      "symmetric": true,
      "edits": [
        {
          "file": "encoder.go",
          "count": 2,
          "old": "codestream.ForEachSubbandAt(p.x0, p.y0, p.x1, p.y1, numRes, func(sb codestream.SubbandRect) {",
          "new": "codestream.ForEachSubbandAt(0, 0, p.x1-p.x0, p.y1-p.y0, numRes, func(sb codestream.SubbandRect) {"
        },
        {
          "file": "internal/tcd/tcd.go",
          "count": 1,
          "old": "\tcodestream.ForEachSubbandAt(tc.X0, tc.Y0, tc.X0+width, tc.Y0+height, numLevels+1, func(sb codestream.SubbandRect) {",
          "new": "\tcodestream.ForEachSubbandAt(0, 0, width, height, numLevels+1, func(sb codestream.SubbandRect) {"
        }
      ],
      "existing_tests": [
        {
          "pkg": "./",
          "run": "TestIrreversibleRoundTripWithinBound"
        },
        {
          "pkg": "./",
          "run": "TestTiledRoundTripExact"
        }
      ],
      "added_tests": [
        {
          "pkg": "./",
          "run": "TestLossyOracleFixturesDecode"
        },
        {
          "pkg": "./",
          "run": "TestLossyTiledIndicesAreQuantizedWithQCDSteps"
        },
        {
          "pkg": "./internal/tcd",
          "run": "TestDequantize_OddOrigin"
        }
      ],
      "expect": {
        "added": "killed",
        "existing": "survived"
      }
    },
    {
      "id": "ict-inverse-truncates",
      "codec": "decoder",
      "description": "The inverse ICT's output is converted with int32(v + 0.5), which truncates toward zero, as it was until this branch",
      "spec": "ISO/IEC 15444-1 G.2 leaves the final conversion of an irreversibly coded sample to the decoder, and both reference decoders round to nearest. int32(v + 0.5) does that only for v >= -0.5; the samples are still DC level shifted at this point, so every one below mid-gray is rounded up instead. Measured on a lossy RGB codestream written by OpenJPEG, this library's decode was +0.50 counts from OpenJPEG's own on average. The existing lossy RGB tests check the decoded dimensions and nothing else.",
      "symmetric": false,
      "edits": [
        {
          "file": "decoder.go",
          "count": 1,
          "old": "\t\t\tdst[c][i] = tcd.RoundSample(v)",
          "new": "\t\t\tdst[c][i] = int32(v + 0.5)"
        }
      ],
      "existing_tests": [
        {
          "pkg": "./",
          "run": "TestDecode_RGBLossy"
        },
        {
          "pkg": "./",
          "run": "TestDecodeFloat_Lossy"
        }
      ],
      "added_tests": [
        {
          "pkg": "./",
          "run": "TestLossyOracleFixturesDecode"
        },
        {
          "pkg": "./",
          "run": "TestLossyOracleFixturesOtherEntryPoints"
        }
      ],
      "expect": {
        "added": "killed",
        "existing": "survived"
      }
    },
    {
      "id": "ict-inverse-rounds-twice",
      "codec": "decoder",
      "description": "Decode's inverse ICT reads the 9/7 output after it has been rounded to integers, so the samples are rounded before the color transform and again after it",
      "spec": "ISO/IEC 15444-1 G.2: R, G and B are weighted sums of Y, Cb and Cr (Equation G-6), so rounding the three first sends that rounding through the transform's coefficients, up to 0.5*(1 + 1.772) counts in blue, before the result is rounded again. OpenJPEG and OpenJPH carry floating point from the synthesis through the color transform and round once. Measured on a lossy RGB codestream written by OpenJPEG, with the truncation of ict-inverse-truncates already fixed: 3110 of 7920 samples differed from OpenJPEG's own decode, by up to 2, where a single rounding leaves 8 differing by 1.",
      "symmetric": false,
      "edits": [
        {
          "file": "decoder.go",
          "count": 1,
          "old": "\t\t\t\t\t\t\tictPlane[dstIdx] = tc.DataFloat[srcIdx]",
          "new": "\t\t\t\t\t\t\tictPlane[dstIdx] = float64(tc.Data[srcIdx])"
        }
      ],
      "existing_tests": [
        {
          "pkg": "./",
          "run": "TestDecode_RGBLossy"
        },
        {
          "pkg": "./",
          "run": "TestDecodeFloat_Lossy"
        }
      ],
      "added_tests": [
        {
          "pkg": "./",
          "run": "TestLossyOracleFixturesDecode"
        },
        {
          "pkg": "./",
          "run": "TestLossyOracleFixturesOtherEntryPoints"
        }
      ],
      "expect": {
        "added": "killed",
        "existing": "survived"
      }
    },
    {
      "id": "ict-inverse-rounds-twice-progressive",
      "codec": "decoder",
      "description": "ProgressiveDecoder.Reconstruct's inverse ICT reads the 9/7 output after it has been rounded to integers",
      "spec": "As ict-inverse-rounds-twice. The progressive decoder has its own copy of the tile copy loop, so the unrounded samples are handed to the color transform at a second site, and a fix or a regression at one does not reach the other. The existing progressive tests are all reversible.",
      "symmetric": false,
      "edits": [
        {
          "file": "progressive.go",
          "count": 1,
          "old": "\t\t\t\t\t\tictPlane[dstIdx] = tc.DataFloat[srcIdx]",
          "new": "\t\t\t\t\t\tictPlane[dstIdx] = float64(tc.Data[srcIdx])"
        }
      ],
      "existing_tests": [
        {
          "pkg": "./",
          "run": "TestProgressiveDecoder_FullFeed"
        },
        {
          "pkg": "./",
          "run": "TestDecodeFloat_Lossy"
        }
      ],
      "added_tests": [
        {
          "pkg": "./",
          "run": "TestLossyOracleFixturesOtherEntryPoints"
        }
      ],
      "expect": {
        "added": "killed",
        "existing": "survived"
      }
    },
    {
      "id": "irreversible-round-half-up",
      "codec": "decoder",
      "description": "A reconstructed sample that is an exact half is rounded upward (floor(v + 0.5)) and not to even, as the tile decoder did until this branch",
      "spec": "ISO/IEC 15444-1 E.1.1 reconstructs a nonzero index at the center of its bin, (|q| + 1/2)*step. With a step size of one and no wavelet levels, which is what `opj_compress -I -n 1` writes, every nonzero sample is then an exact half, and the rule for halves decides half the image: floor(v + 0.5) sends every positive one up and leaves every negative one alone. Against OpenJPEG's own decode of such a file, 599 of 1200 samples differed and the mean signed difference was +0.50. OpenJPEG rounds with lrintf, half to even, and the difference is then zero; OpenJPH rounds a half away from zero, so the two references differ from each other there, but neither has a signed bias. With one or more wavelet levels an exact half all but never occurs and the rules agree, which is why every other test passes either way.",
      "symmetric": false,
      "edits": [
        {
          "file": "internal/tcd/tcd.go",
          "count": 1,
          "old": "\treturn int32(math.RoundToEven(v))",
          "new": "\treturn int32(math.Floor(v + 0.5))"
        }
      ],
      "existing_tests": [
        {
          "pkg": "./",
          "run": "TestIrreversibleRoundTripWithinBound"
        },
        {
          "pkg": "./internal/tcd",
          "run": "TestApplyInverseDWT97"
        }
      ],
      "added_tests": [
        {
          "pkg": "./",
          "run": "TestLossyOracleFixturesDecode"
        }
      ],
      "expect": {
        "added": "killed",
        "existing": "survived"
      }
    },
    {
      "id": "ict-forward-rounds-before-wavelet",
      "codec": "quant",
      "description": "The forward ICT's output is rounded to integers before the 9/7 transform reads it, as it was until this branch",
      "spec": "ISO/IEC 15444-1 G.2 and Annex F: the irreversible color transform and the 9/7 wavelet are both defined on real values, and nothing between them calls for an integer. Rounding there puts up to half a count of error into each of Y, Cb and Cr before any quantization, which no step size can then remove and no QCD-derived bound accounts for. At Quality 100, where a gray image decodes exactly through OpenJPEG, an RGB one came back with a mean absolute error of 0.32 counts. The step sizes are unchanged by the mutation, so the bound test cannot see it; the mean error at Quality 100 can, and so can the recomputation of the indices.",
      "symmetric": false,
      "edits": [
        {
          "file": "encoder.go",
          "count": 1,
          "old": "\t\t\tmct.ForwardICT(e.ictData[0], e.ictData[1], e.ictData[2])\n",
          "new": "\t\t\tmct.ForwardICT(e.ictData[0], e.ictData[1], e.ictData[2])\n\t\t\tfor c := range e.ictData {\n\t\t\t\tfor i, v := range e.ictData[c] {\n\t\t\t\t\te.ictData[c][i] = math.Round(v)\n\t\t\t\t}\n\t\t\t}\n"
        }
      ],
      "existing_tests": [
        {
          "pkg": "./",
          "run": "TestDecode_RGBLossy"
        },
        {
          "pkg": "./",
          "run": "TestIrreversibleRoundTripWithinBound"
        }
      ],
      "added_tests": [
        {
          "pkg": "./",
          "run": "TestLossyTiledRoundTripWithinQCDBound"
        },
        {
          "pkg": "./",
          "run": "TestLossyTiledIndicesAreQuantizedWithQCDSteps"
        }
      ],
      "expect": {
        "added": "killed",
        "existing": "survived"
      }
    }
```

## 4. README.md, ROADMAP.md and the other shared documents

`main` moved four times while this branch was open, and several statements now
on it describe as open what this branch closes. None of these files was edited
here. By file, as they read on `main` at `c5587fd`:

- **README.md**
  - The check counts: the opening paragraph says 169 and "What these
    measurements cover" says 308. The gate reports 317 on `main` and 380 with
    section 2 in place.
  - Interoperability table, "Part 1 read": "Two 9/7 cases are outside one
    count and are not in the gate: with the color transform, and in tiles away
    from the image origin." Both are within one count now, and section 2 gates
    both.
  - Interoperability table, the two write rows, and the opening sentence: they
    say the references decode this library's output "to the exact source
    samples ... tiled and untiled ... 5/3 and 9/7". Until this branch no check
    combined tiles with 9/7, and the combination was wrong. With section 2 it
    is measured, and what is measured for 9/7 is "inside the bound the file's
    own QCD implies", exact only at Quality 100 for 8-bit samples.
  - "HTJ2K read" says "exactly". For an irreversible codestream the measured
    statement is "within one count of the reference's own decode, on under 1%
    of samples"; section 5 says why it is not zero.
- **ROADMAP.md**
  - "Two irreversible cases are outside one count for reasons that are not
    truncation, and each has a fixture waiting for its fix": both are fixed
    and both fixtures now hold the decoder to one count.
  - Subsampling: "4:2:0, 4:2:2, 4:1:1, tiled and lossy are gated". Tiled and
    lossy were gated separately. Section 2 adds the two rows that gate them
    together (`420_lossy_tiled20`, `422_lossy_tiled13`); on `main` OpenJPEG
    decodes both with every component wrong.
- **CHANGELOG.md**, the truncated-pass entry under [Unreleased]: "Two cases
  stay outside one count ... Both are listed in the test's
  `truncKnownShortfalls`". That list is empty after this branch, which removed
  both entries as the test demands once the fixtures pass
  (`truncated_passes_test.go`, and `testdata/truncated/README.md` updated to
  match).
- **design/PLAN-test-rigor.md**
  - Defect table: 8 (lossy encode with tiles), 9 (lossy tiled files from
    OpenJPEG) and 14 (inverse ICT rounds negatives toward zero) are fixed.
  - Step A3's "done when" is met once section 2 is in the gate. Step A5's
    rounding half is done, by the route A5 itself names: the components reach
    the color transform unrounded. Its sYCC half is untouched.
  - "Two fixtures wait in `truncKnownShortfalls` ... for A3 and A5": none do.
  - "Eight tests hold the standard's expectation ... skipped as `DEFECT`":
    seven. `TestDequantize_OddOrigin` passes, and its `knownDefect` call is
    removed, as the helper's comment asks.
  - Unreachable code: six more functions in `internal/codestream`, reachable
    until this branch and now listed in `scripts/deadcode-known.txt` as marked
    for deletion; see section 6.
- **PROGRESS.md** lists this branch as open for two things: lossy coding with
  tiles, and "the lossless encoder's QCD exponents, which can corrupt
  full-range 16-bit data" (defect 27 in the plan). The first is done. The
  second was not in this branch's brief and nothing here touches it.

The ISO conformance count does not change: 5 of 23 class 1 codestreams before
and after, and `TestISOConformanceClass1`'s known-failure list is still exact.
Two of the peak errors that list quotes move, and this branch restates them
there: `p0_04` from 19923 to 19924 and `p1_05` from 14769 to 24584. Both files
fail for features that are not applied at all (`p1_05` carries PPM and
code-block style 0x19), so the figures are the size of the damage and not a
measure of anything this branch touched.

## 5. What was measured about the reference tools

Four things, each of which shaped a fixture or a gate row. None is a defect in
this library, and each is stated with the measurement that says so.

1. **OpenJPEG 2.5.4 writes a damaged irreversible codestream for a tile grid in
   which some tile has no samples at the coarsest resolution.**
   `opj_compress -I -n 6 -t 40,40` on a 96x64 image decodes, by
   `opj_decompress`, 61 counts from the source with 3242 of 6144 samples
   different; `-n 4 -t 23,19` gives 84; `-t 96,9` gives 64 at 2 to 4
   resolutions. This library decodes each of those files to within one count
   of what `opj_decompress` decodes (at most 4 samples of 6144 differ), and its
   own encodes of the same grids decode exactly through OpenJPEG and OpenJPH at
   Quality 100, so the damage is in what `opj_compress` wrote. `testdata/lossy/regen.sh` and the gate's
   read rows both run the reference's round trip as a control and reject such a
   fixture; the first set of fixtures for this branch included one before the
   control was added.
2. **OpenJPEG 2.5.4 does not decode a 16-bit irreversible codestream to within
   a count.** On a 16-bit HT codestream from OpenJPH, `ojph_expand` and this
   library agree on every sample (or all but 4 of 1200 when tiled) and are
   within one count of the source; `opj_decompress` differs from both on about
   60% of samples, by up to 3. The same holds for OpenJPEG's own 16-bit Part 1
   files: its decode is up to 3 counts from the source where this library's
   decode of the same bytes is within 1. So the 16-bit read fixtures and gate
   rows come from OpenJPH. The truncated-pass work that landed on `main`
   meanwhile measured the same thing on its own fixture and widened that
   fixture's bound to 3 for it (`truncOracleBound`), attributing it to
   OpenJPEG's 32-bit floats. Neither measurement traces it to a line of
   OpenJPEG.
3. **The two references round an exact half differently.** OpenJPEG rounds to
   even (`lrintf`); OpenJPH rounds away from zero. On a codestream with no
   wavelet levels and a unit step, where every nonzero sample is an exact half,
   they differ from each other on 557 of 1200 samples. This library now follows
   OpenJPEG. Following OpenJPH instead is `math.Round` in place of
   `math.RoundToEven` in `tcd.RoundSample`; either removes the signed bias the
   previous rule had, and neither can match both tools.
4. **`ojph_expand` writes a four-component image only as TIFF**, so 16-bit RGBA
   through OpenJPH was checked by hand (45 tiled configurations, each read by
   both tools, all inside the QCD bound) and is not in the gate block, which
   reads PGM and PPM.

## 6. Not done

- `ProgressiveDecoder.Reconstruct` cannot reconstruct at full resolution a
  codestream in which some tile has an empty resolution: `bestReduction` reads
  the absence of a packet there as "not received yet". It predates this branch
  and is unrelated to quantization; one fixture
  (`ojph_gray16_40x30_t19x13.j2c`) is excluded from the progressive check for
  it.
- The tile decoder's dequantizer still reads QCD for every component. QCC is
  parsed into `Header.ComponentQuantization` and not applied. Untouched.
- `tcd.TileEncoder`, which nothing calls, and the band rectangles `initBand`
  builds, which `InitTile` fills in and nothing on the decode path reads,
  still carry origin-zero geometry and, in the encoder's case, a rounding of
  their own.
- `codestream.ForEachSubband`, `BandDims`, `SubbandOffset`, `SubbandDims`,
  `ResolutionDims` and `BandTypeOf` have no caller outside tests after this
  branch: they were reachable only through the two origin-zero walks it
  replaced, and `scripts/deadcode.sh` reports exactly those six. They are not
  deleted here. Deleting them takes the root package's `bandDims` and
  `computeSubbandOffset` with them, which call two of them and are already on
  the list, and seven of the audit's tests in
  `internal/codestream/subband_spec_test.go`, which exist for them; that is a
  removal for whoever owns the list to stage. This branch adds the six to
  `scripts/deadcode-known.txt` as `delete`, which the gate accepts and a
  release does not, and says so in `ForEachSubband`'s comment. The hand-worked
  origin-zero cases in those tests carry over unchanged to
  `ForEachSubbandAt(0, 0, w, h, ...)` if they are wanted.
- `colorspace.go`'s `clampToInt32` still converts with `int32(v + 0.5)`. It
  clamps to a range that starts at zero first, so the value is never negative
  there and the truncation the inverse ICT suffered from cannot occur.
- Defect 27, the lossless encoder's QCD exponents, which `PROGRESS.md` lists
  under this branch. Not in the brief, not started.
- `PROGRESS.md` was left alone for the same reason as the files above. For its
  entry: tiled irreversible coding is corrected in both directions and the
  inverse ICT is rounded once, to nearest; the branch was opened from `main` at
  e943d2c and rebased four times as `main` moved, last onto c5587fd.
