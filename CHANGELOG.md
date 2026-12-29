# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and versions follow the rules in [RELEASING.md](RELEASING.md#versions).

## [Unreleased]

### Added
- **`DEFECTS.md` lists each security defect by the releases that have it**, from v1.0.0 on, each
  measured by running the record's own file or call on that release. 14 are in v1.5.12 and are
  fixed or held here; the other 12 were in a beta at most. A record's `releases` line holds it,
  and `scripts/defects.py --check` holds the line to the tags.
- **`POLICY.md`**: what the library holds itself to, and where each part of it can be checked.
  `SECURITY.md` says what counts as a security defect here, and no longer speaks of disclosure
  timing or tells users to expect excessive memory use from a malformed file.
- **`Config.MatchOpenJPEG`.** `DecodeConfig` and `DecodeConfigCost` do with color what
  `opj_decompress` 2.5.4 does, where that differs from this library's default, which follows the
  standards: sYCC, and luma with color differences at 4:2:2 or 4:2:0 whatever the file calls
  them, converted to RGB with OpenJPEG's coefficients, each pixel with the color difference
  OpenJPEG pairs it with; e-sYCC converted with sYCC's matrix; the stored samples for the
  colorspaces OpenJPEG does not convert; a palette index past the last entry given the last.
  Of a lossless file the samples are what OpenJPEG's source computes as it is written, and a build
  of OpenJPEG may cut a sample one count the other way where its exact value is within the
  rounding error of the cut, and e-sYCC deeper than 20 bits by more. The option's comment lists
  what it does not match. A reduced 4:2:0 decode in which OpenJPEG reads color differences it
  does not have, and channels of 31 bits, which its `int` cannot hold, are refused by name;
  signed channels and two color channels beside an opacity are refused as they are without the
  option, where OpenJPEG writes a picture, and so are channels of unequal depths, which it
  writes apart. An area or resolution with no row or no column of the color differences, of
  which OpenJPEG writes nothing or, of a few, one row that can go by the order of the tiles, is
  converted with the sample over each pixel. A color profile is not applied, and OpenJPEG's
  lossy wavelet is not reproduced.
- **`ColorSpaceYCbCr1`**, for colorspace 1, which was reported as `ColorSpaceSYCC`.
- **`Options.DisableColorTransform`** leaves the color transform out, in every encode function and
  with every profile, for three planes that are not red, green and blue (defect 133).
- **`Metadata.CodePoints` and `ColorCodePoints`**: the ITU-T H.273 code points a JPH or JPX file
  gives its color by (METH 5), and whether `Decode` converts the samples to RGB.
- **`Tolerance`, `SetDefaultTolerance`, `Config.Tolerance` and `Config.Report`.** `Tolerant` decodes
  what a damaged file holds and lists in a `Report` what it went past; `Strict` refuses whatever the
  default. `ErrTruncated` names a codestream cut short.
- **`RELEASING.md`: the channels and how a version is tagged.** Betas, then
  candidates, then the release each candidate becomes on the same commit;
  `scripts/release-check.sh` decides each tag.
- **`cmd/candidate`: test your module against a release before it is one.**
  `go run github.com/mrjoshuak/go-jpeg2000/cmd/candidate@beta` runs your tests against each
  release candidate you do not use yet, on a copy of your `go.mod`; the README has a daily job.
- **`Options.TilePartsPerResolution`: one tile-part per resolution level**,
  lowest first — OpenJPH's `-tileparts R`. With `WritePacketLengths` the TLM
  marker then lists each resolution's tile-part, so where every resolution
  ends is known from the main header alone and, for an image of one tile, a
  prefix of the codestream decodes to the lower resolutions. Tile-part k of a
  tile is always resolution k: a resolution with no packets, which a small
  tile has at its lowest levels, gets an empty tile-part, as OpenJPH writes.
  With several tiles the tile-parts are written tile by tile. This is what DICOM's HTJ2K Lossless RPCL
  transfer syntax (1.2.840.10008.1.2.4.202) means by TLM finding "the
  resolution breakpoints". TPsot counts up from zero and TNsot gives the count;
  each tile-part's PLT lists only its own packets. RPCL, RLCP and single-layer
  LRCP are accepted; PCRL, CPRL and multi-layer LRCP interleave resolutions and
  are refused rather than written as something else.
- **Signed 16-bit input: `Int16Image`, `EncodeInt16`, `DecodeInt16` and
  `DecodeInt16Config`.** Go's `image.Image` types are unsigned, so a signed
  source — CT in Hounsfield units is the common one — had to be offset into an
  unsigned range, and the codestream then described something other than the
  data (DICOM ties PixelRepresentation to the SIZ sign bit). `EncodeInt16`
  declares each component 16-bit signed (Ssiz 0x8F), skips the DC level shift
  as G.1.2 requires for signed components, and codes losslessly on both the
  Part 1 and HT paths; like `EncodeHalf` it forces `Lossless` on a copy of the
  caller's options. `DecodeInt16` refuses unsigned, wider-than-16-bit and NLT
  (float) components rather than reinterpreting them.
- **`Int16Image.BitDepth`: signed samples at 1 to 16 bits.** CT is usually 12
  or 13 bits stored in 16. `EncodeInt16` writes the image's depth as the
  precision in SIZ (Ssiz 0x8B for 12 bits) and returns an error for a sample
  outside that depth's signed range, naming it. `DecodeInt16` sets the field
  from the codestream. Zero means 16, so existing callers write the same bytes
  as before.
- **`Options.WriteTilePartLengths`: TLM without PLT.** `WritePacketLengths`
  writes both markers; this writes the tile-part map alone, as OpenJPH's
  `-tlm_marker` does, for a reader that wants to find tile-parts and never
  opens a packet length. With `TilePartsPerResolution` that is where each
  resolution ends.
- **`ErrUnsupportedFeature`: the decoder says what it cannot read.** A
  well-formed codestream that uses a part of ISO/IEC 15444-1 or 15444-15 this
  decoder does not implement is refused with an error that wraps
  `ErrUnsupportedFeature` and names the feature, for example
  `jpeg2000: code-block style 0x04: termination on each coding pass (0x04) is
  not supported`. Every entry point that returns samples does it: `Decode`,
  `DecodeConfig`, `DecodeConfigCost`, `DecodeFloat`, `DecodeHalf`,
  `DecodeInt16`, the `Config` forms of the last three, and
  `ProgressiveDecoder`. What a header declares is refused before the first
  tile is decoded, and the two things only a packet shows, a code-block below
  a region-of-interest shift and an HT refinement pass, where they are met.
  `BuildPacketIndex` and `ExtractPackets` refuse the features that move
  packets and index the rest. `DecodeMetadata`
  refuses nothing: the header of such a file is read correctly. Until now each
  of these features was parsed, ignored, and decoded to samples off by
  thousands with a nil error; thirteen of the 23 ISO/IEC 15444-4 class 1
  conformance codestreams did that. What is refused is listed under Changed.
- **Code-block styles reset, vertically causal context and segmentation
  symbols are decoded** (Table A.19 bits 0x02, 0x08, 0x20), and predictable
  termination (0x10) is accepted as needing nothing from a decoder. The block
  decoder was never told the style. `opj_compress -M 2`, `-M 8` and `-M 32`
  each decoded with about 6110 of 6144 samples wrong and no error. They and
  their combinations are now exact on 787 OpenJPEG-written files across ten
  images, and on files cut short by a rate or quality target the styled decode
  stops at the last coded pass like any other: 480 such decodes, whole and
  layer by layer, equal OpenJPEG's for 5/3 and are within one count for 9/7.
- **POC is applied**, in the main header and in tile-part headers, including
  progressions that overlap (A.6.6, B.12.2). The parser stored the marker and
  the packet walk read the COD's order regardless: a three-component
  `opj_compress -POC` file decoded with 18302 of 18432 samples wrong.
  `BuildPacketIndex` follows it too. A POC whose progressions would revisit
  more packets than its tile's data could hold is an error, not a long walk.
- **QCD and QCC in a tile-part header are applied to their tile** (A.6.4,
  A.6.5). Conformance file p1_04 gives 63 of its 64 tiles a QCD of their own.
- **A COC or QCC that is in force for every component is used.** One on the
  only component of an image, or the same one on all of them, replaces the COD
  or QCD (A.6.2, A.6.5); the decoder read the default it replaced.
- **A QCC that sets one component apart is applied** (defect 13), in the main
  header or a tile-part header and by every reader: each component is
  dequantized by the QCC or QCD in force for it (A.6.4, A.6.5). Such a file
  was refused by name. OpenJPH writes one with `-qfactor` under the color
  transform. The 14 files it was held to, of 8, 10, 12 and 16 bits, decode
  within one count of OpenJPH's and OpenJPEG's images.
- **Scalar derived quantization is decoded** (defect 36), each subband's
  exponent from the LL band's by Equation E-5, in a QCD or a QCC. It was
  refused by name where the file has a decomposition level. The 11 files it
  was held to, of 8, 12 and 16 bits, decode within one count of OpenJPEG's
  image. An exponent that E-5 puts below 0, for which the standard has no
  rule, is refused by name.

### Changed
- **What the documentation says of Part 2 and of the ITU-R texts is checked against them.**
  ISO/IEC 15444-2, BT.601-5 and BT.709-3 were read beside every place that cites them, and the
  comments and capability rows that said what a text does not, or named a wrong clause, are
  corrected. A component transform of SGcod 3 or 5 is refused as reserved, as Table A.8 has it,
  where the refusal named it as a transform.
- **`Encode` refuses an option value it cannot honor** (defects 129, 130, 135), with an error that
  names the field and nothing written; so do `EncodeFloat`, `EncodeHalf` and `EncodeInt16`. A value
  too large for its field used to wrap, and the file held another image. A block size or
  `Precision` out of range was replaced without a word. Ten kinds of file that this library or a
  reference decoder refuses were written, an image with no samples among them. `HTBlockWidth`
  and `HTBlockHeight` of 128 by 128, which their comment called the default, are an error: leave
  them 0 for 64 by 64, which is what was written.
- **Five options that did nothing are an error when set** (defect 20): `CompressionRatio`,
  `PrecinctSize`, `TileOffset`, `ImageOffset` and `ICCProfile`. Use `Quality`, `PrecinctSizes` and
  `ColorSpace`.
- **`EncodeFloat` and `EncodeHalf` refuse `Precision` and `ComponentSubsampling`** (defect 134),
  which they ignored. `EncodeInt16` refuses `Precision`: its depth is `Int16Image.BitDepth`.
- **A `Profile` is written only on a file that meets it** (defect 142). `Encode` refuses the rest.
  The cinema profiles and `ProfilePart2` are always refused, and a color image can carry Profile-0
  and Profile-1 only. Bit rates, which need a frame rate, are not checked.
- **In RPCL and PCRL a subsampling factor must be a power of two**, as the format requires.
- **A comment is stored under a label that is true of it** (defect 138): as ISO/IEC 8859-15 where
  that holds it, and as UTF-8 marked as binary data otherwise, and it is read back by its label. A
  non-ASCII comment from an earlier release reads as its label says, "é" as "Ã©".
- **Lossy HTJ2K files declare the irreversible transform** in their CAP segment (defect 146). Their
  bytes differ in that field from those of earlier releases; the samples do not.
- **A file that uses another part of the standard is refused by name** (defects 140, 144, 145),
  with an error that wraps `ErrUnsupportedFeature`: a Part 2 or JP3D codestream, JPSEC protection,
  and a JPX, JPM or Motion JPEG 2000 file of more than one image. They were decoded as if plain: up
  to 12,171 of 12,288 samples wrong. A JPX file that lists `jp2` or `jph` as compatible still
  returns its first codestream. `DecodeMetadata` and `BuildPacketIndex` refuse them too.
- **`Decode` refuses integer samples deeper than 31 bits** (defect 141). It returned them wrong:
  234 of 1,024 at 33 bits, and one count off in 17 of 2,000,000 at 32. No call returns integers
  that deep, so such a file is not read; 32-bit float files are not affected.
- **`PacketIndex.PacketsForRegion` counts the area from the image's corner** (defect 118), as
  `Config.DecodeArea` does, and returns every packet a decode of it needs. If you add the image's
  offset yourself, stop: with it you now get the packets of another area. It left out the packets
  the wavelet reaches into, 18 of 21 for a 32 by 32 area of a 128 by 128 file.
- **`ProgressiveDecoder.Complete` is true when every packet of the file has arrived, and not
  before** (defect 112). `FeedPacket` returns an error for a packet the file does not have.
- **`ProgressiveDecoder.Reconstruct` returns an image as large as the highest resolution any
  packet has arrived of** (defect 121), once something of each lower one has, so it can be larger,
  earlier, than it was. One missing precinct held it at half size.
- **The packet index and the progressive decoder refuse what a packet's address cannot hold**
  (defect 117), with `ErrUnsupportedFeature`: more than 256 components, or 65,536 precincts in a
  resolution. They returned other packets. `Decode` reads such files.
- **`BuildPacketIndex` and `ExtractPackets` check SOP markers as a decode does** (defect 147). A
  damaged file whose packets are not where its markers are is `ErrTruncated`; under `Tolerant` the
  tile's later packets are listed with no bytes. Misread packets were returned with no error.
- **`Encode` stores an `*image.CMYK` as its four inks** (defect 131) in a JP2 file labeled CMYK,
  so `Decode` returns the same image; it was converted to RGB. It is refused in `FormatJ2K`, which
  has no label. `ColorSpaceYCCK` is refused, since `Decode` refuses the files.
- **The color transform is applied to red, green and blue only** (defect 133; ITU-T T.800
  I.5.3.6): with no `Options.ColorSpace`, and under `ColorSpaceUnknown`, sRGB, e-sRGB and ROMM-RGB.
  Under every other value it is left out, in a raw codestream as in a JP2 file, and it is never
  applied to the inks of an `image.CMYK`. It was applied to any three components on one grid. A
  photograph labeled sYCC is 13.7% smaller lossless and 37.4% smaller at Quality 75, and one
  labeled CMY is 15.5% and 41.0% larger. The files decode to the same samples.
- **An `image.YCbCr` or `image.NYCbCrA` is stored in a JP2 file as its Y, Cb and Cr** (defect 148),
  on the image's own chroma grid and labeled sYCC, where `Options.ColorSpace` is unset,
  `ColorSpaceUnknown` or `ColorSpaceSYCC` and the depth is 8 bits. It was converted to RGB, which
  does not give every Y, Cb and Cr back. A lossless file now does, by `Decode` and by OpenJPEG, and
  a 4:2:0 photograph takes 46% fewer bytes lossless and 59% fewer at Quality 75. Under
  `ColorSpaceSRGB`, and in a raw codestream, the RGB is stored as before.
- **`Decode` returns an 8-bit sYCC file as an `*image.YCbCr`, or an `*image.NYCbCrA` where it has
  an alpha channel**, holding the stored planes, whoever wrote the file. It returned an
  `*image.RGBA` of the converted colors. Read through `At`, each color is within one count of
  that conversion, for every Y, Cb and Cr (`TestYCbCrColorsAreWithinOneOfTheConversion`); it is
  not what v1.5.12 returned, which converted with BT.709's coefficients (defect 17). Code that
  asserts the type has to take the new ones. `Config.MatchOpenJPEG` returns the
  RGB as before.
- **A file that names no colorspace is read as sYCC where its components are a luma and two
  subsampled color differences** (defect 190): exactly three, the first at every pixel and the
  second and third subsampled alike, as in 4:2:0. `Decode` returned them as red, green and blue:
  of the 288 samples of a 4:2:0 codestream 286 were not the ones OpenJPEG returns, by up to 246.
  It returns an `*image.YCbCr` of the stored planes at 8 bits and converts at other depths, as for
  a file labeled sYCC; `Config.MatchOpenJPEG` returns the RGB. The 13 files it was held to, of 8,
  10 and 12 bits at 4:2:0 and 4:2:2, are within one count of OpenJPEG's image; under an odd image
  offset the top row and left column are not, as for any subsampled file (defect 180). Three
  components of one size are red, green and blue as before, a file that names a colorspace is
  believed, and `Metadata.ColorSpace` is `ColorSpaceUnspecified` as before. Code that asserts
  `*image.RGBA` for such a codestream has to take the new type, and code that read its planes out
  of the colors of `At` gets converted colors: the planes are the image's `Y`, `Cb` and `Cr`, and
  `DecodeFloat` returns the components unconverted at any depth.
- **A code-block width or height with one of its four unassigned bits set is read** (ISO/IEC
  15444-1 A.1.3 and Table A.18), by its low four bits, as the standard has a decoder do. It was
  refused as malformed. OpenJPEG 2.5.4 and OpenJPH 0.33.0 both refuse such a file.
- **`Encode` refuses an `image.YCbCr` or `image.NYCbCrA` under a label its samples are not**
  (defect 188), in a JP2 file: every `Options.ColorSpace` but `ColorSpaceSYCC`, which stores the
  planes, and `ColorSpaceSRGB`, which stores the RGB of its colors. It stored that RGB under
  whichever label was asked for, and a photograph written as sYCC came back from `Decode` and from
  OpenJPEG a mean of 59 counts from itself. A file written that way holds RGB whatever it says.
- **`Encode` refuses an `Options.ColorSpace` the image is not in** (defect 143):
  `ColorSpaceBilevel` on anything but one component of one bit, `ColorSpaceGray` and
  `ColorSpaceSRGB` on the wrong number of colors, `ColorSpaceCMYK` on anything but an
  `*image.CMYK`, and any label on signed samples. It wrote the label regardless.
- **A codestream without one of its tiles is refused with `ErrTruncated`** (defect 120), as is one
  that ends with an EOC marker and lacks tile-parts the decode needs. It decoded to flat gray or a
  blurred image with no error. A `Tolerant` decode returns the image and lists what is missing in
  its `Report`. A file cut after a whole tile-part still decodes at the resolution or layers it
  holds.
- **`Decode` of a file of two, or five or more, channels returns an error that wraps
  `ErrUnsupportedFeature`** (defect 124) and names the decodes that read the file.
- **A damaged file with SOP markers is an error** (defect 110). A decode that lost its place among
  the packets went on at the next marker and returned a damaged image with a nil error. It now
  returns an error that wraps `ErrTruncated`. A `Tolerant` decode still goes on, lists the loss in
  its `Report`, and leaves out the damaged packet and the later ones that depend on it. In a file
  with SOP markers, bytes left after a tile's last packet are refused too.
- **A decode area that holds no sample is an error** (defect 119). A `Config.DecodeArea` outside the
  image, or empty, returned the whole image. An area partly outside is still clipped to the image.
- **`ReduceResolution` past the file's levels is an error** (defect 111) that names the most the
  file allows. It returned a flat gray image of the reduced size.
- **A float decode that approximates returns finite samples** (defect 109). At a reduced
  resolution, from fewer layers or from a damaged file, a sample past the format's range comes
  back as the largest finite value of its sign. A 32-bit float file returned
  `ErrSampleNotRepresentable` there and now returns the image. A whole decode of a lossless file
  is exact, infinities and NaNs included.
