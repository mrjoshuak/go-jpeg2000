package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"math/big"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// What a build of OpenJPEG 2.5.4 may write where it converts in floating
// point (defect 193).
//
// Config.MatchOpenJPEG computes sycc_to_rgb and color_esycc_to_rgb
// (src/bin/common/color.c) as their source is written: each product rounded
// to its type, the sums in the order written, each rounded. A compiler need
// not. It may fuse a product into the sum that takes it, and OpenJPEG's
// Release configuration lets gcc add the terms in another order
// (-ffast-math). So a picture of the opj_decompress that is installed is not
// held to the samples of another build's. Each sample is held to the one
// value, or the two, that an evaluation of the source can be cut to
// (opjBandOf), and that is worked out from the expression, not found in a
// run.
//
// Each of the six expressions cuts a sum of terms toward zero. With b for
// cb - 2^(bits-1) and r for cr - 2^(bits-1):
//
//	sycc_to_rgb, in doubles
//	  red    y + (int)(1.402*r)
//	  green  y - (int)(0.344*b + 0.714*r)
//	  blue   y + (int)(1.772*b)
//	color_esycc_to_rgb, in floats
//	  red    (int)(y - 0.0000368*b + 1.40199*r + 0.5)
//	  green  (int)(1.0003*y - 0.344125*b - 0.7141128*r + 0.5)
//	  blue   (int)(0.999823*y + 1.77204*b - 0.000008*r + 0.5)
//
// A term is a whole number that is a float, a half, or the product of such a
// number and a constant of the type, so its value is a fraction that
// math/big holds exactly, and so are the sum of the terms, X, and the sum of
// their sizes, T. y, b and r are each cast to a float by itself before
// anything is computed of it, which rounds one past 2^24: the terms are of
// what the cast gives, which is the same in every evaluation.
//
// The bound. An evaluation rounds a product, unless it fuses it, and rounds
// each sum it makes of two numbers, in whatever order it adds: at most n
// roundings, n being the products and the additions, one fewer than the
// terms. Take the power of two with 2^(e-1) <= T*(1+2^-20) < 2^e, and let h
// be half the spacing of the type's numbers below 2^e: 2^(e-p-1), with p of
// 53 bits for a double and 24 for a float. Suppose no rounding so far has
// moved its number by more than h. The next number to be rounded is the sum
// of some of the terms but for the roundings already in it, so it is no
// larger than T + n*h. n is at most 6 and p at least 24, so n*h is below
// 2^(e-22), and T is above 2^(e-2), so n*h is below T/2^20: the number is
// below 2^e, and rounding it moves it by no more than h. So by induction the
// value that is cut is within n*h of X, in any order and with any product
// fused, and as much where an operation is carried in a wider type than the
// expression's, which rounds it more finely.
//
// The cast gives the whole number toward zero of a value in [X - n*h,
// X + n*h]: one number, unless a whole number other than 0 is within n*h of
// X, and then, n*h being below a half, that number or the one before it. That
// is the band, taken through the sum with y and the clipping, which keep an
// order. color_esycc_to_rgb of more than 20 bits has an n*h above a half, and
// a band of as many numbers as are in reach.

// opjBand is the samples the builds of OpenJPEG may write of one sample of a
// conversion: lo and hi are one number, or two a count apart where the exact
// value is within the rounding of a cut, or further apart where the samples
// are so deep that the rounding is more than a count.
//
// The rest is what a test says of a sample that is outside its band
// (opjBands.said), so that a build which evaluates the expression in a way
// the bound does not cover shows what it did in the line the test fails
// with. The sample is plus + sign*cut, cut being the whole part of the value
// the expression cuts, and clipped says that this was outside the range of a
// sample and was brought to its end. exact is that value, as near as a float64
// has it; reach is n*h, how far the rounding of the operations can move it;
// and from is how far it is from the nearest whole number other than 0,
// which is where a cut falls, worked out before it is made a float64, so
// that it is right where exact shows a whole number.
type opjBand struct {
	lo, hi, plus, sign int
	clipped            bool
	exact, reach, from float64
}

func (b opjBand) has(v int) bool { return b.lo <= v && v <= b.hi }

