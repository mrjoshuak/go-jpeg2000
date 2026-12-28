package jpeg2000

import (
	"bytes"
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

// With Config.MatchOpenJPEG a luma and two color differences at 4:2:0 or
// 4:2:2 are read as sYCC whatever the file calls them: defect 193.
//
// The option is for the samples opj_decompress 2.5.4 returns. Of three
// channels whose second and third are subsampled by two across, and by one or
// two down, under a first that is not, opj_decompress writes one image
// whatever colorspace the color specification box names, CIELab apart: the
// one it writes of the same channels labeled sYCC. The option went by the box, and returned such a file
// as stored under sRGB, gray, CMY and the other labels it stores: of
// testdata/oracle/sycc420.jp2 labeled sRGB, 282 of 288 samples were more than
// one from OpenJPEG's, by up to 246.
//
// The expected values are OpenJPEG's: the .ppm kept beside each codestream,
// which the test that needs the tools holds to what opj_decompress writes for
// the codestream under each label.

// chromaLabel is what a JP2 file says of its color.
type chromaLabel struct {
	name string
	colr []byte // the body of the color specification box; nil for a file with none
	// refused is in the error of every decode to an image, with
	// Config.MatchOpenJPEG as without it: the three colorspaces the option
	// does not change.
	refused string
	// byDefault is in the error of a decode without the option at a depth,
	// or "" where Decode returns an image at that depth.
	byDefault func(bits int) string
}

func chromaLabels() []chromaLabel {
	always := func(s string) func(int) string { return func(int) string { return s } }
	never := always("")
	count := always("channel(s) and no channel definition box")
	enum := func(n uint32, byDefault func(int) string) chromaLabel {
		return chromaLabel{name: fmt.Sprintf("EnumCS %d", n), colr: enumColr(n), byDefault: byDefault}
	}
	refused := func(n uint32, why string) chromaLabel {
		return chromaLabel{name: fmt.Sprintf("EnumCS %d", n), colr: enumColr(n), refused: why, byDefault: always(why)}
	}
	at := func(what string, defined ...int) func(int) string {
		return func(bits int) string {
			for _, d := range defined {
				if bits == d {
					return ""
				}
			}
			return fmt.Sprintf(what, bits)
		}
	}
	return []chromaLabel{
		{name: "no color specification box", byDefault: never},
		enum(18, never),
		enum(16, never),
		enum(99, never),
		{name: "a profile, by METH 2", colr: append([]byte{2, 0, 0}, "a profile, by METH 2; nothing here reads it"...), byDefault: never},
		enum(17, count),
		enum(0, count),
		enum(15, count),
		enum(26, count),
		enum(1, always("YCbCr(1) (EnumCS 1)")),
		enum(3, never),
		enum(4, at("YCbCr(3) (EnumCS 4) of %d bits", 8, 10)),
		enum(9, always("PhotoYCC (EnumCS 9)")),
		enum(11, never),
		enum(19, always("CIEJab (EnumCS 19)")),
		enum(20, at("e-sRGB of %d bits", 10, 12, 16)),
		enum(21, always("ROMM-RGB (EnumCS 21)")),
		enum(22, at("YPbPr(1125/60) (EnumCS 22) of %d bits", 8, 10)),
		enum(23, at("YPbPr(1250/50) (EnumCS 23) of %d bits", 8)),
		enum(24, never),
		enum(25, always("scRGB (EnumCS 25)")),
		refused(12, "the colorspace the color specification box names (EnumCS 12) has 4"),
		refused(13, "YCCK (EnumCS 13)"),
		refused(14, "CIELab (EnumCS 14)"),
	}
}

// file is the codestream in a JP2 file that says this of its color.
func (l chromaLabel) file(t *testing.T, cs []byte) []byte {
	t.Helper()
	if l.colr == nil {
		return colorFile(t, "jp2 ", cs)
	}
	return colorFile(t, "jp2 ", cs, l.colr)
}

// storedColors returns the first three components of a file as DecodeFloat
// returns them, which converts nothing: a plane each, of the image's size.
func storedColors(t *testing.T, file []byte) [][]int32 {
	t.Helper()
	planes, err := DecodeFloat(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("DecodeFloat: %v", err)
	}
	out := make([][]int32, 3)
	for c := range out {
		out[c] = make([]int32, len(planes.Components[c]))
		for i, v := range planes.Components[c] {
			out[c][i] = int32(v)
		}
	}
	return out
}

// requireColors holds the red, green and blue of an image to three planes.
func requireColors(t *testing.T, what string, m image.Image, bits int, want [][]int32) {
	t.Helper()
	got := imageColors(t, m, bits)
	if len(got) != 3*len(want[0]) {
		t.Fatalf("%s: the image has %d pixels, and the planes %d", what, len(got)/3, len(want[0]))
	}
	for i, v := range got {
		if w := int(want[i%3][i/3]); v != w {
			t.Fatalf("%s: sample %d of pixel %d is %d, want %d", what, i%3, i/3, v, w)
		}
	}
}

// convertedFiles are the codestreams opj_decompress converts by their shape:
// 4:2:0 and 4:2:2, in the order of unlabeledFiles, the unlike ones first.
func convertedFiles() []unlabeledFile {
	var out []unlabeledFile
	for _, f := range unlabeledFiles {
		if f.opj == opjImage {
			out = append(out, f)
		}
	}
	return out
}

// TestMatchOpenJPEGReadsLumaAndChromaAsSYCCWhateverTheLabel puts each
// codestream of 4:2:0 or 4:2:2 in a JP2 file under each thing a file can say
// of its color. With Config.MatchOpenJPEG the image is the one the option
// returns for the codestream alone, which is the image opj_decompress
// returns for it, no sample differing: under sRGB, gray, bi-level, CMY, the video
// encodings, e-sRGB, e-sYCC, a number that names nothing, a profile and no
// box. CMYK, YCCK and CIELab are refused with the option as without it.
//
// Without the option nothing is read by its shape but a file that says
// nothing: a decode follows the label, as it did. It refuses the labels it
// refused, at the depths it refused them, and returns the others as the
// conversion of the label applied to the stored samples, or the stored
// samples where the label has none.
func TestMatchOpenJPEGReadsLumaAndChromaAsSYCCWhateverTheLabel(t *testing.T) {
	for _, f := range convertedFiles() {
		cs := f.codestream(t)
		alone, err := DecodeConfig(bytes.NewReader(cs), &Config{MatchOpenJPEG: true})
		if err != nil {
			t.Fatalf("%s: %v", f.name, err)
		}
		if f.ppm != "" {
			w, h, _, maxv, rgb := readOracleRaster(t, filepath.Join("testdata", "oracle", f.ppm))
			requireOpenJPEGsPicture(t, f.name+" alone, with MatchOpenJPEG", alone, w, h, maxv, rgb)
		}
		unlabeled := decodeBytes(t, cs)
		for _, l := range chromaLabels() {
			t.Run(f.name+", "+l.name, func(t *testing.T) {
				file := l.file(t, cs)
				matched, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
				got, derr := Decode(bytes.NewReader(file))
				if l.refused != "" {
					for _, e := range []error{err, derr} {
						if e == nil || !strings.Contains(e.Error(), l.refused) {
							t.Errorf("the decode says %v, want a refusal that has %q", e, l.refused)
						}
					}
					return
				}
				if err != nil {
					t.Fatalf("with MatchOpenJPEG: %v", err)
				}
				if !reflect.DeepEqual(matched, alone) {
					t.Errorf("with MatchOpenJPEG the image is not the one of the codestream alone")
				}
				if costed, _, err := DecodeConfigCost(bytes.NewReader(file), &Config{MatchOpenJPEG: true}); err != nil || !reflect.DeepEqual(costed, matched) {
					t.Errorf("DecodeConfigCost with MatchOpenJPEG does not return the image DecodeConfig returns (%v)", err)
				}

				switch want := l.byDefault(f.bits); {
				case want != "":
					if derr == nil || !strings.Contains(derr.Error(), want) {
						t.Fatalf("Decode says %v, want a refusal that has %q", derr, want)
					}
					// A refusal to convert says where else the samples are
					// to be had, and of these the option does not return
					// them as stored.
					if said := derr.Error(); strings.Contains(said, "so does DecodeConfig") ||
						strings.Contains(said, "converting ") != strings.Contains(said, "Config.MatchOpenJPEG converts them as sYCC") {
						t.Errorf("Decode says of what the option returns: %v", derr)
					}
					return
				case derr != nil:
					t.Fatalf("Decode: %v", derr)
				}
				md, err := DecodeMetadata(bytes.NewReader(file))
				if err != nil {
					t.Fatal(err)
				}
				if md.ColorSpace == ColorSpaceSYCC || md.ColorSpace == ColorSpaceUnspecified {
					if !reflect.DeepEqual(got, unlabeled) {
						t.Errorf("Decode does not return the image of the codestream alone")
					}
					return
				}
				want := storedColors(t, file)
				if conv := getColorConversion(md.ColorSpace); conv != nil {
					conv(want, f.bits)
				}
				requireColors(t, "Decode", got, f.bits, want)
			})
		}
	}
}

// TestAnAreaOrAReductionWithMatchOpenJPEGIsTheConversionOfItsPlanes: every
// area of a 4:2:0 or 4:2:2 file labeled sRGB, or CMY, at full size and at
// each reduced resolution, is with Config.MatchOpenJPEG what OpenJPEG makes
// of that request: its pairing of luma and chroma from the area's corner
// (opjPairsOf, a port of its loops) and its arithmetic, on the planes
// DecodeFloat returns for the same request. Where its loops read past the
// chroma they have, the option refuses by name what DecodeFloat returns.
// What the channels are read as is asked once, of the whole file, and not
// again for a part of it.
func TestAnAreaOrAReductionWithMatchOpenJPEGIsTheConversionOfItsPlanes(t *testing.T) {
	requests, refused := 0, 0
	for _, f := range convertedFiles() {
		cs := f.codestream(t)
		for _, enumCS := range []uint32{16, 11} {
			file := colorFile(t, "jp2 ", cs, enumColr(enumCS))
			for reduce := 0; reduce <= f.levels; reduce++ {
				for _, area := range append([]image.Rectangle{{}}, syccAreas...) {
					cfg := &Config{MatchOpenJPEG: true, ReduceResolution: reduce}
					part := image.Rect(0, 0, f.w, f.h)
					if !area.Empty() {
						a := area
						cfg.DecodeArea = &a
						part = part.Intersect(area)
					}
					name := fmt.Sprintf("%s, EnumCS %d, reduce %d, area %v", f.name, enumCS, reduce, area)
					planes, perr := DecodeFloatConfig(bytes.NewReader(file), cfg)
					got, err := DecodeConfig(bytes.NewReader(file), cfg)
					if perr != nil { // an area between the samples of the resolution
						if err == nil || perr.Error() != strings.TrimPrefix(err.Error(), "decoding tiles: ") {
							t.Errorf("%s: DecodeConfig says %v and DecodeFloat %v", name, err, perr)
						}
						continue
					}
					stored := make([][]int32, 3)
					for c := range stored {
						stored[c] = make([]int32, len(planes.Components[c]))
						for i, v := range planes.Components[c] {
							stored[c][i] = int32(v)
						}
					}
					requests++
					want, past := asOpenJPEGConvertsArea(t, file, f.bits, stored, part, reduce)
					if past {
						refused++
						if !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), "Config.MatchOpenJPEG with Config.ReduceResolution") {
							t.Errorf("%s: OpenJPEG reads past its chroma, and the decode says %v", name, err)
						}
						continue
					}
					if err != nil {
						t.Errorf("%s: %v", name, err)
						continue
					}
					if got.Bounds() != image.Rect(0, 0, planes.Width, planes.Height) {
						t.Fatalf("%s: the image is %v, and the planes %dx%d", name, got.Bounds(), planes.Width, planes.Height)
					}
					requireColors(t, name, got, f.bits, want)
				}
			}
		}
	}
	t.Logf("%d requests, of which OpenJPEG reads past its chroma in %d", requests, refused)
}

