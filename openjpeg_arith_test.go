package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// The arithmetic of Config.MatchOpenJPEG: the samples of a lossless file are
// the ones opj_decompress 2.5.4 writes, none differing, where it converts
// with sycc_to_rgb or with color_esycc_to_rgb (defect 193).

// arithFile is a lossless JP2 file of opj_compress, 8x4, of three components
// of one depth on one grid, which it labels sYCC. Its 32 pixels are, in
// order: the twelve of fork; the eight whose Y, Cb and Cr are each 0 or the
// largest value, Y by bit 0 of the pixel's number among them, Cb by bit 1
// and Cr by bit 2; and twelve whose sample c is ((i+1)*(2c+3)*40503) modulo
// 2^bits for pixel i.
type arithFile struct {
	bits int
	// fork are the stored Y, Cb and Cr of pixels that builds of OpenJPEG
	// 2.5.4 convert to other samples: the first six with sycc_to_rgb, whose
	// green is y - (int)(0.344*cb + 0.714*cr), and the last six with
	// color_esycc_to_rgb. A compiler that fuses a product into the sum it
	// is in, as clang and gcc do for arm64 unless told not to, has another
	// last bit in the sum than one that rounds each product, as the C says
	// and x86-64 computes; here the sum is close enough to a whole number
	// for that bit to decide which side of it the truncation falls. They
	// were found in the pictures three builds wrote of 65,536 pixels and
	// more: clang with -ffp-contract=off, clang for arm64 and gcc for
	// arm64.
	fork [12][3]int32
}

var arithFiles = []arithFile{
	{8, [12][3]int32{
		{121, 81, 40}, {220, 50, 216}, {107, 175, 216}, {78, 167, 84}, {175, 52, 124}, {97, 50, 216},
		{117, 184, 253}, {211, 228, 82}, {76, 174, 177}, {251, 67, 154}, {126, 95, 175}, {193, 162, 125},
	}},
	{12, [12][3]int32{
		{2351, 3586, 1800}, {3384, 1530, 2376}, {3445, 2276, 1560}, {686, 1035, 1896}, {2024, 1133, 1388}, {846, 3122, 644},
		{600, 1445, 3293}, {3632, 1601, 2134}, {1635, 3096, 1690}, {1790, 1034, 1338}, {3552, 2981, 206}, {1117, 2849, 3721},
	}},
	{16, [12][3]int32{
		{51454, 37262, 34544}, {57780, 17198, 38488}, {34701, 8396, 30380}, {27453, 11206, 34620}, {20084, 65166, 10960}, {45292, 26426, 31500},
		{50063, 50434, 984}, {50679, 16419, 45438}, {56767, 9336, 33973}, {23687, 32730, 52715}, {33352, 31042, 7732}, {30801, 14905, 19322},
	}},
}

const arithW, arithH = 8, 4

func (f arithFile) name() string { return fmt.Sprintf("arith-%d.jp2", f.bits) }

// planes are the Y, Cb and Cr the file stores.
func (f arithFile) planes() [][]int32 {
	out := make([][]int32, 3)
	top := int32(1)<<f.bits - 1
	for c := range out {
		out[c] = make([]int32, arithW*arithH)
		for i := range out[c] {
			switch {
			case i < len(f.fork):
				out[c][i] = f.fork[i][c]
			case i < len(f.fork)+8:
				out[c][i] = top * int32((i-len(f.fork))>>c&1)
			default:
				out[c][i] = int32((i + 1) * (2*c + 3) * 40503 % (1 << f.bits))
			}
		}
	}
	return out
}

// raw is the input opj_compress writes the file from: the three planes, a
// byte a sample at 8 bits and two above, the high one first.
func (f arithFile) raw() []byte {
	var out []byte
	for _, p := range f.planes() {
		for _, v := range p {
			if f.bits == 8 {
				out = append(out, byte(v))
				continue
			}
			out = binary.BigEndian.AppendUint16(out, uint16(v))
		}
	}
	return out
}