// opjBandOf works out the band of one color of one pixel, red, green or
// blue, that OpenJPEG converts from y, cb and cr with sycc_to_rgb, or with
// color_esycc_to_rgb where enumCS is 24.
func opjBandOf(enumCS uint32, channel int, y, cb, cr int32, bits int) opjBand {
	band, plus, sign, _ := opjCutsOf(enumCS, channel, y, cb, cr, bits)
	sample := func(c int) int { return min(max(plus+sign*c, 0), 1<<bits-1) }
	band.clipped = sample(band.lo) != plus+sign*band.lo || sample(band.hi) != plus+sign*band.hi
	band.lo, band.hi = sample(band.lo), sample(band.hi)
	if band.hi < band.lo {
		band.lo, band.hi = band.hi, band.lo
	}
	return band
}

// opjCutsOf works out the whole numbers the cast of the expression may give,
// one or two, and what the sample is made of the one it gives: plus +
// sign*cut, clipped. reach is n*h, how far from the exact value the value
// that is cut may be, in counts.
func opjCutsOf(enumCS uint32, channel int, y, cb, cr int32, bits int) (cuts opjBand, plus, sign int, reach float64) {
	whole := func(v int32) *big.Rat { return new(big.Rat).SetInt64(int64(float32(v))) } // (float)v
	times := func(k float64, v int32) *big.Rat { return new(big.Rat).Mul(new(big.Rat).SetFloat64(k), whole(v)) }
	flip := int32(1) << (bits - 1)
	b, r := cb-flip, cr-flip

	var terms []*big.Rat
	precision, products := 53, 1
	plus, sign = int(y), 1
	switch {
	case enumCS == 24:
		// Each coefficient a double cut to a float, as the C has it.
		k := func(i int) float64 { return float64(float32(esyccCoefficients[i])) }
		precision, plus = 24, 0
		half := big.NewRat(1, 2)
		switch channel {
		case 0:
			terms, products = []*big.Rat{whole(y), times(-k(0), b), times(k(1), r), half}, 2
		case 1:
			terms, products = []*big.Rat{times(k(2), y), times(-k(3), b), times(-k(4), r), half}, 3
		default:
			terms, products = []*big.Rat{times(k(5), y), times(k(6), b), times(-k(7), r), half}, 3
		}
	case channel == 0:
		terms = []*big.Rat{times(1.402, r)}
	case channel == 1:
		terms, products, sign = []*big.Rat{times(0.344, b), times(0.714, r)}, 2, -1
	default:
		terms = []*big.Rat{times(1.772, b)}
	}

	x, size := new(big.Rat), new(big.Rat)
	for _, term := range terms {
		x.Add(x, term)
		size.Add(size, new(big.Rat).Abs(term))
	}
	if size.Sign() != 0 {
		// A float64 of T*(1+2^-20) is below 2^e as Frexp has e, and so is
		// the number: one at 2^e or above would round to no less.
		f, _ := size.Mul(size, big.NewRat(1<<20+1, 1<<20)).Float64()
		_, e := math.Frexp(f)
		n := products + len(terms) - 1
		reach = math.Ldexp(float64(n), e-precision-1) // n*h, a power of two times n: exact
	}
	by := new(big.Rat).SetFloat64(reach)
	cut := func(v *big.Rat) int { return int(new(big.Int).Quo(v.Num(), v.Denom()).Int64()) }
	cuts = opjBand{lo: cut(new(big.Rat).Sub(x, by)), hi: cut(new(big.Rat).Add(x, by)), plus: plus, sign: sign, reach: reach, from: 1}
	cuts.exact, _ = x.Float64()
	// The whole number at or below the exact value and the one above it,
	// 0 apart, where the whole part of a number does not change.
	below := new(big.Int).Div(x.Num(), x.Denom())
	for _, n := range []*big.Int{below, new(big.Int).Add(below, big.NewInt(1))} {
		if n.Sign() == 0 {
			continue
		}
		d, _ := new(big.Rat).Abs(new(big.Rat).Sub(x, new(big.Rat).SetInt(n))).Float64()
		cuts.from = min(cuts.from, d)
	}
	return cuts, plus, sign, reach
}

// opjBands are the bands of a picture, a pixel at a time, red, green, blue.
type opjBands []opjBand

