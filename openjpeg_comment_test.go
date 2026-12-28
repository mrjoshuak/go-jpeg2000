package jpeg2000

// What the comment of Config.MatchOpenJPEG says a blind reader of it found
// unsaid (record 193): how far a build of OpenJPEG is from its source where
// it converts deep e-sYCC in single precision, what the option goes on
// refusing, and what it returns of a file opj_decompress does not decode.
// The size of the picture of three channels on one subsampled grid is held
// by TestMatchOpenJPEGReturnsOneSubsampledGridAsStored.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestABuildOfOpenJPEGConvertsDeepESYCCWithinItsRounding holds the
// opj_decompress on PATH to what the C can give of e-sYCC deeper than 22
// bits, and logs how far from its source as written it is, which is where the
// comment's figure is read.
//
// color_esycc_to_rgb (src/bin/common/color.c) computes each color in floats,
// from at most three products and three sums, so an evaluation has at most
// six roundings, whichever products a compiler fuses and in whatever order it
// adds. Each moves the value by at most half the spacing of the floats at the
// size of the sum of the terms, which is below 2^25 at 24 bits and below 2^31
// at 30: by 1 count and by 64. So a build is within 6 and 384 counts of the
// exact value, and so is the source as written, on either side of it, and the
// two are at most 12 and 768 apart. The bound of each sample is worked out
// from its own terms (opjBandOf), and
// TestTheRoundingOfOpenJPEGsConversionsReachesThisFar holds those largest
// ones.
//
// The file is 128x128 at 4:4:4, of noise opj_compress coded at 16 bits, with
// each coefficient then standing further up (deepened). What it stores is
// what opj_decompress writes of it labeled sRGB, which it converts with
// nothing, and that is held to the noise first. Of the same file labeled
// e-sYCC every sample opj_decompress writes is within the bound, and every
// sample of the image Config.MatchOpenJPEG returns is within one of 65,535 of
// it. The largest difference from the source as written is logged for each
// depth and held to nothing but the bound: how large it comes out is the
// build's, and one that rounds as the source is written has 0. At 30 bits it
// is 192 of clang's and gcc's builds for arm64.
//
// Under the race detector it is 32x32: a decode is on one goroutine, and what
// that build still holds is the bound of each of those samples.
func TestABuildOfOpenJPEGConvertsDeepESYCCWithinItsRounding(t *testing.T) {
	tool := openJPEG(t)
	side := 128
	if underRaceDetector {
		side = 32
	}
	noise := make([][]int32, 3)
	var raw []byte
	seed := uint32(193)
	for c := range noise {
		for i := 0; i < side*side; i++ {
			seed = seed*1664525 + 1013904223
			noise[c] = append(noise[c], int32(seed>>16))
			raw = binary.BigEndian.AppendUint16(raw, uint16(seed>>16))
		}
	}
	base := codestreamOf(t, opjCompressRaw(t, raw, "-F", fmt.Sprintf("%d,%d,3,16,u", side, side), "-mct", "0", "-n", "1"))
	mb := parseHeader(t, base).MaxBandMb()

	// written returns the components opj_decompress writes of a file.
	written := func(file []byte) [][]int32 {
		dir := t.TempDir()
		in := filepath.Join(dir, "in.jp2")
		if err := os.WriteFile(in, file, 0o644); err != nil {
			t.Fatal(err)
		}
		if text, err := exec.Command(tool, "-i", in, "-o", filepath.Join(dir, "out.pgx")).CombinedOutput(); err != nil {
			t.Fatalf("opj_decompress: %v\n%s", err, text[max(0, len(text)-600):])
		}
		var planes [][]int32
		for c := 0; c < 3; c++ {
			samples, _, _, err := readPGX(filepath.Join(dir, fmt.Sprintf("out_%d.pgx", c)))
			if err != nil {
				t.Fatal(err)
			}
			planes = append(planes, samples)
		}
		return planes
	}

	for _, bits := range []int{22, 23, 24, 26, 28, 30} {
		k := bits - 16
		cs := withDepths(deepened(t, base, mb+k, bits, false), bits, bits, bits)
		stored := written(colorFile(t, "jp2 ", cs, enumColr(16)))
		for c, plane := range noise {
			for i, v := range plane {
				// The middle of what is below the last coded plane
				// (T.800 E.1.1.2), but for a coefficient of 0.
				want := int64(v) << k
				if v > 1<<15 {
					want += 1 << (k - 1)
				} else if v < 1<<15 {
					want -= 1 << (k - 1)
				}
				if want = max(want, 0); int64(stored[c][i]) != want {
					t.Fatalf("%d bits: opj_decompress returns %d for sample %d of component %d unconverted, want %d", bits, stored[c][i], i, c, want)
				}
			}
		}

		file := colorFile(t, "jp2 ", cs, enumColr(24))
		theirs := interleaved(written(file))
		bands := opjBandsOfTriples(24, stored, bits)
		if n, _ := bands.outside(theirs); n != 0 {
			t.Errorf("%d bits: opj_decompress writes %d of %d samples that no evaluation of its source gives: %s", bits, n, len(bands), bands.said(theirs))
		}
		convertEYCCAsOpenJPEG(stored, bits)
		source := interleaved(stored)
		if n, _ := bands.outside(source); n != 0 {
			t.Errorf("%d bits: %d of %d samples of the source as written are outside the bound: %s", bits, n, len(bands), bands.said(source))
		}
		apart, largest, widest := 0, 0, 0
		for i, v := range theirs {
			d := max(v-source[i], source[i]-v)
			if d != 0 {
				apart++
			}
			largest, widest = max(largest, d), max(widest, bands[i].hi-bands[i].lo)
		}

		m, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
		if err != nil {
			t.Fatalf("%d bits: %v", bits, err)
		}
		ours, scaled := colors16(t, m), in16(theirs, bits)
		if len(ours) != len(scaled) {
			t.Fatalf("%d bits: the image has %d samples, and opj_decompress writes %d", bits, len(ours), len(scaled))
		}
		inImage, over, first := differing(ours, scaled)
		if over != 0 {
			t.Errorf("%d bits: %d of %d samples of the image are more than one of 65,535 from opj_decompress's, the first %d: %d and %d",
				bits, over, len(ours), first, ours[first], scaled[first])
		}
		t.Logf("%d bits: opj_decompress is up to %d counts from its source as written, in %d of %d samples, where the bound allows %d; %d samples of the image are one of 65,535 from its",
			bits, largest, apart, len(theirs), widest, inImage)
	}
}

