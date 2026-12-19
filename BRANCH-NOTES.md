# Branch notes: fix/refuse-undecoded

What this branch would add to the files it was asked not to touch
(`CHANGELOG.md`, `scripts/validate.sh`, `scripts/mutation/mutations.json`,
`README.md`, `ROADMAP.md`), ready to paste. Everything below was run on this
branch; the gate block and the mutation entries were executed as written.

## CHANGELOG.md, under [Unreleased]

### Added

- **`ErrUnsupportedFeature`: the decoder says what it cannot read.** A
  well-formed codestream that uses a part of ISO/IEC 15444-1 or 15444-15 this
  decoder does not implement is now refused with an error that wraps
  `ErrUnsupportedFeature` and names the feature, for example
  `jpeg2000: code-block style 0x04: termination on each coding pass (0x04) is
  not supported`. Every entry point that returns samples does it before the
  first tile is decoded: `Decode`, `DecodeConfig`, `DecodeConfigCost`,
  `DecodeFloat`, `DecodeFloatConfig`, `DecodeHalf`, `DecodeHalfConfig` and both
  `ProgressiveDecoder` constructors. `BuildPacketIndex` and `ExtractPackets`
  refuse the features that move packets and index the rest. `DecodeMetadata`
  refuses nothing: the header of such a file is read correctly. Until now each
  of these features was parsed, ignored, and decoded to samples off by
  thousands with a nil error; thirteen of the 23 ISO/IEC 15444-4 class 1
  conformance codestreams did that.
- **Code-block styles reset, vertically causal context and segmentation
  symbols are decoded** (Table A.19 bits 0x02, 0x08, 0x20), and predictable
  termination (0x10) is accepted as needing nothing from a decoder. The block
  decoder was never told the style. `opj_compress -M 2`, `-M 8` and `-M 32`
  each decoded with about 6110 of 6144 samples wrong; they and their
  combinations are now exact on 787 OpenJPEG fixtures across ten images.
- **POC is applied**, in the main header and in tile-part headers, including
  progressions that overlap (A.6.6, B.12.2). The parser stored the marker and
  the packet walk read the COD's order regardless: a three-component
  `opj_compress -POC` file decoded with 18302 of 18432 samples wrong.
  `BuildPacketIndex` follows it too.
- **QCD and QCC in a tile-part header are applied to their tile** (A.6.4,
  A.6.5). Conformance file p1_04 gives each of its 64 tiles its own QCD.
- **A COC or QCC that is in force for every component is used.** One on the
  only component of an image, or the same one on all of them, replaces the COD
  or QCD (A.6.2, A.6.5); the decoder read the default it replaced.

### Changed

- **Refused by name instead of decoded wrongly:** selective arithmetic coding
  bypass and termination on each coding pass (code-block style 0x01, 0x04); HT
  mixed with Part 1 code-blocks (style bit 7); components whose coding styles or quantization differ (COC,
  QCC); PPM and PPT; scalar derived quantization with at least one
  decomposition level; a region of interest whose code-blocks carry bit-planes
  below the shift (RGN); a COD or COC in a tile-part header that changes the
  tile's coding style; an HT code-block with refinement passes. `Decode`
  additionally refuses components of different precisions, which
  `image.Image` cannot hold and `DecodeFloat` returns as they are.
  `ProgressiveDecoder` additionally refuses subsampled components and
  coefficients wider than 32 bits (binary32), which `Reconstruct` returned as
  garbage.
- **An RGN marker over a codestream that holds nothing below its shift still
  decodes**, exactly, as it always has. That is what `opj_compress -ROI`
  writes, and decoding such a code-block as if the marker were absent is what
  the standard asks for; `checkROIBlock` gives the argument.
- A POC whose progressions would revisit more packets than its tile's data
  could hold is an error rather than a long walk.

### Fixed

- **The block coder is chosen by the code-block style, not by the CAP marker
  segment.** CAP says a codestream may hold HT code-blocks; bit 6 of the style
  says a tile-component's are. The decoder took either as HT, so a Part 1
  codestream carrying a CAP segment had its MQ codewords run through the HT
  decoder: an `opj_compress` file given one decoded with more than 1900 of 1920
  samples wrong and no error. It now decodes exactly, as `opj_decompress` reads
  it. This library's own HT output sets both and is unaffected.
- **Reserved markers 0xFF30 to 0xFF3F are two bytes** (A.1). The parser read a
  segment length after one. Conformance file p0_02 was refused for running off
  the end of the file, and one in a tile-part header made the tile vanish:
  6117 of 6144 samples wrong, no error.
- **A COC carrying precinct sizes read two bytes of the next marker segment as
  two more** (Table A.22). Conformance file p1_07 was refused for it. Four
  parser tests had been written to the wrong arithmetic and are corrected.
- **A POC whose ranges end past the image is valid** (A.6.6: REpoc to 33, CEpoc
  to 255). `Validate` refused three conformance files as invalid headers.
- **RPCL walks image positions** (B.12.1.3) rather than the precinct index.
  With components on different grids the two differ: `opj_compress -p RPCL`
  with a precinct partition on 4:2:0 planes decoded with two thirds of every
  component wrong and no error.
- **Step sizes are relative to their own component's bit depth** (Equation
  E-3), not the widest component's. Irreversible codestreams whose components
  differ in depth decoded the narrower ones scaled by a power of two.
- **`ProgressiveDecoder` reads a precinct's packets in layer order** and places
  code-blocks clipped to a narrow precinct (B.10, B.7). Fed every packet of a
  three-layer codestream, or of one whose precincts are narrower than its
  code-blocks, it reconstructed nearly every sample wrong.
