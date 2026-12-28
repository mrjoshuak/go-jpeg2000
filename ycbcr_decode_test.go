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

// A file of sYCC is returned as its planes: the decode side of defect 148.
//
// The files are OpenJPEG's and OpenJPH's (testdata/README has the command of
// each): Decode converted every one to RGB, which gives back neither the
// samples nor, at 4:2:0, the size of what the file holds.

// syccSample is sample i of plane c in the raw input the fixtures were made
// from: no sample is 0, and no two planes are alike.
func syccSample(c, i int) uint8 { return uint8((i*(7+4*c)+c*61)%251 + 3) }

// syccFile is a fixture whose three components an image.YCbCr holds.
type syccFile struct {
	name   string
	w, h   int                       // of the image
	off    image.Point               // XOsiz and YOsiz
	dx, dy int                       // XRsiz and YRsiz of Cb and Cr
	read   int                       // samples of a chroma plane its encoder took from the input; the rest are 0
	levels int                       // decomposition levels
	ratio  image.YCbCrSubsampleRatio // of the image Decode returns for the whole file
}

var syccFiles = []syccFile{
	{"sycc420.jp2", 12, 8, image.Pt(0, 0), 2, 2, 24, 2, image.YCbCrSubsampleRatio420},
	{"sycc422.jp2", 12, 8, image.Pt(0, 0), 2, 1, 48, 1, image.YCbCrSubsampleRatio422},
	{"sycc440.jp2", 12, 8, image.Pt(0, 0), 1, 2, 48, 1, image.YCbCrSubsampleRatio440},
	{"sycc411.jp2", 12, 8, image.Pt(0, 0), 4, 1, 24, 1, image.YCbCrSubsampleRatio411},
	{"sycc410.jp2", 12, 8, image.Pt(0, 0), 4, 2, 12, 1, image.YCbCrSubsampleRatio410},
	// A grid no ratio of package image is.
	{"sycc-2x4.jp2", 12, 8, image.Pt(0, 0), 2, 4, 12, 1, image.YCbCrSubsampleRatio444},
	// Odd sizes: opj_compress filled 22 of the 28 samples of a chroma plane.
	{"sycc420-odd.jp2", 13, 7, image.Pt(0, 0), 2, 2, 22, 1, image.YCbCrSubsampleRatio420},
	// An image offset that is a multiple of the factors, and one that is not.
	{"sycc420-off22.jp2", 12, 8, image.Pt(2, 2), 2, 2, 24, 2, image.YCbCrSubsampleRatio420},
	{"sycc420-off11.jp2", 12, 8, image.Pt(1, 1), 2, 2, 24, 1, image.YCbCrSubsampleRatio444},
	// Tiles of 5x3 from (1, 1) under an image at (2, 2).
	{"sycc420-tiles.jp2", 12, 8, image.Pt(2, 2), 2, 2, 24, 1, image.YCbCrSubsampleRatio420},
	// HT codestreams of OpenJPH's, which are put in a JPH file here.
	{"sycc420-odd-ht.j2c", 13, 7, image.Pt(0, 0), 2, 2, 28, 2, image.YCbCrSubsampleRatio420},
	{"sycc420-tiles-ht.j2c", 13, 7, image.Pt(2, 2), 2, 2, 28, 1, image.YCbCrSubsampleRatio420},
}

// bytes returns the file. A codestream is put in a JPH file labeled sYCC.
func (f syccFile) bytes(t *testing.T) []byte {
	t.Helper()
	b := readOracle(t, f.name)
	if strings.HasSuffix(f.name, ".j2c") {
		return colorFile(t, "jph ", b, enumColr(18))
	}
	return b
}

// chromaWidth is how many columns a chroma plane has: a component has the
// samples from ceil(XOsiz / XRsiz) to ceil(Xsiz / XRsiz) (ISO/IEC 15444-1
// Equation B-2).
func (f syccFile) chromaWidth() int {
	return ceilDiv(f.off.X+f.w, f.dx) - ceilDiv(f.off.X, f.dx)
}

// stored is sample (x, y) of plane c as the file holds it.
func (f syccFile) stored(c, x, y int) uint8 {
	if c == 0 {
		return syccSample(0, y*f.w+x)
	}
	if i := y*f.chromaWidth() + x; i < f.read {
		return syccSample(c, i)
	}
	return 0
}