// unconvertedShapes are components opj_decompress converts nothing of by
// their shape: the chroma on a grid it has no conversion for, nothing
// subsampled, the two color differences on two grids, a luma subsampled with
// them, and a fourth component.
var unconvertedShapes = []string{
	"sycc440.jp2", "sycc411.jp2", "sycc410.jp2", "sycc-2x4.jp2", "sycc.jp2", "sycc-apart.jp2", "sycc-luma-2x2.jp2", "sycc420-four.jp2",
}

// storedLabels are labels under which Config.MatchOpenJPEG returns the
// samples as they are stored: sRGB, a number that names nothing, a profile,
// gray over three channels, CMY, YCbCr(2), and YCbCr(1), which Decode
// refuses.
func storedLabels() []chromaLabel {
	var out []chromaLabel
	for _, l := range chromaLabels() {
		switch l.name {
		case "EnumCS 16", "EnumCS 99", "a profile, by METH 2", "EnumCS 17", "EnumCS 11", "EnumCS 3", "EnumCS 1":
			out = append(out, l)
		}
	}
	return out
}

// TestMatchOpenJPEGGoesByTheLabelWhereOpenJPEGConvertsNothing: of the shapes
// opj_decompress does not convert by, a labeled file comes back with
// Config.MatchOpenJPEG as it did, the stored samples under each label the
// option stores. For 4:4:0, 4:1:1, 4:1:0, 2x4 and color differences on two
// grids opj_decompress returns the components apart and no image; of three of
// one size, at every sample or not, it returns the stored samples; and four
// components it does not take for sYCC under these labels. Where Decode
// refuses to convert the label, its error goes on saying that the option
// returns the stored samples.
func TestMatchOpenJPEGGoesByTheLabelWhereOpenJPEGConvertsNothing(t *testing.T) {
	for _, name := range unconvertedShapes {
		cs := codestreamOf(t, readOracle(t, name))
		for _, l := range storedLabels() {
			t.Run(name+", "+l.name, func(t *testing.T) {
				file := l.file(t, cs)
				matched, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
				if err != nil {
					t.Fatalf("with MatchOpenJPEG: %v", err)
				}
				requireColors(t, "with MatchOpenJPEG", matched, 8, storedColors(t, file))
				if l.name != "EnumCS 1" {
					return
				}
				_, err = Decode(bytes.NewReader(file))
				if err == nil || !strings.Contains(err.Error(), "DecodeFloat returns the stored samples, and so does DecodeConfig with Config.MatchOpenJPEG") {
					t.Errorf("Decode says %v", err)
				}
			})
		}
	}
}

// channelConstruct is sycc420.jp2, or the same planes with a fourth
// component, with its channels made other than its components as they are
// stored.
type channelConstruct struct {
	name string
	file []byte
	// like is a file whose image with Config.MatchOpenJPEG this one's is, or
	// nil where the option changes nothing and the image is Decode's.
	like []byte
	// swapped says the second color difference is the first channel of the
	// two, and the first the second.
	swapped bool
}

// identityPalette is a palette of three columns that each hold the index,
// and a component mapping that sends each component through one: the
// channels are the stored samples, by another road.
func identityPalette() func([]jp2Child) []jp2Child {
	return edits(
		withBox("pclr", pclrBody(256, []byte{7, 7, 7}, func(e, _ int) uint64 { return uint64(e) })),
		withBox("cmap", cmapBody([3]int{0, 1, 0}, [3]int{1, 1, 1}, [3]int{2, 1, 2})))
}

func channelConstructs(t *testing.T) []channelConstruct {
	t.Helper()
	sub, four := readOracle(t, "sycc420.jp2"), readOracle(t, "sycc420-four.jp2")
	row := func(channel, typ, assoc uint16) [3]uint16 { return [3]uint16{channel, typ, assoc} }
	srgb := replacedBox("colr", enumColr(16))
	swap := replacedBox("cdef", cdefBody(row(0, 0, 1), row(1, 0, 3), row(2, 0, 2)))
	opacity := replacedBox("cdef", cdefBody(row(0, 0, 1), row(1, 0, 2), row(2, 0, 3), row(3, 1, 0)))
	return []channelConstruct{
		{"labeled sRGB, each channel through a palette", editJP2(t, sub, edits(srgb, identityPalette())), sub, false},
		{"no color specification box, each channel through a palette", editJP2(t, sub, edits(withoutBox("colr"), identityPalette())), sub, false},
		{"labeled sRGB, Cb and Cr in the other order", editJP2(t, sub, edits(srgb, swap)), editJP2(t, sub, swap), true},
		{"labeled sRGB, the luma the second color", editJP2(t, sub, edits(srgb, replacedBox("cdef", cdefBody(row(0, 0, 2), row(1, 0, 1), row(2, 0, 3))))), nil, false},
		{"labeled sRGB, a fourth channel a straight opacity", editJP2(t, four, edits(srgb, opacity)), nil, false},
		{"labeled sRGB, a fourth channel nothing describes", editJP2(t, four, srgb), nil, false},
	}
}

// TestMatchOpenJPEGReadsTheChannelsByTheirShapeNotTheComponents: what
// Config.MatchOpenJPEG goes by is the three channels of the image, in the
// order the channel definition box gives and whether or not a palette is
// between the components and them, as opj_decompress goes by the components
// it has once it has applied those boxes. Through a palette that changes no
// value, the image is that of the file with none. With Cb and Cr in the other
// order it is that of the file labeled sYCC with the same box. Where the box
// makes the luma the second color the first channel is subsampled, and where
// there is a fourth channel there are not three: the option changes nothing.
// Without the option the palette's values and the stored samples come back
// under the label, as they did.
func TestMatchOpenJPEGReadsTheChannelsByTheirShapeNotTheComponents(t *testing.T) {
	for _, c := range channelConstructs(t) {
		t.Run(c.name, func(t *testing.T) {
			got := decodeBytes(t, c.file)
			matched, err := DecodeConfig(bytes.NewReader(c.file), &Config{MatchOpenJPEG: true})
			if err != nil {
				t.Fatalf("with MatchOpenJPEG: %v", err)
			}
			if c.like == nil {
				if !reflect.DeepEqual(matched, got) {
					t.Error("with MatchOpenJPEG the image is not the one Decode returns")
				}
				return
			}
			like, err := DecodeConfig(bytes.NewReader(c.like), &Config{MatchOpenJPEG: true})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(matched, like) {
				t.Error("with MatchOpenJPEG the image is not the one of the same channels labeled sYCC")
			}
			if reflect.DeepEqual(got, matched) {
				t.Error("Decode returns the image the option returns, of a file whose label it believes")
			}
			if _, ok := got.(*image.RGBA); !ok {
				t.Errorf("Decode returns a %T", got)
			}
		})
	}
}

// TestOpenJPEGReadsLumaAndChromaAsSYCCWhateverTheLabel runs opj_decompress
// on every file of the three tests above, and holds what they take from it.
// Under each label over 4:2:0 or 4:2:2 it writes the files it writes for the
// codestream alone, CMYK and YCCK among them, and another image only under
// CIELab; Decode with Config.MatchOpenJPEG is that image, in every sample
// but one this build of it may cut either way (requireTheBuildsPicture). Of
// the shapes
// it converts nothing of it writes, under a label the option stores, what it
// writes for the codestream alone. A palette that changes no value changes
// nothing of its image, and with Cb and Cr in the other order its image is
// that of the same file labeled sYCC. At a reduction it goes by the shape as
// much, and the option's image is its own where the image has no offset,
// and is not where it has one. A restricted profile it applies after
// converting, which is another image, and the option's is that of the
// codestream; over three components of one size it applies the profile
// alone, and the option returns the stored samples. That part needs the
// conformance files, for a profile.
func TestOpenJPEGReadsLumaAndChromaAsSYCCWhateverTheLabel(t *testing.T) {
	tool := openJPEG(t)
	same := func(a, b map[string][]byte) bool {
		if len(a) != len(b) || len(a) == 0 {
			return false
		}
		for name, data := range a {
			if !bytes.Equal(data, b[name]) {
				return false
			}
		}
		return true
	}
	colors := func(t *testing.T, ppm []byte) (w, h, maxv int, rgb []int) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "out.ppm")
		if err := os.WriteFile(path, ppm, 0o644); err != nil {
			t.Fatal(err)
		}
		w, h, _, maxv, rgb = readOracleRaster(t, path)
		return w, h, maxv, rgb
	}
	for _, f := range convertedFiles() {
		cs := f.codestream(t)
		_, alone := opjOutput(t, tool, cs)
		if alone["out.ppm"] == nil || len(alone) != 1 {
			t.Fatalf("%s: opj_decompress wrote %d files for the codestream", f.name, len(alone))
		}
		bands := opjBandsOf(t, cs, f.bits, image.Rectangle{}, 0)
		for _, l := range chromaLabels() {
			t.Run(f.name+", "+l.name, func(t *testing.T) {
				file := l.file(t, cs)
				text, files := opjOutput(t, tool, file)
				if l.name == "EnumCS 14" {
					if files["out.ppm"] == nil || same(files, alone) {
						t.Errorf("opj_decompress does not write another image under CIELab\n%s", text)
					}
					return
				}
				if !same(files, alone) {
					t.Fatalf("opj_decompress does not write the codestream's image under this label\n%s", text)
				}
				if l.refused != "" {
					return
				}
				matched, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
				if err != nil {
					t.Fatalf("with MatchOpenJPEG: %v", err)
				}
				w, h, maxv, rgb := colors(t, files["out.ppm"])
				requireTheBuildsPicture(t, "with MatchOpenJPEG", matched, w, h, maxv, rgb, bands)
			})
		}
	}

	for _, name := range unconvertedShapes {
		cs := codestreamOf(t, readOracle(t, name))
		_, alone := opjOutput(t, tool, cs)
		for _, l := range storedLabels() {
			t.Run(name+", "+l.name, func(t *testing.T) {
				text, files := opjOutput(t, tool, l.file(t, cs))
				if !same(files, alone) {
					t.Errorf("opj_decompress does not write the codestream's files under this label\n%s", text)
				}
			})
		}
	}

	sub := readOracle(t, "sycc420.jp2")
	for _, c := range channelConstructs(t) {
		t.Run(c.name, func(t *testing.T) {
			text, files := opjOutput(t, tool, c.file)
			if c.like == nil {
				if files["out.ppm"] != nil {
					t.Errorf("opj_decompress writes an image\n%s", text)
				}
				return
			}
			_, like := opjOutput(t, tool, c.like)
			if !same(files, like) {
				t.Fatalf("opj_decompress does not write the image of the same channels labeled sYCC\n%s", text)
			}
			matched, err := DecodeConfig(bytes.NewReader(c.file), &Config{MatchOpenJPEG: true})
			if err != nil {
				t.Fatalf("with MatchOpenJPEG: %v", err)
			}
			w, h, maxv, rgb := colors(t, files["out.ppm"])
			// The channels it converts: the stored planes, the two color
			// differences in the order the file gives them.
			stored := storedColors(t, sub)
			if c.swapped {
				stored[1], stored[2] = stored[2], stored[1]
			}
			requireTheBuildsPicture(t, "with MatchOpenJPEG", matched, w, h, maxv, rgb, opjBandsOfTriples(18, opjPairs(t, sub, stored), 8))
		})
	}

	// At a reduction opj_decompress goes by the shape as much: under sRGB it
	// writes what it writes for the codestream alone, and the option's image
	// is that one, no sample differing, of an image with an offset as of one
	// with none. opj_decompress pairs the samples of that resolution in
	// order, beginning by whether the offset of the image at full size is
	// odd, and so does the option (openjpegPairing).
	reduced := func(t *testing.T, data []byte, reduce int) []byte {
		t.Helper()
		dir := t.TempDir()
		in, out := filepath.Join(dir, "in.j2k"), filepath.Join(dir, "out.ppm")
		if err := os.WriteFile(in, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command(tool, "-i", in, "-o", out, "-r", fmt.Sprint(reduce)).CombinedOutput(); err != nil {
			t.Fatalf("opj_decompress -r %d: %v\n%s", reduce, err, b[max(0, len(b)-600):])
		}
		ppm, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return ppm
	}
	for _, f := range convertedFiles() {
		cs := f.codestream(t)
		file := colorFile(t, "jp2 ", cs, enumColr(16))
		for reduce := 1; reduce <= f.levels; reduce++ {
			t.Run(fmt.Sprintf("%s, reduce %d", f.name, reduce), func(t *testing.T) {
				ppm := reduced(t, file, reduce)
				if !bytes.Equal(ppm, reduced(t, cs, reduce)) {
					t.Fatal("opj_decompress does not write the codestream's image under sRGB")
				}
				matched, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true, ReduceResolution: reduce})
				if err != nil {
					t.Fatalf("with MatchOpenJPEG: %v", err)
				}
				w, h, maxv, rgb := colors(t, ppm)
				requireTheBuildsPicture(t, fmt.Sprintf("with MatchOpenJPEG, an image at %v", f.off), matched, w, h, maxv, rgb,
					opjBandsOf(t, cs, f.bits, image.Rectangle{}, reduce))
			})
		}
	}

	t.Run("a restricted profile", func(t *testing.T) {
		root, err := isoConformanceRoot()
		if err != nil {
			t.Skip(err)
		}
		// file5.jp2 gives its color by a restricted ICC profile of three
		// channels in its first color specification box.
		data, err := os.ReadFile(filepath.Join(root, "input", "conformance", "file5.jp2"))
		if err != nil {
			t.Fatal(err)
		}
		md, err := DecodeMetadata(bytes.NewReader(data))
		if err != nil || len(md.ICCProfile) == 0 {
			t.Fatalf("file5.jp2 gives no profile (%v)", err)
		}
		cs := codestreamOf(t, sub)
		file := colorFile(t, "jp2 ", cs, append([]byte{2, 0, 0}, md.ICCProfile...))
		_, alone := opjOutput(t, tool, cs)
		text, files := opjOutput(t, tool, file)
		if files["out.ppm"] == nil || same(files, alone) {
			t.Errorf("opj_decompress does not write another image under a profile\n%s", text)
		}
		matched, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
		want, werr := DecodeConfig(bytes.NewReader(cs), &Config{MatchOpenJPEG: true})
		if err != nil || werr != nil || !reflect.DeepEqual(matched, want) {
			t.Errorf("with MatchOpenJPEG the image is not the one of the codestream alone (%v, %v)", err, werr)
		}

		// Over three components of one size opj_decompress converts
		// nothing by their shape, and the profile alone makes its picture
		// another than the stored samples, which are what the option
		// returns: this package applies no profile.
		plain := colorFile(t, "jp2 ", codestreamOf(t, readOracle(t, "sycc.jp2")), append([]byte{2, 0, 0}, md.ICCProfile...))
		text, files = opjOutput(t, tool, plain)
		if files["out.ppm"] == nil || len(files) != 1 {
			t.Fatalf("opj_decompress wrote %d files of three components under a profile\n%s", len(files), text)
		}
		matched, err = DecodeConfig(bytes.NewReader(plain), &Config{MatchOpenJPEG: true})
		if err != nil {
			t.Fatalf("with MatchOpenJPEG, three components under a profile: %v", err)
		}
		requireColors(t, "with MatchOpenJPEG, three components under a profile", matched, 8, storedColors(t, plain))
		_, _, _, theirs := rasterOf(t, files["out.ppm"])
		if n, _, _ := differing(imageColors(t, matched, 8), theirs); n == 0 {
			t.Errorf("opj_decompress writes the stored samples under a profile it applied to the other file")
		} else {
			t.Logf("opj_decompress applies the profile: %d of %d samples are not the stored ones", n, len(theirs))
		}
	})
}