- An unknown marker is named by its number in the error; every one was
  printed as `0x554E4B4E4F574E`, the bytes of "UNKNOWN".
- **ISO/IEC 15444-4 class 1 conformance: 8 of 23 decode within the limits, up
  from 5** (p0_07, p0_11 and p1_04 are new), and the other 15 are refused by
  name. None decodes to wrong samples. `TestISOConformanceClass1` now holds
  every listed file to an `ErrUnsupportedFeature` error and its entry to
  quoting it.

## scripts/validate.sh

One block, written with the gate's own helpers (`pass`, `fail`, `gap`, `have`,
`cmp_raster`, `$WORK`). It goes inside the `go test ./...` success branch with
the other OpenJPEG rows, for example after the precinct rows. Run standalone
against this branch with those helpers it reports 23 checks and 0 failures.

The existing RGN row needs no change and still passes: an `opj_compress -ROI`
file decodes as before. Its text could now say that a region the encoder
really shifted is refused by name rather than decoded unscaled.

```bash
	# ---- codestream features: decoded exactly, or refused by name ------------
	#
	# A codestream may use a good deal an encoder rarely chooses, and for each
	# such feature the decoder now does one of two things: reads it as the
	# reference decoder does, or returns an error wrapping
	# ErrUnsupportedFeature that names it. It used to do a third, which was to
	# parse the marker, ignore it and return an image. Every row below was
	# measured that way first: more than 6000 of 6144 samples wrong, no error.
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

		# The hand-edited inputs: every refusal, every legal neighbor of one,
		# and the features no encoder here writes.
		if out=$(go test ./ -count=1 -run 'TestUnsupportedFeaturesAreRefusedByName|TestHalfDecodeRefusesUnsupportedFeatures|TestHTRefinementPassesAreRefused|TestDecodeRefusesMixedPrecisionAsAnImage|TestProgressiveDecoderRefusesWhatItDoesNotReconstruct|TestOracleWrittenRefusals|TestSupportedNeighborsDecodeAsBefore|TestCodeBlockStylesDecodeExactly|TestPOCReplacesTheCODProgression|TestPOCFromOpenJPEG|TestTilePartQuantizationIsApplied|TestRPCLWalksImagePositions|TestDequantizationUsesEachComponentsPrecision|TestProgressiveDecoderReadsLayersInOrder' 2>&1); then
			pass "codestream features: every unimplemented one is refused by name at every entry point, and every implemented neighbor decodes to the unedited samples"
		else
			fail "codestream features: the refusal or neighbor tests fail"
			echo "$out" | grep -E '^\s+(---|[a-z_]+_test\.go)' | head -10
		fi
	fi
```

## scripts/mutation/mutations.json

41 entries, to append to the "mutations" array. Each was run through
`scripts/mutation/run.py` (loaded with its manifest path pointed at these
entries): every `added_tests` entry fails under its mutation, every
`existing_tests` entry passes, and no mutation fails to build. The
`existing_tests` are tests that were here before this branch and exercise the
same code; that they survive is the measurement that the behavior was untested.

For each refusal the mutation is the one-line edit that removes it. The
entries after `tile-part-headers-not-read` are the features that are decoded
rather than refused.

