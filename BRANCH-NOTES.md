# Branch notes: fix/truncated-passes

What this branch would have put in `CHANGELOG.md`, `scripts/validate.sh`,
`scripts/mutation/mutations.json`, `README.md` and `ROADMAP.md`, which it does
not edit because other branches are editing them. Fold each section into its
file when the branch lands, then delete this file.

Everything quoted as measured was measured on this machine with OpenJPEG 2.5.4
on the branch as committed, rebased onto `main` at 32eafda.

## What landed

A Part 1 code-block that holds fewer coding passes than its bit-planes allow is
decoded as far as its passes go and no further, and a coefficient left short of
its last bit-plane is reconstructed at the midpoint of what it could be. Three
routes reach the block decoder and all three are held to OpenJPEG's own decode:

| route                                             | change                                                                                   |
| ------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| a codestream written with truncated passes        | `decodeStandardTileData` passes each block's pass count to `T1.DecodePasses`               |
| `Config.QualityLayers = k`                        | only the passes of the first k layers are counted                                          |
| `ProgressiveDecoder`                              | a precinct's packets are read together in layer order, and decoded to the passes they hold |

## Before merging

- **`internal/tcd/tcd.go`, `dequantize`.** This branch adds four lines to its
  inner loop: an index marked in `TileComponent.Truncated` gets no half step.
  `fix/lossy-tiles` works in the same function. Whatever it does to the
  subband walk, the `half` variable and its use in both arms of the switch
  have to survive; `TestDequantizeLeavesATruncatedIndexAtItsMidpoint` fails if
  they do not.
- **`conformance_iso_test.go`.** Ten entries of `isoKnownFailures` have a new
  peak error and nothing else changed: p0_04, p0_05, p0_07, p0_08, p1_01,
  p1_02, p1_03, p1_04, p1_05, p1_06. Where `fix/refuse-undecoded` turns one
  of these lines into a "refused" entry, take that line and drop this one.