// sampleOver is which sample of a component subsampled by d is over place p
// of an image at off, reduce levels down. Sample X of a component is at X * d
// on the reference grid (ISO/IEC 15444-1 B.2), and the decoder repeats it
// over the places up to the next, and the first one over any before it.
func sampleOver(off, p, d, reduce int) int {
	at := ceilShift(off, reduce) + p
	return max(at/d-ceilShift(ceilDiv(off, d), reduce), 0)
}

// fileRatio is the ratio of package image for a grid of chroma, where the
// corner of the image is at a multiple of the factors: only then is each
// sample over the places Go reads it for.
func fileRatio(dx, dy int, corner image.Point) image.YCbCrSubsampleRatio {
	ratios := map[[2]int]image.YCbCrSubsampleRatio{
		{2, 1}: image.YCbCrSubsampleRatio422, {2, 2}: image.YCbCrSubsampleRatio420, {1, 2}: image.YCbCrSubsampleRatio440,
		{4, 1}: image.YCbCrSubsampleRatio411, {4, 2}: image.YCbCrSubsampleRatio410,
	}
	r, ok := ratios[[2]int{dx, dy}]
	if !ok || corner.X%dx != 0 || corner.Y%dy != 0 {
		return image.YCbCrSubsampleRatio444
	}
	return r
}

// TestDecodeReturnsAnSYCCFileAsItsPlanes holds every fixture to the samples
// it was made from. Decode returns an image.YCbCr at the file's ratio, whose
// planes are the file's sample for sample, where the type has the ratio and
// the image's corner is on the chroma grid, and one at 4:4:4 where not. Either
// way a pixel has the luma of its place and the chroma sample over it.
func TestDecodeReturnsAnSYCCFileAsItsPlanes(t *testing.T) {
	for _, f := range syccFiles {
		t.Run(f.name, func(t *testing.T) { f.requirePlanes(t, f.bytes(t)) })
	}
}

// requirePlanes holds what Decode returns for file, which has the planes of
// f, to the samples they were made from.
func (f syccFile) requirePlanes(t *testing.T, file []byte) {
	t.Helper()
	got := decodeBytes(t, file)
	m, ok := got.(*image.YCbCr)
	if !ok {
		t.Fatalf("Decode returns a %T", got)
	}
	if m.Rect != image.Rect(0, 0, f.w, f.h) || m.SubsampleRatio != f.ratio {
		t.Fatalf("the image is %v at %v, want %dx%d at %v", m.Rect, m.SubsampleRatio, f.w, f.h, f.ratio)
	}
	for y := 0; y < f.h; y++ {
		for x := 0; x < f.w; x++ {
			cx, cy := sampleOver(f.off.X, x, f.dx, 0), sampleOver(f.off.Y, y, f.dy, 0)
			want := color.YCbCr{Y: f.stored(0, x, y), Cb: f.stored(1, cx, cy), Cr: f.stored(2, cx, cy)}
			if c := m.YCbCrAt(x, y); c != want {
				t.Fatalf("pixel (%d,%d) is %v, and the file has %v", x, y, c, want)
			}
		}
	}
	if f.ratio == image.YCbCrSubsampleRatio444 {
		return
	}
	cw := f.chromaWidth()
	if m.CStride != cw || len(m.Cb)%cw != 0 || len(m.Cb) != len(m.Cr) {
		t.Fatalf("the chroma planes are %d and %d samples in rows of %d, and the file's rows are of %d", len(m.Cb), len(m.Cr), m.CStride, cw)
	}
	for i := range m.Cb {
		if m.Cb[i] != f.stored(1, i%cw, i/cw) || m.Cr[i] != f.stored(2, i%cw, i/cw) {
			t.Fatalf("chroma sample %d is %d, %d, and the file has %d, %d", i, m.Cb[i], m.Cr[i], f.stored(1, i%cw, i/cw), f.stored(2, i%cw, i/cw))
		}
	}
}