// args are what opj_compress is given after -i and -o.
func (f arithFile) args() []string {
	return []string{"-F", fmt.Sprintf("%d,%d,3,%d,u", arithW, arithH, f.bits), "-mct", "0", "-n", "1"}
}

// arithConversion is one of the two functions opj_decompress converts three
// components on one grid with, by the label of the file.
type arithConversion struct {
	name   string // of the picture: arith-BITS-NAME.ppm
	enumCS uint32
	conv   colorConversion
}

var arithConversions = []arithConversion{
	{"sycc", 18, convertSYCCAsOpenJPEG},
	{"esycc", 24, convertEYCCAsOpenJPEG},
}

// file is the fixture as this conversion's label has it: as it is for sYCC,
// and with the EnumCS of its color specification box changed for e-sYCC.
func (c arithConversion) file(t *testing.T, f arithFile) []byte {
	t.Helper()
	return editJP2(t, readOracle(t, f.name()), replacedBox("colr", enumColr(c.enumCS)))
}

func (c arithConversion) picture(f arithFile) string {
	return filepath.Join("testdata", "oracle", fmt.Sprintf("arith-%d-%s.ppm", f.bits, c.name))
}

// syccGreenFused is the green of sycc_to_rgb as a compiler computes it that
// fuses one product of 0.344*cb + 0.714*cr into the sum: the first, as clang
// and gcc for arm64 do, or the second.
func syccGreenFused(y, cb, cr int32, bits int, first bool) int32 {
	half := int32(1) << (bits - 1)
	b, r := float64(float32(cb-half)), float64(float32(cr-half))
	sum := math.FMA(0.714, r, 0.344*b)
	if first {
		sum = math.FMA(0.344, b, 0.714*r)
	}
	return min(max(y-int32(sum), 0), int32(1)<<bits-1)
}

// differing counts the samples of got that are not want's, and those more
// than one from it.
func differing(got, want []int) (n, over, first int) {
	first = -1
	for i, v := range got {
		d := v - want[i]
		if d == 0 {
			continue
		}
		if n++; first < 0 {
			first = i
		}
		if d < -1 || d > 1 {
			over++
		}
	}
	return n, over, first
}

// rasterOf reads a picture opj_decompress wrote.
func rasterOf(t *testing.T, ppm []byte) (w, h, maxv int, rgb []int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "out.ppm")
	if err := os.WriteFile(path, ppm, 0o644); err != nil {
		t.Fatal(err)
	}
	w, h, chans, maxv, rgb := readOracleRaster(t, path)
	if chans != 3 {
		t.Fatalf("a picture of %d channels", chans)
	}
	return w, h, maxv, rgb
}