// oneGridFile is a file of opj_compress whose three components are on one
// grid that is subsampled, the first with the others. opj_decompress 2.5.4
// reads the three as sYCC and cannot convert them: where the grid is as far
// apart across as down (everyLabel) whatever the file names, and otherwise
// where it names sYCC. It says so ("color_sycc_to_rgb CAN NOT CONVERT") and
// writes one picture, of the stored samples at the components' size.
type oneGridFile struct {
	name       string
	w, h       int // of the image
	x0, y0     int // XOsiz and YOsiz
	dx, dy     int
	everyLabel bool
	levels     int // decomposition levels opj_compress was asked for, less one: -n
}

var oneGridFiles = []oneGridFile{
	{"sycc-luma-2x1.jp2", 12, 8, 0, 0, 2, 1, false, 2},
	{"sycc-luma-1x2.jp2", 12, 8, 0, 0, 1, 2, false, 2},
	{"sycc-luma-4x4.jp2", 12, 8, 0, 0, 4, 4, true, 1},
	{"sycc-luma-2x2.jp2", 12, 8, 0, 0, 2, 2, true, 2},

	// With an image offset that is no multiple of the grid's spacing the
	// first sample is not at the first pixel, and the components are
	// smaller than those of the same image at (0, 0).
	//
	// Odd both ways: the first row and the first column are in front of the
	// first sample. 5x4 samples, and at (0, 0) 6x5.
	{"sycc-luma-2x2-off31.jp2", 11, 9, 3, 1, 2, 2, true, 2},
	// Odd across a grid that is not as far apart across as down, which
	// opj_decompress converts under e-sYCC: 5x9 samples, and at (0, 0) 6x9.
	{"sycc-luma-2x1-off10.jp2", 11, 9, 1, 0, 2, 1, false, 2},
	// Two columns and three rows in front of the first sample, where a
	// spacing of two leaves one at most, so the way across is not the way
	// down: 3x2 samples, and at (0, 0) 4x3.
	{"sycc-luma-4x4-off65.jp2", 13, 9, 6, 5, 4, 4, true, 1},
}

// remade has opj_compress write the file again from the samples it was made
// from (testdata/README): sample i of plane c is syccSample(c, i).
func (f oneGridFile) remade(t *testing.T) []byte {
	t.Helper()
	grid := fmt.Sprintf("%dx%d", f.dx, f.dy)
	return opjCompressRaw(t, syccRaw(f.w*f.h/(f.dx*f.dy), 3), "-F", fmt.Sprintf("%d,%d,3,8,u@%s:%s:%s", f.w, f.h, grid, grid, grid),
		"-n", fmt.Sprint(f.levels), "-d", fmt.Sprintf("%d,%d", f.x0, f.y0))
}

// syccRaw is the raw input of planes of which the first has n samples and
// each further one as many as given, or n: sample i of plane c is
// syccSample(c, i).
func syccRaw(n, planes int, further ...int) []byte {
	var raw []byte
	for c := 0; c < planes; c++ {
		count := n
		if c > 0 && c <= len(further) {
			count = further[c-1]
		}
		for i := 0; i < count; i++ {
			raw = append(raw, syccSample(c, i))
		}
	}
	return raw
}

// oneGridLabels are what such a file names: sYCC as opj_compress wrote it,
// sRGB, gray, e-sYCC, CMY, a number that names nothing, and nothing.
var oneGridLabels = []int{18, 16, 17, 24, 11, 99, -1}

func (f oneGridFile) labeled(t *testing.T, enumCS int) []byte {
	t.Helper()
	file := readOracle(t, f.name)
	if enumCS < 0 {
		return codestreamOf(t, file)
	}
	return editJP2(t, file, replacedBox("colr", enumColr(uint32(enumCS))))
}

// openjpegCannot reports whether opj_decompress says it cannot convert the
// file under a label.
func (f oneGridFile) openjpegCannot(enumCS int) bool { return f.everyLabel || enumCS == 18 }

// matched is what Config.MatchOpenJPEG returns for the file under a label:
// the stored samples, but under e-sYCC over a grid opj_decompress does not
// take for sYCC's, where it converts with color_esycc_to_rgb.
func (f oneGridFile) matched(t *testing.T, file []byte, enumCS int) [][]int32 {
	t.Helper()
	want := storedColors(t, file)
	if enumCS == 24 && !f.everyLabel {
		convertEYCCAsOpenJPEG(want, 8)
	}
	return want
}

// samplePixels returns the size of the components and, for each sample of
// one in turn, the pixel of the image at the sample's own place: sample
// (i, j) of the grid is at (i*dx, j*dy), and the first pixel at (x0, y0).
func (f oneGridFile) samplePixels() (w, h int, at []int) {
	x1, y1 := f.x0+f.w, f.y0+f.h
	for j := ceilDiv(f.y0, f.dy); j*f.dy < y1; j++ {
		for i := ceilDiv(f.x0, f.dx); i*f.dx < x1; i++ {
			at = append(at, (j*f.dy-f.y0)*f.w+i*f.dx-f.x0)
		}
	}
	return ceilDiv(x1, f.dx) - ceilDiv(f.x0, f.dx), ceilDiv(y1, f.dy) - ceilDiv(f.y0, f.dy), at
}

// sampleOver returns which sample of a component is over a pixel of the
// image: the last at or before it, across and down, and the first where the
// pixel is in front of that.
func (f oneGridFile) sampleOver(x, y int) (i, j int) {
	return max(0, (f.x0+x)/f.dx-ceilDiv(f.x0, f.dx)), max(0, (f.y0+y)/f.dy-ceilDiv(f.y0, f.dy))
}

// atComponents returns the colors of an image at the place of each sample of
// the components: the picture opj_decompress writes, which has the
// components' size.
func (f oneGridFile) atComponents(t *testing.T, m image.Image) (w, h int, rgb []int) {
	t.Helper()
	all := imageColors(t, m, 8)
	w, h, at := f.samplePixels()
	for _, p := range at {
		rgb = append(rgb, all[3*p:3*p+3]...)
	}
	return w, h, rgb
}