// opjComponent returns one component of a codestream as opj_decompress -c
// returns it, at its own size, n resolutions down: asked for the image,
// opj_decompress converts three components it takes for YCC to RGB.
func opjComponent(t *testing.T, tool string, cs []byte, c, reduce int) (samples []int32, w, h int) {
	t.Helper()
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.j2k"), filepath.Join(dir, "out.pgx")
	if err := os.WriteFile(in, cs, 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := exec.Command(tool, "-i", in, "-o", out, "-c", fmt.Sprint(c), "-r", fmt.Sprint(reduce)).CombinedOutput()
	if err != nil {
		t.Fatalf("opj_decompress -c %d -r %d: %v\n%s", c, reduce, err, text[max(0, len(text)-600):])
	}
	samples, w, h, err = readPGX(filepath.Join(dir, "out_0.pgx"))
	if err != nil {
		t.Fatal(err)
	}
	return samples, w, h
}

// TestOpenJPEGReturnsThePlanesOfAnSYCCFile holds the image.YCbCr Decode
// returns, at every resolution of every fixture, to the components
// opj_decompress 2.5.4 returns one at a time: the luma plane is its first, and
// the chroma planes its second and third where the image has the file's
// ratio, or where it is 4:4:4 the sample of them over each pixel.
func TestOpenJPEGReturnsThePlanesOfAnSYCCFile(t *testing.T) {
	tool := openJPEG(t)
	for _, f := range syccFiles {
		for reduce := 0; reduce <= f.levels; reduce++ {
			t.Run(fmt.Sprintf("%s/reduce %d", f.name, reduce), func(t *testing.T) {
				f.requireOpenJPEGsPlanes(t, tool, f.bytes(t), reduce)
			})
		}
	}
}

// requireOpenJPEGsPlanes holds the image.YCbCr Decode returns for file, which
// has the planes of f, reduce resolutions down, to the components
// opj_decompress returns from its codestream one at a time.
func (f syccFile) requireOpenJPEGsPlanes(t *testing.T, tool string, file []byte, reduce int) {
	t.Helper()
	got, err := DecodeConfig(bytes.NewReader(file), &Config{ReduceResolution: reduce})
	if err != nil {
		t.Fatal(err)
	}
	m, ok := got.(*image.YCbCr)
	if !ok {
		t.Fatalf("Decode returns a %T", got)
	}
	corner := image.Pt(ceilShift(f.off.X, reduce), ceilShift(f.off.Y, reduce))
	if want := fileRatio(f.dx, f.dy, corner); m.SubsampleRatio != want {
		t.Fatalf("the image is at %v, want %v", m.SubsampleRatio, want)
	}
	cs := codestreamOf(t, file)
	luma, w, h := opjComponent(t, tool, cs, 0, reduce)
	if m.Rect != image.Rect(0, 0, w, h) {
		t.Fatalf("the image is %v, and OpenJPEG's first component %dx%d", m.Rect, w, h)
	}
	for i, v := range luma {
		if int32(m.Y[m.YOffset(i%w, i/w)]) != v {
			t.Fatalf("luma sample %d is %d, and OpenJPEG returns %d", i, m.Y[m.YOffset(i%w, i/w)], v)
		}
	}
	for c, plane := range [][]uint8{m.Cb, m.Cr} {
		theirs, cw, ch := opjComponent(t, tool, cs, c+1, reduce)
		if m.SubsampleRatio != image.YCbCrSubsampleRatio444 || f.dx*f.dy == 1 {
			if m.CStride != cw || len(plane) != cw*ch {
				t.Fatalf("chroma plane %d has %d samples in rows of %d, and OpenJPEG's component is %dx%d", c, len(plane), m.CStride, cw, ch)
			}
			for i, v := range theirs {
				if int32(plane[i]) != v {
					t.Fatalf("sample %d of chroma plane %d is %d, and OpenJPEG returns %d", i, c, plane[i], v)
				}
			}
			continue
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				cx, cy := sampleOver(f.off.X, x, f.dx, reduce), sampleOver(f.off.Y, y, f.dy, reduce)
				if got, want := plane[m.COffset(x, y)], theirs[cy*cw+cx]; int32(got) != want {
					t.Fatalf("pixel (%d,%d) has %d in chroma plane %d, and OpenJPEG's sample (%d,%d) is %d", x, y, got, c, cx, cy, want)
				}
			}
		}
	}
}

// syccAreas are decode areas with corners at odd and even places, of one
// sample, and reaching past the image.
var syccAreas = []image.Rectangle{
	image.Rect(0, 0, 5, 3), image.Rect(1, 1, 8, 6), image.Rect(2, 2, 9, 7), image.Rect(3, 1, 12, 8),
	image.Rect(4, 2, 5, 3), image.Rect(2, 0, 40, 40), image.Rect(4, 4, 11, 7), image.Rect(0, 1, 13, 2),
	image.Rect(1, 2, 9, 6), image.Rect(4, 3, 12, 8),
}