- **Two ratchet entries will trip when other fixes land**, by design.
  `truncKnownShortfalls` in `truncated_passes_test.go` lists `g8_i_t48x32_r8`
  (defect 9, irreversible tiles away from the origin) and `rgb8_i_r12` (defect
  14, the inverse color transform's rounding). When either defect is fixed,
  `TestTruncatedPasses*` fails with "remove ... from truncKnownShortfalls";
  remove the entry and the fixture then holds that code to one count.
  Fixing defect 14 by changing `int32(v + 0.5)` to a floor is not enough to
  clear it. Tried in `decoder.go` and then put back, that change left 26
  of this fixture's 4608 samples two counts from OpenJPEG, and 15 for the
  same source with every pass kept, because the components are rounded to
  integers before the transform as well as after it.
- **`TileDecoder.DecodeCodeBlock`** now calls `DecodePasses` with the full
  count, because `T1.Decode` is defined in a test file only. The function is
  on the plan's deletion list; if it has gone, drop this hunk.

## CHANGELOG.md, under `[Unreleased]`

### Fixed

- **A code-block holding fewer coding passes than its bit-planes allow was
  decoded as if every pass were present.** That is the normal state of a lossy
  JPEG 2000 file: a rate or quality target makes the encoder discard the
  trailing passes of most code-blocks, so most lossy files anyone else wrote
  decoded to the wrong samples with a nil error. The packet headers give each
  block's pass count (ISO/IEC 15444-1 Table B.4), and the decoder read it only
  to size the length field that follows. The block decoder then ran three
  passes on every bit-plane down to the last and took the arithmetic decoder's
  end-of-data fill for coded decisions. On a 96x64 8-bit image written by
  OpenJPEG 2.5.4 with `opj_compress -I -r 10`, 5660 of 6144 samples differed
  from OpenJPEG's own decode, 4692 of them by more than one count; on a
  reversible `-r 12` file, 5890; on the signed 12-bit `-I -r 4` file under
  `testdata/int16`, 467 of 480 were more than one count away, by up to 382.

  The block decoder now takes the pass count (`T1.DecodePasses`) and stops
  there, and a coefficient whose low bit-planes were not decoded is
  reconstructed at the midpoint of the interval they leave open, not at its
  lower edge (E.1.1.2 with r = 1/2, which is what OpenJPEG does).
  `Config.QualityLayers = k` counts the passes of the first k layers and no
  others. A reversible file now decodes to exactly what OpenJPEG decodes,
  truncated or not, whole and at every layer count (`opj_decompress -l k`); an
  irreversible one to within one count, the difference between OpenJPEG's
  32-bit floats and this library's 64-bit. A lossless file was never affected:
  the only passes it lacks are ones that code nothing.

  Two cases stay outside one count for reasons that are not truncation and are
  present with every pass kept: an irreversible file with the color transform
  (435 of 4608 samples, by up to 3) and irreversible tiles away from the image
  origin. Both are listed in `truncKnownShortfalls`, which fails the test when
  either is fixed until its entry is removed.

  The layer tests decoded this library's own files and asked only that the
  error shrink from one layer count to the next, which noise in the low
  bit-planes still does. Seven of the eight mutations below pass the whole
  suite as it stood. `TestTruncatedPassesMatchOpenJPEG` and
  `TestTruncatedPassesThroughDecodeConfig` hold fourteen OpenJPEG-written
  files under `testdata/truncated` to OpenJPEG's decode of each, whole and at
  every layer count; `TestT1DecodePassesStopsAtEveryPass` decodes every prefix
  of an OpenJPEG-written code-block and checks each coefficient against what
  Annex D says those passes can have coded; `TestPassScheduleAnnexD` writes
  the pass schedule out.
- **`ProgressiveDecoder` read the packet of every quality layer as if it were
  the first, and decoded every pass of every block it named.** Fed all
  eighteen packets of an 8-bit three-layer file from OpenJPEG it reconstructed
  6137 of 6144 samples more than one count from OpenJPEG's decode, by up to
  215. A precinct's packets are now decoded together in layer order, as far as
  they have arrived without a gap, and each block as far as their passes go.
  Feeding the packets of the first k layers reconstructs what
  `opj_decompress -l k` does, exactly for a reversible file and within one
  count for an irreversible one
  (`TestTruncatedPassesThroughProgressiveDecoder`).

### Added

- **`scripts/pgxcmp`** decodes a codestream through `DecodeFloatConfig`, whole
  or limited to its first quality layers, and compares every component at its
  own precision and sign with the PGX files `opj_decompress` writes, within a
  tolerance. `decodecmp` counts samples that are not equal, which is the wrong
  question for a lossy file, and reads through `image.Image`, which scales a
  12-bit sample to 16 bits and has no signed sample.

## scripts/validate.sh

### A new block of read checks

Place it beside the "image offset" check and indent it to match. It needs
`have`, `gap`, `pass`, `fail`, `cmp_raster` and `$WORK`, all of which the gate
already defines. Run as written here through those definitions it gives 12
checks, 0 failures and 0 gaps on this branch with `STRICT=1`, and 12 failures
on `main` at 32eafda, in a few seconds.

```bash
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
		if [ -n "$bad" ]; then
			fail "read truncated $name ($geom $xf $target): not within $tol of OpenJPEG's decode; $bad (beyond, peak, differing, samples)"
		elif [ "$tol" = 0 ]; then
			pass "read truncated $name ($geom $xf $target): equal to OpenJPEG's decode of its own file, whole and at each of $layers layer counts"
		else
			pass "read truncated $name ($geom $xf $target): within $tol of OpenJPEG's decode of its own file, whole and at each of $layers layer counts (samples differing:$detail )"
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
```

### A comment the fix makes untrue

The "Quality layers in the read direction" check says it does not assert that
"our reconstruction equals OpenJPEG's at every layer count — reconstructing a
coefficient whose low bits were not transmitted is implementation-defined, and
the two libraries choose differently". They no longer differ, and what made
them differ was never the reconstruction point: this decoder ran passes the
codestream did not hold. The check itself still passes and is worth keeping
for its monotone test; its numbers are now OpenJPEG's own at every layer count
(mean squared error 1293.764, 758.604, 188.247, 0, 0, where it used to print
1240.247, 883.453, 344.163, 0, 0). Suggested wording:

```bash
	# The write direction above asserts the mirror of this. Agreement with
	# OpenJPEG at every layer count is asserted by the truncated-pass checks
	# below; what is asserted here are three properties that agreement alone
	# does not show: each further layer improves the result, the image is
	# complete at every layer count rather than partial, and decoding every
	# layer is exact.
```

### Found while writing the block, not changed

`validate.sh` calls `skip` in five places and never defines it. Where
`opj_compress`, `opj_decompress` or `ojph_compress` is missing those checks
print "skip: command not found" and count as neither a gap nor a failure, so
`STRICT=1` does not see them. The block above uses `gap`.

## scripts/mutation/mutations.json

Eight entries, to append to `mutations`. Each was applied and run with
`scripts/mutation/run.py` on this branch: every `existing` test survives and
every `added` test kills, exit status 0. Beyond the tests each entry lists, the
whole suite without this branch's tests was run under each mutation: seven
pass it unnoticed, and `t1-truncated-lower-edge` is noticed by one test,
`TestDecodeInt16SaturatesAtTheDeclaredDepth`, which needs the overshoot the
midpoint produces to reach both ends of the range.

```json
[
  {
    "id": "t1-decode-every-pass",
    "codec": "T1",
    "description": "The tile decoder runs every coding pass of every code-block whatever the packet headers say, as it did until this fix",
    "spec": "ISO/IEC 15444-1 B.10.6 and Table B.4: each packet header gives the number of coding passes a code-block contributes to that layer, and Annex D codes one cleanup pass for the most significant bit-plane and three passes for each plane below, so the passes a codestream holds for a block stop wherever the encoder's rate control stopped. Decoding past them reads the arithmetic decoder's end-of-data fill as coded decisions. Measured on OpenJPEG 2.5.4's own output: 4692 of 6144 samples of an 8-bit image written with 'opj_compress -I -r 10' came back more than one count from OpenJPEG's decode. The pre-existing layer tests decode only this library's own files and ask for an error that shrinks from one layer to the next, which noise in the low bit-planes still does.",
    "symmetric": false,
    "edits": [
      {
        "file": "t2_packets.go",
        "count": 1,
        "old": "t1.DecodePasses(cb.data, numbps, cb.numPasses, bg.bandType)",
        "new": "t1.DecodePasses(cb.data, numbps, entropy.NumPasses(numbps), bg.bandType)"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestMultiLayer_ProgressiveQuality"
      },
      {
        "pkg": "./",
        "run": "TestMultiLayer_LosslessMultiLayer"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestTruncatedPassesMatchOpenJPEG"
      },
      {
        "pkg": "./",
        "run": "TestTruncatedPassesThroughDecodeConfig"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "t1-truncated-lower-edge",
    "codec": "T1",
    "description": "A coefficient whose low bit-planes were not decoded is reconstructed at the lower edge of its interval instead of the midpoint",
    "spec": "ISO/IEC 15444-1 E.1.1.2: a coefficient with Mb - Nb undecoded bit-planes is reconstructed at (q + r 2^(Mb-Nb)) step sizes with 0 <= r < 1, and r = 1/2 is the midpoint OpenJPEG takes (the 'oneplushalf' and 'poshalf' of opj_t1_dec_sigpass_step and opj_t1_dec_refpass_step in t1.c). The lower edge, r = 0, biases every truncated coefficient towards zero by half its interval. A block decoded in full has no interval left, so every test of a lossless or untruncated file is blind to which is chosen.",
    "symmetric": false,
    "edits": [
      {
        "file": "internal/entropy/t1.go",
        "count": 1,
        "old": "\t\tm := int32(u >> 1)",
        "new": "\t\tm := int32((u & (u - 1)) >> 1)"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/entropy",
        "run": "TestT1DecodeOpenJPEGBlock|TestT1DecodeOpenJPEGBands"
      },
      {
        "pkg": "./",
        "run": "TestMultiLayer_ProgressiveQuality"
      }
    ],
    "added_tests": [
      {
        "pkg": "./internal/entropy",
        "run": "TestT1DecodePassesStopsAtEveryPass"
      },
      {
        "pkg": "./",
        "run": "TestTruncatedPassesMatchOpenJPEG"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "t2-dropped-layers-count-passes",
    "codec": "T2",
    "description": "A decode limited to the first quality layers still counts the coding passes of the layers it dropped",
    "spec": "ISO/IEC 15444-1 B.10.6: the pass count in a packet header belongs to that packet's contribution. A decoder that keeps the bytes of the first k layers holds the passes of those k layers and no others; counting the passes of the layers it discarded sends the block decoder past the end of the bytes it kept, which is the truncated-pass defect again by another route. The reference is 'opj_decompress -l k' on a file OpenJPEG wrote.",
    "symmetric": false,
    "edits": [
      {
        "file": "t2_packets.go",
        "count": 1,
        "old": "if keep {\n\t\t\t\t\tcb.numPasses += passes",
        "new": "{\n\t\t\t\t\tcb.numPasses += passes"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestMultiLayer_ProgressiveQuality"
      },
      {
        "pkg": "./",
        "run": "TestMultiLayer_DecodeAllLayers"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestTruncatedPassesMatchOpenJPEG"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "t2-quality-limit-one-layer-short",
    "codec": "T2",
    "description": "A decode limited to k quality layers, k above one, drops the contributions of the last of them and decodes k-1",
    "spec": "ISO/IEC 15444-1 B.8: a code-block's coded data is the concatenation of its contributions to the layers decoded, so Config.QualityLayers = k is the first k of them, which is what 'opj_decompress -l k' returns. The December 2026 test audit planted a dropped last layer and no test noticed. The layer tests ask that the error shrinks from one layer count to the next, and it still does when every count is one layer short; TestAuditFirstLayerIsNotEmpty, added since, notices only a first layer that decodes to nothing, which this leaves alone.",
    "symmetric": false,
    "edits": [
      {
        "file": "t2_packets.go",
        "count": 1,
        "old": "keep := qualityLimit <= 0 || layer < qualityLimit",
        "new": "keep := qualityLimit <= 0 || layer < max(qualityLimit-1, 1)"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestMultiLayer_DecodeAllLayers"
      },
      {
        "pkg": "./",
        "run": "TestMultiLayer_ProgressiveQuality"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestTruncatedPassesMatchOpenJPEG"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "tcd-half-step-added-twice",
    "codec": "quantization",
    "description": "Dequantization adds its half step to an index the block decoder already placed at the midpoint of its interval",
    "spec": "ISO/IEC 15444-1 E.1.1.2: an index with n undecoded bit-planes stands for 2^n steps and its midpoint is a whole number of steps above its decoded bits, so it is reconstructed at exactly that many steps; only an index decoded to its last plane takes (q + 1/2) steps. Adding the half step to both puts every truncated coefficient half a step off center, away from zero. OpenJPEG carries one fractional bit through its block decoder and multiplies by half the step size (opj_t1_clbl_decode_processor), which is the same rule.",
    "symmetric": false,
    "edits": [
      {
        "file": "internal/tcd/tcd.go",
        "count": 1,
        "old": "\t\t\t\t\thalf = 0\n",
        "new": "\t\t\t\t\thalf = 0.5\n"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestMultiLayer_ProgressiveQuality"
      }
    ],
    "added_tests": [
      {
        "pkg": "./internal/tcd",
        "run": "TestDequantizeLeavesATruncatedIndexAtItsMidpoint"
      },
      {
        "pkg": "./",
        "run": "TestTruncatedPassesMatchOpenJPEG"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "t2-truncation-not-marked",
    "codec": "T2",
    "description": "The tile decoder does not tell the dequantizer which coefficients were cut short",
    "spec": "As tcd-half-step-added-twice, one step earlier: the block decoder reports which coefficients already hold their midpoint and the tile decoder has to carry that to the tile-component, or dequantization adds the half step to all of them.",
    "symmetric": false,
    "edits": [
      {
        "file": "t2_packets.go",
        "count": 1,
        "old": "tc.MarkTruncated(dy*tcW + dx)",
        "new": "_ = dy*tcW + dx"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestMultiLayer_ProgressiveQuality"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestTruncatedPassesMatchOpenJPEG"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "progressive-decode-every-pass",
    "codec": "T1",
    "description": "ProgressiveDecoder runs every coding pass of every code-block whatever the packets it was fed say",
    "spec": "As t1-decode-every-pass, through the other caller of the block decoder. ProgressiveDecoder decodes whatever packets have arrived, so a block short of its passes is its ordinary case and not only a property of the file.",
    "symmetric": false,
    "edits": [
      {
        "file": "progressive.go",
        "count": 1,
        "old": "t1.DecodePasses(cb.data, numbps, cb.numPasses, bg.bandType)",
        "new": "t1.DecodePasses(cb.data, numbps, entropy.NumPasses(numbps), bg.bandType)"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoder_IncrementalQuality"
      },
      {
        "pkg": "./",
        "run": "TestProgressiveDecoder_FullFeed$"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestTruncatedPassesThroughProgressiveDecoder"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "progressive-every-packet-first-layer",
    "codec": "T2",
    "description": "ProgressiveDecoder reads the packet of every quality layer as if it were the first",
    "spec": "ISO/IEC 15444-1 B.10: a packet header is read against state the earlier layers of its precinct left behind. A code-block's first inclusion is coded in a tag tree against the layer index (B.10.4), later inclusions in one bit, and Lblock (B.10.7.1) and the pass count carry over. Read as a first layer, every packet after the first names the wrong blocks and lengths. The pre-existing tests feed single-layer codestreams, where every packet is a first layer.",
    "symmetric": false,
    "edits": [
      {
        "file": "progressive.go",
        "count": 1,
        "old": "readPacket(r, bands, layer, true)",
        "new": "readPacket(r, bands, layer*0, true)"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoder_IncrementalQuality"
      },
      {
        "pkg": "./",
        "run": "TestProgressiveDecoder_FullFeed$"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestTruncatedPassesThroughProgressiveDecoder"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  }
]
```

## README.md

- The interoperability table says of Part 1 read: "**Conforming.** We decode
  OpenJPEG's codestreams exactly, including tiled streams and SOP/EPH packet
  markers". That was measured on lossless files only. What is now measured:
  lossless and rate- or quality-limited reversible files decode exactly as
  OpenJPEG decodes them, whole and at every layer count; irreversible ones
  within one count, at 8 and 12 bits, signed and unsigned, with one or three
  components. Not within one count: irreversible with the color transform,
  and irreversible tiles.
- "`scripts/validate.sh` runs 169 external checks" grows by the twelve above.
- The matrix sentence can add rate- and quality-limited files and decoding a
  prefix of the quality layers.

## ROADMAP.md

- "Multiple quality layers", reading: the figures "1240, 883, 344, 0, 0"
  become 1294, 759, 188, 0, 0, which are OpenJPEG's own.
- The paragraph after it, "What is deliberately not asserted is that the two
  agree at intermediate layer counts. Reconstructing a coefficient whose low
  bits were never transmitted is implementation-defined, and the two libraries
  choose differently", is no longer true and can go. The two agree at every
  layer count, and that is now asserted. What is a decoder's choice is the
  reconstruction parameter r of E.1.1.2; this library takes 1/2, as OpenJPEG
  does, and the tests would need a wider bound for any other value.
- "HT refinement passes (SPP/MRP)": see below for what the HT path does with
  a pass count above one.

## design/PLAN-test-rigor.md and PROGRESS.md

Not edited here, for the same reason as the files above.

- Defect 26, "A code-block carrying fewer coding passes than its bit-planes is
  decoded in full": fixed.
- Defect 29, "`ProgressiveDecoder.Reconstruct` walks its packets in map order
  ... repeatable; not yet right": right now for the case it names. A
  three-layer file reconstructs what OpenJPEG decodes at every layer prefix.
- Defect 9 and defect 14 each have a fixture waiting in
  `truncKnownShortfalls`.
- `PROGRESS.md`: the `fix/truncated-passes` entry can be ticked and closed
  with the merge commit.

## The HT block decoder and the pass count

Read from the source, not run: no tool here writes an HT code-block with more
than one pass (`ojph_compress` writes cleanup-only blocks and OpenJPEG does not
encode HT), which is the ROADMAP's own reason for holding SPP/MRP.

- The HT path ignores the pass count entirely. `htDec.Decode(cb.data, ...)`
  takes all of a block's bytes as one cleanup segment.
- A pass count of one, the cleanup pass alone, is what it handles, and that is
  every HT file the gate has.
- A pass count of two or three is not handled, at two levels. `readPacket`
  reads one length per contribution; an HT block's cleanup pass and its
  refinement passes are separate codeword segments with a length each (compare
  `opj_t2_read_packet_header` in OpenJPEG's `t2.c`, which reads one length for
  the first pass and another for the rest when `J2K_CCP_CBLKSTY_HT` is set).
  So the second length is taken for the next block's inclusion bits and the
  rest of the packet is read against the wrong grid. And if the lengths were
  read, the concatenated bytes would still go to `Decode`, which looks for
  Scup in the last two bytes of what is now the refinement segment.
  `HTDecoder.DecodeSegments` takes an Lcup and decodes SPP and MRP, and nothing
  calls it with one.
- This is not the defect fixed here. That one decoded passes the codestream
  did not hold; this one cannot find passes the codestream does hold. It
  belongs with the branch that refuses what the decoder does not apply: an HT
  contribution of more than one pass can be refused by name where
  `readNumPasses` returns.