- **Lossy files are much smaller, and as lossy as `Quality` says** (defect 75). `Quality` has always
  been documented as the largest difference allowed between a decoded sample and the source, and
  the encoder kept to about a hundredth of it. It now uses what is asked for: a 768x512 photograph
  at Quality 75 takes 315 KB where it took 1,333 KB. An 8-bit file at Quality 50 decoded exactly and
  no longer does (the photograph's worst sample is 15 counts off). Quality 100 is still exact at 8
  bits; at 16 bits it allows 128 counts of 65,535, where files were within about 3. For an exact
  image use `Lossless`, which is also the smaller file for 8-bit images above about Quality 80.
  Lossless files do not change.
- **Below 8 bits `Quality` no longer asks for less than half a count** (defect 132). A difference
  under half a count is gone when a decoder rounds to a sample, so the top of the scale bought
  bytes and no fidelity: a 1-bit photograph at Quality 75 was 11,458 bytes and exact, and is 2,688
  now, still exact. Every Quality from 100 down to 90 at 7 bits, 60 at 4 and 30 at 1 writes the
  same file. Files of 8 bits and more do not change by a byte, and neither do lossless files, which
  are still the smaller exact ones (1,328 bytes for that photograph).
- **Lossy encoding takes a different time.** It is faster on several cores, and for Part 1 on one.
  HT on one core takes about as long as before, up to 1.5 times on some images, and an image of a
  few thousand pixels takes up to three times as long, a fraction of a millisecond.
- **8-bit color encoded with one resolution is exact at Quality 100** (defect 21); it was within
  one count.
- **`DecodeFloat` and the progressive decoder clip a sample to its component's range** (defect 107),
  as `Decode`, OpenJPEG and OpenJPH do; they returned a lossy file's overshoot as it was. A sample
  far outside the range no longer wraps to the other end of it, and an unsigned 32-bit image no
  longer decodes with its upper half black.
- **`ProgressiveDecoder.Reconstruct` returns an error for a packet fed short** (defect 105), where
  it returned a wrong image. The error wraps `ErrTruncated`, and feeding the whole packet clears
  it; after `SetDefaultTolerance(Tolerant)` the image is the one without that packet. A packet fed
  with no data counts as not arrived, in `Complete` and `ReceivedPackets` too.
- **A tile-part that ends inside a packet, with more of its tile after it, is refused** (defect
  106), with `ErrTruncated`, by the decodes and the packet index. With SOP markers a decode used to
  go on at the next one with no error; a `Tolerant` decode still does, and lists the loss in its
  `Report`. Whole packets missing from between two tile-parts show only where the file has PLT or
  SOP marker segments.
- **The packet index is right for a tile with PLT in only some of its tile-parts** (defect 103),
  and an HT file cut inside an SOP segment decodes as far as it goes (defect 104).
- **Results are the same on every platform** (defect 80). A lossy color encode, and a decode of
  sYCC, YCbCr(2) or e-sYCC, could differ by a few bytes or one count between arm64 and amd64, and
  on amd64 built with `GOAMD64=v3` by Go 1.25 or later. Those builds now give what amd64 gave.
- **`BuildPacketIndex` and `ExtractPackets` refuse a codestream cut short** (defect 63), with the
  error a decode returns. After `SetDefaultTolerance(Tolerant)` they hold the packets that lie
  wholly before the cut; a packet they do not hold has no range and no bytes.
- **`Decode` refuses PhotoYCC, CIELab, CIEJab and ROMM-RGB files** (defects 99 to 102), which it
  converted to the wrong colors, and `Encode` refuses to write those labels. `DecodeFloat` returns
  the stored samples.
- **A file of colorspace 1 is reported as `ColorSpaceYCbCr1`, and `Decode` refuses it** (defect
  97). Releases through v1.5.12 wrote `ColorSpaceSYCC` as 1, so `Decode` refuses those files too;
  `DecodeFloat` returns their samples.
- **Bi-level, video-range YCbCr and YPbPr files decode to other values** (defects 96 and 98).
  Colorspace 0 decodes 0 as white, and colorspaces 4, 22 and 23 are converted from video range.
  `Encode` writes `ColorSpaceBilevel` as 15, whose 1 is white; a bi-level file an earlier release
  wrote is labeled 0 and decodes inverted, and `Config.MatchOpenJPEG` returns it as stored.
- **A JP2 file's palette and channel definition boxes are applied** (defects 48 and 49). An
  indexed-color file decodes to its colors, where it returned its indices as gray, and channels
  stored in another order come back in color order. A malformed box is refused.
- **Straight alpha is written and read as straight** (defect 18). `Encode` of an `*image.NRGBA`
  writes a channel definition box that says so, and `Decode` returns `*image.NRGBA` for such a
  file, where it returned `*image.RGBA`. A fourth channel with no box decodes as before.
- **An 8-bit CMYK JP2 file decodes to `*image.CMYK`** (defect 47), where it returned `*image.RGBA`
  with K as the alpha. CMYK of another depth, and YCCK (defect 95), are refused.
- **The first color specification box is the one used** (defect 94), not the last, and a file with
  an ICC profile reports `ColorSpaceUnknown`, where it reported bilevel (defect 93).
- **`Decode`, `DecodeConfig` and `image.Decode` refuse a file with a signed component** (defect 15).
  They returned it with every negative sample set to zero. The error names `DecodeInt16` and
  `DecodeFloat`, which return signed samples as they are.
- **`DecodeFloat` and the progressive decoder refuse integer samples deeper than 24 bits** (defect
  45), which float32 cannot hold exactly. Floating-point samples are unaffected.
- **sYCC, e-sYCC and e-sRGB files decode to other colors** (defects 17 and 91): each is now
  converted as its standard defines, and an 8-bit sYCC file comes back as its planes, whose colors
  are those (defect 148). An e-sRGB file at a depth other than 10, 12 or 16 bits is refused, and
  `Encode` refuses to write one.
- **`image.DecodeConfig` returns a color model, and refuses what `image.Decode` refuses** (defect
  92). `DecodeMetadata` still gives the dimensions of such a file.
- **A codestream cut short is an error by default** (defect 30), as in OpenJPEG. It used to decode
  partially with a nil error. A truncation the standard allows still decodes. OpenJPH by default
  returns a picture for most cuts and says the file ended early.
- **A file written with `EnableSOP` and `WritePacketLengths` has other PLT
  lengths.** Each length now counts the six bytes of the SOP segment in
  front of its packet, where v1.5.9 to v1.5.12 left them out. Nothing else
  in the file differs, and the image is the same. A reader that adds the
  lengths up finds the packets of a new file where they are; of an old one
  it finds each six bytes early for every SOP before it, unless it knows the
  old form. This library knows it: `BuildPacketIndex`, `ExtractPackets` and
  what is built on them read files of those four releases as they read new
  ones, telling them apart by their bytes. A file of the old form has the
  second packet's SOP six bytes past where the first length ends, where a
  file written to the standard cannot have one, and a tile-part of one
  packet has six bytes more than its length. Nothing written to the
  standard is read as the old form, whole or cut short. A file of those
  releases that is cut short fewer than twelve bytes after the first packet
  of a tile-part is read as written there, since the bytes that would say
  are missing. OpenJPEG and OpenJPH do not use the lengths and decode both.
  The reason is under Fixed.
- **`Options.Precision` writes other samples at a depth below the image's.**
  It scales a sample down by a shift now, v >> (n - p), where it divided, v
  * (2^p - 1) / (2^n - 1) truncated. A file written from the same image with
  the same options therefore differs from one an earlier version wrote, by
  one count in the samples where the two rules part: an 8-bit 16 went to 0
  at four bits and goes to 1. That is at every depth below the image's own,
  the ones the old rule round-tripped as well. Of 804 encodes that set a
  precision in a corpus of 4,394 through the public API, the bytes of 560
  changed. Scaling up to a depth above the image's is as it was. The reason
  is under Fixed: the shift is the inverse of the scaling `Decode` applies,
  and the division was not.
- **No `unsafe`, and one Part 1 block encoder.** The block encoder read and
  wrote its flag and coefficient arrays through `unsafe.Pointer`, the only use
  of the package in the module. It indexes them now. Measured in CI on an AMD
  EPYC 9V74 and an Arm Neoverse-N2, the encoder with Go's bounds checks is
  within -0.2% to +2.4% of the one without them on amd64 and 0.8% to 3.6%
  faster on arm64. An image codec is where an attacker looks first, and a
  bounds check that cannot be skipped is worth more than that. With the
  growing output buffer and the builtin clear described below as well, the
  block encoder was measured against the released one on CI's runners on
  2026-12-22 (AMD EPYC 7763 and Arm Neoverse-N2), each built at six
  randomized link layouts and compared by the mean of every layout's best
  time: 6.5% faster over seven block shapes on amd64, faster at every
  layout, and 0.07% slower on arm64, where six shapes are within 1% and the
  4x4 block is 2.3% slower. Two builds of one source that differ only in
  link layout differ by more than that, which is why a plain comparison of
  two binaries gave 3% faster on amd64 and 3% slower on arm64 for the buffer
  change alone.
  **The `purego` build tag is gone.** It chose a second encoder, `EncodeSafe`,
  which kept the coder's state in struct fields and measured 9% to 14% slower
  on amd64 and 35% to 39% slower on arm64. The library built with the tag,
  the tests of `internal/entropy` did not, and CI never ran it. `-tags purego`
  still builds, and now builds what every other build does. `EncodeSafe` and
  the eleven functions only it called are deleted with the seven tests that
  existed to execute them; the two things those tests asserted are asserted
  of the live code (`TestMQByteOutFollowsFigureC3`, `TestT1_Encode_AllZeros`).
  `scripts/deadcode.sh` analyses three build configurations where it had six.
  With the second encoder gone, nothing in `go test` compared the first with
  anything but this package's own decoder, so it is now held to OpenJPEG's
  bytes: `TestT1EncodeOpenJPEGBlock` and `TestT1EncodeOpenJPEGBands` give it
  the coefficients of five code-blocks `opj_compress` coded, the four
  subbands of a one-level decomposition and one with no wavelet, and require
  the bytes `opj_compress` wrote. The mutation
  `t1-encode-run-length-ignores-north` is a defect in the encoder alone that
  three round-trip tests pass and these do not.
- **The block encoder's flag array is cleared by Go's `clear`**, and the
  assembly that cleared it on amd64 and arm64 is deleted (`clearFlags_avx`,
  `clearFlags_neon`, 111 lines). Measured on CI's runners on 2026-12-22, an
  Intel Xeon Platinum 8573C and an Arm Neoverse-N2, with both ways in one
  binary: a whole block encode shows no significant difference in any of
  seven block shapes on amd64, and on arm64 none in five and 0.05% and 0.2%
  in favor of the builtin in the other two. Alone, the builtin clears 47% to
  64% faster at every size on amd64, and 27% to 39% faster at six of seven
  sizes on arm64, where the 324 flags of a 16x16 block take 17% longer. The
  decoder never called the routine: it takes a new coder
  for each block and clears the flags itself. What holds the clear is the
  reuse tests (`TestAuditT1Reuse` and the two pool tests), which fail without
  it.
- **A Part 1 block coder makes its encoder's output buffer when it first
  encodes, and not before.** `NewT1` and the pool gave every block coder an
  8 KB buffer for the MQ encoder's output. A decoder's block coder never
  encodes, and the encoder's first `Encode` replaced that buffer with one of
  the size it needs. `BenchmarkAuditDecode` does not move for it, in bytes or
  in allocations: the compiler was already keeping the buffer off the heap at
  both of the decoder's call sites (`make([]byte, 1, 8192) does not escape`),
  so what a decode loses is 8 KB of stack cleared for each code-block, which
  is in the code the compiler writes for arm64 at both sites. An encode loses
  one allocation of 8 KB for each block coder the pool has to make: a 64x64
  block coded on a new one takes 5 allocations and 62.5 KB where it took 6
  and 70.7 KB. `BenchmarkAuditEncode` is too coarse to show that. Its Part 1
  row moved by 24 KB and four allocations, and rows that never use this coder
  moved as far.
- **Refused by name where it used to decode wrongly.** Each of these returns
  an error wrapping `ErrUnsupportedFeature`:
  - selective arithmetic coding bypass and termination on each coding pass
    (code-block style 0x01 and 0x04), which divide a code-block's data into
    codeword segments the packet reader does not read;
  - HT code-blocks mixed with Part 1 ones (style bit 7), and an HT code-block
    carrying more than its cleanup pass;
  - components whose coding styles differ (COC);
  - PPM and PPT;
  - scalar derived quantization that gives a subband an exponent below 0;
  - a region of interest whose code-blocks carry bit-planes below the shift
    (RGN);
  - a COD or COC in a tile-part header that changes the tile's coding style.

  `Decode` also refuses components of different precisions, which an
  `image.Image` cannot hold and `DecodeFloat` returns as they are.
  `ProgressiveDecoder` also refuses subsampled components and coefficients
  wider than 32 bits (binary32 samples); `Reconstruct` returned the first in a
  corner of its plane and the second as untransformed wavelet coefficients.
- **An RGN marker over a codestream that holds nothing below its shift still
  decodes**, exactly, as it always has. That is what `opj_compress -ROI`
  writes: the marker, and nothing scaled. Decoding such a code-block as if the
  marker were absent is what the standard asks for, and `checkROIBlock` gives
  the argument; a block that does reach below the shift is what is refused.
- **An HT codestream that sets Part 1 style bits an HT code-block has no use
  for still decodes.** ISO/IEC 15444-15 requires five of them to be zero
  beside HT; `ojph_expand` refuses such a file and `opj_decompress` reads it as
  if they were clear, which is what this decoder has always done.
- **Lossy color is no longer rounded between the color transform and the
  wavelet.** The forward irreversible color transform's output went to the 9/7
  transform through an integer, which put up to half a count of error into each
  of Y, Cb and Cr that no step size could remove: at Quality 100, where a gray
  image decodes exactly through OpenJPEG, an RGB one came back with a mean
  absolute error of 0.32 counts. It now stays in floating point. An 8-bit RGB
  image at Quality 100 decodes exactly through OpenJPEG, OpenJPH and this
  library at two to six resolutions, tiled and untiled, on both coders (90
  files). With one resolution it is within one count, on at most 6% of
  samples (18 files), where a file written before was up to two counts out on
  44% of them. `Options.Quality` said 100 reproduces 8-bit input exactly and
  now says which images that was measured for.
  **Every lossy RGB or RGBA encode therefore produces different bytes** from
  the previous release. Untiled, 23 of 24 files compared are within 0.4% of
  the same size; the other, Part 1 at Quality 100 with one resolution, is 15%
  larger, because the rounded coefficients had left its lowest bit-plane
  empty. Untiled lossy gray output, 8- and 16-bit, is byte-identical (24 files
  compared), and this change leaves lossless output alone (48); the next entry
  is what changes that. Tiled lossy output changes for the reason given under
  Fixed.
- **Every lossless codestream's QCD marker changes**, and with it the count of
  empty bit-planes in its packet headers: the exponents are the standard's,
  and the guard bits are measured (two, as before, unless the image needs
  more). The samples a file decodes to do not change, except for the
  full-range images described under Fixed, which were wrong before. A tiled
  lossless image is now transformed before the header is written, so the
  coefficients of all its tiles are held at once, and each component's plane
  is released when it has been cut into tiles.

- **What is refused for its size, and by what.** A codestream that was cut
  short is no longer refused for the precincts or the packets its header
  describes: precincts are set up as their packets are read, and the index
  does not store the packets a codestream does not reach. What a reader
  still sets up from a header is the tile, every resolution of every
  component of each tile that has data, from 74 to 320 bytes each. A
  codestream with fewer bytes than its headers describe packets cannot be
  complete, and is refused when its tiles have more than 2^19 of those
  between them, with the counts in the error; a complete codestream is read
  whatever it declares. `ProgressiveDecoder`, which is fed packets and holds
  no codestream to measure, applies that number to every reconstruction: it
  is 29,000 tiles of three components in six resolutions. `ExtractPackets`
  returns a `Packet` for every packet the headers describe, and refuses a
  codestream that cannot be complete and describes more than 2^22;
  `BuildPacketIndex` indexes what `ExtractPackets` refuses.

### Removed
- **Four built programs that were tracked by mistake**, 12.9 MB of arm64
  executables at the root, the first since v1.5.1. The module archive shrinks
  by that much, and the gate now fails on a compiled program that is tracked.
- **The code nothing reached.** Every function the public API could not reach
  is deleted, 125 that the gate's list had marked and four the deletion left
  with nothing to do, with the types, fields and constants only they used.
  None of it is in the public API, and no codestream written or decoded
  changes: 4351 encodes, and eleven reads of each of the 98 files under
  `testdata/` and in the standard's conformance suite, hash as they did.
  What went:
  - `internal/bio`, a bit reader and writer no packet went through, and the
    packet iterator, packet encoder and packet decoder in `internal/tcd`. The
    root package's packet layer, which is the one checked against OpenJPEG
    and OpenJPH, has always done that work.
  - `internal/tcd`'s tag tree, its tile encoder, `DecodeCodeBlock` and three
    accessors, and the precinct, coding-pass and code-block fields only they
    used. The package is what a decode needs of a tile: its geometry, and the
    dequantization and inverse transform of its coefficients.
  - `internal/dwt`'s single-level entry points, a quantizer, a dequantizer
    and a subband helper nothing used, and the last assembly in the module, two
    files of lifting steps nothing called. No assembly is left.
  - The plain Part 1 encoder passes, two generations older than the encoder
    in use, with the helpers and a sign-context table written for them.
  - `internal/mct`'s clamps, converters, float level shifts and `CustomMCT`.
  - Accessors in `internal/codestream` and `internal/box`, six subband
    helpers that described only a tile-component at the origin, and five
    helpers of the root package. `reconstructionBound`, which only tests
    use, moved to a test file.

  197 tests and 19 benchmarks existed to execute that code and went with it.
  Where one asserted something the standard says, through a function that is
  gone, the assertion is now on the function that does the job:
  `TestPacketHeaderBitStuffingB101` and `TestPacketWalkOrdersB12` on the
  packet layer in use, `TestBoxTypesAreTheStandardsFourCharacterCodes` on the
  box type constants, and `TestResolutionExtents_EquationB14` and
  `TestOneSplit_EquationB15` on `ForEachSubbandAt`. The second had no
  counterpart: with PCRL and CPRL walked in the wrong nest for one precinct
  a resolution, every other test in `go test` passes (mutation
  `packet-walk-position-orders-resolution-outside-component`). With bit
  stuffing taken out of the packet writer and reader together the round
  trips pass and six tests that read files OpenJPEG wrote do not; the first
  says which rule was broken (mutation `packet-header-no-bit-stuffing`).
  Coverage is
  above the 90% floor in every package without a test written for the
  number. `scripts/deadcode-known.txt` holds nothing marked for deletion,
  which is what `scripts/release-check.sh` requires.
- **The standalone MQ encoder is out of the block coder.** Once the plain
  coding passes were gone nothing in the library drove it, but every Part 1
  block coder still allocated one, with an 8 KB buffer, and the decoder takes
  a new block coder for each code-block. It is in a test file now, where the
  MQ decoder's tests use it. `T1.Reset` and `T1.Resize`, which only tests
  called, went too. A Part 1 decode of a 512x512 gray image allocates 5.78 MB
  where it allocated 6.90, in 2871 allocations where it made 3140, and
  returns the same samples. The unreachable-code check could not have shown
  this as it was: see Gate.
- **Two more methods nothing called**, which the second pass of the
  unreachable-code check found and the first could not: `Marker.IsDelimiter`
  in `internal/codestream` and `MQDecoder.ResetContext` in
  `internal/entropy`, each with the one test that executed it. Neither had a
  caller outside a test at any commit.
- **A tree nothing read.** For every tile of every decode,
  `TileDecoder.InitTile` built a record for each resolution, each subband and
  each code-block of each component, and nothing on the decode path read any
  of them: the root package works the geometry out itself. The band
  rectangles in the tree were not Equation B-15 either, which is the part of
  defect 9 that was left, and which nothing could notice. The tree is
  deleted with its three types and the two functions that built it. A
  512x512 gray decode makes 146 fewer allocations and a 256x256 RGBA one in
  32x32 code-blocks 585 fewer, and both return the same samples. Four tests
  looked only at the tree and went, one of them the skipped test that held
  its band rectangles to the standard; the rectangles that test and the
  resolution test had worked by hand are asserted on the geometry in use,
  which has them right (`TestTileGeometryHandWorkedOffsetTile`).
- **Box types nothing filled.** `internal/box` declared a type for the
  palette, component mapping, channel definition and resolution boxes, and
  the JP2 header a field for each. Nothing filled one and nothing read one:
  the header reader had an empty case for each box, with a comment where the
  parse would go. No support went with them, because there was none: the
  pclr, cmap, cdef and res boxes were not parsed. The six types with their
  sixteen fields, the four fields of the header and the empty cases were
  deleted, and, read eleven ways each, the 105 files of the corpus returned
  the same results as they did. The palette, component mapping and channel
  definition boxes have since come back with the parser that fills them and
  the code that uses them (defects 48 and 49). The resolution box is still
  read past.
- **Nine fields of the root package that were set and never read.** The
  encoder's layout kept a band list for each resolution "for callers that
  still read" it, and there were none. Each entry of the subband list
  carried its band type and its code-block grid, which the packet layer
  works out for itself, precinct by precinct; the one function that walks the
  list wants the rectangles. The tag tree kept its width, its height and the
  height of each level. All nine are deleted, with the two code-block
  parameters of `tileBands` that only fed them. The heights were a slice
  grown for every tag tree a decode builds: without it a 512x512 gray decode
  makes 44 fewer allocations and a 256x256 RGBA one in 32x32 code-blocks 176
  fewer, by the medians of three runs of `BenchmarkAuditDecode`, which move
  by one or two from run to run. Every codestream written and every file
  read hashes as it did.
- **A parser state nothing consulted.** The codestream parser recorded which
  part of the main header it had reached, in a field it set at each step and
  nothing read. The field, its type and the seven constants are deleted: four
  were only ever assigned to the field, and in the library the other three
  of the seven were never used at all.
- **Two more fields written and never read:** the MQ decoder's count of the
  times it ran past the end of its bytes, and the index a tile kept of
  itself. One test looked at the count; it asserts what the decoder does
  there by C.3.4, which is feed itself 1-bits, and fails if either number of
  that step is changed.
- **Two constants with the standard's values the wrong way round.**
  `internal/dwt` named the 5-3 transform 0 and the 9-7 transform 1. Table
  A.20 has 9-7 as 0 and 5-3 as 1, which is how the coding style is read.
  Nothing used either name. The 33 other constants nothing refers to are
  left, because each is a line of one of the standard's tables: fourteen box
  types, four code-block style bits, a comment type, a progression order,
  twelve context labels and a subband.
- **A column of the MQ state table nothing read.** Each of its 94 rows gave
  the most probable symbol of its state, and nothing read the field: the
  coder takes the symbol from whether the state's index is odd, which is
  what all 94 rows said. Every codestream written and every file read
  hashes as it did.
- **Four fields of the tile-part header no library code touched:** the tile
  index, tile-part length, tile-part index and tile-part count of the SOT
  segment. The decoder reads those from the bytes it holds. The one thing
  that filled the fields was the stream reader that has lived in a test file
  since nothing but tests called it, and the one thing that read them was a
  test of that reader.
- **Three parameters nothing read.** The Part 1 decoder's run-length test
  took the bit-plane, which the condition for a run (D.3.4: four
  coefficients of a column of a stripe, none significant or visited, none
  with a significant neighbor) does not depend on. The sample limit of a
  decode took the length of the input and returned a constant. And
  `checkConfig`, called first by five decode entry points, took the
  configuration and returned nil: it was kept "as the one place to refuse
  from" and refused nothing. The first parameter and the other two functions
  are gone. No codestream written and no file read changes.
- **The HT block coder is no longer told the subband.** Its encoder and its
  three decode entry points took a subband type and read it nowhere. A
  Part 1 block is coded by its subband, which picks the context table; an HT
  block is not, and both reference decoders read every subband of this
  library's HT files exactly with the argument ignored. It is removed from
  the four signatures and from every call.

### Fixed
- **A codestream cut inside a tile-part header ends there for every reader** (defect 227). Where
  the header's comment held bytes that read as tile-parts, a tolerant decode returned them as
  picture. A tolerant decode now returns the tiles in front and lists the rest. A header that
  cannot be read in a whole file is not a cut: `BuildPacketIndex` and `ExtractPackets` refuse it
  by name, tolerant or not, where a tolerant index stopped there with no error.
- **A tile-part whose header cannot be read ends where its Psot leads** (defect 232). A tolerant
  decode searched inside it and could take a tile-part quoted in a comment for the file's own.
  Where the Psot is wrong as well the search remains; the comment of `Tolerant` says what it
  can take.
- **A file is no longer refused for having more tiles than its bytes could carry** (defect 229).
  A valid file whose missing tiles hold no sample was refused, and a many-tile file cut short
  was refused under `Tolerant` and not named as cut short under `Strict`. It is `ErrTruncated`
  now, and read with its missing tiles listed under `Tolerant`.
- **A failing `io.Reader` is not reported as a file cut short** (defect 230). In the first 12
  bytes its own error was lost. Input of no bytes is `ErrTruncated` from every reader, where it
  was a bare `io.EOF` or "codestream is empty".
- **The progressive decoder holds 1-bit samples under an NLT to their range** (defect 231), as it
  holds every other width.
- **Comments made true** (defect 228): which files `ProgressiveDecoder` and `DecodeFloat` differ
  on; that `Reconstruct` refuses a damaged HT code-block whatever the default tolerance; what
  `FloatImage.BitDepth` is where an NLT is on some components. No behavior changed.
- **A tolerant decode ends a tile at a tile-part header it cannot read** (defect 220), and uses
  the tile-parts in front of it. A stray marker, a segment of no length or a missing SOD there
  made the tile's next tile-part "out of order", and the file was refused. The lost part and those
  behind it are in `Config.Report`. `BuildPacketIndex` and `ExtractPackets` refuse such a file,
  tolerant or not, as they did.
- **An EOC marker in a tile-part header no longer ends a tolerant decode** (defect 221). Every
  tile behind it was reported as not in the codestream. One where a tile-part may begin still
  ends the codestream.
- **`Metadata.NumResolutions` counts only the resolutions that have a sample** (defect 222). An
  image placed by an offset can have none at its lowest ones (T.800 Equation B-14): the count
  promised a `ReduceResolution` that the decode then refused. The refusal names the most the
  file allows, and a `ProgressiveDecoder` with no packet returns that image at zero, where it
  returned an error.
- **A reduction that leaves a component no sample is refused** (defect 226), as OpenJPEG refuses
  it. A subsampled component came back at the middle of its range, with no error, where the
  image's offset left it nothing at that resolution. `Config.MatchOpenJPEG` returned such an
  image in gray; it refuses it too.
- **`CodePoints.Converted` is false for a file no decode returns an image of** (defect 223): one
  refused for its code-block style, a COC, its Rsiz or its channels. It was true.
- **A comment segment with no bytes counts as a comment** (defect 224). `Metadata.Comment`
  returned a binary comment that came behind an empty one.
- **Comments made true** (defect 225): `Metadata.Format` is `FormatJP2` for any file of boxes
  and never `FormatJPX`; a palette file's `NumComponents` and `BitsPerComponent` are its
  index's; `FloatImage.BitDepth` is 32 for float samples of any stored width; `ProfileCinemaSLTE`
  is the long-term storage profile. No behavior changed.
- **Packet headers packed into the other header are refused, not stepped over** (defect 217). A
  PPT segment in the main header or a PPM segment in a tile-part header, where Table A.2 does
  not have them, was passed over, and a file whose packet headers were in it decoded to other
  samples with no error. Every reader that reads packets refuses it as unsupported now, as it
  refuses the same segment in its own header. OpenJPEG refuses it for its place.
- **The packet index refuses a tile whose first POC comes after packets of it** (defect 218).
  T.800 A.6.6 has it in the tile's first tile-part header. The decodes read such a file by the
  POC, as OpenJPEG does. `BuildPacketIndex` and `ExtractPackets` returned packets in the main
  header's order with no error, and a progressive decode fed from them returned other samples.
  They refuse it by name now, whatever the tolerance.
- **A SOC, EOC or EPH marker in a tile-part header is named** (defect 219), as it is in the main
  header. The error gave a segment length that was none. A PRF or CPF segment too short to read
  is named too.
- **The boxes of a file are held to their places and their tables** (defects 207 to 215), as
  T.800 Annex I and T.801 M.11 have them and as OpenJPEG refuses them. Each of these was read
  with no error, and three gave a palette file back as gray indices:
  - a JPX file with no image header box anywhere (207), which is now `ErrTruncated`, since
    the box may be behind the codestream and a file cut in front of it is the same bytes;
  - a JPX file whose JP2 header box is behind a codestream box that does not end with its
    codestream (208);
  - a box of length 0 inside a JP2 header, codestream header or compositing layer header
    box (209), refused whatever the tolerance, zero bytes left at the box's end among them;
  - a file type box that is missing, not the second box, repeated or of a broken length
    (210), a second signature box (211), and an image header box with no components, more
    than 16384, a side of 0 or more than 14 bytes (212).

  A tolerant decode reads each but 209 and lists it, once, wherever the file's boxes end
  (213). A file that ends anywhere in front of its codestream is `ErrTruncated` and says
  behind or inside which box (214); a cut inside a box or at the end of one was an untyped
  error. A file of this family without its signature box is malformed, and no longer
  called HEIF (215).
- **A palette whose index is not as deep as the file's other components is read** (defect
  216). Every decode that returns an `image.Image`, and `image.DecodeConfig`, refused such a
  file as "components of different precisions", though its channels, the palette's columns,
  are of one depth; OpenJPEG reads it. What has to agree is the depth of the channels: a
  column's where a channel comes through the palette, and the component's where it does not.
  A signed index is refused by name, and a component that no channel uses is not asked.
- **A JP2 file whose codestream box holds more than 2^30 bytes is read** (defect 203). Every
  full decode said "box too large" of a 1.19 GB file that `opj_decompress` reads, and read the
  same codestream raw. A length the file does not hold is a file cut short, as it was. Any
  other box at the top level of a file that states more than 2^30 bytes is refused by its
  type with `ErrUnsupportedFeature`.
- **What stops the reading behind a JPX file's codestream is named** (defect 204). A header
  box there whose length could not be read, or behind a box whose length could not, was lost
  with no error: a palette file came back as its indices. Now a length shorter than its
  header is malformed, and a box that is read and cut short is `ErrTruncated`; a tolerant
  decode returns the picture and lists it, with every sample the codestream's own. Stray
  bytes behind the last box, and a file that ends inside a box nobody reads, decode as before.
- **A JP2 header box with no image header box is malformed** (defect 205), as OpenJPEG has it.
  Such a file was read with no error. A tolerant decode reads on and lists it. A header box
  whose image header box is not first, or that has no colr box, is read, as OpenJPEG reads
  it, and so is a JPX file that has the image header box in its codestream header box.
- **`image.DecodeConfig` and `DecodeMetadata` follow `SetDefaultTolerance`** (defect 206).
  Under a tolerant default they refused files that `image.Decode` read. They have no report,
  as it has none, and describe the picture it returns.