```json
  {
    "id": "refusal-bypass-dropped",
    "codec": "T1",
    "description": "selective arithmetic coding bypass (code-block style 0x01) is no longer refused",
    "spec": "ISO/IEC 15444-1 Table A.19 (code-block style, SPcod and SPcoc), D.6 and B.10.7.2: with bypass the significance and refinement passes after the fourth bit-plane are raw bits in codeword segments of their own, each with its own length in the packet header. The packet reader reads one length a contribution and the block decoder is arithmetic only, so the file decodes to noise: opj_compress -M 1 on a 96x64 image gave 6118 of 6144 samples wrong with a nil error.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "if bad := style & (codestream.CodeBlockBypass | codestream.CodeBlockTermination); bad != 0 {",
        "new": "if bad := style & codestream.CodeBlockTermination; bad != 0 {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      },
      {
        "pkg": "./",
        "run": "TestOracleWrittenRefusals"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-termall-dropped",
    "codec": "T1",
    "description": "termination on each coding pass (code-block style 0x04) is no longer refused",
    "spec": "ISO/IEC 15444-1 Table A.19 (code-block style, SPcod and SPcoc), D.4 and B.10.7.2: every coding pass is a codeword segment with its own length in the packet header. opj_compress -M 4 gave 6119 of 6144 samples wrong with a nil error; conformance files p0_02, p0_04, p0_12 and p1_01 carry it.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "if bad := style & (codestream.CodeBlockBypass | codestream.CodeBlockTermination); bad != 0 {",
        "new": "if bad := style & codestream.CodeBlockBypass; bad != 0 {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      },
      {
        "pkg": "./",
        "run": "TestOracleWrittenRefusals"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-ht-mixed-dropped",
    "codec": "HT",
    "description": "code-block style bit 7 (HT mixed with Part 1 code-blocks, or the bit alone) is no longer refused",
    "spec": "ISO/IEC 15444-15 (code-block style): bits 6 and 7 both set means a tile-component mixes HT and Part 1 code-blocks, chosen block by block in the packet header. The decoder reads every block as HT. Both ojph_expand and opj_decompress refuse it.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "if style&codeBlockHTMixed != 0 {",
        "new": "if style&codeBlockHTMixed != 0 && style == 0 {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-coc-dropped",
    "codec": "codestream",
    "description": "components whose coding styles differ are no longer refused",
    "spec": "ISO/IEC 15444-1 A.6.2: a COC replaces the COD's decomposition levels, code-block size, code-block style, wavelet and precinct sizes for its component. The tile decoder carries one of each for the image. Conformance files p0_05, p0_08, p1_03 and p1_07 decoded to peak errors of 147 to 67146 with a nil error.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "if d := codingDifference(h.CodingStyleFor(c), cs0, scope); d != \"\" {",
        "new": "if d := codingDifference(h.CodingStyleFor(c), cs0, scope); d == \"never\" {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-qcc-dropped",
    "codec": "quantization",
    "description": "components quantized differently are no longer refused",
    "spec": "ISO/IEC 15444-1 A.6.5: a QCC replaces the QCD's style, guard bits and step sizes for its component. The decoder reads the QCD for every component. Conformance files p0_04, p0_06, p0_13 and p1_02 decoded to peak errors in the thousands with a nil error.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "q0, int(cs0.NumDecompositions)); d != \"\" {",
        "new": "q0, int(cs0.NumDecompositions)); d == \"never\" {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "index-refuses-what-does-not-move-a-packet",
    "codec": "T2",
    "description": "BuildPacketIndex refuses components quantized differently, which changes no packet's position",
    "spec": "ISO/IEC 15444-1 B.10: a packet header is read against the code-block grid and the inclusion and length state, none of which the quantization enters. Refusing in the index what only the sample decode cannot do would take a working index away.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "\t\tif scope == scopeLayout {\n\t\t\tcontinue\n\t\t}",
        "new": "\t\tif scope == scopeLayout && c < 0 {\n\t\t\tcontinue\n\t\t}"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestBuildPacketIndex_Basic"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-ppm-dropped",
    "codec": "T2",
    "description": "PPM is no longer refused",
    "spec": "ISO/IEC 15444-1 A.7.4: PPM holds every packet header of the codestream in the main header, and the tile data holds the packet bodies alone. The packet reader finds each header in front of its body. Conformance files p1_03 and p1_05.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "if h.HasPackedPacketHeaders {",
        "new": "if h.HasPackedPacketHeaders && h.NumComponents == 0 {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/codestream/",
        "run": "TestParser_ReadPPM"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-ppt-dropped",
    "codec": "T2",
    "description": "PPT is no longer refused",
    "spec": "ISO/IEC 15444-1 A.7.5: PPT holds a tile's packet headers in its tile-part headers. Conformance files p1_02 and p1_06 decoded to peak errors of 22521 and 1087 with a nil error.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "if tph.HasPackedPacketHeaders {",
        "new": "if tph.HasPackedPacketHeaders && tile < 0 {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/codestream/",
        "run": "TestParser_ReadTilePartHeaderWithPPT"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-derived-quantization-dropped",
    "codec": "quantization",
    "description": "scalar derived quantization is no longer refused",
    "spec": "ISO/IEC 15444-1 E.1.1.1, Equation E-5: with Sqcd style 1 one step size is signalled and the exponent of a subband n_b levels down is epsilon_0 - N_L + n_b. The decoder reads past the one entry: an opj_compress 9/7 file with its QCD cut down to derived form decoded with 6140 of 6144 samples different from opj_decompress, peak 3912.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "h.Quantization.Style() == codestream.QuantizationScalarDerived && h.CodingStyle.NumDecompositions > 0 {",
        "new": "h.Quantization.Style() == codestream.QuantizationScalarDerived && h.CodingStyle.NumDecompositions > 250 {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestDecode_Lossy"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-roi-below-shift-dropped",
    "codec": "ROI",
    "description": "a region of interest whose code-blocks carry bit-planes below the shift is no longer refused",
    "spec": "ISO/IEC 15444-1 H.1 and E.1: an RGN with a shift of s gives every subband s more bit-planes, and what decodes at 2^s or above is to be scaled back down. The decoder does neither. Conformance files p0_03, p0_06, p0_13 and p0_15 carry real regions.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "limit := 3*planes - 2",
        "new": "limit := 3*planes + 1000"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRGNMarkerIsParsed"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-tile-coding-style-dropped",
    "codec": "codestream",
    "description": "a COD or COC in a tile-part header that changes the tile's coding style is no longer refused",
    "spec": "ISO/IEC 15444-1 A.4.2 and A.6.1: a tile-part header's COD and COC override the main header's for that tile. The inverse component transform and wavelet are chosen once for the image.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "\tif d != \"\" {\n\t\treturn nil, unsupportedf(\"a coding style that differs between tiles \"+",
        "new": "\tif d == \"never\" {\n\t\treturn nil, unsupportedf(\"a coding style that differs between tiles \"+"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-ht-refinement-passes-dropped",
    "codec": "HT",
    "description": "an HT code-block contributing more than one coding pass is no longer refused",
    "spec": "ISO/IEC 15444-15 (packet headers of HT code-blocks): an HT contribution of more than the cleanup pass is two codeword segments with a length each. The packet reader takes one length and the HT decoder reads the cleanup pass only.",
    "symmetric": false,
    "edits": [
      {
        "file": "t2_packets.go",
        "count": 1,
        "old": "if r.ht && cb.numPasses > 1 && !r.overrun {",
        "new": "if r.ht && cb.numPasses > 1000 && !r.overrun {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoder_FullFeed"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestHTRefinementPassesAreRefused"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-mixed-precision-image-dropped",
    "codec": "decoder",
    "description": "Decode no longer refuses components of different precisions",
    "spec": "ISO/IEC 15444-1 A.5.1: Ssiz is per component. createImage scales every component by the first one's precision: an RGB file with one component declared 12 bits came back from Decode with all 3072 samples of that component wrong, where DecodeFloat and opj_decompress agree.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "if ci.Precision() != p0 {",
        "new": "if ci.Precision() != p0 && c < 0 {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestDecodeRefusesMixedPrecisionAsAnImage"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-progressive-subsampling-dropped",
    "codec": "progressive",
    "description": "the progressive decoder no longer refuses subsampled components",
    "spec": "ISO/IEC 15444-1 A.5.1: a component subsampled by XRsiz, YRsiz has one sample for that many reference-grid positions. Reconstruct copies it into its plane sample for sample.",
    "symmetric": false,
    "edits": [
      {
        "file": "progressive.go",
        "count": 1,
        "old": "if ci.SubsamplingX != 1 || ci.SubsamplingY != 1 {",
        "new": "if ci.SubsamplingX == 0 || ci.SubsamplingY == 0 {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoder_FullFeed"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoderRefusesWhatItDoesNotReconstruct"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "refusal-progressive-wide-dropped",
    "codec": "progressive",
    "description": "the progressive decoder no longer refuses coefficients wider than 32 bits",
    "spec": "A binary32 codestream signals a magnitude budget above 31 bit-planes and needs 64-bit coefficient words (Header.WideSamples). Reconstruct decodes into the 32-bit plane and the inverse wavelet runs over the empty 64-bit one: a constant image came back as 64 values in one corner and 960 zeros.",
    "symmetric": false,
    "edits": [
      {
        "file": "progressive.go",
        "count": 1,
        "old": "\tif h.WideSamples() {",
        "new": "\tif h.WideSamples() && h.NumComponents == 0 {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoder_FullFeed"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoderRefusesWhatItDoesNotReconstruct"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "entry-decode-not-checked",
    "codec": "decoder",
    "description": "Decode and DecodeConfig no longer stop at what the support check returns",
    "spec": "Every path that returns samples has to refuse what the decoder does not implement; decodeTiles is the one Decode, DecodeConfig and DecodeConfigCost go through.",
    "symmetric": false,
    "edits": [
      {
        "file": "decoder.go",
        "count": 1,
        "old": "\tif err := d.checkSupported(); err != nil {\n\t\treturn nil, err\n\t}\n\th := d.header\n\tif err := checkImageComponents(h); err != nil {",
        "new": "\td.checkSupported()\n\th := d.header\n\tif err := checkImageComponents(h); err != nil {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "entry-decodeplanes-not-checked",
    "codec": "decoder",
    "description": "DecodeFloat and DecodeHalf no longer stop at what the support check returns",
    "spec": "decodePlanes is the path of DecodeFloat, DecodeFloatConfig, DecodeHalf and DecodeHalfConfig.",
    "symmetric": false,
    "edits": [
      {
        "file": "decoder.go",
        "count": 1,
        "old": "\tif err := d.checkSupported(); err != nil {\n\t\treturn nil, 0, 0, err\n\t}",
        "new": "\td.checkSupported()"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      },
      {
        "pkg": "./",
        "run": "TestHalfDecodeRefusesUnsupportedFeatures"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "entry-progressive-codestream-not-checked",
    "codec": "progressive",
    "description": "NewProgressiveDecoderFromCodestream no longer reads the tile-part headers for what it must refuse",
    "spec": "A feature may appear only in a tile-part header (A.4.2), and a decoder built from the main header alone decodes that tile as if it were not there.",
    "symmetric": false,
    "edits": [
      {
        "file": "progressive.go",
        "count": 1,
        "old": "\tif err := d.checkSupported(); err != nil {\n\t\treturn nil, err\n\t}\n\tpd.tileHeaders = d.tileHeaders",
        "new": "\td.checkSupported()\n\tpd.tileHeaders = d.tileHeaders"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoder_FullFeed"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "entry-progressive-header-not-checked",
    "codec": "progressive",
    "description": "NewProgressiveDecoder no longer refuses what its main header asks for",
    "spec": "NewProgressiveDecoder is handed a parsed main header and is the only check a decoder built that way gets.",
    "symmetric": false,
    "edits": [
      {
        "file": "progressive.go",
        "count": 1,
        "old": "\theader, err := imageHeader(header, scopeSamples)\n\tif err != nil {\n\t\treturn nil, err\n\t}\n\tif err := checkProgressive(header); err != nil {",
        "new": "\tif folded, err := imageHeader(header, scopeSamples); err == nil {\n\t\theader = folded\n\t}\n\tif err := checkProgressive(header); err != nil {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoder_FullFeed"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "entry-packet-index-not-checked",
    "codec": "T2",
    "description": "BuildPacketIndex and ExtractPackets no longer refuse what moves packets",
    "spec": "An index built over bypass, termination on each pass, PPM or per-component coding styles as if they were absent names the wrong bytes for every address after the first difference.",
    "symmetric": false,
    "edits": [
      {
        "file": "packets.go",
        "count": 1,
        "old": "\theader, err := imageHeader(mainHeader, scopeLayout)\n\tif err != nil {\n\t\treturn nil, err\n\t}",
        "new": "\theader, err := imageHeader(mainHeader, scopeLayout)\n\tif err != nil {\n\t\theader = mainHeader\n\t}"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestBuildPacketIndex_Basic"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "tile-part-headers-not-read",
    "codec": "decoder",
    "description": "the decoder skips the tile-part headers that change their tile instead of reading them",
    "spec": "ISO/IEC 15444-1 A.4.2: COD, COC, QCD, QCC, RGN, POC and PPT may appear in a tile-part header and override the main header for that tile. The decoder used to step over every one. Conformance files p0_03, p0_06, p0_07, p0_15, p1_02, p1_04 and p1_06 carry them.",
    "symmetric": false,
    "edits": [
      {
        "file": "decoder.go",
        "count": 1,
        "old": "\t\tif !tph.Overrides() {\n\t\t\tcontinue\n\t\t}\n\t\tth, err := tileHeader(main, img, tph, t, scopeSamples)",
        "new": "\t\tif tph.Overrides() {\n\t\t\tcontinue\n\t\t}\n\t\tth, err := tileHeader(main, img, tph, t, scopeSamples)"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestUnsupportedFeaturesAreRefusedByName"
      },
      {
        "pkg": "./",
        "run": "TestTilePartQuantizationIsApplied"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "style-reset-ignored",
    "codec": "T1",
    "description": "the block decoder does not reset the contexts after each coding pass",
    "spec": "ISO/IEC 15444-1 Table A.19 (code-block style, SPcod and SPcoc) and D.4: with bit 1 set every context returns to its initial state at each coding pass boundary. opj_compress -M 2 decoded with 6106 of 6144 samples wrong and a nil error.",
    "symmetric": false,
    "edits": [
      {
        "file": "internal/entropy/t1.go",
        "count": 1,
        "old": "reset := style&styleReset != 0",
        "new": "reset := false"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/entropy/",
        "run": "TestT1DecodeOpenJPEGBlock"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestCodeBlockStylesDecodeExactly"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "style-causal-ignored",
    "codec": "T1",
    "description": "the block decoder forms contexts from the stripe below",
    "spec": "ISO/IEC 15444-1 Table A.19 (code-block style, SPcod and SPcoc) and D.7: with bit 3 set a coefficient in the last row of a stripe forms its contexts as if the stripe below held nothing significant. opj_compress -M 8 decoded with 6111 of 6144 samples wrong and a nil error.",
    "symmetric": false,
    "edits": [
      {
        "file": "internal/entropy/t1.go",
        "count": 1,
        "old": "t.causal = style&styleCausal != 0",
        "new": "t.causal = false"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/entropy/",
        "run": "TestT1DecodeOpenJPEGBlock"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestCodeBlockStylesDecodeExactly"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "style-segsym-ignored",
    "codec": "T1",
    "description": "the block decoder does not take the segmentation symbol out of the stream",
    "spec": "ISO/IEC 15444-1 Table A.19 (code-block style, SPcod and SPcoc) and D.5: with bit 5 set the four symbols 1010 are coded in the uniform context at the end of each cleanup pass. opj_compress -M 32 decoded with 6111 of 6144 samples wrong; conformance file p0_11 with all 128.",
    "symmetric": false,
    "edits": [
      {
        "file": "internal/entropy/t1.go",
        "count": 1,
        "old": "segSym := style&styleSegSym != 0",
        "new": "segSym := false"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/entropy/",
        "run": "TestT1DecodeOpenJPEGBlock"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestCodeBlockStylesDecodeExactly"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "block-coder-chosen-by-cap",
    "codec": "HT",
    "description": "code-blocks are decoded with the HT coder whenever the codestream declares HTJ2K, whatever the code-block style selects",
    "spec": "ISO/IEC 15444-15: a CAP marker segment says the codestream may hold HT code-blocks; bit 6 of the code-block style is what says a tile-component's are. An opj_compress file given a CAP segment decoded with more than 1900 of 1920 samples wrong and no error, where opj_decompress reads it exactly whatever Ccap holds.",
    "symmetric": false,
    "edits": [
      {
        "file": "t2_packets.go",
        "count": 1,
        "old": "\tht := h.CodingStyle.UsesHT()\n\tcbStyle := h.CodingStyle.CodeBlockStyle",
        "new": "\tht := h.IsHTJ2K()\n\tcbStyle := h.CodingStyle.CodeBlockStyle"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      },
      {
        "pkg": "./",
        "run": "TestEncodeFloatGrayscaleRoundtrip"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestBlockCoderFollowsTheCodeBlockStyle"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "packet-reader-takes-cap-for-ht",
    "codec": "HT",
    "description": "the packet reader treats code-blocks as HT ones whenever the codestream declares HTJ2K",
    "spec": "ISO/IEC 15444-15: a CAP marker segment says the codestream may hold HT code-blocks; bit 6 of the code-block style is what says a tile-component's are. An opj_compress file given a CAP segment decoded with more than 1900 of 1920 samples wrong and no error, where opj_decompress reads it exactly whatever Ccap holds. The packet reader refuses an HT code-block of more than one coding pass, so taking Part 1 code-blocks for HT ones refuses a codestream that decodes.",
    "symmetric": false,
    "edits": [
      {
        "file": "t2_packets.go",
        "count": 1,
        "old": "ht: h.CodingStyle.UsesHT()}",
        "new": "ht: h.IsHTJ2K()}"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      },
      {
        "pkg": "./",
        "run": "TestEncodeFloatGrayscaleRoundtrip"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestBlockCoderFollowsTheCodeBlockStyle"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "progressive-block-coder-chosen-by-cap",
    "codec": "progressive",
    "description": "the progressive decoder decodes code-blocks with the HT coder whenever the codestream declares HTJ2K",
    "spec": "ISO/IEC 15444-15: a CAP marker segment says the codestream may hold HT code-blocks; bit 6 of the code-block style is what says a tile-component's are. An opj_compress file given a CAP segment decoded with more than 1900 of 1920 samples wrong and no error, where opj_decompress reads it exactly whatever Ccap holds.",
    "symmetric": false,
    "edits": [
      {
        "file": "progressive.go",
        "count": 1,
        "old": "\tht := h.CodingStyle.UsesHT()\n\troiShift := 0",
        "new": "\tht := h.IsHTJ2K()\n\troiShift := 0"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoder_FullFeed"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestBlockCoderFollowsTheCodeBlockStyle"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "poc-ignored",
    "codec": "T2",
    "description": "the packet walk reads the COD's progression order whatever POC says",
    "spec": "ISO/IEC 15444-1 A.6.6: a POC overrides the COD's progression order, in the main header for the codestream and in a tile-part header for its tile. The parser stored it and nothing read it: a three-component opj_compress -POC file decoded with 18302 of 18432 samples wrong, and conformance file p0_07 with one tile of 256.",
    "symmetric": false,
    "edits": [
      {
        "file": "t2_packets.go",
        "count": 1,
        "old": "if len(h.ProgressionOrderChanges) == 0 {",
        "new": "if len(h.ProgressionOrderChanges) >= 0 {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/codestream/",
        "run": "TestParser_ReadPOC"
      },
      {
        "pkg": "./",
        "run": "TestEncode_WithDifferentProgressionOrders"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestPOCReplacesTheCODProgression"
      },
      {
        "pkg": "./",
        "run": "TestPOCFromOpenJPEG"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "poc-overlap-read-twice",
    "codec": "T2",
    "description": "a progression visits again the packets an earlier one produced",
    "spec": "ISO/IEC 15444-1 A.6.6 and B.12.2: a progression stands for the packets of its range that no earlier progression has produced. Conformance file p0_07 follows resolutions 0 to 2 with a progression for 0 to 7.",
    "symmetric": false,
    "edits": [
      {
        "file": "t2_packets.go",
        "count": 1,
        "old": "if layer < done[k] {",
        "new": "if layer < 0 {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/codestream/",
        "run": "TestParser_ReadPOC"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestPOCWalkOrder"
      },
      {
        "pkg": "./",
        "run": "TestPOCReplacesTheCODProgression"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "poc-budget-not-enforced",
    "codec": "T2",
    "description": "running out of the progression budget ends the walk without an error",
    "spec": "A POC segment holds up to 9361 progressions that may each name the whole tile, and a tile may have one in each of 255 tile-part headers. The work of looking at them is not bounded by the tile's data, so it is bounded by a budget, and a tile that exhausts it is malformed rather than silently cut short.",
    "symmetric": false,
    "edits": [
      {
        "file": "t2_packets.go",
        "count": 1,
        "old": "\tif skipped > budget {\n\t\treturn fmt.Errorf(\"jpeg2000: POC progressions revisit",
        "new": "\tif skipped > budget && budget < 0 {\n\t\treturn fmt.Errorf(\"jpeg2000: POC progressions revisit"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/codestream/",
        "run": "TestParser_ReadPOC"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestPOCProgressionsAreBounded"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "tile-header-not-applied",
    "codec": "decoder",
    "description": "a tile is decoded from the main header although its tile-part headers replace part of it",
    "spec": "ISO/IEC 15444-1 A.6.4, A.6.5 and A.6.6: QCD, QCC and POC in a tile-part header are in force for that tile. Conformance file p1_04 gives each of 64 tiles its own QCD and decoded to a peak error of 1758 against a limit of 624; with them applied it agrees with opj_decompress to within one count.",
    "symmetric": false,
    "edits": [
      {
        "file": "decoder.go",
        "count": 1,
        "old": "if th := d.tileHeaders[tileIdx]; th != nil {",
        "new": "if th := d.tileHeaders[tileIdx]; th != nil && tileIdx < 0 {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestTilePartQuantizationIsApplied"
      },
      {
        "pkg": "./",
        "run": "TestPOCReplacesTheCODProgression"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "rpcl-walked-without-position",
    "codec": "T2",
    "description": "RPCL takes every precinct of a component before the next component's instead of walking image positions",
    "spec": "ISO/IEC 15444-1 B.12.1.3: in RPCL position is outside component, and it is a position in the image. With components subsampled differently a resolution holds different numbers of precincts per component: opj_compress -p RPCL with a precinct partition on 4:2:0 planes decoded with two thirds of every component wrong.",
    "symmetric": false,
    "edits": [
      {
        "file": "t2_packets.go",
        "count": 1,
        "old": "\t\tif pos == nil {\n\t\t\t// No positional information: the caller has one precinct per\n\t\t\t// resolution, where the position loop has a single step.",
        "new": "\t\tif numPrec != nil {\n\t\t\t// No positional information: the caller has one precinct per\n\t\t\t// resolution, where the position loop has a single step."
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestEncode_WithDifferentProgressionOrders"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestRPCLWalksImagePositions"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "dequantize-by-widest-component",
    "codec": "quantization",
    "description": "every component is dequantized against the widest component's dynamic range",
    "spec": "ISO/IEC 15444-1 E.1.1.1, Equation E-3: R_b starts from the bit depth of the subband's own component. An opj_compress 9/7 file with one of three components declared 12 bits decoded with every sample of the two 8-bit components different from opj_decompress, peak 1927.",
    "symmetric": false,
    "edits": [
      {
        "file": "internal/tcd/tcd.go",
        "count": 1,
        "old": "prec = h.ComponentInfo[tc.Index].Precision()",
        "new": "prec = h.MaxPrecision()"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestDecode_RGBLossy"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestDequantizationUsesEachComponentsPrecision"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "reserved-marker-given-a-length",
    "codec": "codestream",
    "description": "the reserved markers 0xFF30 to 0xFF3F are read as marker segments",
    "spec": "ISO/IEC 15444-1 A.1: markers 0xFF30 to 0xFF3F have no marker segment parameters. Conformance file p0_02 ends its main header with 0xFF30 and was refused for running off the end of the file.",
    "symmetric": false,
    "edits": [
      {
        "file": "internal/codestream/markers.go",
        "count": 1,
        "old": "return m >= 0xFF30 && m <= 0xFF3F",
        "new": "return m >= 0xFF30 && m <= 0xFF2F"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/codestream/",
        "run": "TestMarker_HasLength"
      }
    ],
    "added_tests": [
      {
        "pkg": "./internal/codestream/",
        "run": "TestReservedMarkersHaveNoSegment"
      },
      {
        "pkg": "./",
        "run": "TestSupportedNeighborsDecodeAsBefore"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "coc-reads-two-precinct-sizes-too-many",
    "codec": "codestream",
    "description": "a COC's precinct sizes run two bytes past the end of its segment",
    "spec": "ISO/IEC 15444-1 Table A.22: Lcoc counts itself, Ccoc, Scoc and five SPcoc bytes before the precinct sizes. Subtracting two fewer read the next marker as precinct sizes; conformance file p1_07 was refused for it.",
    "symmetric": false,
    "edits": [
      {
        "file": "internal/codestream/parser.go",
        "count": 1,
        "old": "\t\tcoc.PrecinctSizes = make([]PrecinctSize, rest)\n\t\tfor i := 0; i < rest; i++ {",
        "new": "\t\tcoc.PrecinctSizes = make([]PrecinctSize, rest+2)\n\t\tfor i := 0; i < rest+2; i++ {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/codestream/",
        "run": "TestParser_ReadCOC"
      }
    ],
    "added_tests": [
      {
        "pkg": "./internal/codestream/",
        "run": "TestCOCPrecinctSizesEndWithTheSegment"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "unknown-marker-named-by-its-string",
    "codec": "codestream",
    "description": "the error for an unskippable marker formats the Marker, whose String method %X then renders in hex",
    "spec": "Marker implements fmt.Stringer, so %04X of an unknown one prints 554E4B4E4F574E, the bytes of \"UNKNOWN\", for every marker.",
    "symmetric": false,
    "edits": [
      {
        "file": "internal/codestream/parser.go",
        "count": 1,
        "old": "uint16(marker), err)",
        "new": "marker, err)"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/codestream/",
        "run": "TestParser_ReadHeader_UnknownMarker"
      }
    ],
    "added_tests": [
      {
        "pkg": "./internal/codestream/",
        "run": "TestUnknownMarkerIsNamedByNumber"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "coc-on-every-component-not-folded",
    "codec": "codestream",
    "description": "a COC that is in force for every component is accepted and then not used",
    "spec": "ISO/IEC 15444-1 A.6.2: where every component has the same coding style through its COC, that style is the image's, whatever the COD says. Conformance files p0_02 and p1_01 override the COD on their one component. An opj_compress file edited that way decoded with 6117 of 6144 samples wrong; opj_decompress reads it unchanged.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "out.CodingStyle = cs0",
        "new": "out.CodingStyle = h.CodingStyle"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./internal/codestream/",
        "run": "TestParser_ReadCOC"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestSupportedNeighborsDecodeAsBefore"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "qcc-on-every-component-not-folded",
    "codec": "quantization",
    "description": "a QCC that is in force for every component is accepted and then not used",
    "spec": "ISO/IEC 15444-1 A.6.5: as for COC. Conformance files p0_03 and p0_15 override a scalar derived QCD on their one component. An opj_compress file edited that way decoded with 6139 of 6144 samples wrong; opj_decompress reads it unchanged.",
    "symmetric": false,
    "edits": [
      {
        "file": "unsupported.go",
        "count": 1,
        "old": "out.Quantization = q0",
        "new": "out.Quantization = h.Quantization"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestRoundtrip_Grayscale_Lossless"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestSupportedNeighborsDecodeAsBefore"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "progressive-layer-read-as-first",
    "codec": "progressive",
    "description": "the progressive decoder reads every packet of a precinct as its first layer",
    "spec": "ISO/IEC 15444-1 B.10: a packet header is read against the inclusion, zero-bit-plane and length state the precinct's earlier layers left. Fed every packet of a three-layer opj_compress file, Reconstruct returned 6134 of 6144 samples different from the full decode.",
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
        "run": "TestProgressiveDecoder_FullFeed"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoderReadsLayersInOrder"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "progressive-later-layers-dropped",
    "codec": "progressive",
    "description": "the progressive decoder reads a precinct's first packet and ignores the layers after it",
    "spec": "ISO/IEC 15444-1 B.10: each layer's packet adds coding passes to the code-blocks of its precinct, and the bytes are one codeword continued. A decoder that reads the first alone reconstructs the first layer whatever it is fed.",
    "symmetric": false,
    "edits": [
      {
        "file": "progressive.go",
        "count": 1,
        "old": "for layer, pkt := range layers {",
        "new": "for layer, pkt := range layers[:1] {"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoder_FullFeed"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoderReadsLayersInOrder"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  },
  {
    "id": "progressive-places-blocks-by-declared-width",
    "codec": "progressive",
    "description": "the progressive decoder places code-blocks by the declared width rather than the one clipped to the precinct",
    "spec": "ISO/IEC 15444-1 B.7: the code-block partition is clipped to the precinct. Fed every packet of an opj_compress file with 32x32 and 16x16 precincts and 64x64 code-blocks, Reconstruct returned 6121 of 6144 samples different from the full decode.",
    "symmetric": false,
    "edits": [
      {
        "file": "progressive.go",
        "count": 1,
        "old": "(bg.firstX+cbx)*bg.cbW)",
        "new": "(bg.firstX+cbx)*cbWidth)"
      },
      {
        "file": "progressive.go",
        "count": 1,
        "old": "(bg.firstX+cbx+1)*bg.cbW)",
        "new": "(bg.firstX+cbx+1)*cbWidth)"
      }
    ],
    "existing_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoder_FullFeed"
      }
    ],
    "added_tests": [
      {
        "pkg": "./",
        "run": "TestProgressiveDecoderPlacesClippedCodeBlocks"
      }
    ],
    "expect": {
      "added": "killed",
      "existing": "survived"
    }
  }
```