// opjBandsOfTriples returns the bands of the picture OpenJPEG makes of
// pixels whose Y, Cb and Cr are those of the three planes at each place: the
// samples it converts each pixel with, paired as it pairs them (opjPairsOf).
func opjBandsOfTriples(enumCS uint32, triples [][]int32, bits int) opjBands {
	type key struct {
		channel   int
		y, cb, cr int32
	}
	seen := map[key]opjBand{}
	out := make(opjBands, 0, 3*len(triples[0]))
	for i, y := range triples[0] {
		for channel := 0; channel < 3; channel++ {
			k := key{channel, y, triples[1][i], triples[2][i]}
			band, ok := seen[k]
			if !ok {
				band = opjBandOf(enumCS, channel, k.y, k.cb, k.cr, bits)
				seen[k] = band
			}
			out = append(out, band)
		}
	}
	return out
}

// opjBandsOf returns the bands of the picture opj_decompress writes of a
// request of a file it converts with sycc_to_rgb, by its label or by the
// shape of its components: the whole image, or with an area that part of it
// (the area in the image's coordinates, as Config.DecodeArea has it), reduce
// resolutions down. The Y, Cb and Cr of each pixel are the planes DecodeFloat
// returns of the request, paired as OpenJPEG's loops pair them. It fails
// where those loops read past the color differences they have, of which
// there is no picture.
func opjBandsOf(t *testing.T, file []byte, bits int, area image.Rectangle, reduce int) opjBands {
	t.Helper()
	h := parseHeader(t, codestreamOf(t, file))
	cfg := &Config{ReduceResolution: reduce}
	part := image.Rect(0, 0, int(h.ImageWidth-h.ImageXOffset), int(h.ImageHeight-h.ImageYOffset))
	if !area.Empty() {
		part = part.Intersect(area)
		cfg.DecodeArea = &part
	}
	planes, err := DecodeFloatConfig(bytes.NewReader(file), cfg)
	if err != nil {
		t.Fatalf("DecodeFloat of %v, %d down: %v", part, reduce, err)
	}
	stored := make([][]int32, 3)
	for c := range stored {
		for _, v := range planes.Components[c] {
			stored[c] = append(stored[c], int32(v))
		}
	}
	triples, past := opjPairsOf(t, file, stored, part, reduce)
	if past {
		t.Fatalf("OpenJPEG reads past its color differences of %v, %d down", part, reduce)
	}
	return opjBandsOfTriples(18, triples, bits)
}

// two counts the samples with two values: those a build may cut either way.
func (b opjBands) two() int {
	n := 0
	for _, band := range b {
		if band.lo != band.hi {
			n++
		}
	}
	return n
}

// outside counts the samples of a picture that are in no band, which no
// evaluation of OpenJPEG's source gives, and says where the first is.
func (b opjBands) outside(rgb []int) (n, first int) {
	first = -1
	if len(rgb) != len(b) {
		return max(len(rgb), len(b)), 0
	}
	for i, v := range rgb {
		if b[i].has(v) {
			continue
		}
		if n++; first < 0 {
			first = i
		}
	}
	return n, first
}

// said is what a test fails with for a picture that has samples outside
// their bands: for the first four, the sample, what the source can give, and
// what that was worked out from, the exact value that is cut, how far the
// rounding of the expression's operations reaches from it, and how far it is
// from the nearest place a cut falls. A build that evaluates the expression
// some way the bound does not cover is a count off in samples whose exact
// value is near a cut and further than the reach from it, and one that
// computes something else is off anywhere: the line shows which.
func (b opjBands) said(rgb []int) string {
	var out []string
	for i, v := range rgb {
		if b[i].has(v) {
			continue
		}
		if len(out) == 4 {
			out = append(out, "and so on")
			break
		}
		of := fmt.Sprintf("%d plus", b[i].plus)
		if b[i].sign < 0 {
			of = fmt.Sprintf("%d less", b[i].plus)
		}
		if b[i].clipped {
			of = "clipped from " + of
		}
		out = append(out, fmt.Sprintf("sample %d of pixel %d is %d, and its source gives %d to %d, %s the whole part of %.17g: the rounding reaches %.3g from that value, and the nearest cut is %.3g from it",
			i%3, i/3, v, b[i].lo, b[i].hi, of, b[i].exact, b[i].reach, b[i].from))
	}
	return strings.Join(out, "; ")
}

