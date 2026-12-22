# Plan: tests that can fail, and data that did not come from us

Written 2026-12-19, after four pull requests from an outside contributor each
fixed a defect no test here had seen. That prompted three audits and a first run
of the standard's own conformance suite. This document records what they
measured, why review did not catch it, and the work that follows.

Every number below was measured on this repository on that date. Where a number
came from an audit and was not re-run by a second party, the table says so.

## What was measured

### Against the standard's conformance suite

ISO/IEC 15444-4 ships reference codestreams, the decoded image each must
produce, and a peak-error and mean-squared-error limit per component. This
library had never been run against them.

| Decoder                                           | Class 1 files within the limits |
| ------------------------------------------------- | ------------------------------- |
| OpenJPEG 2.5.4 (the control)                      | 23 of 23                        |
| go-jpeg2000 at v1.5.12                            | 4 of 23                         |
| go-jpeg2000 after pull request #5                 | 5 of 23                         |
| go-jpeg2000 with what it cannot read refused (A2) | 8 of 23                         |

Of the 18 that failed after #5, 5 were refused with an error and 13 decoded to
wrong samples with a nil error. Today 15 are outside the limits, and every one
of them is refused with an error that names the feature it needs: none decodes
to wrong samples. `conformance_iso_test.go` lists each with the error it
returns and what else it carries, and fails if a listed file is anything but
refused. The control matters: the same limits table and the same reference
reader pass OpenJPEG on every file, so the failures are the decoder's.

### Against deliberate defects

An audit applied eight plausible bugs, one at a time, to lines the suite
executes, and ran `go test ./...`. The seven that survived were then run
against the external gate.

| Defect planted                                    | `go test` | External gate |
| ------------------------------------------------- | --------- | ------------- |
| RCT chroma definitions exchanged                  | survives  | caught        |
| Red and blue swapped in 8-bit RGB output          | survives  | caught        |
| RLCP walked in LRCP order                         | survives  | caught        |
| JP2 `ihdr` bit depth off by one                   | survives  | survives      |
| Last quality layer dropped on decode              | survives  | survives      |
| EPH omitted on empty packets                      | survives  | survives      |
| `PacketsForRegion` precinct rectangles not scaled | survives  | survives      |
| Reduced decode skips one resolution too many      | caught    | caught        |

Root-package statement coverage was 88.2% throughout. Coverage did not predict
any of this.

Defect 26 deserves a sentence of its own, because it is the one most users
would meet first. A rate-controlled lossy file is the ordinary kind, and its
code-blocks stop partway down their bit-planes. This decoder ran every pass on
every bit-plane regardless, so the low bits of such a file are whatever the
arithmetic decoder produced after its data ran out. Every lossy file in the
gate was written with all passes kept, which is why it went unseen. It is
fixed: the block decoder stops at the pass count the packet headers give, and
sixteen committed files and fourteen gate checks hold rate- and quality-limited
decodes to OpenJPEG's own.

### What the tests assert

All 824 test functions were classified by their strongest assertion.

| Class | Meaning                                                           | Count |
| ----- | ----------------------------------------------------------------- | ----- |
| A     | Exact equality with a value from outside the code under test      | 242   |
| B     | Exact equality with the test's own input after a round trip       | 132   |
| C     | Weaker than equality: dimensions, non-nil, a count, a loose bound | 219   |
| D     | No assertion that can fail                                        | 43    |
| other | Rejection tests, fuzz targets, benchmarks                         | 188   |

- In the root package 116 of 243 tests are class C or D, and none of the 55
  class A tests compares a decoded sample: they check constants, header bytes
  and `String()` methods.
- Roughly a quarter of all tests target code with no production caller. One
  file says so: "not used by the main code path ... but we test them for
  coverage".
- Seven tests named `Roundtrip` compare no pixel.

### What the gate exercises

The gate crosses many settings when this library writes and an oracle reads.
In the other direction nearly every integer check reuses two rasters, both
8-bit, one component, 8x8 and 32x32, values 20 to 219. The comparator behind
those checks looks at the top eight bits of each sample and cannot see alpha or
the Go type returned. The full matrix is in the audit report
(`.claude/audits/gate-audit-2026-12-19.md` on the machine that ran it; its
table should move into the gate itself under B1 below).

### Defects confirmed

"Fixed" means on `main` with a test that fails without the fix. The first three
are the contributor's.