## README.md and ROADMAP.md

Neither was read for every claim this branch touches; these are the ones
found.

- **ROADMAP, "Region of interest":** the section says the reconstruction is not
  implemented and that the gate re-measures why. Still true. Add that a
  codestream with a real region, one whose code-blocks carry bit-planes below
  the shift, is now refused by name, and that the `opj_compress -ROI` case
  keeps decoding because for it leaving the shift out is exact, not lucky. The
  reverted attempt described there scaled dequantized coefficients; the
  argument in `checkROIBlock` is in raw bit-planes.
- **ROADMAP, a new section for what is refused.** Each refusal is a feature
  with a named error and, for most, a conformance file waiting on it:

  | Feature                                             | Conformance files that need it         |
  | --------------------------------------------------- | -------------------------------------- |
  | Termination on each coding pass (0x04)              | p0_02, p0_04, p0_12, p1_01, p1_03      |
  | Selective arithmetic coding bypass (0x01)           | p1_03, p1_05                           |
  | Per-component coding style (COC)                    | p0_05, p0_06, p0_08, p0_13, p1_03, p1_07 |
  | Per-component quantization (QCC)                    | p0_04, p0_05, p0_06, p0_13, p1_02, p1_03 |
  | Scalar derived quantization                         | p0_05, p1_03                           |
  | Region of interest, max-shift (RGN)                 | p0_03, p0_06, p0_13, p0_15             |
  | PPM                                                 | p1_03, p1_05                           |
  | PPT                                                 | p1_02, p1_06                           |

  Going by their headers, which is all that has been checked: p0_12 needs
  termination on each pass and nothing else, and so do p0_02 and p1_01, whose
  COC is on their only component and is already applied. p0_03 and p0_15 need
  the region of interest and nothing else; their POC and QCC are applied.
  p1_06 needs PPT and nothing else, and p0_08 and p1_07 the per-component
  coding style.
