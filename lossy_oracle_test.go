package jpeg2000

import (
	"bytes"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// Irreversible codestreams written by other implementations, read back here.
//
// Each fixture in testdata/lossy is a 9/7 codestream written by OpenJPEG or
// OpenJPH together with that tool's own decode of it; testdata/README gives the
// command for each and testdata/lossy/regen.sh rebuilds them. The reference is
// the writer's decode rather than the source image because the coding is lossy:
// what is being asked is whether this library reconstructs from those bytes
// what a reference decoder reconstructs, and the source cannot say.
//
// A round trip through this library could not have found any of the three
// defects these files expose. The tile decoder dequantized every tile as if it
// began at the origin, and the encoder quantized tiles the same way it failed
// to describe them; the color transform's rounding was wrong on one side only,
// which a round trip sees as a small loss in a path that is lossy anyway.

// lossyOracleFixtures lists the codestreams and what each one isolates.
//
// The last one has a last column of tiles two samples wide, which has no
// samples left after a few halvings and so no packet at its coarsest
// resolutions. The ProgressiveDecoder used to take such a tile for one whose
// packets had not arrived (defect 44), and that fixture was left out of its
// half of the test below. It is read there now like the others.
var lossyOracleFixtures = []struct {
	codestream, raster string
	what               string
	exact              bool // every sample is the reference's, and not only near it
}{
	// 19x13 tiles on 50x38: tile origins 19 and 38 across, 13 and 26 down, so
	// odd at the first level or the second. Nine of the twelve tiles have
	// subbands the size-only rule gets wrong.
	{codestream: "opj_gray8_50x38_t19x13.j2k", raster: "opj_gray8_50x38_t19x13.pgm",
		what: "Part 1, tile origins odd at levels 1 and 2"},
	// 40x24 tiles on 64x48 with four levels: the second column starts at 40
	// and the second row at 24, both even until they have been halved three
	// times, so only the deepest level splits differently.
	{codestream: "opj_gray8_64x48_t40x24.j2k", raster: "opj_gray8_64x48_t40x24.pgm",
		what: "Part 1, tile origins odd only at level 4"},
	// Three components under the irreversible color transform, tiled.
	{codestream: "opj_rgb8_36x28_t20x12.j2k", raster: "opj_rgb8_36x28_t20x12.ppm",
		what: "Part 1, ICT, tiled"},
	// The same image untiled: nothing here depends on tile geometry, so this
	// one measures the inverse color transform's rounding alone.
	{codestream: "opj_rgb8_36x28.j2k", raster: "opj_rgb8_36x28.ppm",
		what: "Part 1, ICT, untiled"},
	// No wavelet levels and a step size of one, so every nonzero sample
	// reconstructs at an exact half and the rule for halves decides it. A half
	// is exact in single precision as in double, so the two decoders round the
	// same number by the same rule and no sample may differ.
	{codestream: "opj_gray8_40x30_n1.j2k", raster: "opj_gray8_40x30_n1.pgm",
		what: "Part 1, every nonzero sample an exact half", exact: true},
	{codestream: "ojph_gray8_50x38_t19x13.j2c", raster: "ojph_gray8_50x38_t19x13.pgm",
		what: "HT, tile origins odd at levels 1 and 2"},
	{codestream: "ojph_rgb8_36x28_t20x12.j2c", raster: "ojph_rgb8_36x28_t20x12.ppm",
		what: "HT, ICT, tiled"},
	{codestream: "ojph_gray16_40x30_t19x13.j2c", raster: "ojph_gray16_40x30_t19x13.pgm",
		what: "HT, 16-bit, tiled"},
}

// The bounds every fixture is held to, and where they come from.
//
// lossyOracleMaxDiff: OpenJPEG scales the highpass samples of its inverse 9/7
// by a constant 33 parts in a million low, and both references work in single
// precision where this library works in double. At 8 bits either is a small
// part of a count, so only a sample whose exact value lies that close to a
// half rounds the other way, and by one count; two would mean a different
// value was reconstructed, not the same value rounded differently. Every
// fixture OpenJPEG wrote here is of 8 bits. Deeper, its constant is worth more:
// see truncOracleBound and TestTwelveBitIrreversibleFileIsWithinOneOfOpenJPEG.
// The two references
// differ from each other by exactly this much: OpenJPEG's decode of the
// OpenJPH fixtures is one count away from OpenJPH's on 3 to 12 samples.
//
// lossyOracleMaxDiffering: how many samples may sit that close to a half. The
// most measured on any fixture is 13 of 3024, or 0.43%; it has to be
// under 1%. Each defect these fixtures were written for is far outside it — a tile
// dequantized at the wrong origin moved 59% to 79% of the samples, rounding
// before the color transform as well as after it 39%, and the wrong rule for
// halves 50%.
//
// lossyOracleMaxBias: the mean signed difference. Truncating the color
// transform's output toward zero, and rounding exact halves upward, each
// produced +0.5; the largest magnitude measured with both fixed is 0.0025. The
// limit of 0.01 is four times that and fifty times below the defect. (It is
// implied by the other two bounds only up to 0.01, so it is stated on its
// own.)
//
// A fixture marked exact is held to no difference at all.
const (
	lossyOracleMaxDiff      = 1
	lossyOracleMaxDiffering = 0.01
	lossyOracleMaxBias      = 0.01
)

// readOracleRaster parses a binary PGM or PPM as the reference tools write it,
// returning the dimensions, channel count, maxval and interleaved samples.
func readOracleRaster(t *testing.T, path string) (w, h, chans, maxv int, samples []int) {
	t.Helper()
	d, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	isSpace := func(b byte) bool { return b == ' ' || b == '\n' || b == '\t' || b == '\r' }
	var tok []string
	i := 0
	for len(tok) < 4 && i < len(d) {
		for i < len(d) && isSpace(d[i]) {
			i++
		}
		if i < len(d) && d[i] == '#' {
			for i < len(d) && d[i] != '\n' {
				i++
			}
			continue
		}
		s := i
		for i < len(d) && !isSpace(d[i]) {
			i++
		}
		tok = append(tok, string(d[s:i]))
	}
	if len(tok) < 4 || (tok[0] != "P5" && tok[0] != "P6") {
		t.Fatalf("%s: not a binary PGM or PPM", path)
	}
	chans = 1
	if tok[0] == "P6" {
		chans = 3
	}
	w, _ = strconv.Atoi(tok[1])
	h, _ = strconv.Atoi(tok[2])
	maxv, _ = strconv.Atoi(tok[3])
	body := d[i+1:]
	bytesPer := 1
	if maxv > 255 {
		bytesPer = 2
	}
	if len(body) != w*h*chans*bytesPer {
		t.Fatalf("%s: %d raster bytes for %dx%d, %d channels, maxval %d", path, len(body), w, h, chans, maxv)
	}
	samples = make([]int, w*h*chans)
	for k := range samples {
		if bytesPer == 2 {
			samples[k] = int(body[2*k])<<8 | int(body[2*k+1])
		} else {
			samples[k] = int(body[k])
		}
	}
	return w, h, chans, maxv, samples
}

// imageSamples flattens a decoded image to interleaved samples at the depth
// the reference raster carries.
func imageSamples(img image.Image, chans, maxv int) []int {
	b := img.Bounds()
	out := make([]int, 0, b.Dx()*b.Dy()*chans)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			px := [3]uint32{r, g, bl}
			for _, v := range px[:chans] {
				if maxv <= 255 {
					v >>= 8
				}
				out = append(out, int(v))
			}
		}
	}
	return out
}

