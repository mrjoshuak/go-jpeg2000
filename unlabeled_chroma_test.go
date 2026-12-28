package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A codestream nothing labels, of a luma and two color differences, is read
// as sYCC: defect 190.
//
// Decode returned the three components of such a codestream as red, green
// and blue. Of the 288 samples of the codestream in testdata/oracle/sycc420.jp2
// 286 were then not the ones opj_decompress 2.5.4 returns for it, by up to 246,
// and all 288 of the one in sycc422.jp2, by up to 253: OpenJPEG takes three
// components for sYCC where the first is as wide as it is high and the second
// is subsampled across (opj_decompress.c), and converts 4:2:0 and 4:2:2.
//
// The expected values here are OpenJPEG's: the image it returns for each
// codestream, where it returns one, and the samples each codestream was made
// from, which the test that needs the tools holds to the components it
// returns. The codestreams are opj_compress's and OpenJPH's.

// unlabeledFile is a codestream of a luma and two color differences
// subsampled alike, with no file around it to say what they are.
type unlabeledFile struct {
	// syccFile says the planes. Its name is a codestream of testdata/oracle,
	// or a JP2 file there whose codestream is the one meant: opj_compress
	// writes the same bytes for both from one input.
	syccFile
	bits int // of each component
	// ppm is the image opj_decompress returns for the codestream, in
	// testdata/oracle, or "" where it returns none.
	ppm string
	// opj is what opj_decompress makes of the codestream: "image", or the
	// three components apart, with or without the line that it cannot
	// convert them.
	opj string
	// args are what opj_compress was given, after -i and -o, to write the
	// codestream from the raw planes; nil for a codestream of OpenJPH's.
	args []string
}

const (
	opjImage      = "image"
	opjComponents = "components"
	opjCannot     = "components, CAN NOT CONVERT"
)

func opjArgs(s string) []string { return strings.Fields(s) }

// unlabeledFiles has the unlike cases first: an image offset that is odd in
// tiles of 5x3, 10 and 12 bits in tiles, an odd offset under 4:2:2 and
// OpenJPH's codestreams; then the other grids; and the plain two last.
var unlabeledFiles = []unlabeledFile{
	{syccFile{"nolabel-420-tiles.j2k", 12, 8, image.Pt(3, 1), 2, 2, 24, 1, image.YCbCrSubsampleRatio444}, 8,
		"nolabel-420-tiles.ppm", opjImage, opjArgs("-F 12,8,3,8,u@1x1:2x2:2x2 -n 2 -d 3,1 -T 1,1 -t 5,3")},
	{syccFile{"nolabel-422-10.j2k", 13, 7, image.Pt(2, 1), 2, 1, 45, 1, image.YCbCrSubsampleRatio422}, 10,
		"nolabel-422-10.ppm", opjImage, opjArgs("-F 13,7,3,10,u@1x1:2x1:2x1 -n 2 -d 2,1 -T 1,1 -t 5,3")},
	{syccFile{"nolabel-420-12.j2k", 13, 7, image.Pt(2, 2), 2, 2, 22, 1, image.YCbCrSubsampleRatio420}, 12,
		"nolabel-420-12.ppm", opjImage, opjArgs("-F 13,7,3,12,u@1x1:2x2:2x2 -n 2 -d 2,2 -T 1,1 -t 5,3")},
	{syccFile{"nolabel-422-off.j2k", 13, 7, image.Pt(1, 0), 2, 1, 45, 1, image.YCbCrSubsampleRatio444}, 8,
		"nolabel-422-off.ppm", opjImage, opjArgs("-F 13,7,3,8,u@1x1:2x1:2x1 -n 2 -d 1,0")},
	{syccFile{"nolabel-420-behind.j2k", 7, 9, image.Pt(3, 3), 2, 2, 15, 1, image.YCbCrSubsampleRatio444}, 8,
		"nolabel-420-behind.ppm", opjImage, opjArgs("-F 7,9,3,8,u@1x1:2x2:2x2 -n 2 -d 3,3")},
	{syccFile{"sycc420-tiles-ht.j2c", 13, 7, image.Pt(2, 2), 2, 2, 28, 1, image.YCbCrSubsampleRatio420}, 8, "", opjImage, nil},
	{syccFile{"sycc420-odd-ht.j2c", 13, 7, image.Pt(0, 0), 2, 2, 28, 2, image.YCbCrSubsampleRatio420}, 8, "", opjImage, nil},
	{syccFile{"sycc440.jp2", 12, 8, image.Pt(0, 0), 1, 2, 48, 1, image.YCbCrSubsampleRatio440}, 8,
		"", opjComponents, opjArgs("-F 12,8,3,8,u@1x1:1x2:1x2 -n 2")},
	{syccFile{"sycc411.jp2", 12, 8, image.Pt(0, 0), 4, 1, 24, 1, image.YCbCrSubsampleRatio411}, 8,
		"", opjCannot, opjArgs("-F 12,8,3,8,u@1x1:4x1:4x1 -n 2")},
	{syccFile{"sycc410.jp2", 12, 8, image.Pt(0, 0), 4, 2, 12, 1, image.YCbCrSubsampleRatio410}, 8,
		"", opjCannot, opjArgs("-F 12,8,3,8,u@1x1:4x2:4x2 -n 2")},
	{syccFile{"sycc-2x4.jp2", 12, 8, image.Pt(0, 0), 2, 4, 12, 1, image.YCbCrSubsampleRatio444}, 8,
		"", opjCannot, opjArgs("-F 12,8,3,8,u@1x1:2x4:2x4 -n 2")},
	{syccFile{"sycc422.jp2", 12, 8, image.Pt(0, 0), 2, 1, 48, 1, image.YCbCrSubsampleRatio422}, 8,
		"nolabel-422.ppm", opjImage, opjArgs("-F 12,8,3,8,u@1x1:2x1:2x1 -n 2")},
	{syccFile{"sycc420.jp2", 12, 8, image.Pt(0, 0), 2, 2, 24, 2, image.YCbCrSubsampleRatio420}, 8,
		"nolabel-420.ppm", opjImage, opjArgs("-F 12,8,3,8,u@1x1:2x2:2x2 -n 3")},
}