- **A type 3 NLT segment whose depth or sign is not its component's is malformed** (defect 199).
  ISO/IEC 15444-2 K.2.3 has the two equal. The decodes refused such a file as an unsupported
  feature, and `DecodeMetadata`, `BuildPacketIndex` and `ExtractPackets` read it. Every reader
  refuses it as malformed now, as OpenJPH 0.33.0 refuses it. A component goes by a segment of its
  own before the one for all components (A.3.10), and by the last where a header has two, as
  OpenJPH does: a float file with a segment for each component beside one for all of another
  depth was refused, and decodes to OpenJPH's samples.
- **An HT code-block whose first cleanup segment has fewer than 2 bytes is refused** (defect 198).
  A packet header that gave such a block one coding pass and no bytes was read as a block of
  zeros by every reader, with no error: a file of one block came back flat gray. OpenJPEG 2.5.4
  and OpenJPH 0.33.0 refuse the file, and it is refused by name now. So is a segment of 1 byte,
  which a decode refused as cut short and the packet index took. `Tolerant` goes on without the
  packet and lists it. One pass with no bytes in a layer before the last may be a placeholder
  pass (ISO/IEC 15444-15 B.1), which this library does not read: that is refused as not
  supported, in those words. A Part 1 block of passes and no bytes is read as zeros, as before.
- **`Options.Quality` is held through OpenJPEG** (defect 197). `Quality` is the largest difference
  allowed between a decoded sample, before it is rounded, and the source, and the encoder left
  1/8192 of the range, 8 counts at 16 bits, for a decoder whose arithmetic is not this library's.
  OpenJPEG 2.5.4 needs
  more: it scales the highpass samples of the inverse 9/7 by 1.625732422 where 2/K is 1.625786
  (defect 196), which moves a sample of an image built for it by up to 15 counts at 16 bits and
  five decomposition levels. Of ten images built to reach the limit, six came back through
  `opj_decompress` with a sample past it (133 for a limit of 128 at 16 bits), and two 8-bit images
  at Quality 100, which has to be exact, with one sample a count off. The encoder now works out
  what OpenJPEG's constant does to each sample of the image it is encoding, and its steps keep
  both the standard's decode and OpenJPEG's inside the limit; it does so only for the blocks
  where that could change the steps. All ten images are inside the limit through this library,
  OpenJPEG and OpenJPH, untiled and in tiles of 16 and 17 samples. Ordinary files do not change:
  240 encodes of six images of the conformance data, at 8 and 16 bits and Quality 100 to 50, are
  byte for byte what they were. What OpenJPEG's 32-bit arithmetic adds is measured and not
  proven, and no decoder other than these three has been measured; the comment on
  `Options.Quality` says what is held for which.
- **A palette file is read at a reduced size and with fewer layers** (defect 195). Asked for less
  than the file holds (`ReduceResolution` of 1 or more, or `QualityLayers` under the file's
  number), a decode of a valid file can give an index past the palette's last entry: the low band
  of the wavelet overshoots. That was refused ("component 0 holds the palette index 4, and the
  palette box (pclr) has 4 entries"): 15 of 18 such decodes of three reversible files with 2, 4
  and 200 entries. Such an index takes the last entry now, which is what OpenJPEG 2.5.4 does, and
  all 18 are OpenJPEG's picture. In a whole decode an index past the last entry is the file's
  own, and is still an error by default; `Config.Tolerant` takes the last entry and lists the
  component in the `Report`, and `Config.MatchOpenJPEG` takes it. A palette whose indices were
  coded with the 9/7 wavelet is such a file wherever an index rounds past the end. Two decoders
  can be one count apart in a 9/7 sample, so there an index can also come out one apart and be
  another color: of two files built so, one is OpenJPEG's picture under both options and the
  other differs from it in 1 of its 1,073 pixels. A decode area follows the rule of the decode it
  is part of.
- **What a 9/7 file of 15 or 16 bits is held to, and why** (defect 196). The inventory held one
  16-bit file to within two counts of OpenJPEG's decode and gave OpenJPEG's 32-bit floats as the
  cause. The cause is a constant: OpenJPEG 2.5.4 scales the highpass samples of the inverse 9/7 by
  1.625732422 where 2/K is 1.625786, 33 parts in a million low, and how many counts that is
  depends on the image. On a hundred 16-bit files this library and OpenJPEG differ by up to 5, and
  on an image built for the constant's worst case by up to 15; on both, this library is within one
  count of OpenJPH's decode and of the source, and OpenJPEG's decode of its own file is as far from
  the source as from this library. Files of 15 and 16 bits are now held to within one count of
  OpenJPH's decode (HT), which this decoder fails with OpenJPEG's constant planted in it, and of
  their source (Part 1, every pass kept, no color transform). Within one count of OpenJPEG is
  claimed to 12 bits and five decomposition levels, where the image built for the worst case is
  within one count; at 13 bits it is two.
  Nothing in the decoder changed.
- **Decoding or indexing a small file no longer takes minutes** (defect 163). What a decode sets
  up for a tile, and the packets it and the packet index look for there, follow what the tile
  holds. A file of 30 KB took `DecodeFloat` 25 s.
- **Decoding or indexing a file with many tiles and many POC entries takes time that follows its
  packets** (defect 171). A file of 1.04 MB took the index 27 s and a decode 14 s. The fixes of
  157 and 163 took most of that, and each now takes a quarter of a second.
- **A codestream whose packets have SOP or EPH markers that its coding style does not declare is
  refused as malformed** (defect 165). It decoded to a wrong image with no error.
- **A wrong tile-part length (Psot), or bytes between tile-parts, is refused by every decode and
  packet function alike** (defect 170). Some decoded to wrong samples with no error, and the
  packet index refused what a decode read. `Tolerant` reads on and lists it.
- **A packet index no longer loses packets where a tile-part count (TNsot) is too small, and
  nothing after an EOC marker is read** (defect 183).
- **A tile-part of a tile the image does not have is refused** (defect 184). It was passed over
  with no error. `Tolerant` still passes over it, and lists it.
- **`BuildPacketIndex` and `ExtractPackets` read a codestream whose POC covers resolutions with
  no packets** (defect 172). They refused it as revisiting packets, though none is revisited; a
  decode read it.
- **`BuildPacketIndex`, `ExtractPackets` and a `ProgressiveDecoder` made from a codestream refuse
  the POC a decode refuses** (defect 160): one that leaves out packets of a tile that holds more
  data. They took it without an error, or with SOP segments called the file damaged.
- **A subsampled component in an image whose offset is no multiple of the subsampling no longer
  comes back mid-gray along the top rows and left columns** (defect 180). Those places have the
  component's nearest sample; OpenJPEG leaves them at 0. `PacketsForRegion` returns the packets
  an area at that edge is made from.
- **`Decode` refuses a file of one, three or four channels that are not as many as the colors of
  the colorspace it is labeled with** (defect 181), and a bi-level one of more than one bit, as
  malformed. It returned some of them with the wrong colors. One gray component labeled sRGB is
  returned as gray. A file of two channels, or of five and more, is refused with
  `ErrUnsupportedFeature` whatever its label. Releases through v1.5.12 wrote the bi-level label
  over 8-bit samples when asked to, so `Decode` refuses those files; `DecodeFloat` and
  `Config.MatchOpenJPEG` return their samples.
- **A damaged HT code-block that decoded to wrong samples with no error is refused in most
  cases** (defect 182), by the rules ISO/IEC 15444-15 sets for its cleanup segment, or left at
  zero and listed under `Tolerant`.
- **A header with several components at fault is refused with the same error each time**
  (defect 200). COC and QCC segments were checked in the order of a Go map, so the error named
  any one of them, and could be `ErrUnsupportedFeature` in one run and not in the next. v1.5.12
  names a different component from run to run too. Of several COC segments at fault, or QCC
  segments of components the image does not have, the lowest component is the one named.
- **A file whose PLT marker segments and packet headers give a packet two lengths is refused**
  (defect 185), with an error that names both and wraps `ErrTruncated`. It decoded to a wrong
  image with no error. `Tolerant` reads on by the headers and lists it, and
  `ProgressiveDecoder.Reconstruct` refuses a packet that has more bytes than its header says.
- **A PLT marker segment that ISO/IEC 15444-1 A.7.3 does not allow is refused by every decode**
  (defect 192): one that ends inside a packet length, one with no Zplt, a second one of the same
  Zplt in a tile-part header and, as unsupported, one with a packet length past 2^31-1.
  `BuildPacketIndex` and `ExtractPackets` refused these and the decodes read past them with no
  error. `Tolerant` reads the packets by their headers and lists the segment in the `Report`.
  OpenJPEG 2.5.4 refuses the first two and reads the other two. A segment that lists no length (an
  Lplt of 3), which OpenJPEG writes for a tile-part with no packet, is read as before.
- **The three unassigned bits of an exponent byte are ignored** (defect 194; ISO/IEC 15444-1 A.1.3
  and Table A.29), in a QCD or QCC without quantization, in the main header or a tile-part header.
  They were read as the top of a mantissa, and over the 9-7 wavelet they scaled every coefficient
  of their subband: 17,536 of the 17,751 samples of such a file came back off OpenJPEG's image, by
  up to 60 of 255, with no error. Over the 5-3 wavelet nothing changes. Of the references only
  OpenJPEG reads that style over the 9-7 wavelet; OpenJPH refuses it, and this library reads it.
- **A subband that its QCD gives no bit-plane is read as having none** (defect 186). A 1-bit image
  that OpenJPEG writes with no guard bits has one, and 101 of 4,760 samples of such a file were
  not the ones OpenJPEG returns.
- **A code-block whose length is written in more than 32 bits is decoded right** (defect 173).
  It was read from the wrong bit and gave wrong samples with no error.
- **A packet header that gives a code-block more bytes than any codeword segment can have is
  refused** (defect 174). The length lost its high bits and was used.
- **A code-block with more than 74 zero bit-planes is refused** (defect 175). The rest of the
  packet header was read from the wrong place, and the image was wrong with no error.
- **A codestream with a tile size over 2^31 - 1 decodes** (defect 177). It was refused as
  invalid. An image that ends past 2^31 - 1 is refused with `ErrUnsupportedFeature`.
- **`ProgressiveDecoder.Reconstruct` takes time that follows the packets it was fed** (defect
  178), not the square of the number of tiles: 4,096 tiles in 221 KB took 2.5 s.
- **`Metadata.NumResolutions` follows a COC** (defect 179). It gave the main COD's count where a
  component's COC says otherwise.
- **A header field with a value Annex A does not allow is refused by name** (defect 160), by every
  reader and under `Tolerant`: a POC entry outside Table A.32 or a QCD short of steps, which gave
  a blank or wrong image with no error. Refused too, where they were read past: SOC, SOD, EOC or
  EPH in a main header, a code that is no marker where one belongs, and a COD whose precinct bit is
  clear over a list of sizes.
- **A damaged HT code-block is refused, or left out and listed under `Tolerant`** (defect 161):
  one whose Scup is outside 2 to min(Lcup, 4079), or whose segment is too short or badly stuffed.
  It came back as zeros or as wrong samples with no error. The error wraps `ErrTruncated`.
- **The error for a channel definition box says whether the file or this package is at fault**
  (defect 162). A box the format allows and no `image.Image` holds wraps `ErrUnsupportedFeature`;
  one that breaks the format does not. A box that gives one record twice is read.
- **An NLT segment in a tile-part header is refused by name** (defect 164). It was passed over,
  and a half file came back with every sample wrong and no error.
- **A codestream whose CAP says every code-block is HT and whose coding style says none is, is
  refused by name** (defect 166). HT data under such headers gave a wrong image with no error.
- **A JP2 or JPH file with two JP2 header boxes, or with none in front of its codestream, is
  refused as malformed** (defect 167) by every decode and by `DecodeMetadata`. The last box was
  used, or none, and the colors could be wrong. A JPX file may have the box behind its codestream,
  where it is now read.
- **`Decode` refuses scRGB in color and in gray (colorspaces 25 and 26) by name** (defect 168). It
  returned the stored samples as if they were sRGB or gray. The planar decodes return them, and
  now read a JPX file whose reader requirements box names scRGB.
- **A component transform over components of different subsampling is refused by name** (defect
  169). It gave a wrong image with no error.
- **A palette entry with a bit set above its column's depth is refused as malformed** (defect
  176). At every depth that is not a multiple of 8 it came out white or black with no error.
- **`Decode` converts the YCbCr of a JPH or JPX file whose color is given by H.273 code points**
  (defect 151): METH 5 with matrix 1, 4, 5, 6, 7 or 9, where the image has three color components
  of 8 bits or more. It returned the samples as RGB: 5,721 of 5,760 wrong for BT.2020. Any other
  METH 5 file comes back as stored, and `Metadata.CodePoints` says which. `Metadata.ICCProfile`
  has the profile of a METH 3 box. `Config.MatchOpenJPEG` ignores both boxes, as OpenJPEG does.
- **A JPH file with several channels of one color, or with a channel of application-defined
  color, is refused as unsupported** (defect 156). The error blamed the file. It wraps
  `ErrUnsupportedFeature` and names `DecodeFloat`, which returns the components.
- **A codestream whose COD gives 0 quality layers is refused** (defect 152). It was read as one
  layer, and the rest of the image's data was passed over with no error: 5,690 of 5,760 samples
  wrong for a three-layer file. `Tolerant` refuses it too.
- **A lossy HT file with a code-block that needs more than 31 magnitude bit-planes is refused**
  with `ErrUnsupportedFeature` (defect 153). It decoded to wrong samples with no error. A
  `Tolerant` decode leaves the block out and lists it. No encoder here writes such a file.
- **`EncodeFloat` and `EncodeHalf` declare in Rsiz the NLT segment they write** (defect 154), as
  ISO/IEC 15444-2 A.3.10 requires. One byte of the file differs from what earlier versions wrote,
  and `DecodeMetadata` reports `Profile` 0xC200 for these files, 0x8200 for a half file without
  HighThroughput. Every reader tried returns the same samples from old and new files, and
  `Options.Profile` takes the value a file reports.
- **`Config.DecodeArea` reads an area of an image of more than 2^28 samples** (defect 155) where
  the image is in tiles, and builds only the tiles the area reaches, so an area of any tiled image
  costs less. The limit is on those tiles, each counted whole: an area of an image in one tile
  larger than that is still refused, and the error says why.
- **`BuildPacketIndex` and `ExtractPackets` list the packets of a tile the codestream does not
  have** (defect 150), with no bytes, as they list those of a missing tile-part. They left the
  tile out and nothing said so.
- **`ExtractPackets` and `PacketIndex.AllAddresses` no longer take a long time over a small
  codestream whose header repeats thousands of progression order changes** (defect 157): 30 s
  for 29 KB, over tiles that hold no data. Present in `v1.6.0-beta.5`; in no release.
- **`BuildPacketIndex` no longer holds over a gibibyte for a 99 KB codestream** whose tiles have
  samples of few of the components its header declares (defect 158): 1,261 MiB at the peak, now
  5.4. Present in `v1.6.0-beta.5`; in no release.
- **`ProgressiveDecoder.FeedPacket` no longer takes most of a minute for a file of 1,647 bytes**
  whose header declares many tiles, components and progression order changes (defect 159). It
  was on `main` for a day and in no release or beta.
- **The color transform is signalled only over components on one grid** (defect 136). The encoder
  compared the sizes of the planes, which agree by accident on an image one sample wide.
- **`Encode` stores an image of any type at the depth and with the channels it has** (defect 127).
  A type other than `*image.Gray16`, `*image.RGBA64` and `*image.NRGBA64` was cut to 8 bits,
  `Lossless` or not, and a gray one became three components. Where no layout holds every pixel
  exactly, `Lossless` is refused by name.
- **`Encode` keeps the alpha of a palette that has translucent entries and no transparent one**
  (defect 128), as `image/png` returns. It was dropped.
- **`Encode` returns an error for an image it cannot read** (defect 139): an `*image.Uniform`, a
  nil image, an empty palette, a pixel index past its palette, and an image built by hand whose
  `Pix` does not hold every pixel of its `Rect`. It panicked, the last after allocating by the
  `Rect`: 1 GiB for an `*image.RGBA64` of 8192 by 8192.
- **`EncodeFloat`, `EncodeHalf` and `EncodeInt16` return an error for a size whose width times
  height overflows** (defect 149), before anything is allocated. They asked for up to 32 GiB and
  panicked.
- **The packet index and the progressive decoder read files whose small tiles have resolutions
  with no samples** (defect 122), which they refused, and `IndexCost` counts the bytes read when
  there is no PLT (defect 125).
- **An NLT marker segment on an unsigned component no longer changes its samples** (defect 113).
  At 32 bits `Decode` returned black from 2^31 up and twice the value below. `DecodeFloat` refuses
  a signed NLT component of a width other than 16 or 32 with `ErrUnsupportedFeature`.
- **A 32-bit float file from another encoder that allows 31 bit-planes or fewer decodes exactly**
  (defect 114). Very bright samples came back wrong with no error. Releases of this library
  wrote 31 bit-planes only where there is no wavelet, and those files decoded exactly.
- **`DecodeMetadata` and `image.DecodeConfig` need only the start of a JP2 file** (defect 123), and
  no longer read the rest.
- **`DecodeArea` with `ReduceResolution` decodes only the code-blocks the area reaches** (defect
  126), and every kind of image reports the resynchronizations of its decode.
- **`DecodeConfig` panicked on a small area with a resolution reduction** (defect 116), in
  v1.6.0-beta.3 and v1.6.0-beta.4 only: a divide by zero, for an area that falls between the
  samples of the reduced resolution. Such an area is refused by name.
- **A half-float file decoded at reduced resolution or from fewer layers could return an unrelated
  sample** (defect 109): -65504, -65504, 65504 reduced once gave 0.749.
- **A partial decode stops at a cut packet** (defect 63, for decodes). A tolerant decode keeps what the
  packet delivered whole, as OpenJPH's resilient mode does; `Decode` read the rest as more packets.
- **A packet costs what it includes** (defect 59). One byte could make
  `BuildPacketIndex` allocate 6 GiB, and a kilobyte of packets that include
  nothing keep it 26 s; both now cost what their bytes hold.
- **PCRL and CPRL are read in the time of their packets.** The walk of the
  two orders that put position outside resolution stepped a lattice fine
  enough for the precincts of every resolution of every component at once,
  and tested each of them at every point of it. A file is free to make the
  precincts of one resolution narrow and tall and of another wide and
  flat, and then almost no point of that lattice is a precinct: an 87-byte
  file kept `ExtractPackets` and `AllAddresses` 4.3 s, one of 90 bytes with
  two subsampled components was not listed in two minutes, and 131 KB of
  empty packets kept `BuildPacketIndex` 8.7 s (71 s with two subsampled
  components) and a decode at a reduction of five 11.7 s, where the same
  files in RPCL took 20 ms. Every release from v1.5.1, the first to walk
  positions, has it; a full decode is bounded by its sample limit and lost
  up to 4 s of 14. The walk now goes from one precinct's start to the
  next, and visits what it visited, in the same order. Held by
  `TestThePositionWalkVisitsWhatTheStandardsLoopsVisit`, which writes the
  loops of B.12.1.3 to B.12.1.5 out over every position of 607 tiles, by
  two tests that hold the three positional orders to the time LRCP takes
  for as many packets, by two headers in the sweep, four mutations and a
  gate row (defect 67).
- **A packet with no SOP segment in front of it is read where it is.** "Each
  packet in any given tile-part may or may not be appended with an SOP
  marker segment" (A.8.1). The tile decoder took a packet without one, once
  its tile had shown one, for a place lost in a damaged stream, and scanned
  on to the next segment. OpenJPEG's own file with a segment in front of
  every other packet came back with 1,914 of its 1,920 samples wrong, 13
  resynchronizations counted and no error; `opj_decompress` returns the
  source from it. The decoder now goes by the number a segment carries,
  which counts every packet of the tile with a segment or without: a packet
  with none is read where the walk stands, and the place is lost only when
  a segment has the number of another packet than the one expected, or a
  packet is read past the next segment. Recovery from a damaged packet
  header is as it was (`TestSOPResynchronisesAfterCorruption`, one
  resynchronization), and packets that are gone are now seen to be: with
  two packets taken out of a tile the rest are read as themselves, where
  they were read as the two (`TestSOPInFrontOfSomePacketsIsRead`, the
  same for an HT file in `TestSOPInFrontOfSomePacketsOfAnHTFileIsRead`,
  `TestSOPNumberShowsLostPackets`, mutations
  `sop-absence-taken-for-a-lost-place` and `sop-number-not-read`, a gate
  row, four inventory records; defect 73). `DecodeCost.Resyncs` counts
  places lost and found, which for a file with a segment in front of every
  packet is what it counted before.
- **The PLT writer's split into segments is held to OpenJPEG.** At 65,536
  packets in one tile-part, four more than a segment holds when every
  length takes one byte, this library and OpenJPEG write the same two
  segments for the same image, Zplt 0 with 65,532 lengths and Zplt 1 with
  four, and the packet index reads both files at the packets' own places
  (a gate row, inventory record `marker.plt.segments`; defect 24). Nothing
  in the writer changed: this is the reference check that the error past
  256 segments could not have, since no encode reaches that count.
- **TLM segments are joined in the order of their Ztlm.** The parser joined
  the TLM segments of a main header as they came, where the list of
  tile-part lengths is "concatenated, in order of increasing Ztlm" (A.7.1).
  Nothing in this library reads the list yet, so no result changes; two TLM
  segments with one index are now an error. OpenJPEG is no reference for
  the order: its decode of one tile, which seeks by the list, fails on its
  own file with the TLM cut in two and the second half written first
  (`TestParser_TLMSegmentsAreJoinedByZtlm`, mutation
  `tlm-segments-joined-as-they-come`). PLM is still joined as it comes and
  is read wrongly besides (defect 37, nothing reads it); PPM and PPT are
  refused.
- **PLT segments are joined in the order of their Zplt.** The PLT segments
  of a tile-part header are one list of lengths, "concatenated, in the
  order of increasing Zplt" (A.7.3), which need not be the order they are
  written in. `BuildPacketIndex` and `ExtractPackets` joined them as they
  came, so a header with segment 1 written before segment 0 gave every
  packet the length of another, with no error: on a file of four packets,
  one was where the file has it, and `ProgressiveDecoder`, fed what the
  index handed out, returned 4,076 of 4,096 samples other than the full
  decode's. They are joined by Zplt now, and two segments with one index in
  a header are an error. Neither OpenJPEG nor OpenJPH writes segments out
  of order or uses the lengths on reading, so this is held to the clause,
  on OpenJPEG's own file with each list cut in two and written both ways
  round (`TestPLTSegmentsAreJoinedByZplt`, mutation
  `plt-segments-joined-as-they-come`, a gate row, inventory record
  `marker.plt.zplt`; defect 72). A decode does not use the lengths and was
  not affected.
- **The packet index refuses tile-parts out of order.** A tile's tile-parts
  "shall appear in order (see TPsot) in the codestream" (A.4.2). The decoder
  has refused a file where they do not since 2026-12-19, as OpenJPEG and
  OpenJPH do; `BuildPacketIndex` and `ExtractPackets` did not look at TPsot,
  and indexed such a file with no error, each tile-part's packets numbered
  on from those before it. They refuse it now with the decoder's error. That
  also ends the one slow input found for the index on this base: 131,068
  bytes that repeat an empty tile-part of one tile 5,069 times took 2.9 s,
  each tile-part stepping over the packets already found, and are refused
  at the 257th. A file in order has at most 255 tile-parts to a tile, and
  the worst found at that size takes 0.7 s. Held by
  `TestPacketIndexRefusesTilePartsOutOfOrder`, mutation
  `index-takes-tile-parts-as-they-come`, a gate row and two inventory
  records (defect 23). What a header can make the index allocate is
  unchanged and is under Known limitations.
- **A tile-part with more packets than its PLT can list is an error.** A
  tile-part header holds 256 PLT segments, numbered by the one byte of Zplt
  (A.7.3), which is 16,776,192 packets where every packet is under 128
  bytes and fewer where they are longer. Past that the writer stopped and
  returned the segments it had, so the file listed fewer packets than the
  tile-part held and nothing said so. `Encode` returns an error for it now,
  as OpenJPEG's encoder does. No image this encoder can build in memory
  reaches the count, so this is held where the segments are written:
  3,355,136 five-byte lengths fill 256 segments and read back whole, and one
  more is refused (`TestGeneratePLTRefusesWhatItCannotWrite`, mutation
  `plt-stops-at-the-256th-segment-without-a-word`; defect 24). The same
  fault in the TLM writer was fixed on 2026-12-19.