// floatImageSamples flattens a FloatImage that carries integer samples,
// clamping each to the sample range. A FloatImage keeps the overshoot a lossy
// reconstruction leaves outside [0, maxv]; an integer raster cannot, and the
// reference rasters are integer.
func floatImageSamples(img *FloatImage, chans, maxv int) []int {
	out := make([]int, 0, img.Width*img.Height*chans)
	for i := 0; i < img.Width*img.Height; i++ {
		for c := 0; c < chans; c++ {
			out = append(out, min(max(int(img.Components[c][i]), 0), maxv))
		}
	}
	return out
}

// oracleDifference is how far a decode is from the reference's: how many
// samples differ, the largest difference and the mean signed one.
func oracleDifference(got, want []int) (differing, worst int, bias float64) {
	sum := 0
	for i := range want {
		d := got[i] - want[i]
		sum += d
		if d < 0 {
			d = -d
		}
		if d > 0 {
			differing++
		}
		if d > worst {
			worst = d
		}
	}
	return differing, worst, float64(sum) / float64(len(want))
}

// checkAgainstOracle holds one decode to the three bounds above, or to every
// sample of the reference's where the fixture is exact.
func checkAgainstOracle(t *testing.T, path string, exact bool, got, want []int) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: decoded %d samples, the reference raster has %d", path, len(got), len(want))
		return
	}
	differing, worst, bias := oracleDifference(got, want)
	n := float64(len(want))
	if exact && differing > 0 {
		t.Errorf("%s: %d of %d samples differ from the reference decode, the largest by %d, and none may",
			path, differing, len(want), worst)
	}
	if worst > lossyOracleMaxDiff {
		t.Errorf("%s: a sample is %d counts from the reference decode, limit %d (%d of %d differ, mean signed difference %+.4f)",
			path, worst, lossyOracleMaxDiff, differing, len(want), bias)
	}
	if float64(differing)/n >= lossyOracleMaxDiffering {
		t.Errorf("%s: %d of %d samples differ from the reference decode, want under %.0f%%",
			path, differing, len(want), 100*lossyOracleMaxDiffering)
	}
	if bias > lossyOracleMaxBias || bias < -lossyOracleMaxBias {
		t.Errorf("%s: mean signed difference from the reference decode is %+.4f, limit ±%.2f",
			path, bias, lossyOracleMaxBias)
	}
}