- **ROADMAP or README, decode accuracy on rate-truncated codestreams.** Not
  changed here, and worth stating where a reader will find it: the block
  decoder ignores the number of coding passes a packet signals and decodes
  every bit-plane to the end of the data. On a truncated code-block the planes
  past the last pass come out as whatever the arithmetic decoder makes of
  padding, which lies inside the right quantization interval but not at its
  middle. Against `opj_decompress` on a 96x64 noise image: `-r 10` MSE 1403
  where the codec's own error is 4368; `-r 2` MSE 94 against 94; `-I -q 40` MSE
  6.1 against 6.2. The ROADMAP's RGN section mentions this divergence in
  passing.
- **README, if it lists what the decoder reads:** POC, tile-part QCD and QCC,
  and the reset, causal and segmentation-symbol code-block styles can be added;
  bypass, termination on each pass, PPM, PPT, differing COC and QCC, derived
  quantization and real regions of interest are refused with
  `ErrUnsupportedFeature`.

## Existing tests changed

- `internal/codestream/parser_test.go`: `TestParser_ReadCOCWithPrecincts`,
  `TestParser_TileCOCWithPrecincts`,
  `TestParser_ReadCOC_ManyComponentsWithPrecincts` and
  `TestParser_TileCOC_ManyComponentsWithPrecincts` declared an Lcoc two bytes
  short of the segment they wrote, which is the length the parser's wrong
  subtraction needed. They now declare the length Table A.22 gives.
- `conformance_iso_test.go`: `isoKnownFailures` rewritten to the measured
  state; the test now requires every listed file to be refused with
  `ErrUnsupportedFeature` and its entry to quote the error; and lossy
  components are clipped to their range before comparison (exact ones are
  not), since `decodePlanes` returns overshoot unclipped and the references,
  `Decode` and OpenJPEG all clip. Without the clip p1_04 shows a peak error of
  874 against a limit of 624, all of it overshoot: clipped, it is 253, the same
  as OpenJPEG's own decode of that file against the reference, and it agrees
  with OpenJPEG's decode to within one count on 5157 of 1048576 samples.

No other existing test was changed, and none was removed.

## PROGRESS.md

Not edited, for the same reason as the files above. The branch
`fix/refuse-undecoded` was cut from `test/iso-conformance` and is not merged.