- **PLT lengths count the SOP segment.** A PLT lists the lengths of a
  tile-part's packets so that a reader can find one without reading those
  before it, by adding the lengths up. With `EnableSOP` each packet has a
  six-byte SOP segment in front of it, which "marks the beginning of a
  packet" (A.8.1), and the lengths this library wrote left it out: they
  fell short of the tile-part's data by six bytes a packet, and added up
  they put every packet after the first in the wrong place. OpenJPEG, the
  one reference that writes PLT, counts the segment; neither reference's
  decoder uses the lengths, so their decodes of such a file were right and
  nothing showed. This library's own packet index does use them: on a file
  v1.5.12 wrote with both options it had 4 of 17 packets in place, and
  `ProgressiveDecoder`, fed the packets it handed out, returned 1,912 of
  1,920 samples other than the full decode's, or, for an HT file, an error
  about something else. The writer counts the segment now, and the index
  reads the old form as well as the new (see Changed). Held by
  `TestPLTLengthsLeadFromSOPToSOP` on OpenJPEG's file and eight layouts of
  this library's, `TestPacketIndexOfSOPAndPLTFilesIsThePackets`,
  `TestPLTOfReleases159To1512IsRead` on two files of v1.5.12,
  `TestPLTOnTheData`, `TestPLTFormIsToldAtEveryCut` on every prefix of
  files of both forms, four mutations, a gate row and inventory record
  `marker.plt.sop` (defect 25).
- **Decode, then Encode at the file's depth, returns the file's samples.**
  `Decode` returns an 8-bit image, or a 16-bit one, whatever depth a file
  has, each sample scaled up as OpenJPEG scales it. `Options.Precision`
  scaled it back down by a truncating division, and a sample scaled up and
  truncated falls short of the number that divides back: the file written
  had most of its samples one count low at 3 bits, 5 to 7 and 9 to 15,
  every depth where 2^p - 1 does not divide 255 or 65535. Through OpenJPEG
  at both ends, on images using the whole range of each depth: 698 to 958 of
  960 samples on one component, 2,175 to 2,874 of 2,880 on three. OpenJPEG
  scales down by a shift, and so does the encoder now; the round trip
  returns every sample at every depth from 1 to 16 bits. Held by
  `TestPrecisionScalesBackWhatDecodeScaledUp` over every value of every
  depth, `TestDecodeThenEncodeReturnsOpenJPEGsSamples` on two files
  OpenJPEG wrote at 5 and 12 bits, mutation
  `precision-scaled-down-by-a-truncating-division`, and four gate rows that
  make the trip at each depth with `opj_compress` writing and
  `opj_decompress` reading, on one component and three, with OpenJPEG's own
  scaling up and down as the control (defect 22). What this changes for a
  caller is under Changed.
- **A reduced decode of an image that does not start at the origin is the
  right size.** `ReduceResolution` sized its planes by reducing the image's
  width and height. A rectangle of the reference grid goes down a
  resolution level corner by corner, each to its ceiling (B.5, Equation
  B-14), and the number of samples between two ceilings is not the ceiling of
  the length unless the image starts on a multiple of the reduction. An
  image at (7, 5) of 45 by 35 came back 23 by 18 one level down where
  `opj_decompress -r 1` returns 22 by 17, and 12 by 9 two levels down where
  it returns 11 by 8, from every entry point that takes a reduction and from
  `ProgressiveDecoder`. The samples were where they belong; the last column
  and row were never written. Both corners reduce now. Held to OpenJPEG's
  own reduced decodes of a file it wrote
  (`TestReducedDecodeOfAnOffsetImageMatchesOpenJPEG`, mutation
  `reduced-plane-sized-from-its-length`), by three gate rows, and by the
  inventory, which now also reads subsampled components out of a reduced
  decode and holds them to the oracle, with an offset (defect 19). A
  reduction together with a `DecodeArea` is not reached by this: there the
  output is sized from the area, by the same mistake, which is defect 71,
  below. The corners are reduced with `codestream.CeilShift`, which does
  not add before it shifts: the far corner of an image may be 2^31 - 1, and
  a ceiling that adds first wraps a 32-bit `int` there. Held on linux/386
  by `TestReducedGeometryAtTheTopOfTheGrid`, whose expected sizes are
  worked in 64 bits, and by mutation `reduced-corner-adds-before-it-shifts`,
  which that target kills and a 64-bit one cannot.
- **A decode area at a reduced resolution is the right rectangle in an
  image that does not start at the origin.** `Config.DecodeArea` is counted
  from the image's corner, and with `ReduceResolution` its corners were
  reduced as given. Each goes down a level on the reference grid, where the
  image's corner is at its offset (Equation B-14), so the output was right
  only where the offset is a multiple of the reduction. An image at (97, 61)
  asked for (130, 130) to (180, 180) two levels down came back 12 by 12 where
  `opj_decompress -d -r 2` returns 13 by 13; other areas came back the right
  size, a column or a row out of place; and the whole image asked for as the
  area was a column and a row larger than it is with no area. No error in
  any of them. The corners are reduced on the grid now. Held to
  `opj_decompress -d -r` by
  `TestDecodeAreaAtAReducedResolutionIsCutOnTheReferenceGrid`, mutation
  `decode-area-reduced-from-the-image-corner`, four gate rows with an image
  offset and a tile offset, and three inventory records, one of them with
  4:2:0 components (defect 71).
- **A reduced decode no longer fails where a tile reduces to nothing.** A
  tile-component's corners are ceilings (Equations B-12 and B-14), and two
  of them can be the same number: a row of tiles one line high holds nothing
  one level down, and a tile one sample wide at an odd position holds
  nothing of a component subsampled by two. That is a legal layout. The
  tile decoder refused it ("tile 2 component 0 has empty bounds 16x0"), so a
  reduced decode failed on files OpenJPEG reads, at any reduction that
  emptied a tile at the edge. Such a tile-component is initialized with no
  planes now, its packets are read like any other's, and nothing of it is
  copied out. Held to `opj_decompress -r` on a file OpenJPEG wrote
  (`TestReducedDecodeWhereATileReducesToNothing`, and
  `TestInitTile_ComponentWithNoSamples` for the two ways to get there, worked
  by hand), mutation `tile-component-with-no-samples-refused`, three gate
  rows with an image offset, a tile offset and a one-line row of tiles, and
  four inventory records, one of them a float file of OpenJPH's, whose
  coefficients are carried in 64 bits (defect 31). It was not only reduced
  decodes. A conformance codestream, b2_mono.j2c, has one component
  subsampled 5 by 3 and a first row of tiles that component does not
  sample, and every entry point refused it at full resolution ("tile 0
  component 0 has empty bounds 75x0"). It decodes now, to the 54,237
  samples OpenJPEG decodes it to.
- **`ProgressiveDecoder` no longer waits for packets that do not exist.**
  It reconstructs at the lowest resolution every tile has the first packet
  of. A resolution of a tile-component with no samples has no precinct and
  so no packet (B.6), and the decoder counted that packet as one that had
  not arrived: an image with a tile too narrow to reach its coarsest
  resolution never left the lowest one, whatever was fed. With every packet
  of an OpenJPH 40 by 30 file in 19 by 13 tiles fed, `Reconstruct` failed
  ("tile 2 component 0 has empty bounds 0x2"), and returned 5 by 4 once the
  refusal above was gone. Such a resolution is passed over now.
  Held by `TestProgressiveDecoderReconstructsNarrowTilesInFull` on a file
  OpenJPH wrote, by
  `TestProgressiveDecoderReconstructsWhereATileReducesToNothing`, which
  holds back one resolution of one tile of an OpenJPEG file and wants what
  `opj_decompress -r 1` returns, by the lossy fixture that used to be left
  out of the progressive decoder for this, mutation
  `progressive-resolution-without-precincts-awaited`, a gate row and two
  inventory records (defect 44).
- **An NLT segment's type and depth are read.** A float codestream carries an
  NLT marker segment (ISO/IEC 15444-2 A.3.10) that names a non-linearity in
  Tnlt and the depth and sign it is defined over in BDnlt. The decoder stored
  both and read neither: a component with an NLT segment got type 3, the
  sign-magnitude transform floats need, whatever the segment said. On a float
  file OpenJPH wrote, with Tnlt changed from 3 to 0 ("no non-linearity"),
  every one of 384 samples differed from OpenJPH's decode of the same file.
  With Tnlt 1, 2 or a reserved value, or a BDnlt that is not the component's
  Ssiz, OpenJPH refuses the file and this library returned the unedited
  file's samples. `Decode`, `DecodeFloat`, `DecodeHalf` and
  `ProgressiveDecoder` all did so with a nil error. Each now returns an error
  wrapping `ErrUnsupportedFeature` that names the type, and so does
  `DecodeInt16`, which had refused such a file as "float data"; a depth that
  is not the component's is malformed in every reader (defect 199). For a
  type, `DecodeMetadata` still reads the header, and `BuildPacketIndex` and
  `ExtractPackets` still locate the packets, which the segment does not move.
  Type 0 is refused and not decoded: reading it means leaving a component
  alone, and that is not built. A gamma or lookup-table segment carries
  parameters after Tnlt; the parser stopped at Tnlt and took them for the next
  marker, so such a file failed with "failed to skip marker 0x0000". It is
  read to the end of the segment now, and refused for what it is. Type 3
  takes no parameters, and a type 3 segment of another length is a parse
  error, as it is for OpenJPH. What this library writes is unchanged: one
  segment for each component, type 3, with BDnlt equal to Ssiz, which OpenJPH
  decodes exactly from `EncodeFloat` and from `EncodeHalf` with
  `HighThroughput` (`TestNLTTypesOtherThanThreeAreRefused`, mutations
  `nlt-type-not-checked` and `nlt-parameters-taken-for-the-next-marker`).
- **An HT code-block left no bit-plane is refused, and a Part 1 one is held
  to OpenJPEG.** A packet header gives a code-block the number of its
  missing most significant bit-planes, and the block has its subband's M_b
  less that. A block left none, with data to decode, was skipped by both
  block coders with no error. For Part 1 that returns the right image: the
  missing bit-planes "are all taken to be zero" (B.10.5), which is all of
  them, and `opj_decompress` decodes such a file to the same samples and
  reports nothing. That is now held, at the count that is exactly M_b and
  past it, from every entry point (`TestPart1CodeBlockLeftNoBitPlaneIsZeros`
  on an OpenJPEG file with one exponent lowered, mutation
  `part1-block-past-its-last-bit-plane-given-one`, inventory record
  `mq.no-bit-plane`). For an HT block it does not. Its cleanup pass always
  carries a bit-plane, which with none left lies one below the lowest and
  weighs half a step (ISO/IEC 15444-15 B.3 and 7.6, with Equation E-1 of
  Part 1), and neither standard has a rule for it. `opj_decompress` stops
  ("Malformed HT codeblock"), `ojph_expand` decodes every coefficient at
  half its magnitude, and this library returned a third image, 1,901 of
  1,920 samples other than OpenJPH's on a file of its own with each
  exponent lowered by one. Such a block is refused by name now, as is one
  with more missing than the subband has, which both references refuse
  (`TestHTCodeBlockLeftNoBitPlaneIsRefused`, mutation
  `ht-block-with-no-bit-plane-not-refused`, inventory records
  `ht.placement.below` and `ht.placement.below.more`; defect 70).
- **An HT code-block that stops above its lowest bit-plane is decoded in its
  place.** An HT encoder that meets a rate by ending a block's cleanup pass
  above bit-plane zero writes such blocks, so this is how a rate-controlled
  HT file from another encoder is read. The packet header says how many
  bit-planes the pass leaves uncoded below it. The HT block decoder was once
  handed that number and did not read it: every block came back as if coded
  to its last bit, and on a file of OpenJPH's with each QCD exponent raised
  by one `Decode`, `DecodeFloat`, `DecodeHalf` and `ProgressiveDecoder`
  returned the unedited file's samples with a nil error. Then such a block
  was refused by name. It is decoded now: what the cleanup pass holds is
  worth 2^(M_b - N_b) times itself (ISO/IEC 15444-15 7.6 and B.3, ISO/IEC
  15444-1 Equation E-1), and the coefficient is reconstructed at the middle
  of what was left out (Equations E-6 and E-8). On files of OpenJPH's with
  the exponents raised by one, two and three, the reversible decode is
  `ojph_expand`'s and `opj_decompress`'s sample for sample at every entry
  point, and the irreversible one is as near each as on the unedited file
  (`TestHTCleanupPassAboveTheLowestBitPlaneIsPlaced`, mutations
  `ht-cleanup-pass-not-placed` and
  `ht-placed-coefficient-given-a-second-half-step`, two gate rows, inventory
  records `ht.placement`, `ht.placement.three` and `ht.placement.openjpeg`;
  defect 62). The two references check the reading of the text and are one
  check: their HT block decoders carry one notice. An earlier entry here
  said they disagree about the edited file and that a third implementation
  was needed. They do not: that came from comparing their PGM files from
  one offset, where `opj_decompress` writes a comment line in the header and
  `ojph_expand` does not. Still refused by name: a block left no bit-plane
  (defect 70) and refinement passes. One consequence for a codestream cut
  inside a packet (defect 63, open): 14 of 168 cuts of the HT fixtures were
  refused as a cleanup pass above the lowest bit-plane, which they are not,
  and return samples again.
- **The concurrency audit compares what it used to leave out.** Its tests
  skipped cases with an explicit precinct partition and cases with 16-bit
  samples, for two defects that have since been fixed (32 and 1), and their
  comments named three tests that do not exist. Both kinds are compared now
  and pass. The one kind still left out is a file written with SOP and PLT
  together (defect 25), and `TestAuditSharedProgressiveHeader`, which had
  been sharing a header over exactly such a file and agreeing with itself
  about garbage, uses one the progressive decoder reads correctly.
- **The Part 1 block encoder's output buffer grows.** The encoder gave the MQ
  coder two bytes a coefficient, 16384 at least, and never more, so a
  code-block that coded to more wrote past the end of the buffer and the
  encode panicked with an index out of range. Nothing in the standard holds a
  block under that: 4096 coefficients of noise pass 16384 bytes at 30
  bit-planes, and a block built against the coder passes it at 24. Both were
  reached by handing the block coder such a block directly
  (`TestEncodeBlockPastTheEstimate`, `TestEncodeAdversarialBlock`), which is
  the only way it has been reached: the irreversible path can hand the coder
  28 bit-planes, and whether an image exists that makes `Encode` produce such
  a block was not settled. The library recovers from no panic, so one in the
  encoder is the caller's. The buffer now starts with room for the old
  estimate and one bit-plane beyond it, and before each bit-plane the encoder
  checks for the most a bit-plane can write, a bound `mqPlaneRoom` proves, and
  grows the buffer if it is not there. A seeded search and a fuzz target
  (`FuzzT1EncodeDecode`) encode and decode blocks of every legal shape in 1 to
  31 bit-planes, and the mutation `t1-mq-buffer-never-grows` puts the fixed
  buffer back. Every codestream in a corpus of 4351 encodes is byte-identical
  to the one written before.
- **On 386 and arm, a codestream's geometry overflowed a 32-bit `int`**
  (defect 54). A precinct of a component at resolution r is
  XRsiz*2^(PPx+NL-r) reference grid samples wide (ISO/IEC 15444-1
  B.12.1.3), up to 255*2^47, and the position walk formed that in an `int`:
  an RPCL, PCRL or CPRL codestream with 18 resolutions and no precinct
  partition stopped the reader with an integer divide by zero, where one with
  17 decodes exactly, and the writer stopped the same way at 33. The same
  arithmetic was in eight more places that round or scale a coordinate, and
  for a codestream of 33 resolutions or an image that ends near 2^31-1 they
  gave wrong samples with no error, a refusal of a valid file, a region query
  that left out packets, or an index out of range. Three more were lengths
  of the file's choosing added to an offset: a tile-part length near 2^31
  made the decoder pass over the tile-part and return an image of nothing,
  and a packet or PLT length near 2^31 stopped the program at a slice. All
  twelve are now computed without the overflow, in 64 bits or by rounding
  without adding first. No 64-bit build was affected, and none of it could
  be seen on one: every test this library had passed on linux/386 too.
  `design/PLAN-test-rigor.md` lists each place and what it did.
- **`Config.DecodeArea` returned other samples for subsampled components and
  for an image with an offset, with no error** (defect 55). The rectangle is
  on the reference grid, counted from the image's corner. To leave out the
  code-blocks that cannot reach it, the decoder compared it with each block's
  place on its own component's grid, in the codestream's coordinates. Those
  are the same numbers only for a component that is not subsampled in an
  image at the origin. Of the bottom right 28x28 of a 128x128 file OpenJPEG
  wrote with 4:2:0 chroma, 772 and 784 of the 784 chroma samples came back
  different from the same file decoded whole; of the top left 40x40 of a
  file written with `opj_compress -d 97,61`, 1,592 of 1,600. A component
  that is not subsampled, in an image at the origin, was right, and that is
  what every region test decoded.
- **`BuildPacketIndex` could be made to allocate without limit, or to stop
  the program, by a small file** (defect 56). The index had a record for
  every packet a file's headers describe, whether the file holds it or not,
  and set up every precinct. It held the packets to the file's length, since
  a packet is at least a byte (B.10.3), but counted one precinct to a
  resolution and each tile by itself. A 3,901-byte file declaring 16384x16384
  under 16x16 precincts was given an index of 2,064,384 packets and 4.7 GiB
  to build it in, and declaring 2^31-1 square it panicked in `make`; a
  19,717-byte file of 1,400 empty tile-parts under 2,000 declared layers was
  given 9,800,000 packets and 5.5 GiB. The index now sets up a precinct when
  a packet names it, and keeps the packets a codestream does not reach as a
  count taken from the header: `Len` counts them, `AllAddresses` and
  `ExtractPackets` list them, and `GetPacket` returns no bytes for one, as
  before. Those three files are indexed for 41 KiB, 41 KiB and 1.6 MiB, and
  `Len` is the header's number: 2,064,384, 2^54 + 3*2^52 + 3*2^50 + 2^49
  and 9,800,000. No file or
  prefix that was indexed before is indexed differently: the whole index of
  every prefix of 115 codestreams is unchanged. `Decode` of these particular
  files was refused already by its sample limit. The precinct count dates
  from v1.5.1.
- **A header with nothing behind it could make any decode allocate
  gigabytes** (defect 57). A decode set up every precinct a tile's header
  describes before it read a packet, about 1.9 KB each, and a header may
  declare a precinct for every 2x2 samples. The sample limit bounds the
  samples and not this. A 210-byte file declaring 4096x4096, a sixteenth of
  the sample limit, cost `Decode`, `DecodeFloat`, `DecodeInt16` and
  `ProgressiveDecoder` 10.5 GiB each, 72 times what the same header costs
  with one precinct to a resolution, and four times that for each doubling;
  OpenJPEG does as much with the same files. A precinct is now built when a
  packet that is not empty is read for it, in every decode, in the packet
  index and in the progressive decoder, so a header with no packets sets up
  none and costs its samples: a 102-byte header declaring 1280x1280 under
  the smallest precincts, 547,200 of them, cost each entry point 850 MiB and
  costs `Decode` 14 and `DecodeFloat` 31, which is its planes. An empty
  packet is one zero bit and changes nothing a
  later packet is read against (B.10.3), so a precinct built at its first
  other packet is as it would have been built from the header; every
  codestream in the test data, whole and cut, is read both ways and gives
  the same samples, errors and index. In every release from v1.5.1.
- **A tile-part that runs to the end of the codestream was given the EOC
  marker as data** (defect 66). A tile-part with a Psot of 0 holds all the
  data until the EOC marker (A.4.2), and one whose Psot runs past the end
  holds what there is. Both were handed the marker's two bytes with the
  rest, and 0xFFD9 read as a packet is a packet that is not empty. A whole
  codestream is not affected: its walk has ended before it reaches them. A
  header with nothing after SOD had the first precinct of its lowest
  resolution named and built, 24 MiB of code-blocks in the packet index of
  the largest image. A file given a Psot of 0, with its EOC and without,
  reads as it did.
- **A walk under progression order changes looked at every precinct a
  progression names before it asked whether there were too many** (defect
  201). The
  number of precincts is the header's: 2^31-1 square under the smallest
  precincts has 2^60 at its highest resolution, and with a POC marker
  segment the index of that header did not return. It is refused at once.
  v1.5.12 does not get to it: it sets every precinct up first, and fails
  there (defects 56 and 57).
- **`ProgressiveDecoder.Reconstruct` took the square of the time a
  resolution's precincts should** (defect 58). It built the table of every
  precinct of a resolution again for each precinct it decoded. The samples
  were right. A valid 128x128 image under the smallest precincts, 5,632
  packets, took 20.9 seconds to reconstruct, and OpenJPEG's 2,136-byte file
  of a 64x64 image 2,079 MiB; they take 0.01 seconds and 3 MiB.
- **A decode went on walking packets after the data ended** (defect 60). The
  tile decoder visited every layer of every precinct the header describes,
  whether or not any data was left, and the layers are 16 bits of the
  file's choosing. A 103-byte file declaring 65,535 layers over a 128x128
  image under the smallest precincts, with one empty packet of data, took
  `Decode` 5.8 seconds. The walk ends where the data does. No decoded
  sample changes: a packet past the end of the data was already read as
  absent. It showed only when the data stopped exactly on a packet
  boundary. A header whose first packet runs past the data ends the walk as
  an overrun, which is why defect 57 was first measured as not depending on
  the layers.
- **`Decode` turned away a component count it cannot return only after
  decoding the image** (defect 64). An `image.Image` here is one, three or
  four channels, and any other count was refused by the last statement of
  the decode, with the planes allocated, every tile decoded and the
  transforms run. A 141-byte header declaring 16 components of 512x512 cost
  `Decode` 33 MiB before "unsupported number of components: 16", and a
  12,381-byte header for 4,096 components of 256x256 cost 2.2 GiB. The count
  is refused from the header now, with the same words, after the sample
  limit and before anything is allocated. A file that is refused for its
  component count and is also damaged now gets this refusal and not the
  damage's. `DecodeFloat`, `DecodeInt16` and `DecodeHalf` return any
  number of components and are as they were.
- **RPCL, PCRL and CPRL over subsampled components were written in an order
  no other decoder reads** (defect 50). The three orders walk positions on
  the reference grid, where a component's precincts are spaced by its
  subsampling (ISO/IEC 15444-1 B.12.1.3 to B.12.1.5). The packet writer
  walked them as if no component were subsampled, so with 4:2:0 or 4:2:2
  components and more than one precinct at a resolution the packets came out
  in another sequence, and OpenJPEG decoded the file to another image with no
  error: 3,623 of 4,608 samples of a 64x48 PCRL file, 3,426 for RPCL, and
  6,078 of 24,576 for CPRL at 128x128. CPRL was first thought exact, because
  on the smaller image the wrong walk happens to give the right sequence.
  LRCP and RLCP, and any order with one precinct per resolution, were not
  affected. The writer, the tile decoder and the packet index now take the
  walk's geometry from one constructor, where each filled it in for itself.
  That is a fix to the writer only. The two readers had it right: on the
  code before this change the tile decoder returns the source from OpenJPEG's
  RPCL, PCRL and CPRL files over 4:2:0 components, and the packet index lists
  the standard's sequence for them with every packet at the length OpenJPEG
  recorded in PLT. Nothing held them to that except, for RPCL, one test file
  and one gate row; `TestPositionOrdersDecodeOverSubsampledComponents` and
  `TestPacketIndexFollowsTheSubsampledGrid` do now.
  `TestPositionOrdersAreWrittenOnTheSubsampledGrid` checks the order from the
  bytes this library writes, against the standard's loops.
- **A precinct at the corner of a tile could be walked twice when components
  are subsampled, reading and writing** (defect 52). The same three orders
  ask whether a precinct starts at a tile's own corner, and the standard's
  test for that is on the resolution's first column and the precinct size. The
  walk tested against the precincts' spacing on the reference grid, which has
  the component's subsampling in it. The two agree unless a subsampled
  component begins on a multiple of the precinct size that is not also a
  multiple of XRsiz times it, with the tile's corner short of that boundary;
  then a precinct was taken to start at the corner and again at the boundary.
  With 4:2:0 chroma, 30x30 tiles under 8x8 precincts and 62x62 or 63x63
  tiles under 16x16 ones have such a corner. This library decoded 9,972 of the 16,384 luma samples of an RPCL
  file OpenJPEG wrote in 30x30 tiles wrong, with no error; OpenJPEG refused
  most of what this library wrote in such tiles; and the packet index listed
  186 packets where the file has 176. Tiles that begin on the precinct grid,
  and components that are not subsampled, were not affected. The clause dates
  from the first position walk, for PCRL and CPRL, and has been in every
  release since v1.5.1; RPCL came onto the same walk with the fix for defect
  40. No test or gate row walked a subsampled component in a tile away from
  the origin. `design/PLAN-test-rigor.md` gives the condition a tiling has to
  meet to reach it.
- **`Options.ColorSpace = ColorSpaceSYCC` wrote enumerated colorspace 1**
  (defect 46). sYCC is 18 (I.5.3.3); 1 is YCbCr(1) of ISO/IEC 15444-2, a
  different colorspace and not one a JP2 file names. This library reads both
  as `ColorSpaceSYCC`, so its own round trip passed, while OpenJPEG took the
  file for one of unknown colorspace and returned Y, Cb and Cr as stored
  where it converts an sYCC file to RGB. It writes 18 now, and OpenJPEG
  converts the file exactly as it converts its own. A file that holds 1 is
  still read as `ColorSpaceSYCC`. The other constants are unchanged: sRGB and
  grayscale write 16 and 17, e-sYCC and CMYK write 24 and 12, which OpenJPEG
  also converts, and the remaining twelve write numbers that are not among
  Part 1's three and that OpenJPEG reads as an unknown colorspace (CIELab
  aside, which it converts where it was built with lcms2).