// TestMatchOpenJPEGReturnsOneSubsampledGridAsStored: three components that
// are all subsampled alike are with Config.MatchOpenJPEG the stored samples
// wherever opj_decompress cannot convert them, a file that names sYCC or
// e-sYCC among them, which is the one picture it writes; and under e-sYCC
// over 2x1 or 1x2, where it converts with color_esycc_to_rgb, that
// conversion. The image keeps the size of the image, each sample at the
// pixels it covers, where OpenJPEG's has the size of the components: every
// pixel of the image is the one of the picture checked in that is over it.
//
// Without the option nothing changes: a file that names sYCC or e-sYCC is
// converted as the standard has it, and any other is as it is stored.
func TestMatchOpenJPEGReturnsOneSubsampledGridAsStored(t *testing.T) {
	for _, f := range oneGridFiles {
		for _, enumCS := range oneGridLabels {
			t.Run(fmt.Sprintf("%s, EnumCS %d", f.name, enumCS), func(t *testing.T) {
				file := f.labeled(t, enumCS)
				matched, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
				if err != nil {
					t.Fatalf("with MatchOpenJPEG: %v", err)
				}
				if matched.Bounds() != image.Rect(0, 0, f.w, f.h) {
					t.Fatalf("with MatchOpenJPEG the image is %v, and the file's is %dx%d", matched.Bounds(), f.w, f.h)
				}
				requireColors(t, "with MatchOpenJPEG", matched, 8, f.matched(t, file, enumCS))
				if costed, _, err := DecodeConfigCost(bytes.NewReader(file), &Config{MatchOpenJPEG: true}); err != nil || !reflect.DeepEqual(costed, matched) {
					t.Errorf("DecodeConfigCost with MatchOpenJPEG does not return the image DecodeConfig returns (%v)", err)
				}
				if f.openjpegCannot(enumCS) || enumCS != 24 {
					pw, ph, _, _, picture := readOracleRaster(t, filepath.Join("testdata", "oracle", strings.TrimSuffix(f.name, ".jp2")+".ppm"))
					w, h, got := f.atComponents(t, matched)
					if n, _, at := differing(got, picture); w != pw || h != ph || n != 0 {
						t.Errorf("with MatchOpenJPEG the image has %dx%d samples of which %d are not those of OpenJPEG's picture of %dx%d (the first in pixel %d)", w, h, n, pw, ph, at/3)
					}
					// Each pixel has the sample over it, and not only
					// the pixel at the sample's own place.
					for i, v := range imageColors(t, matched, 8) {
						x, y := i/3%f.w, i/3/f.w
						sx, sy := f.sampleOver(x, y)
						if over := picture[3*(sy*pw+sx)+i%3]; v != over {
							t.Fatalf("with MatchOpenJPEG channel %d of pixel (%d,%d) is %d, and the sample of OpenJPEG's picture over it %d", i%3, x, y, v, over)
						}
					}
				}

				// Without the option, as before: gray over three channels
				// is refused, and any other is the label's conversion of
				// the stored samples, or those where it has none.
				got, err := Decode(bytes.NewReader(file))
				if enumCS == 17 {
					if err == nil || !strings.Contains(err.Error(), "the color specification box names (EnumCS 17) has 1") {
						t.Errorf("Decode says %v of three channels called gray", err)
					}
					return
				}
				if err != nil {
					t.Fatalf("Decode: %v", err)
				}
				md, err := DecodeMetadata(bytes.NewReader(file))
				if err != nil {
					t.Fatal(err)
				}
				want := storedColors(t, file)
				if conv := getColorConversion(md.ColorSpace); conv != nil {
					conv(want, 8)
				}
				if converts := enumCS == 18 || enumCS == 24 || enumCS == 11; converts == reflect.DeepEqual(want, storedColors(t, file)) {
					t.Errorf("Decode converts the samples: %v", !converts)
				}
				requireColors(t, "Decode", got, 8, want)
			})
		}
	}

	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		for _, f := range oneGridFiles {
			if again := f.remade(t); !bytes.Equal(again, readOracle(t, f.name)) {
				t.Errorf("opj_compress writes %d bytes that are not %s", len(again), f.name)
			}
			for _, enumCS := range oneGridLabels {
				file := f.labeled(t, enumCS)
				what := fmt.Sprintf("%s, EnumCS %d", f.name, enumCS)
				text, files := opjOutput(t, tool, file)
				if files["out.ppm"] == nil || len(files) != 1 {
					t.Fatalf("%s: opj_decompress wrote %d files\n%s", what, len(files), text)
				}
				if said := strings.Contains(text, "color_sycc_to_rgb") && strings.Contains(text, "CAN NOT CONVERT"); said != f.openjpegCannot(enumCS) {
					t.Errorf("%s: opj_decompress says it cannot convert: %v\n%s", what, said, text)
				}
				matched, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
				if err != nil {
					t.Fatalf("%s, with MatchOpenJPEG: %v", what, err)
				}
				pw, ph, _, picture := rasterOf(t, files["out.ppm"])
				w, h, got := f.atComponents(t, matched)
				if w != pw || h != ph {
					t.Errorf("%s: opj_decompress writes %dx%d, and the components are %dx%d", what, pw, ph, w, h)
					continue
				}
				if enumCS == 24 && !f.openjpegCannot(enumCS) {
					// It converts, in floats: its picture is held to what
					// its source can give of the stored samples, which the
					// planes have at the place of each.
					stored := make([][]int32, 3)
					_, _, at := f.samplePixels()
					for c, plane := range storedColors(t, file) {
						for _, p := range at {
							stored[c] = append(stored[c], plane[p])
						}
					}
					requireABuildOfOpenJPEG(t, what, opjBandsOfTriples(24, stored, 8), picture, got)
					continue
				}
				if n, _, at := differing(got, picture); n != 0 {
					t.Errorf("%s: %d of %d samples are not opj_decompress's, which are the stored ones (the first in pixel %d)", what, n, len(picture), at/3)
				}
			}
		}

		// Four components of which the file calls the first three sYCC:
		// opj_decompress converts those and writes the fourth with them.
		four := readOracle(t, "sycc420-four.jp2")
		text, files := opjOutput(t, tool, four)
		if len(files) != 1 || files["out.ppm"] == nil {
			t.Fatalf("opj_decompress does not write sycc420-four.jp2 as one picture\n%s", text)
		}
		body := pamBody(t, files["out.ppm"], 12, 8)
		matched, err := DecodeConfig(bytes.NewReader(four), &Config{MatchOpenJPEG: true})
		if err != nil {
			t.Fatalf("sycc420-four.jp2, with MatchOpenJPEG: %v", err)
		}
		rgba, ok := matched.(*image.RGBA)
		if !ok || len(rgba.Pix) != len(body) {
			t.Fatalf("with MatchOpenJPEG sycc420-four.jp2 is a %T, and opj_decompress's picture has %d bytes", matched, len(body))
		}
		// The three it converts are held to what its source can give, and
		// the fourth, which it converts nothing of, to the sample.
		var theirs, ours []int
		for i := 0; i < len(body); i += 4 {
			theirs = append(theirs, int(body[i]), int(body[i+1]), int(body[i+2]))
			ours = append(ours, int(rgba.Pix[i]), int(rgba.Pix[i+1]), int(rgba.Pix[i+2]))
			if body[i+3] != rgba.Pix[i+3] {
				t.Fatalf("with MatchOpenJPEG the fourth channel of pixel %d of sycc420-four.jp2 is %d, and opj_decompress's %d", i/4, rgba.Pix[i+3], body[i+3])
			}
		}
		requireABuildOfOpenJPEG(t, "sycc420-four.jp2", opjBandsOf(t, four, 8, image.Rectangle{}, 0), theirs, ours)

		// All four on one subsampled grid: it cannot convert, and writes
		// the four as stored in one picture, which is the one checked in.
		name := "sycc-luma-2x2-four.jp2"
		if again := opjCompressRaw(t, syccRaw(24, 4), "-F", "12,8,4,8,u@2x2:2x2:2x2:2x2", "-n", "1"); !bytes.Equal(again, readOracle(t, name)) {
			t.Errorf("opj_compress writes %d bytes that are not %s", len(again), name)
		}
		text, files = opjOutput(t, tool, readOracle(t, name))
		if len(files) != 1 || !bytes.Equal(files["out.ppm"], readOracle(t, "sycc-luma-2x2-four.ppm")) || !strings.Contains(text, "CAN NOT CONVERT") {
			t.Errorf("opj_decompress does not write %s as the picture checked in, saying it cannot convert\n%s", name, text)
		}

		// The fourth on another grid than the first: it converts the three
		// and writes the four apart, which is no picture.
		name = "sycc420-four-sub.jp2"
		if again := opjCompressRaw(t, syccRaw(96, 4, 24, 24, 24), "-F", "12,8,4,8,u@1x1:2x2:2x2:2x2", "-n", "1"); !bytes.Equal(again, readOracle(t, name)) {
			t.Errorf("opj_compress writes %d bytes that are not %s", len(again), name)
		}
		text, files = opjOutput(t, tool, readOracle(t, name))
		if len(files) != 4 || files["out_3.pgm"] == nil || strings.Contains(text, "CAN NOT CONVERT") {
			t.Errorf("opj_decompress writes %d files of %s\n%s", len(files), name, text)
		}
	})
}

// TestMatchOpenJPEGAndAFourthChannelOnAnotherGrid: of four channels whose
// first three a file calls sYCC, opj_decompress writes one picture where the
// fourth is on the grid of the first, and Config.MatchOpenJPEG returns it.
// With all four on one subsampled grid that is the stored samples, which
// sycc-luma-2x2-four.ppm is, at the components' size. With the three at
// 4:2:0 and the fourth on the chroma's grid opj_decompress writes four
// components apart, which is no picture, and the option goes by the label
// as it did: the standard's conversion, which is what Decode returns.
func TestMatchOpenJPEGAndAFourthChannelOnAnotherGrid(t *testing.T) {
	file := readOracle(t, "sycc-luma-2x2-four.jp2")
	matched, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
	if err != nil {
		t.Fatalf("with MatchOpenJPEG: %v", err)
	}
	rgba, ok := matched.(*image.RGBA)
	if !ok || rgba.Rect != image.Rect(0, 0, 12, 8) {
		t.Fatalf("with MatchOpenJPEG the image is a %T of %v", matched, matched.Bounds())
	}
	body := pamBody(t, readOracle(t, "sycc-luma-2x2-four.ppm"), 6, 4)
	for i := 0; i < 6*4; i++ {
		at := rgba.PixOffset(i%6*2, i/6*2)
		if got, want := rgba.Pix[at:at+4], body[4*i:4*i+4]; !bytes.Equal(got, want) {
			t.Fatalf("with MatchOpenJPEG sample (%d,%d) of the components is %v, and OpenJPEG's picture has %v", i%6, i/6, got, want)
		}
	}
	standard := storedColors(t, file)
	convertSYCCToRGB(standard, 8)
	requireColors(t, "Decode", decodeBytes(t, file), 8, standard)

	file = readOracle(t, "sycc420-four-sub.jp2")
	matched, err = DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
	if err != nil {
		t.Fatalf("with MatchOpenJPEG: %v", err)
	}
	if got := decodeBytes(t, file); !reflect.DeepEqual(matched, got) {
		t.Errorf("with MatchOpenJPEG the image of four channels on two grids is not the %T Decode returns", got)
	}
	standard = storedColors(t, file)
	convertSYCCToRGB(standard, 8)
	requireColors(t, "with MatchOpenJPEG", matched, 8, standard)
	if theirs := asOpenJPEGConverts(t, file, 8); reflect.DeepEqual(theirs, standard) {
		t.Error("the standard's conversion of the file is OpenJPEG's: it shows nothing")
	}
}

// areaPictures are pictures opj_decompress -d wrote of decode areas of files
// it converts by their shape (testdata/README): the file, the area in the
// image's coordinates, as Config.DecodeArea has it, how many resolutions
// down (-r), the picture, and whether that picture is another than the same
// part of its picture of the whole file.
var areaPictures = []struct {
	file    string
	area    image.Rectangle
	reduce  int
	picture string
	apart   bool
}{
	// The image at (3,1): an area at (5,3) of the reference grid, odd both
	// ways, and one at (4,2), past the image's own first column and row.
	{"nolabel-420-tiles.j2k", image.Rect(2, 2, 9, 7), 0, "nolabel-420-tiles.area-2-2-9-7.ppm", true},
	{"nolabel-420-tiles.j2k", image.Rect(1, 1, 8, 6), 0, "nolabel-420-tiles.area-1-1-8-6.ppm", false},
	{"nolabel-422-off.j2k", image.Rect(2, 2, 9, 7), 0, "nolabel-422-off.area-2-2-9-7.ppm", true},
	{"sycc422.jp2", image.Rect(1, 1, 8, 6), 0, "sycc422.area-1-1-8-6.ppm", true},
	{"sycc420.jp2", image.Rect(1, 1, 8, 6), 0, "sycc420.area-1-1-8-6.ppm", true},
	// A resolution down, where it asks the corner at full size whether it
	// is odd: (5,3), (3,2) and (4,5).
	{"nolabel-420-tiles.j2k", image.Rect(2, 2, 9, 7), 1, "nolabel-420-tiles.area-2-2-9-7.r1.ppm", true},
	{"nolabel-422-off.j2k", image.Rect(2, 2, 9, 7), 1, "nolabel-422-off.area-2-2-9-7.r1.ppm", true},
	{"nolabel-420-behind.j2k", image.Rect(1, 2, 6, 8), 1, "nolabel-420-behind.area-1-2-6-8.r1.ppm", true},
}

// areaAt returns where a decode area of an image at off is in the image
// decoded reduce resolutions down (decodeRegion).
func areaAt(off image.Point, area image.Rectangle, reduce int) image.Rectangle {
	return image.Rect(
		reducedExtent(off.X, off.X+area.Min.X, reduce), reducedExtent(off.Y, off.Y+area.Min.Y, reduce),
		reducedExtent(off.X, off.X+area.Max.X, reduce), reducedExtent(off.Y, off.Y+area.Max.Y, reduce))
}