// requireOpenJPEGsPicture holds the colors of m to rgb, the image
// opj_decompress returns, with no sample differing: what Config.MatchOpenJPEG
// returns of a lossless file at full size, the pixels in front of the first
// chroma sample among them.
//
// OpenJPEG converts in floating point, so a picture of its is one build's.
// Each picture kept in testdata/oracle that an image is held to here is the
// one OpenJPEG 2.5.4 writes when compiled by clang for arm64 with
// -ffp-contract=off, which evaluates the source as it is written. The picture
// of the opj_decompress that is installed is not held this way: it may cut a
// sample the other way where the exact value is within its rounding of the
// cut, and goes through requireTheBuildsPicture.
func requireOpenJPEGsPicture(t *testing.T, what string, m image.Image, w, h, maxv int, rgb []int) {
	t.Helper()
	bits := 0
	for 1<<bits-1 < maxv {
		bits++
	}
	if m.Bounds() != image.Rect(0, 0, w, h) {
		t.Fatalf("%s: the image is %v, and OpenJPEG's is %dx%d", what, m.Bounds(), w, h)
	}
	got := imageColors(t, m, bits)
	if n, _, at := differing(got, rgb); n != 0 {
		t.Errorf("%s: %d of %d samples are not OpenJPEG's; pixel (%d,%d) is %v and its %v",
			what, n, len(rgb), at/3%w, at/3/w, got[at/3*3:at/3*3+3], rgb[at/3*3:at/3*3+3])
	}
}

// codestream returns the codestream, which no box is around.
func (f unlabeledFile) codestream(t *testing.T) []byte {
	t.Helper()
	cs := codestreamOf(t, readOracle(t, f.name))
	if !bytes.HasPrefix(cs, []byte{0xFF, 0x4F, 0xFF, 0x51}) {
		t.Fatalf("%s: not a codestream", f.name)
	}
	return cs
}

// raw is the input opj_compress wrote the codestream from (testdata/README):
// the luma and then each chroma plane, of as many samples as opj_compress
// reads of it, at 8 bits a byte each and at more two, the sample shifted up
// to the depth with the number of its plane added.
func (f unlabeledFile) raw() []byte {
	var out []byte
	for c, n := range []int{f.w * f.h, f.read, f.read} {
		for i := 0; i < n; i++ {
			if f.bits == 8 {
				out = append(out, syccSample(c, i))
				continue
			}
			out = binary.BigEndian.AppendUint16(out, uint16(int(syccSample(c, i))<<(f.bits-8)+c))
		}
	}
	return out
}