// TestMatchOpenJPEGRefusesTheChannelsDecodeRefuses: Config.MatchOpenJPEG does
// not change the refusal of three signed channels, of channels of unequal
// depths, or of three that a channel definition box calls two colors and an
// opacity. DecodeConfig returns no image of any, with the option as without
// it, nor DecodeConfigCost, and with the option each error wraps
// ErrUnsupportedFeature. It is the error of a decode without the option too,
// in the same words, but for two colors and an opacity in a file that names
// sYCC or sRGB. Those a decode without the option calls malformed, the box
// having fewer colors than the colorspace. The option does not hold the
// channels to the count of the colorspace's colors, since it returns some
// that are not as many as stored, so what is left for it to refuse is two
// colors as an image.Image.
//
// The files are sycc.jp2, 4:4:4, and sycc420.jp2, whose codestreams
// opj_compress wrote, each with its SIZ segment saying that all three
// components are signed, or that the second and third are two bits deeper
// than the first, or with the box; and each labeled sYCC, sRGB and with no
// colr box.
//
// Where opj_decompress is on PATH it writes one picture of the signed ones
// and of the two colors with an opacity, and so the option leaves something
// of OpenJPEG's unmatched. Of unequal depths it writes the three components
// apart, as TestMatchOpenJPEGRefusesLumaAndChromaOfUnlikeDepthsAsDecodeDoes
// has it for other files.
func TestMatchOpenJPEGRefusesTheChannelsDecodeRefuses(t *testing.T) {
	type refusedFile struct {
		name      string
		file      []byte
		says      string // of the error with the option
		malformed string // of the error without it, where that is another
		apart     bool   // opj_decompress writes the components apart
	}
	// ssiz returns a codestream with the Ssiz of each component edited (T.800
	// Table A.9).
	ssiz := func(cs []byte, edit func(c int, v byte) byte) []byte {
		out := bytes.Clone(cs)
		siz, _ := mainSegment(t, out, codestream.SIZ)
		for c := 0; c < 3; c++ {
			at := siz + 4 + 2 + 32 + 2 + 3*c
			out[at] = edit(c, out[at])
		}
		return out
	}
	twoColors := withBox("cdef", cdefBody([3]uint16{0, 0, 1}, [3]uint16{1, 0, 2}, [3]uint16{2, 1, 0}))
	var files []refusedFile
	for _, name := range []string{"sycc.jp2", "sycc420.jp2"} {
		cs := codestreamOf(t, readOracle(t, name))
		signed := ssiz(cs, func(_ int, v byte) byte { return v | 0x80 })
		deeper := ssiz(cs, func(c int, v byte) byte { return v + byte(2*min(c, 1)) })
		for label, colr := range map[string][][]byte{"sYCC": {enumColr(18)}, "sRGB": {enumColr(16)}, "no colr box": nil} {
			what, malformed := name+", "+label, ""
			if colr != nil {
				malformed = "the channel definition box (cdef) defines 2 colors, and the colorspace the color specification box names"
			}
			files = append(files,
				refusedFile{what + ", signed", colorFile(t, "jp2 ", signed, colr...), "returning signed samples as an image.Image", "", false},
				refusedFile{what + ", unequal depths", colorFile(t, "jp2 ", deeper, colr...), "returning components of different precisions as an image.Image", "", true},
				refusedFile{what + ", two colors and an opacity", editJP2(t, colorFile(t, "jp2 ", cs, colr...), twoColors), "2 color channels as an image.Image", malformed, false})
		}
	}

	for _, f := range files {
		m, plain := DecodeConfig(bytes.NewReader(f.file), nil)
		says := f.says
		if f.malformed != "" {
			says = f.malformed
		}
		if m != nil || errors.Is(plain, ErrUnsupportedFeature) != (f.malformed == "") || !strings.Contains(fmt.Sprint(plain), says) {
			t.Errorf("%s: DecodeConfig without the option returns a %T and %v, want a refusal that says %q", f.name, m, plain, says)
			continue
		}
		m, matched := DecodeConfig(bytes.NewReader(f.file), &Config{MatchOpenJPEG: true})
		cm, _, costed := DecodeConfigCost(bytes.NewReader(f.file), &Config{MatchOpenJPEG: true})
		for reader, got := range map[string]struct {
			m   image.Image
			err error
		}{"DecodeConfig": {m, matched}, "DecodeConfigCost": {cm, costed}} {
			if got.m != nil || !errors.Is(got.err, ErrUnsupportedFeature) || !strings.Contains(got.err.Error(), f.says) {
				t.Errorf("%s: %s with MatchOpenJPEG returns a %T and %v, want a refusal that says %q", f.name, reader, got.m, got.err, f.says)
			} else if f.malformed == "" && got.err.Error() != plain.Error() {
				t.Errorf("%s: %s with MatchOpenJPEG says %v, and a decode without it %v", f.name, reader, got.err, plain)
			}
		}
	}

	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		pictures, apart := 0, 0
		for _, f := range files {
			text, wrote := opjOutput(t, tool, f.file)
			switch {
			case len(wrote) == 1 && wrote["out.ppm"] != nil:
				pictures++
			case len(wrote) == 3 && wrote["out_0.pgm"] != nil && wrote["out_1.pgm"] != nil && wrote["out_2.pgm"] != nil:
				apart++
			}
			if (len(wrote) == 3) != f.apart || (len(wrote) == 1) == f.apart {
				t.Errorf("%s: opj_decompress wrote %d files, and the components apart is %v\n%s", f.name, len(wrote), f.apart, text[max(0, len(text)-400):])
			}
		}
		if pictures != 12 || apart != 6 {
			t.Errorf("opj_decompress writes one picture of %d files and the components apart of %d, want 12 and 6", pictures, apart)
		}
		t.Logf("opj_decompress writes one picture of each of %d files with signed channels or two colors and an opacity, and the components apart of each of %d with unequal depths", pictures, apart)
	})
}