// TestLossyOracleFixturesDecode decodes each reference-written codestream and
// compares the result with the reference's own decode.
func TestLossyOracleFixturesDecode(t *testing.T) {
	for _, fx := range lossyOracleFixtures {
		fx := fx
		t.Run(fx.codestream, func(t *testing.T) {
			cs, err := os.ReadFile(filepath.Join("testdata", "lossy", fx.codestream))
			if err != nil {
				t.Fatal(err)
			}
			w, h, chans, maxv, want := readOracleRaster(t, filepath.Join("testdata", "lossy", fx.raster))

			img, err := Decode(bytes.NewReader(cs))
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if b := img.Bounds(); b.Dx() != w || b.Dy() != h {
				t.Fatalf("decoded %dx%d, the reference raster is %dx%d", b.Dx(), b.Dy(), w, h)
			}
			checkAgainstOracle(t, fx.codestream+" ("+fx.what+")", fx.exact, imageSamples(img, chans, maxv), want)
		})
	}
}

// TestLossyOracleFixturesOtherEntryPoints runs the same comparison through the
// two other decoders that reconstruct samples. DecodeFloat shares the tile
// decoder but applies the inverse color transform in its own function, and
// the progressive decoder has its own copy of the whole reconstruction; each
// carried the same truncating conversion, and a fix made in one place only
// would leave the other two wrong.
func TestLossyOracleFixturesOtherEntryPoints(t *testing.T) {
	for _, fx := range lossyOracleFixtures {
		fx := fx
		t.Run(fx.codestream, func(t *testing.T) {
			cs, err := os.ReadFile(filepath.Join("testdata", "lossy", fx.codestream))
			if err != nil {
				t.Fatal(err)
			}
			w, h, chans, maxv, want := readOracleRaster(t, filepath.Join("testdata", "lossy", fx.raster))

			fimg, err := DecodeFloat(bytes.NewReader(cs))
			if err != nil {
				t.Fatalf("DecodeFloat: %v", err)
			}
			if fimg.Width != w || fimg.Height != h || len(fimg.Components) < chans {
				t.Fatalf("DecodeFloat returned %dx%d with %d components, want %dx%d with %d",
					fimg.Width, fimg.Height, len(fimg.Components), w, h, chans)
			}
			checkAgainstOracle(t, fx.codestream+" via DecodeFloat", fx.exact, floatImageSamples(fimg, chans, maxv), want)

			pd, err := NewProgressiveDecoderFromCodestream(cs)
			if err != nil {
				t.Fatalf("NewProgressiveDecoderFromCodestream: %v", err)
			}
			packets, err := ExtractPackets(cs)
			if err != nil {
				t.Fatalf("ExtractPackets: %v", err)
			}
			for _, p := range packets {
				if err := pd.FeedPacket(p); err != nil {
					t.Fatalf("FeedPacket: %v", err)
				}
			}
			pimg, err := pd.Reconstruct()
			if err != nil {
				t.Fatalf("Reconstruct: %v", err)
			}
			if pimg.Width != w || pimg.Height != h || len(pimg.Components) < chans {
				t.Fatalf("Reconstruct returned %dx%d with %d components, want %dx%d with %d",
					pimg.Width, pimg.Height, len(pimg.Components), w, h, chans)
			}
			checkAgainstOracle(t, fx.codestream+" via ProgressiveDecoder", fx.exact, floatImageSamples(pimg, chans, maxv), want)
		})
	}
}