// TestAnAreaOrAReductionOfAnSYCCFileIsItsPlanes decodes every area at every
// resolution of every fixture. The image.YCbCr returned has, at each pixel,
// the three samples DecodeFloat puts there for the same request, which is the
// stored sample over the pixel; and it has the file's ratio exactly where the
// corner of what was asked for, on the grid of that resolution, is at a
// multiple of the chroma's factors.
func TestAnAreaOrAReductionOfAnSYCCFileIsItsPlanes(t *testing.T) {
	requireAreasArePlanes(t, syccFiles, func(f syccFile) []byte { return f.bytes(t) })
}

// requireAreasArePlanes holds every area at every resolution of each of
// files, as bytesOf gives it, to the planes DecodeFloat returns for the same
// request.
func requireAreasArePlanes(t *testing.T, files []syccFile, bytesOf func(syccFile) []byte) {
	t.Helper()
	ratios := map[image.YCbCrSubsampleRatio]bool{}
	for _, f := range files {
		file := bytesOf(f)
		for reduce := 0; reduce <= f.levels; reduce++ {
			for _, area := range append([]image.Rectangle{{}}, syccAreas...) {
				cfg := &Config{ReduceResolution: reduce}
				corner := f.off
				if !area.Empty() {
					a := area
					cfg.DecodeArea = &a
					corner = corner.Add(a.Min)
				}
				name := fmt.Sprintf("%s, reduce %d, area %v", f.name, reduce, area)
				planes, perr := DecodeFloatConfig(bytes.NewReader(file), cfg)
				got, err := DecodeConfig(bytes.NewReader(file), cfg)
				if perr != nil || err != nil { // an area between the samples of the resolution
					if perr == nil || err == nil || perr.Error() != strings.TrimPrefix(err.Error(), "decoding tiles: ") {
						t.Errorf("%s: Decode says %v and DecodeFloat %v", name, err, perr)
					}
					continue
				}
				m, ok := got.(*image.YCbCr)
				if !ok {
					t.Fatalf("%s: Decode returns a %T", name, got)
				}
				if m.Rect != image.Rect(0, 0, planes.Width, planes.Height) {
					t.Fatalf("%s: the image is %v, and the planes %dx%d", name, m.Rect, planes.Width, planes.Height)
				}
				corner = image.Pt(ceilShift(corner.X, reduce), ceilShift(corner.Y, reduce))
				if want := fileRatio(f.dx, f.dy, corner); m.SubsampleRatio != want {
					t.Errorf("%s: the image is at %v, want %v with its corner at %v", name, m.SubsampleRatio, want, corner)
				}
				ratios[m.SubsampleRatio] = true
				for i := 0; i < planes.Width*planes.Height; i++ {
					x, y := i%planes.Width, i/planes.Width
					want := color.YCbCr{Y: uint8(planes.Components[0][i]), Cb: uint8(planes.Components[1][i]), Cr: uint8(planes.Components[2][i])}
					if c := m.YCbCrAt(x, y); c != want {
						t.Fatalf("%s: pixel (%d,%d) is %v, and the planes have %v", name, x, y, c, want)
					}
				}
			}
		}
	}
	for _, f := range files {
		if !ratios[f.ratio] {
			t.Errorf("no decode returned an image at %v", f.ratio)
		}
	}
}

// syccConstruct is a file labeled sYCC, or one that differs from such a file
// in one thing, with the type every decode to an image.Image returns for it:
// the planes for three unsigned components of 8 bits, the luma at every
// sample and the two color differences on one grid, with or without a
// straight opacity, and for every other what was returned before.
//
// A file that names no colorspace is read as one labeled sYCC where it is
// three components shaped so and the chroma is subsampled (defect 190), and
// the constructs after "no label" each differ from that one in one thing.
type syccConstruct struct {
	name string
	file []byte
	want string // the type, or "" for a refusal
	// matched is what Config.MatchOpenJPEG makes of the colors, which is what
	// opj_decompress 2.5.4 does with the channels (openjpegSYCC).
	matched string
}

const (
	// asDecode: what Decode returns without the option, or of a file Decode
	// returns as planes the standard's conversion of them. opj_decompress
	// writes the components of these apart, or goes by the label as we do.
	asDecode = ""
	// asOpenJPEGsSYCC: the stored channels converted by OpenJPEG's sycc_to_rgb.
	asOpenJPEGsSYCC = "OpenJPEG's conversion"
	// asStored: the stored channels.
	asStored = "the stored samples"
)

