package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"math"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// The arithmetic of Config.MatchOpenJPEG: the samples of a lossless file are
// the ones OpenJPEG 2.5.4's source gives, evaluated as it is written, none
// differing, where it converts with sycc_to_rgb or with color_esycc_to_rgb
// (defect 193). What a build of it may write otherwise is in
// openjpeg_band_test.go.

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
	// last bit in the sum than one that rounds each product, as the C
	// says; here the sum is close enough to a whole number for that bit to
	// decide which side of it the truncation falls: each of the twelve has
	// a sample of two values (opjBandOf). They were found in the pictures
	// three builds wrote of 65,536 pixels and more: clang with
	// -ffp-contract=off, clang for arm64 and gcc for arm64.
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
// part, or in any other. The pictures are those of a build that evaluates
// the source as it is written (testdata/README), which the conversions do on
// every platform.
//
// Without the option the standard's conversion stays: at 8 bits an sYCC file
// is its planes, whose colors are no more than one from OpenJPEG's here
// (and anywhere: TestTheStandardsSYCCAndOpenJPEGsPartWithTheDepth), and at
// 16 bits its red, green and blue by IEC 61966-2-1 to six places, more than
// one from OpenJPEG's in some sample; e-sYCC is converted as PIMA 7667 has
// it, which is another picture.
//
// Where the tools are on PATH, opj_compress writes each file again from the
// planes above, and opj_decompress its pictures. Whatever the build, each
// sample it writes is the picture's unless the exact value of the expression
// is within the rounding of the place it is cut, where it may be the other
// of two (requireABuildOfOpenJPEG): no build is named, and none is held to
// within a count of anything. With J2K_WRITE_ARITH_FIXTURES set the files
// and pictures are written here, by a build that evaluates the source as it
// is written only.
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
		// gives another green, and each of the six chosen for
		// color_esycc_to_rgb has a color that another order of its sum
		// gives another sample: each within the rounding of a cut.
		t.Run(fmt.Sprintf("%d bits, the pixels builds part in", f.bits), func(t *testing.T) {
			converted := f.planes()
			convertSYCCAsOpenJPEG(converted, f.bits)
			for i := 0; i < 6; i++ {
				fused := syccGreenFused(stored[0][i], stored[1][i], stored[2][i], f.bits, true)
				if d := fused - converted[1][i]; d != 1 && d != -1 {
					t.Errorf("pixel %d: the green is %d with each product rounded and %d with the first fused", i, converted[1][i], fused)
				}
				if band := opjBandOf(18, 1, stored[0][i], stored[1][i], stored[2][i], f.bits); band.hi-band.lo != 1 {
					t.Errorf("pixel %d: the green of sycc_to_rgb is %d to %d, want two values", i, band.lo, band.hi)
				}
			}
			for i := 6; i < len(f.fork); i++ {
				two, other := 0, 0
				for channel := 0; channel < 3; channel++ {
					if band := opjBandOf(24, channel, stored[0][i], stored[1][i], stored[2][i], f.bits); band.hi-band.lo == 1 {
						two++
					}
					samples, written := esyccSamples(channel, stored[0][i], stored[1][i], stored[2][i], f.bits)
					for _, v := range samples {
						if v != samples[written] {
							other++
							break
						}
					}
				}
				if two == 0 || other == 0 {
					t.Errorf("pixel %d: %d colors of color_esycc_to_rgb have two values, and another order of the sum gives another sample of %d", i, two, other)
				}
			}
		})

		t.Run(fmt.Sprintf("%d bits, opj_compress and opj_decompress", f.bits), func(t *testing.T) {
			tool := openJPEG(t)
			if again := f.compress(t); !bytes.Equal(again, readOracle(t, f.name())) {
				t.Fatalf("opj_compress writes %d bytes that are not %s", len(again), f.name())
			}
			for _, c := range arithConversions {
				_, _, _, want := rasterOf(t, readOracleBytes(t, c.picture(f)))
				text, files := opjOutput(t, tool, c.file(t, f))
				if files["out.ppm"] == nil || len(files) != 1 {
					t.Fatalf("%s: opj_decompress wrote %d files\n%s", c.name, len(files), text)
				}
				_, _, _, got := rasterOf(t, files["out.ppm"])
				requireABuildOfOpenJPEG(t, filepath.Base(c.picture(f)), opjBandsOfTriples(c.enumCS, f.planes(), f.bits), got, want)
			}
		})
	}
}