// requireABuildOfOpenJPEG holds a picture the opj_decompress that is
// installed wrote to the bands of what it converted, and with it written,
// which is the same picture as the source computes it when written out: one
// kept in testdata/oracle, or the image Config.MatchOpenJPEG returned. Every
// sample of both is in its band, so the two are the same number wherever the
// band is one number, and where it is two the build may have cut the other
// way: it returns how many it did, and logs them.
func requireABuildOfOpenJPEG(t *testing.T, what string, bands opjBands, tool, written []int) int {
	t.Helper()
	if len(tool) != len(bands) || len(written) != len(bands) {
		t.Fatalf("%s: opj_decompress wrote %d samples and the other picture has %d, of %d converted", what, len(tool), len(written), len(bands))
	}
	inside := true
	if n, _ := bands.outside(written); n != 0 {
		inside = false
		t.Errorf("%s: %d of %d samples are not what OpenJPEG's source gives: %s", what, n, len(bands), bands.said(written))
	}
	if n, _ := bands.outside(tool); n != 0 {
		inside = false
		t.Errorf("%s: opj_decompress writes %d of %d samples that no evaluation of its source gives: %s", what, n, len(bands), bands.said(tool))
	}
	other, _, _ := differing(tool, written)
	if other != 0 && inside {
		t.Logf("%s: this opj_decompress cuts %d of %d samples the other way than its source as written, each within its rounding of the cut (%d of the %d are)",
			what, other, len(bands), bands.two(), len(bands))
	}
	return other
}

// requireTheBuildsPicture holds an image Config.MatchOpenJPEG returned to the
// picture the opj_decompress that is installed wrote of the same request,
// w by h of samples up to maxv: the same in every sample whose band is one
// number, and each in the band where it is two (requireABuildOfOpenJPEG).
func requireTheBuildsPicture(t *testing.T, what string, m image.Image, w, h, maxv int, rgb []int, bands opjBands) int {
	t.Helper()
	if m.Bounds() != image.Rect(0, 0, w, h) {
		t.Fatalf("%s: the image is %v, and OpenJPEG's is %dx%d", what, m.Bounds(), w, h)
	}
	return requireABuildOfOpenJPEG(t, what, bands, rgb, imageColors(t, m, depthOf(maxv)))
}

// depthOf is the bits of a sample whose largest value is maxv.
func depthOf(maxv int) int {
	bits := 0
	for 1<<bits-1 < maxv {
		bits++
	}
	return bits
}

// TestTheRoundingOfOpenJPEGsConversionsReachesThisFar holds the figures the
// inventory gives (jp2.colr.eycc.openjpeg) for how near a cut a value has
// to be for a build to cut it the other way: the largest n*h of each
// conversion at 8 bits and at 16. The sizes of the terms are all largest
// with Y at the top of the range and Cb and Cr at the bottom, so that pixel
// has the largest of every pixel.
//
// sycc_to_rgb, in doubles: 3 * 2^-46 of a count at 8 bits, which is 4.3e-14,
// and 3 * 2^-38 at 16, 1.1e-11. color_esycc_to_rgb, in floats: 6 * 2^-16 at 8
// bits, 0.00009, and 6 * 2^-8 at 16, 0.0234; and past the depths of a picture
// file 0.375 at 20 bits and 0.75 at 21, the first depth at which it is more
// than half a count and two builds may be more than one count apart
// (Config.MatchOpenJPEG says so), 6 counts at 24 bits and 384 at 30.
func TestTheRoundingOfOpenJPEGsConversionsReachesThisFar(t *testing.T) {
	for _, c := range []struct {
		enumCS uint32
		bits   int
		want   float64
	}{
		{18, 8, math.Ldexp(3, -46)}, {18, 16, math.Ldexp(3, -38)},
		{24, 8, math.Ldexp(6, -16)}, {24, 16, math.Ldexp(6, -8)},
		{24, 20, 0.375}, {24, 21, 0.75}, {24, 24, 6}, {24, 30, 384},
	} {
		top, largest, corner := int32(1)<<c.bits-1, 0.0, 0.0
		for i := 0; i < 8; i++ {
			for channel := 0; channel < 3; channel++ {
				_, _, _, reach := opjCutsOf(c.enumCS, channel, top*int32(i&1), top*int32(i>>1&1), top*int32(i>>2&1), c.bits)
				largest = max(largest, reach)
				if i == 1 {
					corner = max(corner, reach)
				}
			}
		}
		if largest != c.want || corner != c.want {
			t.Errorf("EnumCS %d at %d bits: the rounding reaches %g of a count, and %g with Y at the top and Cb and Cr at the bottom; want %g",
				c.enumCS, c.bits, largest, corner, c.want)
		}
	}
	if math.Ldexp(6, -16) > 0.0001 || math.Ldexp(6, -8) > 0.024 {
		t.Error("the inventory, jp2.colr.eycc.openjpeg, says up to 0.0001 of a count at 8 bits and 0.024 at 16")
	}
}