// before is how many pixels of a row, and of a column, are in front of the
// first chroma sample: an image offset that is no multiple of the chroma's
// factor puts the first pixels there (ISO/IEC 15444-1 B.2).
func (f unlabeledFile) before() (x, y int) {
	return ceilDiv(f.off.X, f.dx)*f.dx - f.off.X, ceilDiv(f.off.Y, f.dy)*f.dy - f.off.Y
}

// imageColors returns the red, green and blue of every pixel at bits: the
// color of an image.YCbCr, the samples of an image.RGBA, and those of an
// image.RGBA64 as they were before they were scaled to 16 bits.
func imageColors(t *testing.T, m image.Image, bits int) []int {
	t.Helper()
	maxv := 1<<bits - 1
	b := m.Bounds()
	out := make([]int, 0, 3*b.Dx()*b.Dy())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			switch m := m.(type) {
			case *image.YCbCr:
				c := m.YCbCrAt(x, y)
				r, g, bl := color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
				out = append(out, int(r), int(g), int(bl))
			case *image.RGBA:
				c := m.RGBAAt(x, y)
				out = append(out, int(c.R), int(c.G), int(c.B))
			case *image.RGBA64:
				c := m.RGBA64At(x, y)
				for _, s := range []uint16{c.R, c.G, c.B} {
					// scaleTo16 rounds down. In 64 bits: a sample of 16
					// bits times maxv does not fit an int of 32.
					out = append(out, int((int64(s)*int64(maxv)+65534)/65535))
				}
			default:
				t.Fatalf("a %T has no red, green and blue here", m)
			}
		}
	}
	return out
}

// requireOpenJPEGsColors holds the colors of m to within one of rgb, the
// image opj_decompress returns for the codestream, of which w, h and maxv are
// the size and the largest value.
//
// A pixel in front of the first chroma sample of its row or column, which an
// image offset that is odd makes, is left out and counted. opj_decompress
// gives such pixels a chroma of 0, which is neither the sample nearest nor a
// neutral one (color.c: "if img->x0 is odd, then first column shall use
// Cb/Cr = 0", and the same of y0 and the first line), and Decode the first
// sample of the row or column. Those pixels are held to the planes instead,
// and how many of them are not OpenJPEG's is logged.
func (f unlabeledFile) requireOpenJPEGsColors(t *testing.T, what string, m image.Image, w, h, maxv int, rgb []int) {
	t.Helper()
	if w != f.w || h != f.h || maxv != 1<<f.bits-1 || m.Bounds() != image.Rect(0, 0, w, h) {
		t.Fatalf("%s: the image is %v, and OpenJPEG's is %dx%d of values up to %d", what, m.Bounds(), w, h, maxv)
	}
	got := imageColors(t, m, f.bits)
	bx, by := f.before()
	exact, over, left, leftOff := 0, 0, 0, 0
	for i := 0; i < w*h; i++ {
		if i%w < bx || i/w < by {
			left++
			for c := 0; c < 3; c++ {
				if d := got[3*i+c] - rgb[3*i+c]; d < -1 || d > 1 {
					leftOff++
					break
				}
			}
			continue
		}
		for c := 0; c < 3; c++ {
			switch d := got[3*i+c] - rgb[3*i+c]; {
			case d == 0:
				exact++
			case d < -1 || d > 1:
				over++
				if over == 1 {
					t.Errorf("%s: pixel (%d,%d) has %d in channel %d, and OpenJPEG returns %d", what, i%w, i/w, got[3*i+c], c, rgb[3*i+c])
				}
			}
		}
	}
	if over > 0 {
		t.Errorf("%s: %d of %d samples are more than one from OpenJPEG's", what, over, 3*(w*h-left))
	}
	if want := w*h - (w-bx)*(h-by); left != want {
		t.Errorf("%s: %d pixels were left out, and %d are in front of the first chroma sample", what, left, want)
	}
	t.Logf("%s: %d of %d samples are OpenJPEG's exactly and the rest within one; %d pixels in front of the first chroma sample are left out, %d of them not OpenJPEG's",
		what, exact, 3*(w*h-left), left, leftOff)
}