// fma32 is a*b + c rounded once to a float32, which is what a fused
// multiply-add of floats computes. math.FMA rounds to a float64, and that
// rounded again to a float32 is in rare cases another number.
func fma32(a, b, c float32) float32 {
	x := new(big.Float).SetPrec(256).SetFloat64(float64(a))
	x.Mul(x, new(big.Float).SetFloat64(float64(b)))
	x.Add(x, new(big.Float).SetFloat64(float64(c)))
	f, _ := x.Float32()
	return f
}

// esyccCoefficients are those of color_esycc_to_rgb (src/bin/common/color.c)
// in the order it uses them: two for red, three for green, three for blue.
// The C has each as a double cut to a float.
var esyccCoefficients = [8]float64{0.0000368, 1.40199, 1.0003, 0.344125, 0.7141128, 0.999823, 1.77204, 0.000008}

// esyccTerm is a term of one of the three sums of color_esycc_to_rgb: a
// float, or the product of a coefficient and a sample, which a compiler may
// fuse into the sum that takes it. how names it, and a sum made of it.
type esyccTerm struct {
	how     string
	k, v    float32
	product bool
}

// value is the term as a float of its own: a product rounded.
func (e esyccTerm) value() float32 {
	if e.product {
		return float32(e.k * e.v)
	}
	return e.v
}

// esyccTerms returns the terms of the sum of a channel, red, green or blue,
// in the order the C has them, the half it adds before it cuts last.
func esyccTerms(channel int, y, cb, cr int32, bits int) []esyccTerm {
	var c [8]float32
	for i, v := range esyccCoefficients {
		c[i] = float32(v)
	}
	flip := int32(1) << (bits - 1)
	fy, fb, fr := float32(y), float32(cb-flip), float32(cr-flip)
	half := esyccTerm{how: "0.5", v: 0.5}
	switch channel {
	case 0: // (float)y - a * (float)cb + b * (float)cr + (float)0.5
		return []esyccTerm{{how: "y", v: fy}, {"-a*cb", -c[0], fb, true}, {"b*cr", c[1], fr, true}, half}
	case 1: // a * (float)y - b * (float)cb - c * (float)cr + (float)0.5
		return []esyccTerm{{"a*y", c[2], fy, true}, {"-b*cb", -c[3], fb, true}, {"-c*cr", -c[4], fr, true}, half}
	}
	// a * (float)y + b * (float)cb - c * (float)cr + (float)0.5
	return []esyccTerm{{"a*y", c[5], fy, true}, {"b*cb", c[6], fb, true}, {"-c*cr", -c[7], fr, true}, half}
}

// esyccAdd names the sum of two terms, which is the same sum either way
// round.
func esyccAdd(a, b string) string {
	if b < a {
		a, b = b, a
	}
	return "(" + a + " + " + b + ")"
}

// esyccAsWritten names the sum of terms in the order the C has them, each
// operation rounded to a float by itself.
func esyccAsWritten(terms []esyccTerm) string {
	how := terms[0].how
	for _, e := range terms[1:] {
		how = esyccAdd(how, e.how)
	}
	return how
}

// esyccSums puts in out every float a compiler may make of the sum of terms
// in floats: added two at a time in any order, which -ffast-math allows and
// OpenJPEG's Release configuration turns on under gcc (CMakeLists.txt), with
// a product rounded before it is added or fused into the sum that takes it,
// which a compiler for arm64 does unless told not to. Each is under the name
// of how it was made. They are not what a build is held to, which is the
// band: they are evaluations the band has to hold
// (TestEveryOrderOfOpenJPEGsSumsIsWithinItsBand).
func esyccSums(terms []esyccTerm, out map[string]float32) {
	if len(terms) == 1 {
		out[terms[0].how] = terms[0].value()
		return
	}
	for i := range terms {
		for j := i + 1; j < len(terms); j++ {
			a, b := terms[i], terms[j]
			rest := append(append([]esyccTerm(nil), terms[:i]...), terms[i+1:j]...)
			rest = append(rest, terms[j+1:]...)
			sums := []esyccTerm{{how: esyccAdd(a.how, b.how), v: float32(a.value() + b.value())}}
			if a.product {
				sums = append(sums, esyccTerm{how: "fma(" + a.how + ", " + b.how + ")", v: fma32(a.k, a.v, b.value())})
			}
			if b.product {
				sums = append(sums, esyccTerm{how: "fma(" + b.how + ", " + a.how + ")", v: fma32(b.k, b.v, a.value())})
			}
			for _, sum := range sums {
				esyccSums(append(rest[:len(rest):len(rest)], sum), out)
			}
		}
	}
}