// TestMatchOpenJPEGConvertsWithOpenJPEGsArithmetic holds Config.MatchOpenJPEG
// to the pictures opj_decompress 2.5.4 writes of three lossless files, at 8,
// 12 and 16 bits, labeled sYCC and labeled e-sYCC: no sample of 96 differs,
// in a pixel where the conversion clips, in one where builds of OpenJPEG
// part, or in any other. The pictures are those of a build that rounds each
// product (testdata/README), which the conversions compute on every
// platform.
//
// Without the option the standard's conversion stays: at 8 bits an sYCC file
// is its planes, whose colors are within one of OpenJPEG's, and at 16 bits
// its red, green and blue by IEC 61966-2-1 to six places, more than one from
// OpenJPEG's in some sample; e-sYCC is converted as PIMA 7667 has it, which
// is another picture.
//
// Where the tools are on PATH, opj_compress writes each file again from the
// planes above, and opj_decompress its pictures. A build that rounds each
// product writes the pictures checked in. One that fuses writes the green of
// sycc_to_rgb with that product fused, one count off in the six pixels
// chosen for it, and samples of color_esycc_to_rgb within one. With
// J2K_WRITE_ARITH_FIXTURES set the files and pictures are written here, by a
// build that rounds only.
func TestMatchOpenJPEGConvertsWithOpenJPEGsArithmetic(t *testing.T) {
	if os.Getenv("J2K_WRITE_ARITH_FIXTURES") != "" {
		for _, f := range arithFiles {
			f.write(t)
		}
	}
	for _, f := range arithFiles {
		stored, top := f.planes(), 1<<f.bits-1
		for _, c := range arithConversions {
			t.Run(fmt.Sprintf("%d bits, %s", f.bits, c.name), func(t *testing.T) {
				file := c.file(t, f)
				if got := storedColors(t, file); !reflect.DeepEqual(got, stored) {
					t.Fatalf("%s does not store the planes it was made from", f.name())
				}
				w, h, chans, maxv, want := readOracleRaster(t, c.picture(f))
				if w != arithW || h != arithH || chans != 3 || maxv != top {
					t.Fatalf("%s is %dx%d of %d channels up to %d", c.picture(f), w, h, chans, maxv)
				}

				converted := f.planes()
				c.conv(converted, f.bits)
				var flat []int
				for i := range converted[0] {
					flat = append(flat, int(converted[0][i]), int(converted[1][i]), int(converted[2][i]))
				}
				if n, _, at := differing(flat, want); n != 0 {
					t.Fatalf("the conversion of the planes differs from OpenJPEG's picture in %d of %d samples; pixel %d is %v and its %v",
						n, len(want), at/3, flat[at/3*3:at/3*3+3], want[at/3*3:at/3*3+3])
				}

				matched, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
				if err != nil {
					t.Fatalf("with MatchOpenJPEG: %v", err)
				}
				if n, _, at := differing(imageColors(t, matched, f.bits), want); n != 0 {
					t.Errorf("with MatchOpenJPEG %d of %d samples differ from OpenJPEG's picture, the first in pixel %d", n, len(want), at/3)
				}
				if costed, _, err := DecodeConfigCost(bytes.NewReader(file), &Config{MatchOpenJPEG: true}); err != nil || !reflect.DeepEqual(costed, matched) {
					t.Errorf("DecodeConfigCost with MatchOpenJPEG does not return the image DecodeConfig returns (%v)", err)
				}

				// Without the option, the standard's conversion.
				got := decodeBytes(t, file)
				n, over, _ := differing(imageColors(t, got, f.bits), want)
				switch {
				case c.enumCS == 24:
					if n == 0 {
						t.Error("Decode converts e-sYCC to OpenJPEG's picture, which is not PIMA 7667's")
					}
				case f.bits == 8:
					if _, planes := got.(*image.YCbCr); !planes || over != 0 {
						t.Errorf("Decode returns a %T with %d samples more than one from OpenJPEG's", got, over)
					}
				default:
					standard := f.planes()
					convertSYCCToRGB(standard, f.bits)
					requireColors(t, "Decode", got, f.bits, standard)
					if f.bits == 16 && over == 0 {
						t.Error("at 16 bits Decode has no sample more than one from OpenJPEG's, and the standard's coefficients are not OpenJPEG's")
					}
				}
			})
		}

		// The six pixels chosen for sycc_to_rgb are ones a fused product
		// gives another green.
		t.Run(fmt.Sprintf("%d bits, the pixels builds part in", f.bits), func(t *testing.T) {
			converted := f.planes()
			convertSYCCAsOpenJPEG(converted, f.bits)
			for i := 0; i < 6; i++ {
				fused := syccGreenFused(stored[0][i], stored[1][i], stored[2][i], f.bits, true)
				if d := fused - converted[1][i]; d != 1 && d != -1 {
					t.Errorf("pixel %d: the green is %d with each product rounded and %d with the first fused", i, converted[1][i], fused)
				}
			}
		})

		t.Run(fmt.Sprintf("%d bits, opj_compress and opj_decompress", f.bits), func(t *testing.T) {
			tool := openJPEG(t)
			if again := f.compress(t); !bytes.Equal(again, readOracle(t, f.name())) {
				t.Fatalf("opj_compress writes %d bytes that are not %s", len(again), f.name())
			}
			rounds := false
			for _, c := range arithConversions {
				_, _, _, want := rasterOf(t, readOracleBytes(t, c.picture(f)))
				text, files := opjOutput(t, tool, c.file(t, f))
				if files["out.ppm"] == nil || len(files) != 1 {
					t.Fatalf("%s: opj_decompress wrote %d files\n%s", c.name, len(files), text)
				}
				_, _, _, got := rasterOf(t, files["out.ppm"])
				n, over, _ := differing(got, want)
				if c.enumCS == 18 {
					rounds = n == 0
					requireAFusedGreen(t, f.planes(), f.bits, got, want)
					continue
				}
				switch {
				case rounds && n != 0:
					t.Errorf("%s: opj_decompress rounds each product of sycc_to_rgb, and %d of %d samples are not the picture's", c.name, n, len(want))
				case over != 0:
					t.Errorf("%s: %d of %d samples of opj_decompress are more than one from the picture's", c.name, over, len(want))
				case n != 0:
					t.Logf("%s: this opj_decompress fuses, and %d of %d samples are one from the picture's", c.name, n, len(want))
				}
			}
		})
	}
}