// tileNoChroma are two codestreams of opj_compress of the same samples, 2x21
// at (3,0) of 4:2:0 in tiles of 4x9 (testdata/README): the tiles of the first
// column have one column of luma, at 3, and no sample of the color
// differences, whose columns are at the even ones. The first has no wavelet
// and the second one decomposition, which is all that differs. OpenJPEG
// 2.5.4 decodes the first and not the second.
var tileNoChroma = [2]unlabeledFile{
	{syccFile{"tile-no-chroma-n1.j2k", 2, 21, image.Pt(3, 0), 2, 2, 10, 0, image.YCbCrSubsampleRatio444}, 8,
		"", opjImage, opjArgs("-mct 0 -n 1 -F 2,21,3,8,u@1x1:2x2:2x2 -d 3,0 -t 4,9")},
	{syccFile{"tile-no-chroma-n2.j2k", 2, 21, image.Pt(3, 0), 2, 2, 10, 1, image.YCbCrSubsampleRatio444}, 8,
		"", "", opjArgs("-mct 0 -n 2 -F 2,21,3,8,u@1x1:2x2:2x2 -d 3,0 -t 4,9")},
}

// TestMatchOpenJPEGReturnsItsConversionOfAFileOpenJPEGDoesNotDecode: of a
// file with tiles that have luma and no color difference sample, which
// opj_decompress 2.5.4 fails on, Config.MatchOpenJPEG returns the image it
// returns of the same samples coded without a wavelet, which opj_decompress
// decodes. DecodeConfig and DecodeConfigCost do, pixel for pixel, and the
// image is OpenJPEG's conversion of the samples stored.
//
// Where the tools are on PATH, opj_compress writes both files again,
// opj_decompress writes the option's image of the one, but for a sample a
// build may cut either way (requireTheBuildsPicture), and says of the other
// that it failed to decode it, and writes nothing.
func TestMatchOpenJPEGReturnsItsConversionOfAFileOpenJPEGDoesNotDecode(t *testing.T) {
	decodes, fails := tileNoChroma[0].codestream(t), tileNoChroma[1].codestream(t)
	if a, b := parseHeader(t, decodes), parseHeader(t, fails); a.CodingStyle.NumDecompositions != 0 || b.CodingStyle.NumDecompositions != 1 {
		t.Fatalf("%d and %d decompositions, want 0 and 1", a.CodingStyle.NumDecompositions, b.CodingStyle.NumDecompositions)
	}
	want, err := DecodeConfig(bytes.NewReader(decodes), &Config{MatchOpenJPEG: true})
	if err != nil {
		t.Fatal(err)
	}
	if want.Bounds() != image.Rect(0, 0, 2, 21) {
		t.Fatalf("the image is %v, want 2x21", want.Bounds())
	}
	requireColors(t, "the file OpenJPEG decodes", want, 8, asOpenJPEGConverts(t, decodes, 8))
	got, err := DecodeConfig(bytes.NewReader(fails), &Config{MatchOpenJPEG: true})
	costed, _, cerr := DecodeConfigCost(bytes.NewReader(fails), &Config{MatchOpenJPEG: true})
	if err != nil || cerr != nil {
		t.Fatalf("the file OpenJPEG does not decode: %v, %v", err, cerr)
	}
	for reader, m := range map[string]image.Image{"DecodeConfig": got, "DecodeConfigCost": costed} {
		if !reflect.DeepEqual(m, want) {
			n, _, first := differing(imageColors(t, m, 8), imageColors(t, want, 8))
			t.Errorf("%s of the file OpenJPEG does not decode is not the image of the same samples coded without a wavelet: %d samples differ, the first %d", reader, n, first)
		}
	}

	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		for _, f := range tileNoChroma {
			if again := codestreamOf(t, opjCompressRaw(t, f.raw(), f.args...)); !bytes.Equal(again, readOracle(t, f.name)) {
				t.Errorf("opj_compress writes %d bytes that are not %s", len(again), f.name)
			}
		}
		text, files := opjOutput(t, tool, decodes)
		if files["out.ppm"] == nil || len(files) != 1 {
			t.Fatalf("opj_decompress wrote %d files of %s\n%s", len(files), tileNoChroma[0].name, text)
		}
		w, h, maxv, rgb := rasterOf(t, files["out.ppm"])
		other := requireTheBuildsPicture(t, tileNoChroma[0].name, want, w, h, maxv, rgb, opjBandsOf(t, decodes, 8, image.Rectangle{}, 0))

		dir := t.TempDir()
		in, out := filepath.Join(dir, "in.j2k"), filepath.Join(dir, "out.ppm")
		if err := os.WriteFile(in, fails, 0o644); err != nil {
			t.Fatal(err)
		}
		const says = "ERROR -> opj_decompress: failed to decode image!"
		said, err := exec.Command(tool, "-i", in, "-o", out).CombinedOutput()
		left, _ := filepath.Glob(filepath.Join(dir, "out*"))
		if err == nil || len(left) != 0 || !strings.Contains(string(said), says) {
			t.Errorf("opj_decompress on %s: %v, wrote %v, and is to say %q. If this build decodes it, the comment of Config.MatchOpenJPEG has to change: "+
				"it says opj_decompress writes no picture of some files with a tile that has luma and no color difference sample\n%s",
				tileNoChroma[1].name, err, left, says, said[max(0, len(said)-600):])
		}
		t.Logf("opj_decompress writes the option's image of %s but for %d of %d samples, and of %s says %q", tileNoChroma[0].name, other, len(rgb), tileNoChroma[1].name, says)
	})
}
