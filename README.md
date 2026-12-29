# go-jpeg2000

[![Go Reference](https://pkg.go.dev/badge/github.com/mrjoshuak/go-jpeg2000.svg)](https://pkg.go.dev/github.com/mrjoshuak/go-jpeg2000)
[![Go Report Card](https://goreportcard.com/badge/github.com/mrjoshuak/go-jpeg2000)](https://goreportcard.com/report/github.com/mrjoshuak/go-jpeg2000)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)

A pure Go implementation of the JPEG 2000 image codec (ISO/IEC 15444-1) with HTJ2K support (ISO/IEC 15444-15), verified interoperable with the reference implementations in both directions.

## Overview

**At the settings its gate measures, every lossless codestream this library
writes is decoded to the exact source samples by each reference that reads its
kind, and every lossless one they write is decoded to the exact source samples
by this library.** OpenJPEG reads Part 1 and integer HTJ2K; OpenJPH reads
HTJ2K, float included. Those settings span 8- and 16-bit integer and binary32
float, one and three components, tiled and untiled, across resolution levels
and quality layers. An irreversible 9/7 file is lossy and is held to its own
markers instead: OpenJPEG and OpenJPH decode this library's inside the error
the file's step sizes allow, and this library decodes theirs to within one
count of their own decode on the files the gate writes: OpenJPH's to 16 bits,
OpenJPEG's to 12 (above that OpenJPEG's own decode is counts from its source,
and a file is held to the source). In CI, `scripts/validate.sh` checks this against
those two implementations and fails the build on any regression.

[CAPABILITIES.md](CAPABILITIES.md) has one row for each capability measured,
of the format and of the two reference implementations. Most of what this
library does not implement it refuses with an error that names the feature;
what it is known to get wrong without an error is a numbered defect in
[DEFECTS.md](DEFECTS.md), with its state: open, fixed and in which release,
refused or held.
[POLICY.md](POLICY.md) says what the library holds itself to and where to
check each part of it.

No cgo, no `unsafe`, no `//go:linkname` and no assembly: the gate fails on
any of the first three outside a test file, and on an assembly file or a
prebuilt object anywhere. The codec, both wavelets, the MQ arithmetic coder,
the HT block coder and the packet layer are all Go.

Interoperability is the point of the project, because it is the one claim a
round-trip test cannot make. See [Interoperability](#interoperability) for
what has been measured, and [ROADMAP.md](ROADMAP.md) for what has not.

## Features

- **Pure Go**: no cgo, no `unsafe` and no assembly. CI runs the tests on Linux, macOS and Windows and for linux/386, where an `int` is 32 bits, and the gate on linux/amd64 and linux/arm64; no 32-bit arm target is run <!-- printed-by: scripts/validate.sh, .github/workflows/ci.yml -->
- **Format Support**: JP2 file format and raw J2K codestream <!-- held-by: TestEncode_JP2Format, TestEncode_J2KFormat -->
- **HTJ2K Support**: High-Throughput JPEG 2000 (ISO/IEC 15444-15). The encoder emits the cleanup pass and the decoder reads it; a code-block that carries refinement passes as well is refused by name <!-- held-by: TestHTRefinementPassesAreRefused -->
- **Interoperable Output**: Lossless HTJ2K codestreams are decoded bit-exactly by OpenJPH, and OpenJPH's and OpenJPEG's lossless codestreams are decoded bit-exactly by this library. Verified by `scripts/validate.sh` against both reference implementations on every release <!-- printed-by: scripts/validate.sh -->
- **Tiling**: `Options.TileSize` partitions the image into independently coded tiles, with subband geometry derived from absolute tile coordinates (ISO/IEC 15444-1 B.5) so tiles at any origin split correctly <!-- held-by: TestTiledRoundTripExact, TestTileGeometryHandWorkedOffsetTile -->
- **Progressive Decode**: Incremental decoding via `ProgressiveDecoder` — feed packets as they arrive, reconstruct at any point <!-- held-by: TestProgressiveDecoder_IncrementalQuality, TestProgressiveDecoder_FullFeed -->
- **Float Image Output**: `FloatImage` type preserves HDR float precision through the decode pipeline <!-- held-by: TestFullLosslessFloatDecodeIsExact -->
- **Packet Extraction**: `ExtractPackets` / `BuildPacketIndex` for server-side progressive streaming <!-- held-by: TestExtractPackets_MatchesIndex -->
- **Lossless & Lossy**: Reversible 5/3 and irreversible 9/7, both verified against the reference implementations <!-- printed-by: scripts/validate.sh -->
- **Colorspace Conversion**: `Decode` converts e-sYCC, e-sRGB, YCbCr(2), YCbCr(3), both YPbPr forms, CMY and bi-level to sRGB as their standards define (YCbCr(3) and the YPbPr forms keep the transfer curve of their ITU-R texts, which is not sRGB's), and sYCC at other depths than 8 bits; returns an 8-bit sYCC file as its planes in an `*image.YCbCr` and 8-bit CMYK as `*image.CMYK`; and applies a JP2 file's palette and channel definition boxes. In a JPH or JPX file it also converts YCbCr given by the code points of ITU-T H.273 to RGB. It refuses by name the colorspaces it cannot convert rightly: YCbCr(1), PhotoYCC, YCCK, CIELab, CIEJab and ROMM-RGB. sYCC and CMYK are held to OpenJPEG's decode, the others to their standards' own figures. See [Colorspace Support](#colorspace-support) <!-- held-by: TestSYCCDecodeMatchesOpenJPEG, TestDecodeReturnsAnSYCCFileAsItsPlanes, TestESYCCIsConvertedAsPIMA7667AnnexBDefines, TestESRGBIsConvertedAsPIMA7667Defines, TestVideoRangeIsConvertedAsTheITURTextsDefine, TestBilevelZeroIsDecodedWithTheStandardsPolarity, TestCMYKDecodesAsImageCMYK, TestColorMethodsOfJPHAndJPX, TestPaletteIsApplied, TestChannelDefinitionOrderIsApplied, TestColorspacesWithoutAReadableDefinitionAreRefusedByName -->
- **32-bit Float Encoding**: `EncodeFloat` preserves IEEE 754 float32 values via NLT Type 3 markers (bitwise lossless), including infinities, NaN payloads, denormals and both zeros. The transform chain widens to 64 bits where the magnitude budget requires it, since a binary32 pattern fills the int32 range after the point transform <!-- held-by: TestFloatRoundTripHostileContent, TestEncodeFloatNaN, TestFloatSignalsWideMagnitudeBudget -->
- **Precision**: integer samples decode exactly at every depth measured up to 24 bits (1, 4, 8, 10, 12, 16 and 24, signed and unsigned), and so does 32-bit float. Integer samples of 25 to 31 bits are refused by `DecodeFloat`, which cannot hold them exactly, and scaled to 16 bits by `Decode`; integer samples of 32 to 38 bits are refused by every decode. Encoding takes 8- and 16-bit unsigned samples (rescaled to 1 to 16 bits by `Options.Precision`), 1- to 16-bit signed, and 16- and 32-bit float <!-- held-by: TestSamplesDeeperThan24BitsAreRefusedAsFloat32, TestSamplesTooDeepAreRefused, TestPrecisionScalesBackWhatDecodeScaledUp, TestEncodeInt16DeclaresItsBitDepth, TestEncodeHalfAllPatterns --> <!-- printed-by: scripts/capabilities.py -->
- **Auto-registration**: Registers with Go's `image` package for transparent decode <!-- held-by: TestImageDecode_JP2Registration, TestImageDecode_J2KRegistration -->

## Installation

```bash
go get github.com/mrjoshuak/go-jpeg2000
```

## Test a release before it is one

A candidate, `vX.Y.Z-rc.N`, is a release offered for testing, and the release is that same commit
with nothing added. `@beta` names the newest beta or candidate, in `go get` as in this job's last
line. Run in your module, it tests against each candidate you do not use, on a copy of your
`go.mod`, and fails if a test does. While a release is in beta, the flag `-beta` picks its tags up.

```yaml
on: {schedule: [{cron: "17 6 * * *"}]}
jobs:
  candidate:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - {uses: actions/setup-go@v5, with: {go-version: stable}}
      - run: go run github.com/mrjoshuak/go-jpeg2000/cmd/candidate@beta
```

## Usage

### Decoding

```go
package main

import (
    "image"
    "os"

    _ "github.com/mrjoshuak/go-jpeg2000" // Register format
)

func main() {
    file, _ := os.Open("image.jp2")
    defer file.Close()

    img, _, err := image.Decode(file)
    if err != nil {
        panic(err)
    }
    _ = img // use it
}
```

A well-formed file that uses a part of the standard this decoder does not
implement is refused with an error that names the feature and wraps
`ErrUnsupportedFeature`. It is never decoded to something else:

<!-- checkdocs: fragment file io.Reader -->
```go
img, err := jpeg2000.Decode(file)
if errors.Is(err, jpeg2000.ErrUnsupportedFeature) {
    // err says which feature, for example
    // "jpeg2000: PPM (packet headers packed into the main header) is not supported"
}
```

`DecodeMetadata` reads the header of such a file too, unless the header does
not describe the image, as with a multiple component transform.

A codestream cut short, one that ends before its own markers say, is refused
with an error that wraps `ErrTruncated`, and so is a file with no bytes in it.
Where the `io.Reader` itself fails in the first bytes, its own error comes
back. A truncation the standard allows, with
the tile-part lengths saying what remains, decodes. To get what a cut file
holds, ask for it, for one decode or for the program (which `image.Decode`,
`image.DecodeConfig` and `DecodeMetadata` follow, with no report):

<!-- checkdocs: fragment file io.Reader -->
```go
var report jpeg2000.Report
img, err := jpeg2000.DecodeConfig(file, &jpeg2000.Config{Tolerance: jpeg2000.Tolerant, Report: &report})
// report.Tolerated lists what was missing.

jpeg2000.SetDefaultTolerance(jpeg2000.Tolerant)
```

A tolerant decode keeps whole contributions of a cut packet and drops the one
the cut falls in, as OpenJPH's resilient mode does. `Tolerance: jpeg2000.Strict`
refuses whatever the default.

### Encoding

```go
package main

import (
    "image"
    "os"

    "github.com/mrjoshuak/go-jpeg2000"
)

func main() {
    img := image.NewRGBA(image.Rect(0, 0, 640, 480)) // or any image.Image

    file, _ := os.Create("output.jp2")
    defer file.Close()

    opts := jpeg2000.DefaultOptions()
    opts.Lossless = true

    err := jpeg2000.Encode(file, img, opts)
    if err != nil {
        panic(err)
    }
}
```

### Reading Metadata

<!-- checkdocs: fragment -->
```go
file, _ := os.Open("image.jp2")
meta, err := jpeg2000.DecodeMetadata(file)
if err != nil {
    panic(err)
}

fmt.Printf("Size: %dx%d\n", meta.Width, meta.Height)
fmt.Printf("Components: %d\n", meta.NumComponents)
fmt.Printf("ColorSpace: %v\n", meta.ColorSpace)
fmt.Printf("Tiles: %dx%d\n", meta.NumTilesX, meta.NumTilesY)
```

`Metadata` also has the ICC profile (`ICCProfile`) and, for a JPH or JPX file
that gives its color by the code points of ITU-T H.273, those (`CodePoints`),
with whether `Decode` converts the samples to RGB
(`CodePoints.Converted`). <!-- held-by: TestColorMethodsOfJPHAndJPX, TestCodePointsAreAppliedToTheChannels -->

### Signed 16-bit Samples

<!-- checkdocs: fragment file io.Writer, file2 io.Reader, huSamples []int16 -->
```go
// image.Image is unsigned; Int16Image carries signed samples as they are,
// e.g. CT in Hounsfield units (DICOM PixelRepresentation 1).
img := &jpeg2000.Int16Image{
    Width:      736,
    Height:     736,
    Components: [][]int16{huSamples}, // row-major, one slice per component
}

opts := jpeg2000.DefaultOptions()
opts.Format = jpeg2000.FormatJ2K
opts.HighThroughput = true

err := jpeg2000.EncodeInt16(file, img, opts) // always lossless; SIZ Ssiz = 0x8F
// For 12- or 13-bit CT, set img.BitDepth: SIZ then declares that depth, and a
// sample outside its signed range is an error.

decoded, err := jpeg2000.DecodeInt16(file2) // refuses unsigned, >16-bit and float data
```

`Decode` returns an `image.Image`, whose types are unsigned, so it refuses a
signed component; `DecodeInt16` returns its samples.

### Float Encoding (32-bit HDR)

<!-- checkdocs: fragment file io.Writer, width, height int, rChannel, gChannel, bChannel []float32 -->
```go
// Encode float32 data with bitwise-lossless preservation
floatImg := &jpeg2000.FloatImage{
    Width:      width,
    Height:     height,
    Components: [][]float32{rChannel, gChannel, bChannel},
    BitDepth:   32,
    Signed:     true,
}

opts := jpeg2000.DefaultOptions()
opts.Format = jpeg2000.FormatJ2K

err := jpeg2000.EncodeFloat(file, floatImg, opts)
```

Float encoding uses NLT Type 3 markers to reinterpret IEEE 754 float32 bits as int32 with a sign-magnitude transform, preserving all values including NaN, Inf, and -0.0.

### Float Decoding (HDR)

<!-- checkdocs: fragment file io.Reader -->
```go
// Preserve float precision through the decode pipeline
floatImg, err := jpeg2000.DecodeFloat(file)
// floatImg.Components[0] is []float32 for the first component (e.g. R)
// floatImg.Components[1] is []float32 for G, etc.

// With config options
cfg := &jpeg2000.Config{ReduceResolution: 2}
floatImg, err = jpeg2000.DecodeFloatConfig(file, cfg)
```

### Progressive Decoding

<!-- checkdocs: fragment codestreamBytes []byte, packets []jpeg2000.Packet -->
```go
// Parse the codestream header, then feed packets incrementally
decoder, err := jpeg2000.NewProgressiveDecoderFromCodestream(codestreamBytes)

// Feed packets as they arrive (any order)
for _, pkt := range packets {
    decoder.FeedPacket(pkt)
}

// Reconstruct the best image from data received so far
floatImg, err := decoder.Reconstruct()

// Check progress
fmt.Printf("Received %d packets, complete: %v\n",
    len(decoder.ReceivedPackets()), decoder.Complete())
```

The progressive decoder returns a `FloatImage`, and refuses what `DecodeFloat`
refuses as unsupported. It also refuses four things `DecodeFloat` reads:
subsampled components, coefficients wider than 32 bits (which lossless 32-bit
floating-point samples have), more than 256 components or 65,536 precincts in
a resolution, and samples deeper than 24 bits under an NLT point transform.
It reconstructs integer samples: a codestream carrying an NLT point transform
comes back as the integers that transform maps from, not as the
floating-point values `DecodeFloat` returns. `Reconstruct` refuses a damaged
HT code-block even under `SetDefaultTolerance(Tolerant)`.

### Packet Extraction (Server-Side)

<!-- checkdocs: fragment codestream []byte, addr jpeg2000.PacketAddress -->
```go
// Extract all packets from an encoded codestream
packets, err := jpeg2000.ExtractPackets(codestream)

// Or build an index, which copies a packet only when asked for it
index, err := jpeg2000.BuildPacketIndex(codestream)
pkt, err := index.GetPacket(addr)
addrs := index.AllAddresses()
```

### Encoding Options

<!-- checkdocs: fragment -->
```go
opts := &jpeg2000.Options{
    Format:           jpeg2000.FormatJP2,      // or FormatJ2K
    Lossless:         true,                     // Use 5-3 reversible wavelet
    Quality:          75,                       // 1-100, for lossy mode
    NumResolutions:   6,                        // Decomposition levels + 1
    NumLayers:        1,                        // Quality layers
    ProgressionOrder: jpeg2000.LRCP,           // Packet ordering
    CodeBlockSize:    image.Point{6, 6},       // 64x64 code blocks
    TileSize:         image.Point{512, 512},   // Tile dimensions
    ColorSpace:       jpeg2000.ColorSpaceSRGB, // Output colorspace
    Precision:        12,                       // Override bit depth (1-16)
    EnableSOP:        true,                     // Start of packet markers
    EnableEPH:        true,                     // End of packet header markers
    Comment:          "Created with go-jpeg2000",
}
```

Resolution-progressive HTJ2K with tile-parts the main header can locate, as
DICOM's HTJ2K Lossless RPCL transfer syntax (1.2.840.10008.1.2.4.202) asks:

<!-- checkdocs: fragment -->
```go
opts := jpeg2000.DefaultOptions()
opts.Format = jpeg2000.FormatJ2K
opts.Lossless = true
opts.HighThroughput = true
opts.ProgressionOrder = jpeg2000.RPCL
opts.NumResolutions = 5                        // 736 / 2^4 = 46, at most 64
opts.HTBlockWidth, opts.HTBlockHeight = 64, 64
opts.WritePacketLengths = true                 // TLM in the main header, PLT per tile-part
// or opts.WriteTilePartLengths = true for TLM alone
opts.TilePartsPerResolution = true             // one tile-part per resolution
```

With one tile, the codestream up to the end of tile-part k decodes to the whole
image at resolution k. With several tiles the tile-parts are written tile by
tile, so that holds for each tile and not for a prefix of the file.

## Colorspace Support

The enumerated colorspaces this library knows in a JP2 file. Part 1 defines
three of them (16, 17 and 18); the rest are Part 2's. `Decode` converts a
colorspace to sRGB where its defining standard gives a conversion this
library can be held to, and refuses by name the ones it cannot.
[CAPABILITIES.md](CAPABILITIES.md), "The JP2 file format", has the
measurement behind each row.

| enumcs | Colorspace  | API Constant         | Description                          | `Decode`                         |
| ------ | ----------- | -------------------- | ------------------------------------ | -------------------------------- |
| 0      | Bi-level    | `ColorSpaceBilevel`  | One bit, 0 is white                  | converted                        |
| 1      | YCbCr(1)    | `ColorSpaceYCbCr1`   | Video YCbCr (ITU-R BT.709 primaries) | refused                          |
| 3      | YCbCr(2)    | `ColorSpaceYCbCr2`   | ITU-R BT.601-5, full range           | converted                        |
| 4      | YCbCr(3)    | `ColorSpaceYCbCr3`   | ITU-R BT.601-5, video range          | converted at 8 and 10 bits       |
| 9      | PhotoYCC    | `ColorSpacePhotoYCC` | Kodak Photo CD                       | refused                          |
| 11     | CMY         | `ColorSpaceCMY`      | Cyan, magenta, yellow                | converted                        |
| 12     | CMYK        | `ColorSpaceCMYK`     | CMY and black                        | `*image.CMYK` at 8 bits          |
| 13     | YCCK        | `ColorSpaceYCCK`     | YCbCr(2) and black                   | refused                          |
| 14     | CIELab      | `ColorSpaceCIELab`   | CIE L\*a\*b\*                        | refused                          |
| 15     | Bi-level(2) | `ColorSpaceBilevel`  | One bit, 1 is white                  | as stored                        |
| 16     | sRGB        | `ColorSpaceSRGB`     | Standard RGB (IEC 61966-2-1)         | as stored                        |
| 17     | Grayscale   | `ColorSpaceGray`     | Single component gray                | as stored                        |
| 18     | sYCC        | `ColorSpaceSYCC`     | sRGB-based YCbCr                     | planes at 8 bits, else converted |
| 19     | CIEJab      | `ColorSpaceCIEJab`   | CIECAM97s J\*a\*b\* (CIE 131)        | refused                          |
| 20     | e-sRGB      | `ColorSpaceESRGB`    | Extended sRGB (PIMA 7667)            | converted at 10, 12 and 16 bits  |
| 21     | ROMM-RGB    | `ColorSpaceROMMRGB`  | ProPhoto RGB (ISO 22028-2)           | refused                          |
| 22     | YPbPr(60)   | `ColorSpaceYPbPr60`  | HD video 1125/60 (ITU-R BT.709-3)    | converted at 8 and 10 bits       |
| 23     | YPbPr(50)   | `ColorSpaceYPbPr50`  | HD video 1250/50 (ITU-R BT.709-3)    | converted at 8 bits              |
| 24     | e-sYCC      | `ColorSpaceEYCC`     | Extended sYCC (PIMA 7667)            | converted                        |
| 25     | scRGB       | `ColorSpaceUnknown`  | Extended RGB (IEC 61966-2-2)         | refused                          |
| 26     | scRGB gray  | `ColorSpaceUnknown`  | Extended gray (IEC 61966-2-2)        | refused                          |

A file may give its color without a number. The method of its color
specification box says how, and the file's brand which methods are read:

| Method | Color given by                 | Brands        | `Metadata`   | `Decode`                                 |
| ------ | ------------------------------ | ------------- | ------------ | ---------------------------------------- |
| 2      | A restricted ICC profile       | jp2, jph, jpx | `ICCProfile` | as stored                                |
| 3      | Any ICC profile                | jph, jpx      | `ICCProfile` | as stored                                |
| 5      | The code points of ITU-T H.273 | jph, jpx      | `CodePoints` | converted for matrix 1, 4, 5, 6, 7 and 9 |

The first box of a method read for the brand is the one used. A box of any
other method is ignored. <!-- held-by: TestColorMethodsOfJPHAndJPX, TestAColorSpecificationOfAnotherMethodIsIgnored -->

### Colorspace Handling

- **Conversion**: `Decode` returns sRGB for the rows marked converted, and an error that names the colorspace for the rows marked refused. An sYCC file of 8-bit planes is not converted: it comes back as an `*image.YCbCr` of them, or an `*image.NYCbCrA` where it has an alpha channel. A file that names no colorspace, as a codestream with no file around it names none, is read by the shape of its components: three of one size are red, green and blue, and exactly three of which the second and third are subsampled alike under a first that is not are read as a file labeled sYCC is; `Metadata.ColorSpace` is `ColorSpaceUnspecified` for both. YCbCr given by H.273 code points is converted where the image has three color components of 8 bits or more, to full-range RGB in the primaries and transfer characteristics the file names, not to sRGB; `Metadata.CodePoints.Converted` says whether it is. `DecodeFloat` and the other planar decodes return the components as stored, for every row <!-- held-by: TestMatchOpenJPEGListIsExact, TestDecodeReturnsAnSYCCFileAsItsPlanes, TestACodestreamOfLumaAndChromaIsReadAsSYCC, TestWhatIsNotLumaAndChromaWithNoLabelIsReadAsBefore, TestColorspacesWithoutAReadableDefinitionAreRefusedByName, TestColorMethodsOfJPHAndJPX, TestCodePointsAreAppliedToTheChannels -->
- **Matching OpenJPEG**: `Config.MatchOpenJPEG` has `DecodeConfig` do with color what `opj_decompress` 2.5.4 does where that differs: an sYCC file as RGB with OpenJPEG's coefficients, and so a file with no label that is read as sYCC; e-sYCC converted with sYCC's matrix; and the stored samples for the colorspaces OpenJPEG does not convert. A color specification box of method 3 or 5 is ignored, as OpenJPEG ignores it, and a file left with no label by that is read by the shape of its components. Luma with color differences at 4:2:2 or 4:2:0 is converted as sYCC whatever colorspace the file names, each pixel with the color difference OpenJPEG pairs it with. Of a lossless file the samples are what OpenJPEG's source computes as it is written; a build of OpenJPEG may cut a sample one count the other way where its exact value is within the rounding error of the cut, and e-sYCC deeper than 20 bits by more. A reduced 4:2:0 decode in which OpenJPEG reads color differences it does not have, and channels of 31 bits, are refused by name; the option's comment lists what else it does not match. It changes nothing for CIELab, CMYK or YCCK <!-- held-by: TestMatchOpenJPEGListIsExact, TestEveryReaderGivesAnSYCCFileOneVerdict, TestMatchOpenJPEGConvertsESYCCAsOpenJPEGDoes, TestMatchOpenJPEGReadsAFileWhoseColorBoxItIgnoresByItsShape, TestColorMethodsOfJPHAndJPX, TestMatchOpenJPEGReadsLumaAndChromaAsSYCCWhateverTheLabel, TestMatchOpenJPEGPairsAsOpenJPEGsLoopsDo, TestMatchOpenJPEGConvertsWithOpenJPEGsArithmetic, TestMatchOpenJPEGRefusesAReductionOpenJPEGReadsPastItsChromaFor, TestMatchOpenJPEGRefusesChannelsDeeperThanOpenJPEGsIntHolds, TestTheRoundingOfOpenJPEGsConversionsReachesThisFar -->
- **Writing**: `Options.ColorSpace` labels the file and does not convert the samples, and `Encode` refuses a label that `Decode` would refuse for that image. It decides the color transform, in a raw codestream too: the transform is applied with no label and under the RGB colorspaces, and left out under every other; `Options.DisableColorTransform` leaves it out of any encode. An `image.YCbCr` says what its samples are by its type: in a JP2 file its planes are stored under `ColorSpaceSYCC` or no label, the RGB of its colors under `ColorSpaceSRGB`, and any other label is refused. `ColorSpaceSYCC` writes 18 and `ColorSpaceBilevel` writes 15. Only 16, 17 and 18 are Part 1's, and the file's brand is `jp2` whichever is written <!-- held-by: TestEncodeRefusesTheLabelsDecodeRefuses, TestEveryColorSpaceIsOnOneSideOfTheColorTransform, TestDisableColorTransformInEveryEncoder, TestEncodeRefusesAnImageYCbCrUnderAnyOtherLabel, TestColorSpaceOptionWritesTheStandardsEnumeration, TestEveryJP2FileIsOfTheJP2Brand -->
- **OpenJPEG Compatible**: API values 0-5 match OpenJPEG's `OPJ_COLOR_SPACE` enum <!-- held-by: TestColorSpacesAreOpenJPEGsEnumeration -->
- **`ColorSpaceUnspecified` (0)**: Returned for raw J2K codestreams without JP2 container, and for a file with no color specification box of a method its brand may have and this library reads <!-- held-by: TestDecodeMetadata_ColorSpaceUnspecifiedVsUnknown, TestAColorSpecificationOfAnotherMethodIsIgnored, TestColorMethodsOfJPHAndJPX -->
- **`ColorSpaceUnknown` (-1)**: Returned for unrecognized enumcs values, and for a file whose color is given by an ICC profile (`Metadata.ICCProfile`) or by H.273 code points (`Metadata.CodePoints`), whether or not `Decode` converts it <!-- held-by: TestDecodeMetadata_ColorSpaceUnspecifiedVsUnknown, TestAnICCProfiledFileIsOfUnknownColorSpace, TestColorMethodsOfJPHAndJPX -->

### Color Conversion Details

What each conversion follows and what it is held to. OpenJPEG converts sYCC
and CMYK as here, so only those two have an outside implementation to compare
with:

| Colorspace        | Converted as                                            | Held to                        |
| ----------------- | ------------------------------------------------------- | ------------------------------ |
| sYCC              | IEC 61966-2-1 Amd 1 Annex F: BT.601, full range         | OpenJPEG's decode, within 1    |
| e-sYCC, e-sRGB    | PIMA 7667:2001                                          | The standard's own figures     |
| YCbCr(2)          | ITU-R BT.601-5's matrix, at T.801's full range          | The inverse of its equations   |
| YCbCr(3), YPbPr   | ITU-R BT.601-5 and BT.709-3 Part I, video range         | The inverse of their equations |
| H.273 code points | ITU-T H.273 8.3, by its KR and KB, full or narrow range | The standard's equations       |
| CMY               | The complement of each sample                           | The definition                 |
| CMYK              | Not converted: returned as `*image.CMYK`                | OpenJPEG's RGB of it, within 1 |
| Bi-level (0)      | 0 as white                                              | ISO/IEC 15444-2 Table M.25     |

## JPEG 2000 Profiles

Profile constants (the Rsiz field). `Options.Profile` is written only on a file
that meets every limit of the profile that the image and the options show, and
`Encode` refuses the rest with an error that names the limit. The cinema
profiles but `ProfileCinemaSLTE`, and `ProfilePart2`, are always refused, and
a color image can carry Profile-0 and Profile-1 only: the others want a
tile-part for each component, which this encoder does not write. An HT file
and half or float samples take no profile. Bit rates are not checked, since they depend on a frame rate
`Encode` is not given. Reading reports the number in `Metadata.Profile`. There
is no constant for the reversible IMF and broadcast profiles, and main level
and sublevel have to be added to the value by hand:

| Profile          | Constant                 | Description                 |
| ---------------- | ------------------------ | --------------------------- |
| None             | `ProfileNone`            | No restrictions             |
| Cinema 2K        | `ProfileCinema2K`        | 2K Digital Cinema           |
| Cinema 4K        | `ProfileCinema4K`        | 4K Digital Cinema           |
| Cinema S2K       | `ProfileCinemaS2K`       | 2K Scalable Cinema          |
| Cinema S4K       | `ProfileCinemaS4K`       | 4K Scalable Cinema          |
| Cinema SLTE      | `ProfileCinemaSLTE`      | Long-term storage           |
| Broadcast Single | `ProfileBroadcastSingle` | Single-tile broadcast       |
| Broadcast Multi  | `ProfileBroadcastMulti`  | Multi-tile broadcast        |
| IMF 2K/4K/8K     | `ProfileIMF2K/4K/8K`     | Interoperable Master Format |

## Progression Orders

| Order | Constant | Description                         |
| ----- | -------- | ----------------------------------- |
| LRCP  | `LRCP`   | Layer-Resolution-Component-Position |
| RLCP  | `RLCP`   | Resolution-Layer-Component-Position |
| RPCL  | `RPCL`   | Resolution-Position-Component-Layer |
| PCRL  | `PCRL`   | Position-Component-Resolution-Layer |
| CPRL  | `CPRL`   | Component-Position-Resolution-Layer |

## Architecture

```
jpeg2000/
├── jpeg2000.go          # Public API, types, image registration
├── decoder.go           # JP2/J2K decoding, colorspace detection
├── encoder.go           # JP2/J2K encoding (integer + float32)
├── nlt.go               # Non-Linearity Transform (NLT Type 3 for float)
├── colorspace.go        # Color conversion functions
├── floatimage.go        # FloatImage type for HDR output
├── progressive.go       # ProgressiveDecoder for incremental decode
├── packets.go           # Packet extraction and indexing
└── internal/
    ├── box/             # JP2 file format box handling
    ├── codestream/      # J2K codestream marker parsing
    ├── dwt/             # Discrete Wavelet Transform (5-3, 9-7)
    ├── entropy/         # MQ coder, EBCOT tier-1, HTJ2K cleanup pass
    ├── mct/             # Multi-Component Transform (RCT, ICT)
    └── tcd/             # Tile geometry, dequantization and inverse transform for the decoder
```

## Interoperability

Interoperability is what this library is for, and it is the one property a
round-trip test cannot establish. Until v1.4.0 every codec test here passed
while nothing else could read the output and nothing else's output could be
read: encoder and decoder shared conventions no other implementation uses, so
each was the other's only witness. What follows is therefore stated in terms of
what an *external* decoder was measured doing, not in terms of test coverage.

`scripts/validate.sh` runs these checks against separately installed reference
tools and fails the build if any regresses.

| Direction                              | Status                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| HTJ2K write (`Options.HighThroughput`) | **Conforming.** OpenJPH decodes our codestreams to the exact source samples: 17-200 px, 1-6 resolution levels, tiled and untiled, 8/16-bit integer, binary32 float, 1 and 3 components, reversible 5/3; and irreversible 9/7 inside the error each file's own step sizes allow, tiled and untiled, exactly at Quality 100 on 8-bit gray and 8-bit RGB                                                                                                                                                                                                                                                                                                                                                                     |
| HTJ2K read                             | **Conforming.** We decode OpenJPH's codestreams exactly, 0-5 decomposition levels, tiled and untiled, integer and float; its irreversible ones to within one count of OpenJPH's own decode, tiled and untiled, 8- and 16-bit, with and without the color transform                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| Part 1 read (MQ / EBCOT)               | **Conforming at the settings the gate asks for.** We decode OpenJPEG's lossless codestreams exactly, including tiled streams and SOP/EPH packet markers, and its rate- and quality-limited ones as OpenJPEG itself decodes them, whole and at every prefix of their quality layers: exactly for 5/3, and for 9/7 within one count at 8 and 12 bits and three at 16. Its irreversible codestreams with every pass kept are within one count of OpenJPEG's own decode as well, at 8 and 12 bits: tiled and untiled, at tile origins that are odd at some decomposition level, with and without the color transform. At 15 and 16 bits they are held to within one count of their source, which OpenJPEG's own decode is not |
| Part 1 write (MQ / EBCOT)              | **Conforming.** OpenJPEG decodes our codestreams to the exact source samples: 17-200 px, 1-6 resolution levels, tiled and untiled, 8/16-bit, color, 2-8 quality layers, all five progression orders, 5/3; and 9/7 inside the error each file's own step sizes allow, tiled and untiled, exactly at Quality 100 on 8-bit gray and 8-bit RGB                                                                                                                                                                                                                                                                                                                                                                                |


The table is about the settings the gate asks for. Outside them
[CAPABILITIES.md](CAPABILITIES.md) has a row for each thing measured, and
none is graded wrong, for reading or for writing. The wrong decodes that have
no row are in [DEFECTS.md](DEFECTS.md). The gate holds RPCL, PCRL and CPRL
over subsampled components with a precinct partition against OpenJPEG and
OpenJPH in both directions, with 4:2:0 and 4:2:2 components, three precinct
partitions, both block coders, untiled and in two tilings.

### What these measurements cover

In CI, `scripts/validate.sh` checks this library against OpenJPEG and
OpenJPH and fails the build on any regression. The matrix spans both block
coders, 8- and 16-bit integer greyscale, three-component colour, binary32
float, reversible and irreversible transforms, 1 to 6 resolution levels, tile
sizes that both do and do not divide the image, irreversible coding in such
tiles in both directions, lossless coding of samples at both ends of their
range, 2 to 8 quality layers, all five progression orders, precinct
partitions, 4:2:0 and 4:2:2 components in the three orders that walk
positions, SOP/EPH packet markers, and rate- and quality-limited files decoded
whole and at each prefix of their quality layers.

Float cases are compared through PFM: `ojph_expand` cannot write a 32-bit
component to PGM or PPM — it emits an all-zero raster with maxval 0, for its own
codestreams as readily as for ours — so a float case checked through PGM
measures nothing.

Float fixtures use the whole binary32 encoding — both zeros, both infinities,
quiet NaNs, smallest and largest denormals, FLT_MAX — not small positive
integers, which is what hid a 32-bit overflow in the wavelet: they never needed
the 33rd magnitude bit.

The HT refinement passes (SPP and MRP) are exercised only by this library's own
tests: the encoder writes the cleanup pass only, which is conformant, and the
decoder refuses a file that has them. [ROADMAP.md](ROADMAP.md) says what is
planned.

## Implementation Status

This table is generated from [CAPABILITIES.md](CAPABILITIES.md). A number here is a count of such rows. An
earlier version of this table had twelve components, each marked "Complete";
that word described the existence of the code and was read as a claim about
the format.

<!-- capabilities:status, generated by scripts/capabilities.py; do not edit -->
| Area                                                                   | Read exactly or within a bound | Refused | Read wrong | Untested or no API | Written and verified | Written wrong | Not offered |
| ---------------------------------------------------------------------- | ------------------------------ | ------- | ---------- | ------------------ | -------------------- | ------------- | ----------- |
| Codestream markers and marker segments                                 | 39                             | 10      |            | 2                  | 18                   |               | 30          |
| Image, components and tiles                                            | 50                             | 2       |            | 5                  | 32                   |               | 22          |
| Coding style: progression, layers, resolutions, code-blocks, precincts | 33                             | 5       |            | 1                  | 31                   |               | 7           |
| Block coding, Part 1 (the MQ coder)                                    | 9                              | 5       |            |                    | 1                    |               | 13          |
| Block coding, Part 15 (HTJ2K)                                          | 10                             | 2       |            | 6                  | 8                    |               | 10          |
| Quantization, wavelets and component transforms                        | 32                             |         |            | 1                  | 28                   |               | 11          |
| Region of interest                                                     | 1                              | 2       |            |                    |                      |               | 4           |
| Tile-parts, packets and progression order changes                      | 9                              | 3       |            | 1                  | 4                    |               | 6           |
| The JP2 file format                                                    | 35                             | 10      |            | 12                 | 10                   |               | 28          |
| Profiles                                                               | 6                              |         |            | 2                  | 5                    |               | 3           |
| Other parts of the standard                                            |                                | 11      |            | 1                  |                      |               | 12          |
| Decoder controls                                                       | 33                             | 4       |            | 6                  |                      |               |             |
| Encoder controls and input                                             |                                |         |            |                    | 18                   |               | 3           |
| This package's decode entry points                                     | 16                             | 6       |            | 1                  |                      |               |             |
<!-- /capabilities:status -->

"Read wrong" and "written wrong" are defects, each numbered in
[DEFECTS.md](DEFECTS.md): the file decodes, or
is written, without an error and holds the wrong samples. "Refused" is an
error in place of an image, nearly always one that names the feature.
Measured against the standard's conformance suite, 8 of 23 class 1
codestreams decode within its limits, and the other 15 are refused by name;
see Standards Compliance below for what they carry.

Statement coverage is held at or above 90% in every package by
`scripts/coverage.sh`, which the gate runs. An earlier version of this table
claimed 91 to 100% per component; one package was at 74% when it was measured.
Coverage is a floor here and is not offered as evidence that the tests can
fail: `scripts/mutation/run.py` and the conformance gate are what speak to that.

## Supported Image Types

### Decoding Output
- `image.Gray` / `image.Gray16` - Grayscale <!-- held-by: TestEncodeStoresEveryImageTypeExactly -->
- `image.RGBA` / `image.RGBA64` - three components that are not returned as an `image.YCbCr`, or four whose alpha is premultiplied or not described <!-- held-by: TestStraightAlphaDecodesAsNRGBA, TestEncodeStoresEveryImageTypeExactly -->
- `image.YCbCr` / `image.NYCbCrA` - an 8-bit sYCC file, and a file with no label whose components are a luma and two subsampled color differences <!-- held-by: TestDecodeReturnsAnSYCCFileAsItsPlanes, TestACodestreamOfLumaAndChromaIsReadAsSYCC -->
- `image.NRGBA` / `image.NRGBA64` - four, where the JP2 file says the alpha is straight <!-- held-by: TestStraightAlphaDecodesAsNRGBA, TestEncodeStoresEveryImageTypeExactly -->
- `image.CMYK` - an 8-bit CMYK file <!-- held-by: TestCMYKDecodesAsImageCMYK -->
- `jpeg2000.FloatImage` - Planar float32 components (via `DecodeFloat`) <!-- held-by: TestFullLosslessFloatDecodeIsExact -->
- `jpeg2000.HalfImage` - Planar half-float components (via `DecodeHalf`) <!-- held-by: TestEncodeHalfAllPatterns -->
- `jpeg2000.Int16Image` - Planar signed integer components (via `DecodeInt16`) <!-- held-by: TestDecodeInt16ReadsWhatTheReferencesWrite -->

### Encoding Input
- `image.Gray` / `image.Gray16` <!-- held-by: TestEncodeStoresEveryImageTypeExactly -->
- `image.RGBA` / `image.RGBA64` <!-- held-by: TestEncodeStoresEveryImageTypeExactly -->
- `image.NRGBA` / `image.NRGBA64` <!-- held-by: TestEncodeStoresEveryImageTypeExactly -->
- `image.Alpha` / `image.Alpha16` <!-- held-by: TestEncodeStoresEveryImageTypeExactly -->
- `image.Paletted`, with the alpha its entries have <!-- held-by: TestEncodeStoresEveryImageTypeExactly -->
- `image.YCbCr` / `image.NYCbCrA`, as their Y, Cb and Cr in a JP2 file, which `Decode` returns; converted to RGB at 8 bits in a raw codestream, under `ColorSpaceSRGB` or at another `Precision` <!-- held-by: TestEncodeStoresEveryImageTypeExactly, TestAnImageYCbCrComesBackFromALosslessFile, TestAnImageYCbCrIsStoredAsRGBWhereItsPlanesAreNotAskedFor, TestNoDecodeReturnsTheYCbCrAnImageHeld -->
- `image.CMYK`, as its four inks, in a JP2 file <!-- held-by: TestEncodeStoresEveryImageTypeExactly -->
- Any other `image.Image`, at the depth and with the channels its pixels have <!-- held-by: TestEncodeStoresEveryImageTypeExactly -->
- `jpeg2000.FloatImage` - Planar float32 components (via `EncodeFloat`) <!-- held-by: TestFloatRoundTripHostileContent -->
- `jpeg2000.HalfImage` - Planar half-float components (via `EncodeHalf`) <!-- held-by: TestEncodeHalfAllPatterns -->
- `jpeg2000.Int16Image` - Planar signed integer components of 1 to 16 bits (via `EncodeInt16`) <!-- held-by: TestEncodeInt16RoundTrip, TestEncodeInt16DeclaresItsBitDepth -->

## Testing

`go test ./...` runs the tests. [CONTRIBUTING.md](CONTRIBUTING.md) has the
gate, the race detector, the benchmarks and fuzzing.

## Performance

For a preview, set `Config.ReduceResolution`: a decode does less work for each
resolution level left out.

## Conformance

This implementation aims to conform to:

- **ISO/IEC 15444-1:2019** - JPEG 2000 Part 1 (Core)
- **ISO/IEC 15444-15:2019** - JPEG 2000 Part 15 (HTJ2K)
- **ITU-T Rec. T.800** - Equivalent ITU specification
- **OpenJPEG behavior** - API compatibility where applicable

## Known Limitations

- Part 2 (JPX) extensions are not fully supported <!-- held-by: TestPart2CodestreamsAreRefusedByName -->
- A decode returns an error wrapping `ErrUnsupportedFeature`, naming the
  feature, for a codestream that uses any of these:
  <!-- held-by: TestUnsupportedFeaturesAreRefusedByName -->
  - selective arithmetic coding bypass, or termination on each coding pass
    (code-block style 0x01, 0x04)
    <!-- held-by: TestUnsupportedFeaturesAreRefusedByName -->
  - HT code-blocks with refinement passes, or mixed with Part 1 code-blocks
    <!-- held-by: TestHTRefinementPassesAreRefused, TestUnsupportedFeaturesAreRefusedByName -->
  - coding styles that differ between components (COC)
    <!-- held-by: TestUnsupportedFeaturesAreRefusedByName -->
  - packet headers packed into the main or a tile-part header (PPM, PPT)
    <!-- held-by: TestUnsupportedFeaturesAreRefusedByName -->
  - scalar derived quantization that gives a subband an exponent below 0
    <!-- held-by: TestADerivedExponentBelowZeroIsRefusedByName -->
  - a region of interest whose code-blocks reach below the shift (RGN); the
    marker alone, as `opj_compress -ROI` writes it, decodes
    <!-- held-by: TestUnsupportedFeaturesAreRefusedByName, TestRGNMarkerIsParsed -->
  - a COD or COC in a tile-part header that changes the tile's coding style
    <!-- held-by: TestUnsupportedFeaturesAreRefusedByName -->
  - an NLT segment of any type but 3, the one float samples use
    <!-- held-by: TestNLTTypesOtherThanThreeAreRefused -->
  - a lossy HT code-block whose coefficients need more than 31 magnitude bit-planes
    <!-- held-by: TestHTBlocksPastTheCoefficientWordAreRefused -->
- `Decode` returns an `image.Image`, whose channels share one depth, and
  refuses channels of different precisions; `DecodeFloat` returns them
  <!-- held-by: TestDecodeRefusesMixedPrecisionAsAnImage -->
- Progression order changes (POC), quantization declared per tile or per
  component (QCC), scalar derived quantization, and the
  reset, vertically causal and segmentation-symbol code-block styles are read
  <!-- held-by: TestPOCFromOpenJPEG, TestTilePartQuantizationIsApplied, TestComponentsQuantizedDifferentlyAreTheReferencesSamples, TestCodeBlockStylesDecodeExactly -->
- What a small or hostile file can make a reader build is bounded in the
  samples of a decode (2^28; for a decode area, those of the tiles it
  reaches, each counted whole, so an area of one larger tile is refused
  however small it is), and in the tiles of a codestream that cannot
  be complete (2^19 resolutions of their components); precincts are set up
  as their packets are read, code-blocks as packet headers include them,
  and the packet index does not store the packets a codestream does not
  reach. `AllAddresses` returns an address for every packet the headers
  describe, whatever the codestream holds
  <!-- held-by: TestDecodeRejectsOversizedImage, TestAnIncompleteCodestreamIsHeldToTheResolutionBudget, TestAPacketSetsUpItsOwnPrecinctAndNoOther, TestTheIndexAnswersForThePacketsACodestreamDoesNotReach, TestAnAreaOfALargeHeaderCostsTheTilesItReaches -->
- Some files decode, or are written, without an error and hold the wrong
  samples. Each is a numbered defect in [DEFECTS.md](DEFECTS.md)
  <!-- printed-by: scripts/defects.py -->

## Standards Compliance

This library aims at ISO/IEC 15444-1 and 15444-15. How far it gets is measured
against the standard's own conformance suite, ISO/IEC 15444-4: reference
codestreams, the image each must decode to, and an error limit per component.

**8 of the 23 class 1 conformance codestreams decode within the standard's
limits.** OpenJPEG decodes all 23 against the same table. The other 15 are
refused with an error that names the feature the decoder lacks, and none
decodes to wrong samples. `conformance_iso_test.go` lists each with the error
it returns and what else it carries, and the gate fails if that list stops
matching what the decoder does, in either direction, or if a listed file is
anything but refused.
[ROADMAP.md](ROADMAP.md) says what is planned for the rest.

**[CAPABILITIES.md](CAPABILITIES.md) is the list of what has been measured**,
of what the two standards define, what OpenJPEG and OpenJPH offer and what
this package exports, each graded for reading and for writing. Look
there for a feature by the name you know it by. A grade in it is measured by
`scripts/capabilities.py`, which the gate runs, and the file fails the build
if it stops matching what the library does.

The two are different claims. The interoperability table above is about the
codestreams OpenJPEG and OpenJPH write at the settings the gate asks for, and
those this library reads and writes exactly. The conformance suite is about
everything the standard allows, including what an encoder rarely chooses:
code-block styles, progression order changes, packed packet headers,
per-component coding styles and regions of interest. Progression order changes
and the reset, vertically causal and segmentation-symbol code-block styles are
read now; the rest are where it stops, with an error and not an image.

The [OpenJPEG](https://github.com/uclouvain/openjpeg) project serves as the
official ISO/IEC reference implementation and was consulted for clarification
of standard behavior. Run `scripts/fetch-conformance.sh` to fetch the
conformance data; it is not kept in this repository.

## Contributing

Contributions are welcome! Please ensure:
- All tests pass (`go test ./...`)
- `scripts/coverage.sh` passes: every package at or above 90%
- New features include tests
- Documentation is updated

## License

Apache License 2.0. See [LICENSE](LICENSE) file for details.

## References

- [ITU-T Rec. T.800 | ISO/IEC 15444-1](https://www.itu.int/rec/T-REC-T.800) - JPEG 2000 Part 1: Core
- [ISO/IEC 15444-1:2019](https://www.iso.org/standard/78321.html) - Latest standard revision
- [ISO/IEC 15444-15:2019](https://www.iso.org/standard/76621.html) - HTJ2K (High-Throughput JPEG 2000)
- [OpenJPEG](https://github.com/uclouvain/openjpeg) - Reference implementation
- [ExifTool JPEG2000 Tags](https://exiftool.org/TagNames/Jpeg2000.html) - Metadata reference
