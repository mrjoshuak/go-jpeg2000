package jpeg2000

// Config.MatchOpenJPEG of samples deeper than a picture file of
// opj_decompress has, 17 bits to 31 (record 193): its two conversions are
// OpenJPEG's source as written to 30 bits, the same on every processor, and
// at 31 bits, where the int OpenJPEG computes in cannot hold its sums, the
// option refuses by name.

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"math"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// opjAsWritten returns the red, green and blue that sycc_to_rgb (EnumCS 18)
// or color_esycc_to_rgb (24) of OpenJPEG 2.5.4 gives a pixel as its C is
// written (src/bin/common/color.c): each conversion to a float, each product
// and each sum rounded by itself to the nearest its type has, a float of 24
// bits or a double of 53, and the result cut toward zero. The arithmetic is
// math/big's, of whole numbers, which no processor's floating point has a
// part in. They are returned before they are clipped: what the C would hold
// in its int if the int were wide enough.
func opjAsWritten(enumCS uint32, y, cb, cr int32, bits int) [3]int64 {
	as := func(prec uint, v float64) *big.Float { return new(big.Float).SetPrec(prec).SetFloat64(v) }
	whole := func(v int32) *big.Float { return new(big.Float).SetPrec(24).SetInt64(int64(v)) } // (float)v
	cut := func(v *big.Float) int64 {
		n, _ := v.Int64()
		return n
	}
	flip := int32(1) << (bits - 1)
	b, r := whole(cb-flip), whole(cr-flip)
	if enumCS == 18 {
		// The coefficients are doubles, and so each product and the sum.
		times := func(k float64, v *big.Float) *big.Float { return new(big.Float).SetPrec(53).Mul(as(53, k), v) }
		green := new(big.Float).SetPrec(53).Add(times(0.344, b), times(0.714, r))
		return [3]int64{int64(y) + cut(times(1.402, r)), int64(y) - cut(green), int64(y) + cut(times(1.772, b))}
	}
	// Each coefficient a double cut to a float, and every operation a
	// float's, from the left.
	times := func(i int, v *big.Float) *big.Float {
		return new(big.Float).SetPrec(24).Mul(as(24, esyccCoefficients[i]), v)
	}
	add := func(a, b *big.Float) *big.Float { return new(big.Float).SetPrec(24).Add(a, b) }
	sub := func(a, b *big.Float) *big.Float { return new(big.Float).SetPrec(24).Sub(a, b) }
	half, luma := as(24, 0.5), whole(y)
	return [3]int64{
		cut(add(add(sub(luma, times(0, b)), times(1, r)), half)),
		cut(add(sub(sub(times(2, luma), times(3, b)), times(4, r)), half)),
		cut(add(sub(add(times(5, luma), times(6, b)), times(7, r)), half)),
	}
}