func syccConstructs(t *testing.T) []syccConstruct {
	t.Helper()
	sub, four := readOracle(t, "sycc420.jp2"), readOracle(t, "sycc420-four.jp2")
	ht := readOracle(t, "sycc420-odd-ht.j2c")
	row := func(channel, typ, assoc uint16) [3]uint16 { return [3]uint16{channel, typ, assoc} }
	cdef := func(file []byte, rows ...[3]uint16) []byte {
		return editJP2(t, file, replacedBox("cdef", cdefBody(rows...)))
	}
	label := func(file []byte, enumCS uint32, method ...byte) []byte {
		colr := enumColr(enumCS)
		if len(method) > 0 {
			colr[0] = method[0]
		}
		return editJP2(t, file, replacedBox("colr", colr))
	}
	return []syccConstruct{
		{"4:2:0", sub, "*image.YCbCr", asOpenJPEGsSYCC},
		{"4:4:4", readOracle(t, "sycc.jp2"), "*image.YCbCr", asOpenJPEGsSYCC},
		{"a grid package image has no ratio for", readOracle(t, "sycc-2x4.jp2"), "*image.YCbCr", asDecode},
		{"an image offset between two chroma samples", readOracle(t, "sycc420-off11.jp2"), "*image.YCbCr", asOpenJPEGsSYCC},
		{"a JPH file", colorFile(t, "jph ", ht, enumColr(18)), "*image.YCbCr", asOpenJPEGsSYCC},
		{"a JPX file", colorFile(t, "jpx ", ht, enumColr(18)), "*image.YCbCr", asOpenJPEGsSYCC},
		{"Cb and Cr in the other order", cdef(sub, row(0, 0, 1), row(1, 0, 3), row(2, 0, 2)), "*image.YCbCr", asOpenJPEGsSYCC},
		{"a straight opacity", cdef(four, row(0, 0, 1), row(1, 0, 2), row(2, 0, 3), row(3, 1, 0)), "*image.NYCbCrA", asOpenJPEGsSYCC},
		{"a straight opacity stored first", cdef(readOracle(t, "sycc420-four.jp2"), row(3, 0, 1), row(1, 0, 2), row(2, 0, 3), row(0, 1, 0)), "*image.NYCbCrA", asOpenJPEGsSYCC},

		{"a premultiplied opacity", cdef(four, row(0, 0, 1), row(1, 0, 2), row(2, 0, 3), row(3, 2, 0)), "*image.RGBA", asOpenJPEGsSYCC},
		{"a fourth component nothing describes", four, "*image.RGBA", asOpenJPEGsSYCC},
		{"the luma subsampled", cdef(sub, row(0, 0, 2), row(1, 0, 1), row(2, 0, 3)), "*image.RGBA", asDecode},
		{"the luma subsampled with the chroma", readOracle(t, "sycc-luma-2x2.jp2"), "*image.RGBA", asStored},
		{"Cb and Cr on two grids", readOracle(t, "sycc-apart.jp2"), "*image.RGBA", asDecode},
		{"12 bits", readOracle(t, "sycc420-12.jp2"), "*image.RGBA64", asOpenJPEGsSYCC},
		{"signed", readOracle(t, "sycc-signed.jp2"), "", asDecode},
		{"a palette", label(readOracle(t, "pclr.jp2"), 18), "*image.RGBA", asOpenJPEGsSYCC},
		{"labeled sRGB", label(sub, 16), "*image.RGBA", asOpenJPEGsSYCC},
		{"labeled YCbCr(2)", label(sub, 3), "*image.RGBA", asOpenJPEGsSYCC},
		{"labeled e-sYCC", label(sub, 24), "*image.RGBA", asOpenJPEGsSYCC},

		{"no label", codestreamOf(t, sub), "*image.YCbCr", asOpenJPEGsSYCC},
		{"no label, an HT codestream", ht, "*image.YCbCr", asOpenJPEGsSYCC},
		{"no label, an image offset between two chroma samples", readOracle(t, "nolabel-420-tiles.j2k"), "*image.YCbCr", asOpenJPEGsSYCC},
		{"no label, a grid package image has no ratio for", codestreamOf(t, readOracle(t, "sycc-2x4.jp2")), "*image.YCbCr", asDecode},
		{"no color specification box", editJP2(t, sub, withoutBox("colr")), "*image.YCbCr", asOpenJPEGsSYCC},
		{"a color specification box of a method a JP2 file has not", label(sub, 18, 3), "*image.YCbCr", asOpenJPEGsSYCC},
		{"no color specification box, Cb and Cr in the other order", editJP2(t, cdef(sub, row(0, 0, 1), row(1, 0, 3), row(2, 0, 2)), withoutBox("colr")), "*image.YCbCr", asOpenJPEGsSYCC},

		{"no label, 4:4:4", codestreamOf(t, readOracle(t, "sycc.jp2")), "*image.RGBA", asDecode},
		{"no label, 12 bits", readOracle(t, "nolabel-420-12.j2k"), "*image.RGBA64", asOpenJPEGsSYCC},
		{"no label, a fourth component", codestreamOf(t, four), "*image.RGBA", asDecode},
		{"no label, the luma subsampled with the chroma", codestreamOf(t, readOracle(t, "sycc-luma-2x2.jp2")), "*image.RGBA", asDecode},
		{"no label, Cb and Cr on two grids", codestreamOf(t, readOracle(t, "sycc-apart.jp2")), "*image.RGBA", asDecode},
		{"no label, signed", codestreamOf(t, readOracle(t, "sycc-signed.jp2")), "", asDecode},
		{"no color specification box, a straight opacity", editJP2(t, cdef(four, row(0, 0, 1), row(1, 0, 2), row(2, 0, 3), row(3, 1, 0)), withoutBox("colr")), "*image.NRGBA", asDecode},
		{"labeled by a profile", editJP2(t, sub, replacedBox("colr", append([]byte{2, 0, 0}, "a profile, by METH 2; nothing here reads it"...))), "*image.RGBA", asOpenJPEGsSYCC},
		{"labeled with a number that names nothing", label(sub, 99), "*image.RGBA", asOpenJPEGsSYCC},
	}
}