| #   | Defect                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    | Measured                                                                                                                                                                                                                                                                                                                                                                                                                               | State                                                                                                                                                                                                                                |
| --- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| 1   | 16-bit samples above 32768 decode one count low                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | 32,767 of 65,536 values wrong                                                                                                                                                                                                                                                                                                                                                                                                          | fixed (#3)                                                                                                                                                                                                                           |
| 2   | Pooled HT decoder released before its output is copied                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    | wrong samples under concurrent decode                                                                                                                                                                                                                                                                                                                                                                                                  | fixed (#6)                                                                                                                                                                                                                           |
| 3   | Only the first tile-part of a tile is read                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | 6,119 of 6,144 samples wrong                                                                                                                                                                                                                                                                                                                                                                                                           | fixed (#5)                                                                                                                                                                                                                           |
| 4   | A COM segment that reads as SOT is taken for a tile-part                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | 7,300 of 7,680 wrong, legal file                                                                                                                                                                                                                                                                                                                                                                                                       | fixed                                                                                                                                                                                                                                |
| 5   | A tile-part's Psot is trusted without limit                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               | 4 MB input allocates 1 GB                                                                                                                                                                                                                                                                                                                                                                                                              | fixed                                                                                                                                                                                                                                |
| 6   | TLM writes a one-byte tile index for any tile count                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       | 33 of 289 entries wrong; OpenJPEG logs an error                                                                                                                                                                                                                                                                                                                                                                                        | fixed                                                                                                                                                                                                                                |
| 7   | TLM silently omitted above 13,106 tile-parts                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | no marker, no error                                                                                                                                                                                                                                                                                                                                                                                                                    | fixed                                                                                                                                                                                                                                |
| 8   | Lossy encode with tiles writes a corrupt image                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | max error 101, mean 38, through OpenJPEG and our own                                                                                                                                                                                                                                                                                                                                                                                   | fixed                                                                                                                                                                                                                                |
| 9   | Lossy tiled files from OpenJPEG decode wrong after the first tile                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         | 3,222 of 6,144 samples differ                                                                                                                                                                                                                                                                                                                                                                                                          | fixed                                                                                                                                                                                                                                |
| 10  | Code-block style flags ignored on read (bypass, reset, termall, causal, segsym)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | about 6,110 of 6,144 wrong per flag                                                                                                                                                                                                                                                                                                                                                                                                    | three fixed; bypass and termall refused by name                                                                                                                                                                                      |
| 11  | POC ignored on read, or refused when its ranges exceed the image as A.6.6 allows                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | 6,117 of 6,144 wrong; three conformance files refused                                                                                                                                                                                                                                                                                                                                                                                  | fixed                                                                                                                                                                                                                                |
| 12  | Reserved markers 0xFF30 to 0xFF3F parsed as if they had a length                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | conformance file refused; 6,128 of 6,144 wrong in a tile-part header                                                                                                                                                                                                                                                                                                                                                                   | fixed                                                                                                                                                                                                                                |
| 13  | COC, QCC, RGN, PPM, PPT and tile-part COD/QCD are parsed and not applied                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | conformance files decode wrong                                                                                                                                                                                                                                                                                                                                                                                                         | fixed in part; the rest refused by name                                                                                                                                                                                              |
| 14  | Inverse ICT rounds negatives toward zero                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | mean error +0.99 below mid-gray; OpenJPEG 0.00                                                                                                                                                                                                                                                                                                                                                                                         | fixed                                                                                                                                                                                                                                |
| 15  | Signed integer components clamp negatives to zero in `Decode`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | 958 of 960 differ from the oracle (audit)                                                                                                                                                                                                                                                                                                                                                                                              | open, needs a decision                                                                                                                                                                                                               |
| 16  | Mixed-precision components all scaled by component 0's depth                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | 255 returned as 4080 (audit)                                                                                                                                                                                                                                                                                                                                                                                                           | refused by name in `Decode`                                                                                                                                                                                                          |
| 17  | sYCC converted with BT.709 coefficients; OpenJPEG uses BT.601                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | max error 51 against OpenJPEG (audit)                                                                                                                                                                                                                                                                                                                                                                                                  | open, check the text                                                                                                                                                                                                                 |
| 18  | `*image.NRGBA` in, `*image.RGBA` out holding unpremultiplied values; no `cdef`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | 762 of 768 pixels a different color (audit)                                                                                                                                                                                                                                                                                                                                                                                            | open                                                                                                                                                                                                                                 |
| 19  | `ReduceResolution` with an image offset gives the wrong size                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | `opj_compress -d 7,5`, 45x35: 23x18 one level down where `opj_decompress -r 1` gives 22x17                                                                                                                                                                                                                                                                                                                                             | fixed: both corners of the image area reduce; with a decode area, by defect 71's fix                                                                                                                                                 |
| 20  | `Options.TileOffset`, `ImageOffset`, `ICCProfile`, `CompressionRatio`, `PrecinctSize`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | read by no production code (grep, confirmed twice)                                                                                                                                                                                                                                                                                                                                                                                     | open, needs a decision                                                                                                                                                                                                               |
| 21  | Lossy RGB at Quality 100 is not exact, though the doc says it is                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | MAE 0.33 (audit)                                                                                                                                                                                                                                                                                                                                                                                                                       | fixed above one resolution; see below                                                                                                                                                                                                |
| 22  | Decode then re-encode at 3, 5 to 7 and 9 to 15 bits loses a count: `Options.Precision` scales a sample back down by a truncating division, where what `Decode` scaled up, as OpenJPEG scales it, comes back only by a shift or by rounding                                                                                                                                                                                                                                                                                                                                                                                                                                | 698 to 958 of 960 samples, each by one, through OpenJPEG at both ends; none at 1, 2, 4, 8, 16                                                                                                                                                                                                                                                                                                                                          | fixed: scaled down by the shift OpenJPEG makes                                                                                                                                                                                       |
| 23  | `BuildPacketIndex` never checks TPsot and is slow on hostile input                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        | tile-part 1 before 0: indexed with no error; 131,068 bytes of repeated tile-parts: 2.9 s, now refused in 0.4; in order: 0.7 s                                                                                                                                                                                                                                                                                                          | fixed: the index refuses tile-parts out of TPsot order in the decoder's words; what was left, a gigabyte of precincts for the file in order, went with rows 56 and 57: 59 MiB and 0.1 s, which is its packets                        |
| 24  | `generatePLT` drops packet lengths past the 256th segment                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 | 3,355,137 lengths of five bytes: 256 segments written, the last length left off, no error; no encode here reaches the count                                                                                                                                                                                                                                                                                                            | fixed: an error past what a tile-part header can list, as in OpenJPEG's writer                                                                                                                                                       |
| 25  | PLT lengths leave out the SOP segment; OpenJPEG's include it                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | lengths six bytes short a packet; index of a v1.5.12 file: 4 of 17 packets in place; ProgressiveDecoder 1,912 of 1,920 samples wrong                                                                                                                                                                                                                                                                                                   | fixed: the writer counts the SOP as OpenJPEG does; files of v1.5.9 to v1.5.12 are told apart and still read                                                                                                                          |
| 26  | A code-block carrying fewer coding passes than its bit-planes is decoded in full                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | `opj_compress -I -r 10`: 5,660 of 6,144 samples differ                                                                                                                                                                                                                                                                                                                                                                                 | fixed                                                                                                                                                                                                                                |
| 27  | Lossless encode under-declares bit-planes in QCD; full-range 16-bit can corrupt                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | 181 of 256 samples wrong; HT file refused by both                                                                                                                                                                                                                                                                                                                                                                                      | fixed                                                                                                                                                                                                                                |
| 28  | `EncodeFloat` writes `Lossless = true` into the caller's `Options`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        | a later `Encode` writes 3145 bytes instead of 5893                                                                                                                                                                                                                                                                                                                                                                                     | fixed                                                                                                                                                                                                                                |
| 29  | `ProgressiveDecoder.Reconstruct` walks its packets in map order, and reads every layer's packet as a first layer                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | 21 different images in 24 runs of a 3-layer file; 6,137 of 6,144 samples off against OpenJPEG                                                                                                                                                                                                                                                                                                                                          | fixed: right, not only repeatable                                                                                                                                                                                                    |
| 30  | A truncated raw codestream decodes with a nil error                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       | 2,157 of 2,232 prefixes return wrong samples (review)                                                                                                                                                                                                                                                                                                                                                                                  | open, needs a decision; row 63 is what a cut inside a packet does                                                                                                                                                                    |
| 31  | A decode fails where a tile-component holds no samples: a reduced decode when a tile reduces to nothing, and a full one when a subsampled component has no sample in a tile, as in the conformance codestream b2_mono.j2c                                                                                                                                                                                                                                                                                                                                                                                                                                                 | "tile 2 component 0 has empty bounds 16x0"; b2_mono.j2c: "empty bounds 75x0" at full size                                                                                                                                                                                                                                                                                                                                              | fixed: such a tile-component is empty                                                                                                                                                                                                |
| 32  | Progressive decode misplaces blocks when the precinct is smaller than the code-block                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      | 13 mismatches (audit); 6,121 of 6,144 samples wrong on an OpenJPEG file                                                                                                                                                                                                                                                                                                                                                                | fixed                                                                                                                                                                                                                                |
| 33  | `DecodeInt16` saturated at the int16 range, not the declared depth                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        | a 12-bit file decoded to -2370..2566                                                                                                                                                                                                                                                                                                                                                                                                   | fixed                                                                                                                                                                                                                                |
| 34  | A pooled block coder given a short block keeps the previous one's tail                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    | 101 bytes written for a block a new coder writes in 9                                                                                                                                                                                                                                                                                                                                                                                  | fixed (latent)                                                                                                                                                                                                                       |
| 35  | COC with precinct sizes is read two bytes too long; two tests were written to match                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       | the rest of the header fails to parse                                                                                                                                                                                                                                                                                                                                                                                                  | fixed                                                                                                                                                                                                                                |
| 36  | Derived quantization (Sqcd style 1) uses the LL exponent for every band, not E-5                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | Mb 14 for every band where E-5 gives 14, 14, 13, 12                                                                                                                                                                                                                                                                                                                                                                                    | refused by name                                                                                                                                                                                                                      |
| 37  | PLM reads Nplm as a packet length, and joins the segments of a header as they come where the list is in the order of Zplm (A.7.2)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         | lengths 3, 5, 128, 1, 7 where the segment says 5, 128, 7                                                                                                                                                                                                                                                                                                                                                                               | open (nothing reads it)                                                                                                                                                                                                              |
| 38  | Parser errors print a marker's name bytes as a hex number                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 | "expected marker 0x534F43" for SOC                                                                                                                                                                                                                                                                                                                                                                                                     | fixed                                                                                                                                                                                                                                |
| 39  | An HT code-block contributing more than one coding pass is read with one length where it carries two, and the rest of the packet is misread                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               | read from the source; nothing here writes such a block                                                                                                                                                                                                                                                                                                                                                                                 | refused by name                                                                                                                                                                                                                      |
| 40  | RPCL walked by precinct index, where B.12.1.3 walks positions in the image                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | 839 of 2,048 samples wrong with one component subsampled 2x1                                                                                                                                                                                                                                                                                                                                                                           | fixed                                                                                                                                                                                                                                |
| 41  | A CAP marker segment sends Part 1 code-blocks to the HT block decoder                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | more than 1,900 of 1,920 samples wrong on an OpenJPEG file given one                                                                                                                                                                                                                                                                                                                                                                   | fixed                                                                                                                                                                                                                                |
| 42  | Irreversible step sizes are taken relative to the widest component's depth, not the component's own (E-3)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 | every sample of the 8-bit components wrong, by up to 1,927                                                                                                                                                                                                                                                                                                                                                                             | fixed                                                                                                                                                                                                                                |
| 43  | `ProgressiveDecoder` returns a subsampled component in a corner of its plane, and a binary32 codestream untransformed                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | a constant binary32 image comes back as its LL band in one corner                                                                                                                                                                                                                                                                                                                                                                      | refused by name                                                                                                                                                                                                                      |
| 44  | `ProgressiveDecoder.Reconstruct` takes a resolution a narrow tile does not have for packets that have not arrived                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         | every packet of an OpenJPH 40x30 file in 19x13 tiles fed: "empty bounds 0x2", then 5x4                                                                                                                                                                                                                                                                                                                                                 | fixed: no precinct, so no packet to wait for                                                                                                                                                                                         |
| 45  | Integer samples deeper than 24 bits come back through float32 and lose their low bits; no entry point returns them whole                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | `ojph_compress -bit_depth 31`: 2,590 of 2,623 samples differ, by up to 64                                                                                                                                                                                                                                                                                                                                                              | open                                                                                                                                                                                                                                 |
| 46  | `Options.ColorSpace = ColorSpaceSYCC` wrote enumerated colorspace 1, a Part 2 value; sYCC is 18                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | the colr box held 1; OpenJPEG returned the samples unconverted, where it converts sYCC                                                                                                                                                                                                                                                                                                                                                 | fixed                                                                                                                                                                                                                                |
| 47  | A CMYK JP2 file decodes to an RGBA image whose alpha is the K channel                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | 6,600 of 10,492 samples differ from OpenJPEG's RGB                                                                                                                                                                                                                                                                                                                                                                                     | open                                                                                                                                                                                                                                 |
| 48  | The palette and component mapping boxes are ignored: an indexed JP2 file decodes to its indices, as grayscale                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | `*image.Gray` where OpenJPEG returns three components                                                                                                                                                                                                                                                                                                                                                                                  | open                                                                                                                                                                                                                                 |
| 49  | The channel definition box is ignored: color channels stored in another order come back in stored order                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   | 5,188 of 10,492 samples differ from OpenJPEG's decode                                                                                                                                                                                                                                                                                                                                                                                  | open                                                                                                                                                                                                                                 |
| 50  | RPCL, PCRL and CPRL with subsampled components and more than one precinct were written in an order OpenJPEG reads as another image. The encoder gave the packet walk a subsampling of 1 for every component (`t2_encode.go`, where it filled `posInfo`), so it was not defect 40, the walk itself                                                                                                                                                                                                                                                                                                                                                                         | 3,623 of 4,608 samples differed (PCRL); CPRL 6,078 of 24,576 at 128x128; LRCP, RLCP exact                                                                                                                                                                                                                                                                                                                                              | fixed                                                                                                                                                                                                                                |
| 51  | An irreversible file with an odd image offset decoded wrong, on both block coders: the wavelet was run as if the image began at the origin, which is defect 9's cause                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | `opj_compress -d 7,5 -I`: 2,516 of 2,623 samples differed, by up to 52; within one count now                                                                                                                                                                                                                                                                                                                                           | fixed with 9                                                                                                                                                                                                                         |
| 52  | The position walk (PCRL, CPRL since v1.5.1; RPCL since defect 40) tested a precinct's start at a tile's corner against the reference grid's precinct spacing, not the resolution's own (B.12.1.3). With subsampled components it visited a precinct twice: others' files misread, ours refused                                                                                                                                                                                                                                                                                                                                                                            | `opj_compress`, 30x30 tiles, 4:2:0, RPCL: 9,972 of 16,384 luma samples read wrong, no error                                                                                                                                                                                                                                                                                                                                            | fixed                                                                                                                                                                                                                                |
| 53  | The Part 1 block encoder wrote past the end of the MQ coder's output buffer: it held two bytes a coefficient, 16,384 at least, and never grew, and a code-block can code to more. The encode panicked. Reachability through the public API was not established; see below the table                                                                                                                                                                                                                                                                                                                                                                                       | block coder called directly, 64x64 noise in 30 bit-planes: `index out of range [16384]`                                                                                                                                                                                                                                                                                                                                                | fixed                                                                                                                                                                                                                                |
| 54  | Coordinates and their products were formed in an `int`, 32 bits on 386 and arm: the position walk's precinct spacing (XRsiz*2^(PPx+NL-r), up to 255*2^47), 2^(NL-r) with NL up to 32, and ceilings that add to a coordinate that may be 2^31-1. No test had run on 32 bits; the gate vetted for it                                                                                                                                                                                                                                                                                                                                                                        | linux/386, OpenJPH's RPCL files: 17 resolutions exact, 18 a divide by zero in the walk                                                                                                                                                                                                                                                                                                                                                 | fixed                                                                                                                                                                                                                                |
| 55  | `Config.DecodeArea` is on the reference grid, from the image's corner. To skip code-blocks that cannot reach it the decoder compared it with each block's place on its component's grid, in the codestream's coordinates: wrong samples, no error, with subsampled components or an image offset                                                                                                                                                                                                                                                                                                                                                                          | 4:2:0 corner 28x28: 772, 784 of 784 chroma differ; `-d 97,61`: 1,592 of 1,600                                                                                                                                                                                                                                                                                                                                                          | fixed                                                                                                                                                                                                                                |
| 56  | `BuildPacketIndex` held a tile's packets to the codestream's length, a byte a packet, but counted one precinct to a resolution and each tile by itself. It makes a record for every packet the headers describe and sets up every precinct, so a small file had it allocate without limit, or stop the program in `make`                                                                                                                                                                                                                                                                                                                                                  | 3,901 bytes declaring 16384x16384: 2,064,384 packets, 4.7 GiB; 2^31-1 square: a panic                                                                                                                                                                                                                                                                                                                                                  | fixed: the index builds a precinct when a packet names it and counts the packets a codestream does not reach from the header; the file that was given 4.7 GiB is indexed for 41 KiB                                                  |
| 57  | A decode builds every precinct a tile's header describes before it reads a packet, about 2 KB each, and the sample limit bounds the samples only. Under precinct exponents of 0 and 1 a header with no packets costs 72 times what its samples do, in every decode entry point                                                                                                                                                                                                                                                                                                                                                                                            | 210 bytes declaring 4096x4096: 10.5 GiB and 7 s in `Decode`; 8192x8192 killed at 16 GiB                                                                                                                                                                                                                                                                                                                                                | fixed: a precinct is built when a packet that is not empty is read for it, in every reader, and a header with no packets costs its samples; what is still set up from a header is row 65                                             |
| 58  | `ProgressiveDecoder.Reconstruct` built the table of a whole resolution's precincts again for each precinct it decoded: the square of the work, on valid files, with the samples right                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | a valid 128x128 image under the smallest precincts: 20.9 s, where `DecodeFloat` takes 0.01                                                                                                                                                                                                                                                                                                                                             | fixed                                                                                                                                                                                                                                |
| 59  | A code-block's state is set up with its precinct, 96 bytes each with its share of the tag trees, and nothing bounds the count where the sample limit does not reach. That is `BuildPacketIndex` and `ExtractPackets`, which have no sample limit, and every decode with `Config.ReduceResolution` above zero, whose limit is applied to the reduced planes: `DecodeConfig`, `DecodeFloatConfig` and `DecodeInt16Config` as measured, and `DecodeHalfConfig` by the same path for a header that carries an NLT marker. Since a precinct is built when a packet names it, a header with nothing behind it no longer shows this; a few bytes that name one large precinct do | one byte after an 81-byte header that names a precinct of 2^26 code-blocks, the most there can be: 6,144 MiB in the index; six bytes that reach the highest resolution of 16384x16384 in 4x4 code-blocks: 1,152 MiB in the index and 1,161 in a decode at a reduction of four; of 4096x4096: 72 and 73; one byte that names the first precinct of the largest image, 512x512 code-blocks of 64x64: 24 MiB in the index                 | open, for its own branch: code-block state and tag-tree nodes on first touch, and a packet header read that does not visit every code-block of a band                                                                                |
| 60  | The tile decoder's packet walk went on after the data ended, visiting every layer of every precinct the header describes. It showed only when the data stopped exactly on a packet boundary: a header whose first packet runs past the data ends the walk as an overrun, which is why the first measurements of 57 found that the layers did not matter. They do                                                                                                                                                                                                                                                                                                          | 103 bytes, 65,535 layers, 128x128 under the smallest precincts: 5.8 s in `Decode`                                                                                                                                                                                                                                                                                                                                                      | fixed                                                                                                                                                                                                                                |
| 61  | An NLT marker segment's type and depth were stored and not read: the type 3 transform was applied to a component with an NLT segment of any type, at BDnlt's width, whatever Ssiz said. A file with type 0, 1, 2 or a reserved value, or a BDnlt that is not Ssiz, decoded to samples with no error                                                                                                                                                                                                                                                                                                                                                                       | OpenJPH float file with Tnlt 3 changed to 0: 384 of 384 samples differ from its decode                                                                                                                                                                                                                                                                                                                                                 | fixed: each is refused by name                                                                                                                                                                                                       |
| 62  | An HT code-block whose cleanup pass ends above the lowest bit-plane was decoded as if it ended there: the block decoder took the block's bit-plane count and did not read it. An HT encoder that stops there to meet a rate writes such blocks; OpenJPH's never does. Such a block was then refused, and is decoded in its place now                                                                                                                                                                                                                                                                                                                                      | OpenJPH files with the QCD exponents raised by one, two and three: OpenJPH and OpenJPEG return one image, and it is this decoder's                                                                                                                                                                                                                                                                                                     | fixed: placed by T.814 7.6 and B.3; the two references, whose HT block decoders are one lineage, are the check and not the derivation                                                                                                |
| 63  | A codestream cut inside a packet is read on from inside that packet's body, as if the next packet began there. The packet index lists what follows the cut at places the file's packets are not. A decode reads the leftover bytes as packet headers, so a truncated HT codestream is at present often refused for something it does not have, "refinement passes"; also, until defect 62 was fixed, a cleanup pass above its lowest bit-plane. Part of the open decision on truncated codestreams, row 30                                                                                                                                                                | of the 168 cuts, to eighths, of 24 HT files, 47 are refused for refinement passes and 112 return samples; OpenJPEG refuses every cut inside a packet (25 of 25)                                                                                                                                                                                                                                                                        | open, with row 30                                                                                                                                                                                                                    |
| 64  | `Decode` and `DecodeConfig` refused a component count an `image.Image` cannot hold, anything but 1, 3 or 4, only after decoding the whole image: the refusal was the last statement of `createImage`                                                                                                                                                                                                                                                                                                                                                                                                                                                                      | a 12,381-byte header for 4,096 components of 256x256: 2,186 MiB before "unsupported number of components"; 141 bytes for 16 of 512x512: 33 MiB                                                                                                                                                                                                                                                                                         | fixed                                                                                                                                                                                                                                |
| 65  | A reader sets a tile up when it has data, every resolution of every component, from 74 to 320 bytes each, whether or not a packet comes for it. A header may declare 16,384 components and 33 resolutions, and a codestream open a tile with every 15 bytes. The precinct budget had been bounding this, and nothing said so                                                                                                                                                                                                                                                                                                                                              | 33 tiles of 16,384 components in one resolution, 50 KB with a packet a tile: 166 MiB in `DecodeFloat`, 161 in `DecodeInt16`, 102 in the progressive decoder, 59 in the index; one tile of 16,384 components in 33 resolutions: 38                                                                                                                                                                                                      | held to 2^19 resolutions of tile-components where the codestream cannot be complete, and in the progressive decoder always; open: setting a tile's components up as their packets arrive (`internal/tcd`) is what lets the budget go |
| 66  | A tile-part with a Psot of 0, or one that runs past the end of the codestream, was given the EOC marker as its last two bytes of data, where A.4.2 has it hold the data until the marker; 0xFFD9 read as a packet is one that is not empty. Both places that find tile-parts had it: the scan every decode entry point goes through (`indexTileParts`), by reading, and `BuildPacketIndex`, and so `ExtractPackets`, where it was measured                                                                                                                                                                                                                                | a 96-byte header with nothing after SOD, the largest image: the first precinct of the lowest resolution built, 24 MiB in the index. A decode refuses that image for its samples first, and for an image it does not refuse the precinct named is small, so no cost was measured in a decode                                                                                                                                            | fixed                                                                                                                                                                                                                                |
| 67  | In PCRL and CPRL the walk stepped a lattice, the greatest common divisor across and down of the precinct spacing of every resolution of every component, and tested each of them at every point of it. Where one grid is fine across and coarse down and another the reverse, almost no point of the lattice is a precinct's start, and the walk's time followed the lattice and not the packets. Every release from v1.5.1, the first to walk positions, has it; from v1.5.1 to v1.5.12 inside `BuildPacketIndex` for a header alone                                                                                                                                     | 87 bytes (65536x32768 in two resolutions): `ExtractPackets` and `AllAddresses` 4.3 s for 49,152 packets, 1 ms in RPCL; 86 bytes: 1.1 s; 90 bytes of two subsampled components: not listed in 120 s; 131 KB of empty packets: `BuildPacketIndex` 8.7 s, and 71 s with two subsampled components, a decode at a reduction of five 11.7 s, 20 ms in RPCL; a full decode at the sample limit in 33 resolutions: 14.0 s against 9.7 in LRCP | fixed: the walk goes from one precinct's start to the next; held to the loops of B.12.1.3 to B.12.1.5 written out on 607 tiles, and to LRCP's time                                                                                   |
| 70  | A code-block the packet header leaves no bit-plane, as many missing as its subband has or more, was skipped with no error by both block coders. Part 1: zeros, as OpenJPEG decodes it. HT: OpenJPEG stops ("Malformed HT codeblock"), OpenJPH decodes every coefficient at half magnitude; refused                                                                                                                                                                                                                                                                                                                                                                        | OpenJPH file, each exponent lowered by one: 1,901 of 1,920 samples other than OpenJPH's                                                                                                                                                                                                                                                                                                                                                | HT refused by name; Part 1 held to OpenJPEG                                                                                                                                                                                          |
| 71  | A decode area with a reduction, in an image with an offset, comes back as the wrong rectangle. `decodeRegion` reduces the area's corners as counted from the image's corner, where each reduces on the reference grid: the fault of defect 19, on the path that sizes the output from the area                                                                                                                                                                                                                                                                                                                                                                            | `-d 97,61`, area (130,130)-(180,180), two levels down: 12x12 for 13x13; see below                                                                                                                                                                                                                                                                                                                                                      | fixed: the area's corners reduce on the reference grid                                                                                                                                                                               |
| 72  | The packet index joins the PLT segments of a tile-part header in the order they are written. They are one list in the order of Zplt (A.7.3: "concatenated, in the order of increasing Zplt"), so a header with segment 1 written before segment 0 is indexed at the lengths of the wrong packets, with no error                                                                                                                                                                                                                                                                                                                                                           | a file of 4 packets, its PLT cut in two and swapped: 1 of 4 where it is, ProgressiveDecoder 4,076 of 4,096 samples wrong; in order, all 4 and none                                                                                                                                                                                                                                                                                     | fixed: the segments are joined in the order of Zplt, and two with one index in a header are an error; held to A.7.3                                                                                                                  |
| 73  | Once a tile has shown an SOP segment, the decoder takes a packet with none in front of it for a lost position and scans on to the next segment. A.8.1 lets each packet have one or not, so a file with a segment in front of some packets and not others is decoded to other samples, with no error; the packet index and `ProgressiveDecoder` read it right                                                                                                                                                                                                                                                                                                              | OpenJPEG's file with an SOP on every other packet: 1,914 of 1,920 samples wrong, 13 resyncs; with the rule off, none; opj_decompress returns the source                                                                                                                                                                                                                                                                                | fixed: a packet with no SOP is read where the walk stands; the place is lost only on a segment with another packet's number                                                                                                          |

What measures wrong today, with the defect it belongs to and the command that
shows it. The list is written by `scripts/capabilities.py` from the capability
inventory and checked by the gate, so a defect that is fixed leaves it and one
that is found joins it:

<!-- capabilities:wrong, generated by scripts/capabilities.py; do not edit -->
- **45**, `depth.31` (read): 2590 of 2623 samples differ from the oracle's decode, the largest by 64. `scripts/capabilities.py --try read 'ojph gray31 -reversible true ; expect siz.depth=31'`
- **17**, `jp2.colr.sycc` (read): 6922 of 10492 samples differ from the oracle's decode, the largest by 51. `scripts/capabilities.py --try read 'opj rgb8 -mct 0 ; derive jp2 enumcs=18 ; decode api=image ; out converted ; tol 1 ; expect colr.enumcs=18'`
- **17**, `jp2.colr.eycc` (read): 6612 of 10492 samples differ from the oracle's decode, the largest by 51. `scripts/capabilities.py --try read 'opj rgb8 -mct 0 ; derive jp2 enumcs=24 ; decode api=image ; out converted ; tol 1 ; expect colr.enumcs=24'`
- **47**, `jp2.colr.cmyk` (read): 6600 of 10492 samples differ from the oracle's decode, the largest by 255. `scripts/capabilities.py --try read 'opj rgba8 -mct 0 ; derive jp2 enumcs=12 ; decode api=image ; out converted ; tol 1 ; expect colr.enumcs=12'`
- **48**, `jp2.pclr` (read): Decode returned *image.Gray, and the components call for *image.RGBA. `scripts/capabilities.py --try read 'opj gray8 ; derive jp2 pclr=1 ; decode api=image ; out converted ; expect box.pclr=1 box.cmap=1'`
- **18**, `jp2.cdef.alpha` (write): the file this library wrote does not hold it: expected box.cdef=1, the file has box.cdef=0. `scripts/capabilities.py --try write 'go nrgba8 Lossless=true Format=FormatJP2 ; expect box.cdef=1'`
- **49**, `jp2.cdef.order` (read): 5188 of 10492 samples differ from the oracle's decode, the largest by 109. `scripts/capabilities.py --try read 'opj rgb8 ; derive jp2 cdef=0:0:3,1:0:2,2:0:1 ; decode api=image ; out converted ; expect cdef=0:0:3,1:0:2,2:0:1'`
- **15**, `api.decode.signed` (read): 2621 of 2623 samples differ from the oracle's decode, the largest by 32776. `scripts/capabilities.py --try read 'opj sgray12 ; decode api=image'`
<!-- /capabilities:wrong -->

Defects 50, 52 and 46 were fixed together. 50 was recorded as RPCL and PCRL,
with CPRL exact. CPRL had the same fault: it keeps a component's packets
together, so with one row of chroma precincts below the highest resolution,
which is what a 64x48 image with 4:2:0 chroma has, the wrong walk gave the
right sequence, and the inventory's probe at that size would have graded it
verified. `progression.subsampled.cprl` is the row that reaches it. The order
is asserted from the bytes: an image of zeros with one sample set changes
exactly the packets that hold that sample's coefficients, which the
standard's own transform gives, and each has to be where the loops of
B.12.1.3 to B.12.1.5 put its precinct
(`TestPositionOrdersAreWrittenOnTheSubsampledGrid`). The packet index was not
wrong: it lists the standard's sequence for OpenJPEG's files in all three
orders, each packet at the length OpenJPEG recorded in PLT
(`TestPacketIndexFollowsTheSubsampledGrid`), on the code before the fix as
after it.

Defect 52 was found by reading the walk against B.12.1.3 while 50 was being
fixed. It is in both directions, because the writer, the tile decoder and the
packet index share the walk, and the reading half is the worse one: a file
another encoder wrote was decoded to other samples with no error. The code is
the position walk's test of a start, `precAt` then and `startGridOf` since
defect 67. It was written on 2026-08-19 for PCRL and CPRL
(commit 1ae0464, in every release from v1.5.1), and RPCL was moved onto it on
2026-12-19 as the fix for defect 40, so the fix for 40 carried this to a
third order and did not introduce it. Its second clause, "a precinct starts
at the tile's own first column when that column is not on the precinct grid",
divided by the precincts' spacing on the reference grid, which has XRsiz in
it, where the standard divides trx0*2^(NL-r) by 2^(PPx+NL-r).

What let it through is that nothing walked a tile that does not begin at the
origin. Defect 40's test file and its gate row are one tile each (64x16 and
64x64), and at the origin both forms of the clause are false. The gate's
tiled rows had no subsampled components in a positional order. Of the 23
class 1 conformance codestreams, seven have subsampled components and four of
those a positional order; three of the four are one tile at the origin, and
the fourth, p1_07, whose image and tile begin at x = 4 with a component
subsampled by four, does meet the condition below and is refused before the
walk for its COC. The day that COC is decoded, p1_07 walks this clause.

The condition, for whoever next chooses a tiling for a check. Take a
component with XRsiz above 1 and a resolution r of it, with S = XRsiz *
2^(NL-r) reference grid samples to one of its samples and precincts 2^PPx
samples wide. A tile corner tx0 reaches the clause's difference when it is
less than S short of S * m * 2^PPx for an m that is not a multiple of XRsiz:
then trx0 = m * 2^PPx is on the precinct grid, the standard has no precinct
start at the corner, and the old walk had one start there and again at the
boundary. The same holds for rows with YRsiz and PPy. With chroma subsampled
by two and 16x16 precincts at three resolutions, 62 and 63 qualify (both are
within 4 of 64 = 4 * 1 * 16) and 80 does not; 30 qualifies under 8x8
precincts and not under 16x16. A corner that is a multiple of XRsiz * 2^NL,
which is 8 here, is never short of anything, so tiles of 32, 64 or 80 never
qualify, and neither does a tile at the origin. That is why 63x63 is in the
gate beside 80x80: all 90 files of its groups meet the condition and none of
the other 180 does. A round trip through this library
did not pass either (196 of 35,344 samples came back different from a 94x94
image in 62x62 tiles), so this one was not self-inverse; nothing had tried
it.

For defect 46 the oracle says less than was hoped. `opj_dump` prints nothing
about a file's colorspace. What shows which one OpenJPEG took a file to be in
is whether `opj_decompress` converts it, so a file this library labels is
held to OpenJPEG's decode of its own file with the same label, and the decode
has to differ from the stored samples. That reaches sYCC, e-sYCC and CMYK.
sRGB and grayscale have nothing to convert. Twelve constants write numbers
that are not among Part 1's three and that OpenJPEG does not know (CIELab it
converts only in a build with lcms2), into a file whose brand is still jp2,
and all the gate can say of those is that OpenJPEG returns the stored
samples. They are left as they were. So is reading: a file that holds 1 is
still reported as `ColorSpaceSYCC`, because it is what this library wrote
and no constant names YCbCr(1).

Defect 54 is one fault in many places. An `int` is 32 bits on 386 and arm,
and a codestream's geometry does not fit one: 33 resolutions (Table A.15),
precinct exponents to 15 (Table A.21), XRsiz to 255 (Table A.9), coordinates
to 2^31-1. It was found by reading the position walk while defect 52 was
being fixed, and then measured in a 32-bit container, which was the first
time any test here had run where an int is 32 bits. The suite as it stood
passed there, every package, before the fix as after it: nothing in it has
18 resolutions in a positional order or a coordinate near 2^31. So the
places were found by reading, and each was then measured on linux/386 with
that one piece put back and everything else fixed. Those twelve reverts are
the mutation entries pinned to `GOARCH=386`:

| Place                                                            | Put back alone, on linux/386, it gives                                   |
| ---------------------------------------------------------------- | ------------------------------------------------------------------------ |
| the walk's precinct spacing, XRsiz*2^(PPx+NL-r) (`refSpan`)      | a divide by zero: reading from 18 resolutions up, and writing at 33      |
| ceil(a/2^n) written with `1<<n` (`codestream.CeilShift`)         | 381 of 384 samples wrong at 33 resolutions, no error                     |
| ceil(a/b) written `(a+b-1)/b` (`codestream.CeilDiv`)             | "component 1 has empty bounds -2147483584x8" for an image ending 2^31-1  |
| a tile's far corner, XTOsiz+(p+1)*XTsiz (`Header.TileBounds`)    | "tile 0 has empty bounds [2147483520,-129)" for the same image           |
| a packet's rectangle on the reference grid (`refCoord`)          | `PacketsForRegion` returns 31 of the 33 packets that cover a sample      |
| a block's reach at full resolution (`skipForRegion`)             | a decode area at 33 resolutions: 90 of 90 samples wrong, no error        |
| min(start+size, end) for a block or precinct (`endWithin`)       | 224 of 1,905 luma samples wrong, one resolution ending at 2^31-1         |
| the wavelet's ceil(a/2^n) (`dwt.ceilShift`)                      | 1,894 of 1,905 luma samples wrong, three resolutions ending there        |
| the wavelet's loops over absolute coordinates (`linePhase`)      | an index out of range for the same file                                  |
| a tile-part's end, offset plus Psot (`indexTileParts`)           | Psot from 2^31-1: tile-part passed over, 381 of 384 samples wrong        |
| a contribution's length added to the position (`readPacketBody`) | a length of 2^31-1 in a packet header: slice bounds, in decode and index |
| a PLT length added to the position (`indexTilePackets`)          | a PLT length of 2^31-1: slice bounds in the index                        |

The last three are not geometry. They are lengths of the file's choosing
added to an offset, and were found once the walk had shown what to look for.

What was read and left as it is, with what bounds it: a precinct exponent
is four bits, so `1<<PPx` is at most 32,768; a code-block's sides are held to
4 and 1,024 by the header; a precinct's own first column, its index shifted
up, is below the end of the resolution or band that holds it; a sample count
`w*h` is formed only after `h > limit/w` has refused it, with a limit of
2^28, and a tile's precinct counts are below its sample count wherever a
tile decoder has been set up; the tile grid, the packet counts and a box's
length were already in 64 bits. One precinct count had no bound, which is
defect 56. Seven functions that nothing outside the tests called rounded
the old way and were not touched; `refactor/delete-unreachable` has since
deleted five of them and moved `bandDims` and `computeSubbandOffset` into a
test file.

The fixtures for it are OpenJPH's. Files of 33 resolutions are
`ojph_compress -num_decomps 32`. An image that ends at 2^31-1 is one no tool
here will write, so SIZ is rewritten: every origin and size grows by
2^31-128, a multiple of every tile, precinct and code-block size in the
file, so each partition lies on the moved image exactly as it lay on the
original (`testdata/README` has the argument and the command). The control
is that `ojph_expand` returns the source from the moved file. `opj_decompress`
agrees for the same file moved by 2^30 and gives up at the top of the grid
("Integer overflow"), so OpenJPEG has the same arithmetic problem at its own
width. One oracle hazard came out of making them: `ojph_compress
-num_decomps 0` does not return a sample of 0, it comes back as 128 from
both decoders, so the one-resolution fixture is held to 20..219.

None of these tests can fail on a 64-bit host, which is why nothing saw the
defect and why the CI job `test-386` exists: `GOARCH=386 go test ./...` on
the amd64 runner, which executes the binaries natively. The mutation harness
runs the pinned entries the same way where it can and says so where it
cannot. arm has not been run anywhere; it is named because its int is the
same 32 bits.

Defect 55 was found while testing 54's region decode against a file with
subsampled components. `Config.DecodeArea` is a rectangle of the reference
grid counted from the image's corner. To leave out code-blocks that cannot
reach it, the decoder compared it with each block's place on its own
component's grid, in the codestream's coordinates, as if those were the same
numbers. They are for a component that is not subsampled in an image at the
origin, which is all any region check had: the gate's row and the
inventory's four probes decode `rgb8` and `gray8` at the origin. With 4:2:0
chroma a block was taken to end at half of where it does, and with an image
offset every block was displaced by the offset. OpenJPEG's 128x128 file with
4:2:0 chroma: 772 and 784 of the 784 chroma samples of its bottom right
28x28 came back different from the same file decoded whole. `opj_compress
-d 97,61`: 1,592 of the 1,600 samples of the top left 40x40. No error in
either. The rectangle is now mapped block by block onto the reference grid,
in 64 bits. The oracle takes its area on the reference grid and this package
from the image's corner, so the inventory's runner now moves a probe's area
by the offset before it hands it to `opj_decompress -d`.

Defect 56 is not a 32-bit matter and was found by the same reading: the one
product of file-controlled sizes with nothing bounding it. The packet index
makes a record for every packet a file's headers describe, present or not.
It held that number to the codestream's length, a byte a packet (B.10.3),
but counted components, resolutions and layers, one precinct to a
resolution, and counted each tile by itself. So a header could declare a
large image under small precincts, or a file open many tiles and leave them
empty. OpenJPH's 3,901-byte file with 16x16 precincts, its SIZ rewritten:
declaring 4096x4096 it was given 129,024 packets and 296 MiB, 16384x16384
gave 2,064,384 packets and 4.7 GiB, and 2^31-1 square stopped the program in
`make`. A 19,717-byte file of 1,400 empty tile-parts under a header
declaring 2,000 layers was given 9,800,000 packets and 5.5 GiB. The precinct
count came in with 1ae0464 on 2026-08-19, so every release from v1.5.1 has
it. `Decode` was never affected: its sample limit refuses the same files.

The first fix refused any input with fewer bytes than its headers describe
packets, and was measured before it was kept: every prefix of each of the 94
codestreams that index, at every length up to 8,192 bytes and every 997th
after. It refused 318 prefixes of three conformance files, none longer than
239 bytes, which looked like the price of a few header bytes. Those 94 all
have large packets. On a file built to have small ones it was most of the
file: OpenJPEG's 2,136-byte file of a 64x64 image under the smallest
precincts has 1,408 packets, and 1,277 of its 2,005 indexable prefixes were
refused, the longest 1,407 bytes. So the rule is the one the decoders have
for defect 57, decided by the same function (`precinctRefusal`). A
codestream with a byte or more for each packet may be complete and is
indexed whatever it declares. One with fewer is held to the precinct budget
of 2^19, and to a ceiling of 2^22 packet records, because a header's layers
multiply the records and not the precincts. The count that was there before,
components times resolutions times layers against the bytes for each tile,
is still made. The whole index of every prefix of 98 codestreams (the 94,
the two smallest-precinct fixtures and OpenJPH's two float files), every
address with its offset and length, is the same as on `main`.

That rule lasted a day: `refactor/lazy-precincts`, below, took the budget and
the ceiling out of the index, which builds a precinct when a packet names it
and no longer stores the packets a codestream does not reach. Under the rule,
what a hostile header could still cost the index was the budget: 996 MiB for
the 3,901-byte file declaring 8192x8192, which is just inside it, and 1,192
MiB for 2,451,000 records of 700 empty tiles; the file of 1,400 empty tiles
is refused at the tile that passes 2^22 records, 2.3 GiB in. Declaring
16384x16384 or 2^31-1 square is refused with nothing allocated. Building a
precinct when its first packet is read, the change planned for 57, is what
brings the cost down to the size of the input. `BuildPacketIndex` is the
only thing that builds an index (`ExtractPackets` calls it, and
`PacketsForRegion`, `Range` and `GetPacket` read one), so the rule is in one
place.

Defect 57 is what the sample limit does not bound. It was held by a budget
of precincts for a day and is fixed, by `refactor/lazy-precincts`; this is the
defect as it was found and the budget as it was, and the fix is further down.
A decode
sets up every precinct a tile's header describes before it reads a packet:
the band geometry, the code-block states and two tag trees for each, about
2 KB a precinct. The sample limit holds the samples to 2^28 and says nothing
of the precincts, and the header check allows exponents of 0 at the lowest
resolution and 1 above, which is a precinct for every 2x2 samples. So a
header with no packet behind it costs far more than its samples. The file is
210 bytes: SIZ declaring N by N in one tile and one component, COD with 33
resolutions and those exponents, SOT, SOD, EOC. In a linux/arm64 container
under a 16 GiB cap, megabytes allocated and seconds:

| N    | `Decode`     | `DecodeFloat` | `DecodeInt16` | `ProgressiveDecoder` |
| ---- | ------------ | ------------- | ------------- | -------------------- |
| 256  | 41, 0.03     | 41, 0.03      | 41, 0.03      | 41, 0.03             |
| 512  | 164, 0.13    | 167, 0.08     | 164, 0.08     | 165, 0.08            |
| 1024 | 657, 0.57    | 668, 0.33     | 658, 0.31     | 660, 0.33            |
| 2048 | 2,628, 1.98  | 2,672, 1.61   | 2,632, 1.39   | 2,640, 1.26          |
| 4096 | 10,512, 7.18 | 10,688, 5.34  | 10,528, 5.44  | 10,560, 5.04         |

`Decode` of 8192 by 8192 was killed at the cap after 11 seconds. Each
doubling is four times the memory, and the sample limit admits 16384 by
16384, which at that rate is about 168 GiB; that last figure is the rate
carried on, not a run. The same header with one precinct to a resolution
costs 145 MiB at 4096 and 2,317 MiB at 16384, which is what the sample limit
means to allow. The number of layers and of resolutions does not change the
memory: 65,535 layers cost the same at 1024, and six resolutions the same in
a 102-byte file. The progressive
decoder was given 33 empty packets, the first precinct of each resolution,
which is what it needs before it reconstructs at full size. `main` measures
the same, and the code came in with 1ae0464, so every release from v1.5.1
has it. OpenJPEG 2.5.4 does as much with these files (541 MiB at 1024 and
2,156 MiB at 2048 before it gives up on the tile), so this is how a decoder
that builds its precincts first behaves, and not a slip peculiar to this
one. These figures are from `main` at 73c89d8 and the releases; 5a406ff then
deleted a tree of resolutions that the tile decoder built and nothing read,
and a precinct has cost about 1.6 KB since: 545 MiB at 1024.

Input length cannot bound a decode as it bounds the index, because a decode
has to go on reading a file that was cut short. What it can do is tell
which files to hold to a number. A packet is at least one byte, so a
codestream with fewer bytes than its tiles have packets cannot be complete,
and only such a codestream is held to the budget: `maxDecodedPrecincts`,
2^19, which at the 1.9 KB a precinct cost when it was set is about the
gigabyte the sample limit allows the coefficients, and at 1.6 KB about 800
MiB. The count is the header's, over the tiles that hold
data, taken in 64 bits before a plane is allocated. A complete file is
decoded whatever its partition; a truncated one is refused only if it is
also past the budget; a header with nothing behind it is held to the budget.
The refusal names the precinct partition, the count and the budget, and
allocates nothing: under a megabyte in each entry point for the 1280x1280
header of the test, which costs each of them about 850 MiB without it. The
progressive decoder is fed packets and holds no codestream to measure, so
for it the budget stands alone, and its documentation says so. The sample
limit is a constant with no public setting, and the budget is another beside
it; neither refusal wraps a sentinel error.

That was a stopgap, and what it left was that a header could still cost a
gigabyte that it had not earned. The lasting fix is to set up a precinct
when the walk first reads a packet for it, with the counts the walk needs
taken from arithmetic, so that a reader's precinct memory follows the
packets the input holds. That is `refactor/lazy-precincts`, below.

Defect 58 needed no hostile file. `ProgressiveDecoder.Reconstruct` built
the table of a whole resolution's precincts again for each precinct it
decoded. A valid 128x128 image under the smallest precincts, 43,189 bytes in
5,632 packets with every packet fed, took 20.9 seconds to reconstruct where
`DecodeFloat` takes 0.01; 64x64 took 1.87 and 32x32 0.13, sixteen times for
each doubling. The table is now built once for each component and
resolution of a tile: 0.01 seconds for the 128x128 image, and 3 MiB where it
was 2,079 to reconstruct OpenJPEG's 2,136-byte file of a 64x64 image. That
file and OpenJPH's are the fixtures (`smallest-precincts.j2k`, `.j2c`), and
making them found an oracle hazard: `opj_compress` does not write an image
that codes badly under this partition, it stops with "only 0 bytes remaining
in output buffer", and `ojph_compress` will not write a precinct of one
sample.

Defects 59 and 60 came from asking the same question of every field. What
follows is the sweep as it first ran, under the precinct budget; what it is
now is with `refactor/lazy-precincts`, below. A
header is built field by field in the test (`headerspec_test.go`), 55 of
them, each field at the most the header checks admit, alone and in the pairs
that multiply: dimensions with the precinct exponents, with the code-block
size, with the resolutions and with the layers; the component count with
each; the tile count with each; subsampling by 255 with each; and the top of
the reference grid with each. Each goes through eight entry points and is
held to what it declares: a fixed 16 MiB, 64 bytes for each sample of the
planes it returns within the sample limit, and 2,560 for each precinct
within the budget. 48 of the 55 run in the suite
(`TestHeaderExtremesCostNoMoreThanTheyDeclare`), and so on linux/386; the
other seven declare as much as the limits allow, cost gigabytes by right,
and run on request under a memory cap (10.7 GiB at the most, of 18). None
panics. All 411 measurements are
within their allowance but six, which are defect 59. One header is kept out
of the packet index altogether: a grid of 2^31-1 under a component
subsampled by 255 is 88,889 precincts of 32768x32768, inside the precinct
budget, and the index would set up their 17 thousand million code-blocks. A
run of it was killed at a 6 GiB cap.

The sweep protects the machine it runs on, which it did not at first. It was
run once on the host after the index's rule had been loosened, that header
ran away in the index, and the test process held 36 GB before it was stopped
by hand. Every call in it now runs under a heap guard
(`underHeapGuard`): a goroutine reads the heap every two milliseconds and
ends the test binary, naming the header and the entry point, once it has
grown by a gigabyte, where the most any of the 48 allocates by right is 151
MiB in all.
Shown under a 6 GiB container cap on two copies of the tree. With the
precinct budget taken out, the binary stopped itself in 4 seconds at "the
sample limit under the smallest precincts, Decode", 1,191 MiB grown, and
the container had used 2,424 MiB. With the line that keeps the runaway
header out of the index deleted, it stopped in 3 seconds at that header and
`BuildPacketIndex`, the container at 959 MiB. The budget tests run under the
same guard, and `CONTRIBUTING.md` makes it the rule for any test of a
resource bound. The guard has a test of its own, so that it is shown on
every platform the suite runs on and not only where those two runs were
made: `TestTheHeapGuardStopsARunaway` starts the test binary again as a
child that keeps a megabyte more each millisecond under a guard of 32 MiB,
and the child has to have been ended by the guard, with its exit status and
its message, before the heap has grown by 128. With the guard's comparison
taken out, the child reaches the 512 MiB it gives up at and the test fails.
A header marked with an open defect is let have a little over what the
defect is measured to cost: 8 bytes for each sample of the whole image,
where defect 59 measures 6. Without that the run of every header on request
stopped at the first of them.

Defect 60 was time. The tile decoder's walk visited every packet the header
describes after the data had run out. Reading an absent packet does nothing,
but the number of them is the layers times the precincts, both the file's to
choose: a 103-byte file declaring 65,535 layers over the 5,472 precincts of
a 128x128 image, with one empty packet of data, kept a decode walking for
5.8 seconds, 16 nanoseconds a packet, and the precinct budget of the time
admitted a hundred times the precincts, where a header may now describe any
number. It only showed when the data ended exactly on a
packet boundary; a header whose first packet already runs past the data
stops the walk as an overrun, which is why the first measurements of 57 saw
no effect of the layers. The walk now ends where the data does
(`TestTheTileWalkEndsWhereTheDataDoes`), and a corpus of 27,552 results is
unchanged by it.

Defect 59 is open, and this is how it was found; what it is since precincts
are built as their packets arrive is further down. A code-block's state is
set up with its precinct, 96 bytes each with its share of the tag trees as
measured below, and the smallest code-block is 4x4 samples. At full
resolution that is about 6 bytes a sample and the sample limit
bounds it with the samples. Two paths are outside that. A decode at a reduced resolution is
held to the samples of the planes it returns and sets up the code-blocks of
every resolution; and the packet index has no sample limit at all, because
indexing an image too large to decode is what it is for. One precinct to a
resolution, 4x4 code-blocks, a 96-byte file: `BuildPacketIndex` allocates
96 MiB at 4096x4096, 1,536 at 16384x16384 and 6,144 at 32768x32768, and
`DecodeConfig` at a reduction of four 97, 1,545 and 6,180, four times for
each doubling and nothing in the way of the next. The byte count cannot
tell these files apart as it does for precincts, because a code-block that
contributes nothing costs a file nothing. Building a precinct's code-blocks
when its first packet is read, the fix planned for 57, covers this too; a
budget in the meantime would be a count of code-blocks with no test of
completeness to soften it, and would refuse valid images, so none was
added. The suite carries one such header marked as this defect, which fails
when it stops costing more than its allowance.

So what was and was not bounded when `fix/position-walk-32bit` landed was
this. The planes a decode
returns are held to 2^28 samples. A codestream that cannot be complete is
held to 2^19 precincts in every decode and in the index, a little under a
gigabyte, and to 2^22 packet records in the index, about 2.3 GiB; the
progressive decoder holds every reconstruction to the same precincts. A
decode at full resolution sets up no more code-blocks than its samples
allow, about 6 bytes a sample at the smallest. What a header of about a
hundred bytes can still do is make `BuildPacketIndex` or `ExtractPackets`,
or any decode given a `Config` with `ReduceResolution` above zero, set up
code-blocks without limit: 1.5 GiB for 16384x16384 in 4x4 code-blocks, 6
GiB for 32768x32768, four times for each doubling.

Defect 63 is open, and was found by the test that holds a prefix's index to
the whole file's. When a packet's body is cut off by the end of the data,
the reader stops reading that packet and goes on to the next from where it
stands, which is inside the cut packet's body. OpenJPEG's file under the
smallest precincts cut to 139 bytes: the packet that should begin at 140 is
listed at 138, one byte long. The count of packets is right and the packets
before the cut are where the whole file has them, which is what the test
asserts; what is listed after the cut is not the file's. In a decode the
same thing reads those leftover bytes as packet headers, and for an HT
codestream they often signal more than one coding pass, which is refused as
something the file does not have. Of the 168 cuts, to eighths, of the 24 HT
files under `testdata`, 47 are refused as "an HT code-block with refinement
passes", 112 return samples and 9 end in the header. While a cleanup pass
above the lowest bit-plane was refused (defect 62), 14 of the 112 were
refused as that, which they are not either; such a block is decoded now, so
those cuts return samples again, as wrong as the rest.
There is no oracle to hold a fix to for Part 1,
because `opj_decompress` refuses every codestream cut inside a packet (25 of
25 tried); `ojph_expand` reads some cuts of an HT file ("File terminated
early") and gives up on others. Ending the walk at a packet whose body is
cut is one line; what a truncated decode then returns changes with it, and
that needs its own measurement. It is one part of the decision row 30 is
waiting for, what a decode of a truncated codestream should return, and
should be settled with it.

Defect 64 was in the sweep's table and not in its failures. Four of its
headers were refused by `Decode` after an allocation: 34, 7, 2,186 and 138
MiB before "unsupported number of components", for 16, 256, 4,096 and
16,384 components. Each was within what the header declares, so the sweep
passed them. The refusal is `createImage`'s: an `image.Image` is one, three
or four channels, and the switch that builds one refused any other count in
its default branch, which is the last statement of a decode. Nothing in
between depends on the count being wrong, and it is in the header, so
`decodeTiles` now asks before it allocates a plane, after the sample limit
and the budget for an incomplete codestream (of precincts then, of
resolutions since), so that those refusals keep their place. What
changes besides the cost is which error a file gets that has an unsupported
count and is also damaged: the count's, where it was the damage's. The
planar decodes never went through `createImage` and return any number.

`refactor/lazy-precincts` is the lasting fix for 56 and 57. A reader builds a
precinct when it first reads a packet for it that is not empty, in the tile
decoder, the progressive decoder and the packet index. A resolution's
partition (`precinctSet`) is arithmetic on the header and is kept apart from
the precincts that have been built; a tile's partitions (`precinctGrid`) are
a count each until a packet names one; and `readPacketInto` reads the bit
that says whether a packet is empty before it asks for the precinct. The
index also stopped storing the packets a codestream does not reach: for each
tile it keeps where the walk stopped, `Len` counts the rest from the header,
`AllAddresses` and `ExtractPackets` list them by running the walk again, and
`GetPacket` answers for one by the header's arithmetic. `Range` and
`PacketsForRegion` never offered them.

That it changes nothing a reader returns was an argument, and had no test.
The argument is B.10.3: an empty packet is one zero bit, read without looking
at the precinct's tag trees or its code-blocks, so a precinct that has had
only empty packets is exactly as it would be built, at whatever layer its
first other packet comes. The test keeps the old build behind a hook
(`eagerPrecincts`) and reads every codestream both ways: the 81 in testdata,
whole and cut to eighths, and 38 headers of the sweep, 6,860 answers each
way through ten entry points, and eight codestreams cut after and inside
each of their 690 packets. Same samples, same errors, same index. A corpus
of 28,920 results (135 files whole and cut to eighths through nine entry
points, and 1,920 encodes decoded back) and the index of every prefix of
115 codestreams are what they are on `main` at c8872d6.

The case the argument turns on is a precinct whose packet in the first layer
is empty and whose first packet that is not comes later, and no encoder here
writes one. OpenJPEG never writes an empty packet: every packet of the seven
layered files made for this has its first bit set. This package's encoder
puts something of every code-block in the first layer. OpenJPH writes one
layer. So `lateLayerCodestream` builds one with this package's packet
writer, 32x32 in 16 precincts of four code-blocks and three layers, ten of
the precincts with their first packet in a later layer, and the gate has
OpenJPEG decode it to its source. Of the conformance codestreams p0_16.j2k
has four such precincts of four, found by counting first bits. What the
built codestream is for: a reader that keeps the precincts it builds in the
order it reached them, and not at their own index, reads every codestream
in testdata and every cut of each exactly as the eager reader does, and
fails only on this one.

Two more oracle hazards came out of making the layered files. `opj_compress
-TP R` and `-TP L` fail ("failed to encode image: opj_encode") whenever `-c`
gives a precinct partition, so the fixtures in tile-parts have one precinct
to a resolution. And `-SOP -EPH` fails the same way with a precinct
partition and more than one layer over 4:2:0 components, so those fixtures
have neither marker.

With no budget at all the sweep found what the precinct budget had been
bounding besides precincts (defect 65). A reader sets a tile up when it has
data, every resolution of every component, whether or not a packet comes for
it: 38 MiB in `DecodeFloat` for one tile of 16,384 components in 33
resolutions, a 49 KB header, and 166 MiB for 33 tiles of 16,384 components
in one resolution, a codestream of 50 KB with one packet a tile (161 in
`DecodeInt16`, 102 in the progressive decoder, 59 in the index). A
codestream may open a tile with every 15 bytes, so that is megabytes for
each byte of input, and `main` refused all of it because each of those
resolutions has a precinct. So the two-part rule stays and counts what is
still set up from a header: `maxDecodedResolutions`, 2^19 resolutions of
tile-components, for a codestream with fewer bytes than its packets, and
alone in the progressive decoder. That is 29,000 tiles of three components
in six resolutions, where the precinct budget was 2^19 precincts, so the
progressive decoder now reconstructs an image of any number of precincts.
The index of a header that describes more than its file holds is not
refused at all: the file of 3,901 bytes that was given 4.7 GiB is indexed
for 41 KiB, and the one of 1,400 empty tile-parts under 2,000 layers for 1.6
MiB. `ExtractPackets` returns a `Packet` for every packet the headers
describe and keeps a refusal for an incomplete codestream that describes
more than 2^22; `AllAddresses` has no error to refuse with, and its
documentation says what it costs. What would let the resolution budget go is
a tile whose components are set up as their packets arrive, which is
`internal/tcd`.

The budget had hidden one loop. Under POC a walk looks at each precinct of
the resolutions a progression names, to learn what the progression adds,
and is held to a number its data could hold; it asked after looking. A
header with a POC marker segment and 2^60 precincts at its highest
resolution kept the index looking. It asks first.

Defect 66 came out of the sweep's own base. Its headers ended their
tile-part with a Psot of 0, and a tile-part that runs to the end of the
codestream was handed the EOC marker as its last two bytes of data. A.4.2
has it hold the data until the marker. 0xFFD9 read as a packet is a packet
that is not empty, so a header with nothing after SOD had a precinct named
and built: 24 MiB in the index of the largest image. No whole file shows
it, since its walk has ended before it reaches them, and a file given a
Psot of 0, with its EOC and without, reads as it did. The sweep's headers
now hold one byte, an empty packet, so that a decode opens the tile.

What is left of defect 59 is one precinct where it was all of them. A
precinct that a packet names is built whole, a state for each code-block
and its tag trees, 96 bytes a code-block. A header with nothing behind it
costs its samples and no more at every entry point. One byte that names a
precinct of 512x512 code-blocks costs the index 24 MiB; six bytes that
reach the highest resolution of 4096x4096 in 4x4 code-blocks cost the index
72 MiB and a decode at a reduction of four 73, and of 16384x16384 1,152 and
1,161; and one byte after an 81-byte header for 32768x32768 in one
resolution of 4x4 code-blocks costs the index 6,144 MiB, which is the most a
precinct can hold: a precinct is at most 32768x32768 samples (Table A.21)
and a code-block at least 4x4, 2^26 to a band. Four headers of the sweep are
marked as this defect and fail when they stop showing it. Allocating a
code-block's state when it is first included is not enough to close it,
which is why it is its own branch: every packet that is not empty visits
every code-block of its bands in the header loop, and the block decode
visits them again, so the time stays proportional to the code-blocks a
precinct has even when nothing is allocated for them. The header loop has to
pass over what a tag tree has ruled out, the included blocks have to be kept
in an ordered sparse set, and tag-tree nodes allocated when a decode first
descends to them, inside 2% on ordinary files and exact to the bit.

A band of one code-block, which is three bands of every four under 2x2
precincts and the lowest resolution of most images, keeps the one node of
each of its tag trees in the band: a precinct of three such bands was 1,690
bytes in 46 allocations and is 876 in 10.

The sweep is now 59 headers through eight entry points, each held to a fixed
16 MiB, 64 bytes for each sample of the planes it returns and 320 for each
resolution of a component of a tile it opens, and to nothing for its
precincts. 52 run in the suite; seven cost gigabytes by right or by
defect 59 and run on request, under a cap of 18 GiB, of which three runs
used 6.5, 11.8 and, once it collected between measurements, 5.3. Of
425 measurements 293 are decoded, 126 refused and six marked defect 59, and
none panics or passes its allowance but those six. The header that took 36
GB of the machine through the index, a grid of 2^31-1 under a component
subsampled by 255, is in the index's column again and costs it nothing.

The first run of the whole sequence on this branch failed in the sweep three
ways, each in a build the tightened allowance had not been run under. Under
the race detector 16,384 components cost `DecodeFloat` 335 MiB against an
allowance of 272, where an ordinary build costs 11: `sync.Pool` drops at
random what is put back there, and the wavelet's pool then makes its 16 KB
scratch buffer anew, about once a component, 317 of 330 MB in a profile.
`main` cost 471 and passed, because its term for precincts had been
covering what a tile's components cost to set up; with that term gone the
header passed only where the fixed 16 MiB happened to cover it. So the
allowance has a term for what is still set up from a header, 320 bytes for
each resolution of a tile-component (defect 65), and that header is at 45%
of it under the race detector. On linux/386 the byte that names the first
precinct of the largest image costs the index 12 MiB, half of the 24 where
a pointer is 64 bits and inside the fixed 16, so its mark failed as a
defect that no longer shows; it is marked where a pointer is 64 bits, and
the header of 4096x4096 in 4x4 code-blocks shows the defect on both, 37 MiB
on 386. Under the build that poisons what goes back to a pool, a
`DecodeFloat` of 16,384 components took 24 seconds in three runs of six
and 0.2 in the others, against a limit of 20. The wavelet transforms keep
their scratch in a pool at the size of the widest line they have been
given, that build overwrites the whole of a pooled buffer at every return,
and the image of one row, 2^20 samples wide, comes earlier in the sweep:
16,384 components paid for its megabytes once each, when no collection had
emptied the pool in between. On `main` the same header's `Decode`
allocated 137 MiB before it refused the component count, and six runs
there had nothing over a second; defect 64's fix and the precincts no
longer built took that garbage away. The sweep now collects twice before
each measurement, which empties the pools, so that a header is timed and
charged for itself: poisoned it takes 2.3 seconds where it took 6 to 11,
and on emulated linux/386 20 where it had taken 418. Of the table's 425
measurements 16 moved, all in the three headers of one row or one column,
which now pay for their own scratch, 8 and 16 MiB. The term for
resolutions goes when defect 65 is closed.

So that the sweep's isolation does not hide what it was isolated from, the
sequence is measured where it matters, in an ordinary build
(`TestAScratchBufferLeftInThePoolCostsALaterDecodeNoTime`): the image of
one row, then 16,384 components, on one processor with the collector off,
so that the row's scratch is still in the pool, which a second decode of
the row confirms by allocating 4 MiB less than the first. Each component
is then handed 4 MiB to transform one sample in, and it costs nothing: 81
ms from empty pools, and from 82 to 98 after the row in three runs. With
the pool overwriting what it is given back in every build, which is the
mutation that holds the test, it is 24 seconds.

Defect 67 is time, and it was found by reading and then measured. The
standard writes the positional orders as loops over every sample position of
a tile, with a test at each of whether a precinct starts there (B.12.1.3 to
B.12.1.5). From v1.5.1, the first release to walk positions at all (v1.5.0
read PCRL and CPRL as one precinct to a resolution), the walk stepped a
lattice in place of every position: across by the greatest common divisor
of the precinct spacing of every resolution of every component the
progression covers, and down by the same, and at each point it tested every
one of them. For RPCL the lattice is taken a resolution at a time, which for
one component is that resolution's own precinct grid, every point a start;
that is why RPCL was spared. PCRL and CPRL have the position outside the
resolution, and one lattice has to serve them all. A precinct's spacing on
the reference grid is XRsiz times 2^(PPx+NL-r) across and YRsiz times
2^(PPy+NL-r) down, and the two exponents are the file's to choose apart: a
resolution whose precincts are two samples across and 32,768 down, and
another the other way round, make a lattice of two by two with a precinct on
one point in thousands.

*What the time followed.* The points of the lattice, times the resolutions
and components tested at each. Measured on d9b1daf in a container, each
case its own process, with `ExtractPackets` on a header and one byte, which
walks the whole tile: the area of the grid to the first power (0.33, 1.2,
4.7 and 18.2 s at 16384x8192 and each doubling of both sides, and 1.15 s
for four times the width or four times the height alone); the finest
spacing across and the finest down, wherever they are found (half the time
for either exponent one larger, 2.3 s; the same time, 4.4 s, for 81,920
precincts in place of 49,152 on the same lattice; a millisecond where both
resolutions are fine the same way, or there is no partition); the components to the
first power (4.7, 8.8 and 17.3 s for one, two and four); the resolutions
about so (2.4, 3.4 and 6.0 s for two, three and six on one lattice). The
subsampling of a component stretches its spacing as an exponent does (1.1 s
for one component subsampled 2x2), and two components subsampled 1x255 and
255x1 are a second way to the same shape. The count of precincts is not in
it. With data, an index or a decode walks until the data is used up, and
the time follows the file's size: a file of n empty packets on a grid n
samples wide spends half of them on the first row of the lattice and has
the other half to pay a row of n/2 points for each, so the second power of
n while rows with one precinct last. With one component those are the
16,383 rows between two of the tall precincts (0.56, 2.2, 4.5 and 9.2 s
for 16, 32, 64 and 128 KB: four times, then twice); with two subsampled
components there are 255 times as many (1.2, 4.7, 18.7 and 71 s: four times
at each doubling).

*How old, and where.* The 87-byte file takes `BuildPacketIndex` 5.6 to 6.0 s
in PCRL and 0.8 to 1.0 s in RPCL and LRCP on v1.5.1, v1.5.12 and c8872d6,
and 3.9 GiB in all three orders, which was defects 56 and 59. Those releases
recorded every packet a header describes, so the walk over the whole
lattice was inside the index. Since `refactor/lazy-precincts` the index
stops where the data does and takes a millisecond for that file, and the
whole walk is in the two calls that list what a codestream does not reach,
`ExtractPackets` and `AllAddresses`. The file of 64 KB in two subsampled
components was not indexed in 200 s on either release. Of the larger files
with data, c8872d6 refused the indexes for their precincts, and its reduced
decode, like the indexes and decodes of both releases, was ended by a 4 GiB
cap within two seconds.

*The smallest that costs a second.* To list: 86 bytes, a header of
32768x16384 with nothing after SOD, 1.1 s in `ExtractPackets` and in
`AllAddresses`. To index: 16,473 bytes in two subsampled components, 1.2 s
(12,377 bytes: 0.65 s). To decode at a reduction: 12,390 bytes in six
resolutions, 0.85 s.

*A full decode.* Inside the sample limit a tile's lattice has at most 2^26
points, so it is bounded: a decode of 16384x16384 in two resolutions with
16,384 empty packets took 7.9 s in PCRL and CPRL and 7.3 in LRCP and RPCL,
and in 33 resolutions 14.0 s against 9.7. With the fix the orders are within
half a second of each other in both.

*RPCL was not quite spared.* Over components that are subsampled
differently its lattice is the common divisor of theirs: listing the
2,492,000 packets of a 2097152x2097152 header of two components took 0.80 s
in RPCL and 0.04 in LRCP.

*Now.* The walk goes from one precinct's start to the next (`eachStart`).
The resolutions of components that have the same spacing and the same
corner share a grid; a queue holds the grids by the next row each has
precincts on, and for a row a second queue holds that row's grids by their
next column. At a position the precincts of the grids that start there are
visited component by component with the resolutions of each in order, which
is the nesting of all three orders, since RPCL walks one resolution at a
time and CPRL one component. What is visited is what the lattice walk
visited, in the same order, because a point of the lattice that is on no
grid's row, or on no column of a grid that has that row, was one where the
test failed for every resolution of every component. That is held two
ways (`TestThePositionWalkVisitsWhatTheStandardsLoopsVisit`): against the
standard's three loop nests written out over every position of 607 tiles
up to 80 samples a side, with the precinct taken as "the next precinct, k,
if one exists" and not worked from the position, for the whole tile and for
a part of it such as a progression order change names, 360,183 packets; and
against the lattice walk as it was, kept in the test. The old walk passes
the same comparison, so the order was never wrong, only what it cost. The
time of all three orders is held to LRCP's for as many packets, which has
no position in it, twenty times and a margin
(`TestThePositionWalkTakesTheTimeOfWhatItVisits` on the walk,
`TestAPositionalOrderIsReadInTheTimeOfItsPackets` on `ExtractPackets`,
`AllAddresses`, `BuildPacketIndex` and a reduced decode): half a second and
a second before, half a millisecond now. The sweep has `ExtractPackets` as
a ninth entry point, which it had not been run through, with 32 bytes
allowed for each packet it returns, and two headers of 90 bytes for this
defect, PCRL and CPRL over two subsampled components, which took it 37 and
36 s against the sweep's 20 and take 3 ms. It is 61 headers and 494
measurements now, under the cap as before (145 s, 5.3 GiB at the most):
329 returned, 158 refused, and seven marked defect 59, the byte that names
the largest image's precinct costing `ExtractPackets` what it costs the
index. Where a precinct starts is said in one place, the grid
(`startGridOf`), and what the walk calls at a start is the index
arithmetic alone. The first version kept the lattice walk's test beside
it, and the whole harness showed what that costs: the mutation that puts
defect 52's corner test back survived, because the walk no longer offered
the corner to a test that could say no. It is pointed at the grid now and
is killed as before. Four mutations of this branch's own: every column of a
row looked at with the test of a start made at each, which the comparison
with the standard passes and the time tests kill, and three of order, a
grid taken to start on every row, the precincts at one position taken grid
by grid, and the start at a tile's corner left out. The files above with
the fix:
1 to 5 ms to list, 19 ms to index 131 KB (17 in LRCP), 37 ms for the reduced
decode, and 0.065 s for RPCL's 2,492,000.

Defect 29 was made repeatable first and right afterwards. A precinct's packets
are now read together in quality-layer order, as far as they have arrived
without a gap, and a three-layer file reconstructs what OpenJPEG decodes at
every prefix of its layers: exactly for a reversible file, within one count
for an irreversible one (`TestTruncatedPassesThroughProgressiveDecoder`).
Defect 32, the precinct smaller than its code-block, was a different fault in
the same function: a code-block was placed by the declared code-block size,
where B.7 clips the partition to the precinct. It is fixed, and held to an
OpenJPEG file with 32x32 and 16x16 precincts under 64x64 code-blocks
(`TestProgressiveDecoderPlacesClippedCodeBlocks`).

Defect 39 was found while fixing 26 and is not the same fault: 26 decoded
passes the codestream did not hold, and 39 cannot find passes it does hold.
The packet reader takes one length for each contribution, and an HT block's
cleanup pass and its refinement passes are separate segments with a length
each, which is how OpenJPEG's `opj_t2_read_packet_header` reads them. The HT
block decoder is also handed all of a block's bytes as one cleanup segment.
No tool here writes an HT block of more than one pass, so this is read and not
measured. It is refused by name now, where the pass count is read: a packet
that signals a second pass for an HT code-block ends the decode with
`ErrUnsupportedFeature` before the missing length can be misread
(`TestHTRefinementPassesAreRefused`). Reading the two lengths is still to do.

Defects 10, 13 and 16 are each several things, and they did not all end the
same way. Of the code-block styles, reset, vertically causal context and
segmentation symbols are decoded, and bypass and termination on each coding
pass are refused. Of the markers in defect 13, QCD, QCC and POC in a
tile-part header are applied, and so is a COC or QCC that is in force for
every component; a COC or QCC that sets one component apart, an RGN whose
code-blocks reach below its shift, PPM, PPT, and a COD or COC in a tile-part
header that changes the tile's coding style are refused. For defect 16,
`Decode` refuses components of different precisions, which an `image.Image`
cannot hold, and `DecodeFloat` returns each at its own.

"Refused by name" in the table means a decode returns an error that wraps
`ErrUnsupportedFeature` and says which feature the file needs, at every entry
point that returns samples, with a test for the refusal, a test that the
nearest thing the decoder does read still decodes to the same samples, and a
mutation that takes the refusal out. It is a state and not a fix: the feature
is still to be built, under C below. Defects 40 to 43 were found on the way,
each by holding a decode to OpenJPEG's on a file this library's encoder would
not have written.

Defects 8, 9, 14 and 21 were the lossy path. For 8, a tiled image was
quantized after QCD had been written, with a step the marker did not carry;
tiles are now transformed first and quantized with the marker's steps, and
OpenJPEG and OpenJPH decode 360 tiled configurations inside the bound each
file's own QCD implies. For 9, the tile decoder dequantized every tile as if
it began at the origin; it walks the subbands at the tile-component's own
coordinates (Equation B-15), and tiled irreversible files from both references
decode to within one count of each writer's own decode, with image and tile
offsets as well. One part of 9 never reached a sample: the band rectangles
`TileDecoder.initBand` built were not Equation B-15, and nothing on the
decode path read them. That code is deleted (`refactor/decoder-leftovers`):
`InitTile` built a tree of resolutions, bands and code-blocks for every tile
and no one read it. The skipped test that held the standard's rectangles
against it went too, so that part of the defect was in code that no longer
exists; its hand-worked rectangles are asserted on the geometry the codec
does use (`TestTileGeometryHandWorkedOffsetTile`), which has them right. For
14, the inverse color transform read components already rounded to integers
and truncated its own result; the three components stay in floating point
through it and are rounded once, an exact half to even, as OpenJPEG's
`lrintf` rounds. For 21, the forward transform's output was rounded before
the wavelet; it is not now, and 8-bit RGB at Quality 100 decodes exactly
through OpenJPEG, OpenJPH and this library at two to six resolutions (90
files, tiled and untiled, both coders). At one resolution it is within one
count, on at most 6% of samples (18 files), and that part is open: the file's
QCD there gives a step of half a count in each of Y, Cb and Cr, and the
inverse transform's rows can carry a quarter of a count in each past a half.
`Options.Quality` now says what was measured.

Defect 44 was met while holding `ProgressiveDecoder` to the committed lossy
fixtures and has nothing to do with quantization. `bestReduction` asked every
tile that has data for a packet at each resolution; a tile two samples wide
has none at a resolution it does not reach, so the decoder took the data for
not yet arrived and reduced to the lowest resolution. There it failed on the
tile that reduces to nothing, with the error of defect 31 ("empty bounds
0x2"), and once that was fixed it returned the lowest resolution, 5x4 for the
40x30 image, with every packet fed. A resolution with no samples has no
precinct and so no packet (B.6), and `bestReduction` now passes over it.
`ojph_gray16_40x30_t19x13.j2c` is back in the progressive half of
`TestLossyOracleFixturesOtherEntryPoints`.

Defects 31 and 44 were expected to be one fault and are two that met. With
every packet fed, the fix to `bestReduction` is enough by itself: the
decoder stays at full resolution, where no tile of these files is empty, and
the refusal of defect 31 is never reached. Fed less, so that it is rightly
at a resolution where a tile holds nothing, it needs the fix of defect 31 as
well. `TestProgressiveDecoderReconstructsWhereATileReducesToNothing` is that
case, held to `opj_decompress -r 1`, and it fails with either fix taken out
(12x8 for 23x17 without the fix to `bestReduction`, "empty bounds 16x0"
without the fix of defect 31).
Defect 19 is neither: the tile-components were always placed by their own
ceilings, and only the size of the plane they were copied into was reduced
as a length. Its fix reduces a corner that may be the last of the grid,
2^31 - 1, where the length it replaced was small; the ceiling is
`codestream.CeilShift` for that, and `TestReducedGeometryAtTheTopOfTheGrid`
holds it on linux/386, where a ceiling that adds first returns a negative
size (measured in a 32-bit container: -2,147,483,617 samples for 31).

Defect 71 is defect 19's fault on the one path its fix does not reach. With
a `DecodeArea` the output is sized from the area, and `decodeRegion` takes
the area down a resolution by reducing its corners as counted from the
image's corner. Each reduces on the reference grid, where the image's
corner is at its offset. Measured against `opj_decompress -d -r`, which is
given the area moved by the offset since it counts from the grid's origin.
A 61x43 image at (7, 5) (`opj_compress -d 7,5 -n 4`), asked for whole as
the area: 31x22 one level down and 16x11 two, where the oracle, and this
library asked with no area, return 30x21 and 15x10; of five areas, three
differ from the oracle one level down and four two down. A 256x256 image at
(97, 61) in 32x32 code-blocks: of five areas at one, two and three levels
down, eight of the fifteen differ, in size (12x12 for the oracle's 13x13)
or in samples. With no offset every one is the oracle's, the 25 below full
resolution on the two images as well as the ten at it. At full
resolution the areas of the second image are wrong too on this branch,
which is defect 55; the other branch's fix for it (e0c6e32), with this
branch's applied to it in a scratch tree, returns the oracle's at full
resolution and the same eight and seven wrong below it. So the two fixes
do not meet here, and the one that joins them waits for 55 to land: it is
in `decodeRegion` and has to agree with how the code-block test then takes
the offset.

*Now.* On defect 55's base the fix is in `decodeRegion` alone: each corner
of the area is reduced on the reference grid, ceil((XOsiz + x) / 2^n), less
the reduced corner of the image. The code-block test did not need to agree
with anything: it is not reached under a reduction, since the region that
drives it is set only for an unreduced decode, and an area with a reduction
only crops the output. Held to `opj_decompress -d -r` by
`TestDecodeAreaAtAReducedResolutionIsCutOnTheReferenceGrid` on committed
files (whose three references are also the hand-worked crops of OpenJPEG's
whole reduced decodes), by mutation
`decode-area-reduced-from-the-image-corner`, by four gate rows on an image
at (97, 61), two of them with tiles from (65, 35), and by three inventory
records, one with 4:2:0 components. All four gate rows fail on 6800631 and
on the head defect 55 was fixed at (9405cc8), with 297, 298, 1,195 and
1,196 of their 300 and 1,200 samples differing.

Defect 27 was two faults, and wider than its row says. The exponents were
`precision + i/3` over the subband's index, where E.1 has the precision plus
the band's gain: one short for all three detail bands of the coarsest level,
HH as well as HL and LH, right for the next level, and one too many for each
level after it. And two guard bits were declared whatever the coefficients
needed. It was not a 16-bit fault. Of 1,080 full-range images (8- and 16-bit
gray, RGB, 16-bit RGBA, signed 16-bit in one and three components through
`EncodeInt16`; untiled and tiled; 1 to 6 resolutions; both coders) 66 Part 1
files decoded wrong through OpenJPEG and 66 HT files were refused by OpenJPEG
and OpenJPH: 4 of 90 for each one-component kind, 8-bit included, all at three
resolutions, and 18 of 90 for each kind under the reversible color transform,
at two, three and four. The exponents are now the standard's, from one
function the marker and the packet headers share, and the guard bits are
measured over every tile and raised as far as seven, past which `Encode`
returns an error. All 1,080 decode exactly through OpenJPEG and the 540 HT
ones through OpenJPH, the 90 signed three-component ones compared on their
non-negative samples, which is all its tool writes. The standard's exponents
alone would not have been enough: 102 of the 1,080, every one under the color
transform, need a third guard bit. The binary32 path was checked and left
alone; it already measured
each subband over every tile and refused what QCD cannot signal. Both block
coders need the same thing of the marker, a magnitude's bit length no greater
than Mb: with Mb = 7, OpenJPEG and OpenJPH decode an HT block whose largest
magnitude is 127 exactly, and OpenJPH decodes 128 wrong. The lossy path's
`guardBitsFor` asks for one plane more than that, which costs a guard bit in
some files and harms nothing.

One thing measured about a reference belongs here because it shaped fixtures,
and is not a defect of this library: OpenJPEG 2.5.4 does not decode a 16-bit
irreversible codestream to within a count.

    python3 scripts/mkpgm.py w40.pgm 40 30 7 65535
    ojph_compress  -i w40.pgm -o w40.j2c -reversible false -num_decomps 3
    ojph_expand    -i w40.j2c -o a.pgm
    opj_decompress -i w40.j2c -o b.pgm
    opj_compress   -i w40.pgm -o w40.j2k -I -n 4
    opj_decompress -i w40.j2k -o c.pgm

OpenJPH's decode of its own file, a.pgm, is within one count of the source
(110 of 1,200 samples differ) and this library's differs from it on 2 samples,
by one; OpenJPEG's decode of that file, b.pgm, differs from the source on 776
samples, by up to 3. OpenJPEG's decode of its own file, c.pgm, differs from
the source on 747 samples by up to 3, and this library's decode of the same
bytes on 104, by one. With an 8-bit source (the first command without the
65535) c.pgm is within one count of the source and this library is 2 samples
from it. So the 16-bit lossy fixtures and gate rows come from OpenJPH, and
`truncOracleBound` allows the one 16-bit truncated fixture three counts; the
cause inside OpenJPEG has not been traced.

A second thing measured about OpenJPEG, while fixing defect 27: its own
lossless encoder has that fault for three components. It writes the standard's
exponents with two guard bits and measures nothing, and the reversible color
transform's extra bit overruns them.

    python3 -c "
    hx, vy = '------+--+++--+-', '--+--+++++++--+-'
    on = [2 <= y <= 14 and (hx[x] == '+') == (vy[y] == '+') for y in range(16) for x in range(16)]
    open('adv3.ppm', 'wb').write(b'P6\n16 16\n255\n' + b''.join(bytes([255*v, 255*(not v), 255*v]) for v in on))"
    opj_compress   -i adv3.ppm -o adv3.j2k -n 3
    opj_decompress -i adv3.j2k -o out.ppm

out.ppm differs from adv3.ppm on 527 of 768 samples, by up to 158. This
library decodes adv3.j2k to the same 527, so the file is what is wrong, and
with `-mct 0` the round trip is exact. OpenJPH round-trips the image: for it
`ojph_compress` writes one guard bit and exponents of 10 and 11 where OpenJPEG
writes 8 to 10. This library now writes OpenJPEG's exponents with three guard
bits for it; OpenJPEG decodes that exactly, and OpenJPH the HT form. So
OpenJPEG reads the gate's full-range files and writes only the one-component
control.

Defect 53 is in the table because it was found and fixed, whatever its reach
turns out to be. Three kinds of statement are made about it and they are kept
apart here.

*Measured.* The block coder was called directly, with a block and not an
image. With the fixed buffer put back (mutation `t1-mq-buffer-never-grows`), a
64x64 block of noise in 30 bit-planes ends in `index out of range [16384] with
length 16384`. A 64x64 block is 4096 coefficients, the most Table A.18 allows
a code-block, and the buffer held 16,384 bytes for it. Noise codes to 16,068
bytes in 29 bit-planes, which is inside, and to between 16,594 and 16,618 in
30. A block built to cost the coder as much as it can codes to 16,277 bytes in
23 bit-planes, 16,948 in 24, 19,690 in 28 and 21,729 in 31
(`TestEncodeBlockPastTheEstimate`, `TestEncodeNoiseInsideTheEstimate`,
`TestEncodeAdversarialBlock`).

*Read from the code, not measured.* `Encode`, `EncodeHalf` and `EncodeInt16`
code their blocks with this coder when `HighThroughput` is off; `EncodeFloat`
never does. On the irreversible path the step sizes are widened until no
quantization index has more than 28 bits (`maxQuantIndexBits`). The library
has no `recover`, and where there are more than four code-blocks and more than
one processor the blocks are coded on worker goroutines, which a caller's own
`recover` does not reach.

*Not established.* Reachability through the public API was not established:
whether an image exists that makes one of those entry points hand the coder
such a block is not known either way. The fix does not wait on the answer.
Before each bit-plane the encoder makes room for the most one bit-plane can
write, by a bound `mqPlaneRoom` derives from Annexes C and D and
`TestMQPlaneRoomIsTheDerivedBound` checks. If the reach is settled, the row
and this paragraph are to be amended.

Defect 61 was read from the code first, from a field the parser stored and
nothing read, and then measured. OpenJPH is the only installed tool that
writes an NLT marker segment, and `ojph_compress` 0.33.0 writes one form of
it for a `.pfm` input: a single segment, type 3, for every component (Cnlt
65535), with BDnlt equal to Ssiz. It writes that whatever `-signed` says.
Everything else was reached by changing one field of that segment in
`testdata/oracle/float24x16.j2c` and its sixteen-bit twin, and
`ojph_expand`'s treatment of the changed file is the expectation.

| The segment says                | `ojph_expand`                    | This library, before                                                       |
| ------------------------------- | -------------------------------- | -------------------------------------------------------------------------- |
| Tnlt 0, no non-linearity        | decodes, all 384 samples changed | the unedited file's samples, so all 384 differ from the oracle's; no error |
| Tnlt 1, 2, 4 or 255             | refuses                          | the unedited file's samples; no error                                      |
| BDnlt with the other sign       | refuses                          | the unedited file's samples; no error                                      |
| BDnlt with the other depth      | refuses                          | see below                                                                  |
| Tnlt 1 with parameters after it | refuses                          | "failed to skip marker 0x0000", which names nothing                        |
| Tnlt 3 with four bytes too many | refuses, for the length          | the same failure                                                           |
| Cnlt 0 for the one component    | decodes, same samples            | the same samples                                                           |
| Cnlt 1 with one component       | decodes, to other samples        | refuses the header: the index is out of range                              |

"No error" was true of `Decode`, `DecodeFloat`, `DecodeHalf` and
`ProgressiveDecoder`, each on the file of the two it accepts. `DecodeInt16`
refused every one of them as "float data", which for a type other than 3 was
the wrong reason. With BDnlt giving the other file's depth, they did three
things: `Decode` returned the unedited file's samples, and so did
`ProgressiveDecoder` on the sixteen-bit file; `DecodeFloat` returned other
samples, all 384 of them on the 32-bit file; and `DecodeHalf` refused the
file for its depth. Now the first six rows are refused at all five, by
name for all but the sixth, which is a malformed segment; `DecodeMetadata`,
`BuildPacketIndex` and `ExtractPackets` read what they read before, since
the segment moves no packet. The last two rows are unchanged. With three
components and Cnlt naming one, measured by hand on a 40x30 file: the named
component decodes to OpenJPH's floats bit for bit, and the other two to the
same integers, which `DecodeFloat` returns as numbers and `ojph_expand`
writes into its PFM as bit patterns.

One thing the control showed is not this defect and is not changed. On the
unedited sixteen-bit file `DecodeHalf` returns exactly what OpenJPH kept,
the high half of each source pattern, and `DecodeFloat` returns floats that
differ from `ojph_expand`'s in 380 of 384 samples: this library takes a
sixteen-bit NLT component for IEEE binary16 and widens each value, and
`ojph_expand` takes it for the high half of a binary32. Nothing in the
codestream says which was meant.

Type 0 is refused and not decoded. Decoding it means leaving the component
as it was coded, and letting a segment for one component stand in front of a
segment for all of them, which is how OpenJPH reads them; no installed tool
writes either arrangement, so the oracle for it would be OpenJPH reading
edited files. What a gamma or lookup-table segment holds after Tnlt was not
checked against the standard: the reader skips it by its length and the
decoder refuses the type.

What this library writes for NLT is unchanged and was measured again: a
segment for each component, type 3, BDnlt equal to Ssiz, from `EncodeFloat`
and `EncodeHalf`. OpenJPH decodes `EncodeFloat`'s files exactly, and
`EncodeHalf`'s when `HighThroughput` is set. Without it `EncodeHalf` writes
the Part 1 block coder under an NLT segment, and no installed tool reads
that as it is meant: OpenJPH reads only HT codestreams, and OpenJPEG reads
the file with "Unknown marker" and returns the samples before the inverse
transform.

Defect 62 was found from a parameter. The HT block decoder took the number
of bit-planes the packet header leaves a code-block, the band's M_b less the
header's zero-bit-plane count, and read it nowhere. A sweep of the
type-checked library for parameters their function never reads found it
with six others, which were dead or were defect 15 (below, under B4).

*Measured.* That number is 1 for every HT block of every file here: all the
blocks of four files `ojph_compress` 0.33.0 wrote (reversible, irreversible
at two step sizes, and float), and 1,980,794 of 1,980,794 HT blocks decoded
by this package's tests, which read OpenJPH's fixtures and this library's own
output in every mode. Raising each QCD exponent of one of OpenJPH's files by
one raises every M_b by one and changes nothing else, so every block then
has 2. On `testdata/oracle/float24x16-depth16.j2c` so edited, `ojph_expand`
decodes all 384 samples differently from the unedited file, and `Decode`,
`DecodeFloat`, `DecodeHalf` and `ProgressiveDecoder` each returned the
unedited file's samples with no error. On an 8-bit 64x48 image the same
edit gave two answers: this library the source image, and OpenJPH and
OpenJPEG one image between them, within 7 of twice the source's distance
from mid-gray. This note said until 2026-12-22 that OpenJPEG's was a third,
3,048 of 3,072 samples from OpenJPH's. That was a fault of the comparison
and not of either decoder: `opj_decompress` writes a comment line in a PGM
header (29 bytes of header for this image) and `ojph_expand` does not (13),
and the two files were compared from one offset. Read from byte 13 of both,
3,048 of 3,072 bytes differ; parsed, none does. Lowering
the exponents by one, which leaves every block no bit-plane, gives three
again: OpenJPEG refuses the file ("Malformed HT codeblock... 9 zero
bitplanes in 8 bitplanes"), OpenJPH decodes it, and this library returns
an image with 3,033 of 3,072 samples changed and no error, having skipped
every block.

*Read, not measured.* The number places the cleanup pass: 1 is a block coded
down to its lowest bit-plane, and n is one that stops n - 1 above it, whose
decoded values have to be moved up to their place and, where the
coefficient is quantized, set to the middle of what was left out. That is
what OpenJPH's answer looks like, and the standard's own words (ISO/IEC
15444-15 clause 7) were not to hand to check it against. They have been
read since, for defect 70, and say so: see there.

What this refuses, then, is not a curiosity. An HT encoder that meets a rate
by ending a block's cleanup pass above bit-plane zero writes such blocks, so
the files refused are rate-controlled HT files from other encoders. OpenJPH's
encoder never ends one there: it makes a file lossy by its step sizes, which
is why all 1,980,794 blocks here have 1. That no installed encoder writes one
was measured; that others do is said from how the coder is defined, and no
such file was to hand.

*Refused first.* An HT block left more than one bit-plane was refused by
name, at every entry point that returns samples, before it was decoded, and
the parameter was taken out of the block decoder. A block left no bit-plane
was still skipped, for both block coders; that is defect 70, below. Placing
the block was put off for want of an oracle, on the comparison corrected
above.

*Now.* The block is decoded in its place, and the decode is written from
the text. ISO/IEC 15444-15 7.6: "The number of decoded magnitude bit-planes
is found from N_b(x_n, y_n) = S_blk + 1 + z_n", and for 1 <= i <= S_blk + 1
the magnitude bit MSB_i is "mod(floor(mu_n / 2^(S_blk + 1 - i)), 2)"; B.3:
"S_blk = P + P0 + S_skip, where P is the number of zero-bit-planes recovered
from the packet that contains the first contribution for the code-block".
Those are Part 1's magnitude bits, the i-th worth 2^(M_b - i) (ISO/IEC
15444-1 Equation E-1), so what the cleanup pass decodes is worth 2^(M_b -
N_b) times itself, and M_b - N_b is the number of planes the header leaves
the block, less one. A coefficient with N_b < M_b is reconstructed inside
the interval its missing planes leave, "(q_b(u,v) + r 2^(M_b - N_b(u,v)))"
(Equations E-6 and E-8), and this decoder takes the middle, r = 1/2, as it
does for a Part 1 block cut short: the coefficient is the pass's magnitude
moved up, with the half of what was left out below it, and is marked as
holding that half so that dequantization adds no other
(`entropy.HTDecoder.DecodePlaced`).

*Held to.* Files of OpenJPH's with every exponent of the QCD raised by one,
two and three, reversible and irreversible. From the reversible ones this
decoder returns `ojph_expand`'s samples and `opj_decompress`'s, which are
the same, at every entry point that returns samples; from the irreversible
ones, where the edit also halves each step size and the image is the
unedited file's, it is as near each reference as on the unedited file (none
of 1,920 samples from OpenJPH's, 2 by one from OpenJPEG's). The two
references are one check on the reading above, not two: the HT block
decoders of OpenJPEG (`ht_dec.c`), OpenJPH and Grok carry one notice (Aous
Naman, Kakadu Software, The University of New South Wales), and store the
sample as (v_n + 2) << (p - 1), which is the value above in units of a
half. Grok, built in scratch as a third decoder, returns OpenJPH's samples
as well, and for that reason settles nothing more.
`TestHTCleanupPassAboveTheLowestBitPlaneIsPlaced`, mutations
`ht-cleanup-pass-not-placed` and
`ht-placed-coefficient-given-a-second-half-step`, two gate rows that edit
OpenJPH's file on the spot and ask both tools, and inventory records
`ht.placement`, `ht.placement.three` and `ht.placement.openjpeg`.

*Still refused.* A block left no bit-plane (defect 70), where OpenJPEG
stops and OpenJPH halves the block, and HT refinement passes (defect 39),
which refine the bit-plane below the one the cleanup pass ends at and need
the same number. A real file, from an encoder that leaves bit-planes out of
an HT block on purpose, has still not been to hand: Grok's HT encoder
writes one layer and one pass, as OpenJPH's does, and takes no rate.

The refusal had one side effect worth recording. `ProgressiveDecoder`
given this library's own HT file written with both SOP and PLT used to
reconstruct garbage without an error, because the packet index was six bytes
early for each SOP (defect 25); one of the code-blocks it cut that way had
seven bit-planes left, so the file was then refused, for the wrong reason
and with the right effect. A concurrency test had been using that file
(`TestAuditSharedProgressiveHeader`) and was moved to one the progressive
decoder read correctly. Its reconstruction of the old one differed from the
full decode in 4,084 of 4,096 samples, and that of the other such case in
the audit's corpus, a Part 1 file, in 7,679. With defect 25 fixed both
things that needed checking hold: the refusal is gone, and the samples are
the full decode's. The test is back on that file, and the audit compares
both cases (`TestAuditProgressiveMatchesFullDecode`).

Defect 70 is the other end of defect 62: a code-block the packet header
leaves no bit-plane, its count of missing most significant bit-planes P at
the band's M_b or past it, with data to decode. Both block coders skipped
it and said nothing.

*What the standards say.* Read from ITU-T T.800 (06/2019) and T.814
(06/2019), fetched from itu.int for this row. For Part 1, B.10.5: a block
has M_b - P bit-planes "for which coding passes are generated", and "these
missing bit-planes are all taken to be zero". At P = M_b that is every
bit-plane the subband has, so the block is zeros. The packet still gives it
a coding pass, since the count in Table B.4 starts at one, and D.3 says
where a block's passes begin: "The first bit-plane within the current block
with a non-zero element has a cleanup pass only." This block has no such
bit-plane, so no encoder that follows Annex D writes it, and the text has
nothing on decoding its passes. For an
HT block, T.814 B.3 gives the number of skipped magnitude bit-planes as
"S_blk = P + P0 + S_skip", which is P for a block's first HT set, and 7.6
says the cleanup pass yields "N_b(x_n, y_n) = S_blk + 1 + z_n" magnitude
bits, the i-th of them bit S_blk + 1 - i of the magnitude it coded. Part 1
weighs the i-th bit at 2^(M_b - i) (Equation E-1). So the cleanup pass ends
at bit-plane M_b - 1 - P: the lowest when P = M_b - 1, which is every block
OpenJPH writes; above it when P is less, which is defect 62 and confirms
what was only read there; and one below it when P = M_b, where the block
has M_b + 1 bits in a subband B.10.5 gives M_b at most, the last weighing
half a step. T.814 puts no bound on S_blk, and neither text has a rule for
that bit: Part 1's reversible reconstruction knows N_b = M_b and N_b < M_b
(E.1.2.2).

*Measured.* The two files are the same 48x40 image in 16x16 code-blocks
from each encoder, and lowering an exponent in the QCD lowers a subband's
M_b and leaves each block its P.
`testdata/oracle/blocks16.j2k`, OpenJPEG's: its highest HH band has four
blocks, two with P = 2 and two with P = 3 under an M_b of 11. With that
exponent lowered by 8, 9 and 10, which puts two, four and four of them at
M_b or past it, `opj_decompress` 2.5.4 decodes each and reports nothing,
the last two to the same image, 1,090 of 1,920 samples from the unedited
one; `ojph_expand` reads no Part 1 file ("this is not a JPH file"); and
this library returns OpenJPEG's image at every one of the ten steps from 1
to 10, 0 samples differing.
`testdata/oracle/blocks16-ht.j2c`, OpenJPH's, where every block has
P = M_b - 1: with every exponent lowered by one, `opj_decompress` stops
("Malformed HT codeblock. Decoding this codeblock is stopped. There are 9
zero bitplanes in 8 bitplanes."), and `ojph_expand` 0.33.0 decodes it to an
image 1,910 of 1,920 samples from the unedited one. This library returned a
third image with no error, 1,901 samples from OpenJPH's. A scratch build
that decodes each such block and halves every magnitude toward zero returns
OpenJPH's image exactly, so that is what OpenJPH does with the extra bit.
Lowered by two, both stop, OpenJPH with "missing msbs are larger or equal
to Kmax", and this library returned the same third image. With only the
highest HH band lowered, both references still decode the file one level
down, as this library does, to OpenJPEG's reduced image.

*Now.* An HT block left no bit-plane is refused by name at every entry
point that returns samples, at P = M_b and past it
(`TestHTCodeBlockLeftNoBitPlaneIsRefused`, mutation
`ht-block-with-no-bit-plane-not-refused`, inventory records
`ht.placement.below` and `ht.placement.below.more`). A Part 1 block left
none is decoded as it was, as zeros, and is now held to OpenJPEG's decode
of the edited file from every entry point
(`TestPart1CodeBlockLeftNoBitPlaneIsZeros`, mutation
`part1-block-past-its-last-bit-plane-given-one`, inventory record
`mq.no-bit-plane`). A block that is not decoded, for a reduction or a
region, is not judged, as with defect 62.

*Not done.* Decoding the HT block. It would be choosing OpenJPH's reading
over OpenJPEG's with nothing to choose by. A third decoder would settle
what the two disagree on, and no file is known to need it: no encoder here
writes such a block.

Defect 22 was located first and fixed after: the fix changes what `Encode`
writes for an option it already has, and waited to be approved.

*Measured.* At each depth p from 1 to 16 bits, a 40x24 image that uses the
whole range of the depth, given to `opj_compress` as raw samples with the
depth said (`-F 40,24,1,p,u`; a PGM tells it 8 bits or 16 and nothing
between), which `opj_decompress` returns exactly. `Decode` scales it to 8
bits, or to 16 above 8, and returns what OpenJPEG's own scaling returns
(`opj_decompress -p 8S` or `-p 16S`): 0 of 960 samples differ at every
depth. `Encode` of that image with `Options.Precision` at p, read back by
`opj_decompress`, differs from the source by one count in 698 of 960
samples at 3 bits, 898, 902 and 937 at 5 to 7, and 953 to 958 at 9 to 15,
and in none at 1, 2, 4, 8 and 16.

*Where.* One expression in the encoder. `Options.Precision` scales a sample
down by v * (2^p - 1) / (2^n - 1), truncated, n being 8 or 16. `Decode`
scaled it up by v * (2^n - 1) / (2^p - 1), truncated, as OpenJPEG does
(`scale_component_up` in its convert.c), so scaled back it falls short of
the whole number it was unless 2^p - 1 divides 2^n - 1, and truncating that
loses the count. The depths that divide are the ones that survive: 1, 2, 4
and 8 into 8 bits, and 16. Worked from what `Decode` returned, truncation
gets wrong exactly the 698 to 958 samples the re-encoded files do, so
nothing else is lost. OpenJPEG scales down by a shift, v >> (n - p)
(`scale_component`), and its own pair is exact at every depth: its scaled
decode, compressed as it stands and decompressed with `-p pS`, is the
source, 0 of 960 differing.

*Now.* `Options.Precision` scales down by the shift, as the reference does,
and up by the multiplication as before. No test held the truncation and
none held the round trip. Rounding to nearest would have closed it too; the
shift is the one a reference makes. It changes what `Encode` writes at a
reduced precision, at the depths that were exact as well: an 8-bit 16 went
to 0 at four bits and goes to 1. In a scratch corpus of 4,394 encodes
through the public API, 804 set a precision, and the shift changes the
bytes of 560 of them. There is no new option in it and nothing different
from `Decode`. The depth a caller still carries across by hand: `Decode`
returns an 8-bit or 16-bit image, and `DecodeMetadata` has the depth in
`BitsPerComponent`.

Three and four components were run after the proposal, not only read. On
three, through OpenJPEG at both ends, 2,175 of 2,880 samples were one count
low at 3 bits, 2,693, 2,696 and 2,830 at 5 to 7, and 2,859 to 2,874 at 9 to
15; on four, 2,905 to 3,832 of 3,840 at the same depths; none at 1, 2, 4, 8
and 16, and none at any depth with the shift. A file of three components
decodes to an image with an alpha channel, so the file written from it has
four, the last at the depth's maximum.

Held by `TestPrecisionScalesBackWhatDecodeScaledUp`, which encodes the
image `Decode` returns for every value of every depth from 1 to 16, on one
component and three, and reads the file back; by
`TestDecodeThenEncodeReturnsOpenJPEGsSamples` on two files `opj_compress`
wrote at 5 and 12 bits; by mutation
`precision-scaled-down-by-a-truncating-division`; and by four gate rows
that make the round trip at each of the 16 depths with OpenJPEG at both
ends, on one component and three, with OpenJPEG's own pair as the control
and `Decode`'s scaling up held to `opj_decompress -p 8S` and `-p 16S`.
The two round-trip rows fail on 6800631 and on 9405cc8 at the eleven depths
above; the two for the scaling up pass there.

Defects 72 and 73 were found while the reading of PLT was being measured
for defect 25. Both are fixed since.

Defect 72: the PLT segments of a tile-part header are one list. "The
sequence of (Iplt) parameters from this marker segment is concatenated, in
the order of increasing Zplt, with the sequences of parameters from other
marker segments" (A.7.3), so the order they are written in is not the order
of the list. `BuildPacketIndex` drops Zplt and joins them as they come.
Measured on a file of this library's with SOP and PLT, four packets, its
PLT cut into two segments after a completed length: with Zplt 0 written
first, all four packets begin on their SOP and the progressive decoder
returns the full decode; with Zplt 1 written first, one of four does, 4,076
of 4,096 samples differ, and there is no error. `opj_decompress` decodes
both, since it does not use the lengths. No writer here writes them out of
order: at 65,536 packets in a tile-part OpenJPEG and this library both
write Zplt 0 with 65,532 lengths and then Zplt 1 with four. PPM and PPT,
which are joined the same way by Zppm and Zppt, are refused by name (defect
13), so the same reading of them does no harm yet.

*Fixed.* `BuildPacketIndex` keeps each segment's lengths under its Zplt and
joins them in that order; two segments of one index in a header are an
error, since nothing says which comes first. No reference is a witness to
the order: neither writes segments out of it, and neither uses the lengths
on reading. So it is held to the clause, on OpenJPEG's own file with each
tile-part's list cut into two segments after a completed length and written
both ways round, against the SOP segments in that file
(`TestPLTSegmentsAreJoinedByZplt`, mutation
`plt-segments-joined-as-they-come`, a gate row, inventory record
`marker.plt.zplt`). OpenJPEG decodes the swapped file to its source, which
shows only that the edit left a codestream. The inventory's own index check
could not have seen the defect: it compared the index's lengths with the
file's as a set, and the wrong order has the same set. It compares each
packet's place now, and joins the file's segments by Zplt itself.

*The other segments with an index.* Four more kinds of marker segment are
one list joined "in order of increasing" index: TLM by Ztlm (A.7.1), PLM by
Zplm (A.7.2), PPM by Zppm (A.7.4) and PPT by Zppt (A.7.5). Read from the
parser: all four indexes were skipped and the segments joined as they came.
TLM is joined by Ztlm now, and two TLM segments with one index are an
error (`TestParser_TLMSegmentsAreJoinedByZtlm`, mutation
`tlm-segments-joined-as-they-come`). Nothing in this library reads the list
it makes, so nothing came of the old order. OpenJPEG is no witness for it:
`opj_decompress` 2.5.4 joins TLM segments as they come, and its decode of
one tile, which seeks by the list, fails with "Did not get expected SOT
marker" on its own file with the TLM cut in two and Ztlm 1 written first
(`-t 0` and `-t 3`; with the two in order it succeeds, and its decode of
the whole file does not use the list). PLM is still joined as it comes: its
fields are read wrongly in the first place (defect 37) and nothing reads
them. PPM and PPT are refused by name (defect 13); when they are read, their
segments have to be joined by Zppm and Zppt.

Defect 73: "If SOP marker segments are allowed (by signalling in the COD
marker segment, see A.6.1), each packet in any given tile-part may or may
not be appended with an SOP marker segment. However, whether or not the SOP
marker segment is used, the count in the Nsop is incremented for each
packet" (A.8.1). The decoder's packet walk (`decodeStandardTileData`) takes
a packet with no segment in front of it, once the tile has shown one, as
evidence that the position is wrong, and scans forward to the next segment.
That rule was written to recover from damage, and it holds for a writer
that puts a segment in front of every packet, as OpenJPEG and this library
do. Measured on OpenJPEG's file `testdata/oracle/sop-plt.j2k` made over,
its packets and the numbers of the segments that stay unchanged: with a
segment in front of every other packet, `DecodeConfigCost` returns 1,914 of
1,920 samples other than the source and reports 13 resynchronizations, with
no error; with a segment in front of the first packet of each tile-part
only, or in every other tile-part, the decode is exact, because there is no
later segment to scan to. With the rule switched off in a scratch copy the
first file decodes exactly too. `opj_decompress` 2.5.4 returns the source
from all three, warning "Expected SOP marker"; the packet index, with PLT
and without, and `ProgressiveDecoder` read all three right.

*Fixed.* What the rule is for, a place lost in a damaged tile, is told from
a packet that has no segment by what a segment carries. Nsop is the "packet
sequence number. The first packet in a coded tile is assigned the value
zero. For every successive packet in this coded tile this number is
incremented by one. When the maximum number is reached, the number rolls
over to zero" (A.8.1), counted for every packet with a segment or without.
So a segment numbered n is in front of packet n and no other, and since a
marker code does not occur inside a packet, the next segment in the data is
in front of a later packet. The walk (`sopWalk`) reads a packet where it
stands whether or not a segment is there, and takes its place for lost only
on a segment with a number it does not expect: this packet's, which it is
not standing on; a later packet's, which it is standing on; or one the
packet just read ran across. It goes on at that segment with the packet the
number names, and the packets between are not read. The old test, a packet
with no segment after one with, is gone.

Held by `TestSOPInFrontOfSomePacketsIsRead` (OpenJPEG's file with a segment
in front of every other packet, every third, the first of each tile-part
and none, four fixtures that `opj_decompress` returns the source from; each
decodes as the file it was made from at every entry point, with no
resynchronization), `TestSOPNumberShowsLostPackets` (packets 7 and 8 of a
tile taken out: the decode of the same tile with the two empty, and one
resynchronization, where the old walk read the packets that follow as the
two that are gone and returned 878 of 1,920 samples other than that),
`TestSOPResynchronisesAfterCorruption` as before, with the
count it had, one, mutations `sop-absence-taken-for-a-lost-place` and
`sop-number-not-read`, a gate row, and inventory records `marker.sop.some`,
`.third`, `.first` and `.none`, which make the files from OpenJPEG's on the
spot. The four fixtures are read by the test that builds every precinct
both ways as well.

*HT.* The four fixtures are Part 1, and an HT codestream's packets go
through the same walk. No reference writes an HT file with SOP to start
from: `ojph_compress` writes no SOP and `opj_compress` no HT. So the HT
case is made from this library's own file, HT and lossless with SOP and
EPH, 21 packets, the segments taken out the same four ways, and held to its
source image and to the decode of the file it was made from at every entry
point (`TestSOPInFrontOfSomePacketsOfAnHTFileIsRead`). The references were
asked by hand on files made the same way: with a segment in front of every
other packet and with none, `opj_decompress` 2.5.4 and `ojph_expand` 0.33.0
both return the source. The inventory has no record for it, because its
runner cannot take the segments out of a file this library wrote: it
derives from the oracles' files only.

*A segment whose own number is damaged* is taken at its word, and that is
not tested. Read from the walk: a number ahead of the packet the walk has
reached sends it on to the packet the number names, the packets before it
not read, and the walk finds its place again at the first true segment at
or past that packet; a number behind is passed over, and costs the packet
it stands in front of. So the cost is the distance the number was moved,
which for a number far ahead is the rest of the tile. A check of the
segment after it, which would show the one number to be the odd one, is
not built.

Defect 23 had two halves, and the first was the cause of the second. The
packet index never looked at TPsot. A.4.2: "The tile-parts of a given tile
shall appear in order (see TPsot) in the codestream." A file with tile-part
1 of a tile before tile-part 0 is refused by `opj_decompress` 2.5.4
("Invalid tile part index for tile number 0. Got 1, expected 0"), by
`ojph_expand` 0.33.0 ("wrong tile part index") and by this decoder since
2026-12-19, and `BuildPacketIndex` indexed it with no error, numbering each
tile-part's packets on from those before it. A tile-part repeated with the
same TPsot it took as well; OpenJPEG decodes that file and OpenJPH refuses
it, as this decoder does.

*Slow, measured again on this base.* The row's "131 KB takes 10 s" came
from a review and its input is not recorded. The slow input found here is
the one the missing check allowed: one tile declaring 350,208 packets,
60,000 empty packets in its first tile-part, and 5,069 more tile-parts of
the same tile with nothing in them, 131,068 bytes. Each tile-part resumes
the tile's walk by stepping over every packet already found, so the index
took 2.9 s. TPsot is one byte and goes to 254, so no file in order has more
than 255 tile-parts to a tile, and that file is refused at its 257th: 0.4
s, which is the first 256. The worst file in order that 131,072 bytes can
hold, as far as was found (one tile of 520,182 packets, 127,414 of them
empty in the first of 255 tile-parts), takes 0.7 s before and after. What
that file still costs is not time: the index allocates 1,012 MB for it,
the state of the 2^19 precincts a file that cannot be complete may declare,
which is the budget of defects 56 and 57 and waits on the change that sets
a precinct up when its first packet arrives. That change is
`refactor/lazy-precincts`, and on it the same file, built again from this
description (1248x1248 under the smallest precincts, 131,072 bytes), is
indexed in 0.1 s for 59 MiB, where the same build of it takes 0.66 s and
1,012 MiB on `main` at c8872d6. The 59 are its packets: 470 bytes for each
of the 127,414 the file holds, a record and a place in the lookup, and half
a kilobyte for each tile-part.

*Now.* The index refuses a tile-part that is not where its TPsot says, with
the decoder's error (`tilePartOrderError`, one function for both), before
it reads the tile-part. Held by `TestPacketIndexRefusesTilePartsOutOfOrder`
on four disorders the decoder's own test uses, each refused in the same
words, with the file in order and a prefix of it accepted; mutation
`index-takes-tile-parts-as-they-come`; a gate row; and inventory records
`tileparts.order` and `tileparts.order.index`, the second of which
measures "indexed, with no error, a file the oracle refuses" before.

Defect 24 is the TLM fault of 2026-12-19 in the PLT writer. A tile-part
header holds 256 PLT segments: Zplt is one byte, "relative to all other PLT
marker segments present in the current header" (A.7.3, Table A.37), and
each segment ends on a whole length ("Every marker segment in this series
shall end with a completed packet header length"; the writer's comment said
the standard merely permits that). So a header lists 16,776,192 packets at
most, where every length is under 128 bytes, and 3,355,136 where every one
takes five bytes. `generatePLT` stopped at the 256th segment and returned
what it had. Measured where the segments are written, since no encode here
builds a tile-part of millions of packets: 3,355,136 five-byte lengths come
back whole from 256 segments, and with one more the list was one short and
there was no error. PLT cannot continue in a later tile-part header as one
series, since Zplt counts within a header; a tile that large has to be
written as several tile-parts, each listing its own packets. OpenJPEG does
not do that either: its writer refuses ("More than 255 PLT markers would be
needed for current tile-part !", read from j2k.c, not run at that size), and
OpenJPH writes no PLT. This writer refuses now too, and the error reaches
`Encode` (`TestGeneratePLTRefusesWhatItCannotWrite`, mutation
`plt-stops-at-the-256th-segment-without-a-word`, a gate row). Splitting a
tile into tile-parts for the purpose is not built.

The split itself is held to a reference at the one size that can be
reached: 65,536 packets in a tile-part (2048x2048, one resolution, 8x8
precincts), four more than a segment holds when every length takes one
byte. OpenJPEG writes Zplt 0 with 65,532 lengths and Zplt 1 with four, each
ending on a completed length, and this library writes the same two for the
same image; the index reads both files at the packets' own places, and
OpenJPEG returns the image from this library's file (a gate row that
compares the two files' segments count for count, and inventory record
`marker.plt.segments`). With the writer made to cut at 60,000 bytes the row
fails, 59,997 and 5,539 against 65,532 and 4.

Defect 25 was in the writer, and the reader was right all along.

*What the standard says.* ISO/IEC 15444-1 does not say in so many words
whether a PLT length counts the SOP segment in front of a packet. A.7: the
PLM or PLT marker segment "describes the length of the packets", and a
pointer marker segment provides "a length or pointer into the codestream".
A.7.3: "Length of the ith packet. If packet headers are stored with the
packet, this length includes the packet header." A.8.1: the SOP marker
segment "marks the beginning of a packet within a codestream". A list of
lengths points into the codestream only if the lengths add up to where each
packet is, and with the segment left out they do not.

*Measured.* `opj_compress` 2.5.4 with `-SOP -PLT`: in every tile-part the
lengths add up to the data and each packet they lead to begins on the SOP
segment that carries its number (3 of 3, 63 of 63 with EPH and precincts,
34 of 34 in four tiles). OpenJPH writes neither marker. This library, with
`EnableSOP` and `WritePacketLengths`: lengths 18 bytes short of the data for
three packets, six a packet, for Part 1 and HT alike. Nothing that reads the
files noticed. OpenJPEG's decoder parses a PLT segment and keeps nothing of
it (`opj_j2k_read_plt`, read from its source) and decodes this library's
file exactly, whole and reduced; `ojph_expand` decodes the HT one exactly.
The one reader of the lengths is this library's packet index, which adds
them up: it was right on OpenJPEG's files (every packet on its SOP, the
progressive decoder equal to the full decode) and wrong on this library's
own (4,083 of 4,096 samples for a Part 1 file, and the HT one refused for
the wrong reason).

*Now.* The writer counts the SOP segment. Files of the old form can be told
apart, so both are read. Releases v1.5.9 to v1.5.12 wrote it (before v1.5.9
the SOP bit was set and no segment written, so the lengths were right), each
tile in one tile-part and an SOP in front of every packet, as read from the
four tags. So in a file of theirs the second packet's SOP, carrying its
number, is six bytes past where the first length ends, and that is the one
thing asked (`pltOnTheData`), with every later segment that is wholly there
having to be where the lengths put it. A file to the standard cannot have a
segment there: a marker code does not occur inside a packet, and a segment
in front of a later packet carries a later number (A.8.1). A tile-part of
one packet is of the old form when its data is the listed length and six
bytes more. On two files v1.5.12 itself wrote (`testdata/releases`): before,
the index of the first covered 1,444 of 1,546 bytes of packets with 4 of 17
packets in place, and the progressive decoder returned 1,912 of 1,920
samples other than the full decode's; now all 17 and all 14 are in place and
both reconstruct to the source. What changes for a caller is the bytes of a
file written with both options, which is in the changelog under Changed.

*What could be misread.* The judgement was first made on what the lengths
add up to, with the bytes asked second, and cutting files at every byte
found two ways for that to go wrong. A file of the old form cut where its
lengths as written add up to what is left was read as written: at one
length in each tile of the release files, every packet after the first six
bytes early for each SOP. And a file to the standard with an SOP in front
of the first packet of a tile-part and none in front of the second, which
A.8.1 allows ("each packet in any given tile-part may or may not be
appended with an SOP marker segment"), cut in the six bytes after where the
old form would have its second segment, was read as the old form, the first
packet six bytes too long: 24 of the 1,660 prefixes of OpenJPEG's file made
over that way. The sum is not asked now. Measured with a scratch tool over
every prefix of OpenJPEG's file, of that file with an SOP on the first
packet of a tile-part only, on every other packet and in every other
tile-part, of six layouts of this library's files and of the two release
files, 41,084 prefixes in all: none lists a packet that is not the start of
the whole file's packet. What is left is a file of those releases cut so
that the second packet's SOP is not all there, fewer than twelve bytes after
the first length. It is read as written: the first packet comes back
without its last six bytes, and a later packet short enough to fit in what
is left comes back as bytes that are not its own. The release files have no
packet that short, so the count above does not show it; `TestPLTOnTheData`
holds the judgement there. Reading such a file as the old form instead
would misread the file to the standard cut at the same place, and that one
is kept right.

Held by `TestPLTLengthsLeadFromSOPToSOP` (the bytes of OpenJPEG's file and
of eight layouts of this library's), `TestPacketIndexOfSOPAndPLTFilesIsThePackets`
(the index against the SOP segments and against the packets found by
parsing them with the length markers taken out, and the progressive decoder
against the full decode), `TestPLTOfReleases159To1512IsRead`,
`TestPLTOnTheData`, `TestPLTFormIsToldAtEveryCut` (every prefix of files of
both forms against the whole file), mutations
`plt-length-leaves-out-the-sop`, `plt-of-the-old-form-read-as-written`,
`plt-form-judged-by-what-the-lengths-add-up-to` and
`plt-form-judged-on-the-first-sop-alone`, a gate row, and inventory record
`marker.plt.sop`, whose write probe measures 72 bytes short on the tree
before the fix. With the old writer put back only the first test fails:
the index and the progressive decoder read the old form, so the bytes are
what has to be looked at.

The audit's tests left out two more kinds of case for defects that have
since been fixed, and named, in their comments, three tests that do not
exist. An explicit precinct partition in the progressive comparison (defect
32) and 16-bit samples in the lossless one (defect 1) are compared now, and
pass; the comments name what exists.

Two claims in this repository's own documents were false and passed review:

- `ROADMAP.md` records the tile-origin case as "Exact". `Options.TileOffset` is
  read by nothing, so the gate check for it compares two files written without
  an offset.
- `tile_test.go` says its 16-bit samples "stay under 15 bits because the block
  coder loses the least significant bit", measured at 445 of 1,073 samples off
  by one. That was defect 1, observed, attributed to the wrong component, and
  designed around.

## Why review did not catch it

1. **Nothing declares what is claimed.** The settings under test are literals
   inside 53 hand-written loops and 35 helper calls. No table says "bit depth:
   8, 16", so nothing could report that reading had one value of it.
2. **The write side has a parametric helper and the read side has none.** So
   writing got crossed and reading did not.
3. **The read comparator is narrower than the claim.** Eight bits, no alpha,
   no type.
4. **Fixtures do not reach the range they are named for.** Two 16-bit gate
   fixtures hold values 20 to 219.
5. **A test's name was trusted over its assertions,** and a block of tests was
   written to raise coverage: `jpeg2000_test.go` lines 1315 to 2273, headed
   "Additional tests for hitting missing coverage branches", holds most of the
   root package's class C.
6. **A measured discrepancy was explained instead of filed.** See the
   `tile_test.go` comment above.
7. **The parser stores what the decoder ignores,** and nothing flags a parsed
   field with no reader. The same holds for `Options` fields.
8. **Every encoder under test is one of three,** run at settings this project
   chose. The conformance suite exists to cover what an encoder rarely picks,
   and it was not in use.
9. **Document claims are prose.** The README's coverage table says 91 to 100%
   per package. Measured: root 89.1%, `internal/codestream` 74.2%,
   `internal/tcd` 85.2%.
10. **Outside contributions had no intake.** CI on a first-time contributor's
    pull request waits for an approval that nobody was told to give, and GitHub
    fails the run after 30 days. Four pull requests sat for six weeks.

## The work

Each item says what makes it done. Nothing is done on a round trip alone.

### A. Stop silent wrong output

Wrong samples with a nil error is the worst thing a codec does. Every item here
ends with the output either right or refused.

- **A1. Conformance ratchet.** `TestISOConformanceClass1` in the gate and in CI,
  with a known-failure list checked in both directions. *Done when* it runs on
  both architectures. (Written; branch `test/iso-conformance`.)
- **A2. Refuse what is not decoded.** A decode returns an error for any
  code-block style bit, marker or component layout the decoder does not honor:
  defects 10, 11, 13, 16. *Done when* no conformance file and no gate fixture
  decodes to wrong samples with a nil error, and each refusal has a test that
  names the feature. Done: every one of the 23 conformance files is inside its
  limits (8) or refused with `ErrUnsupportedFeature` (15), and
  `TestISOConformanceClass1` fails if a listed file does anything else. Where
  reading a feature was within reach it is read and not refused: the reset,
  causal and segmentation-symbol code-block styles, POC, quantization in
  tile-part headers, and a COC or QCC in force for every component.
  `TestUnsupportedFeaturesAreRefusedByName` gives each refused feature to
  every entry point, `TestSupportedNeighborsDecodeAsBefore` holds the nearest
  legal codestream to its samples, and 40 mutations record both. One marker is
  accepted without being applied, and on purpose: an RGN over a codestream
  that holds nothing below its shift, which is what `opj_compress -ROI`
  writes, decodes exactly with the shift left out, and `checkROIBlock` in
  `unsupported.go` gives the argument and refuses the block for which it
  fails.
- **A3. Lossy with tiles,** both directions (defects 8, 9). The tiled encoder
  quantized with a step the QCD marker did not describe, and the tiled decoder
  dequantized at origin zero. *Done when* OpenJPEG and OpenJPH decode our
  lossy tiled output inside the bound the file's QCD implies, we decode theirs
  the same, and both are gate checks. Done: 63 gate checks, in which OpenJPEG
  and OpenJPH decode 26 tiled files of ours inside that bound and this library
  decodes 16 files of theirs to within one count of each writer's own decode;
  59 of the 63 fail on the code as it was.
- **A4. TLM beyond 256 tiles and beyond one segment** (defects 6, 7). (Written;
  branch `fix/tlm-tile-index-width`.) *Done when* the gate has a 289-tile check
  that `opj_dump` reads without a diagnostic.
- **A5. Inverse ICT rounding** (defect 14) and the sYCC matrix once the
  standard's text has been read (defect 17). Rounding to nearest in place of
  `int32(v + 0.5)` is not all of defect 14: tried, it left 26 of 4,608 samples
  of a truncated file two counts from OpenJPEG, because each component is
  rounded to an integer before the transform as well as after it. The rounding
  is done: the components reach the transform unrounded and are rounded once,
  and against OpenJPEG's and OpenJPH's decodes of their own RGB files this
  library is within one count on under 1% of samples with no bias, where it
  was +0.50 on average. The sYCC matrix is not started.
- **A6. Decode the coding passes a code-block holds, and no others** (defects
  26, 29). Done: through `Decode`, `Config.QualityLayers` and
  `ProgressiveDecoder`, a rate- or quality-limited file from OpenJPEG decodes
  to what OpenJPEG decodes, whole and at every prefix of its layers, exactly
  for 5/3 and within one count for 9/7; a truncated coefficient is
  reconstructed at the midpoint of its interval (E.1.1.2, r = 1/2). Two
  fixtures waited in `truncKnownShortfalls` in `truncated_passes_test.go` for
  A3 and A5: an irreversible tiled file and an irreversible file with the
  color transform, each outside one count with every pass kept as well. Both
  are within one count now, the test said so, and the list is empty.

### B. Instruments that would have shown this

- **B1. A declared matrix in the gate.** One table of settings and claimed
  values, per direction and per coder. Each check records what it covers. The
  gate ends by printing claimed minus covered and, under `STRICT`, fails on an
  empty claimed cell. Read-side helpers `p1_read` and `ht_read` take oracle
  flags the way `p1_write` takes ours. One comparator works at native width,
  asserts the Go type, and is self-tested by flipping a low byte and an alpha
  sample. A fixture reports its minimum and maximum, and a 16-bit check whose
  fixture stays under 2^15 fails. *Done when* the README's interoperability
  table is generated from the gate's records. Done so far: `skip`, which five
  branches called and nothing defined, is a gap; and `scripts/pgxcmp` compares
  a decode at its own precision and sign with PGX references, within a
  tolerance, which is the read comparator for anything lossy, 12-bit or
  signed.
  Built, as the capability inventory: `capabilities/` is the declared table,
  one record per capability with a grade for each direction, drawn from the
  standards, from every option and API declaration of OpenJPEG and OpenJPH
  and from this package's exports, and not from this library's own menu.
  `scripts/capabilities.py` measures the grades (fixture, control, native-
  width comparison, and a check from the file's bytes that the fixture
  reaches the feature), fails on any difference from the record in either
  direction, fails if a tool has an option without a record, and writes
  [CAPABILITIES.md](../CAPABILITIES.md). It found defects 45 to 51. What is
  left of B1 as first written: the README's interoperability table is still
  prose and not generated, and the older checks in `scripts/validate.sh`
  still stand beside the inventory with their own fixtures.
- **B2. Oracle-written fixtures inside `go test`.** Small OpenJPEG and OpenJPH
  files with reference pixels in `testdata/`, each with the command, tool
  version and hash that made it. The gate needs tools installed; reading a file
  needs none, so the unit suite stops depending on our own encoder for every
  decoded sample. *Done when* the three planted defects only the gate caught
  are caught by `go test` alone. Done so far: `testdata/int16`;
  `testdata/truncated`, sixteen truncated files from OpenJPEG with its decode
  of each; and `testdata/oracle`, eight OpenJPEG files that carry code-block
  styles, POC and RPCL over subsampled components, with the command for each.
- **B3. Mutation as the measure.** The manifest gains a whole-suite phase, so
  "existing: survived" means the suite and not one named test. Every fix adds
  an entry that reintroduces the defect. Add the four defects that survive
  both nets today, each with the test that kills it (the dropped quality layer
  is in: `t2-quality-limit-one-layer-short`). Then a generic sweep
  (arithmetic, comparison and boundary mutants) over the codec files, reported
  as a score in CI. *Done when* the score is published per package and the
  contributing guide asks for it next to coverage.
- **B4. Four mechanical checks in CI.**
  - A round-trip test that calls an encoder and a decoder and never reads a
    decoded sample fails, unless it carries a `// no-samples: <reason>` line.
    A prototype flags 52 of the 81 such tests in the root package.
  - A test with no reachable failure call fails.
  - Every exported `Options` and `Config` field must change the output bytes
    or the decoded result when set to a non-default value.
  - Every field the parser stores must have a reader outside the parser.

  The last of the four was measured first on 2026-12-22, by hand over a
  tool's list. Thirteen fields of `internal/codestream` are stored from a
  marker segment and read by nothing but tests. By marker, with the field,
  what fills it, and what would give it a reader or remove it:

  - CAP: `Header.Capabilities`, and the `Pcap` and `CCAPi` of the
    `CapabilitiesMarker` it points at. Filled by `readCAP`. No step reads
    it: since defect 41 the block coder is chosen from the code-block style
    in COD and not from CAP.
  - TLM: `Header.TileLengths`, and the `TileIndex` and `Length` of each
    `TileLength`. Filled by `readTLM`. No step reads it: the decoder finds
    tile-parts by Psot.
  - PLM: `Header.PacketLengths`. Filled by `readPLM`, which has it wrong
    (defect 37). No step reads it.
  - PPM: `Header.PackedPacketHeaders`. Filled by `readPPM`. C5 is its
    reader; until then the decoder reads only that the marker was there, and
    refuses.
  - PPT: `TilePartHeader.PackedPacketHeaders`. Filled by
    `readTilePartSegment`. C5, as for PPM.
  - COM: `Header.CommentType`, the Rcom that says whether the comment is
    text. Filled by `readCOM`. No step reads it; the comment itself is
    returned.
  - NLT: `NLTMarker.TransformType`, the Tnlt of the segment. Filled by
    `readNLT`. This one has its reader since: nothing checked the type, so
    the decoder applied the type 3 transform to a component with an NLT
    segment of any type, which was read from the code here, then measured,
    and is defect 61. Twelve are left.
  - COC: `CodingStyleComponent.ComponentIndex`. Filled by `readCOCInto`. C3
    may read it; it could also go, since the index is the key of the map
    the value is kept in.
  - QCC: `QuantizationComponent.ComponentIndex`. Filled by `readQCC` and
    `readQCCInto`. As for COC.

  They are left as they are. For each, the field is the one place where the
  tests that hold its parse to a hand-assembled marker segment can see the
  result, and taking the field out means taking out the parse or keeping one
  that discards what it read, which changes what the reader does with a
  malformed segment. Four more were not the parser's: the SOT fields of
  `TilePartHeader` (tile index, tile-part length, tile-part index and
  tile-part count) were filled only by the stream reader that lives in
  `internal/codestream/tilepart_stream_test.go`, and read only by a test of
  it. The decoder takes those four from the bytes it holds. They are deleted.

  Done, and wider than the parser: the check is in the gate as the third
  pass of `scripts/deadcode.sh`, `scripts/unreadfields`, over every struct
  field of the library. It classes every use of a field in the library,
  without its tests, as a read or a write, and reports the fields with no
  read. The first sweep, read by hand, listed 55, and a person had to settle
  four kinds before anything could be deleted. Each is handled now:

  - A struct that is only ever used whole. `crKey` is built without naming
    its fields and used as a map key, so neither field is ever written or
    read by name. A struct compared with `==`, used as a map key, or
    converted to an interface, which is what handing it to `fmt`, `reflect`
    or `encoding/binary` does, is now a read of every field it has and of
    the fields those reach. Nine types are used that way; `-v` names them.
    One conversion is left out: a value put into a `sync.Pool`, which looks
    at none of it. Counting that would have put the block coders out of
    sight, as it does for the first pass.
  - A table written without field names. The 94 rows of the MQ state table
    each gave a value for `mqState.MPS`, and the sweep saw no write at all.
    A literal that gives its values by position is now a write to each.
  - A field a test reads on purpose. The decoder counts the Part 1
    code-blocks it decodes and those it was given short, so that the
    truncated-passes test can prove its fixtures reach what it is about.
    Those two are held on `scripts/deadcode-known.txt`, with the test as the
    reason.
  - A slice that is only written through. `irrevPart.indices` is the
    component plane's own memory under another name; storing into it is the
    effect. This one is not solved, and does not need to be: the field is
    held, with what it aliases as the reason. It is the only one.

  The twelve parser fields above are held on the same list, each with its
  marker and what would give it a reader. So the list holds fifteen fields
  beside its nine functions, and the gate's line reads "9 unreachable or
  unreferenced function(s) and 15 unread field(s), all listed".

  How far it can be trusted, measured. Run on the tree as it was before any
  field was deleted (f84ec57), it reports 64: the 37 that were then deleted
  by hand, 11 of the tree `InitTile` built, the 13 parser fields, the two
  counters and the aliased slice, and nothing else. The two fields of
  `crKey`, which the first sweep had wrong, are not among them. Run on the
  tree as it is, it reports the fifteen that are held, the same for amd64,
  arm64, riscv64 and 386. Planted in a copy of the tree, a field of the
  decoder that is assigned and incremented and never read, and a field of
  the pooled block coder that nothing touches, each fail the script, in the
  gate's mode and the release's, while the copy builds and all its tests
  pass.

  What it does not see: an exported field of an exported type of the root
  package, which is the public API; a field read only by code that is itself
  dead, or copied only into another field nothing reads, since it is one
  level deep as the second pass is; a read that has no effect; and the fields
  of a struct type declared inside a function or without a name. A
  conversion to an interface in a place the program does not look (it looks
  at calls, assignments, returns, sends, literals and conversions) would
  make it report a field that reflection reads; none is known.

  A fifth check of the kind was run once, on 2026-12-22, and is not a gate:
  a parameter its function never reads. Over the type-checked library, the
  same on four architectures, there were seven.

  - Five were dead and are removed: the bit-plane the Part 1 run-length test
    took; the input length the sample limit took; the configuration
    `checkConfig` took before returning nil, and the function with it; and
    the subband type the HT encoder and the HT decoder each took.
  - One was a defect nobody had measured, 62: the number of bit-planes the
    HT block decoder took.
  - One is a defect already in the table, 15: the function that builds an
    `image.Image` takes whether the component is signed and does not read
    it, which is where a decision about signed samples in `Decode` would
    land. It is left, with a comment saying so.

  The sweep reads function bodies only. A parameter that is read and has no
  effect is not found by it, and it does not look at results nothing uses.
- **B5. Concurrency.** The audit found no use-after-Put left once #6 was in,
  and three defects of other kinds (28, 29, 34). Done: every pooled buffer is
  overwritten with a sentinel on Put under `-race` or the `j2kpoison` tag,
  which turns a read-after-Put into a failure on every run in one goroutine,
  and CI runs the suite that way on every platform; concurrent decode and
  encode tests over 54 codestreams, each compared with the same call run
  alone. *Still to do:* change the pooled HT decoder so it copies into a
  destination the caller owns and never leaves `internal/entropy`, which makes
  the mistake unrepresentable (measured cost: at most three allocations per
  decode); and recycle the DWT pools' slice headers, which took a 512x512 HT
  decode from 2607 allocations to 686 in a prototype. (That decode makes 2417
  since the tree and the tag tree's slice nothing read went, so the
  prototype's figures are to be taken again.)
- **B6. Coverage that means something.** Done: `scripts/coverage.sh` holds
  every package at or above 90% on its own tests, the gate runs it, and the
  README's coverage column is gone. The internal packages got there with tests
  anchored to the standard's equations and tables and to reference
  codestreams, and each of the 311 mutations tried against them was killed:

  | Package             | Before | After | Live code only |
  | ------------------- | ------ | ----- | -------------- |
  | (root)              | 88.2%  | 90.9% |                |
  | internal/codestream | 74.2%  | 94.5% | 98.6%          |
  | internal/tcd        | 85.4%  | 91.3% | 96.2%          |
  | internal/dwt        | 92.5%  | 98.1% | 99.0%          |
  | internal/entropy    | 92.9%  | 93.7% | 94.3%          |
  | internal/mct        | 96.0%  | 100%  | 100%           |

  Writing them found defects 35 to 38 and confirmed 9 and 16. Eight tests held
  the standard's expectation for those, skipped as `DEFECT` until each was
  fixed. Four run now: `TestCOC_UserDefinedPrecincts`,
  `TestErrorsNameMarkerCodes`, `TestDequantize_ComponentBitDepth` and
  `TestDequantize_OddOrigin`. Three still wait, and `J2K_RUN_DEFECT_TESTS=1`
  runs them: `TestBandMb_ScalarDerived` and `TestDequantize_ScalarDerived`
  (defect 36, which a decode refuses and the two functions still get wrong)
  and `TestPLM_HandAssembled` (37). The eighth was on the band rectangles
  `initBand` built, which nothing on the decode path read; it went with that
  code, and the part of defect 9 it held is closed by there being nothing
  left to be wrong.

  Unreachable code is now a gate failure: `scripts/deadcode.sh` compares what
  `deadcode` finds, in three build configurations, with a list that has to be
  exact, and `scripts/release-check.sh` refuses to pass while anything on that
  list is marked for deletion. That was true only of what `deadcode` can see,
  and the script has a second pass since; see "What the gate could not see"
  below.

  *Done, on `refactor/delete-unreachable`:* the code no production path
  reached is deleted, with its tests. `deadcode` found 122 such functions when
  this was written: all of internal/bio, two thirds of `internal/tcd` (its
  packet coder, tag tree and tile encoder), the tile-part header readers in
  `internal/codestream`, and smaller pieces elsewhere. The tile-part header
  readers got a caller (see below), six subband helpers joined with the lossy
  tiled fix, and one entry went with the `purego` tag, which left the gate's
  list at 125 marked for deletion. All 125 are gone, and so are four
  functions that became unreachable or pointless once they were: the two
  `IsHTJ2K` helpers of `internal/codestream`, whose one caller filled a field
  only deleted code read; `TileDecoder.SetQualityLayerLimit`, which set a
  field only a deleted accessor read; and the function that filled a
  sign-context table nothing read. internal/bio no longer exists. With that
  the list held the five raw-coder functions and nothing else, and
  `scripts/deadcode.sh --release` passed.

  197 tests and 19 benchmarks existed only to execute that code, or asserted
  something of it that the standard does not say, and went with it. What a
  test did assert from the standard through a deleted function is asserted
  now on the function that does the job: bit stuffing in packet headers and
  the five progression orders on the root package's packet layer
  (`TestPacketHeaderBitStuffingB101`, `TestPacketWalkOrdersB12`), the box
  type codes on the constants
  (`TestBoxTypesAreTheStandardsFourCharacterCodes`), and the hand-worked
  cases of Equations B-14 and B-15 on `ForEachSubbandAt`
  (`TestResolutionExtents_EquationB14`, `TestOneSplit_EquationB15`). Where a
  test compared live code with a rule the deleted code stated, the rule is
  now stated in the test file.

  Each package measures as follows with the unreachable code gone, against
  the "Live code only" column above, which was the prediction: root 92.8%,
  `internal/box` 97.4%, `internal/codestream` 95.4%, `internal/tcd` 96.9%,
  `internal/dwt` 98.0%, `internal/entropy` 93.6%, `internal/mct` 100%. No
  test was added to hold a number. Raising the floor above 90% is not
  proposed: every defect in this document sat on a covered line. (Three of
  those have moved since: `internal/tcd` measures 97.1% and
  `internal/codestream` 95.3% with the unread tree and the unread fields
  gone, described below, and the root package 92.9% with the refusals of
  defects 61 and 62 and their tests.)

  *What the gate could not see.* "Unreachable code fails the gate" was not
  true as written. `deadcode` follows calls, and to be sound it assumes
  reflection: once a value of a type is converted to an interface, every
  exported method of that type, and of the types its fields reach, counts as
  called. Putting a value in a `sync.Pool` is such a conversion, and the
  Part 1 block coder goes through one. So the gate's list never could hold a
  dead exported method of `T1`, or of anything `T1` holds. `EncodeSafe`, a
  whole second block encoder with eleven functions only it called, sat
  there; so did the standalone `MQEncoder`, which every block coder
  allocated, with an 8 KB buffer, and nothing drove once the plain passes
  were gone.

  `scripts/deadcode.sh` now runs a second pass, `scripts/unreferenced`, which
  follows nothing and assumes nothing: it type-checks the library without
  its tests, for the same configurations, and reports every function and
  method no file of the library refers to. The public API is its root set as
  it is the first pass's. Run on `main` as it stood before any of this
  (f8872c4, six configurations), it reports 100 functions: 89 of the 131 then
  on the list, and 11 the list could not have held. Four of the 11 are
  methods called only through an interface (`Error` and `Unwrap` on the
  refusal error, a `Read`, and the `String` that names a marker in an error);
  they are held on the list with the interface as the reason, which is the
  price of a pass that assumes nothing. Seven were dead: `T1.EncodeSafe`,
  `T1.Reset`, `T1.Resize`, `MQEncoder.Bytes`, `MQEncoder.Flush`,
  `MQDecoder.ResetContext` and `Marker.IsDelimiter`. All seven came with the
  first release. Five never had a caller outside a test at any commit;
  `T1.Resize` had one until 5e3fbe2 in August, and `EncodeSafe` got its one,
  the `purego` stub, in February. `EncodeSafe`, `Reset`, `Resize`,
  `ResetContext` and `IsDelimiter` are deleted, with a test each that only
  executed them; `MQEncoder` is in a test file, where the MQ decoder's tests
  use it. The other 42 on the old list the second pass does not report,
  because another dead function refers to each: it is one level deep, and
  the first pass is not. The gate needs both.

  The list holds nine functions, each with a reason: the five of the raw
  coder and the four called through an interface. Planted in a copy of the
  tree, an exported method of `T1` with no caller fails the gate's row and
  passes the script as it was.

  Neither pass looks at anything but functions. `internal/tcd` still built
  a tree of resolutions, bands and code-blocks in `InitTile` that nothing on
  the decode path read; it is deleted since. So are the struct fields
  nothing read. A sweep that classes every use of a field as a read or a
  write, over the library without its tests, listed 55 fields with no read
  and 34 constants with no reference. Of the fields:

  - 37 are deleted: the 16 of six JP2 box types nothing filled and the 4 of
    the JP2 header that pointed at them, 9 in the root package, the 4 of the
    SOT segment on the tile-part header, the codestream parser's state, the
    MQ decoder's end counter, a tile's index, and a column of the MQ state
    table.
  - 13 are what the codestream parser stores from a marker and only tests
    read. They are left, and listed under B4, whose check this is. (Twelve
    since defect 61, which gave the NLT type its reader.)
  - 2 are counters a test reads to prove its fixtures reach the truncated
    code-blocks it is about. They are kept.
  - 3 are in use, and are what the sweep cannot see: a slice that is only
    written through, where the slice is another's memory and the write is
    the point, and the two fields of a map key that is always built without
    naming them.

  The column of the MQ state table needs a word, because someone holding
  the table against Table C.2 will look for it. Table C.2 gives each of its
  47 states once, with a SWITCH column. The table here has 94 rows: row 2k
  is state k with a more probable symbol of 0, and row 2k+1 the same state
  with 1. The deleted column, MPS, gave that symbol again, and in all 94
  rows it was the low bit of the row's index, which is where the coder takes
  the symbol from. The table has no SWITCH column either: a switch is an
  NLPS that leads to a row of the other parity, which it does in rows 0, 1,
  12, 13, 28 and 29, states 0, 6 and 14. NMPS keeps its row's parity in
  every row, and the two rows of a state have the same Qe. All of that is
  counted from the table as it is in the code; the comment above the table
  says the same.

  Of the constants, 29 are lines of the standard's tables and stay whether
  or not anything names them: ten box types, four code-block style bits,
  twelve context labels, a comment type, a progression order and a subband.
  Three parser states and two transform constants were not, and are deleted.
  Four more box types joined the 29 when the empty cases that named them
  went.

  That sweep was read by a person, finding by finding: three of its 55 were
  wrong and one it described wrongly. With those kinds handled it is in the
  gate since, as the third pass of the script; B4 says how, with the fields
  it holds.

### Where the unreachable code came from

Before deleting it, each unreachable function was traced through the history:
`deadcode`, with the public API as its roots, run at every commit on `main`,
and at HEAD under seven build configurations (arm64, amd64, riscv64 and 386,
with and without `purego`).

- The initial release had 370 functions and 125 of them were unreachable. HEAD
  has 649 and 124. The count never left the range 114 to 126.
- Of the 124, 114 were never reachable at any commit: 108 arrived in the
  initial release and 6 were added later without a caller.
- Ten were reachable once. Six single-level wavelet entry points lost their
  last caller on 2026-08-18 in c3a484f, when the stride fix replaced them with
  the multi-level transforms; one level-shift helper in be914d6; three
  root-package helpers within days of being written in August.
- Over the whole history 168 functions were unreachable at some commit. 26 of
  them are reachable today and 18 were deleted. So code did get written ahead
  of its caller and wired in later; what remains is what nobody came back for.
- Every one is unreachable in every configuration its file compiles in.

| Group                                                                                         | Count                     | Ever reachable                      | What does the job now                                              | Action                                                       |
| --------------------------------------------------------------------------------------------- | ------------------------- | ----------------------------------- | ------------------------------------------------------------------ | ------------------------------------------------------------ |
| Packet layer in internal/tcd/t2.go, and all of internal/bio                                   | 47                        | never                               | `t2_packets.go`, `t2_encode.go`, verified against both references  | deleted                                                      |
| `internal/tcd` tag tree, tile encoder, `DecodeCodeBlock`, accessors                           | 12                        | never                               | the root encoder and `decodeStandardTileData`                      | deleted                                                      |
| Single-level wavelet entry points                                                             | 6                         | until c3a484f, 2026-08-18           | the multi-level transforms                                         | deleted                                                      |
| `internal/dwt` `Quantize`, `Dequantize`, `CalculateSubbands`, "fast" stubs and their assembly | 3, and 5 per architecture | never                               | `quant.go` and the shared subband geometry                         | deleted                                                      |
| Plain T1 encoder passes and their helpers                                                     | 12                        | never                               | `EncodeFast5`; the inlined passes between went with `purego`       | deleted                                                      |
| `internal/mct` clamps, converters, `CustomMCT`                                                | 13                        | one, until be914d6                  | nothing; `CustomMCT` is a Part 2 feature                           | deleted                                                      |
| Accessors in `internal/codestream` and `internal/box`                                         | 7                         | never                               | nothing needs them                                                 | deleted                                                      |
| Root package helpers, and `reconstructionBound`                                               | 6                         | three, briefly                      | later geometry work; `reconstructionBound` is used by tests        | five deleted, one moved to a test file                       |
| Tile-part header readers in `internal/codestream`                                             | 8                         | never, until `fix/refuse-undecoded` | they do: `ParseTilePartHeader` runs them on every tile-part header | in use; the one that read from a stream moved to a test file |
| `RawDecoder`, `RawEncoder`                                                                    | 5                         | never                               | nothing: the bypass code-block style in C2 needs them              | hold                                                         |

The two held groups were the only code here written for something still to
come. Neither had been checked against a reference, and the tile-part readers
repeated the main-header readers, defect 35 included. The branch that refuses
undecoded features used the first group: the decoder now reads every
tile-part header through `ParseTilePartHeader`, which calls six of the seven
functions the gate's list held, with defect 35 fixed in the one place both
headers share. The seventh, `Parser.ReadTilePartHeader`, read a tile-part
header from a stream; only tests call it, so it lives in a test file.
Conformance files p0_07 and p1_04 decode inside their limits through them,
with a POC and a QCD in their tile-part headers, and p0_03 and p0_15 are
refused for the RGN in theirs. The raw bit coder stays held for the bypass
code-block style, which is refused by name until C2 builds it.

Six functions joined the list with the lossy tiled fix, and were deleted with
the rest: `ForEachSubband`, `BandDims`, `SubbandOffset`, `SubbandDims`,
`ResolutionDims` and `BandTypeOf` in `internal/codestream`. They were reached
only through the quantizer's and the dequantizer's subband walks at origin
zero, which `ForEachSubbandAt` replaced. The root package's `bandDims` and
`computeSubbandOffset`, which wrapped two of them, went too. Seven tests in
`internal/codestream/subband_spec_test.go` called them. Their hand-worked
origin-zero cases are asserted on `ForEachSubbandAt(0, 0, w, h, ...)`: the
subband lists and the sweep against Equation B-15 unchanged, the B-14 table
through where the walk places each resolution, and the one-split table
through a two-resolution walk. Two of the seven asserted sizes and offsets
the subband lists already hold, and one a mapping to band-type codes that the
library no longer has a function for; those three went. The test that pins
the general walk to the origin-zero rule, and the root package's test of the
same for tile geometry, keep that rule as a helper in their own files.
`tcd.TileEncoder`, on the list since it was drawn up, transformed a tile as
if it began at the origin and rounded the 9/7 coefficients to integers where
QCD's steps belong.

Three things the trace showed besides:

- `design/REQUIREMENTS-go-jpeg2000-progressive.md`, written in February, plans
  its work against `tcd/t2.go`'s `PacketIterator` as if it were the packet
  walker in use. It never was, and `TileDecoder.QualityLayerLimit` was added
  that month to feed it.
- Pull request #6's second fix was to `TileDecoder.DecodeCodeBlock`, which no
  production path has ever called.
- The library builds with `-tags purego`, but the tests of `internal/entropy`
  do not, and CI does not run it. Either it gets a CI job or the tag goes.
  It went, on `refactor/one-block-encoder`: the tag chose a second block
  encoder, `EncodeSafe`, which measured 9% to 14% slower than `EncodeFast5`
  on amd64 and 35% to 39% slower on arm64, and `EncodeFast5` no longer uses
  the `unsafe` package the tag was there to avoid. `EncodeSafe` and the
  eleven functions only it called are deleted.

### C. Conformance to 23 of 23

In the order that unlocks the most files. Each is done when its files leave
the known-failure list and the gate has a check in both directions.

| Step | Feature                                                                  | State                                                        | Refused for this alone | Refused for this and more                |
| ---- | ------------------------------------------------------------------------ | ------------------------------------------------------------ | ---------------------- | ---------------------------------------- |
| C1   | Reserved markers; POC ranges per A.6.6                                   | done                                                         |                        |                                          |
| C2   | Code-block styles reset, causal, segmentation symbols (0x02, 0x08, 0x20) | done; p0_11 is inside its limits                             |                        |                                          |
| C2   | Termination on each coding pass (0x04)                                   | refused by name                                              | p0_02, p0_12, p1_01    | p0_04, p1_03                             |
| C2   | Selective arithmetic coding bypass (0x01)                                | refused by name                                              |                        | p1_03, p1_05                             |
| C3   | COC: a coding style that differs between components                      | refused by name; one in force for every component is applied | p0_08, p1_07           | p0_05, p0_06, p0_13, p1_03               |
| C3   | QCC: quantization that differs between components                        | refused by name; one in force for every component is applied |                        | p0_04, p0_05, p0_06, p0_13, p1_02, p1_03 |
| C3   | Scalar derived quantization (defect 36)                                  | refused by name                                              |                        | p0_05, p1_03                             |
| C4   | POC applied, including in tile-part headers                              | done; p0_07 is inside its limits                             |                        |                                          |
| C5   | PPM                                                                      | refused by name                                              |                        | p1_03, p1_05                             |
| C5   | PPT                                                                      | refused by name                                              | p1_06                  | p1_02                                    |
| C6   | RGN, the max-shift region of interest                                    | refused by name where a code-block reaches below the shift   | p0_03, p0_15           | p0_06, p0_13                             |
| C7   | QCD and QCC in tile-part headers                                         | done; p1_04 is inside its limits                             |                        |                                          |
| C7   | Lossy with tiles (A3); image and tile offsets                            | tiles done (A3); offsets open; neither refuses any file      |                        |                                          |
| C8   | Signed and odd-depth samples end to end                                  | open; not what any file is refused for                       |                        |                                          |

The last two columns come from reading each file's headers, main and
tile-part, against what the decoder refuses. "For this alone" means the
decoder has no other refusal to give the file once the feature is built; it
does not mean the file then lands inside its limits, which is known only when
it decodes. So the next step that can free files by itself is termination on
each coding pass, with three; then the region of interest and the
per-component coding style, with two each. p0_04 needs termination and QCC,
p1_02 QCC and PPT, p1_05 bypass and PPM, p0_06 and p0_13 COC, QCC and RGN,
p0_05 COC, QCC and derived quantization, and p1_03 six of the eight.

Two steps are not what any file is refused for and may still stand behind
some. p1_05 and p1_06 are irreversible with tiles at odd origins (37x37 from
an offset, and 3x3), which was defect 9. That is fixed, and measured on other
files: irreversible tiled codestreams from OpenJPEG and OpenJPH, 48 of
OpenJPEG's with image or tile offsets, decode to within one count of each
writer's own decode. Neither conformance file can be measured while it is
refused, so whether it lands inside its limits is still not known; p1_01 and
p1_05 have image and tile offsets as well. And the conformance test reads each
component at its own depth and sign, so C8 does not show there: p0_07, signed
12-bit, is inside its limits read that way, while `Decode` clamps a signed
component's negatives to zero (defect 15).

Class 0, the profile-0 reduced-resolution cases and the nine JP2 files
(`file1.jp2` to `file9.jp2`) come after class 1.

### D. Process

- **D1. Review rules,** in `CONTRIBUTING.md` and the pull request template.
  - A fixture may not be narrowed to make a test pass. An unexplained measured
    discrepancy becomes an issue and a failing test at full range.
  - Every expected value says where it came from: a clause, a tool with its
    version and command, or "this library", which makes the test a round trip.
  - A test's name may not promise more than its assertions.
  - A change that adds or claims a setting names the gate check for it in each
    direction.
  - A fix adds a mutation entry.
- **D2. Intake.** The approval step is documented and CI can be dispatched by
  hand (done). Add a daily job, outside any session, that reports only when a
  pull request or issue has had no maintainer reply for three days or a
  workflow run is waiting for approval.
- **D3. Documents say what was measured.** Replace "Complete" in the README's
  status table with the conformance count and the gate's matrix, and correct
  the `ROADMAP.md` tile-offset entry. Done so far: `scripts/checkdocs.py`, run by
  the gate, fails if a tracked document names a test, a file or an API member
  that does not exist, or states a conformance count other than the one the
  conformance test holds. It found four stale references the day it was
  written. The two requirements documents from February are marked as
  historical: they describe the code as it was, including a packet walker that
  was never in use.

## Decisions needed

1. **`Decode` on signed components** (defect 15). Offset into the unsigned
   range as OpenJPEG's PGM writer does, or refuse and point to `DecodeInt16`.
   Clamping negatives to zero, which is what happens now, is neither.
2. **The five unread `Options` fields** (defect 20). Implement, or remove in the
   next minor release with a note. `TileOffset` and `ImageOffset` are real
   features; `CompressionRatio` and `PrecinctSize` duplicate `Quality` and
   `PrecinctSizes`.
3. **Straight alpha** (defect 18). Write `cdef` and return `*image.NRGBA`, or
   document that alpha is always treated as premultiplied.
4. **`TilePartsPerResolution bool`.** It is unreleased. OpenJPH also divides by
   component, and OpenJPEG by layer. A flags type now
   (`TileParts TilePartDivision`) costs callers one line; changing a released
   `bool` later breaks them. `design/SPEC-deferred-dicom.md` has the shape.
5. **A codestream that ends early** (defect 30). JPEG 2000 is built so a prefix
   decodes to something, and the tile-part split in #5 depends on that. But a
   file cut off by a failed transfer now returns wrong samples and a nil
   error. Either `Decode` reports truncation unless a `Config` field allows it,
   or it returns the image with an error value a caller can test for.