// requireAFusedGreen holds a picture opj_decompress wrote of three stored
// components it reads as sYCC to want, which is their conversion with each
// product rounded, or to that with the green of a build that fuses the first
// product, or the second.
func requireAFusedGreen(t *testing.T, stored [][]int32, bits int, got, want []int) {
	t.Helper()
	if n, _, _ := differing(got, want); n == 0 {
		return
	}
	for _, first := range []bool{true, false} {
		fused := append([]int(nil), want...)
		for i := range stored[0] {
			fused[3*i+1] = int(syccGreenFused(stored[0][i], stored[1][i], stored[2][i], bits, first))
		}
		if n, _, _ := differing(got, fused); n == 0 {
			d, _, _ := differing(fused, want)
			t.Logf("this opj_decompress fuses a product of sycc_to_rgb (the first: %v), and %d of %d samples are one from the picture's", first, d, len(want))
			return
		}
	}
	n, over, at := differing(got, want)
	t.Errorf("opj_decompress writes %d of %d samples that are not the picture's (%d by more than one, the first in pixel %d), with a product fused or with none", n, len(want), over, at/3)
}

// compress has opj_compress write the file from its planes.
func (f arithFile) compress(t *testing.T) []byte {
	t.Helper()
	return opjCompressRaw(t, f.raw(), f.args()...)
}