// TestOpenJPEGsConversionsAreItsSourceAsWrittenToTheDepthItsIntHolds holds
// the two conversions Config.MatchOpenJPEG has of OpenJPEG's
// (convertSYCCAsOpenJPEG, convertEYCCAsOpenJPEG) to its source as written
// (opjAsWritten), sample for sample, at 1, 8, 12, 16, 17, 24, 25 and 30
// bits: for every pixel whose Y, Cb and Cr are each one of the two ends of
// the range, the middle, or next to one of those, and 20,000 others at each
// depth. opjAsWritten has no floating point of the processor in it, so a
// processor on which this passes returns what every other does.
//
// And it works out the depth past which there is nothing to match
// (openjpegIntBits): the deepest at which, for every pixel whose Y, Cb and
// Cr are each at an end of the range, each color before it is clipped is
// inside an int of 32 bits. That is 30. At 31 the largest of each conversion
// is past it: the sums are largest and smallest at ends of the range, each
// term being a multiple of one sample.
func TestOpenJPEGsConversionsAreItsSourceAsWrittenToTheDepthItsIntHolds(t *testing.T) {
	for _, conv := range arithConversions {
		for _, bits := range []int{1, 8, 12, 16, 17, 24, 25, 30} {
			top, mid := int32(1)<<bits-1, int32(1)<<(bits-1)
			var ends []int32
			for _, v := range []int32{0, 1, mid - 1, mid, mid + 1, top - 1, top} {
				if v >= 0 && v <= top {
					ends = append(ends, v)
				}
			}
			var planes [3][]int32
			for _, y := range ends {
				for _, cb := range ends {
					for _, cr := range ends {
						planes[0], planes[1], planes[2] = append(planes[0], y), append(planes[1], cb), append(planes[2], cr)
					}
				}
			}
			seed := uint32(193)
			for i := 0; i < 3*20000; i++ {
				seed = seed*1664525 + 1013904223
				planes[i%3] = append(planes[i%3], int32(seed>>(32-bits)))
			}
			got := [][]int32{slices.Clone(planes[0]), slices.Clone(planes[1]), slices.Clone(planes[2])}
			conv.conv(got, bits)
			for i := range planes[0] {
				want := opjAsWritten(conv.enumCS, planes[0][i], planes[1][i], planes[2][i], bits)
				for c, v := range want {
					if int64(got[c][i]) != min(max(v, 0), int64(top)) {
						t.Fatalf("%s at %d bits, Y %d Cb %d Cr %d: color %d is %d, and OpenJPEG's source as written gives %d before it is clipped to %d",
							conv.name, bits, planes[0][i], planes[1][i], planes[2][i], c, got[c][i], v, top)
					}
				}
			}
		}

		deepest, largest := 0, map[int]int64{}
		for bits := 1; bits <= 31; bits++ {
			top := int32(int64(1)<<bits - 1)
			inside := true
			for corner := 0; corner < 8; corner++ {
				for _, v := range opjAsWritten(conv.enumCS, top*int32(corner&1), top*int32(corner>>1&1), top*int32(corner>>2&1), bits) {
					inside = inside && v >= math.MinInt32 && v <= math.MaxInt32
					largest[bits] = max(largest[bits], v)
				}
			}
			if inside && deepest == bits-1 {
				deepest = bits
			}
		}
		if deepest != openjpegIntBits || largest[31] <= math.MaxInt32 {
			t.Errorf("%s: an int of 32 bits holds every color before it is clipped to %d bits, and the largest at 31 bits is %d; "+
				"Config.MatchOpenJPEG refuses past %d", conv.name, deepest, largest[31], openjpegIntBits)
		}
		t.Logf("%s: the largest color before it is clipped is %d at 30 bits and %d at 31, and an int holds %d",
			conv.name, largest[30], largest[31], math.MaxInt32)
	}
}

// deepYCC returns the codestream of arith-8.jp2, three components of 8x4 on
// one grid with no wavelet, with each component bits deep: M_b and the
// precision both raised by bits - 8 (deepened), so that each coefficient
// stands that many bit-planes higher and the samples go from one end of the
// range to the other. With it, what the file then stores: each sample of the
// 8-bit file less 128, that many planes up, in the middle of what is below
// its last coded plane unless it is zero (T.800 E.1.1.2), and the half of
// the range back.
func deepYCC(t *testing.T, bits int) (cs []byte, stored [][]int32) {
	t.Helper()
	base := codestreamOf(t, readOracle(t, "arith-8.jp2"))
	k := bits - 8
	cs = withDepths(deepened(t, base, parseHeader(t, base).MaxBandMb()+k, bits, false), bits, bits, bits)
	top := int64(1)<<bits - 1
	for _, plane := range storedColors(t, base) {
		var out []int32
		for _, v := range plane {
			c := (int64(v) - 128) << k
			switch {
			case c > 0:
				c += 1 << (k - 1)
			case c < 0:
				c -= 1 << (k - 1)
			}
			out = append(out, int32(min(max(c+128<<k, 0), top)))
		}
		stored = append(stored, out)
	}
	return cs, stored
}