// TestACodestreamOfLumaAndChromaIsReadAsSYCC holds Decode of each codestream
// to what it stores and to what OpenJPEG returns for it. At 8 bits the image
// is an image.YCbCr of the samples the codestream was made from, at the
// codestream's ratio where package image has it and the image's corner is on
// the chroma grid; deeper it is an image.RGBA64. Its colors are within one of
// the image opj_decompress returns, where it returns one. With
// Config.MatchOpenJPEG the image is of red, green and blue: OpenJPEG's
// image where it returns one, no sample differing, which is its pairing and
// its conversion of the stored planes (asOpenJPEGConverts), and the
// standard's conversion of them where it returns the components apart.
// DecodeMetadata goes on saying that the file names no colorspace.
func TestACodestreamOfLumaAndChromaIsReadAsSYCC(t *testing.T) {
	for _, f := range unlabeledFiles {
		t.Run(f.name, func(t *testing.T) {
			cs := f.codestream(t)
			meta, err := DecodeMetadata(bytes.NewReader(cs))
			if err != nil {
				t.Fatal(err)
			}
			if meta.ColorSpace != ColorSpaceUnspecified {
				t.Errorf("DecodeMetadata says ColorSpace %d of a codestream, which names none", meta.ColorSpace)
			}
			got := decodeBytes(t, cs)
			matched, err := DecodeConfig(bytes.NewReader(cs), &Config{MatchOpenJPEG: true})
			if err != nil {
				t.Fatalf("with MatchOpenJPEG: %v", err)
			}
			want := "*image.RGBA64"
			if f.bits == 8 {
				want = "*image.RGBA"
				f.requirePlanes(t, cs)
			} else if kind := fmt.Sprintf("%T", got); kind != want {
				t.Fatalf("Decode returns a %s at %d bits, want %s", kind, f.bits, want)
			}
			if kind := fmt.Sprintf("%T", matched); kind != want {
				t.Fatalf("with MatchOpenJPEG Decode returns a %s, want %s", kind, want)
			}
			if f.ppm != "" {
				w, h, chans, maxv, rgb := readOracleRaster(t, filepath.Join("testdata", "oracle", f.ppm))
				if chans != 3 {
					t.Fatalf("%s is not an image of three channels", f.ppm)
				}
				f.requireOpenJPEGsColors(t, "Decode", got, w, h, maxv, rgb)
				requireOpenJPEGsPicture(t, "with MatchOpenJPEG", matched, w, h, maxv, rgb)
			}
			// With the option, the conversion of the stored planes: OpenJPEG's
			// own where it converts them, and the standard's where it writes
			// the components apart and there is no picture of its to match.
			ch := storedColors(t, cs)
			if f.opj == opjImage {
				ch = asOpenJPEGConverts(t, cs, f.bits)
			} else {
				convertSYCCToRGB(ch, f.bits)
			}
			requireColors(t, "with MatchOpenJPEG", matched, f.bits, ch)
		})
	}
}

// TestAnAreaOrAReductionOfAnUnlabeledCodestreamIsItsPlanes: every area at
// every resolution of each codestream is the image.YCbCr of the planes
// DecodeFloat returns for the same request, at 8 bits, and deeper their
// conversion from sYCC: the verdict is the whole decode's and is not asked
// again for a part of it.
func TestAnAreaOrAReductionOfAnUnlabeledCodestreamIsItsPlanes(t *testing.T) {
	var shallow []syccFile
	for _, f := range unlabeledFiles {
		if f.bits == 8 {
			shallow = append(shallow, f.syccFile)
			continue
		}
		cs := f.codestream(t)
		for reduce := 0; reduce <= f.levels; reduce++ {
			for _, area := range append([]image.Rectangle{{}}, syccAreas...) {
				cfg := &Config{ReduceResolution: reduce}
				if !area.Empty() {
					a := area
					cfg.DecodeArea = &a
				}
				name := fmt.Sprintf("%s, reduce %d, area %v", f.name, reduce, area)
				planes, perr := DecodeFloatConfig(bytes.NewReader(cs), cfg)
				got, err := DecodeConfig(bytes.NewReader(cs), cfg)
				if perr != nil || err != nil { // an area between the samples of the resolution
					if perr == nil || err == nil || perr.Error() != strings.TrimPrefix(err.Error(), "decoding tiles: ") {
						t.Errorf("%s: Decode says %v and DecodeFloat %v", name, err, perr)
					}
					continue
				}
				ch := make([][]int32, 3)
				for c := range ch {
					ch[c] = make([]int32, len(planes.Components[c]))
					for i, v := range planes.Components[c] {
						ch[c][i] = int32(v)
					}
				}
				convertSYCCToRGB(ch, f.bits)
				if got.Bounds() != image.Rect(0, 0, planes.Width, planes.Height) {
					t.Fatalf("%s: the image is %v, and the planes %dx%d", name, got.Bounds(), planes.Width, planes.Height)
				}
				for i, v := range imageColors(t, got, f.bits) {
					if want := int(ch[i%3][i/3]); v != want {
						t.Fatalf("%s: sample %d of pixel %d is %d, and the conversion of the planes %d", name, i%3, i/3, v, want)
					}
				}
			}
		}
	}
	requireAreasArePlanes(t, shallow, func(f syccFile) []byte { return codestreamOf(t, readOracle(t, f.name)) })
}