// TestMatchOpenJPEGOfAnAreaIsOpenJPEGsPictureOfIt: a decode area with
// Config.MatchOpenJPEG is the picture opj_decompress -d writes of that area,
// no sample differing from the eight kept, at full size and a resolution
// down. opj_decompress
// makes the area the image, so where the area's corner is at an odd column
// or row of the reference grid the first column or row of its picture has a
// Cb and Cr of 0, and the picture is not that part of its picture of the
// whole file: seven of the eight here are not, and the eighth, whose corner
// is at even places at full size, is.
//
// Without the option the same area of the same file is that part of the
// decode of the whole file, as it is for every file: the option is what
// makes an area another picture, and only of a file it converts as 4:2:2 or
// 4:2:0.
//
// A file at 4:4:4 has no such column or row, and an area of it is that part
// of the picture of the whole file, for the option as for opj_decompress.
//
// Where the tools are on PATH, opj_decompress writes the eight again, and
// is asked for the ten areas of syccAreas of each of the seven Part 1
// codestreams it converts by shape, at each resolution, the codestream alone
// and labeled sRGB: 300 requests, and in the 244 of them it writes a picture
// of within its samples, that picture is the option's image of the request.
// The build installed is held as every build is (requireABuildOfOpenJPEG):
// to the picture kept, or to the option's image, in every sample but one
// whose exact value is within its rounding of the cut, where it may write
// the other of two.
// Of the 32 that hold no sample of the color differences it fails, each,
// where the option returns an image
// (TestMatchOpenJPEGConvertsWhereOpenJPEGDecodesNoChroma; of some areas with
// no row of them it writes one row, none of them among these:
// TestMatchOpenJPEGWithNoChromaSampleReturnsItsImageWhateverOpenJPEGWrites); where its loops
// read past the color differences it has, it writes a picture and the option
// refuses (TestMatchOpenJPEGRefusesAReductionOpenJPEGReadsPastItsChromaFor);
// and of a codestream of HT code-blocks it writes no picture of an area that
// can be held to, the samples themselves being lost, so those two files are
// held without it only, to its conversion of their own samples
// (TestAnAreaOrAReductionWithMatchOpenJPEGIsTheConversionOfItsPlanes), and
// an area of HT code-blocks to the same area of a Part 1 codestream that
// holds the same samples
// (TestMatchOpenJPEGPairsAnAreaOfHTCodeBlocksAsOneOfPart1).
func TestMatchOpenJPEGOfAnAreaIsOpenJPEGsPictureOfIt(t *testing.T) {
	offsets := map[string]image.Point{}
	for _, f := range convertedFiles() {
		offsets[f.name] = f.off
	}
	for _, p := range areaPictures {
		file, area := readOracle(t, p.file), p.area
		w, h, _, maxv, rgb := readOracleRaster(t, filepath.Join("testdata", "oracle", p.picture))
		got, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true, DecodeArea: &area, ReduceResolution: p.reduce})
		if err != nil {
			t.Fatalf("%s: %v", p.picture, err)
		}
		requireOpenJPEGsPicture(t, p.picture, got, w, h, maxv, rgb)

		bits := 0
		for 1<<bits-1 < maxv {
			bits++
		}
		at := areaAt(offsets[p.file], area, p.reduce)
		for _, option := range []bool{true, false} {
			whole, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: option, ReduceResolution: p.reduce})
			if err != nil {
				t.Fatalf("%s: %v", p.file, err)
			}
			part, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: option, DecodeArea: &area, ReduceResolution: p.reduce})
			if err != nil {
				t.Fatalf("%s: %v", p.picture, err)
			}
			n, _, _ := differing(interleaved(cropped(colorPlanes(imageColors(t, whole, bits)), whole.Bounds().Dx(), at)), imageColors(t, part, bits))
			if apart := option && p.apart; (n != 0) != apart {
				t.Errorf("%s, MatchOpenJPEG %v: %d samples are not those of the same part of the whole file's image, and apart is %v", p.picture, option, n, apart)
			}
		}
	}

	// 4:4:4 has a color difference sample at every pixel: an area of it at
	// an odd corner is that part of the picture of the whole file.
	full, odd := readOracle(t, "sycc.jp2"), image.Rect(1, 1, 8, 6)
	fw, _, _, fmaxv, frgb := readOracleRaster(t, filepath.Join("testdata", "oracle", "sycc.ppm"))
	part, err := DecodeConfig(bytes.NewReader(full), &Config{MatchOpenJPEG: true, DecodeArea: &odd})
	if err != nil {
		t.Fatalf("sycc.jp2, area %v: %v", odd, err)
	}
	requireOpenJPEGsPicture(t, "sycc.jp2, an area at an odd corner", part, odd.Dx(), odd.Dy(), fmaxv,
		interleaved(cropped(colorPlanes(frgb), fw, odd)))

	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		// picture is what opj_decompress -d -r writes of an area, or nil,
		// and what it printed.
		picture := func(t *testing.T, file []byte, off image.Point, area image.Rectangle, reduce int) ([]byte, string) {
			t.Helper()
			dir := t.TempDir()
			in, out := filepath.Join(dir, "in.j2k"), filepath.Join(dir, "out.ppm")
			if err := os.WriteFile(in, file, 0o644); err != nil {
				t.Fatal(err)
			}
			a := area.Add(off)
			args := []string{"-i", in, "-o", out, "-d", fmt.Sprintf("%d,%d,%d,%d", a.Min.X, a.Min.Y, a.Max.X, a.Max.Y)}
			if reduce > 0 {
				args = append(args, "-r", fmt.Sprint(reduce))
			}
			b, err := exec.Command(tool, args...).CombinedOutput()
			if err != nil {
				return nil, string(b)
			}
			return readOracleBytes(t, out), string(b)
		}
		theirs, text := picture(t, full, image.Point{}, odd, 0)
		if theirs == nil {
			t.Fatalf("opj_decompress -d of sycc.jp2 writes no picture\n%s", text)
		}
		_, _, _, rgb := rasterOf(t, theirs)
		requireABuildOfOpenJPEG(t, "opj_decompress -d of sycc.jp2, and that part of sycc.ppm", opjBandsOf(t, full, 8, odd, 0), rgb,
			interleaved(cropped(colorPlanes(frgb), fw, odd)))
		other := 0
		for _, p := range areaPictures {
			cs := codestreamOf(t, readOracle(t, p.file))
			again, text := picture(t, cs, offsets[p.file], p.area, p.reduce)
			if again == nil {
				t.Errorf("opj_decompress -d writes no picture where %s is kept\n%s", p.picture, text)
				continue
			}
			_, _, maxv, rgb := rasterOf(t, again)
			_, _, _, _, kept := readOracleRaster(t, filepath.Join("testdata", "oracle", p.picture))
			other += requireABuildOfOpenJPEG(t, p.picture, opjBandsOf(t, cs, depthOf(maxv), p.area, p.reduce), rgb, kept)
		}
		requests, equal, empty, none, past := 0, 0, 0, 0, 0
		for _, f := range convertedFiles() {
			cs := f.codestream(t)
			// HT code-blocks: opj_decompress -d 2.5.4 returns every sample
			// of a tile the area holds only a part of as the middle of the
			// range, in each component and before any conversion, where its
			// decode of the whole file has the image. That is no picture of
			// the area to hold a conversion to, and such a file is left out
			// for as long as it does so.
			if parseHeader(t, cs).CodingStyle.UsesHT() {
				area := image.Rect(0, 0, 5, 3) // at even places: paired as the whole image is
				theirs, text := picture(t, cs, f.off, area, 0)
				_, files := opjOutput(t, tool, cs)
				whole, part := filepath.Join(t.TempDir(), "whole.ppm"), filepath.Join(t.TempDir(), "part.ppm")
				if theirs == nil || os.WriteFile(whole, files["out.ppm"], 0o644) != nil || os.WriteFile(part, theirs, 0o644) != nil {
					t.Fatalf("%s: no picture of %v or of the whole file\n%s", f.name, area, text)
				}
				_, _, _, _, all := readOracleRaster(t, whole)
				_, _, _, _, rgb := readOracleRaster(t, part)
				if n, _, _ := differing(interleaved(cropped(colorPlanes(all), f.w, area)), rgb); n == 0 {
					t.Errorf("%s: opj_decompress -d writes that part of its picture of the whole file now: hold the option to it", f.name)
				}
				continue
			}
			for name, file := range map[string][]byte{"the codestream": cs, "sRGB": colorFile(t, "jp2 ", cs, enumColr(16))} {
				for n := 0; n < (f.levels+1)*len(syccAreas); n++ {
					reduce, area := n/len(syccAreas), syccAreas[n%len(syccAreas)]
					what := fmt.Sprintf("%s, %s, area %v, %d down", f.name, name, area, reduce)
					part := area.Intersect(image.Rect(0, 0, f.w, f.h))
					got, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true, DecodeArea: &area, ReduceResolution: reduce})
					theirs, text := picture(t, file, f.off, part, reduce)
					maxw, maxh, comp12w, comp12h, _ := opjSizes(part.Add(f.off), f.dx, f.dy, reduce)
					requests++
					luma, chroma, beyond := maxw > 0 && maxh > 0, comp12w > 0 && comp12h > 0, false
					if luma && chroma {
						_, beyond = opjLoops(maxw, maxh, comp12w, comp12h, f.dy, (f.off.X+part.Min.X)&1, (f.off.Y+part.Min.Y)&1)
					}
					switch {
					case !luma:
						// Between the samples of the resolution: neither
						// decodes it.
						empty++
						if theirs != nil || err == nil {
							t.Errorf("%s: an area that holds no sample: opj_decompress wrote %d bytes, and the decode says %v\n%s", what, len(theirs), err, text)
						}
					case !chroma:
						// An area that holds no sample of the second and
						// third components, between two of them. Of each
						// of these opj_decompress decodes nothing of those
						// and fails, at full size with a line that says so,
						// where this package returns an image.
						none++
						if theirs != nil || reduce == 0 && !strings.Contains(text, "Failed to decode component 1") || err != nil {
							t.Errorf("%s: an area with no chroma sample: opj_decompress wrote %d bytes, and the decode says %v\n%s", what, len(theirs), err, text)
						}
					case beyond:
						// Its loops read past the chroma it has: it writes
						// a picture all the same, and the option refuses.
						past++
						if theirs == nil || !errors.Is(err, ErrUnsupportedFeature) {
							t.Errorf("%s: opj_decompress reads past its chroma: it wrote %d bytes, and the decode says %v\n%s", what, len(theirs), err, text)
						}
					case theirs == nil || err != nil:
						t.Fatalf("%s: opj_decompress wrote %d bytes, and the decode says %v\n%s", what, len(theirs), err, text[max(0, len(text)-600):])
					default:
						equal++
						ppm := filepath.Join(t.TempDir(), "area.ppm")
						if err := os.WriteFile(ppm, theirs, 0o644); err != nil {
							t.Fatal(err)
						}
						w, h, _, maxv, rgb := readOracleRaster(t, ppm)
						other += requireTheBuildsPicture(t, what, got, w, h, maxv, rgb, opjBandsOf(t, file, f.bits, part, reduce))
					}
				}
			}
		}
		// The counts the comments and testdata/README give.
		if requests != 300 || equal != 244 || none != 32 || past != 4 || empty != 20 {
			t.Errorf("%d requests: %d pictures held to, %d with no chroma sample, %d read past, %d with no sample; want 300, 244, 32, 4 and 20",
				requests, equal, none, past, empty)
		}
		t.Logf("%d requests of codestreams of Part 1: opj_decompress -d writes a picture the option's image is held to for %d, "+
			"fails for want of a chroma sample in %d, reads past its chroma in %d, and with this package decodes nothing of an area "+
			"that holds no sample in %d; in those pictures and the eight kept, this build cuts %d samples the other way than its source as written",
			requests, equal, none, past, empty, other)
	})
}

// htTwin is a codestream of HT code-blocks that holds the samples of a Part 1
// codestream of opj_compress's, on the same grid and in the same tiles, coded
// without loss by ojph_compress: the same image by the other block coder
// (testdata/README).
type htTwin struct {
	name, of string // the twin, and the Part 1 codestream of unlabeledFiles
	// What ojph_compress read: how many samples of each color difference
	// plane are syccSample's, the others being 0; the samples in a row of
	// such a component and its rows; and how many more it reads at the end
	// of each row.
	read, row, rows, pad int
	args                 []string
}