// deepShape returns nolabel-420-behind.j2k, 7x9 at (3,3) of 4:2:0, which
// opj_decompress converts as sYCC by its shape, with each component said to
// be bits deep and nothing else changed, so that each sample is the 8-bit
// file's less 128 and the half of the deeper range more. With it, what
// OpenJPEG's loops then convert: the luma, and for each pixel the color
// differences they pair it with, 0 in front of the first.
func deepShape(t *testing.T, bits int) (cs []byte, paired [][]int32) {
	t.Helper()
	base := readOracle(t, "nolabel-420-behind.j2k")
	cs = withDepths(base, bits, bits, bits)
	planes := storedColors(t, base)
	for _, plane := range planes {
		for i := range plane {
			plane[i] += int32(1)<<(bits-1) - 128
		}
	}
	return cs, opjPairs(t, cs, planes)
}

// colors16 returns the red, green and blue of an image of 16 bits a sample.
func colors16(t *testing.T, m image.Image) []int {
	t.Helper()
	rgba, ok := m.(*image.RGBA64)
	if !ok {
		t.Fatalf("the image is a %T, and want an *image.RGBA64", m)
	}
	var out []int
	for y := rgba.Rect.Min.Y; y < rgba.Rect.Max.Y; y++ {
		for x := rgba.Rect.Min.X; x < rgba.Rect.Max.X; x++ {
			c := rgba.RGBA64At(x, y)
			out = append(out, int(c.R), int(c.G), int(c.B))
		}
	}
	return out
}

// in16 is samples of bits as an image of 16 bits has them (scaleTo16).
func in16(samples []int, bits int) []int {
	out := make([]int, len(samples))
	for i, v := range samples {
		out[i] = int(int64(v) * 65535 / (int64(1)<<bits - 1))
	}
	return out
}