// keptPicture is a picture of opj_decompress's in testdata/oracle that an
// image of Config.MatchOpenJPEG is held to with no sample differing: the
// file, how OpenJPEG converts it, the request, and the picture, or with rows
// the first rows of it.
type keptPicture struct {
	picture string
	file    []byte
	enumCS  uint32 // 18: sycc_to_rgb, by label or by shape; 24: color_esycc_to_rgb
	bits    int
	area    image.Rectangle
	reduce  int
	rows    int
}

// keptPictures lists the pictures the tests of defect 193 hold the option
// to: the six of the arithmetic, the two of sycc.jp2, one of each codestream
// OpenJPEG converts by its shape, those of areas and of a resolution down,
// and the two of the codestream whose reduced decode is refused, of which
// the second is held in its first two rows. esycc-cdef.ppm, of defect 190,
// is not among them.
func keptPictures(t *testing.T) []keptPicture {
	t.Helper()
	var out []keptPicture
	for _, f := range arithFiles {
		for _, c := range arithConversions {
			out = append(out, keptPicture{picture: filepath.Base(c.picture(f)), file: c.file(t, f), enumCS: c.enumCS, bits: f.bits})
		}
	}
	sycc := readOracle(t, "sycc.jp2")
	out = append(out,
		keptPicture{picture: "sycc.ppm", file: sycc, enumCS: 18, bits: 8},
		keptPicture{picture: "esycc.ppm", file: editJP2(t, sycc, replacedBox("colr", enumColr(24))), enumCS: 24, bits: 8})
	depth := map[string]int{}
	for _, f := range convertedFiles() {
		depth[f.name] = f.bits
		if f.ppm != "" {
			out = append(out, keptPicture{picture: f.ppm, file: f.codestream(t), enumCS: 18, bits: f.bits})
		}
	}
	for _, p := range areaPictures {
		out = append(out, keptPicture{picture: p.picture, file: readOracle(t, p.file), enumCS: 18, bits: depth[p.file], area: p.area, reduce: p.reduce})
	}
	for _, p := range reducedPictures {
		out = append(out, keptPicture{picture: p.picture, file: readOracle(t, p.file), enumCS: 18, bits: depth[p.file], reduce: 1})
	}
	past := readOracle(t, "nolabel-420-past.j2k")
	out = append(out,
		keptPicture{picture: "nolabel-420-past.ppm", file: past, enumCS: 18, bits: 8},
		keptPicture{picture: "nolabel-420-past.r1.ppm", file: past, enumCS: 18, bits: 8, area: image.Rect(0, 0, 4, 4), reduce: 1, rows: 2})
	return out
}

// bands are those of the picture, and image the one Config.MatchOpenJPEG
// returns of the same request.
func (p keptPicture) bands(t *testing.T) opjBands {
	t.Helper()
	if p.enumCS == 24 {
		return opjBandsOfTriples(24, storedColors(t, p.file), p.bits)
	}
	return opjBandsOf(t, p.file, p.bits, p.area, p.reduce)
}

func (p keptPicture) config(option bool) *Config {
	cfg := &Config{MatchOpenJPEG: option, ReduceResolution: p.reduce}
	if !p.area.Empty() {
		area := p.area
		cfg.DecodeArea = &area
	}
	return cfg
}