// esyccSamples returns the sample of a channel that each way of adding its
// terms gives (esyccSums): the sum cut toward zero and clipped.
func esyccSamples(channel int, y, cb, cr int32, bits int) (samples map[string]int32, written string) {
	terms := esyccTerms(channel, y, cb, cr, bits)
	sums := map[string]float32{}
	esyccSums(terms, sums)
	samples = make(map[string]int32, len(sums))
	for how, u := range sums {
		samples[how] = min(max(int32(u), 0), int32(1)<<bits-1)
	}
	return samples, esyccAsWritten(terms)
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
// OpenJPEG that evaluates the source as it is written writes them, and
// refuses a build that writes any sample otherwise.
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
		written := f.planes()
		c.conv(written, f.bits)
		if n, _, at := differing(got, interleaved(written)); n != 0 {
			t.Fatalf("%s writes %d samples of %s that are not the source evaluated as it is written, the first in pixel %d; the pictures are those of a build "+
				"with -ffp-contract=off and without -ffast-math", tool, n, c.name, at/3)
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
	out, _ := opjPairsOf(t, file, planes, image.Rect(0, 0, int(h.ImageWidth-h.ImageXOffset), int(h.ImageHeight-h.ImageYOffset)), 0)
	return out
}

// opjLoops is a port of the loops of sycc422_to_rgb (dy 1) and
// sycc420_to_rgb (dy 2) of OpenJPEG 2.5.4 (src/bin/common/color.c), which
// walk the luma, maxw by maxh, a sample at a time and each chroma component,
// comp12w by comp12h, a sample for two: a pointer for each, moved as the C
// moves it. offx and offy are whether the image's x0 and y0 are odd, where
// they convert the first column, or the first line, with 0 for Cb and Cr.
//
// It returns, for each pixel, the place among a chroma component's samples
// of the one the pixel is converted with, and -1 where that is 0; and
// whether the C reads a sample past the comp12w*comp12h the component has,
// which it does not ask.
func opjLoops(maxw, maxh, comp12w, comp12h, dy, offx, offy int) (pairs []int, past bool) {
	pairs = make([]int, maxw*maxh)
	c := 0 // cb and cr, which move together
	put := func(at int, none bool) {
		pairs[at] = -1
		if none {
			return
		}
		pairs[at] = c
		past = past || c >= comp12w*comp12h
	}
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
		return pairs, past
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
	return pairs, past
}

// opjSizes returns what opj_decompress 2.5.4 has of an image, or of a
// decode area, whose corners on the reference grid are r.Min and r.Max,
// reduce resolutions down, where the second and third components are
// subsampled by dx and dy: the size of its luma and of each chroma
// component, and where the first sample of a chroma component is in a plane
// of the luma's size that has the sample over each pixel
// (opj_j2k_update_image_dimensions, src/lib/openjp2/j2k.c; ISO/IEC 15444-1
// B.2 and B.5).
func opjSizes(r image.Rectangle, dx, dy, reduce int) (maxw, maxh, comp12w, comp12h int, first image.Point) {
	down := func(v, sub int) int { return codestream.CeilShift(ceilDivInt(v, sub), reduce) }
	maxw, maxh = down(r.Max.X, 1)-down(r.Min.X, 1), down(r.Max.Y, 1)-down(r.Min.Y, 1)
	comp12w, comp12h = down(r.Max.X, dx)-down(r.Min.X, dx), down(r.Max.Y, dy)-down(r.Min.Y, dy)
	first = image.Pt(down(r.Min.X, dx)*dx-down(r.Min.X, 1), down(r.Min.Y, dy)*dy-down(r.Min.Y, 1))
	return maxw, maxh, comp12w, comp12h, first
}

// opjPairsOf is opjPairs for a decode area, which is in the image's
// coordinates and within the image, reduce resolutions down; planes hold the
// three components as DecodeFloat returns them for that request. opj_decompress
// -d makes the area the image: its corner on the reference grid is the
// offset, and each chroma component has the samples at or past it. At any
// resolution it asks whether that corner, at full size, is odd.
//
// past says that it reads a chroma sample past those the component has, so
// that there is no picture of its to return.
func opjPairsOf(t *testing.T, file []byte, planes [][]int32, area image.Rectangle, reduce int) (out [][]int32, past bool) {
	t.Helper()
	h := parseHeader(t, codestreamOf(t, file))
	on := area.Add(image.Pt(int(h.ImageXOffset), int(h.ImageYOffset)))
	dx, dy := int(h.ComponentInfo[1].SubsamplingX), int(h.ComponentInfo[1].SubsamplingY)
	if dx == 1 && dy == 1 { // sycc444_to_rgb: each pixel has its own
		return planes, false
	}
	maxw, maxh, comp12w, comp12h, first := opjSizes(on, dx, dy, reduce)
	if dx != 2 || dy > 2 || len(planes[0]) != maxw*maxh {
		t.Fatalf("opjPairs: components at %dx%d in planes of %d samples for an image of %dx%d", dx, dy, len(planes[0]), maxw, maxh)
	}
	if comp12w == 0 || comp12h == 0 {
		// No sample of the color differences is in the area, or at that
		// resolution. opj_decompress fails, which
		// TestMatchOpenJPEGOfAnAreaIsOpenJPEGsPictureOfIt holds, and the
		// option converts each pixel with what the planes have for it.
		return planes, false
	}
	var cb, cr []int32
	for j := 0; j < comp12h; j++ {
		for i := 0; i < comp12w; i++ {
			at := (first.Y+j*dy)*maxw + first.X + i*dx
			cb, cr = append(cb, planes[1][at]), append(cr, planes[2][at])
		}
	}
	pairs, past := opjLoops(maxw, maxh, comp12w, comp12h, dy, on.Min.X&1, on.Min.Y&1)
	if past {
		return nil, true
	}
	out = [][]int32{planes[0], make([]int32, maxw*maxh), make([]int32, maxw*maxh)}
	for at, c := range pairs {
		if c >= 0 {
			out[1][at], out[2][at] = cb[c], cr[c]
		}
	}
	return out, false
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
// image's coordinates and within the image, reduce resolutions down: what
// opj_decompress -d -r makes of it, which pairs from the area's corner.
// planes are the components DecodeFloat returns for the request. past says
// opj_decompress has no picture of it (opjPairsOf).
func asOpenJPEGConvertsArea(t *testing.T, file []byte, bits int, planes [][]int32, area image.Rectangle, reduce int) (out [][]int32, past bool) {
	t.Helper()
	out, past = opjPairsOf(t, file, planes, area, reduce)
	if past {
		return nil, true
	}
	out[0] = append([]int32(nil), out[0]...)
	convertSYCCAsOpenJPEG(out, bits)
	return out, false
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

// TestTheStandardsSYCCAndOpenJPEGsPartWithTheDepth holds how far the
// conversion of sYCC a decode applies without Config.MatchOpenJPEG is from
// the one OpenJPEG applies, which the option applies, of the same Y, Cb and
// Cr: no more than one count up to 12 bits, 2 at 13 bits, 3 at 14, 5 at 15
// and 8 at 16, and that far in a pixel at each depth.
//
// The bound is worked out, not the largest of what was tried. The two
// differ in their coefficients, IEC 61966-2-1 having them to four places at
// 8 bits and to six above and OpenJPEG to three at every depth, and in
// their last step, the standard's sum being rounded and OpenJPEG's product
// cut toward zero. A color difference is no more than 2^(bits-1) from the
// middle, so the sums of a color are no further apart than that times the
// differences of its coefficients; rounding moves one by no more than a
// half, the cut moves the other by less than one, and clipping brings no
// two values further apart. The green has the largest differences,
// 0.000113 and 0.000104 above 8 bits: 7.11 at 16 bits, so its samples are
// less than 8.61 apart, which is 8.
//
// That it is reached is the pixel named at each depth, found by going
// through every Cb and Cr of each (a probe of record 193, not kept here).
// 100,000 other pixels at each depth are held to the bound with it.
//
// At 8 bits a decode returns the planes, as an *image.YCbCr, and their
// colors are package image/color's: over every Y, Cb and Cr those are no
// more than one count from OpenJPEG's.
func TestTheStandardsSYCCAndOpenJPEGsPartWithTheDepth(t *testing.T) {
	openjpeg := [3][3]float64{{1, 0, 1.402}, {1, -0.344, -0.714}, {1, 1.772, 0}}
	reached := map[int][3]int32{8: {0, 2, 0}, 9: {0, 7, 1}, 10: {0, 1, 1}, 11: {0, 0, 0}, 12: {0, 0, 0},
		13: {0, 5, 0}, 14: {0, 3, 3}, 15: {0, 3, 6}, 16: {0, 3, 0}}
	for bits, want := range map[int]int32{8: 1, 9: 1, 10: 1, 11: 1, 12: 1, 13: 2, 14: 3, 15: 5, 16: 8} {
		standard := syccInverseN
		if bits == 8 {
			standard = syccInverse8
		}
		bound := int32(0)
		for c := range standard {
			apart := math.Abs(standard[c][1]-openjpeg[c][1]) + math.Abs(standard[c][2]-openjpeg[c][2])
			bound = max(bound, int32(math.Ceil(apart*float64(int(1)<<(bits-1))+1.5))-1)
		}
		if bound != want {
			t.Errorf("at %d bits the coefficients put the two no more than %d apart, want %d", bits, bound, want)
		}

		top := int32(1)<<bits - 1
		planes := make([][]int32, 3)
		for c, v := range reached[bits] {
			planes[c] = append(planes[c], v)
		}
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
		theirs := [][]int32{append([]int32(nil), planes[0]...), append([]int32(nil), planes[1]...), append([]int32(nil), planes[2]...)}
		convertSYCCToRGB(planes, bits)
		convertSYCCAsOpenJPEG(theirs, bits)
		furthest, first := int32(0), int32(0)
		for c := range planes {
			for i, v := range planes[c] {
				furthest = max(furthest, v-theirs[c][i], theirs[c][i]-v)
			}
			first = max(first, planes[c][0]-theirs[c][0], theirs[c][0]-planes[c][0])
		}
		if furthest != want || first != want {
			t.Errorf("at %d bits the standard's conversion is up to %d from OpenJPEG's, and %d in the pixel %v; want %d in both",
				bits, furthest, first, reached[bits], want)
		}
	}

	furthest := int32(0)
	for y := 0; y < 256; y++ {
		theirs := [][]int32{make([]int32, 65536), make([]int32, 65536), make([]int32, 65536)}
		for i := range theirs[0] {
			theirs[0][i], theirs[1][i], theirs[2][i] = int32(y), int32(i>>8), int32(i&255)
		}
		convertSYCCAsOpenJPEG(theirs, 8)
		for i := range theirs[0] {
			r, g, b := color.YCbCrToRGB(uint8(y), uint8(i>>8), uint8(i&255))
			for c, v := range []int32{int32(r), int32(g), int32(b)} {
				furthest = max(furthest, v-theirs[c][i], theirs[c][i]-v)
			}
		}
	}
	if furthest != 1 {
		t.Errorf("the colors of an image.YCbCr are up to %d from OpenJPEG's conversion of its planes, want 1", furthest)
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
// those checked in, and its picture to the conversion of its own components:
// each sample the one the source as written gives, or the other of two where
// the exact value is within the rounding of the cut (requireABuildOfOpenJPEG).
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
		requireABuildOfOpenJPEG(t, "its picture, of its own components", opjBandsOfTriples(18, colorPlanes(stored), 8), got, interleaved(own))
	})
}

// TestABuildOfOpenJPEGMayCutTheGreenOf131PairsAt8BitsEitherWay goes through
// every pair of color differences of 8 bits, 65,536 of them, and works out
// where builds of sycc_to_rgb can part (opjCutsOf): 0.344*cb + 0.714*cr is
// within its rounding of a whole number other than 0 for 131 of them, and for
// no other can the cut fall but one way. A red or a blue is one product, and
// none of the 256 of either is that near a whole number.
//
// The evaluations a compiler makes of the sum are inside what was worked
// out: with each product rounded, as the source has it and
// convertSYCCAsOpenJPEG computes, and with the first product fused into the
// sum, or the second. The first fused is cut the other way for 14 of the
// 131, which is the number of greens an opj_decompress built by clang or by
// gcc for arm64 wrote one count from one built with -ffp-contract=off; the
// second for 23; and for 94 of the 131 neither is.
func TestABuildOfOpenJPEGMayCutTheGreenOf131PairsAt8BitsEitherWay(t *testing.T) {
	two, first, second, either, single := 0, 0, 0, 0, 0
	for c := int32(0); c < 256; c++ {
		red, _, _, _ := opjCutsOf(18, 0, 0, 0, c, 8)
		blue, _, _, _ := opjCutsOf(18, 2, 0, c, 0, 8)
		if red.lo != red.hi || blue.lo != blue.hi {
			single++
		}
	}
	for cb := int32(0); cb < 256; cb++ {
		for cr := int32(0); cr < 256; cr++ {
			cuts, _, _, _ := opjCutsOf(18, 1, 0, cb, cr, 8)
			// What a failing line says of a sample agrees with its band:
			// two values where the exact value is nearer a cut than the
			// rounding reaches, and only where it is as near.
			if two := cuts.lo != cuts.hi; two && cuts.from > cuts.reach || !two && cuts.from < cuts.reach {
				t.Fatalf("Cb %d, Cr %d: the cast gives %d to %d, and the exact value %.17g is %g from a cut, where the rounding reaches %g",
					cb, cr, cuts.lo, cuts.hi, cuts.exact, cuts.from, cuts.reach)
			}
			b, r := float64(float32(cb-128)), float64(float32(cr-128))
			written := int(float64(0.344*b) + float64(0.714*r))
			one, other := int(math.FMA(0.344, b, 0.714*r)), int(math.FMA(0.714, r, 0.344*b))
			if !cuts.has(written) || !cuts.has(one) || !cuts.has(other) {
				t.Fatalf("Cb %d, Cr %d: the sum is cut to %d as written, %d and %d with a product fused, and the bound has %d to %d", cb, cr, written, one, other, cuts.lo, cuts.hi)
			}
			if cuts.lo == cuts.hi {
				continue
			}
			two++
			if one != written {
				first++
			}
			if other != written {
				second++
			}
			if one != written || other != written {
				either++
			}
		}
	}
	if two != 131 || first != 14 || second != 23 || either != 37 || single != 0 {
		t.Errorf("%d pairs have a green of two values, of which the first product fused cuts %d the other way, the second %d and either %d; and %d reds or blues have two; want 131, 14, 23, 37 and 0",
			two, first, second, either, single)
	}
}

// TestEveryOrderOfOpenJPEGsSumsIsWithinItsBand holds the bound a build is
// held to (opjBandOf) from the other side: it is not narrower than the
// evaluations it was worked out for. For the 32 pixels of each arithFile and
// 96 of noise at each depth from 8 bits to 16, and at 24 and 30, every sample that a way of
// evaluating the expression gives is in the band: sycc_to_rgb as written and
// with either product of its green fused, and color_esycc_to_rgb with its
// terms added in every order, each product rounded or fused into the sum
// that takes it (esyccSums). And the band is not idle: some of those ways
// give another sample than the source as written.
func TestEveryOrderOfOpenJPEGsSumsIsWithinItsBand(t *testing.T) {
	apart := map[uint32]int{}
	for _, bits := range []int{8, 9, 10, 11, 12, 13, 14, 15, 16, 24, 30} {
		planes := make([][]int32, 3)
		for _, f := range arithFiles {
			if f.bits != bits {
				continue
			}
			planes = f.planes()
		}
		seed := uint32(bits)
		for i := 0; i < 3*96; i++ {
			seed = seed*1664525 + 1013904223
			planes[i%3] = append(planes[i%3], int32(seed>>(32-bits)))
		}
		written := [][]int32{append([]int32(nil), planes[0]...), append([]int32(nil), planes[1]...), append([]int32(nil), planes[2]...)}
		convertSYCCAsOpenJPEG(written, bits)
		for i := range planes[0] {
			y, cb, cr := planes[0][i], planes[1][i], planes[2][i]
			for channel := 0; channel < 3; channel++ {
				band := opjBandOf(18, channel, y, cb, cr, bits)
				ways := []int32{written[channel][i]}
				if channel == 1 {
					ways = append(ways, syccGreenFused(y, cb, cr, bits, true), syccGreenFused(y, cb, cr, bits, false))
				}
				for _, v := range ways {
					if !band.has(int(v)) {
						t.Fatalf("%d bits, Y %d Cb %d Cr %d: color %d of sycc_to_rgb is %d one way, and the band is %d to %d", bits, y, cb, cr, channel, v, band.lo, band.hi)
					}
					if v != ways[0] {
						apart[18]++
					}
				}

				band = opjBandOf(24, channel, y, cb, cr, bits)
				samples, as := esyccSamples(channel, y, cb, cr, bits)
				other := false
				for how, v := range samples {
					if !band.has(int(v)) {
						t.Fatalf("%d bits, Y %d Cb %d Cr %d: color %d of color_esycc_to_rgb is %d as %s, and the band is %d to %d", bits, y, cb, cr, channel, v, how, band.lo, band.hi)
					}
					other = other || v != samples[as]
				}
				if other {
					apart[24]++
				}
			}
		}
	}
	if apart[18] == 0 || apart[24] == 0 {
		t.Errorf("no way of evaluating gives another sample than the source as written (%v): the pixels show nothing", apart)
	}
	t.Logf("another sample than the source as written: %d ways of a green of sycc_to_rgb, and %d colors of color_esycc_to_rgb", apart[18], apart[24])
}

// TestMatchOpenJPEGPairsAsOpenJPEGsLoopsDo holds the pairing
// Config.MatchOpenJPEG converts with (openjpegPairing) to a port of
// OpenJPEG's own loops (opjLoops): for every image of 1 to 9 samples each
// way at every corner from (0,0) to (9,9) of the reference grid, at 4:2:0
// and at 4:2:2, at full size and one, two and three resolutions down, of
// which every component has a sample, each pixel has the color difference
// sample the loops give it, or 0 where they give it none.
//
// The loops read past the samples a component has only one or more
// resolutions down, of 4:2:0, where the corner is at an even row at full
// size and at an odd row of the resolution decoded and the rows are an odd
// number: they then come to a last row alone with the component's rows used
// up. Not for every such image: one pixel wide at an odd column has nothing
// to read in that row, and one whose rows they have fallen behind in may
// still be inside the component. Where they do read past, the option refuses
// the decode by name
// (TestMatchOpenJPEGRefusesAReductionOpenJPEGReadsPastItsChromaFor).
func TestMatchOpenJPEGPairsAsOpenJPEGsLoopsDo(t *testing.T) {
	const none = -5 // a pixel in front of the component's first sample
	images, pasts, within, zeros, behind := 0, 0, 0, 0, 0
	for _, dy := range []int{2, 1} {
		for reduce := 0; reduce <= 3; reduce++ {
			for n := 0; n < 10*10*9*9; n++ {
				x0, y0, w, h := n%10, n/10%10, n/100%9+1, n/900+1
				r := image.Rect(x0, y0, x0+w, y0+h)
				maxw, maxh, comp12w, comp12h, first := opjSizes(r, 2, dy, reduce)
				if maxw == 0 || maxh == 0 || comp12w == 0 || comp12h == 0 {
					continue // a component has no sample: there is no pairing
				}
				what := fmt.Sprintf("4:2:%d, %dx%d at (%d,%d), %d down", 4-2*dy, w, h, x0, y0, reduce)
				corner := image.Pt(codestream.CeilShift(x0, reduce), codestream.CeilShift(y0, reduce))
				g := newOpenJPEGPairing(r.Min, corner, maxw, maxh, dy)
				if g.cw != comp12w || g.ch != comp12h || image.Pt(g.px, g.py) != first {
					t.Fatalf("%s: components of %dx%d from (%d,%d), and OpenJPEG's are %dx%d from %v", what, g.cw, g.ch, g.px, g.py, comp12w, comp12h, first)
				}
				images++
				want, past := opjLoops(maxw, maxh, comp12w, comp12h, dy, x0&1, y0&1)
				if got := g.pastItsSamples(); got != past {
					t.Fatalf("%s: reads past its samples is %v, and of OpenJPEG's loops %v", what, got, past)
				}
				where := reduce > 0 && dy == 2 && y0&1 == 0 && corner.Y&1 == 1 && maxh&1 == 1
				if past && !where {
					t.Fatalf("%s: OpenJPEG's loops read past their samples", what)
				}
				if past {
					pasts++
					continue
				}
				if where {
					within++
				}
				// A plane with the sample over each pixel, as a decode has
				// it: sample (i, j) of the component is 1 + j*comp12w + i.
				plane := make([]int32, maxw*maxh)
				for at := range plane {
					i, j := (corner.X+at%maxw)/2-ceilDivInt(corner.X, 2), at/maxw
					if dy == 2 {
						j = (corner.Y+at/maxw)/2 - ceilDivInt(corner.Y, 2)
					}
					plane[at] = none
					if i >= 0 && j >= 0 {
						plane[at] = int32(1 + j*comp12w + i)
					}
				}
				over := append([]int32(nil), plane...)
				g.pair(plane)
				moved := false
				for at, c := range want {
					if plane[at] != int32(c+1) {
						t.Fatalf("%s: pixel %d is converted with sample %d, and by OpenJPEG's loops with %d (0 is none)", what, at, plane[at], c+1)
					}
					if c < 0 && over[at] != none {
						zeros++
					}
					moved = moved || c >= 0 && over[at] != none && over[at] != int32(c+1)
				}
				if moved {
					behind++
				}
			}
		}
	}
	// What is held is not held of nothing: there are images of each kind.
	if images < 30000 || pasts == 0 || within == 0 || zeros == 0 || behind == 0 {
		t.Errorf("%d images, %d the loops read past and %d of that corner and height they do not, %d pixels given none that have a sample over them, "+
			"%d images with a pixel given another sample than the one over it", images, pasts, within, zeros, behind)
	}
	t.Logf("%d images: OpenJPEG's loops read past their samples in %d, and not in %d others of such a corner and height; in those it has a picture of, "+
		"%d pixels that have a sample over them are converted with none, and %d images have a pixel converted with another sample than the one over it",
		images, pasts, within, zeros, behind)
}

// TestMatchOpenJPEGPairsInThePlaneItIsGiven: pairing the color differences
// as OpenJPEG's loops do (openjpegPairing.pair) holds no memory of its own,
// so a decode with Config.MatchOpenJPEG has none that the planes of a decode
// without it do not: of 4:2:0 and of 4:2:2, from a corner of each parity, at
// full size and two resolutions down, pair makes no allocation.
// TestMatchOpenJPEGPairsAsOpenJPEGsLoopsDo holds what it leaves in the plane.
func TestMatchOpenJPEGPairsInThePlaneItIsGiven(t *testing.T) {
	shapes := 0
	for _, dy := range []int{1, 2} {
		for corner := 0; corner < 4; corner++ {
			for _, reduce := range []int{0, 2} {
				r := image.Rect(8+corner&1, 8+corner>>1, 8+corner&1+125, 8+corner>>1+95)
				maxw, maxh, cw, ch, _ := opjSizes(r, 2, dy, reduce)
				at := image.Pt(codestream.CeilShift(r.Min.X, reduce), codestream.CeilShift(r.Min.Y, reduce))
				g := newOpenJPEGPairing(r.Min, at, maxw, maxh, dy)
				if g.cw != cw || g.ch != ch || cw*ch < 50 || g.pastItsSamples() {
					t.Fatalf("4:2:%d, %v, %d down: components of %dx%d, and OpenJPEG's are %dx%d", 4-2*dy, r, reduce, g.cw, g.ch, cw, ch)
				}
				plane := make([]int32, maxw*maxh)
				if n := testing.AllocsPerRun(20, func() { g.pair(plane) }); n != 0 {
					t.Errorf("4:2:%d, %v, %d down: pairing a plane of %d samples makes %v allocations, want none", 4-2*dy, r, reduce, len(plane), n)
				}
				shapes++
			}
		}
	}
	if shapes != 16 {
		t.Errorf("%d shapes paired, want 16", shapes)
	}
}