// gridSample is the sample over pixel (x, y) of plane c of a 12x8 fixture
// with no image offset, whose plane c is subsampled by grid[c]: sample i of
// the plane as testdata/README's raw input has it.
func gridSample(grid [][2]int, c, x, y int) uint8 {
	dx, dy := grid[c][0], grid[c][1]
	return syccSample(c, (y/dy)*(12/dx)+x/dx)
}

// TestWhatIsNotLumaAndChromaWithNoLabelIsReadAsBefore holds each thing the
// rule for a file with no label does not take to what Decode returned for it
// before: three components of one size, a fourth component, color
// differences on two grids, a luma that is subsampled too, and a palette
// between the components and the channels are the stored samples, as red,
// green and blue; signed components are refused, by name. A label is
// believed over the shape: under sRGB, under a profile and under a number
// that names nothing, the same three planes come back as they are stored.
//
// Config.MatchOpenJPEG changes none of the first four and not the refusal.
// The palette and the three labels it does not go by, since OpenJPEG goes by
// the shape of the channels whatever else the file says (defect 193): with it
// each of those four is the conversion from sYCC of what Decode returns.
func TestWhatIsNotLumaAndChromaWithNoLabelIsReadAsBefore(t *testing.T) {
	sub, four := readOracle(t, "sycc420.jp2"), readOracle(t, "sycc420-four.jp2")
	g420 := [][2]int{{1, 1}, {2, 2}, {2, 2}, {1, 1}}
	relabel := func(colr []byte) []byte { return editJP2(t, sub, replacedBox("colr", colr)) }
	// The second and third channels through a palette of 256 entries whose
	// two columns hold 255 less the index and the index less one: a file
	// with no label whose channels are not its components.
	palette := editJP2(t, sub, edits(withoutBox("colr"),
		withBox("pclr", pclrBody(256, []byte{7, 7}, func(e, c int) uint64 { return uint64([]int{255 - e, (e + 255) % 256}[c]) })),
		withBox("cmap", cmapBody([3]int{0, 0, 0}, [3]int{1, 1, 0}, [3]int{2, 1, 1}))))
	through := func(c int, v uint8) uint8 { return []uint8{v, 255 - v, v - 1}[c] }
	plain := func(_ int, v uint8) uint8 { return v }
	for _, c := range []struct {
		name string
		file []byte
		grid [][2]int
		seen func(c int, v uint8) uint8 // what a stored sample of channel c comes back as
		// byShape is a file Config.MatchOpenJPEG reads by the shape of its
		// channels, where Decode does not.
		byShape bool
	}{
		{"a fourth component", codestreamOf(t, four), g420, plain, false},
		{"Cb and Cr on two grids", codestreamOf(t, readOracle(t, "sycc-apart.jp2")), [][2]int{{1, 1}, {2, 2}, {2, 1}}, plain, false},
		{"the luma subsampled with the chroma", codestreamOf(t, readOracle(t, "sycc-luma-2x2.jp2")), [][2]int{{2, 2}, {2, 2}, {2, 2}}, plain, false},
		{"no color specification box and a palette", palette, g420[:3], through, true},
		{"labeled sRGB", relabel(enumColr(16)), g420[:3], plain, true},
		{"labeled by a profile", relabel(append([]byte{2, 0, 0}, "a profile, by METH 2; nothing here reads it"...)), g420[:3], plain, true},
		{"labeled with a number that names nothing", relabel(enumColr(99)), g420[:3], plain, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := decodeBytes(t, c.file)
			m, ok := got.(*image.RGBA)
			if !ok || m.Rect != image.Rect(0, 0, 12, 8) {
				t.Fatalf("Decode returns a %T of %v, want an *image.RGBA of 12x8", got, got.Bounds())
			}
			for y := 0; y < 8; y++ {
				for x := 0; x < 12; x++ {
					want := color.RGBA{A: 255}
					for ch, p := range []*uint8{&want.R, &want.G, &want.B, &want.A}[:len(c.grid)] {
						*p = c.seen(ch, gridSample(c.grid, ch, x, y))
					}
					if px := m.RGBAAt(x, y); px != want {
						t.Fatalf("pixel (%d,%d) is %v, and the file stores %v", x, y, px, want)
					}
				}
			}
			matched, err := DecodeConfig(bytes.NewReader(c.file), &Config{MatchOpenJPEG: true})
			if err != nil {
				t.Fatalf("with MatchOpenJPEG: %v", err)
			}
			if !c.byShape {
				if !reflect.DeepEqual(matched, got) {
					t.Error("with MatchOpenJPEG the image is not the one Decode returns")
				}
				return
			}
			want := make([][]int32, 3)
			for i, v := range imageColors(t, got, 8) {
				want[i%3] = append(want[i%3], int32(v))
			}
			convertSYCCAsOpenJPEG(want, 8)
			requireColors(t, "with MatchOpenJPEG", matched, 8, want)
		})
	}

	t.Run("three components of one size", func(t *testing.T) {
		cs := codestreamOf(t, readOracle(t, "sycc.jp2"))
		w, h, rgb := oraclePPM(t, "nolabel-444.ppm")
		requireRGB(t, decodeBytes(t, cs), w, h, rgb)
		matched, err := DecodeConfig(bytes.NewReader(cs), &Config{MatchOpenJPEG: true})
		if err != nil {
			t.Fatalf("with MatchOpenJPEG: %v", err)
		}
		requireRGB(t, matched, w, h, rgb)
	})

	t.Run("signed", func(t *testing.T) {
		cs := codestreamOf(t, readOracle(t, "sycc-signed.jp2"))
		for _, cfg := range []*Config{{}, {MatchOpenJPEG: true}} {
			_, err := DecodeConfig(bytes.NewReader(cs), cfg)
			if err == nil || !strings.Contains(err.Error(), "returning signed samples as an image.Image (component 0 is signed") {
				t.Errorf("MatchOpenJPEG %v: %v", cfg.MatchOpenJPEG, err)
			}
		}
		if _, _, err := image.DecodeConfig(bytes.NewReader(cs)); err == nil {
			t.Error("image.DecodeConfig gives a model for it")
		}
	})
}