- **Concurrent HTJ2K decodes could return wrong samples.** The HT block decoder
  is pooled, and `HTDecoder.Decode` returns a view of the decoder's own buffer.
  `decodeStandardTileData` put the decoder back in the pool before it read the
  coefficients, so a second goroutine could take the same decoder and overwrite
  them. `Decode` called from several goroutines at once could then return a
  different image from the one encoded. The decoder now goes back to the pool
  after its coefficients are placed. `TileDecoder.DecodeCodeBlock` had the same
  ordering and now copies the coefficients, as its wide branch already did; it
  has no caller in the decode path today. A sequential decode cannot see this
  bug, so neither the round trips nor the external-decoder gate caught it.
  `TestDecodeHTConcurrentStable` decodes on eight goroutines under `-race`, and
  the mutation `ht-decoder-pooled-before-read` records that it is the test that
  catches this.
- **Every 16-bit sample above 32768 decoded one count low.** `Decode` rescales
  each sample to `image.Gray16` / `image.RGBA64` as `v*65535/maxVal`, and did it
  in int32, where the product passes `MaxInt32` for any `v` above 32768; the
  wrapped quotient is `v-1`. Part 1 and HT alike, any 16-bit lossless image
  with content in the upper half of the range. The codestreams were right —
  OpenJPH and OpenJPEG decode them exactly — and only the `image.Image`
  conversion was wrong. The product is now formed in 64 bits.

  The existing 16-bit round-trip tests check dimensions only, so they survive
  the defect; mutation `gray16-scale-int32`
  records that. `TestDecode16BitUpperHalf` and `TestCreateImage16BitScaling`
  kill it.
- **A tile split across tile-parts decoded from its first tile-part alone.**
  The decoder indexed only the first SOT it found for each tile, so a
  codestream written with OpenJPH's `-tileparts R` decoded to the right
  dimensions holding the lowest resolution. Every tile-part of a tile is now
  read, in TPsot order; a later one is accepted only when its TPsot is the next
  index and it does not lie inside data already attributed to a tile-part.
- **A marker segment that read as an SOT was taken for a tile-part.** The
  decoder searched for tile-parts byte by byte, through the main header and
  through tile-part headers, and a marker segment may hold any bytes: a COM
  segment whose text is an SOT segment followed by SOD is a legal file, and it
  decoded with 7,393 of 7,680 samples wrong and no error. The search now starts
  where the main header ends and resumes after each tile-part, never inside
  its header.
- **A tile-part's claimed length was trusted without limit.** Tile-parts are
  now recorded so that they cannot overlap, which bounds a tile's data by the
  size of the codestream. Without that, 256 tile-part headers each claiming
  the rest of the file made a 4 MB input allocate 1 GB, and checking each new
  tile-part against all the earlier ones made the search quadratic: 6 s for
  2 MB of empty tile-parts. Neither reached a release.
- **A tile whose tile-parts are out of TPsot order is refused** (defect 202), and so is one with
  a tile-part given twice, as OpenJPEG refuses both. v1.5.12 read the first tile-part it met
  of each tile (defect 3). Once every tile-part was read, one out of order was skipped, and
  the image came back at the right size with whole resolutions missing and a nil error.
- **`BuildPacketIndex` restarted the packet walk at every tile-part**, so the
  second tile-part of a tile was indexed as that tile's first packets again.
  The walk, and the tag-tree state packet headers are coded against, now
  carries across a tile's tile-parts. A tile whose last tile-part is missing,
  or whose TNsot is zero, still has every packet the header implies recorded.
- **TLM listed the wrong tile for every tile past the 256th.** The marker wrote
  each tile index in one byte whatever the tile count, so in an image of 289
  tiles the last 33 entries named tiles 0 to 32. The pixels were unaffected,
  because a decoder that ignores TLM does not need it; OpenJPEG reads it,
  reported "tile 256 has no registered tile-part in TLM marker segments" and
  fell back to walking the codestream. A reader that trusts TLM to seek to a
  tile would have been sent to the wrong one. The index is now two bytes
  (Stlm 0x60) when any tile needs it, and one byte otherwise, so codestreams
  of up to 256 tiles are unchanged.
- **TLM was left out, silently, above 13,106 tile-parts.** That is what one
  segment holds. The list now continues into further segments, numbered by
  Ztlm. A list too long for the 256 segments a main header can hold would be
  an error, and `Encode` cannot make one: 65,535 tiles of 33 resolutions, a
  tile-part each, need 199 segments.
- **The JP2 `ihdr` box declared signed codestreams unsigned.** BPC was written
  as precision minus one with the sign bit always clear, contradicting SIZ for
  every signed codestream — which until now meant the `EncodeFloat` and
  `EncodeHalf` JP2 output. Bit 7 is set when every component is signed
  (I.5.3.1).
- **`DecodeInt16` saturated at the range of int16, whatever the codestream
  declared.** An irreversible 12-bit signed file written by OpenJPEG decoded to
  samples from -2370 to 2566; OpenJPEG decodes the same file to -2048 to 2047.
  Each component is now saturated at the ends of its own declared range.
- **`EncodeFloat` wrote `Lossless = true` into the caller's `Options`.** An
  `Encode` that shared those options afterwards was silently lossless: the same
  call wrote 5893 bytes before an `EncodeFloat` and 3145 after. With the two
  running at once it was a data race, and an integer encode could write its COD
  marker under one setting and transform under the other. `EncodeFloat` now
  works on a copy, as `EncodeHalf` and `EncodeInt16` do.
- **`ProgressiveDecoder.Reconstruct` gave a different image from run to run**
  for a codestream with more than one quality layer: it walked its packets in
  map order, and with several layers the packets of a code-block overwrite one
  another. 24 reconstructions of the same packets gave 21 images. The packets
  are now taken in a fixed order. That made the result repeatable and no more;
  the entry on `ProgressiveDecoder` and quality layers below is what made it
  right.
- **A pooled block coder given a short block kept the rest of the previous
  one.** `SetData` copied the samples it was handed and left the remainder of
  the buffer as the last user had it. No caller passes a short block today.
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

  The block decoder now takes the pass count and stops there, and a
  coefficient whose low bit-planes were not decoded is reconstructed at the
  midpoint of the interval they leave open, not at its lower edge (E.1.1.2
  with r = 1/2, which is what OpenJPEG does). `Config.QualityLayers = k`
  counts the passes of the first k layers and no others. A reversible file now
  decodes to exactly what OpenJPEG decodes, truncated or not, whole and at
  every layer count (`opj_decompress -l k`); an irreversible one to within one
  count on the ten files of 8 bits and of 12, and to three on the one of 16,
  where OpenJPEG's own highpass constant is counts (defect 196). A lossless
  file was never affected: the only passes it lacks are
  ones that code nothing.

  Two cases stayed outside one count for reasons that were not truncation,
  with every pass kept as well: an irreversible file with the color transform
  (435 of 4608 samples, by up to 3) and irreversible tiles away from the image
  origin. Both are fixed, by the entries on lossy color and on tiled lossy
  codestreams below, and the test's `truncKnownShortfalls`, which held the two
  fixtures and fails when a listed one comes within its bound, is empty.

  The layer tests decoded this library's own files and asked only that the
  error shrink from one layer count to the next, which noise in the low
  bit-planes still does. `TestTruncatedPassesMatchOpenJPEG` and
  `TestTruncatedPassesThroughDecodeConfig` hold fourteen OpenJPEG-written
  files under `testdata/truncated` to OpenJPEG's decode of each, whole and at
  every layer count; `TestT1DecodePassesStopsAtEveryPass` decodes every prefix
  of an OpenJPEG-written code-block and checks each coefficient against what
  Annex D says those passes can have coded; `TestPassScheduleAnnexD` writes
  the pass schedule out. Six mutations record it: `t1-decode-every-pass`,
  `t1-truncated-lower-edge`, `t2-dropped-layers-count-passes`,
  `t2-quality-limit-one-layer-short`, `tcd-half-step-added-twice` and
  `t2-truncation-not-marked`. Five of them pass every test that existed
  before; the lower edge is noticed by one, which needs the overshoot the
  midpoint produces.
- **`ProgressiveDecoder` read the packet of every quality layer as if it were
  the first, and decoded every pass of every block it named.** Fed all
  eighteen packets of an 8-bit three-layer file from OpenJPEG it reconstructed
  6137 of 6144 samples more than one count from OpenJPEG's decode, by up to
  215. A precinct's packets are now decoded together in layer order, as far as
  they have arrived without a gap, and each block as far as their passes go.
  Feeding the packets of the first k layers reconstructs what
  `opj_decompress -l k` does, exactly for a reversible file, and for an
  irreversible one within one count at 8 and 12 bits and three on the 16-bit
  file
  (`TestTruncatedPassesThroughProgressiveDecoder`; mutations
  `progressive-decode-every-pass` and `progressive-every-packet-first-layer`,
  which pass every test that existed before).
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
  6128 of 6144 samples wrong, no error.
- **A COC carrying precinct sizes read two bytes of the next marker segment as
  two more** (Table A.22). Conformance file p1_07 was refused for it. Four
  parser tests had been written to the wrong arithmetic and are corrected.
- **A POC whose ranges end past the image is valid** (A.6.6: REpoc to 33, CEpoc
  to 255). `Validate` refused three conformance files as invalid headers.
- **RPCL walks image positions** (B.12.1.3), not the precinct index. With
  components on different grids the two differ: `opj_compress -p RPCL` with a
  precinct partition on 4:2:0 planes decoded with 2637, 3392 and 3420 of the
  4096 samples of its three planes wrong, and no error.
- **Step sizes are relative to their own component's bit depth** (Equation
  E-3), not the widest component's. An irreversible codestream whose
  components differ in depth decoded the narrower ones scaled by a power of
  two: every sample of the 8-bit components wrong, by up to 1927, on an
  OpenJPEG file with one component declared 12 bits.
- **`ProgressiveDecoder` places code-blocks clipped to a narrow precinct**
  (B.7). Fed every packet of a codestream whose precincts are narrower than
  its code-blocks, it reconstructed 6121 of 6144 samples wrong.
- **A marker is named by its number in parser errors.** `Marker` has a
  `String` method, so `%X` printed the hex of its name: SOC came out as
  `0x534F43` and every unnamed marker as `0x554E4B4E4F574E`.
- **ISO/IEC 15444-4 class 1 conformance: 8 of 23 decode within the limits, up
  from 5** (p0_07, p0_11 and p1_04 are new), and the other 15 are refused by
  name. None decodes to wrong samples. `TestISOConformanceClass1` now holds
  every listed file to an `ErrUnsupportedFeature` error and its entry to
  quoting it, and clips a lossy component to its declared range before
  comparing, as the reference images and OpenJPEG are clipped: p1_04's planes
  span -874 to 4495 for twelve unsigned bits, and clipped, 5,157 of its
  1,048,576 samples differ from OpenJPEG's decode, each by one count.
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
  encode of the same image. `TestLossyTiledIndicesAreQuantizedWithQCDSteps`
  recomputes every quantization index from the marker and Equation B-15, and
  `TestLossyTiledRoundTripWithinQCDBound` holds 136 configurations to the
  bound the marker implies.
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
  (`codestream.ForEachSubbandAt`, held to hand-worked cases of Equation B-15
  in `TestForEachSubbandAtMatchesEquationB15`), which is also what the encoder
  quantizes with. Image and tile offsets go through the same walk: on 48
  tiled files `opj_compress -I` wrote with `-d`, `-T` or both, every sample is
  within one count of OpenJPEG's decode. The rate-limited tiled fixture the
  truncated-pass tests held on their list of known shortfalls for this
  (`g8_i_t48x32_r8`) is within one count and off the list.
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
  `ProgressiveDecoder.Reconstruct`. On the eight files of
  `TestLossyOracleFixturesDecode`, of 8 and 16 bits, the difference from
  their writers' decodes is then at most one count, on under 1% of samples,
  with no bias, and the truncated-pass tests' other known shortfall
  (`rgb8_i_r12`) is off their list as well.
- **A reconstructed sample that was an exact half was rounded upward** (defect
  189). With a step size of one and no wavelet levels, which is what
  `opj_compress -I -n 1` writes, every nonzero sample reconstructs at an exact
  half, and `floor(v + 0.5)` sent each to the integer above, the odd one as
  often as the even: 599 of 1200 samples differed from OpenJPEG's decode, mean
  +0.50, and a signed file of one sample came back -1 for OpenJPEG's -2. An
  exact half is now rounded to even, which is what OpenJPEG's `lrintf` does,
  and no sample of that file differs from OpenJPEG's decode. OpenJPH 0.33.0
  rounds a half away from zero in the code an arm64 build runs (`ojph_round`)
  and to even in its SSE2 and AVX2 code. So on such a file an arm64 build of
  it differs from OpenJPEG, and from this library, by one count wherever the
  quantizer index is even and not zero and the sample is not clipped: 557 of
  the 1,200 samples of `testdata/lossy/ojph_gray8_40x30_n1.j2c`. An x86-64
  build of it, run under Rosetta, returns this library's decode of that file
  in every sample. The standard leaves
  the reconstruction point to the decoder (E.1.1.2) and gives no rule for the
  half. With one or more wavelet levels an exact half all but never occurs.
- **A lossless encode of samples at both ends of their range could write a
  file that decodes to different samples.** A reversible QCD marker promises
  how many magnitude bit-planes each subband occupies, Mb = G + exponent - 1
  (ISO/IEC 15444-1 Equation E-2), and a code-block with more than that cannot
  be described in a packet header. The exponents written were precision + i/3
  over the subband's index in the marker, where the standard has the precision
  plus the band's gain (Table E.1: 0 for LL, 1 for HL and LH, 2 for HH): one
  short for the three detail bands of the coarsest level. Two guard bits were
  always declared, and nothing measured whether that covered the coefficients.
  A 16x16 `image.Gray16` of 0 and 65535 at three resolutions decoded with 181
  of 256 samples wrong and no error, from this library and from OpenJPEG
  alike; with `HighThroughput` the same image produced a file OpenJPEG and
  OpenJPH both refuse. It is not a 16-bit fault: the same pattern at 8 bits
  fails the same way, and so does signed data through `EncodeInt16`. On a
  matrix of 1,080 full-range images (8- and 16-bit gray, RGB, 16-bit RGBA,
  signed 16-bit in one and three components; untiled and tiled; 1 to 6
  resolutions; Part 1 and HT) 66 Part 1 files decoded wrong through OpenJPEG
  and 66 HT files were refused by both references. Ordinary images were not
  affected: every failure had samples at both ends of the range, in an
  arrangement that makes a subband outgrow its nominal range, and uniform
  noise over the whole range never failed.

  The exponents are now the standard's, which are also the ones OpenJPEG
  writes, from one function used by the marker and by the packet headers. The
  guard bits are measured: every tile of a reversible image is transformed
  before the header is written, the largest coefficient of each subband is
  taken over all of them, and G is raised from two until every subband fits,
  to at most seven; an image that would need more is refused with an error.
  With this all 1,080 files decode exactly through OpenJPEG, and all 540 HT
  files through OpenJPH (the 90 signed three-component ones on their
  non-negative samples, which is all its tool can write). 102 of the 1,080,
  all coded with the reversible color transform, carry three guard bits, which
  that transform's extra bit requires; no image in the matrix needs more. The
  binary32 path already measured each subband over every tile and refused
  what QCD cannot signal, and is unchanged.

### Gate
- **One subsampled grid is held with an image offset.** Three files in which every component is
  subsampled alike and the image begins off the origin (11x9 at (3, 1) over 2x2, 11x9 at (1, 0)
  over 2x1, 13x9 at (6, 5) over 4x4) go through
  `TestMatchOpenJPEGReturnsOneSubsampledGridAsStored` with OpenJPEG's picture of each. With the
  offset left out of where a sample is placed, 20 of its cases fail, all in these files.
- **What `Config.MatchOpenJPEG`'s comment says it does not match is held.**
  A reader given the comment and not the code found five things it did not say, and it says them
  now. Signed channels, channels of unequal depths and two color channels beside an opacity are
  refused with the option as without it (`TestMatchOpenJPEGRefusesTheChannelsDecodeRefuses`), and
  the `opj_decompress` installed has to write one picture of the first and of the last, and the
  components of the second apart. A file with a tile of luma and no color difference sample, of
  which `opj_decompress` says "failed to decode image!", comes back as the same samples coded
  with no wavelet do (`TestMatchOpenJPEGReturnsItsConversionOfAFileOpenJPEGDoesNotDecode`).
  `TestMatchOpenJPEGReturnsOneSubsampledGridAsStored` holds every pixel to the sample of
  OpenJPEG's picture over it, where it held the first pixel of each. Of e-sYCC at 22 to 30 bits,
  which OpenJPEG converts in single precision, the tool installed is held to what the six
  roundings of the expression can move a sample
  (`TestABuildOfOpenJPEGConvertsDeepESYCCWithinItsRounding`): 768 counts at 30 bits. Four builds
  for arm64 are up to 192 counts from the source as written there, and one compiled with no
  fused operations 0; the 16-bit image returned is within one count of each. The rounding first
  reaches more than half a count at 21 bits (`TestTheRoundingOfOpenJPEGsConversionsReachesThisFar`),
  and the comment says so, where it said 22. One mutant more is killed, which returns two colors
  beside an opacity under the option.
- **Every fixed defect is held by a mutant.** `scripts/defects.py --check` refuses a record marked
  fixed unless a mutation entry puts the defect back and one of the tests the record names then
  fails. Six records had no such entry: 005, 007, 034, 074, 171 and 172. Each has one now, and 171
  names the test that counts the work, in place of one that timed it and passed with the fix undone.
- **`Config.MatchOpenJPEG` is held to OpenJPEG's source as written, each build to its rounding.**
  The option's two conversions are compared sample for sample with `color.c` worked in exact
  arithmetic, at eight depths from 1 to 30 bits, so a processor that passes returns what every
  other does. The `opj_decompress` installed has to return that value too, except where a sample's
  exact value is within the rounding error of the cut, where one count either way passes. Of the
  96 samples of each of six pictures 6 or 7 are that close: the pinned clang build cuts 4 to 6 of
  them the other way and a release build by GCC, which has `-ffast-math`, 3 to 6.
  `scripts/build-oracles.sh` now prints which compiler built each tool.
- **Exact halves are held against the tools installed.**
  `TestExactHalvesAreRoundedByEachDecodersRule` compared this library with two pictures kept in
  the tree. It now also runs `opj_decompress` on both files where every nonzero sample is an
  exact half, holds this library to every sample of what that writes, and holds the tool to one
  count of the picture kept; and it runs `ojph_expand`, which has to round every half by one of
  the two rules, and logs which. A release build of OpenJPEG 2.5.4 by GCC, which its build files
  compile with `-ffast-math`, returns the picture kept in every sample of both files. An arm64
  build of OpenJPH 0.33.0 rounds away from zero and an x86-64 build, run under Rosetta, to even.
  The inventory's legend now says which builds its measured notes were recorded with.
- **A reference picture kept in the tree is one build's.** Two tests ran the reference tool that
  is installed and wanted from it the samples of the picture kept. CI's Linux builds do not write
  them. For one pair of an ink and a black of a CMYK file, `opj_decompress` as CI builds it on
  Linux writes a blue of 170 where the picture, from a clang build on macOS, has 171; OpenJPEG's
  build files compile it with `-ffast-math` where the compiler is GCC and the build a release,
  and not under clang. A release build of it by GCC, made on macOS, differs from the picture in
  270 of its 196,608 samples, each by one. OpenJPH's amd64 build decodes a 16-bit 9/7 file to
  other samples than its arm64 builds do: an x86-64 build run under Rosetta differs from the
  decode kept in 22 of 5,760 samples, each by one. The tool installed is now held to one count
  of the picture kept, and this decoder to one count of the tool installed. Where this file
  counts the samples that differ from a reference decoder's, the count was made against a clang
  build for macOS on arm64, Homebrew's or the one `scripts/build-oracles.sh` makes, unless it
  names another; another build can round a sample the other way.
- **Fixtures are checked out byte for byte on every platform.** One rule in `.gitattributes` keeps
  every file under a `testdata` directory as it is stored; three lists of extensions, one in each
  of three directories, did that before, for the kinds of file each had been given. Git for
  Windows converts line endings in a file it takes for text, and a raster or a codestream with no
  zero byte in it is one: OpenJPEG's picture of a palette file, 105 samples of which one is 10,
  reached the tests on Windows as 106, in a kind of file none of the lists named. CI caught it
  before it reached `main`.
- **Sentences that gave a closeness as a number are held by a test, or say what they were
  measured on.** A read of every such sentence in the README, this changelog, the inventory, the
  doc comments and the fixed defect records found some that said more than a test held. CMYK
  read as RGB is now compared with OpenJPEG's picture for all 65,536 pairs of an ink and black
  (the largest difference is 1), and an 8-bit sYCC image read through `At` with the conversion
  for all 2^24 colors (1). A file whose samples reconstruct at exact halves has to equal
  OpenJPEG's decode in every sample, where 2% of them could differ and pass, and each
  reference's rule for a half is predicted from the source. The share of samples a lossy decode
  may differ on is 1%, from 2%. Quality 100 has to be exact through OpenJPH as well as OpenJPEG,
  on tiled files and their untiled twins. The inventory's notes on lossy rows give the depth and
  the number of files they were measured on.
- **A mutation that the time limit ends says so**, `KILLED (time limit, 300
  s)`, since no assertion decided it. One entry had waited out the limit in
  every run, 305 s of a shard; its test counts the walks of the tile-part scan
  now and takes under ten.
- **Sweeps read a part of their cases under the race detector, and all of them without it.**
  A decode runs on one goroutine, and an encode shares its work among goroutines in the same way
  for every image. The race row had come back to 15 of its 20 minutes in CI with the tests of the
  `Quality` limit; sixteen tests read less under the detector now, and take 49 s there on
  one machine where they took 219.
- **`scripts/release-check.sh` takes a beta, a candidate or a release.** A
  candidate also needs its changelog section and the register stamped; a
  release, only to be its newest candidate's commit. HEAD, not a branch name.
- **The public API is held to the last release tag** by a pinned gorelease
  (`scripts/apicompat.sh`); an addition passes, and a removal planted in a copy fails.
- **No script decides on `grep -q` at the end of a pipe**, which fails the
  pipeline under `pipefail` when it stops early; the matcher is shown a planted one.
- **Results are the same on every platform CI runs:** nine encodes and
  decodes, lossless and 9/7, Part 1 and HT, against stored hashes.
- **CI tests the Go that `go.mod` declares, 1.21, and the newest,** in place
  of 1.23 and 1.24.
- **`scripts/defects.py --stamped vX.Y.Z`**: the register is as
  `--release vX.Y.Z --at HEAD` leaves it, which a candidate needs.
- **Nothing is run on a developer's machine without a fuse.**
  `CONTRIBUTING.md` has the rule, what each fuse watches and cannot see, the
  measurements, and how fuzzing has to be run.
- **The gate, the coverage script, the mutation harness and the inventory
  start themselves under `scripts/fused`,** at the ceilings
  `scripts/fused --ceilings` prints; CI's two steps log what they reached.
- **`scripts/fused --memory M --time T -- command`** runs a command under a
  ceiling on what its process group holds, compressed pages and swap counted,
  and on its time; it exits 125 or 124 and says which was passed.
- **`J2K_HEADER_EXTREMES=all` runs only under the ceiling it states,**
  `J2K_TEST_FUSE_MIB=12800`, and stops before its first header under any
  other, the default included.
- **Every test binary runs under a fuse.** Each package's `TestMain` arms
  `internal/testfuse`, which ends the binary past 1,536 MiB of what the Go
  runtime holds and names the running tests; `J2K_TEST_FUSE_MIB` sets another.
- **The runaway of 2026-12-22 is given at the size the system reported,**
  about 515 GiB, in the four places that gave its resident size, 36 GB: the
  heap guard's comment, the header sweep's, the plan and `CONTRIBUTING.md`.
- **A defect register, `DEFECTS.md`, held by the gate.** One record a defect
  under `defects/`, and `scripts/defects.py` generates the document from them.
  It fails if a record is malformed, names a test or an inventory row that
  does not exist or a commit that is not behind HEAD, or gives a release the
  tags contradict; and, since a release is a candidate promoted unchanged, if
  a candidate's tag holds a fix whose record is still unreleased or a release
  is not on the commit of one of its candidates. The 71 rows of the table in `design/PLAN-test-rigor.md` are
  its first records, with the `ihdr` sign bit as defect 74, and the table is
  gone. Each record has a kind (wrong-data, security, refusal, other), and an
  open security defect may be listed under embargo, without its details,
  until the release that fixes it. Two gate rows, the second a self-test in
  which the check has to fail on each planted fault; CI's gate job fetches
  the whole history for it.
- **A gate row no longer fails on a passing test.** The helper that looks for
  a test's pass line stopped reading at the first match, which broke the pipe
  on a long output and failed the row. It reads to the end; one row holds it.