// TestEveryReaderGivesAnSYCCFileOneVerdict runs each construct through every
// decode that returns an image.Image, and through image.DecodeConfig, which
// says the model of that image: Decode, DecodeConfig, DecodeConfigCost and
// image.Decode return one type or refuse together, and the model reported is
// that type's. With Config.MatchOpenJPEG no file comes back as planes: the
// channels are converted as OpenJPEG converts them, returned as stored, or
// the image Decode returns, as each construct says (syccConstruct.matched).
// DecodeMetadata says what the file names: sYCC, or
// nothing of a file returned as planes that names nothing. The decodes that
// return components return the stored ones as before, DecodeInt16 and
// DecodeHalf refuse an unsigned integer file as before, and the readers of
// the codestream alone do not see the label.
func TestEveryReaderGivesAnSYCCFileOneVerdict(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range syccConstructs(t) {
		t.Run(c.name, func(t *testing.T) {
			kind := func(m image.Image, err error) string {
				if err != nil {
					return ""
				}
				return fmt.Sprintf("%T", m)
			}
			first, ferr := Decode(bytes.NewReader(c.file))
			readers := map[string]func() (image.Image, error){
				"Decode":       func() (image.Image, error) { return first, ferr },
				"DecodeConfig": func() (image.Image, error) { return DecodeConfig(bytes.NewReader(c.file), &Config{}) },
				"DecodeConfigCost": func() (image.Image, error) {
					m, _, err := DecodeConfigCost(bytes.NewReader(c.file), nil)
					return m, err
				},
				"image.Decode": func() (image.Image, error) {
					m, _, err := image.Decode(bytes.NewReader(c.file))
					return m, err
				},
			}
			for name, read := range readers {
				m, err := read()
				if got := kind(m, err); got != c.want {
					t.Errorf("%s returns %q (%v), want %q", name, got, err, c.want)
				}
				if err == nil && !reflect.DeepEqual(m, first) {
					t.Errorf("%s returns other samples than Decode", name)
				}
			}
			cfg, _, err := image.DecodeConfig(bytes.NewReader(c.file))
			if (err != nil) != (c.want == "") {
				t.Fatalf("image.DecodeConfig: %v, and Decode returns %q", err, c.want)
			}
			meta, merr := DecodeMetadata(bytes.NewReader(c.file))
			if merr != nil {
				t.Fatalf("DecodeMetadata: %v", merr)
			}
			planes, perr := DecodeFloat(bytes.NewReader(c.file))
			if c.want == "" {
				if ferr == nil || err.Error() != strings.TrimPrefix(ferr.Error(), "decoding tiles: ") {
					t.Errorf("image.DecodeConfig says %v, and Decode %v", err, ferr)
				}
				return
			}
			if perr != nil {
				t.Fatalf("DecodeFloat: %v", perr)
			}
			if cfg.ColorModel != first.ColorModel() || cfg.Width != first.Bounds().Dx() || cfg.Height != first.Bounds().Dy() {
				t.Errorf("image.DecodeConfig says %dx%d of another model than the %T Decode returns", cfg.Width, cfg.Height, first)
			}
			seen[c.want] = true

			matched, err := DecodeConfig(bytes.NewReader(c.file), &Config{MatchOpenJPEG: true})
			if err != nil {
				t.Fatalf("with MatchOpenJPEG: %v", err)
			}
			_, isPlanes := first.(*image.YCbCr)
			_, withAlpha := first.(*image.NYCbCrA)
			if !isPlanes && !withAlpha {
				if c.matched == asDecode {
					if !reflect.DeepEqual(matched, first) && (meta.ColorSpace == ColorSpaceSYCC || meta.ColorSpace == ColorSpaceUnspecified) {
						t.Errorf("with MatchOpenJPEG the image is not the %T Decode returns", first)
					}
					return
				}
				// The channels as stored are what Decode returns of the same
				// file where it says they are red, green and blue.
				var called []byte
				if bytes.HasPrefix(c.file, []byte{0xFF, 0x4F}) {
					called = colorFile(t, "jp2 ", c.file, enumColr(16))
				} else {
					called = editJP2(t, c.file, replacedBox("colr", enumColr(16)))
				}
				stored, bits := decodeBytes(t, called), 8
				if _, deep := stored.(*image.RGBA64); deep {
					bits = meta.BitsPerComponent[0]
				}
				want := make([][]int32, 3)
				for i, v := range imageColors(t, stored, bits) {
					want[i%3] = append(want[i%3], int32(v))
				}
				if c.matched == asOpenJPEGsSYCC {
					convertSYCCAsOpenJPEG(want, bits)
				}
				requireColors(t, "with MatchOpenJPEG, "+c.matched, matched, bits, want)
				return
			}
			named := ColorSpaceSYCC
			if strings.HasPrefix(c.name, "no ") || strings.HasPrefix(c.name, "a color specification box of a method") {
				named = ColorSpaceUnspecified
			}
			if meta.ColorSpace != named {
				t.Errorf("DecodeMetadata says ColorSpace %d of a file returned as planes, want %d", meta.ColorSpace, named)
			}
			if _, err := DecodeInt16(bytes.NewReader(c.file)); err == nil {
				t.Error("DecodeInt16 returns the samples of an unsigned file")
			}
			if _, err := DecodeHalf(bytes.NewReader(c.file)); err == nil {
				t.Error("DecodeHalf returns the samples of an integer file")
			}

			// With the option, the RGB of the same planes, by OpenJPEG's
			// conversion where it converts them and by the standard's where
			// it writes the components apart, and an alpha as it is stored.
			channels := make([][]int32, len(planes.Components))
			order := []int{0, 1, 2, 3}[:len(channels)]
			switch c.name {
			case "Cb and Cr in the other order", "no color specification box, Cb and Cr in the other order":
				order = []int{0, 2, 1}
			case "a straight opacity stored first":
				order = []int{3, 1, 2, 0}
			}
			for i, from := range order {
				channels[i] = make([]int32, len(planes.Components[from]))
				for j, v := range planes.Components[from] {
					channels[i][j] = int32(v)
				}
			}
			if c.matched == asOpenJPEGsSYCC {
				copy(channels, opjPairs(t, c.file, channels[:3]))
				convertSYCCAsOpenJPEG(channels, 8)
			} else {
				convertSYCCToRGB(channels, 8)
			}
			want := "*image.RGBA"
			if withAlpha {
				want = "*image.NRGBA"
			}
			if got := fmt.Sprintf("%T", matched); got != want {
				t.Fatalf("with MatchOpenJPEG Decode returns a %s, want %s", got, want)
			}
			b := first.Bounds()
			for i := 0; i < b.Dx()*b.Dy(); i++ {
				x, y := i%b.Dx(), i/b.Dx()
				px := color.NRGBAModel.Convert(matched.At(x, y)).(color.NRGBA)
				wantPx := color.NRGBA{R: uint8(channels[0][i]), G: uint8(channels[1][i]), B: uint8(channels[2][i]), A: 255}
				if withAlpha {
					wantPx.A = uint8(channels[3][i])
				}
				if _, opaque := matched.(*image.RGBA); opaque || wantPx.A != 0 {
					if px != wantPx {
						t.Fatalf("with MatchOpenJPEG pixel (%d,%d) is %v, want %v", x, y, px, wantPx)
					}
				}
				// Without it, the planes: the same stored samples.
				var ycc color.YCbCr
				alpha := uint8(255)
				switch m := first.(type) {
				case *image.YCbCr:
					ycc = m.YCbCrAt(x, y)
				case *image.NYCbCrA:
					n := m.NYCbCrAAt(x, y)
					ycc, alpha = n.YCbCr, n.A
				}
				stored := color.YCbCr{Y: uint8(planes.Components[order[0]][i]), Cb: uint8(planes.Components[order[1]][i]), Cr: uint8(planes.Components[order[2]][i])}
				if ycc != stored {
					t.Fatalf("pixel (%d,%d) is %v, and the file stores %v", x, y, ycc, stored)
				}
				if withAlpha && alpha != uint8(planes.Components[order[3]][i]) {
					t.Fatalf("pixel (%d,%d) has the alpha %d, and the file stores %v", x, y, alpha, planes.Components[order[3]][i])
				}
			}

			// The codestream alone has no label, and its readers return what
			// they did: the components.
			cs := codestreamOf(t, c.file)
			packets, err := ExtractPackets(cs)
			if err != nil {
				t.Fatalf("ExtractPackets: %v", err)
			}
			if _, err := BuildPacketIndex(cs); err != nil {
				t.Fatalf("BuildPacketIndex: %v", err)
			}
			pd, err := NewProgressiveDecoderFromCodestream(cs)
			if c.name != "4:4:4" { // it takes no subsampled component, whatever the file calls it
				if err == nil || !strings.Contains(err.Error(), "subsampled components in the progressive decoder") {
					t.Errorf("NewProgressiveDecoderFromCodestream: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewProgressiveDecoderFromCodestream: %v", err)
			}
			for _, p := range packets {
				if err := pd.FeedPacket(p); err != nil {
					t.Fatalf("FeedPacket: %v", err)
				}
			}
			rebuilt, err := pd.Reconstruct()
			if err != nil {
				t.Fatalf("Reconstruct: %v", err)
			}
			if !reflect.DeepEqual(rebuilt.Components, planes.Components) {
				t.Error("the progressive decoder returns other components than DecodeFloat")
			}
		})
	}
	for _, want := range []string{"*image.YCbCr", "*image.NYCbCrA", "*image.RGBA", "*image.RGBA64"} {
		if !seen[want] {
			t.Errorf("no construct was returned as a %s", want)
		}
	}
}

// TestAnSYCCFilePastTheSampleLimitIsRefusedBeforeItsPlanes: the planes of the
// image.YCbCr are within the three component planes of the image's size that
// every decode is charged for before it allocates one. A header that says
// 32768x32768 over the 341 bytes of a fixture is refused by that charge, and
// so is one over the codestream alone, which is read as sYCC by its shape.
func TestAnSYCCFilePastTheSampleLimitIsRefusedBeforeItsPlanes(t *testing.T) {
	labeled := readOracle(t, "sycc420.jp2")
	for name, src := range map[string][]byte{"labeled sYCC": labeled, "no label": codestreamOf(t, labeled)} {
		file := append([]byte(nil), src...)
		siz := bytes.Index(file, []byte{0xFF, 0x4F, 0xFF, 0x51}) + 2
		for _, field := range []int{6, 10, 22, 26} { // Xsiz, Ysiz, XTsiz, YTsiz
			binary.BigEndian.PutUint32(file[siz+field:], 32768)
		}
		_, err := Decode(bytes.NewReader(file))
		if err == nil || !strings.Contains(err.Error(), "3 component planes of 32768x32768 are more than the 268435456 samples") {
			t.Errorf("%s: Decode: %v", name, err)
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(file))
		if err != nil || cfg.ColorModel != color.YCbCrModel || cfg.Width != 32768 || cfg.Height != 32768 {
			t.Errorf("%s: image.DecodeConfig: %dx%d, model YCbCr %v, error %v", name, cfg.Width, cfg.Height, cfg.ColorModel == color.YCbCrModel, err)
		}
	}
}