// ignoredColorFiles are files of a brand that may give its color by any ICC
// profile or by the code points of ITU-T H.273 (METH 3 and 5, T.814 Table D.1
// and T.801 Table M.22), around a codestream: boxes Decode reads and
// Config.MatchOpenJPEG does not, as OpenJPEG does not.
func ignoredColorFiles(t *testing.T, cs []byte) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	for _, brand := range []string{"jph ", "jpx "} {
		files[brand+"METH 3"] = colorFile(t, brand, cs, append([]byte{3, 0, 1}, "a profile of any class; nothing here reads it"...))
		files[brand+"METH 5"] = colorFile(t, brand, cs, parameterizedColr(1, 1, 1, true))
	}
	return files
}

// TestMatchOpenJPEGReadsAFileWhoseColorBoxItIgnoresByItsShape: a JPH or JPX
// file that gives its color by a profile of METH 3 or by code points names
// one, and Decode believes it over the shape of the components: the image is
// of red, green and blue, converted by the code points or as stored, and no
// image.YCbCr. Config.MatchOpenJPEG does not read such a box, so with the
// option the file names no colorspace, and over a luma and two subsampled
// color differences it is the image of the codestream alone: sYCC converted,
// which is not the stored samples.
func TestMatchOpenJPEGReadsAFileWhoseColorBoxItIgnoresByItsShape(t *testing.T) {
	cs := readOracle(t, "sycc420-tiles-ht.j2c")
	alone, err := DecodeConfig(bytes.NewReader(cs), &Config{MatchOpenJPEG: true})
	if err != nil {
		t.Fatal(err)
	}
	stored := decodeBytes(t, colorFile(t, "jp2 ", cs, enumColr(16)))
	if _, ok := alone.(*image.RGBA); !ok || reflect.DeepEqual(alone, stored) {
		t.Fatalf("with MatchOpenJPEG the codestream alone is a %T, the stored samples: %v", alone, reflect.DeepEqual(alone, stored))
	}
	for name, file := range ignoredColorFiles(t, cs) {
		t.Run(name, func(t *testing.T) {
			md, err := DecodeMetadata(bytes.NewReader(file))
			if err != nil || md.ColorSpace != ColorSpaceUnknown {
				t.Fatalf("DecodeMetadata: ColorSpace %d, %v", md.ColorSpace, err)
			}
			got := decodeBytes(t, file)
			if _, ok := got.(*image.RGBA); !ok || reflect.DeepEqual(got, alone) {
				t.Errorf("Decode returns a %T, the image of the codestream alone: %v", got, reflect.DeepEqual(got, alone))
			}
			if converts := md.CodePoints != nil; reflect.DeepEqual(got, stored) == converts {
				t.Errorf("Decode returns the stored samples: %v, and the file has code points: %v", !converts, converts)
			}
			if cfg, _, err := image.DecodeConfig(bytes.NewReader(file)); err != nil || cfg.ColorModel != got.ColorModel() {
				t.Errorf("image.DecodeConfig's model is not that of the %T Decode returns (%v)", got, err)
			}
			matched, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
			if err != nil || !reflect.DeepEqual(matched, alone) {
				t.Errorf("with MatchOpenJPEG the image is not that of the codestream alone (%v)", err)
			}
		})
	}
}

