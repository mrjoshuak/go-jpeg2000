package jpeg2000

import (
	"bytes"
	"image"
	"os"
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
// noProgressive marks a fixture the ProgressiveDecoder cannot reconstruct at
// full resolution, for a reason that has nothing to do with quantization: it
// takes a tile with an empty resolution — one too narrow to have any samples
// left after a few halvings, and therefore no packet there — for a tile whose
// packets have not arrived yet, and falls back to a reduction the tile cannot
// be reduced by. The fixture whose last column of tiles is two samples wide is
// the one affected.
var lossyOracleFixtures = []struct {
	codestream, raster string
	what               string
	noProgressive      bool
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
	// reconstructs at an exact half and the rule for halves decides it.
	{codestream: "opj_gray8_40x30_n1.j2k", raster: "opj_gray8_40x30_n1.pgm",
		what: "Part 1, every sample an exact half"},
	{codestream: "ojph_gray8_50x38_t19x13.j2c", raster: "ojph_gray8_50x38_t19x13.pgm",
		what: "HT, tile origins odd at levels 1 and 2"},
	{codestream: "ojph_rgb8_36x28_t20x12.j2c", raster: "ojph_rgb8_36x28_t20x12.ppm",
		what: "HT, ICT, tiled"},
	{codestream: "ojph_gray16_40x30_t19x13.j2c", raster: "ojph_gray16_40x30_t19x13.pgm",
		what: "HT, 16-bit, tiled", noProgressive: true},
}

// The bounds every fixture is held to, and where they come from.
//
// lossyOracleMaxDiff: OpenJPEG and OpenJPH run the 9/7 synthesis and the color
// transform in single precision, this library in double. A sample whose exact
// value lies within about 1e-3 of a half can therefore round either way, and
// one count is the whole of that effect; two would mean a different value was
// reconstructed, not the same value rounded differently. The two references
// differ from each other by exactly this much: OpenJPEG's decode of the
// OpenJPH fixtures is one count away from OpenJPH's on 3 to 12 samples.
//
// lossyOracleMaxDiffering: how many samples may sit that close to a half. The
// most measured on any fixture is 13 of 3024, or 0.43%; the limit is 2%. Each
// defect these fixtures were written for is far outside it — a tile
// dequantized at the wrong origin moved 59% to 79% of the samples, rounding
// before the color transform as well as after it 39%, and the wrong rule for
// halves 50%.
//
// lossyOracleMaxBias: the mean signed difference. Truncating the color
// transform's output toward zero, and rounding exact halves upward, each
// produced +0.5; the largest magnitude measured with both fixed is 0.0025. The
// limit of 0.01 is four times that and fifty times below the defect. (It is
// implied by the other two bounds only up to 0.02, so it is stated on its
// own.)
const (
	lossyOracleMaxDiff      = 1
	lossyOracleMaxDiffering = 0.02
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

// checkAgainstOracle holds one decode to the three bounds above.
func checkAgainstOracle(t *testing.T, path string, got, want []int) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: decoded %d samples, the reference raster has %d", path, len(got), len(want))
		return
	}
	differing, worst, sum := 0, 0, 0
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
	n := float64(len(want))
	bias := float64(sum) / n
	if worst > lossyOracleMaxDiff {
		t.Errorf("%s: a sample is %d counts from the reference decode, limit %d (%d of %d differ, mean signed difference %+.4f)",
			path, worst, lossyOracleMaxDiff, differing, len(want), bias)
	}
	if float64(differing)/n > lossyOracleMaxDiffering {
		t.Errorf("%s: %d of %d samples differ from the reference decode, limit %.0f%%",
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
			checkAgainstOracle(t, fx.codestream+" ("+fx.what+")", imageSamples(img, chans, maxv), want)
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
			checkAgainstOracle(t, fx.codestream+" via DecodeFloat", floatImageSamples(fimg, chans, maxv), want)

			if fx.noProgressive {
				return
			}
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
			checkAgainstOracle(t, fx.codestream+" via ProgressiveDecoder", floatImageSamples(pimg, chans, maxv), want)
		})
	}
}