// opjCompressRaw has opj_compress write a JP2 file from raw samples, with
// the arguments given after -i and -o, and skips the test where it is not on
// PATH.
func opjCompressRaw(t *testing.T, raw []byte, args ...string) []byte {
	t.Helper()
	compress, err := exec.LookPath("opj_compress")
	if err != nil {
		t.Skip("opj_compress is not on PATH")
	}
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.raw"), filepath.Join(dir, "out.jp2")
	if err := os.WriteFile(in, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if text, err := exec.Command(compress, append([]string{"-i", in, "-o", out}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("opj_compress: %v\n%s", err, text[max(0, len(text)-600):])
	}
	return readOracleBytes(t, out)
}

// pamBody returns the samples of a picture opj_decompress wrote of four
// channels of 8 bits, which is a PAM whatever its name, and fails where it
// is not one of that size.
func pamBody(t *testing.T, d []byte, w, h int) []byte {
	t.Helper()
	end := bytes.Index(d, []byte("ENDHDR\n"))
	head := fmt.Sprintf("WIDTH %d\nHEIGHT %d\nDEPTH 4\nMAXVAL 255\n", w, h)
	if !bytes.HasPrefix(d, []byte("P7\n")) || end < 0 || !bytes.Contains(d[:end], []byte(head)) || len(d)-end-len("ENDHDR\n") != 4*w*h {
		t.Fatalf("not a picture of four channels, %dx%d: %q", w, h, d[:min(len(d), 90)])
	}
	return d[end+len("ENDHDR\n"):]
}

// write puts the file and its two pictures in testdata/oracle, as a build of
// OpenJPEG that rounds each product writes them, and refuses one that fuses.
func (f arithFile) write(t *testing.T) {
	t.Helper()
	tool := openJPEG(t)
	file := f.compress(t)
	if err := os.WriteFile(filepath.Join("testdata", "oracle", f.name()), file, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range arithConversions {
		text, files := opjOutput(t, tool, c.file(t, f))
		if files["out.ppm"] == nil || len(files) != 1 {
			t.Fatalf("%s: opj_decompress wrote %d files\n%s", c.name, len(files), text)
		}
		_, _, _, got := rasterOf(t, files["out.ppm"])
		stored := f.planes()
		for i := 0; c.enumCS == 18 && i < 6; i++ {
			if got[3*i+1] == int(syccGreenFused(stored[0][i], stored[1][i], stored[2][i], f.bits, true)) {
				t.Fatalf("%s is a build that fuses a product; the pictures are those of one built with -ffp-contract=off", tool)
			}
		}
		if err := os.WriteFile(c.picture(f), files["out.ppm"], 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// readOracleBytes reads a file by its path.
func readOracleBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// opjPairs returns the Cb and Cr OpenJPEG 2.5.4 converts each pixel of a
// whole image with at full size, for a codestream or a JP2 file whose second
// and third components are subsampled by two across and by one or two down.
// planes are the three as DecodeFloat returns them, each of the image's
// size, and are not written to; where nothing is subsampled they are what is
// returned.
func opjPairs(t *testing.T, file []byte, planes [][]int32) [][]int32 {
	t.Helper()
	h := parseHeader(t, codestreamOf(t, file))
	return opjPairsOf(t, file, planes, image.Rect(0, 0, int(h.ImageWidth-h.ImageXOffset), int(h.ImageHeight-h.ImageYOffset)))
}

// opjPairsOf is opjPairs for a decode area, which is in the image's
// coordinates and within the image, and of which planes hold the three
// components as DecodeFloat returns them for that area. opj_decompress -d
// makes the area the image: its corner on the reference grid is the offset,
// and each chroma component has the samples at or past it.
//
// It is a port of the loops of sycc422_to_rgb and sycc420_to_rgb
// (src/bin/common/color.c), which walk the luma a sample at a time and each
// chroma component, at its own size, a sample for two: a pointer for each,
// moved as the C moves it. Where the offset of the image is odd they convert
// the first column, or the first line, with 0 for Cb and Cr.
func opjPairsOf(t *testing.T, file []byte, planes [][]int32, area image.Rectangle) [][]int32 {
	t.Helper()
	h := parseHeader(t, codestreamOf(t, file))
	x0, y0 := int(h.ImageXOffset)+area.Min.X, int(h.ImageYOffset)+area.Min.Y
	maxw, maxh := area.Dx(), area.Dy()
	dx, dy := int(h.ComponentInfo[1].SubsamplingX), int(h.ComponentInfo[1].SubsamplingY)
	if dx == 1 && dy == 1 { // sycc444_to_rgb: each pixel has its own
		return planes
	}
	if dx != 2 || dy > 2 || len(planes[0]) != maxw*maxh {
		t.Fatalf("opjPairs: components at %dx%d in planes of %d samples for an image of %dx%d", dx, dy, len(planes[0]), maxw, maxh)
	}
	// The components at their own size: sample (i, j) of one is at (i*dx,
	// j*dy) of the reference grid (ISO/IEC 15444-1 B.2).
	cx0, cy0 := ceilDiv(x0, dx), ceilDiv(y0, dy)
	comp12w, comp12h := ceilDiv(x0+maxw, dx)-cx0, ceilDiv(y0+maxh, dy)-cy0
	if comp12w == 0 || comp12h == 0 {
		// No sample of the color differences is in the area.
		// opj_decompress fails, which
		// TestMatchOpenJPEGOfAnAreaIsOpenJPEGsPictureOfIt holds, and the
		// option converts each pixel with the sample over it.
		return planes
	}
	var cb, cr []int32
	for j := 0; j < comp12h; j++ {
		for i := 0; i < comp12w; i++ {
			at := ((cy0+j)*dy-y0)*maxw + (cx0+i)*dx - x0
			cb, cr = append(cb, planes[1][at]), append(cr, planes[2][at])
		}
	}

	out := [][]int32{planes[0], make([]int32, maxw*maxh), make([]int32, maxw*maxh)}
	c := 0 // cb and cr, which move together
	put := func(at int, none bool) {
		if !none {
			out[1][at], out[2][at] = cb[c], cr[c]
		}
	}
	offx, offy := x0&1, y0&1
	loopmaxw, loopmaxh := maxw-offx, maxh-offy

	if dy == 1 { // sycc422_to_rgb
		y := 0
		for i := 0; i < maxh; i++ {
			if offx > 0 {
				put(y, true)
				y++
			}
			j := 0
			for ; j < loopmaxw&^1; j += 2 {
				put(y, false)
				put(y+1, false)
				y += 2
				c++
			}
			if j < loopmaxw {
				put(y, j/2 == comp12w)
				y++
				if j/2 < comp12w {
					c++
				}
			}
		}
		return out
	}

	// sycc420_to_rgb
	y := 0
	if offy > 0 {
		for j := 0; j < maxw; j++ {
			put(y, true)
			y++
		}
	}
	i := 0
	for ; i < loopmaxh&^1; i += 2 {
		ny := y + maxw
		if offx > 0 {
			put(y, true)
			y++
			put(ny, false)
			ny++
		}
		j := 0
		for ; j < loopmaxw&^1; j += 2 {
			put(y, false)
			put(y+1, false)
			y += 2
			put(ny, false)
			put(ny+1, false)
			ny += 2
			c++
		}
		if j < loopmaxw {
			put(y, j/2 == comp12w)
			y++
			put(ny, j/2 == comp12w)
			if j/2 < comp12w {
				c++
			}
		}
		y += maxw
	}
	if i < loopmaxh {
		if offx > 0 {
			put(y, true)
			y++
		}
		j := 0
		for ; j < loopmaxw&^1; j += 2 {
			put(y, false)
			put(y+1, false)
			y += 2
			c++
		}
		if j < loopmaxw {
			put(y, j/2 == comp12w)
		}
	}
	return out
}

// asOpenJPEGConverts returns the red, green and blue OpenJPEG 2.5.4 makes of
// the three stored components of a file it reads as 4:2:2 or 4:2:0, at full
// size: its pairing and its arithmetic.
func asOpenJPEGConverts(t *testing.T, file []byte, bits int) [][]int32 {
	t.Helper()
	out := opjPairs(t, file, storedColors(t, file))
	out[0] = append([]int32(nil), out[0]...)
	convertSYCCAsOpenJPEG(out, bits)
	return out
}

// asOpenJPEGConvertsArea is asOpenJPEGConverts for a decode area in the
// image's coordinates and within the image, w wide: what opj_decompress -d
// makes of it, which pairs from the area's corner.
func asOpenJPEGConvertsArea(t *testing.T, file []byte, bits, w int, area image.Rectangle) [][]int32 {
	t.Helper()
	out := opjPairsOf(t, file, cropped(storedColors(t, file), w, area), area)
	out[0] = append([]int32(nil), out[0]...)
	convertSYCCAsOpenJPEG(out, bits)
	return out
}

// cropped returns the part of planes of width w that an area holds.
func cropped(planes [][]int32, w int, area image.Rectangle) [][]int32 {
	out := make([][]int32, len(planes))
	for c, p := range planes {
		for y := area.Min.Y; y < area.Max.Y; y++ {
			out[c] = append(out[c], p[y*w+area.Min.X:y*w+area.Max.X]...)
		}
	}
	return out
}

// TestTheStandardsSYCCAndOpenJPEGsPartWithTheDepth measures how far the
// conversion of sYCC a decode applies without Config.MatchOpenJPEG is from
// the one OpenJPEG applies, which the option applies: both over the same Y,
// Cb and Cr, the color differences at their ends, at the middle and at
// 100,000 places between, at every depth from 8 bits to 16. Up to 12 bits no
// sample is more than one count from OpenJPEG's, which is its truncation
// against the standard's rounding. Above that the coefficients tell: IEC
// 61966-2-1 has them to six places over 8 bits and OpenJPEG to three at
// every depth, so a sample is 2 counts from OpenJPEG's at 13 bits, 3 at 14,
// 4 at 15 and 8 at 16.
func TestTheStandardsSYCCAndOpenJPEGsPartWithTheDepth(t *testing.T) {
	for bits, want := range map[int]int32{8: 1, 9: 1, 10: 1, 11: 1, 12: 1, 13: 2, 14: 3, 15: 4, 16: 8} {
		top := int32(1)<<bits - 1
		planes := make([][]int32, 3)
		for _, cb := range []int32{0, top / 2, top} {
			for _, cr := range []int32{0, top / 2, top} {
				planes[0], planes[1], planes[2] = append(planes[0], top/2), append(planes[1], cb), append(planes[2], cr)
			}
		}
		seed := uint32(193)
		for i := 0; i < 300000; i++ {
			seed = seed*1664525 + 1013904223
			planes[i%3] = append(planes[i%3], int32(seed>>(32-bits)))
		}
		standard := [][]int32{append([]int32(nil), planes[0]...), append([]int32(nil), planes[1]...), append([]int32(nil), planes[2]...)}
		convertSYCCToRGB(standard, bits)
		convertSYCCAsOpenJPEG(planes, bits)
		furthest := int32(0)
		for c := range planes {
			for i, v := range planes[c] {
				furthest = max(furthest, v-standard[c][i], standard[c][i]-v)
			}
		}
		if furthest != want {
			t.Errorf("at %d bits the standard's conversion is up to %d from OpenJPEG's, want %d", bits, furthest, want)
		}
	}
}

// colorPlanes splits interleaved red, green and blue into three planes.
func colorPlanes(rgb []int) [][]int32 {
	out := make([][]int32, 3)
	for i, v := range rgb {
		out[i%3] = append(out[i%3], int32(v))
	}
	return out
}

// interleaved is the reverse.
func interleaved(planes [][]int32) []int {
	var out []int
	for i := range planes[0] {
		out = append(out, int(planes[0][i]), int(planes[1][i]), int(planes[2][i]))
	}
	return out
}

// TestMatchOpenJPEGOfALossyFileConvertsItsOwnComponents: of a file coded
// with the 9-7 wavelet, what Config.MatchOpenJPEG has of OpenJPEG's is the
// conversion, of the components this decoder returns. sycc-97.jp2 is
// opj_compress's, 8x8 of noise, labeled sYCC, and of its 192 samples this
// decoder returns one a count from the one opj_decompress returns, before
// any color is converted (sycc-97-stored.ppm is its picture of the same file
// called sRGB): the two round the wavelet's results apart. OpenJPEG's
// picture of the file, sycc-97.ppm, is the conversion of its own components
// as the option converts, no sample differing; the option's image is the
// same conversion of this decoder's; and so one sample of it is two counts
// from OpenJPEG's, a count of Cb being 1.772 of blue.
//
// Where opj_decompress is on PATH its components are held to within one of
// those checked in, and its picture to the conversion of its components.
func TestMatchOpenJPEGOfALossyFileConvertsItsOwnComponents(t *testing.T) {
	file := readOracle(t, "sycc-97.jp2")
	called := editJP2(t, file, replacedBox("colr", enumColr(16)))
	_, _, _, _, theirs := readOracleRaster(t, filepath.Join("testdata", "oracle", "sycc-97-stored.ppm"))
	_, _, _, _, picture := readOracleRaster(t, filepath.Join("testdata", "oracle", "sycc-97.ppm"))

	ours := imageColors(t, decodeBytes(t, called), 8)
	if n, over, _ := differing(ours, theirs); n != 1 || over != 0 {
		t.Errorf("%d of %d components are not OpenJPEG's, %d by more than one; want one, by one", n, len(theirs), over)
	}

	converted := colorPlanes(theirs)
	convertSYCCAsOpenJPEG(converted, 8)
	if n, _, at := differing(interleaved(converted), picture); n != 0 {
		t.Errorf("the conversion of OpenJPEG's components differs from its picture in %d of %d samples, the first in pixel %d", n, len(picture), at/3)
	}

	matched, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
	if err != nil {
		t.Fatalf("with MatchOpenJPEG: %v", err)
	}
	want := colorPlanes(ours)
	convertSYCCAsOpenJPEG(want, 8)
	requireColors(t, "with MatchOpenJPEG", matched, 8, want)
	if n, over, _ := differing(imageColors(t, matched, 8), picture); n != 1 || over != 1 {
		t.Errorf("with MatchOpenJPEG %d of %d samples are not OpenJPEG's, %d by more than one; want one, by two", n, len(picture), over)
	}

	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		text, files := opjOutput(t, tool, called)
		if files["out.ppm"] == nil || len(files) != 1 {
			t.Fatalf("opj_decompress wrote %d files of the file called sRGB\n%s", len(files), text)
		}
		_, _, _, stored := rasterOf(t, files["out.ppm"])
		if n, over, _ := differing(stored, theirs); over != 0 {
			t.Errorf("%d of %d components of this opj_decompress are more than one from those checked in", over, len(theirs))
		} else if n != 0 {
			t.Logf("%d of %d components of this opj_decompress are one from those checked in", n, len(theirs))
		}
		text, files = opjOutput(t, tool, file)
		if files["out.ppm"] == nil || len(files) != 1 {
			t.Fatalf("opj_decompress wrote %d files\n%s", len(files), text)
		}
		_, _, _, got := rasterOf(t, files["out.ppm"])
		own := colorPlanes(stored)
		convertSYCCAsOpenJPEG(own, 8)
		requireAFusedGreen(t, colorPlanes(stored), 8, got, interleaved(own))
	})
}

// TestAFusedProductPartsFromTheSourceIn14PairsAt8Bits counts the pairs of
// color differences of 8 bits for which 0.344*cb + 0.714*cr is cut to
// another whole number with its first product fused into the sum than with
// each product rounded, as the source of sycc_to_rgb has it and
// convertSYCCAsOpenJPEG computes: 14 of the 65,536, which is the number of
// greens an opj_decompress built by clang or by gcc for arm64 wrote one count
// from one built with -ffp-contract=off.
func TestAFusedProductPartsFromTheSourceIn14PairsAt8Bits(t *testing.T) {
	n := 0
	for cb := -128; cb < 128; cb++ {
		for cr := -128; cr < 128; cr++ {
			b, r := float64(float32(cb)), float64(float32(cr))
			if int32(float64(0.344*b)+float64(0.714*r)) != int32(math.FMA(0.344, b, 0.714*r)) {
				n++
			}
		}
	}
	if n != 14 {
		t.Errorf("%d pairs, want 14", n)
	}
}