- **The test job's race run has the gate's timeout, twenty minutes.** It ran
  under go test's default of ten, the suite takes about seven there under the
  detector, and a slow runner took it past ten on a commit both gate jobs
  passed. Its comment still described checking `unsafe.Pointer` arithmetic,
  which the package no longer has; it says what the step is for.
- **The inventory holds a reduced decode of a conformance file to
  OpenJPEG's reduced decode.** A probe on a file of the conformance suite
  outside its class 1 table gave a reduction to this library and not to the
  oracle, so it compared a reduced decode with a full one and could only
  grade it wrong; no record used one. `opj_decompress -r` is given the same
  reduction now, and three records use it: b1_mono.j2c two levels down (the
  image at (3097, 41) in 15 tiles from (3003, 33)), b2_mono.j2c one level
  down (a component subsampled 5 by 3) and e1_colr.j2c two levels down
  (three components, the image at (1, 1)). All three are exact. Before
  defects 19 and 31 were fixed the same probes measure "empty bounds 0x20",
  "empty bounds 37x0" and 64 by 38 for 64 by 37, and b1_mono.j2c one level
  down 152 by 90 for 151 by 89.
- **A struct field nothing reads fails the gate.** `scripts/deadcode.sh` has
  a third pass, `scripts/unreadfields`, beside the two that look at
  functions. It type-checks the library without its tests and counts every
  use of a struct field as a write or a read: an assignment, an increment,
  an element stored through the field, an `append` back into it and a
  composite literal, by name or by position, are writes, and anything else
  is a read. A struct compared with `==`, used as a map key or converted to
  an interface is a read of every field it has, except where the interface
  is a `sync.Pool`'s, which looks at nothing. A field with no read fails the
  script, in the gate and in the release check, unless
  `scripts/deadcode-known.txt` holds it with a reason. Fifteen are held:
  twelve the codestream parser stores from a marker and only its tests
  read, each with the plan step that would read it; two counters a test
  reads to prove its fixtures; and one slice that is another's memory, which
  is the one kind of use the pass cannot tell from a write. Run on the tree
  as it was before the fields were deleted by hand this month, it reports
  the 37 deleted then, 11 of the tree `InitTile` built, and the sixteen that
  were left, and nothing else. Planted in a copy of the tree, a field that is
  assigned and never read, and one nothing touches on the pooled block
  coder, each fail it while the copy builds and passes its tests. It is one
  level deep, as the second pass is, and an exported field of an exported
  type of the root package is the public API and outside it; `CONTRIBUTING.md`
  and the program's header say the rest.
- **NLT type and depth.** Five rows hold the decoder to what OpenJPH does
  with its own float file once one byte of the NLT segment is changed: Tnlt
  0, 1, 2 and 4, and a BDnlt that is not Ssiz. Each row first checks that
  OpenJPH takes the edited file as the row says, decoding type 0 to other
  samples and refusing the rest, and then that this library refuses it by
  name. Run in a copy of the tree with the refusal taken out (mutation
  `nlt-type-not-checked`), all five fail, each on a decode that returns
  samples and no error. The inventory has three more records, which reach
  type 0, a mismatched depth and a segment for one component, and its record
  for the gamma and lookup-table types is measured where it was "untested";
  a derived file that OpenJPEG cannot judge, because it does not read the
  marker, is judged by OpenJPH, and a decode of a file OpenJPH refuses is
  graded wrong. The gate runs 572 checks.
- **No `unsafe`, `//go:linkname` or cgo, and assembly held to a list.** One
  row fails if any Go file that is not a test imports `unsafe` or `C` or
  carries a `//go:linkname`; it looks at every such file by name, so one that
  only another architecture or a build tag compiles is not missed. A second
  holds the assembly files, and any prebuilt object, to an exact list in the
  script. Each was run against a copy of the tree with the thing it forbids
  planted in it: an import of `unsafe` plain, renamed in a group and behind a
  build tag, a `//go:linkname`, an import of `C`, a new assembly file, a
  `.syso`, and a listed file removed.
- **CI runs the suite for linux/386.** A new job, `test-386`, runs `go vet`
  and `go test ./...`, plain and with the pooled buffers poisoned, with
  `GOARCH=386` on the amd64 runner, which executes the binaries natively;
  there is no race detector for 386. Until now nothing here had run where an
  `int` is 32 bits: the gate type-checks for linux/386 and still does. The
  tests of `deep_resolutions_test.go` are for this job. They decode OpenJPH's
  files of 33 resolutions in each positional order, with components
  subsampled by up to 255, and files whose image ends at 2^31-1, the last
  column of the reference grid; on a 64-bit host they pass with defect 54 in
  place or without it. The suite as it stood passes for linux/386, measured
  in a 32-bit container before the job existed, so everything the job holds
  is in those tests.
- **The mutation harness requires every test and subtest it names to have
  run, and a mutant that does not build is no longer a kill.** `go test -run`
  exits 0 when a name matches nothing, and matches each element of a name as
  an unanchored pattern, so an entry whose test had been renamed read as a
  mutation that survived, and a subtest named `c420` also ran
  `c420-tiles30`. And it exits 1 when the package does not compile, so an
  entry whose edit named a function that had since been deleted read as
  killed, by tests that never ran. A named test now has three outcomes and
  only two are results: it ran and failed, it ran and passed, or it did not
  run, which is an error that names the entry and the reason. The harness
  runs exact names, requires each to pass on the unmutated tree before any
  mutation is applied, wants the test's own result line under a mutation,
  and goes on past an error to list them all. Before a full run it checks
  itself on six planted entries: one that is killed, one that survives, one
  that panics, and one each whose mutant does not build, whose test does not
  exist and whose subtest matches nothing, the last three of which have to
  come out as errors. Run that way, no entry was passing for any of those
  reasons, on this branch or on `main`.
- **Thirty-six mutations for the two branches that end here.** Twelve put
  defect 54 back a piece at a time and are pinned to `GOARCH=386`, where the
  amd64 runner kills each of them; on a 64-bit host the same tests survive
  them, which the manifest also records. Two put back defect 55, one for the
  subsampling and one for the offset. One each defects 58, 60 and 64. Five
  are a reader that builds what a header describes: every precinct of a
  tile in the tile decoder, in the index and in the progressive decoder,
  every precinct of a resolution when one is named, and the precincts kept
  in the order they were reached and not at their own index. Five are the
  budget of what is still set up from a header: not applied in the decoder,
  in the progressive decoder and in the index, applied to complete
  codestreams, and counted a tile at a time. Five are the index's packets
  past the end of a codestream: left out, not known to `GetPacket`, counted
  one precinct to a resolution, counted for one tile, and counted for every
  layer where a progression reaches fewer. One is the progression budget
  asked after the precincts, one the two tag trees of a band
  taken for each other, one the EOC marker handed to a tile-part as data,
  and one the wavelet's pool overwriting what it is given back in an
  ordinary build.
- **The packet header read is held to the reading it replaced: 1 row.** The
  old reading is kept in a test and both are compared on written and drawn
  packets cut at every byte, and at every entry point on every fixture.
- **Every entry point is held to what a header declares.**
  `TestHeaderExtremesCostNoMoreThanTheyDeclare` writes 62 headers field by
  field, with a tile-part that holds a few bytes or nothing, each field at
  the most the header checks admit, alone and in the pairs that multiply
  (dimensions, components, tiles, subsampling and the top of the reference
  grid, each with the precinct exponents, the code-block size, the
  resolutions and the layers). Each goes through nine entry points, which
  may refuse it or decode it and may not panic, nor allocate more than a
  fixed 16 MiB, 64 bytes for each sample of the planes they return within
  the sample limit, and 320 bytes for each resolution of a component of a
  tile they open; `ExtractPackets`, the ninth, is allowed 32 bytes more for
  each packet it returns. The allowance had a term for each precinct while every
  reader built them all; a header is held to its samples and its tiles'
  resolutions now. Each measurement starts from empty pools, after two
  collections, so that a header is not timed or charged for the scratch
  the one before it left: the build that poisons what goes back to a pool
  overwrites the whole of a pooled buffer each time, and 16,384 components
  after the image of one row took 24 seconds where they take 0.2.
  `TestAScratchBufferLeftInThePoolCostsALaterDecodeNoTime` makes that
  sequence in an ordinary build, with no collection between, and holds the
  components to the time they take from empty pools: 81 ms, and 82 to 98
  after the row. The term for resolutions goes when defect 65 is closed. 57 run
  in the suite and so on every platform CI has; five declare as much as the
  limits allow and run on request. It found defects 59, 60, 64 and 66, holds
  two headers to their time for defect 67 and one for defect 59, and with
  the precinct budget gone it found what the budget had been bounding
  besides: the tile itself, which is the budget that remains. The four
  headers that were marked as defect 59 are held to their allowance like
  the rest. Every
  call in it runs under a heap guard that ends the test binary, naming the
  header, once the heap has grown by a gigabyte, so a bound that
  stops holding fails the test in seconds and does not take the machine:
  with the precinct budget the readers then had taken out under a 6 GiB
  container cap, it stopped itself in 4 seconds with the container at 2.4
  GiB. The guard has its own test, `TestTheHeapGuardStopsARunaway`, which
  runs the test binary again as a child that allocates without end and
  requires the guard to have ended it.
- **A reader that builds a precinct on its first packet is held to one that
  builds them all: 2 rows.** `eagerPrecincts`, a hook nothing but a test
  sets, has every reader build every precinct from the header as before.
  `TestAPrecinctBuiltOnItsFirstPacketAnswersAsOneBuiltFromTheHeader` reads
  every codestream in the test data both ways, whole and cut to eighths,
  and the headers of the sweep an eager build can afford, through ten entry
  points, and
  `TestAPrecinctBuiltOnItsFirstPacketAnswersAsOneBuiltFromTheHeaderAtEveryCut`
  reads eight codestreams cut after and inside every packet. The case the
  equivalence turns on is a precinct whose packet in the first layer is
  empty and whose first packet that is not comes later, and no encoder here
  writes one: OpenJPEG never writes an empty packet, this package's encoder
  puts something of every code-block in the first layer, and OpenJPH writes
  one layer. The test builds a codestream with ten such precincts of 16,
  and the second row has OpenJPEG decode it to its source. A reader that
  keeps the precincts it builds in the order they were reached survives
  every other codestream in the test data and all their cuts.
- **Seven layered fixtures from OpenJPEG**, in four layers under 16x16
  precincts with and without SOP and EPH, in tile-parts a layer and a
  resolution, and in three layers over 4:2:0 components in each positional
  order. `opj_compress -TP` fails whenever `-c` gives a precinct partition,
  and with SOP and EPH it fails for more than one layer over the 4:2:0
  partition, so the fixtures are the ones it would write.
- **A component count refused before the work.**
  `TestAComponentCountAnImageCannotHoldIsRefusedBeforeTheWork`: 2, 5 and 16
  components through `Decode` and `DecodeConfig` are each refused within a
  megabyte, the counts an image holds decode, and `DecodeFloat` returns the
  16.
- **A decode area where the grids differ: 2 rows.** Five rectangles of a
  128x128 file OpenJPEG wrote with 4:2:0 chroma, and five of a file it wrote
  with an image offset of (97,61), each held to the source after OpenJPEG has
  returned the source from the whole file. Both rows fail against the code
  before defect 55 was fixed.
- **LRCP and RLCP with a precinct partition over 4:2:0 components: 10
  rows**, the two orders in both directions with both block coders and both
  oracles, untiled, at the three partitions of the position block beside
  them. They were measured exact once and held by nothing; they pass before
  and after.
- **The packet index: 1 row**, which runs
  `TestThePacketIndexCountsWhatAHeaderDescribesAndCostsWhatTheCodestreamHolds`,
  `TestTheIndexAnswersForThePacketsACodestreamDoesNotReach`,
  `TestTheIndexCountsWhatAProgressionOrderChangeReaches` and
  `TestAPrefixIndexesWhatItHolds`. A header that describes more than its
  file holds is indexed for megabytes at the most and `Len` is the count B.6
  gives, 2^31-1 square among them; a codestream cut at the end of a packet
  answers for every packet past the cut by each way of asking; a header
  whose one progression reaches two of three layers and four of six
  resolutions has eight packets; and every prefix of the oracles' files
  under the smallest precincts is indexed, each packet it holds where the
  whole file's index has it. The first fails against the code before defect
  56 was fixed.
- **Header-only codestreams: 1 row**, which runs
  `TestAHeaderWithNoPacketsSetsUpNoPrecinct`,
  `TestAPacketSetsUpItsOwnPrecinctAndNoOther`,
  `TestAnIncompleteCodestreamIsHeldToTheResolutionBudget`,
  `TestACompleteCodestreamIsNotHeldToTheResolutionBudget`,
  `TestTheTileWalkEndsWhereTheDataDoes`, the sweep,
  `TestAComponentCountAnImageCannotHoldIsRefusedBeforeTheWork` and
  `TestAProgressionOrderChangeOverAHugePartitionIsRefusedAtOnce`.
- **The capability inventory has three more rows**: a decode area over
  subsampled components, one over an image offset, and 33 resolutions in a
  positional order over subsampled components. A probe's decode area is now
  counted from the image's corner, as `Config.DecodeArea` takes it, and moved
  by the offset for `opj_decompress -d`, which counts from the reference
  grid's origin; and inside an area a subsampled component is compared on
  its own grid, as it already was for a whole image.
- **The positional progression orders over subsampled components, in both
  directions: 90 rows.** One group for each of 4:2:0 and 4:2:2, RPCL, PCRL and
  CPRL, untiled, in 80x80 tiles and in 63x63 tiles, each at three precinct
  partitions (16x16, 32x16, and 8, 16 and 32 by resolution) on a 128x128
  image. In a group OpenJPEG writes the file and this library decodes it;
  this library writes it with each block coder and OpenJPEG decodes it; and
  for the HT coder OpenJPH writes and reads as well, on three components,
  since `ojph_expand` writes no raster of four. An oracle's file is a control
  before it is a fixture: it has to declare the order, the partition, the
  subsampling and the tiles that were asked for, and the oracle has to return
  its source from it, or the group is a gap. This library's file has to
  declare them too. Against the code before these fixes 66 of the 90 fail:
  all 54 writing rows, and the 12 reading rows in 63x63 tiles, so all 30 rows
  of that tiling. The 63x63 tiles are there for defect 52, which a tiling
  reaches only through a tile corner of a particular kind; the gate computes
  whether its tiling has one for each subsampling and partition, and a group
  that does not is a gap, so the tile size cannot be changed to one that
  measures nothing. 80x80 has none. Reading RPCL over 4:2:0 components
  already had a row, from defect 40, on one tile.
- **The colorspace a JP2 file names: 5 rows.** `opj_dump` prints nothing
  about a file's colorspace, so what shows which one OpenJPEG took a file to
  be in is what `opj_decompress` does with the samples. A file this library
  labels sYCC, e-sYCC or CMYK is held to a file OpenJPEG coded from the same
  planes with the same label: OpenJPEG has to return the same samples from
  both, and they have to differ from the stored ones. The sYCC reference is
  OpenJPEG's own (`opj_compress` labels raw planes coded without the
  component transform sYCC); for the other two its EnumCS is replaced. A
  fourth row holds the number each remaining constant writes and that
  OpenJPEG returns its samples as stored, and a fifth that `DecodeMetadata`
  reports OpenJPEG's sRGB, grayscale, sYCC, e-sYCC and CMYK files by name.
  Against the code before the fix the sYCC row fails: 2,291 of 2,304 samples
  differ from OpenJPEG's decode of its own file.
- **Four mutations put the three defects back**, each with the test that
  survived it and the tests that do not: the writer and the readers walking
  positions without the subsampling, the tile-corner test with the
  subsampling in it, and sYCC written as 1.
- **The capability inventory records the three writing grades as verified**
  and has two more rows: CPRL over subsampled components on an image large
  enough to show defect 50, which the row at 64x48 was not, and the
  tile-corner case in both directions. A write probe can now say
  `out converted`: OpenJPEG converts the file's colorspace on the way out,
  so its decode is compared with its decode of its own file of the same
  planes and label, and counts only if that differs from the stored samples.
  The e-sYCC and CMYK labels, which had no oracle, are verified the same way.
- **A gate row that runs a named test now requires the test to have run.**
  `go test -run` exits 0 when the name matches nothing, so seven rows would
  have kept passing with their tests renamed or deleted: the decoder options,
  the cost of a reduced decode, PLT reading and indexing, precinct byte ranges,
  the RGN parser and SOP resynchronization. They go through `named_tests`,
  which wants each test's own pass line.
- **The README's count of gate checks is held to the gate's own.** A strict
  run that passes compares the total the README states with the total it
  made. Each branch that added a check had been editing the two sentences by
  hand. The second figure they carried, how many of the checks were "against
  the two implementations", counted every check in the oracle sections,
  including Go tests there that call neither; it is gone, and the sentences
  say "most".
- **`go vet` for linux/386**, so a 32-bit target is at least type-checked,
  tests included. A test in `internal/box` passed an untyped constant wider
  than 32 bits to a format verb and had not compiled for 386 or arm since it
  was written; the library itself built. No 32-bit target is run.
- **CI builds both oracles at pinned releases**, OpenJPEG 2.5.4 and OpenJPH
  0.33.0, with `scripts/build-oracles.sh`. OpenJPEG had come from apt, which
  gave the amd64 runner 2.5.4 and the arm64 runner 2.5.0, and OpenJPH from the
  head of its repository. The gate's results are statements about what an
  oracle did, and nothing recorded which oracle that was; the builds were not
  interchangeable either, since Homebrew's 2.5.4, built without JPIP, writes a
  file with `-jpip` that no decoder reads. The gate now prints the releases
  it found beside the one CI runs.
- **A capability inventory, measured: `CAPABILITIES.md`.** The feature list
  this project kept was written from its own menu, so nothing outside the
  menu could say what was missing, and parsing a marker had been counted as
  supporting it. `capabilities/` now holds 333 records drawn from four outside
  sources: ISO/IEC 15444-1 Annexes A to I and 15444-15, checked against
  OpenJPEG's source; every option of `opj_compress`, `opj_decompress` and
  `opj_dump` and every field, function and constant of `openjpeg.h`; every
  option of `ojph_compress` and `ojph_expand`; and every identifier this
  package exports. Each has a grade for reading and a grade for writing, and
  `scripts/capabilities.py` measures 392 of them on every gate run: it has the
  oracle write a file that reaches the feature (checked from the file's
  bytes, not from the flags), runs the oracle's own round trip as a control,
  and compares every sample at its own depth and sign. It fails if a measured
  grade differs from the recorded one in either direction, if a record graded
  wrong carries no defect number, if a test a record cites does not exist,
  run and pass, if `CAPABILITIES.md` is not what the records generate, or if
  an installed tool prints an option no record covers. A refusal counts as
  "by name" only if it wraps `ErrUnsupportedFeature` or is otherwise the
  library's own, and its text names the record's feature; a file refused for
  something else it carries is graded as that, and says nothing about the
  record. Measured on the day it was written, after the refusals, the
  lossy-tile fixes and the lossless bit-plane fix landed: of 292 reading
  capabilities, 185 exact, 27 within a stated bound, 23 refused by name, 4
  behind a refusal of something else, 1 refused without a name, 8 wrong, 6
  decode controls with no API, 38 untested; of 260 writing capabilities, 122
  verified, 10 offered and unverified, 114 not offered, 5 options that do
  nothing, 4 wrong, 5 untested.
- For what no installed tool writes, the runner derives the file: an OpenJPEG
  codestream with its syntax rewritten and no coded bit touched (packet
  headers moved into PPM or PPT, a COD or QCD made wrong with the right values
  in COC, QCC or a tile-part header, two codestreams joined into one image
  whose components are coded differently, a JP2 wrapper with the boxes under
  test), accepted only if OpenJPEG decodes it to the same samples. That
  isolates features the conformance files carry several at a time.
- The inventory found seven defects that were on no list, numbered 45 to 51
  in `design/PLAN-test-rigor.md`: integer samples deeper than 24 bits lose
  their low bits; `ColorSpaceSYCC` is written as a Part 2 enumeration; a CMYK
  file decodes with its K channel as alpha; palettes are ignored; channel
  definitions are ignored; RPCL and PCRL with subsampled components and more
  than one precinct are written in an order OpenJPEG reads as another image;
  and an irreversible file with an odd image offset decoded wrong. The last
  shared its cause with defect 9 and was fixed with it. The inventory also
  showed why defect 9 had been seen so rarely: a tile whose origin stays even
  at every decomposition level decodes within one count, and every tiling in
  the gate was of that kind.
- The inventory's grades are recorded with pinned oracles, and a run says so
  when it is made with others. The first run on the gate's Linux runners
  found three different OpenJPEG builds in the three places the gate runs.
  With the pinned versions installed every rule holds. With another version
  that fact is one gap, and a grade that differs or cannot be measured is a
  gap with both versions named and not a mismatch; under `STRICT` a gap
  fails, so a strict run is made with the pinned oracles or does not pass.
  `--update` refuses to record grades made with any other.
- Two fixtures no longer depend on how an oracle was built. A JP2 file with
  JPIP index boxes is committed (`testdata/oracle/jpip-index.jp2`): a build
  of OpenJPEG without JPIP writes an unreadable file for `-jpip`, and every
  build reads this one. Signed 8-bit files are derived by setting the sign
  bit of an unsigned file's SIZ entry: `opj_compress` reads a signed 8-bit
  raw sample through plain `char`, which is unsigned on Linux arm64, where
  its own round trip fails.
- When grades cannot be measured the gate prints every one, whole. The first
  red run named one of four and cut its reason off.
- The README's "Implementation Status" table, twelve rows of "Complete", is
  now generated from the inventory, and `design/PLAN-test-rigor.md` carries a
  generated list of every grade that is wrong today with the command that
  reproduces it; `scripts/capabilities.py --check` holds both.
- The inventory has a row for a property of the reference encoder that
  someone moving from it should know: `opj_compress` does not write a
  full-range three-component image losslessly with the reversible color
  transform on (`lossless.fullrange.rgb`; 527 of 768 samples of the plan's
  16x16 pattern come back wrong from its own decoder). The row's probe is the
  demonstration, and beside it is what this library writes for the same
  image, which OpenJPEG decodes exactly.
- `scripts/capprobe` is the Go half of the runner: it calls the public API and
  reports what came back, a refusal or a panic included, so a grade is a
  statement about what a caller of this package gets.
- Two read checks at 16 bits, against OpenJPH (HT) and OpenJPEG (Part 1),
  with a fixture spanning the whole range and compared at full width. Every
  read check before them was 8-bit, which is why this one was not seen.
  `scripts/mkpgm.py` takes an optional maxval of 65535 and
  `scripts/decodecmp` compares 16-bit references sample for sample.
- Write checks for tile-parts per resolution on both coders, with precincts,
  tiles, three components, layers and 16-bit samples: the tile-part structure
  and TLM are checked from the bytes, OpenJPEG (and OpenJPH, for HT) decode
  them exactly, and `opj_dump` parses them without a diagnostic.
- Read checks of OpenJPH `-tileparts R -tlm_marker true`: decoded exactly, and
  `BuildPacketIndex` finds the same packets with the same bytes as in the
  unsplit codestream.
- Two PLT/TLM write checks past the limits of the smallest marker: 289 tiles
  and 13,225 tiles, each decoded exactly by OpenJPEG with no diagnostic from
  its header parse. Every earlier check had at most four tiles.
- **The ISO/IEC 15444-4 conformance codestreams, for the first time.**
  `TestISOConformanceClass1` decodes the 23 class 1 files and holds each
  component to the standard's peak and mean-squared-error limits, against the
  reference images the standard ships. 5 of 23 were inside the limits on that
  first run and 8 are now (see Fixed); OpenJPEG 2.5.4, run through the same
  table as a control, is inside them on all 23. The files that are not are
  listed in the test with what each carries, and the list is checked in both
  directions, so a regression fails and so does a fix that leaves its entry
  behind. The data is fetched at a pinned commit by
  `scripts/fetch-conformance.sh`, not kept here; CI fetches and caches it, and
  the gate counts its absence as a gap.
- Signed 16-bit write checks: `scripts/int16gen` writes CT-like frames (air,
  soft tissue, a bone ring, dense spots, noise), among them the DICOM HTJ2K
  Lossless RPCL parameters at 736x736, and the int16 extremes, on both coders.
  OpenJPH and OpenJPEG decode every one to the exact signed samples, and
  `opj_dump` reports the component as signed. Each reference first round-trips
  a signed raw raster of its own, as the control.
- Signed samples in the read direction, which had no check: OpenJPEG and
  OpenJPH each encode signed rasters at 12, 13 and 16 bits, decode their own
  file back as the control, and `DecodeInt16` must return the same samples and
  report the depth. Write checks at 12 and 13 bits beside the 16-bit ones, with
  `opj_dump` confirming the precision. `scripts/int16dec` is the decoder the
  gate drives.
- Six small signed codestreams written by the two references are committed in
  `testdata/int16` with the script that makes them, so `go test` checks
  `DecodeInt16` against files this library did not write, with no tool
  installed.