// TestABuildOfOpenJPEGIsHeldToWhatItsSourceCanGive holds the checker the
// tool subtests hold the installed opj_decompress with (opjBands), with no
// tool, on the 30 pictures of OpenJPEG's in testdata/oracle that the tests of
// defect 193 hold Config.MatchOpenJPEG to.
//
// It passes each kept picture, and the image the option returns of the same
// request is that picture, no sample cut the other way. It has teeth. Of
// the pictures that differ from a kept one by one count in one sample, it
// passes exactly as many as there are samples within the rounding of a cut,
// each of which has one other value, and refuses every other. And it refuses
// the image the same decode returns without the option, which is the
// standard's conversion and this package's pairing, for 29 of the 30; the
// thirtieth, four pixels of nolabel-420-past.j2k a resolution down, is the
// same image with the option and without.
//
// The count is what "nearly every sample" is: 38 of the 4,596 samples kept
// are ones a build may cut either way. 37 are in the six pictures made to
// hold them (arithFile.fork, and one more in arith-12-sycc.ppm), and one is
// in sycc.ppm. The other 22 pictures have none, so no evaluation of the
// source writes another sample of them.
func TestABuildOfOpenJPEGIsHeldToWhatItsSourceCanGive(t *testing.T) {
	pictures, samples, refused := 0, 0, 0
	two := map[string]int{}
	for _, p := range keptPictures(t) {
		w, _, _, maxv, kept := readOracleRaster(t, filepath.Join("testdata", "oracle", p.picture))
		if maxv != 1<<p.bits-1 {
			t.Fatalf("%s is of samples up to %d, and the file of %d bits", p.picture, maxv, p.bits)
		}
		if p.rows != 0 {
			kept = kept[:3*w*p.rows]
		}
		bands := p.bands(t)
		if n, at := bands.outside(kept); n != 0 {
			t.Errorf("%s: %d of %d samples are not what OpenJPEG's source gives, the first sample %d of pixel %d", p.picture, n, len(bands), at%3, at/3)
			continue
		}
		matched, err := DecodeConfig(bytes.NewReader(p.file), p.config(true))
		if err != nil {
			t.Fatalf("%s, with MatchOpenJPEG: %v", p.picture, err)
		}
		if n, _, at := differing(imageColors(t, matched, p.bits), kept); n != 0 {
			t.Errorf("%s: with MatchOpenJPEG %d of %d samples are not the picture's, the first in pixel %d", p.picture, n, len(kept), at/3)
		}
		pictures++
		samples += len(bands)
		if n := bands.two(); n != 0 {
			two[p.picture] = n
		}

		// One count either way in one sample.
		passed := 0
		for i := range kept {
			for _, d := range []int{-1, 1} {
				kept[i] += d
				if n, _ := bands.outside(kept); n == 0 {
					passed++
				}
				kept[i] -= d
			}
		}
		if passed != bands.two() {
			t.Errorf("%s: the checker passes %d of the %d pictures one count from it in one sample, and %d samples are within the rounding of a cut",
				p.picture, passed, 2*len(kept), bands.two())
		}

		// The same request without the option.
		plain, err := DecodeConfig(bytes.NewReader(p.file), p.config(false))
		if err != nil || plain.Bounds() != matched.Bounds() {
			t.Fatalf("%s, without the option: %v", p.picture, err)
		}
		standard := imageColors(t, plain, p.bits)
		n, _ := bands.outside(standard)
		if d, _, _ := differing(standard, kept); (n != 0) != (d != 0) {
			t.Errorf("%s: the image without the option differs from the picture in %d samples, and the checker refuses %d of them", p.picture, d, n)
		}
		if n != 0 {
			refused++
		}
	}

	want := map[string]int{
		"arith-8-sycc.ppm": 6, "arith-12-sycc.ppm": 7, "arith-16-sycc.ppm": 6,
		"arith-8-esycc.ppm": 6, "arith-12-esycc.ppm": 6, "arith-16-esycc.ppm": 6,
		"sycc.ppm": 1,
	}
	if pictures != 30 || samples != 4596 || refused != 29 || !reflect.DeepEqual(two, want) {
		t.Errorf("%d pictures of %d samples, %d refused without the option, and the samples within the rounding of a cut are %v; want 30, 4596, 29 and %v",
			pictures, samples, refused, two, want)
	}
}