// htTwins are 4:2:0 at (3,1) in tiles of 5x3, 4:2:2 at (1,0) in one tile, and
// 4:2:0 of 12 bits at (2,2) in the same tiles.
var htTwins = []htTwin{
	{"nolabel-420-tiles-ht.j2c", "nolabel-420-tiles.j2k", 24, 6, 4, 0,
		opjArgs("-dims {12,8} -num_comps 3 -signed false -bit_depth 8 -downsamp {1,1},{2,2},{2,2} -reversible true -num_decomps 1 -image_offset {3,1} -tile_size {5,3} -tile_offset {1,1}")},
	{"nolabel-422-off-ht.j2c", "nolabel-422-off.j2k", 42, 6, 7, 1,
		opjArgs("-dims {13,7} -num_comps 3 -signed false -bit_depth 8 -downsamp {1,1},{2,1},{2,1} -reversible true -num_decomps 1 -image_offset {1,0}")},
	{"nolabel-420-12-ht.j2c", "nolabel-420-12.j2k", 22, 7, 4, 0,
		opjArgs("-dims {13,7} -num_comps 3 -signed false -bit_depth 12 -downsamp {1,1},{2,2},{2,2} -reversible true -num_decomps 1 -image_offset {2,2} -tile_size {5,3} -tile_offset {1,1}")},
}

// part1 is the file of unlabeledFiles the twin has the samples of.
func (w htTwin) part1(t *testing.T) unlabeledFile {
	t.Helper()
	for _, f := range unlabeledFiles {
		if f.name == w.of {
			return f
		}
	}
	t.Fatalf("%s is not one of unlabeledFiles", w.of)
	return unlabeledFile{}
}

// yuv is the file ojph_compress wrote the twin from: the planes one after
// the other, a sample deeper than eight bits in two bytes with the low one
// first.
func (w htTwin) yuv(f unlabeledFile) []byte {
	var out []byte
	put := func(c, i int, stored bool) {
		v := 0
		if stored && f.bits == 8 {
			v = int(syccSample(c, i))
		} else if stored {
			v = int(syccSample(c, i))<<(f.bits-8) + c
		}
		if out = append(out, byte(v)); f.bits > 8 {
			out = append(out, byte(v>>8))
		}
	}
	for i := 0; i < f.w*f.h; i++ {
		put(0, i, true)
	}
	for c := 1; c <= 2; c++ {
		for i := 0; i < w.rows*(w.row+w.pad); i++ {
			n := i/(w.row+w.pad)*w.row + i%(w.row+w.pad)
			put(c, n, i%(w.row+w.pad) < w.row && n < w.read)
		}
	}
	return out
}

// TestMatchOpenJPEGPairsAnAreaOfHTCodeBlocksAsOneOfPart1: with
// Config.MatchOpenJPEG a decode area of a codestream of HT code-blocks is
// paired as the same area of a Part 1 codestream is. The pairing is of the
// samples decoded and does not ask which block coder they came from.
//
// It is held on twins and not to a reference. opj_decompress -d 2.5.4 has no
// picture of such an area: of a tile the area holds only a part of it
// returns the middle of the range for every sample, in each component. Each
// twin has the samples of a Part 1 codestream, which the test holds first,
// plane for plane at each resolution; then each area of syccAreas and the
// whole image, at each resolution, is with the option the image the same
// request returns of the Part 1 codestream, sample for sample, or the same
// refusal. The Part 1 one is what is held to opj_decompress -d
// (TestMatchOpenJPEGOfAnAreaIsOpenJPEGsPictureOfIt).
//
// The twins are an image at (3,1) in tiles of 5x3, one of 4:2:2 at (1,0) and
// one of 12 bits at (2,2), so the areas begin at an even and at an odd
// column and row of the reference grid in each of the four ways, which the
// test counts; and of each twin an area is another image than that part of
// the image of the whole file, as it is of a Part 1 codestream.
//
// Where the tools are on PATH: ojph_compress writes each twin again, byte for
// byte; opj_decompress writes the same picture of the whole twin as of the
// whole Part 1 file, at full size and a resolution down; and its -d of the
// twin is still not its -d of the Part 1 file. Of an area at an even column
// and row it has the middle of the range at each pixel whose samples are of
// tiles the area holds a part of, and the Part 1 file's pixel where they are
// of tiles it holds whole. When the two are one picture, the option's area
// of an HT codestream is to be held to it.
func TestMatchOpenJPEGPairsAnAreaOfHTCodeBlocksAsOneOfPart1(t *testing.T) {
	for _, w := range htTwins {
		f := w.part1(t)
		ht, part1 := readOracle(t, w.name), f.codestream(t)
		if !parseHeader(t, ht).CodingStyle.UsesHT() || parseHeader(t, part1).CodingStyle.UsesHT() {
			t.Fatalf("%s and %s: want HT code-blocks in the first only", w.name, w.of)
		}
		for reduce := 0; reduce <= f.levels; reduce++ {
			cfg := &Config{ReduceResolution: reduce}
			a, errA := DecodeFloatConfig(bytes.NewReader(ht), cfg)
			b, errB := DecodeFloatConfig(bytes.NewReader(part1), cfg)
			if errA != nil || errB != nil {
				t.Fatalf("%s, %d down: %v; %s: %v", w.name, reduce, errA, w.of, errB)
			}
			if a.Width != b.Width || a.Height != b.Height || !reflect.DeepEqual(a.Components, b.Components) {
				t.Fatalf("%s, %d down: its planes are not those of %s", w.name, reduce, w.of)
			}
		}

		whole := image.Rect(0, 0, f.w, f.h)
		corners, requests, images, apart := map[image.Point]int{}, 0, 0, 0
		for reduce := 0; reduce <= f.levels; reduce++ {
			all, err := DecodeConfig(bytes.NewReader(ht), &Config{MatchOpenJPEG: true, ReduceResolution: reduce})
			if err != nil {
				t.Fatalf("%s, %d down: %v", w.name, reduce, err)
			}
			for _, area := range append([]image.Rectangle{whole}, syccAreas...) {
				what := fmt.Sprintf("%s, area %v, %d down", w.name, area, reduce)
				cfg := &Config{MatchOpenJPEG: true, DecodeArea: &area, ReduceResolution: reduce}
				requests++
				a, errA := DecodeConfig(bytes.NewReader(ht), cfg)
				b, errB := DecodeConfig(bytes.NewReader(part1), cfg)
				if errA != nil || errB != nil {
					if errA == nil || errB == nil || errA.Error() != errB.Error() {
						t.Errorf("%s: %v, and of %s: %v", what, errA, w.of, errB)
					}
					continue
				}
				if !reflect.DeepEqual(a, b) {
					n, _, _ := differing(imageColors(t, a, f.bits), imageColors(t, b, f.bits))
					t.Errorf("%s: a %T of %v, and of %s a %T of %v: %d samples differ", what, a, a.Bounds(), w.of, b, b.Bounds(), n)
					continue
				}
				images++
				part := area.Intersect(whole)
				corner := f.off.Add(part.Min)
				corners[image.Pt(corner.X&1, corner.Y&1)]++
				at := areaAt(f.off, part, reduce)
				crop := interleaved(cropped(colorPlanes(imageColors(t, all, f.bits)), all.Bounds().Dx(), at))
				if n, _, _ := differing(imageColors(t, a, f.bits), crop); n != 0 {
					apart++
				}
			}
		}
		if len(corners) != 4 {
			t.Errorf("%s: the areas returned begin at %v of the reference grid, by odd column and odd row: want each of the four", w.name, corners)
		}
		if apart == 0 {
			t.Errorf("%s: every area is that part of the image of the whole file", w.name)
		}
		t.Logf("%s: %d of %d requests return an image, each the one of %s, and both refuse the others alike; "+
			"%d of the images are not that part of the image of the whole file", w.name, images, requests, w.of, apart)
	}

	t.Run("ojph_compress", func(t *testing.T) {
		for _, w := range htTwins {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "in.yuv"), w.yuv(w.part1(t)), 0o644); err != nil {
				t.Fatal(err)
			}
			runQuantTool(t, dir, append([]string{"ojph_compress", "-i", "in.yuv", "-o", "out.j2c"}, w.args...)...)
			if again := readOracleBytes(t, filepath.Join(dir, "out.j2c")); !bytes.Equal(again, readOracle(t, w.name)) {
				t.Errorf("ojph_compress %s writes %d bytes that are not %s", strings.Join(w.args, " "), len(again), w.name)
			}
		}
	})

	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		// picture is what opj_decompress writes of a codestream with more
		// arguments, or nil, and what it printed.
		picture := func(t *testing.T, cs []byte, more ...string) ([]byte, string) {
			t.Helper()
			dir := t.TempDir()
			in, out := filepath.Join(dir, "in.j2k"), filepath.Join(dir, "out.ppm")
			if err := os.WriteFile(in, cs, 0o644); err != nil {
				t.Fatal(err)
			}
			b, err := exec.Command(tool, append([]string{"-i", in, "-o", out}, more...)...).CombinedOutput()
			if err != nil {
				return nil, string(b)
			}
			return readOracleBytes(t, out), string(b)
		}
		for _, w := range htTwins {
			f := w.part1(t)
			ht, part1 := readOracle(t, w.name), f.codestream(t)
			for _, more := range [][]string{nil, {"-r", "1"}} {
				theirs, text := picture(t, ht, more...)
				if of, _ := picture(t, part1, more...); theirs == nil || !bytes.Equal(theirs, of) {
					t.Errorf("%s %v: opj_decompress writes %d bytes that are not its %d of %s\n%s", w.name, more, len(theirs), len(of), w.of, text[max(0, len(text)-600):])
				}
			}
			// An area that holds a part of several tiles, or of the one.
			// It begins at an even column and row of the reference grid,
			// where no pixel is converted with a Cb and Cr of 0.
			corner := f.off.Add(image.Pt(1, 1))
			corner = corner.Add(image.Pt(corner.X&1, corner.Y&1))
			area := image.Rectangle{Min: corner, Max: corner.Add(image.Pt(7, 5))}
			d := fmt.Sprintf("%d,%d,%d,%d", area.Min.X, area.Min.Y, area.Max.X, area.Max.Y)
			theirs, text := picture(t, ht, "-d", d)
			of, _ := picture(t, part1, "-d", d)
			if of == nil || theirs == nil || bytes.Equal(theirs, of) {
				t.Errorf("%s: opj_decompress -d %s writes its %d bytes of %s now: hold the option's area of HT code-blocks to it\n%s",
					w.name, d, len(of), w.of, text[max(0, len(text)-600):])
				continue
			}
			// What it writes instead: every sample of a tile the area
			// holds only a part of is the middle of the range, in each
			// component. So a pixel whose luma and whose color differences
			// are both of such tiles is the middle of the range, which the
			// conversion leaves as it is, and one whose samples are all of
			// tiles the area holds whole is the pixel of the Part 1 file.
			raster := func(ppm []byte) []int {
				path := filepath.Join(t.TempDir(), "area.ppm")
				if err := os.WriteFile(path, ppm, 0o644); err != nil {
					t.Fatal(err)
				}
				pw, ph, _, _, rgb := readOracleRaster(t, path)
				if pw != area.Dx() || ph != area.Dy() {
					t.Fatalf("%s: opj_decompress -d %s writes %dx%d", w.name, d, pw, ph)
				}
				return rgb
			}
			rgb, want := raster(theirs), raster(of)
			h := parseHeader(t, ht)
			tw, th, tx, ty := int(h.TileWidth), int(h.TileHeight), int(h.TileXOffset), int(h.TileYOffset)
			bounds := image.Rectangle{Min: f.off, Max: f.off.Add(image.Pt(f.w, f.h))}
			// inPart: the tile that holds (x, y) is not all in the area.
			inPart := func(x, y int) bool {
				left, top := tx+(x-tx)/tw*tw, ty+(y-ty)/th*th
				return !bounds.Intersect(image.Rect(left, top, left+tw, top+th)).In(area)
			}
			parts, wholes, mid := 0, 0, 1<<(f.bits-1)
			for i := 0; i < area.Dx()*area.Dy(); i++ {
				x, y := area.Min.X+i%area.Dx(), area.Min.Y+i/area.Dx()
				px := rgb[3*i : 3*i+3]
				// From an even corner a pixel has the color differences
				// of the sample at or before it.
				luma, chroma := inPart(x, y), inPart(x-x%f.dx, y-y%f.dy)
				switch {
				case luma && chroma:
					if parts++; px[0] != mid || px[1] != mid || px[2] != mid {
						t.Fatalf("%s: opj_decompress -d %s has %v at (%d,%d), in a tile the area holds a part of: want %d in each", w.name, d, px, x, y, mid)
					}
				case !luma && !chroma:
					if wholes++; !reflect.DeepEqual(px, want[3*i:3*i+3]) {
						t.Fatalf("%s: opj_decompress -d %s has %v at (%d,%d), in a tile the area holds whole: want %v, as of %s", w.name, d, px, x, y, want[3*i:3*i+3], w.of)
					}
				}
			}
			if parts == 0 || tw < f.w && wholes == 0 {
				t.Errorf("%s: the area %s has %d pixels of tiles it holds a part of and %d of tiles it holds whole: want some of each, in tiles", w.name, d, parts, wholes)
			}
			t.Logf("%s: opj_decompress -d %s: %d pixels of tiles the area holds a part of are the middle of the range, and %d of tiles it holds whole are those of %s",
				w.name, d, parts, wholes, w.of)
		}
	})
}