- **Pooled buffers are poisoned on Put** under the race detector and under
  the `j2kpoison` build tag: every coder and scratch buffer is overwritten with
  a sentinel as it goes back to its pool. Three times a buffer here was read
  after it had been returned, and each time only concurrent load showed it,
  rarely. With the poison, the most recent of those fails nine ordinary
  single-goroutine tests on every run. CI runs the suite with the tag on every
  platform. It costs nothing in a normal build.
- Concurrent decode and encode tests over 54 codestreams and 450 decode
  variants, each result compared with the same operation run alone. Before
  these the only concurrent test was of the encoder.
- **A coverage floor that is measured.** `scripts/coverage.sh` holds every
  package at or above 90% on its own tests and the gate runs it. The README had
  claimed 91 to 100% per component; `internal/codestream` was at 74.2%, the
  root package at 88.2% and `internal/tcd` at 85.4%. They are at 94.5%, 90.9%
  and 91.3%. The new tests for the internal packages take their expected
  values from the standard's equations and tables, from hand-worked cases and
  from codestreams OpenJPEG and OpenJPH wrote, and 311 deliberate defects
  tried against them were all caught. Eight more tests hold the standard's
  answer where the code disagrees, skipped as `DEFECT` and listed in
  `design/PLAN-test-rigor.md`.
- **Unreachable code fails the gate.** `scripts/deadcode.sh` runs
  `golang.org/x/tools/cmd/deadcode` with the public API as its roots, for
  amd64, arm64 and a generic architecture, and compares the result with
  `scripts/deadcode-known.txt`. The list has to be
  exact both ways. It starts at 132 entries: 12 held, with a reason each, and
  120 marked for deletion, which the gate tolerates so a removal can be staged
  and a release does not. Each group was traced through the history first
  (`design/PLAN-test-rigor.md`): 114 of the 124 unreachable functions in the
  default build were never reachable at any commit. What was marked has since
  been deleted (see Removed).
- **The unreachable-code check has a second pass, for what the first cannot
  see.** `cmd/deadcode` follows calls and assumes reflection: once a value of
  a type is converted to an interface, every exported method of that type and
  of the types its fields reach counts as called. The Part 1 block coder goes
  through a `sync.Pool`, which is such a conversion, so the check never could
  report a dead exported method of it. `EncodeSafe`, a second block encoder
  with eleven functions only it called, passed for as long as the check
  existed. `scripts/unreferenced` follows nothing: it type-checks the library
  without its tests and reports every function and method no file of the
  library refers to, for the same configurations and against the same list.
  On the tree as it was before this work it finds 11 functions the list of
  131 could not have held: seven dead, all from the first release, five of
  them never called outside a test at any commit, and four methods called
  only through an interface. Those four are on the list as held with the
  interface as the reason, beside the five of the raw coder. An exported
  method with no caller, planted on the block coder in a copy of the tree,
  fails the gate's row and passes the script as it was.
- **Documents are checked.** `scripts/checkdocs.py` fails if a tracked
  Markdown file names a test, a file or a field or method of an exported type
  that does not exist, or if the README and the roadmap state a conformance
  count other than the one `conformance_iso_test.go` holds. It found four stale
  references on its first run.
- **`scripts/release-check.sh`** is what has to pass before a tag: the strict
  gate, the mutation harness, a clean tree that matches `origin/main`, a tidy
  `go.mod`, a dated changelog section with nothing left under Unreleased, and
  nothing still marked for deletion.
- Fourteen read checks of rate- and quality-limited files, which had none:
  OpenJPEG writes each file and decodes it, whole and with `-l k` for each
  prefix of its layers, and this library's decode of the same thing has to
  equal OpenJPEG's for a reversible file and be within one count for an
  irreversible one, three for the one of 16 bits. They cover 9/7 and 5/3, one layer and three, a rate target
  and a quality target, four tiles, three components with and without a color
  transform, RLCP, signed 12-bit and 16-bit. Each has three controls, and
  failing one is a gap: OpenJPEG returns the source from a lossless file with
  the same settings; its decode of the truncated file differs from its decode
  of the same file with nothing discarded; and two layers do not pass against
  the reference for one. All twelve fail on the decoder as it was.
  `scripts/pgxcmp` is the comparison: it reads every component at its own
  precision and sign through `DecodeFloatConfig` and compares it with the PGX
  files `opj_decompress` writes, within a tolerance. `scripts/decodecmp`
  counts samples that are not equal, which is the wrong question for a lossy
  file, and reads through `image.Image`, which scales a 12-bit sample to 16
  bits and has no signed sample.
- Fourteen truncated codestreams written by OpenJPEG are committed in
  `testdata/truncated` with OpenJPEG's decode of each, whole and at every
  layer count, and the script that rebuilds them, so `go test` holds lossy and
  layered decoding to another implementation with no tool installed. They are
  marked binary: seventeen of the reference rasters hold no zero byte, and a
  checkout that converts line endings would rewrite every sample equal to 10.
- **Codestream features: decoded exactly or refused by name.** Twenty-three
  checks against OpenJPEG, which writes each feature and decodes it: eight
  code-block styles at two block and tile settings, exact; bypass and
  termination on each pass, refused with the feature named in the error; POC
  with two progressions, with and without layers; RPCL with a precinct
  partition on 4:2:0 components; and the eighteen tests that feed every entry
  point a codestream carrying one unimplemented feature each, counted as they
  pass, since `go test -run` of a name that matches nothing exits 0. Run
  against the decoder as it was, 21 of the 23 fail, each decode by more than
  6000 of 6144 samples; the two that pass are predictable termination, which
  asks nothing of a decoder. Two more rows in the truncated read checks hold
  the styled decode to OpenJPEG on files cut short.
- Eight small OpenJPEG-written codestreams are committed in `testdata/oracle`
  with the command for each, for the features this library's encoder does not
  write, and two styled files join `testdata/truncated`. The refusals and
  their legal neighbors are tested on codestreams this library wrote, edited by
  hand to carry one marker segment each, laid out as Annex A lays it out.
- Forty mutations record the refusals and the features decoded in their place:
  one that removes each refusal, one for each entry point that has to reach
  them, and one for each thing that is now decoded. Each fails a test added
  here and passes a test that was here before.
- The conformance test allows one decode 60 s, and five times that under the
  race detector. p0_07, 2048x2048 in three components, takes under 3 s
  without the detector and 64 s with it; while it was on the failure list a
  timeout there counted as the failure the list expected. The gate's race run
  is given 20 minutes for the same reason.
- Three of the eight tests held back as `DEFECT` now run: the COC precinct
  sizes, the marker names in parser errors and the step size of a component
  narrower than the widest. The tile-part header readers are no longer
  unreachable and come off `scripts/deadcode-known.txt`, which now holds 5
  held entries and 120 marked for deletion.
- **`skip` is defined.** Five checks called it where a reference tool was
  missing, and nothing defined it: each printed "command not found" and was
  counted as neither a gap nor a failure, so `STRICT=1` passed without
  measuring them. It is a gap now.
- **Irreversible coding in tiles, which had no check in either direction.**
  Eighty checks. Written: 42 decodes, by OpenJPEG and for HT by OpenJPH as
  well, of this library's tiled 9/7 codestreams (8- and 16-bit gray and 8-bit
  RGB; tiles of 32, 20 and 13 on 64 samples; 1 to 5 resolutions; Quality 100,
  75 and 40), each inside the reconstruction error the file's own QCD implies
  and with a mean error no more than a quarter above the same image written
  untiled; eighteen at Quality 100 that have to be exact, by each decoder
  that reads the file, tiled and untiled; and two with 4:2:0 and 4:2:2
  components in tiles. Read: sixteen irreversible codestreams OpenJPEG
  and OpenJPH write during the run, twelve of them tiled, at origins odd from
  the first decomposition level and odd only at the fourth, with and without
  the color transform, 8- and 16-bit, each decoded to within one count of its
  writer's own decode, on at most 1% of samples and with no bias. Each
  direction has a control, and failing one is a gap: each reference
  round-trips its own tiled reversible codestream exactly, and a reference's
  decode of its own irreversible file has to be within three counts of the
  source. The second is not a formality: `opj_compress -I` writes a damaged
  codestream for a tile grid in which some tile has no samples at the coarsest
  resolution. Run against the encoder and decoder as they were, 59 of the 63
  fail; the four that pass are the two reversible controls and two read rows
  that reach none of the defects, an untiled gray file and 32x32 tiles on
  96x64, whose origins stay even at every level.
- Eight irreversible codestreams written by OpenJPEG 2.5.4 and OpenJPH 0.33.0
  are committed in `testdata/lossy`, each with its writer's own decode and
  with the script that rebuilds them under the same control, so `go test`
  holds tiled lossy decoding and the color transform's rounding to another
  implementation with no tool installed (`TestLossyOracleFixturesDecode`,
  `TestLossyOracleFixturesOtherEntryPoints`). The 16-bit one is from OpenJPH;
  `design/PLAN-test-rigor.md` says why.
- Eight mutations record the lossy work: `lossy-tile-private-step`,
  `lossy-tile-dequantize-origin-zero`, `lossy-tile-origin-zero-both-ends`,
  `ict-inverse-truncates`, `ict-inverse-rounds-twice`,
  `ict-inverse-rounds-twice-progressive`, `irreversible-round-half-up` and
  `ict-forward-rounds-before-wavelet`. Each passes two tests that were here
  before and fails one added here. The third makes the same origin-zero
  mistake in the quantizer and the dequantizer at once, and the round trip
  passes 132 of its 136 configurations with it; the committed fixtures and the
  recomputation from Equation B-15 are what see it.
- A fourth of the eight tests held back as `DEFECT` runs,
  `TestDequantize_OddOrigin`. Six helpers in `internal/codestream` that only
  the two origin-zero subband walks reached are unreachable and marked for
  deletion in `scripts/deadcode-known.txt`, which now holds 5 held entries and
  126 marked for deletion.
- **Lossless coding of samples at the ends of their range**, which no check
  reached: every lossless fixture before these was a ramp or noise that stays
  inside each subband's nominal range. Sixty-one checks. OpenJPEG decodes 38
  lossless files of this library's exactly, 19 on each coder, and OpenJPH 17
  of the HT ones, all but two signed three-component files its tool has no
  raster for: the pattern that was reported, unsigned 16-bit and
  signed 16-bit through `EncodeInt16`, at two, three and four resolutions; the
  same at 8 bits; three components with the middle one inverted, 8-bit and
  signed 16-bit; the demanding content in the last of four tiles only; and
  noise over the whole 16-bit range at one to six resolutions, tiled and
  untiled, which never failed and is there because every lossless header
  changed. Four more compare the QCD marker with the one OpenJPEG writes for
  the same image, at 8 and 16 bits and three and six resolutions, as `opj_dump`
  prints both. The controls are each reference's own lossless round trip of
  the reported pattern, unsigned and signed. Run against the encoder as it
  was, 32 of the 61 fail: the four marker rows, ten Part 1 files that OpenJPEG
  decodes to different samples, and eighteen decodes of ten HT files that
  OpenJPEG or OpenJPH refuses. The 29 that pass are the two controls, the
  reported pattern at two and four resolutions, and the noise.
- Three mutations record it. `lossless-exponent-by-band-index` puts
  `precision + i/3` back: every round trip still passes, because the measured
  guard bits make up the difference, and the two tests that hold the exponents
  to values taken from `opj_dump` fail (`TestReversibleExponentsMatchOpenJPEG`,
  `TestLosslessQCDMatchesOpenJPEG`). `lossless-guard-bits-not-measured` and
  `lossless-guard-bits-first-tile-only` put back two guard bits whatever the
  coefficients need, and a measurement that stops at the first tile; the
  lossless tests that were here pass with each, and
  `TestLosslessQCDDeclaresEveryBitPlane` and
  `TestLosslessFullRangeRoundTripsExactly` fail. The second of those is a
  round trip and says so: on the HT coder this library decodes the old files
  exactly although no other decoder does, so it is the first, which checks
  every coefficient against the bit-planes the marker declares, that covers
  HT.

### Known limitations
- **A JP2 file written by `EncodeInt16`, `EncodeHalf` or `EncodeFloat` is labeled gray or sRGB**,
  which Part 1 keeps for unsigned samples (T.800 Table I.10): it has no enumerated colorspace for
  signed ones. The samples are exact; a reader that goes by the label alone may not expect them.
- **What a header alone can still make a reader build.** The planes a decode
  returns may hold 2^28 samples, and so may the tiles a decode area reaches,
  each counted whole. An area of an image in one tile larger than that is
  refused, however small the area. A precinct is set up when a packet names
  it, and costs under a kilobyte where its bands are one code-block each. A
  tile is set up when it has data, every resolution of every component, and
  a codestream with fewer bytes than its headers describe packets, which
  cannot be complete, may give its tiles 2^19 of those between them: from 38
  MiB in a decode, for one tile of 16,384 components in 33 resolutions, to
  175 for 33 tiles of 16,384 components. Past the samples and the tiles,
  what a reader builds follows the bytes of the packets it is given, in a
  decode and in `BuildPacketIndex` and `ExtractPackets`, which have no
  sample limit because an index of an image too large to decode is what
  they are for: 1.1 KiB for a byte at the most measured, where each byte
  names a precinct of its own. `AllAddresses`
  returns an address for every packet the headers describe and has no error
  to refuse with: see its documentation before calling it on an index of
  input that was not written by the caller.
- **A file of v1.5.9 to v1.5.12 with SOP and PLT that is cut short just
  after a tile-part's first packet is indexed as written.** Those four
  releases wrote each PLT length without its packet's SOP segment, and such
  a file is known by the second packet's SOP six bytes past where the first
  length ends; cut fewer than twelve bytes after that length, the segment is
  not all there, and the lengths are read as they stand, six bytes short.

## [1.5.12] - 2026-08-22

### Fixed
- **The mutation harness could call a test it cannot execute a test that does
  not exist.** Ported from the sibling repository, where a mutation pinned to
  `GOARCH=amd64` aborted the arm64 CI job: `go test` for a foreign architecture
  builds the binary and cannot run it, so no test name is reported, which is
  indistinguishable from a missing one. No mutation here pins a GOARCH today,
  so this repository was not affected — the fix is carried across because the
  two harnesses are the same file and diverging them silently is how one of
  them ends up with a hole the other does not.

  Such a case is reported as an `ARCH` line naming the job that does run the
  test, not skipped silently.

### Fixed
- **Four gate checks depended on `oiiotool` and failed in CI**, which does not
  install it. They passed here because this machine has it and passed in the
  sibling repository because its CI builds OpenImageIO from source; this
  repository's CI has neither, and the checks added in v1.5.8 through v1.5.11
  reported "could not build the fixture" on both architectures. Fixtures are
  written by `scripts/mkpgm.py` now, which needs nothing that is not already
  required. A gate whose fixtures need a tool the gate does not require is a
  gate that only runs where it was written.

### Gate
- 256 checks, 0 failures, 0 known gaps. 7 mutations, 0 mismatches.

## [1.5.11] - 2026-08-22

### Added
- **A head-to-head benchmark against OpenJPEG and OpenJPH**, `scripts/j2kbench`
  and `scripts/j2kcmp.sh`, closing the Later item that asked for a measurement
  once the feature set was complete. Milliseconds, best of three, 2048x2048
  uniform noise: this library's HT path encodes in 48.4 and decodes in 106.4,
  OpenJPH in 85.0 and 72.0, our Part 1 path in 84.6 and 1029.2, OpenJPEG in
  521.0 and 502.0. The reference figures are CLI wall clock and carry about
  5.5 ms of process start that an in-process call does not pay, which is stated
  rather than subtracted.

  Compressed sizes are equivalent where the algorithms are — 263059 bytes
  against OpenJPH's 263082 — so this is the same work, not a faster encoder
  producing a worse file.

  Against OpenJPH, the only fair HT comparison, encode is about 1.6x faster and
  decode about 1.6x slower. The outlier is our **Part 1 decode at 1029 ms**:
  twice OpenJPEG's and ten times our own HT decode of the same image. The MQ
  arithmetic decoder is where that lives, and it is the one figure that looks
  like a defect rather than a trade-off.

  A note on method, because the first version of this measurement was
  misleading: at 512x512 it made this library look eleven times faster than
  OpenJPH on encode, because the reference timings were dominated by process
  start at that size. The ratio reversed at 2048x2048. A benchmark small enough
  to be quick is a benchmark measuring the harness.

### Gate
- 256 checks, 0 failures, 0 known gaps. The speed check reports the ratio
  rather than asserting a threshold — a threshold on a shared machine is a
  check that gets excused later — and fails only past 20x, where an inner loop
  is broken rather than merely slow.

## [1.5.10] - 2026-08-22

### Added
- **The RGN region-of-interest marker is parsed** rather than skipped. Until now
  it appeared only in a table of marker names and the parser fell through to the
  default branch. An ROI style the standard does not define is refused by name
  instead of being assumed to be the one it does, and an RGN naming a component
  the image does not have is refused too.

### Not done, and why
- **The max-shift reconstruction is not implemented**, because no encoder
  available here writes a stream where the shift is applied.
  `opj_compress -ROI c=0,U=8` emits the marker with SPrgn=8 and shifts nothing:
  its ROI and non-ROI streams decode to identical samples — 0 of 1536 differ —
  and the files differ by exactly seven bytes, the RGN segment itself. Kakadu
  and Grok are not installed; OpenJPH has no ROI support.

  An attempt was made and reverted. A threshold downshift of the shape
  OpenJPEG's decoder uses left the lossy case unchanged and broke a case that
  worked — a lossless stream that decoded exactly went to 1528 of 1536 samples
  wrong, because our coefficients are already dequantised where the threshold
  belongs in the raw-magnitude domain. Writing an unverifiable scaling rule
  into a decoder is the failure this project exists to prevent.

  The gate re-measures the limitation every run, so the day an encoder does
  produce a real ROI the check fails and says the oracle now exists.

### Corrected
- An earlier reading of this was wrong and is retracted here. A lossy ROI
  stream differing from the reference on 1439 of 1536 samples was attributed to
  the missing reconstruction. The control — the same lossy stream with no ROI —
  differs by exactly the same 1439. That divergence is about lossy
  rate-truncated decoding of noise and has nothing to do with RGN. The
  measurement was run without a control; the control is what corrected it.

### Gate
- 255 checks, 0 failures, 0 known gaps.

## [1.5.9] - 2026-08-22

### Fixed
- **`EnableSOP` and `EnableEPH` declared markers and wrote none.** Both set
  their bits in the COD's Scod field; neither emitted a single marker. The
  codestream therefore declared a structure it did not have, and **OpenJPEG
  refused an `EnableEPH` file outright** — it expects EPH after each packet
  header when Scod says so and finds code-block data instead. This library
  round-tripped the same file perfectly, because our decoder skips the marker
  only when present and never minded that it never was: both directions agreed
  on a file no other implementation could read.

  Both markers are now written where the standard puts them — SOP before the
  packet with its 16-bit wrapping counter, EPH between the packet header and
  the code-block bodies, including after an empty packet's single-bit header.
  All four combinations decode through `opj_decompress` to exactly the fixture.

### Added
- **Resynchronisation from a damaged packet header**, using SOP as a positive
  check rather than an error fallback. Recovering on a parse error recovers
  nothing here: a packet header is a bit stream with no self-delimiting
  structure, so damaged bits produce a different-but-readable header instead of
  a failure. Measured before the fix — two flipped bytes, four 0xFFs, sixteen
  0xFFs, sixteen zeros over a packet header — every case produced no error, no
  recovery and wrong pixels. A stream that has been writing SOP before every
  packet and then does not is demonstrably out of position, which is checkable
  before parsing anything; all four patterns now recover.

- `DecodeCost.Resyncs`, the number of packets recovered by scanning to the next
  SOP marker. It exists because "it still decoded" is not evidence of
  resynchronisation: the first version of the test asserted exactly that,
  passed, and was recovering nothing. Zero for an undamaged stream, which the
  test also asserts — a decoder that silently recovers from nothing is hiding a
  parse it got wrong.

### Gate
- 253 checks, 0 failures, 0 known gaps. 7 mutations, 0 mismatches. Mutation 64
  stops the EPH marker being written; the pre-existing round trip survives it
  and only the reference-backed check kills it.

## [1.5.8] - 2026-08-22

### Added
- **The JP2 container is now checked by another implementation.** The
  codestreams this library writes have been verified against two oracles across
  the whole capability matrix; the boxes wrapping them had been read only by the
  parser in this same repository. Four wrappers — greyscale 8 and 16 bit, sRGB,
  and a one-resolution RGB case whose codestream is trivial so anything the
  reference objects to is the container — now decode through `opj_decompress`
  to exactly the fixture on every gate run.

  The boxes were already correct; nothing here was broken. What the exercise
  added is a check that can see the class of defect. Mutation 63 swaps the colr
  box's enumerated colourspace, and **the pre-existing JP2 round-trip test
  survives it** — our decoder takes the component count from the codestream's
  SIZ marker and never consults the box, so a wrong enumeration round-trips
  perfectly here while telling every other implementation that a
  three-component image is greyscale.

- **The conformance matrix gained five axes.** Non-square dimensions in both
  orientations on the integer and float paths; a non-zero image offset, which
  our encoder cannot write at all so the gate has `opj_compress -d 7,5` write
  one and compares our decode against the reference's own; and a tile grid
  origin offset from the image origin. All clean, and they stay in the matrix —
  an axis that passes is evidence, and an axis removed after passing is
  evidence thrown away.

### Fixed
- **`FloatImage.BitDepth` and `Signed` were accepted and ignored.** `BitDepth:
  12` produced a codestream declaring 32-bit signed with no indication — the
  same shape as `Config.DecodeArea` before v1.5.2, a field declared,
  documented, and read by nothing. They cannot be honoured: the float path
  reinterprets binary32 bit patterns as signed 32-bit samples, so Ssiz can only
  say 32-bit signed.

  A refusal was written first and reverted. Three existing tests pass
  `BitDepth: 16` and `Signed: false` and their files are correct, so refusing
  would have broken working callers to make a point. The fields are documented
  as decoder output instead, and `TestFloatImageBitDepthIsOutputOnly` asserts
  every value produces Ssiz 0x9F, so the asymmetry fails loudly if it changes.

### Gate
- 250 checks, 0 failures, 0 known gaps. 6 mutations, 0 mismatches.

## [1.5.7] - 2026-08-20

### Added
- **A mutation harness**, `scripts/mutation/`, ported from the sibling
  go-openexr repository, closing the ROADMAP item "Retire the remaining
  self-referential tests" with a measurement instead of a retirement. The
  manifest carries five deliberate defects, each a bug this library actually
  shipped or the exact shape of one. The measurement: **every pre-existing
  round-trip test survives every one of the five.** Each is killed only by an
  anchored test — cost-anchored for the two savings, wire-anchored for PLT, and
  for the NLT mask a new `TestNLTType3MatchesTheDefinition` whose expected
  values are literals. `nltType3` is one involution shared by encoder and
  decoder, so a wrong mask still undoes itself perfectly and every round trip
  passes while the wire means something else to every other reader. No test was
  retired: a surviving round trip still guards what it guards, and the harness
  now states exactly what that is and is not.
- **CI runs the conformance gate on both architectures**, with the mutation
  harness beside it. This package carries per-architecture assembly
  (`internal/dwt` for amd64 and arm64, `internal/entropy` for amd64), and the
  sibling repository's first amd64 gate run found two assembly declaration
  errors its arm64 development machine had never built.

## [1.5.6] - 2026-08-19

### Fixed
- **`ReduceResolution` was refused, and the refusal was a measurement error.**
  It rested on comparing a reduced decode against a downsample of the full
  decode; the LL band at resolution r is the image the wavelet reconstructs at
  that scale, not an arithmetic average of the finer one, so the two disagree
  by construction. Against the reference's own reduced decode this library was
  already bit-exact: 8 configurations against `ojph_expand -skip_res` on the
  float path, 4 against `opj_decompress -r` on the half path.
- **A reduced decode cost exactly what a full one did**, entropy-decoding every
  resolution and discarding the ones above the target. Now: reduce 1 decodes
  65.7% of the code-block bytes, reduce 3 15.0%, reduce 5 2.2% (256x256, 6
  resolutions).
- **The wide-sample narrowing wrapped silently.** A reduced decode of binary32
  content using the extremes of the NLT word produces an LL coefficient outside
  the range the word maps from; `finish` truncated it with a plain int32
  conversion — 9 of 256 samples wrong against OpenJPH, each by exactly the
  sign-magnitude complement, nothing reported. It returns
  `ErrSampleNotRepresentable` now, naming component, sample and value.

### Gate
- 243 checks. New: float reduced decodes against `ojph_expand -skip_res` (on a
  magnitude-bounded fixture, because unbounded content leaves the range the
  format defines an answer for), half reduced decodes against
  `opj_decompress -r` via the new `scripts/halfpgm`, the non-representable case
  reported rather than wrapped, and the measured cost.

## [1.5.5] - 2026-08-19

