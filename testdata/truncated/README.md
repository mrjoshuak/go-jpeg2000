# Codestreams with truncated coding passes

Fixtures for `truncated_passes_test.go`. Every `.j2k` here was written by
OpenJPEG's `opj_compress`, and every `.pgx` is OpenJPEG's own decode of the
`.j2k` beside it, written by `opj_decompress`. Both tools report "compiled
against openjp2 library v2.5.4" (Homebrew, macOS arm64). Nothing in this
directory was written by this library.

A rate target (`-r`) or a quality target (`-q`) makes the encoder discard the
trailing coding passes of most code-blocks, and a file with several quality
layers holds fewer passes still in each prefix of its layers. A decoder has to
stop where the packet headers say the passes stop and reconstruct what is
missing at the midpoint of what it could be (ISO/IEC 15444-1 Annex D and
E.1.1.2). These files are how that is checked against another implementation.

## Rebuilding

    bash testdata/truncated/regen.sh

`testdata/truncated/mksrc.py` writes the four source rasters with integer
arithmetic, and `testdata/truncated/regen.sh` runs the commands below on them.
Run twice with OpenJPEG 2.5.4 it produces the same bytes. Another version may
allocate rate differently; the tests need only that each codestream and its
references come from one run.

## Sources

| file         | size  | samples                | content                               |
| ------------ | ----- | ---------------------- | ------------------------------------- |
| `gray8.pgm`  | 96x64 | 8-bit                  | `40 + (3x + 2y) mod 160`              |
| `rgb8.ppm`   | 48x32 | 3 x 8-bit              | three sawtooths, see the script        |
| `gray16.pgm` | 48x32 | 16-bit, whole range    | `(1365x + 911y) mod 65536`            |
| `s12.raw`    | 48x40 | signed 12-bit, raw, BE | `(85x + 57y) mod 4096 - 2048`         |

## Fixtures

Each command is `opj_compress -i <source> -o <fixture>.j2k` followed by the
arguments shown. "Whole" is the size of the same command without `-r` or `-q`,
which keeps every pass. "Cut short" is how many of the code-blocks this
library decodes hold fewer passes than their bit-planes allow, which
`TestTruncatedFixturesAreTruncated` asserts is not zero.

| fixture                       | source       | arguments                         | bytes | whole | cut short |
| ----------------------------- | ------------ | --------------------------------- | ----- | ----- | --------- |
| `g8_i`                        | `gray8.pgm`  | `-I`                              | 1494  | 1494  | 0 of 16   |
| `g8_i_r10`                    | `gray8.pgm`  | `-I -r 10`                        | 631   | 1494  | 16 of 16  |
| `g8_i_q40`                    | `gray8.pgm`  | `-I -q 40`                        | 671   | 1494  | 16 of 16  |
| `g8_i_r20_8_2`                | `gray8.pgm`  | `-I -r 20,8,2`                    | 1558  | 1494  | 14 of 16  |
| `g8_i_q30_40_50`              | `gray8.pgm`  | `-I -q 30,40,50`                  | 1061  | 1494  | 16 of 16  |
| `g8_r_r20_8_2`                | `gray8.pgm`  | `-r 20,8,2`                       | 1139  | 1087  | 16 of 16  |
| `g8_r_r12`                    | `gray8.pgm`  | `-r 12`                           | 516   | 1087  | 16 of 16  |
| `g8_r_m42_r20_8_2`            | `gray8.pgm`  | `-r 20,8,2 -M 42`                 | 1202  | 1148  | 13 of 16  |
| `g8_i_m58_r10`                | `gray8.pgm`  | `-I -r 10 -M 58`                  | 630   | 1547  | 16 of 16  |
| `g8_r_t48x32_r12`             | `gray8.pgm`  | `-r 12 -t 48,32`                  | 555   | 1519  | 50 of 50  |
| `g8_i_t48x32_r8`              | `gray8.pgm`  | `-I -r 8 -t 48,32`                | 822   | 1960  | 63 of 63  |
| `rgb8_r_r24_12_6`             | `rgb8.ppm`   | `-r 24,12,6`                      | 782   | 1780  | 45 of 45  |
| `rgb8_i_q28_34_40_rlcp_nomct` | `rgb8.ppm`   | `-I -q 28,34,40 -p RLCP -mct 0`   | 910   | 1604  | 48 of 48  |
| `rgb8_i_r12`                  | `rgb8.ppm`   | `-I -r 12`                        | 400   | 1989  | 32 of 32  |
| `g16_i_r6`                    | `gray16.pgm` | `-I -r 6`                         | 526   | 1337  | 16 of 16  |
| `s12_i_r4`                    | `s12.raw`    | `-I -r 4 -F 48,40,1,12,s`         | 736   | 1182  | 16 of 16  |