// reducedPictures are pictures opj_decompress -r 1 wrote of whole files it
// converts by their shape, each an image with an offset (testdata/README).
var reducedPictures = []struct{ file, picture string }{
	{"nolabel-420-tiles.j2k", "nolabel-420-tiles.r1.ppm"},
	{"nolabel-422-10.j2k", "nolabel-422-10.r1.ppm"},
	{"nolabel-420-12.j2k", "nolabel-420-12.r1.ppm"},
	{"nolabel-422-off.j2k", "nolabel-422-off.r1.ppm"},
	{"nolabel-420-behind.j2k", "nolabel-420-behind.r1.ppm"},
}

// TestMatchOpenJPEGOfAReducedImageIsOpenJPEGsPictureOfIt: a resolution down,
// an image with an offset is with Config.MatchOpenJPEG the picture
// opj_decompress -r 1 writes of it, no sample differing, alone and labeled
// sRGB: five of its pictures, of 4:2:0 and 4:2:2 at (3,1), (2,1), (2,2),
// (1,0) and (3,3), at 8, 10 and 12 bits, three of them in tiles of 5x3.
//
// opj_decompress asks the corner at full size whether it is odd, at every
// resolution, and pairs the samples of the resolution it decoded in order
// from there. So none of the five is the conversion of the sample over each
// pixel, which is what the option returned of them until it paired as
// OpenJPEG does, and what a decode without it has in its planes.
//
// Where the tools are on PATH, opj_decompress writes the five again, each
// sample the picture's unless the build installed may cut it either way
// (requireABuildOfOpenJPEG).
func TestMatchOpenJPEGOfAReducedImageIsOpenJPEGsPictureOfIt(t *testing.T) {
	for _, p := range reducedPictures {
		cs := codestreamOf(t, readOracle(t, p.file))
		w, h, _, maxv, rgb := readOracleRaster(t, filepath.Join("testdata", "oracle", p.picture))
		bits := 0
		for 1<<bits-1 < maxv {
			bits++
		}
		for name, file := range map[string][]byte{"the codestream": cs, "sRGB": colorFile(t, "jp2 ", cs, enumColr(16))} {
			cfg := &Config{MatchOpenJPEG: true, ReduceResolution: 1}
			got, err := DecodeConfig(bytes.NewReader(file), cfg)
			if err != nil {
				t.Fatalf("%s, %s: %v", p.picture, name, err)
			}
			requireOpenJPEGsPicture(t, p.picture+", "+name, got, w, h, maxv, rgb)

			planes, err := DecodeFloatConfig(bytes.NewReader(file), cfg)
			if err != nil {
				t.Fatalf("%s, %s: %v", p.picture, name, err)
			}
			over := make([][]int32, 3)
			for c := range over {
				for _, v := range planes.Components[c] {
					over[c] = append(over[c], int32(v))
				}
			}
			convertSYCCAsOpenJPEG(over, bits)
			if n, _, _ := differing(interleaved(over), rgb); n == 0 {
				t.Errorf("%s, %s: the picture is the conversion of the sample over each pixel", p.picture, name)
			}
		}
	}

	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		for _, p := range reducedPictures {
			dir := t.TempDir()
			in, out := filepath.Join(dir, "in.j2k"), filepath.Join(dir, "out.ppm")
			cs := codestreamOf(t, readOracle(t, p.file))
			if err := os.WriteFile(in, cs, 0o644); err != nil {
				t.Fatal(err)
			}
			if b, err := exec.Command(tool, "-i", in, "-o", out, "-r", "1").CombinedOutput(); err != nil {
				t.Fatalf("opj_decompress -r 1 of %s: %v\n%s", p.file, err, b[max(0, len(b)-600):])
			}
			_, _, _, maxv, rgb := readOracleRaster(t, out)
			_, _, _, _, kept := readOracleRaster(t, filepath.Join("testdata", "oracle", p.picture))
			requireABuildOfOpenJPEG(t, p.picture, opjBandsOf(t, cs, depthOf(maxv), image.Rectangle{}, 1), rgb, kept)
		}
	})
}

// TestMatchOpenJPEGRefusesAReductionOpenJPEGReadsPastItsChromaFor:
// nolabel-420-past.j2k is 4:2:0, 4x5 at (0,2). A resolution down it is 2x3
// from row 1 of that resolution, and its color differences are one row of
// two samples. opj_decompress pairs rows from whether the corner at full
// size is at an odd row, which it is not, so it converts the first two rows
// with that row of samples and comes to the third with none left, and reads
// on (sycc420_to_rgb, src/bin/common/color.c): its picture's last row is
// converted with what was in memory after the component. That is no picture
// of the file, and Config.MatchOpenJPEG refuses the decode by name, in each
// decode that converts color with the option, DecodeConfig and
// DecodeConfigCost, strict or tolerant, whatever the file says of its color.
//
// The refusal is of the conversion. A planar decode converts no color and
// pairs nothing, so the same bytes with the same Config come back from
// DecodeFloatConfig as the planes of 2x3, and DecodeMetadata and
// image.DecodeConfig, which read no sample, describe the file.
//
// What it does not refuse of the same file: the decode at full size, which
// is OpenJPEG's picture; the same decode without the option; and an area
// that ends before the last row, which is the first two rows of the picture
// opj_decompress -r 1 wrote. In that picture the last row is the luma
// converted with a Cb and Cr of 0, which is what the four builds
// testdata/README names found past the component.
//
// Where the tools are on PATH, opj_decompress -r 1 still writes a picture of
// 2x3 whose first two rows are those.
func TestMatchOpenJPEGRefusesAReductionOpenJPEGReadsPastItsChromaFor(t *testing.T) {
	cs := readOracle(t, "nolabel-420-past.j2k")
	w, h, _, maxv, rgb := readOracleRaster(t, filepath.Join("testdata", "oracle", "nolabel-420-past.r1.ppm"))
	if w != 2 || h != 3 || maxv != 255 {
		t.Fatalf("nolabel-420-past.r1.ppm is %dx%d of up to %d", w, h, maxv)
	}
	fw, fh, _, fmaxv, frgb := readOracleRaster(t, filepath.Join("testdata", "oracle", "nolabel-420-past.ppm"))
	for name, file := range map[string][]byte{
		"the codestream": cs, "sRGB": colorFile(t, "jp2 ", cs, enumColr(16)), "sYCC": colorFile(t, "jp2 ", cs, enumColr(18)),
	} {
		for _, tolerance := range []Tolerance{Strict, Tolerant} {
			cfg := &Config{MatchOpenJPEG: true, ReduceResolution: 1, Tolerance: tolerance}
			_, err := DecodeConfig(bytes.NewReader(file), cfg)
			_, _, cerr := DecodeConfigCost(bytes.NewReader(file), cfg)
			for reader, err := range map[string]error{"DecodeConfig": err, "DecodeConfigCost": cerr} {
				if !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(fmt.Sprint(err), "Config.MatchOpenJPEG with Config.ReduceResolution 1") ||
					!strings.Contains(fmt.Sprint(err), "at row 2 of the reference grid") {
					t.Errorf("%s, %s, tolerance %d: %v", name, reader, tolerance, err)
				}
			}
		}

		// The readers that convert no color: the same bytes, and for the
		// planar decode the same Config.
		cfg := &Config{MatchOpenJPEG: true, ReduceResolution: 1}
		if f, err := DecodeFloatConfig(bytes.NewReader(file), cfg); err != nil || f.Width != 2 || f.Height != 3 || len(f.Components) != 3 {
			t.Errorf("%s, DecodeFloatConfig with the option: %v, and want the three planes of 2x3", name, err)
		}
		if _, err := DecodeMetadata(bytes.NewReader(file)); err != nil {
			t.Errorf("%s, DecodeMetadata: %v", name, err)
		}
		if _, _, err := image.DecodeConfig(bytes.NewReader(file)); err != nil {
			t.Errorf("%s, image.DecodeConfig: %v", name, err)
		}

		got, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
		if err != nil {
			t.Fatalf("%s, at full size: %v", name, err)
		}
		requireOpenJPEGsPicture(t, name+", at full size", got, fw, fh, fmaxv, frgb)

		plain, err := DecodeConfig(bytes.NewReader(file), &Config{ReduceResolution: 1})
		if err != nil || plain.Bounds() != image.Rect(0, 0, 2, 3) {
			t.Errorf("%s, without the option: %v, %v", name, plain, err)
		}

		rows := image.Rect(0, 0, 4, 4) // rows 2 to 5 of the reference grid: the first two of the three
		part, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true, ReduceResolution: 1, DecodeArea: &rows})
		if err != nil {
			t.Fatalf("%s, an area before the last row: %v", name, err)
		}
		requireOpenJPEGsPicture(t, name+", an area before the last row", part, 2, 2, maxv, rgb[:2*2*3])
	}

	// The last row of the picture: the luma with a Cb and Cr of 0.
	planes, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{ReduceResolution: 1})
	if err != nil {
		t.Fatal(err)
	}
	last := [][]int32{{int32(planes.Components[0][4]), int32(planes.Components[0][5])}, {0, 0}, {0, 0}}
	convertSYCCAsOpenJPEG(last, 8)
	if n, _, _ := differing(interleaved(last), rgb[2*2*3:]); n != 0 {
		t.Errorf("the last row of nolabel-420-past.r1.ppm is %v, and the luma with a Cb and Cr of 0 is %v", rgb[2*2*3:], interleaved(last))
	}

	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		dir := t.TempDir()
		in, out := filepath.Join(dir, "in.j2k"), filepath.Join(dir, "out.ppm")
		if err := os.WriteFile(in, cs, 0o644); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command(tool, "-i", in, "-o", out, "-r", "1").CombinedOutput(); err != nil {
			t.Fatalf("opj_decompress -r 1: %v\n%s", err, b[max(0, len(b)-600):])
		}
		tw, th, _, _, theirs := readOracleRaster(t, out)
		if tw != 2 || th != 3 {
			t.Fatalf("opj_decompress -r 1 writes %dx%d, want 2x3", tw, th)
		}
		// Its first two rows are the area that ends before the last, which
		// it pairs as it pairs them in the whole.
		requireABuildOfOpenJPEG(t, "the first two rows of opj_decompress -r 1's picture, and of nolabel-420-past.r1.ppm",
			opjBandsOf(t, cs, 8, image.Rect(0, 0, 4, 4), 1), theirs[:2*2*3], rgb[:2*2*3])
	})
}