### Fixed
- **A codestream written with `WritePacketLengths` could not be read back.**
  `indexTileParts` required SOD immediately after SOT, which holds only when
  the tile-part header is empty; a PLT marker sits between the two, so every
  tile was indexed as absent and the decode produced DC-shifted nothing —
  **99.6% of samples wrong** while OpenJPEG read the same bytes correctly. It
  walks the marker segments to SOD now, as `packets.go` already did. The gate
  never caught it because PLT was validated against OpenJPEG only, and the
  encoder was right the whole time: a defect on this side of the round trip is
  invisible to an external oracle by construction.

### Gate
- 239 checks. New: our own decoder reads our own PLT codestream, with and
  without precincts, against the source image rather than a PLT-free decode.

## [1.5.4] - 2026-08-19

### Added
- `HalfImage.Cost` and `FloatImage.Cost`, carrying the figures
  `DecodeConfigCost` returns, because those concrete types are the only entry
  points an EXR HTJ2K chunk ever reaches and a region gated on the
  `image.Image` path alone would leave them unchecked. Both paths are now gated
  for exactness and for skipping. Writing the checks measured the geometry: a
  code-block's influence is its band rectangle grown by the synthesis margin,
  about 64 samples at the lowest resolution of a five-level decode, so below
  roughly 256x256 nothing can be skipped and a skip assertion on a small
  fixture measures the image size rather than the code.

## [1.5.3] - 2026-08-19

### Fixed
- **`Config.DecodeArea` is implemented.** Declared, documented as "specifies a
  region to decode", and read by nothing; v1.5.2 made it refuse rather than
  mislead, and it now works. The samples are exactly the ones a full decode
  produces for that rectangle, the returned image is allocated for the region,
  and code-blocks the region cannot reach are not entropy-decoded: a 64x64
  region of a 256x256 image with 32x32 precincts decodes 5468 of 24913
  code-block bytes (22%). The skip geometry took two attempts — detail bands
  sit at half their resolution's grid and scale by one factor more than the LL
  band; treating them alike was 254 of 256 samples wrong in a corner while the
  middle of the image was fine.

### Added
- `DecodeConfigCost` and `DecodeCost`, so the saving a region buys is a
  measurement rather than a claim.

## [1.5.2] - 2026-08-19

### Fixed
- **`Config.DecodeArea` was ignored.** It was declared, documented as
  "specifies a region to decode", and referenced nowhere in the decoder, so a
  caller asking for a 32x16 region received the whole 64x32 image with no
  indication the request had been dropped — and would then read the wrong
  pixels out of a buffer sized for the answer it asked for. It returns an error
  until region decode is implemented.
- **`Config.ReduceResolution` returned wavelet-domain values as floats.** A
  reduced-resolution decode stops the inverse wavelet at an LL subband. For
  ordinary integer samples those are still samples, and the result is correct
  to within a count or two on a ramp. For a codestream carrying an NLT point
  transform they are what NLT maps back from rather than samples, and
  reinterpreting them gave values off by 175 on a ramp spanning 0 to 2 — with
  the dimensions correct, which is what made it look like it worked. The half
  path had refused this since it was measured there; the float path now refuses
  it too, and only where it applies.

Both refusals are gated, together with the integer case that must keep working,
so a guard that rejected everything would fail.

## [1.5.1] - 2026-08-19

Everything a codestream needs to be addressable — precincts, packet length
markers, the five progression orders — plus component subsampling and the read
direction of quality layers. The gate grew from 169 checks to 235 and now
reports no known gaps.

### Fixed
- **Explicit precinct partitions were ignored entirely.** `Scod` bit 0 declares
  a partition, which makes a resolution hold one packet per precinct instead of
  one packet in total. This library read every such codestream against a single
  maximal precinct, so from the second packet onward it parsed packet headers at
  the wrong offsets: 65114 of 65536 samples wrong against an OpenJPEG fixture.
  `ROADMAP.md` claimed `validate.sh` measured this every run; `validate.sh`
  contained no reference to precincts at all. Three things had to be right and
  each failed on its own — the partition anchored at zero in the resolution's
  coordinates with the band-space origin taken from the resolution origin, the
  code-block partition clipped to the precinct (B.7), and the coordinate walk of
  B.12.1.4 for PCRL and CPRL.
- **The five progression orders were one walk.** LRCP, RLCP, RPCL, PCRL and
  CPRL agree only when there is a single precinct, layer and component, which
  is all this library ever wrote, so nothing ever disagreed. PCRL and CPRL put
  position outside resolution, where precinct index *p* names a different region
  at every resolution; walking them by index decodes each against the wrong
  precinct.
- **Subsampled components landed in a corner of the image.** `XRsiz`/`YRsiz`
  above 1 put a component on a coarser grid, where one sample covers `XRsiz` by
  `YRsiz` of the reference grid (A.5.1). Every component was written to the
  output plane at its own index, so a half-resolution component filled a quarter
  of the plane and the rest stayed zero — 4091 of 4096 chroma samples wrong on a
  4:2:0 fixture, beside a full-resolution component that was exact.
- **The multiple component transform was applied to components that did not
  share a grid**, which the format forbids and which read past the end of the
  shorter plane.

### Added
- `Options.PrecinctSizes` writes an explicit precinct partition, and
  `PacketAddress.Precinct` now means something. `PacketIndex.Range` gives a
  packet's byte range in the codestream and `PacketIndex.PacketsForRegion`
  resolves an image rectangle to the packets covering it: a 64x64 viewport of a
  256x256 image is 7 of 85 packets and 2519 of 21127 bytes.
- `Options.WritePacketLengths` writes `PLT` in every tile-part header and `TLM`
  in the main header, and `BuildPacketIndex` uses them instead of walking the
  packets. `PacketIndex.IndexCost` reports what that saved: indexing a 128x128
  image reads 152 of 5486 bytes, a 512x512 image 788 of 85048 — the fraction
  falls as the image grows, because the cost follows the packet count rather
  than the data.
- `Options.ComponentSubsampling` writes subsampled components, by decimation
  rather than averaging, since the format specifies no filter and decimation is
  the one choice a decoder inverts exactly. 4:2:0, 4:2:2 and 4:1:1 are gated,
  tiled and lossy included.
- The read direction of quality layers is gated: each prefix of OpenJPEG's
  five-layer codestream improves this library's reconstruction — 1240, 883, 344,
  0, 0 — and every prefix yields the whole image rather than part of one.

### Removed
- The HT SPP/MRP encoder. It was never reachable from the live encoder and
  round-tripped only through this package's own decoder; handed to OpenJPH its
  output produced `ojph error 0x000300A1 ... Error decoding a codeblock`. Both
  halves shared one deviation from the standard, so it was deleted rather than
  left looking usable. A single cleanup pass is a conforming HT code-block, and
  quality layers already truncate at packet granularity.

## [1.5.0] - 2026-08-18

Part 1 output is now interoperable, which was the last path this library wrote
that nothing else could read. Both block coders emit conforming T2 packets and
the private tile container is gone.

### Changed
- **`Encode` without `HighThroughput` now emits conforming T2 packets** instead
  of a private tile container, so Part 1 output is readable by other
  implementations for the first time. Files written by earlier versions are not
  readable by this one, and vice versa. This is the reason for the minor bump:
  the exported API is unchanged, but an existing call behaves differently.
- Quality layers are real T2 layers rather than truncation points in a private
  table. A reference decoder reconstructs from a truncated prefix of our
  codestream, improving monotonically with each layer.

### Fixed
- **The coding-pass count in the packet header was the bit-plane count.** A Part
  1 code-block with n magnitude bit-planes contributes 3n-2 coding passes
  (D.3); we signalled n. Because the pass count only sizes the length field,
  OpenJPEG parsed our packets without error, ran its block decoder for n of the
  3n-2 passes, stopped early and produced wrong pixels — zero errors reported,
  nothing correct decoded.
- The zero-bit-plane count was computed with the HT bit-plane constant and
  applied to MQ blocks, discarding the real per-block magnitude count.
- **SOP and EPH packet markers were read as packet-header bits.** A decoder that
  reads through an SOP segment takes six bytes of marker as header and recovers
  nothing after it; 99.6% of samples came back wrong on any codestream using
  them. Both markers are now skipped where the coding style declares them.

### Added
- `scripts/validate.sh` grew from 118 to 169 external checks: Part 1 write
  against OpenJPEG across sizes, resolution counts, tile grids, colour, quality
  layers and all five progression orders; and SOP/EPH read fixtures.
- `ROADMAP.md`, listing what the format supports that this library does not yet,
  with the acceptance standard for each.

### Known limitations
- A codestream declaring more than one precinct per resolution is mis-read. The
  gate measures this and reports it as a gap rather than hiding it.
- Component subsampling is unverified against a reference.
- The HT encoder emits the cleanup pass only. Conformant, but it leaves no room
  for quality-layer truncation within a block.

## [1.4.1] - 2026-08-18

### Documentation
- The feature list contradicted the rest of the README: it advertised "full
  cleanup + refinement passes (SPP/MRP)" while the implementation-status table
  and the interoperability section both recorded that the encoder emits the
  cleanup pass only. Corrected to say what the code does — the encoder writes
  cleanup, the decoder reads cleanup, SPP and MRP.
- Tiling, interoperable output and the widened float range were implemented in
  1.4.0 but never listed as features. Added, with the guarantees each one
  actually carries.
- `HTJ2K_REQUIREMENTS.md` still described the pre-implementation state as
  current. Marked superseded, with the original assessment retained as the
  specification that was worked to.
- `CONTRIBUTING.md` now documents `scripts/validate.sh` and why a round-trip
  test is not sufficient evidence in this codebase.

## [1.4.0] - 2026-08-18

This release makes the library interoperable. Before it, no other implementation
could read what this encoder produced, and this decoder could not read anything
another implementation produced — in either direction, for every codec.

Every defect below shares one signature: the encoder and decoder deviated from
the standard in exactly the same way, so each was the other's only witness and
every round-trip test passed throughout. They were found by comparing against
OpenJPH and OpenJPEG, never by round-tripping. `scripts/validate.sh` now runs
those comparisons and fails the build on regression.

### Changed
- **`Encode` with `Options.HighThroughput` now emits conforming T2 packets**
  instead of a private tile container. Output written by earlier versions is
  unreadable by this one and vice versa. This is the reason for the minor
  version bump: the exported API is unchanged, but an existing call now behaves
  differently in a way callers must know about.
- `NumResolutions` is clamped, on the HighThroughput path only, to the levels
  the image can actually carry. A 16x16 image cannot supply six.
- Two guard bits are signalled in QCD. With none, Mb fell short of the U_q the
  HT coder produces and conforming decoders rejected the code-blocks outright.

- **Tiling was declared but never implemented.** `generateSIZ` wrote the tile
  grid into the SIZ marker while `generateTiles` emitted one tile-part holding
  the whole image, so a decoder partitioned by a grid the data did not follow.
  Subband coordinates now derive from absolute tile-component coordinates per
  ISO/IEC 15444-1 B.5, because two tiles of the same size split differently
  when their origins differ in parity.
- **The irreversible path signalled quantization it did not perform.** QCD
  carried Sqcd style 1 (scalar derived) with a five-byte segment holding
  `(100 - Quality) * 256`, which is neither an exponent nor a mantissa. Now
  style 2 with an explicit step size per subband, and the coefficients are
  actually quantized.
- **The float path computed in int32 and wrapped.** After the NLT Type 3 point
  transform a binary32 sample fills the int32 range; one 5/3 level then needs
  33 magnitude bits and the RCT pushes chrominance to 35. Both wrapped, and
  both wrapped invertibly, so round trips passed while OpenJPH decoded 877 of
  1024 samples differently. The transform chain is now 64-bit where the
  magnitude budget requires it.
- The magnitude budget was under-signalled in three places at once: QCD guard
  bits, the `Ccap^15` B_p field (a constant declaring at most 10 bit-planes for
  every file this library ever wrote), and a second independent copy of the QCD
  exponent rule in the packet-header path that disagreed with the first.
- The u-VLC never emitted the four-bit extension the standard reserves for
  u above 32, which 32-bit samples are the first content to reach.
- `Cnlt = 0xFFFF`, the "all components" form OpenJPH writes, was rejected as an
  out-of-range component index, so no OpenJPH float codestream could be read.

### Fixed
- **The 2D wavelet ran its separable passes in the wrong order**, rows-then-
  columns forward and columns-then-rows inverse. ISO/IEC 15444-1 F.3.8.1 fixes
  the inverse as HOR_SR then VER_SR, so the forward must be VER_SD then HOR_SD.
  Because the 5/3 lifting steps floor their intermediates the orders are not
  interchangeable — but they are exact inverses of each other, which is why the
  round trip never noticed.
- **Subband dimensions used ceil for all three detail bands.** A split of an
  odd-length signal yields ceil(n/2) lowpass and floor(n/2) highpass samples,
  and HL, LH and HH do not all take the same one. Images with an odd dimension
  were rejected outright by conforming decoders; even ones hid the defect.
- **The multi-level DWT drivers passed the shrunken level width as the row
  stride**, so from the second decomposition level they addressed the wrong
  memory.
- **The MQ decoder seeded only the uniform context.** ISO/IEC 15444-1 Table D.7
  requires three non-zero initial states (UNIFORM 46, RUN-LENGTH 3, ZC-0 4).
  The first decision of nearly every code-block is a run-length decision, so the
  arithmetic decoder desynchronised immediately.
- **The HT block coder was non-functional in both directions**, recovering
  99.5-100% of coefficients wrongly. Ported from the OpenJPEG and OpenJPH
  references: Scup packing, the VLC codeword-length mask, quad geometry, sample
  placement, MEL run coding, the magnitude reconstruction, and the initial-only
  u-coding rules that were being applied to every stripe.
- **Neither `Encode` nor `Decode` invoked the HT block coder at all.**
  `HighThroughput` set the COD style, wrote CAP and set Rsiz bit 14, then
  emitted Part 1 MQ data under all of it.
- `Rsiz` bit 14 was never set; `Pcap` used `0x00008000` where Part 15 is
  `0x00020000`; the CAP marker omitted its mandatory `Ccap` field; and the NLT
  segment was written short.
- The multiple component transform was signalled for 1- and 2-component images,
  which conforming decoders reject.
- Pooled HT decoders leaked a previous subband's coefficients into positions the
  cleanup pass leaves untouched.
- The tag-tree encoder lacked a `known` flag and set leaf values during coding
  rather than before it, corrupting every packet with more than one code-block.

### Added
- `scripts/validate.sh`: build, vet, `go test -race`, and interoperability
  checks against OpenJPH and OpenJPEG. Each external check runs a control first,
  so a broken oracle is distinguishable from a real failure.
- `internal/dwt` conformance tests comparing the forward transform against a
  literal transcription of Annex F and against coefficients extracted from
  OpenJPH codestreams.
- Golden fixtures decoding OpenJPH and OpenJPEG code-blocks to exact
  coefficients.

### Known limitations
- Part 1 (non-HighThroughput) encoding still writes the private tile container
  and is not interoperable. See the Interoperability section of the README.
- Component subsampling, precinct partitions, multiple quality layers and
  progression orders other than the default are covered only by this library's
  own tests. They are unverified, not known-good.
- The HT encoder emits the cleanup pass only. That is conformant, but leaves no
  room for quality-layer truncation; `EncodeWithRefinement` is not called by the
  live encode path.
- At zero decomposition levels `ojph_compress` signals Mb = 31 for a signed
  32-bit component and loses the sample 0xFFFFFFFF from its own file. This
  encoder measures the transformed coefficients rather than trusting the
  nominal rule, signals 32, and OpenJPH reads our file back exactly. The gate
  records this as a known gap against the reference, not a defect here.

## [1.3.0] - 2026-08-17

### Added
- `HalfImage`, `EncodeHalf`, `DecodeHalf` and `DecodeHalfConfig`: IEEE 754
  binary16 support, carried as the exact 16-bit patterns rather than widened to
  float32. Verified lossless across all 65536 bit patterns, including
  subnormals, negative zero, infinities and signalling NaN payloads. The names
  and shapes mirror the existing `FloatImage` / `EncodeFloat` / `DecodeFloat`
  family.

### Fixed
- **HighThroughput mode emitted non-conforming code-block dimensions.** The COD
  segment signalled `xcb'=ycb'=5`, i.e. 128x128 blocks, whose exponents sum to
  14. ISO/IEC 15444-1 Table A.18 requires `xcb + ycb <= 12`, so conforming
  decoders rejected the codestream outright — OpenJPEG with "Invalid cblkw/cblkh
  combination", and OpenJPH refuses to even produce such a stream. Code-block
  exponents are now clamped to the legal range.
- **The COD marker disagreed with the actual tile partition.** `generateCOD` and
  `encodeTile` derived the code-block size independently, so in HighThroughput
  mode the header advertised a size the payload did not use and any image larger
  than one code-block decoded to a blank frame. Both now share a single
  `codeBlockExponents`.
- **Parallel encoding data race** (remainder of the 1.2.0 fix): the worker read
  `T1.TruncationPoints()` *after* handing its `*T1` back to the pool, so another
  worker could already be encoding into that same `*T1`. The truncation points are
  now copied before `PutT1`. Besides the race, this could silently corrupt the
  layer boundaries of multi-layer (`NumLayers > 1`) codestreams.

### Added
- `TestEncodeParallelMatchesSequential` and `TestEncodeConcurrentStable`, which pin
  the parallel code-block encoder to the sequential one byte-for-byte and would
  catch any future use of pooled `T1` state after it has been released.
- Marker segments declaring a length shorter than their own header no longer
  panic the decoder with `makeslice: len out of range`. A truncated or hostile
  codestream now returns an error from every public decode entry point.

### Security
- **`ExtractPackets` and `BuildPacketIndex` allocated without bound.** The
  packet count is a product of header fields, capped only by a flat constant, so
  a 165-byte codestream could claim four million packet records and allocate
  125 MB building them -- about 800,000x amplification, reachable from
  go-openexr's progressive HTJ2K API. The count is now bounded by the
  codestream's own length: a packet occupies at least one byte on the wire, so a
  file cannot describe more packets than it has bytes. Measured on the same
  input: 125 MB -> 0.3 MB.
- The decode allocation limit is an absolute cap (`maxDecodedSamples`, about
  1 GiB of coefficients), not a ratio to the input length. A ratio cannot tell a
  hostile claim from a legitimately tiny encoding of a large flat image: they
  are the same shape. OpenJPEG compresses a 4096x4096 black image to 190 bytes
  losslessly at default settings — 88,301 samples per input byte — so any ratio
  low enough to constrain an attacker also rejects real files. Amplification
  within the cap is therefore bounded by absolute size rather than by ratio.
- **The decoder trusted header values it read from the file.** Values from SIZ,
  COD, COC, QCD, QCC, POC and NLT flowed straight into `make`, into slice
  indices and into divisions without a range check, so a corrupt or hostile
  codestream could panic the process or hang it. This is remotely triggerable
  through `go-openexr`, which routes any `.exr` using compression 10 or 11
  (HTJ2K) into `Decode`/`DecodeFloat`/`DecodeHalf`. Measured on a valid
  372-byte half codestream, flipping a single byte produced:
  - `makeslice: len out of range` — `XOsiz >= Xsiz` and `YOsiz >= Ysiz` made
    the width computation `Xsiz-XOsiz` wrap to about four billion, and
    `XTOsiz > XOsiz` made the tile bounds run backwards into a negative length.
  - `integer divide by zero` — a decomposition count of 250, or a code-block
    exponent of 251, made a shift wider than the word size evaluate to zero,
    and that zero was then a divisor.
  - Unbounded allocation and non-termination — a wrapped tile count became a
    multi-billion iteration loop bound, and a zero code-block dimension made
    the code-block walk `for cbx := 0; cbx*cbWidth < bandW; cbx++` never
    advance.

  Every header value is now range-checked against ISO/IEC 15444-1 before use,
  and every allocation is additionally bounded by what the input length can
  justify: the image area, the per-tile coefficient area and the tile count are
  all capped relative to the number of bytes actually supplied. Errors name the
  field and the limit. `Decode`, `DecodeConfig`, `DecodeFloat`,
  `DecodeFloatConfig`, `DecodeHalf`, `DecodeHalfConfig`, `DecodeMetadata`,
  `ExtractPackets`, `BuildPacketIndex` and `NewProgressiveDecoderFromCodestream`
  all return an error instead of panicking, hanging or over-allocating. The
  encoder is unchanged and produces byte-identical output.
- **JP2 box contents were allocated from the declared length.** A twelve-byte
  file could name a one-gigabyte box and have it committed up front; the reader
  now grows its buffer as bytes actually arrive.
- **A tile-part declaring `Psot = 0` looped forever** in `BuildPacketIndex`,
  and the SOD scan read past the end of the buffer when `Psot` exceeded the
  bytes present.

### Added
- `FuzzDecodeHalf` and `FuzzDecodeCodestream` with checked-in seed corpora
  under `testdata/fuzz`, covering the historical crashers, plus
  `TestDecodeCorruptedHalfNeverPanics`,
  `TestDecodeCorruptedRawCodestreamNeverPanics`,
  `TestDecodeCorruptedHalfBoundedAllocation` and
  `TestDecodeRejectsOutOfRangeHeaderFields`, which sweep every single-byte
  corruption and truncation of a real codestream through every decode entry
  point and assert no panic, no hang and a bounded allocation.

### Known limitations
- OpenJPH-based decoders (including OpenEXR 3.4+) still reject this library's
  HighThroughput output: the encoder writes a CAP marker but does not set Rsiz
  bit 14 in SIZ, so OpenJPH reports "this is not a JPH file". The code-block fix
  above is necessary but not sufficient for that interoperability.
- `opj_decompress` parses this library's codestreams after the code-block fix but
  does not recover coefficients from them, decoding to a single flat value.
  Reading back with this library is exact; cross-decoder interoperability is not
  yet established.
- `DecodeHalfConfig` rejects `ReduceResolution > 0`. A reduced-resolution decode
  stops the inverse wavelet at an LL subband, so the values are wavelet
  coefficients rather than samples and reinterpreting them as binary16 would
  produce silent garbage.

## [1.2.1] - 2026-02-28

### Fixed
- Generic fallback now detects alpha support from the colour model.

## [1.2.0] - 2026-02-28

### Added
- `EncodeFloat()` API for encoding `FloatImage` with 32-bit float components (bitwise lossless)
- NLT Type 3 marker (0xFF73) generation and parsing for float-to-integer reinterpretation
- 32-bit overflow-safe DWT (`Forward53_32bit` / `Inverse53_32bit`) using int64 intermediates
- 32-bit overflow-safe RCT (`ForwardRCT32` / `InverseRCT32`) for multi-component float images
- Per-component precision: encoder supports mixed bit depths per component (SIZ marker Ssiz)
- Multi-layer encoding with EBCOT truncation points (V2 tile data format)
- Quality layer limiting in decoder: `Config.QualityLayers` truncates code-block data at decode time
- Alpha channel preservation in encoder for RGBA, RGBA64, and generic image paths

### Fixed
- Parallel encoding data race: T1 encoded bytes are now copied before returning T1 to pool
- External JP2 tile data format validation prevents misparse of T2 packet data
- MinInt32 edge case in T1 SetData
- Progressive decoder packet decoding: fed packet data is now decoded into tile coefficients
- Alpha silently dropped during encoding (was hardcoded to 3 components)

### Removed
- Unused HTJ2K decoder scaffolding (MEL decoder methods, VLC helpers, lookup tables)
- Unused struct fields and test helpers flagged by staticcheck

## [1.1.0] - 2026-02-27

### Added
- `ProgressiveDecoder` API for incremental decoding: `NewProgressiveDecoder`, `FeedPacket`, `Reconstruct`
- `NewProgressiveDecoderFromCodestream` convenience constructor
- `FloatImage` type for HDR float precision through the decode pipeline
- `DecodeFloat` / `DecodeFloatConfig` for float-valued image output
- `ExtractPackets` / `BuildPacketIndex` for server-side progressive streaming
- HTJ2K cleanup pass with SPP/MRP refinement support
- Quality layer limiting via `Config.QualityLayers`
- Resolution reduction via `Config.ReduceResolution`

### Fixed
- JP2 boxes with length=0 (extends to EOF) now parsed correctly

## [1.0.0] - 2026-01-11

### Added
- Pure Go implementation of JPEG 2000 codec (ISO/IEC 15444-1)
- HTJ2K (High-Throughput JPEG 2000) encoding and decoding support (ISO/IEC 15444-15)
- Support for JP2 container format and raw J2K codestreams
- Discrete Wavelet Transform (DWT) with 5-3 reversible and 9-7 irreversible filters
- EBCOT Tier-1 and Tier-2 encoding/decoding
- MQ arithmetic coder
- Multi-component transform (MCT) for RGB/YCbCr conversion
- Multiple resolution levels and quality layers
- Lossless and lossy compression modes
- Full colorspace support (all 19 ISO/IEC 15444-1 colorspaces)
- Integration with Go's `image` package (`image.Image` interface)
- Parallel tile encoding for improved performance
- Optimized T1 encoder with LUT-based context calculation
- Fuzz testing for decoder, codestream parser, and entropy coding
- CODE_OF_CONDUCT.md, CONTRIBUTING.md, SECURITY.md documentation

### Performance
- LUT-based significance context calculation
- Object pooling for reduced allocations
- Inline MQ coder operations
- Parallel tile processing support