`-I` selects the irreversible 9/7 transform; without it the transform is the
reversible 5/3. Three components get a color transform unless `-mct 0` says
otherwise. A comma-separated `-r` or `-q` writes one quality layer per value.

Notes on particular files:

- `g8_i` keeps every pass. It is the control: it decoded within the bound
  before this library handled truncation at all.
- `g8_r_r20_8_2` returns the source exactly when all three layers are decoded
  (the script checks that OpenJPEG does), and is larger than the single-layer
  lossless file because of its extra packet headers. OpenJPEG still leaves
  out trailing passes of every block, the ones that code nothing, so the
  blocks count as cut short while nothing is lost.
- `g8_i_r20_8_2` is larger than `g8_i` for the same reason: its last layer
  asks for half the raw size, which is more than the whole file needs.
- `g8_r_m42_r20_8_2` and `g8_i_m58_r10` set the code-block style with `-M`:
  42 is reset of the context probabilities, vertically causal context and
  segmentation symbols (Table A.19 bits 0x02, 0x08, 0x20), and 58 adds
  predictable termination (0x10). Each changes what the arithmetic decoder is
  asked from the first affected symbol on, so a decoder has to honor the style
  and stop at the last coded pass in the same loop. Across ten styles, three
  images and eight sets of arguments, whole and layer by layer, 480 such
  decodes agree with OpenJPEG to this bound; these two are the ones kept.

## References

`<fixture>_<c>.pgx` is component `c` of

    opj_decompress -i <fixture>.j2k -o <fixture>.pgx

and, for a fixture with several quality layers, `<fixture>.l<k>_<c>.pgx` is
component `c` of its first `k` layers,

    opj_decompress -i <fixture>.j2k -l <k> -o <fixture>.l<k>.pgx

PGX is the format of the ISO conformance references: a text line
`PG ML <sign> <depth> <width> <height>` and then one sample per pixel, most
significant byte first. It holds signed samples and any depth, which PGM does
not, so one reader serves every fixture.

## What the tests hold a decode to

| codestream           | bound                    | why                                                                  |
| -------------------- | ------------------------ | -------------------------------------------------------------------- |
| reversible (5/3)     | equal to OpenJPEG        | the whole decode is integer arithmetic                               |
| irreversible (9/7)   | within 1 of OpenJPEG     | OpenJPEG computes in 32-bit floats, this library in 64-bit           |
| `g16_i_r6`           | within 3 of OpenJPEG     | OpenJPEG scales the highpass by 1.625732422, where 2/K is 1.625786   |

Measured for the last row: the same source written with `-I` alone decodes
0.84 counts RMS from the source through OpenJPEG and 0.18 through this
library, and on that image the two decodes differ by up to 3. Another 16-bit image
can differ by more.

`truncKnownShortfalls` in the test is a ratchet for a fixture that is outside
its bound for a reason other than truncation: a listed fixture that comes
within its bound fails the test until its entry is removed. It is empty now.
Two fixtures were on it, for defects present with every pass kept as well, and
both were fixed with the tiled irreversible work:

- `rgb8_i_r12`, the irreversible color transform. The decoder rounded each
  component before the transform and again after it, the second time with a
  conversion that rounds negative values up. `opj_compress -i rgb8.ppm -I`
  decoded 409 of 4608 samples more than one count from OpenJPEG, by up to 3;
  this fixture, 435.
- `g8_i_t48x32_r8`, irreversible tiles away from the image origin.
  `opj_compress -i gray8.pgm -I -t 48,32` decoded 2768 of 6144 samples more
  than one count from OpenJPEG, by up to 27; this fixture, 2760.

Both now hold the decoder to the one-count bound, through `Decode`,
`DecodeConfig` and the `ProgressiveDecoder`.