// TestMatchOpenJPEGConvertsWhereOpenJPEGDecodesNoChroma: what
// Config.MatchOpenJPEG returns where opj_decompress writes no picture
// because it has no sample of the color differences to decode. Two such
// decodes; every one of four files, and the few with no row of the color
// differences that it does write a row of, which the option is not held to,
// are in TestMatchOpenJPEGWithNoChromaSampleReturnsItsImageWhateverOpenJPEGWrites.
//
// A decode area one pixel wide at an odd column, of sycc420.jp2:
// opj_decompress -d fails ("Failed to decode component 1"), and the option
// returns the pixel converted with the sample over it, which is that pixel
// of its image of the whole file.
//
// A reduced resolution at which the color differences have no sample:
// nolabel-420-none.j2k is 4:2:0, 4x3 at (0,1), and a resolution down its
// luma is 2x1 and its color differences nothing. opj_decompress -r 1 fails
// ("Failed to decode all used components"). A decode has the middle of the
// range for a component with no sample there, with the option as without
// it, and the option converts that: each pixel is its luma, in gray.
func TestMatchOpenJPEGConvertsWhereOpenJPEGDecodesNoChroma(t *testing.T) {
	file, pixel := readOracle(t, "sycc420.jp2"), image.Rect(7, 3, 8, 4)
	whole, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
	if err != nil {
		t.Fatal(err)
	}
	part, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true, DecodeArea: &pixel})
	if err != nil {
		t.Fatalf("an area with no chroma sample: %v", err)
	}
	want := interleaved(cropped(colorPlanes(imageColors(t, whole, 8)), whole.Bounds().Dx(), pixel))
	requireOpenJPEGsPicture(t, "an area with no chroma sample", part, 1, 1, 255, want)
	stored := cropped(storedColors(t, file), whole.Bounds().Dx(), pixel)
	convertSYCCAsOpenJPEG(stored, 8)
	if n, _, _ := differing(interleaved(stored), want); n != 0 {
		t.Errorf("the pixel is %v, and the conversion of the samples over it %v", want, interleaved(stored))
	}

	none := readOracle(t, "nolabel-420-none.j2k")
	cfg := &Config{MatchOpenJPEG: true, ReduceResolution: 1}
	planes, err := DecodeFloatConfig(bytes.NewReader(none), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if cb, cr := planes.Components[1], planes.Components[2]; planes.Width != 2 || planes.Height != 1 || cb[0] != 128 || cb[1] != 128 || cr[0] != 128 || cr[1] != 128 {
		t.Fatalf("nolabel-420-none.j2k a resolution down: %dx%d, with color differences %v and %v", planes.Width, planes.Height, cb, cr)
	}
	got, err := DecodeConfig(bytes.NewReader(none), cfg)
	if err != nil {
		t.Fatalf("a resolution with no chroma sample: %v", err)
	}
	y0, y1 := int(planes.Components[0][0]), int(planes.Components[0][1])
	requireOpenJPEGsPicture(t, "a resolution with no chroma sample", got, 2, 1, 255, []int{y0, y0, y0, y1, y1, y1})

	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		for _, c := range []struct {
			file  []byte
			args  []string
			fails string
		}{
			{file, []string{"-d", "7,3,8,4"}, "Failed to decode component 1"},
			{none, []string{"-r", "1"}, "Failed to decode all used components"},
		} {
			dir := t.TempDir()
			in, out := filepath.Join(dir, "in.j2k"), filepath.Join(dir, "out.ppm")
			if err := os.WriteFile(in, c.file, 0o644); err != nil {
				t.Fatal(err)
			}
			b, err := exec.Command(tool, append([]string{"-i", in, "-o", out}, c.args...)...).CombinedOutput()
			if err == nil || !strings.Contains(string(b), c.fails) {
				t.Errorf("opj_decompress %v: %v, and does not say %q\n%s", c.args, err, c.fails, b[max(0, len(b)-600):])
			}
		}
	})
}

// TestMatchOpenJPEGRefusesLumaAndChromaOfUnlikeDepthsAsDecodeDoes: a luma
// and two color differences at 4:2:0 or 4:2:2 that are not of one depth are
// no image with Config.MatchOpenJPEG, as they are none without it. No image
// type of the standard library holds channels of two depths, and
// opj_decompress has no picture of them to match: it writes the three
// components apart.
//
// The files are the three Part 1 codestreams the twins are of and the twins
// themselves, so each block coder, with the color differences declared two
// bits deeper than the luma, and then the luma two bits deeper than they: one
// statement of the SIZ segment changed, which no coded byte depends on. Each
// alone, labeled sRGB and labeled sYCC.
//
// Every decode that returns an image refuses each by name, with the same
// words with the option as without it, strict or tolerant, whole, of an area,
// a resolution down and of an area a resolution down, and the same of HT
// code-blocks as of Part 1: Decode, DecodeConfig, DecodeConfigCost and
// image.DecodeConfig. The readers that return no image read each:
// DecodeFloatConfig returns the planes, each component at its own depth and
// the twin's the Part 1 file's, DecodeMetadata the two depths, and
// BuildPacketIndex and ExtractPackets the packets. The progressive decoder
// refuses each for its subsampling, as it does at one depth, and
// DecodeInt16Config and DecodeHalfConfig for its first component, which is
// unsigned, in the same words with the option as without it.
//
// Where opj_decompress is on PATH it writes three files of each codestream
// and no picture.
func TestMatchOpenJPEGRefusesLumaAndChromaOfUnlikeDepthsAsDecodeDoes(t *testing.T) {
	// deeper declares the color differences, or the luma, two bits deeper.
	deeper := func(t *testing.T, cs []byte, luma bool) []byte {
		t.Helper()
		out := append([]byte(nil), cs...)
		siz, _ := mainSegment(t, out, codestream.SIZ)
		first := siz + 4 + 2 + 32 + 2 // Ssiz of the first component (Table A.9)
		if luma {
			out[first] += 2
			return out
		}
		out[first+3] += 2
		out[first+6] += 2
		return out
	}
	files := 0
	for _, w := range htTwins {
		f := w.part1(t)
		for _, luma := range []bool{false, true} {
			depths := []int{f.bits, f.bits + 2, f.bits + 2}
			if luma {
				depths = []int{f.bits + 2, f.bits, f.bits}
			}
			what := fmt.Sprintf("%s, depths %v", w.of, depths)
			part1, twin := deeper(t, f.codestream(t), luma), deeper(t, readOracle(t, w.name), luma)
			if !parseHeader(t, twin).CodingStyle.UsesHT() || parseHeader(t, part1).CodingStyle.UsesHT() {
				t.Fatalf("%s: want the twin of HT code-blocks and the other of none", what)
			}
			want := fmt.Sprintf("returning components of different precisions as an image.Image (component 1 has %d bits, component 0 has %d; "+
				"DecodeFloat returns each as it is)", depths[1], depths[0])
			for _, enumCS := range []uint32{0, 16, 18} {
				a, b := part1, twin
				if enumCS != 0 {
					a, b = colorFile(t, "jp2 ", part1, enumColr(enumCS)), colorFile(t, "jp2 ", twin, enumColr(enumCS))
				}
				files += 2
				for coder, file := range map[string][]byte{"Part 1": a, "HT": b} {
					name := fmt.Sprintf("%s, %s, EnumCS %d", what, coder, enumCS)
					_, plain := Decode(bytes.NewReader(file))
					if !errors.Is(plain, ErrUnsupportedFeature) || !strings.Contains(fmt.Sprint(plain), want) {
						t.Fatalf("%s: Decode says %v, want a refusal that has %q", name, plain, want)
					}
					area := image.Rect(1, 1, 6, 5)
					for _, tolerance := range []Tolerance{Strict, Tolerant} {
						for _, option := range []bool{true, false} {
							for _, cfg := range []*Config{
								{MatchOpenJPEG: option, Tolerance: tolerance},
								{MatchOpenJPEG: option, Tolerance: tolerance, DecodeArea: &area},
								{MatchOpenJPEG: option, Tolerance: tolerance, ReduceResolution: 1},
								{MatchOpenJPEG: option, Tolerance: tolerance, DecodeArea: &area, ReduceResolution: 1},
							} {
								_, err := DecodeConfig(bytes.NewReader(file), cfg)
								_, _, cerr := DecodeConfigCost(bytes.NewReader(file), cfg)
								if fmt.Sprint(err) != plain.Error() || fmt.Sprint(cerr) != plain.Error() {
									t.Errorf("%s, MatchOpenJPEG %v, tolerance %d, an area %v, reduced by %d: DecodeConfig says %v and DecodeConfigCost %v; want what Decode says, %v",
										name, option, tolerance, cfg.DecodeArea != nil, cfg.ReduceResolution, err, cerr, plain)
								}
							}
						}
					}
					if _, _, err := image.DecodeConfig(bytes.NewReader(file)); !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(fmt.Sprint(err), want) {
						t.Errorf("%s: image.DecodeConfig says %v", name, err)
					}
					md, err := DecodeMetadata(bytes.NewReader(file))
					if err != nil || !reflect.DeepEqual(md.BitsPerComponent, depths) {
						t.Errorf("%s: DecodeMetadata says %v, and the depths are %v", name, err, md.BitsPerComponent)
					}
					cs := codestreamOf(t, file)
					if _, err := BuildPacketIndex(cs); err != nil {
						t.Errorf("%s: BuildPacketIndex: %v", name, err)
					}
					if packets, err := ExtractPackets(cs); err != nil || len(packets) == 0 {
						t.Errorf("%s: ExtractPackets returns %d packets (%v)", name, len(packets), err)
					}
					if _, err := NewProgressiveDecoderFromCodestream(cs); !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(fmt.Sprint(err), "subsampled components in the progressive decoder") {
						t.Errorf("%s: NewProgressiveDecoderFromCodestream says %v", name, err)
					}
					for _, option := range []bool{true, false} {
						cfg := &Config{MatchOpenJPEG: option}
						_, signed := DecodeInt16Config(bytes.NewReader(file), cfg)
						_, half := DecodeHalfConfig(bytes.NewReader(file), cfg)
						if fmt.Sprint(signed) != "component 0 is unsigned: not signed integer data" || fmt.Sprint(half) != "component 0 is unsigned: not half float data" {
							t.Errorf("%s, MatchOpenJPEG %v: DecodeInt16Config says %v and DecodeHalfConfig %v", name, option, signed, half)
						}
					}
				}
				cfg := &Config{MatchOpenJPEG: true}
				pa, aerr := DecodeFloatConfig(bytes.NewReader(a), cfg)
				pb, berr := DecodeFloatConfig(bytes.NewReader(b), cfg)
				if aerr != nil || berr != nil {
					t.Fatalf("%s, EnumCS %d: DecodeFloatConfig with the option: %v, %v", what, enumCS, aerr, berr)
				}
				if !reflect.DeepEqual(pa.Components, pb.Components) || len(pa.Components) != 3 {
					t.Errorf("%s, EnumCS %d: the planes of HT code-blocks are not those of Part 1", what, enumCS)
				}
				for c, plane := range pa.Components {
					lo, hi := plane[0], plane[0]
					for _, v := range plane {
						lo, hi = min(lo, v), max(hi, v)
					}
					// A component declared deeper holds what it held, about
					// the middle of the deeper range.
					if top := float32(int(1)<<depths[c] - 1); lo < 0 || hi > top || depths[c] > f.bits && lo < top/4 {
						t.Errorf("%s, EnumCS %d: component %d of %d bits has samples from %v to %v", what, enumCS, c, depths[c], lo, hi)
					}
				}
			}
		}
	}
	if files != 36 {
		t.Errorf("%d files, want 36", files)
	}

	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		for _, w := range htTwins {
			for _, luma := range []bool{false, true} {
				for coder, cs := range map[string][]byte{"Part 1": deeper(t, w.part1(t).codestream(t), luma), "HT": deeper(t, readOracle(t, w.name), luma)} {
					text, files := opjOutput(t, tool, cs)
					if len(files) != 3 || files["out_0.pgm"] == nil || files["out_1.pgm"] == nil || files["out_2.pgm"] == nil {
						t.Errorf("%s, %s, the luma deeper %v: opj_decompress wrote %d files, want the three components apart\n%s",
							w.of, coder, luma, len(files), text[max(0, len(text)-400):])
					}
				}
			}
		}
	})
}
