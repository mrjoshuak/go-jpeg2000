package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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
// area of a 4:2:0 or 4:2:2 file labeled sRGB, or CMY, is with
// Config.MatchOpenJPEG what OpenJPEG makes of that area at full size, its
// pairing of luma and chroma from the area's corner and its arithmetic
// (opjPairsOf); and at a reduced resolution the same arithmetic on the
// planes DecodeFloat returns for the same request. What the channels are
// read as is asked once, of the whole file, and not again for a part of it.
func TestAnAreaOrAReductionWithMatchOpenJPEGIsTheConversionOfItsPlanes(t *testing.T) {
	for _, f := range convertedFiles() {
		cs := f.codestream(t)
		for _, enumCS := range []uint32{16, 11} {
			file := colorFile(t, "jp2 ", cs, enumColr(enumCS))
			for reduce := 0; reduce <= f.levels; reduce++ {
				for _, area := range append([]image.Rectangle{{}}, syccAreas...) {
					cfg := &Config{MatchOpenJPEG: true, ReduceResolution: reduce}
					if !area.Empty() {
						a := area
						cfg.DecodeArea = &a
					}
					name := fmt.Sprintf("%s, EnumCS %d, reduce %d, area %v", f.name, enumCS, reduce, area)
					planes, perr := DecodeFloatConfig(bytes.NewReader(file), cfg)
					got, err := DecodeConfig(bytes.NewReader(file), cfg)
					if perr != nil || err != nil { // an area between the samples of the resolution
						if perr == nil || err == nil || perr.Error() != strings.TrimPrefix(err.Error(), "decoding tiles: ") {
							t.Errorf("%s: DecodeConfig says %v and DecodeFloat %v", name, err, perr)
						}
						continue
					}
					want := make([][]int32, 3)
					for c := range want {
						want[c] = make([]int32, len(planes.Components[c]))
						for i, v := range planes.Components[c] {
							want[c][i] = int32(v)
						}
					}
					convertSYCCAsOpenJPEG(want, f.bits)
					if reduce == 0 {
						// At full size, OpenJPEG's own picture of the area.
						part := image.Rect(0, 0, f.w, f.h)
						if !area.Empty() {
							part = part.Intersect(area)
						}
						want = asOpenJPEGConvertsArea(t, file, f.bits, f.w, part)
					}
					if got.Bounds() != image.Rect(0, 0, planes.Width, planes.Height) {
						t.Fatalf("%s: the image is %v, and the planes %dx%d", name, got.Bounds(), planes.Width, planes.Height)
					}
					requireColors(t, name, got, f.bits, want)
				}
			}
		}
	}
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
		{"labeled sRGB, each channel through a palette", editJP2(t, sub, edits(srgb, identityPalette())), sub},
		{"no color specification box, each channel through a palette", editJP2(t, sub, edits(withoutBox("colr"), identityPalette())), sub},
		{"labeled sRGB, Cb and Cr in the other order", editJP2(t, sub, edits(srgb, swap)), editJP2(t, sub, swap)},
		{"labeled sRGB, the luma the second color", editJP2(t, sub, edits(srgb, replacedBox("cdef", cdefBody(row(0, 0, 2), row(1, 0, 1), row(2, 0, 3))))), nil},
		{"labeled sRGB, a fourth channel a straight opacity", editJP2(t, four, edits(srgb, opacity)), nil},
		{"labeled sRGB, a fourth channel nothing describes", editJP2(t, four, srgb), nil},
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
// CIELab; Decode with Config.MatchOpenJPEG is that image. Of the shapes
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
				requireOpenJPEGsPicture(t, "with MatchOpenJPEG", matched, w, h, maxv, rgb)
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
			requireOpenJPEGsPicture(t, "with MatchOpenJPEG", matched, w, h, maxv, rgb)
		})
	}

	// At a reduction opj_decompress goes by the shape as much: under sRGB it
	// writes what it writes for the codestream alone. Of an image with no
	// offset the option's image is that one, no sample differing. Of an
	// image with an offset it is not: opj_decompress pairs the samples of that resolution
	// by whether the offset of the image is odd, as it pairs the whole
	// image's, and the option gives each pixel the chroma sample over it on
	// the grid of that resolution.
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
				w, h, _, rgb := colors(t, ppm)
				if matched.Bounds() != image.Rect(0, 0, w, h) {
					t.Fatalf("the image is %v, and OpenJPEG's is %dx%d", matched.Bounds(), w, h)
				}
				n, over, _ := differing(imageColors(t, matched, f.bits), rgb)
				if offset := f.off != (image.Point{}); (n > 0) != offset || (over > 0) != offset {
					t.Errorf("%d of %d samples are not OpenJPEG's, %d by more than one, of an image at %v", n, len(rgb), over, f.off)
				}
				t.Logf("an image at %v: %d of %d samples are not OpenJPEG's, %d by more than one", f.off, n, len(rgb), over)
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