// opjOutput runs opj_decompress on a codestream, asking for a .ppm, and
// returns what it printed and the files it wrote: out.ppm, or out_0.pgm,
// out_1.pgm and out_2.pgm where it returns the components apart.
func opjOutput(t *testing.T, tool string, cs []byte) (text string, files map[string][]byte) {
	t.Helper()
	dir, out := t.TempDir(), t.TempDir()
	in := filepath.Join(dir, "in.j2k")
	if err := os.WriteFile(in, cs, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command(tool, "-i", in, "-o", filepath.Join(out, "out.ppm")).CombinedOutput()
	if err != nil {
		t.Fatalf("opj_decompress: %v\n%s", err, b[max(0, len(b)-600):])
	}
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	files = map[string][]byte{}
	for _, e := range entries {
		if files[e.Name()], err = os.ReadFile(filepath.Join(out, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	return string(b), files
}

// TestOpenJPEGReadsACodestreamOfLumaAndChromaAsHere runs the tools on every
// codestream of unlabeledFiles. opj_compress writes each of its own again
// from the raw planes, byte for byte. opj_decompress, asked for an image,
// returns one for 4:2:0 and 4:2:2. Where a .ppm is kept beside the
// codestream, each sample of that image is the .ppm's unless the exact value
// of sycc_to_rgb's expression is within its rounding of the cut, where a
// build may write the other of two (requireABuildOfOpenJPEG). Either way the
// image is within one of Decode's colors;
// for 4:4:0 it returns the three components apart and says nothing, and for
// 4:1:1, 4:1:0 and 2x4 the same after "CAN NOT CONVERT". Those components are
// the planes of the image.YCbCr Decode returns, as are the ones it returns
// one at a time from every 8-bit codestream at every resolution.
func TestOpenJPEGReadsACodestreamOfLumaAndChromaAsHere(t *testing.T) {
	tool := openJPEG(t)
	compress, err := exec.LookPath("opj_compress")
	if err != nil {
		t.Skip("opj_compress is not on PATH")
	}
	for _, f := range unlabeledFiles {
		t.Run(f.name, func(t *testing.T) {
			cs := f.codestream(t)
			if f.args != nil {
				dir := t.TempDir()
				in, out := filepath.Join(dir, "in.raw"), filepath.Join(dir, "out.j2k")
				if err := os.WriteFile(in, f.raw(), 0o644); err != nil {
					t.Fatal(err)
				}
				if text, err := exec.Command(compress, append([]string{"-i", in, "-o", out}, f.args...)...).CombinedOutput(); err != nil {
					t.Fatalf("opj_compress: %v\n%s", err, text[max(0, len(text)-600):])
				}
				if again, err := os.ReadFile(out); err != nil || !bytes.Equal(again, cs) {
					t.Fatalf("opj_compress %s writes %d bytes that are not the fixture's %d (%v)", strings.Join(f.args, " "), len(again), len(cs), err)
				}
			}

			text, files := opjOutput(t, tool, cs)
			said := opjComponents
			switch {
			case files["out.ppm"] != nil && len(files) == 1:
				said = opjImage
			case strings.Contains(text, "CAN NOT CONVERT"):
				said = opjCannot
			}
			if said != f.opj {
				t.Fatalf("opj_decompress returns %q and wrote %d files, want %q\n%s", said, len(files), f.opj, text)
			}
			got := decodeBytes(t, cs)
			if said == opjImage {
				w, h, maxv, rgb := rasterOf(t, files["out.ppm"])
				if f.ppm != "" {
					_, _, _, _, kept := readOracleRaster(t, filepath.Join("testdata", "oracle", f.ppm))
					requireABuildOfOpenJPEG(t, f.ppm, opjBandsOf(t, cs, f.bits, image.Rectangle{}, 0), rgb, kept)
				}
				f.requireOpenJPEGsColors(t, "Decode", got, w, h, maxv, rgb)
			} else {
				m, ok := got.(*image.YCbCr)
				if !ok {
					t.Fatalf("Decode returns a %T", got)
				}
				for c, sub := range [][2]int{{1, 1}, {f.dx, f.dy}, {f.dx, f.dy}} {
					path := filepath.Join(t.TempDir(), "c.pgm")
					if err := os.WriteFile(path, files[fmt.Sprintf("out_%d.pgm", c)], 0o644); err != nil {
						t.Fatal(err)
					}
					w, h, _, _, theirs := readOracleRaster(t, path)
					if w != f.w/sub[0] || h != f.h/sub[1] {
						t.Fatalf("OpenJPEG's component %d is %dx%d", c, w, h)
					}
					for y := 0; y < f.h; y++ {
						for x := 0; x < f.w; x++ {
							px := m.YCbCrAt(x, y)
							if mine, want := int([]uint8{px.Y, px.Cb, px.Cr}[c]), theirs[(y/sub[1])*w+x/sub[0]]; mine != want {
								t.Fatalf("pixel (%d,%d) has %d in plane %d, and OpenJPEG's component has %d over it", x, y, mine, c, want)
							}
						}
					}
				}
			}
			if f.bits != 8 {
				return
			}
			for reduce := 0; reduce <= f.levels; reduce++ {
				f.requireOpenJPEGsPlanes(t, tool, cs, reduce)
			}
		})
	}

	// What the rule does not take, as opj_decompress has it: three
	// components of one size are an image of them as they are stored, which
	// is the .ppm kept; and the planes under a label that is believed here
	// are, to OpenJPEG, sYCC under that label too.
	t.Run("three components of one size", func(t *testing.T) {
		text, files := opjOutput(t, tool, codestreamOf(t, readOracle(t, "sycc.jp2")))
		if !bytes.Equal(files["out.ppm"], readOracle(t, "nolabel-444.ppm")) || len(files) != 1 {
			t.Errorf("opj_decompress does not write nolabel-444.ppm\n%s", text)
		}
	})
	t.Run("labeled sRGB", func(t *testing.T) {
		sub := readOracle(t, "sycc420.jp2")
		_, alone := opjOutput(t, tool, codestreamOf(t, sub))
		_, files := opjOutput(t, tool, editJP2(t, sub, replacedBox("colr", enumColr(16))))
		if alone["out.ppm"] == nil || !bytes.Equal(files["out.ppm"], alone["out.ppm"]) {
			t.Error("opj_decompress does not return 4:2:0 planes labeled sRGB as it returns them with no label")
		}
	})
	// A box of METH 3 or 5 in a JPH or JPX file is one opj_decompress says it
	// ignores, and the image it returns is the codestream's.
	t.Run("a color specification box OpenJPEG ignores", func(t *testing.T) {
		cs := readOracle(t, "sycc420-tiles-ht.j2c")
		_, alone := opjOutput(t, tool, cs)
		if alone["out.ppm"] == nil {
			t.Fatal("opj_decompress returns no image for the codestream")
		}
		for name, file := range ignoredColorFiles(t, cs) {
			text, files := opjOutput(t, tool, file)
			if !strings.Contains(text, "we will ignore the entire Colour Specification box") || !bytes.Equal(files["out.ppm"], alone["out.ppm"]) {
				t.Errorf("%s: opj_decompress does not ignore the box and return the codestream's image\n%s", name, text)
			}
		}
	})
}