// TestMatchOpenJPEGRefusesChannelsDeeperThanOpenJPEGsIntHolds: the two
// conversions Config.MatchOpenJPEG has of OpenJPEG's are applied to channels
// of 30 bits and refused by name at 31, in each decode that converts color
// with the option, DecodeConfig and DecodeConfigCost, strict or tolerant.
//
// The files are four: three components on one grid whose samples go from
// end to end of the range (deepYCC), labeled sYCC and labeled e-sYCC, and
// 4:2:0 that OpenJPEG converts as sYCC by its shape (deepShape), with no
// label and in a file that calls it sRGB.
//
// At 30 bits the image is the conversion of what the file stores, as
// OpenJPEG's source has it written (opjAsWritten), in the 16 bits a sample
// that an image of deeper channels has. At 31 each decode says which of
// OpenJPEG's conversions it would be and that its int holds the sums to 30
// bits; without the option the same bytes decode; and DecodeMetadata and
// image.DecodeConfig, which convert nothing, describe the file.
//
// What the option does not refuse at 31 bits is what OpenJPEG does not
// convert with either: the three components on one grid with no label or
// called sRGB, which are returned as stored, and one component labeled
// e-sYCC, which is returned.
//
// Where the tools are on PATH: opj_decompress writes no PNM, TIFF or raw
// picture of samples deeper than 16 bits, and writes each component as a
// PGX file to 31. Of the four files at 30 bits and of the two labeled ones
// at 24, the option's image is within one count, of its 16 bits, of each
// sample opj_decompress writes: a build's rounding of a float of 24 bits is
// no more than a few hundred of 2^30 from the source's as written, and a
// count of 16 bits is 16,384 of them.
func TestMatchOpenJPEGRefusesChannelsDeeperThanOpenJPEGsIntHolds(t *testing.T) {
	type deepFile struct {
		name     string
		file     []byte
		enumCS   uint32    // of the conversion: 18 or 24
		channels [][]int32 // what the conversion is of
	}
	files := func(bits int) []deepFile {
		like, stored := deepYCC(t, bits)
		shape, paired := deepShape(t, bits)
		return []deepFile{
			{"three components labeled sYCC", colorFile(t, "jp2 ", like, enumColr(18)), 18, stored},
			{"three components labeled e-sYCC", colorFile(t, "jp2 ", like, enumColr(24)), 24, stored},
			{"4:2:0 with no label", shape, 18, paired},
			{"4:2:0 called sRGB", colorFile(t, "jp2 ", shape, enumColr(16)), 18, paired},
		}
	}
	converted := func(f deepFile, bits int) []int {
		var rgb []int
		for i := range f.channels[0] {
			for _, v := range opjAsWritten(f.enumCS, f.channels[0][i], f.channels[1][i], f.channels[2][i], bits) {
				rgb = append(rgb, int(min(max(v, 0), int64(1)<<bits-1)))
			}
		}
		return rgb
	}
	names := map[uint32]string{18: "sycc_to_rgb", 24: "color_esycc_to_rgb"}

	for _, f := range files(30) {
		want := in16(converted(f, 30), 30)
		for _, tolerance := range []Tolerance{Strict, Tolerant} {
			cfg := &Config{MatchOpenJPEG: true, Tolerance: tolerance}
			got, err := DecodeConfig(bytes.NewReader(f.file), cfg)
			cost, _, cerr := DecodeConfigCost(bytes.NewReader(f.file), cfg)
			if err != nil || cerr != nil {
				t.Fatalf("%s, 30 bits: %v, %v", f.name, err, cerr)
			}
			for reader, m := range map[string]image.Image{"DecodeConfig": got, "DecodeConfigCost": cost} {
				if n, _, first := differing(colors16(t, m), want); n != 0 {
					t.Errorf("%s, 30 bits, %s: %d of %d samples are not OpenJPEG's conversion of what the file stores, the first %d: %d, want %d",
						f.name, reader, n, len(want), first, colors16(t, m)[first], want[first])
				}
			}
		}
		// The conversion is one: the image is not the channels unconverted.
		var channels []int
		for i := range f.channels[0] {
			channels = append(channels, int(f.channels[0][i]), int(f.channels[1][i]), int(f.channels[2][i]))
		}
		if n, _, _ := differing(in16(channels, 30), want); n == 0 {
			t.Errorf("%s: the conversion changes no sample, and shows nothing", f.name)
		}
	}

	for _, f := range files(31) {
		want := "Config.MatchOpenJPEG of channels of 31 bits that opj_decompress converts with its " + names[f.enumCS] + " "
		for _, tolerance := range []Tolerance{Strict, Tolerant} {
			cfg := &Config{MatchOpenJPEG: true, Tolerance: tolerance}
			_, err := DecodeConfig(bytes.NewReader(f.file), cfg)
			_, _, cerr := DecodeConfigCost(bytes.NewReader(f.file), cfg)
			for reader, err := range map[string]error{"DecodeConfig": err, "DecodeConfigCost": cerr} {
				if !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(fmt.Sprint(err), want) ||
					!strings.Contains(fmt.Sprint(err), "which holds its sums to 30 bits and not at 31") {
					t.Errorf("%s, 31 bits, %s, tolerance %d: %v, and want a refusal that says %q", f.name, reader, tolerance, err, want)
				}
			}
			if m, err := DecodeConfig(bytes.NewReader(f.file), &Config{Tolerance: tolerance}); err != nil || m.Bounds().Empty() {
				t.Errorf("%s, 31 bits, without the option, tolerance %d: %v", f.name, tolerance, err)
			}
		}
		if _, err := DecodeMetadata(bytes.NewReader(f.file)); err != nil {
			t.Errorf("%s, 31 bits, DecodeMetadata: %v", f.name, err)
		}
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(f.file)); err != nil || cfg.Width == 0 {
			t.Errorf("%s, 31 bits, image.DecodeConfig: %v", f.name, err)
		}
	}

	// What OpenJPEG converts with neither.
	like, stored := deepYCC(t, 31)
	var channels []int
	for i := range stored[0] {
		channels = append(channels, int(stored[0][i]), int(stored[1][i]), int(stored[2][i]))
	}
	for name, file := range map[string][]byte{"three components with no label": like, "three components called sRGB": colorFile(t, "jp2 ", like, enumColr(16))} {
		got, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
		if err != nil {
			t.Fatalf("%s, 31 bits: %v", name, err)
		}
		if n, _, _ := differing(colors16(t, got), in16(channels, 31)); n != 0 {
			t.Errorf("%s, 31 bits: %d samples are not the ones stored", name, n)
		}
	}
	gray := oracleFile(t, "gray8-n1.j2k")
	one := colorFile(t, "jp2 ", deepened(t, gray, parseHeader(t, gray).MaxBandMb()+23, 31, false), enumColr(24))
	if m, err := DecodeConfig(bytes.NewReader(one), &Config{MatchOpenJPEG: true}); err != nil || m.Bounds().Empty() {
		t.Errorf("one component labeled e-sYCC, 31 bits: %v, and OpenJPEG converts one component with nothing", err)
	}

	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		dir := t.TempDir()
		// components returns what opj_decompress writes of a file as PGX,
		// a file a component, interleaved.
		components := func(name string, file []byte, bits int) []int {
			ext := ".jp2"
			if string(file[4:8]) != "jP  " {
				ext = ".j2k"
			}
			in, out := filepath.Join(dir, "in"+ext), filepath.Join(dir, "out.pgx")
			if err := os.WriteFile(in, file, 0o644); err != nil {
				t.Fatal(err)
			}
			if text, err := exec.Command(tool, "-i", in, "-o", out).CombinedOutput(); err != nil {
				t.Fatalf("%s, %d bits: opj_decompress: %v\n%s", name, bits, err, text[max(0, len(text)-600):])
			}
			var planes [][]int32
			for c := 0; c < 3; c++ {
				samples, _, _, err := readPGX(filepath.Join(dir, fmt.Sprintf("out_%d.pgx", c)))
				if err != nil {
					t.Fatalf("%s, %d bits: %v", name, bits, err)
				}
				planes = append(planes, samples)
			}
			return interleaved(planes)
		}
		// No picture file of the three has samples deeper than 16 bits.
		in := filepath.Join(dir, "deep.jp2")
		if err := os.WriteFile(in, files(30)[0].file, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, ext := range []string{"ppm", "tif", "raw"} {
			out := filepath.Join(dir, "deep."+ext)
			text, err := exec.Command(tool, "-i", in, "-o", out).CombinedOutput()
			if _, missing := os.Stat(out); err == nil && missing == nil {
				t.Errorf("opj_decompress writes a .%s of 30 bits a sample, and the comments say it writes none deeper than 16\n%s", ext, text[max(0, len(text)-300):])
			}
		}
		for _, bits := range []int{24, 30} {
			for i, f := range files(bits) {
				if bits == 24 && i >= 2 {
					continue // the 4:2:0 file's samples are all at the middle of the range
				}
				theirs := components(f.name, f.file, bits)
				got, err := DecodeConfig(bytes.NewReader(f.file), &Config{MatchOpenJPEG: true})
				if err != nil {
					t.Fatalf("%s, %d bits: %v", f.name, bits, err)
				}
				ours := colors16(t, got)
				if len(ours) != len(theirs) {
					t.Fatalf("%s, %d bits: the image has %d samples, and opj_decompress writes %d", f.name, bits, len(ours), len(theirs))
				}
				n, over, first := differing(ours, in16(theirs, bits))
				if over != 0 {
					t.Errorf("%s, %d bits: %d of %d samples of the image are more than a count, of 16 bits, from what opj_decompress writes, the first %d: %d and %d",
						f.name, bits, over, len(theirs), first, ours[first], in16(theirs, bits)[first])
				}
				source, _, _ := differing(theirs, converted(f, bits))
				t.Logf("%s, %d bits: of %d samples opj_decompress writes, %d are not its source's as written, and %d of the image's are a count of 16 bits from its",
					f.name, bits, len(theirs), source, n)
			}
		}
	})
}