// TestExactHalvesAreRoundedByEachDecodersRule holds three decodes of one file
// to what each decoder's rule makes of an exact half, in every sample.
//
// The file is OpenJPH's, of 8 bits, with no wavelet levels and a step of one.
// The quantizer index of a sample is then the sample less 128, exactly, and
// with r = 1/2 ISO/IEC 15444-1 Equation E-6 reconstructs an index q other than
// zero at a magnitude of |q| + 1/2. The standard leaves r to the decoder
// (E.1.1.2), and neither there nor in G.1.2 gives a rule for making that half an
// integer. OpenJPEG 2.5.4 makes it the even neighbor, and so does this library.
// OpenJPH 0.33.0 has two rules: the code an arm64 build runs rounds a half away
// from zero (ojph_round), and its SSE2 and AVX2 code rounds it to even. The
// picture kept is an arm64 build's. Where |q| is odd the two
// are the same integer; where it is even and not zero they are one apart,
// unless both clip to the same end of the range: 562 samples here have such an
// index, five of them clip to 0, and the other 557 differ. So there is no
// tolerance to hold this library to that build within, and each decode is
// predicted from the source instead.
func TestExactHalvesAreRoundedByEachDecodersRule(t *testing.T) {
	const stem = "ojph_gray8_40x30_n1"
	raster := func(name string) []int {
		_, _, chans, maxv, samples := readOracleRaster(t, filepath.Join("testdata", "lossy", name))
		if chans != 1 || maxv != 255 {
			t.Fatalf("%s has %d channels of maxval %d", name, chans, maxv)
		}
		return samples
	}
	cs, err := os.ReadFile(filepath.Join("testdata", "lossy", stem+".j2c"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := Decode(bytes.NewReader(cs))
	if err != nil {
		t.Fatal(err)
	}
	source := raster(stem + ".source.pgm")
	even := func(q int) int { return q + q%2 }
	away := func(q int) int { return q + 1 }
	predicted := map[string][]int{}
	for _, c := range []struct {
		decoder string
		got     []int
		rule    func(q int) int
	}{
		{"this library", imageSamples(img, 1, 255), even},
		{"OpenJPEG", raster(stem + ".opj.pgm"), even},
		{"OpenJPH on arm64", raster(stem + ".pgm"), away},
	} {
		want := make([]int, len(source))
		for i, v := range source {
			switch q := v - 128; {
			case q > 0:
				want[i] = min(128+c.rule(q), 255)
			case q < 0:
				want[i] = max(128-c.rule(-q), 0)
			default:
				want[i] = 128
			}
		}
		predicted[c.decoder] = want
		if len(c.got) != len(want) {
			t.Fatalf("%s decoded %d samples of %d", c.decoder, len(c.got), len(want))
		}
		if n, worst, _ := oracleDifference(c.got, want); n > 0 {
			t.Errorf("%s: %d of %d samples are not the half its rule rounds, the largest off by %d", c.decoder, n, len(want), worst)
		}
	}
	if n, _, _ := oracleDifference(predicted["this library"], predicted["OpenJPH on arm64"]); n != 557 {
		t.Errorf("the two rules part at %d samples of this file, and the comment says 557", n)
	}

	// A picture kept is one build's. The opj_decompress here is held to one
	// count of it, and this library to every sample of the opj_decompress here,
	// on this file and on OpenJPEG's own of the same kind.
	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		for _, f := range []struct{ codestream, picture string }{
			{stem + ".j2c", stem + ".opj.pgm"},
			{"opj_gray8_40x30_n1.j2k", "opj_gray8_40x30_n1.pgm"},
		} {
			in, out := filepath.Join("testdata", "lossy", f.codestream), filepath.Join(t.TempDir(), "out.pgm")
			if text, err := exec.Command(tool, "-i", in, "-o", out).CombinedOutput(); err != nil {
				t.Fatalf("opj_decompress, %s: %v\n%s", f.codestream, err, text)
			}
			_, _, chans, maxv, here := readOracleRaster(t, out)
			kept := raster(f.picture)
			cs, err := os.ReadFile(in)
			if err != nil {
				t.Fatal(err)
			}
			img, err := Decode(bytes.NewReader(cs))
			if err != nil {
				t.Fatal(err)
			}
			ours := imageSamples(img, 1, 255)
			if chans != 1 || maxv != 255 || len(here) != len(kept) || len(ours) != len(here) {
				t.Fatalf("%s: opj_decompress wrote %d samples in %d channels of maxval %d, the picture kept has %d and Decode returns %d",
					f.codestream, len(here), chans, maxv, len(kept), len(ours))
			}
			n, worst, _ := oracleDifference(here, kept)
			t.Logf("%s: %d of %d samples from the opj_decompress here are not the ones kept, the largest by %d", f.codestream, n, len(kept), worst)
			if worst > 1 {
				t.Errorf("%s: the opj_decompress here is %d counts from the picture kept, want 1 at most", f.codestream, worst)
			}
			if n, worst, _ := oracleDifference(ours, here); n > 0 {
				t.Errorf("%s: %d of %d samples are not the ones the opj_decompress here returns, the largest off by %d", f.codestream, n, len(here), worst)
			}
		}
	})

	// The ojph_expand here rounds every half by one of the two rules, whichever
	// its processor has the code for.
	t.Run("ojph_expand", func(t *testing.T) {
		expand, err := exec.LookPath("ojph_expand")
		if err != nil {
			t.Skip("ojph_expand is not on PATH")
		}
		out := filepath.Join(t.TempDir(), "out.pgm")
		if text, err := exec.Command(expand, "-i", filepath.Join("testdata", "lossy", stem+".j2c"), "-o", out).CombinedOutput(); err != nil {
			t.Fatalf("ojph_expand: %v\n%s", err, text)
		}
		_, _, _, _, here := readOracleRaster(t, out)
		if len(here) != len(source) {
			t.Fatalf("ojph_expand wrote %d samples of %d", len(here), len(source))
		}
		fromEven, _, _ := oracleDifference(here, predicted["this library"])
		fromAway, _, _ := oracleDifference(here, predicted["OpenJPH on arm64"])
		switch {
		case fromEven == 0:
			t.Log("the ojph_expand here rounds a half to even, as this library does")
		case fromAway == 0:
			t.Log("the ojph_expand here rounds a half away from zero")
		default:
			t.Errorf("the ojph_expand here rounds by neither rule: %d of %d samples are not a half rounded to even, and %d not one rounded away from zero",
				fromEven, len(here), fromAway)
		}
	})
}