// oneGridFile is a file of opj_compress, 12x8, whose three components are on
// one grid that is subsampled, the first with the others. opj_decompress
// 2.5.4 reads the three as sYCC and cannot convert them: where the grid is as
// far apart across as down (everyLabel) whatever the file names, and
// otherwise where it names sYCC. It says so ("color_sycc_to_rgb CAN NOT
// CONVERT") and writes one picture, of the stored samples at the components'
// size.
type oneGridFile struct {
	name       string
	dx, dy     int
	everyLabel bool
	levels     int // decomposition levels opj_compress was asked for, less one: -n
}

var oneGridFiles = []oneGridFile{
	{"sycc-luma-2x1.jp2", 2, 1, false, 2},
	{"sycc-luma-1x2.jp2", 1, 2, false, 2},
	{"sycc-luma-4x4.jp2", 4, 4, true, 1},
	{"sycc-luma-2x2.jp2", 2, 2, true, 2},
}

// remade has opj_compress write the file again from the samples it was made
// from (testdata/README): sample i of plane c is syccSample(c, i).
func (f oneGridFile) remade(t *testing.T) []byte {
	t.Helper()
	grid := fmt.Sprintf("%dx%d", f.dx, f.dy)
	return opjCompressRaw(t, syccRaw(12*8/(f.dx*f.dy), 3), "-F", "12,8,3,8,u@"+grid+":"+grid+":"+grid, "-n", fmt.Sprint(f.levels))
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

// atComponents returns the colors of an image at the first pixel each sample
// of the components covers: the picture opj_decompress writes, which has the
// components' size.
func (f oneGridFile) atComponents(t *testing.T, m image.Image) (w, h int, rgb []int) {
	t.Helper()
	all, b := imageColors(t, m, 8), m.Bounds()
	for y := 0; y < b.Dy(); y += f.dy {
		for x := 0; x < b.Dx(); x += f.dx {
			rgb = append(rgb, all[3*(y*b.Dx()+x):3*(y*b.Dx()+x)+3]...)
		}
	}
	return ceilDiv(b.Dx(), f.dx), ceilDiv(b.Dy(), f.dy), rgb
}

// TestMatchOpenJPEGReturnsOneSubsampledGridAsStored: three components that
// are all subsampled alike are with Config.MatchOpenJPEG the stored samples
// wherever opj_decompress cannot convert them, a file that names sYCC or
// e-sYCC among them, which is the one picture it writes; and under e-sYCC
// over 2x1 or 1x2, where it converts with color_esycc_to_rgb, that
// conversion. The image keeps the size of the image, each sample at the
// pixels it covers, where OpenJPEG's has the size of the components: the
// picture checked in is the image at every second, or fourth, pixel.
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
				if matched.Bounds() != image.Rect(0, 0, 12, 8) {
					t.Fatalf("with MatchOpenJPEG the image is %v, and the file's is 12x8", matched.Bounds())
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
				n, over, at := differing(got, picture)
				switch {
				case w != pw || h != ph:
					t.Errorf("%s: opj_decompress writes %dx%d, and the components are %dx%d", what, pw, ph, w, h)
				case n != 0 && (over != 0 || f.openjpegCannot(enumCS) || enumCS != 24):
					t.Errorf("%s: %d of %d samples are not opj_decompress's, %d by more than one (the first in pixel %d)", what, n, len(picture), over, at/3)
				case n != 0:
					t.Logf("%s: this opj_decompress fuses a product of color_esycc_to_rgb, and %d of %d samples are one from it", what, n, len(picture))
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
		if !ok || !bytes.Equal(rgba.Pix, body) {
			t.Errorf("with MatchOpenJPEG sycc420-four.jp2 is a %T that is not opj_decompress's picture", matched)
		}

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
// image's coordinates, as Config.DecodeArea has it, the picture, and
// whether that picture is another than the same part of its picture of the
// whole file.
var areaPictures = []struct {
	file    string
	area    image.Rectangle
	picture string
	apart   bool
}{
	// The image at (3,1): an area at (5,3) of the reference grid, odd both
	// ways, and one at (4,2), past the image's own first column and row.
	{"nolabel-420-tiles.j2k", image.Rect(2, 2, 9, 7), "nolabel-420-tiles.area-2-2-9-7.ppm", true},
	{"nolabel-420-tiles.j2k", image.Rect(1, 1, 8, 6), "nolabel-420-tiles.area-1-1-8-6.ppm", false},
	{"nolabel-422-off.j2k", image.Rect(2, 2, 9, 7), "nolabel-422-off.area-2-2-9-7.ppm", true},
	{"sycc422.jp2", image.Rect(1, 1, 8, 6), "sycc422.area-1-1-8-6.ppm", true},
	{"sycc420.jp2", image.Rect(1, 1, 8, 6), "sycc420.area-1-1-8-6.ppm", true},
}

// TestMatchOpenJPEGOfAnAreaIsOpenJPEGsPictureOfIt: a decode area with
// Config.MatchOpenJPEG is the picture opj_decompress -d writes of that area,
// no sample differing. opj_decompress makes the area the image, so where the
// area's corner is at an odd column or row of the reference grid the first
// column or row of its picture has a Cb and Cr of 0, and the picture is not
// that part of its picture of the whole file: four of the five here are
// not, and the fifth, whose corner is at even places, is.
//
// A file at 4:4:4 has no such column or row, and an area of it is that part
// of the picture of the whole file, for the option as for opj_decompress.
//
// Where the tools are on PATH, opj_decompress writes the five again, and its
// picture of each area of syccAreas of each file it converts by shape, the
// codestream alone and labeled sRGB, is the option's image of that area. Of
// an area that holds no sample of the color differences it fails, where the
// option returns an image; and of a codestream of HT code-blocks it writes
// no picture of an area that can be held to, the samples themselves being
// lost, so those two files are held without it only, to its conversion of
// their own samples
// (TestAnAreaOrAReductionWithMatchOpenJPEGIsTheConversionOfItsPlanes).
func TestMatchOpenJPEGOfAnAreaIsOpenJPEGsPictureOfIt(t *testing.T) {
	for _, p := range areaPictures {
		file, area := readOracle(t, p.file), p.area
		w, h, _, maxv, rgb := readOracleRaster(t, filepath.Join("testdata", "oracle", p.picture))
		got, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true, DecodeArea: &area})
		if err != nil {
			t.Fatalf("%s: %v", p.picture, err)
		}
		requireOpenJPEGsPicture(t, p.picture, got, w, h, maxv, rgb)

		whole, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
		if err != nil {
			t.Fatalf("%s: %v", p.file, err)
		}
		bits := 0
		for 1<<bits-1 < maxv {
			bits++
		}
		part := interleaved(cropped(colorPlanes(imageColors(t, whole, bits)), whole.Bounds().Dx(), area))
		if n, _, _ := differing(part, rgb); (n != 0) != p.apart {
			t.Errorf("%s: %d samples are not those of the same part of the whole file's image, and apart is %v", p.picture, n, p.apart)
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
		// picture is what opj_decompress -d writes of an area, or nil and
		// what it printed where it fails.
		picture := func(t *testing.T, file []byte, off image.Point, area image.Rectangle) ([]byte, string) {
			t.Helper()
			dir := t.TempDir()
			in, out := filepath.Join(dir, "in.j2k"), filepath.Join(dir, "out.ppm")
			if err := os.WriteFile(in, file, 0o644); err != nil {
				t.Fatal(err)
			}
			a := area.Add(off)
			d := fmt.Sprintf("%d,%d,%d,%d", a.Min.X, a.Min.Y, a.Max.X, a.Max.Y)
			b, err := exec.Command(tool, "-i", in, "-o", out, "-d", d).CombinedOutput()
			if err != nil {
				return nil, string(b)
			}
			return readOracleBytes(t, out), string(b)
		}
		if theirs, text := picture(t, full, image.Point{}, odd); !bytes.Equal(ppmBody(t, theirs), ppmBody(t, readOracle(t, "sycc.ppm"), odd)) {
			t.Errorf("opj_decompress -d of sycc.jp2 does not write that part of sycc.ppm\n%s", text)
		}
		offsets := map[string]image.Point{}
		for _, f := range convertedFiles() {
			offsets[f.name] = f.off
		}
		for _, p := range areaPictures {
			if again, text := picture(t, codestreamOf(t, readOracle(t, p.file)), offsets[p.file], p.area); !bytes.Equal(again, readOracle(t, p.picture)) {
				t.Errorf("opj_decompress -d writes %d bytes that are not %s\n%s", len(again), p.picture, text)
			}
		}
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
				theirs, text := picture(t, cs, f.off, area)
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
				for _, area := range syccAreas {
					what := fmt.Sprintf("%s, %s, area %v", f.name, name, area)
					part := area.Intersect(image.Rect(0, 0, f.w, f.h))
					got, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true, DecodeArea: &area})
					if err != nil {
						t.Fatalf("%s: %v", what, err)
					}
					theirs, text := picture(t, file, f.off, part)
					// An area that holds no sample of the second and third
					// components, between two of them: opj_decompress
					// decodes nothing of those and fails, where this
					// package gives each pixel the sample over it.
					a := part.Add(f.off)
					if ceilDiv(a.Max.X, f.dx) == ceilDiv(a.Min.X, f.dx) || ceilDiv(a.Max.Y, f.dy) == ceilDiv(a.Min.Y, f.dy) {
						if theirs != nil || !strings.Contains(text, "Failed to decode component 1") {
							t.Errorf("%s: opj_decompress wrote %d bytes of an area with no chroma sample\n%s", what, len(theirs), text)
						}
						continue
					}
					if theirs == nil {
						t.Fatalf("%s: opj_decompress failed\n%s", what, text[max(0, len(text)-600):])
					}
					ppm := filepath.Join(t.TempDir(), "area.ppm")
					if err := os.WriteFile(ppm, theirs, 0o644); err != nil {
						t.Fatal(err)
					}
					w, h, _, maxv, rgb := readOracleRaster(t, ppm)
					requireOpenJPEGsPicture(t, what, got, w, h, maxv, rgb)
				}
			}
		}
	})
}

// ppmBody returns the samples of an 8-bit .ppm, or with an area those of
// that part of it, as bytes.
func ppmBody(t *testing.T, ppm []byte, area ...image.Rectangle) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "body.ppm")
	if err := os.WriteFile(path, ppm, 0o644); err != nil {
		t.Fatal(err)
	}
	w, _, _, _, rgb := readOracleRaster(t, path)
	if len(area) == 1 {
		rgb = interleaved(cropped(colorPlanes(rgb), w, area[0]))
	}
	out := make([]byte, len(rgb))
	for i, v := range rgb {
		out[i] = byte(v)
	}
	return out
}
