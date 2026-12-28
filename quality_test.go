package jpeg2000

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"math"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/dwt"
)

// Options.Quality says how far a decoded sample may be from the source, and
// the encoder is to use what it says. These tests hold both halves: that no
// sample is further away, on every path that writes a lossy file, and that
// the steps are the largest that keep to it.

// qualityLayouts are the ways an irreversible encode is laid out: whole or
// tiled, with tile origins that stay even and that do not, at one resolution
// and more, with every component on one grid or two of them subsampled.
var qualityLayouts = func() []Options {
	var out []Options
	for _, sub := range []bool{false, true} {
		for _, tile := range []int{0, 32, 19} {
			for _, res := range []int{1, 2, 6} {
				for _, ht := range []bool{false, true} {
					o := Options{Format: FormatJ2K, NumResolutions: res, TileSize: image.Pt(tile, tile), HighThroughput: ht}
					if sub {
						o.ComponentSubsampling = []image.Point{{X: 1, Y: 1}, {X: 2, Y: 2}, {X: 2, Y: 1}, {X: 1, Y: 1}}
					}
					out = append(out, o)
				}
			}
		}
	}
	return out
}()

// layoutName describes o for a failure.
func layoutName(kind string, o Options) string {
	return fmt.Sprintf("%s, %d resolutions, tiles %d, subsampled %v, HT %v, quality %d",
		kind, o.NumResolutions, o.TileSize.X, o.ComponentSubsampling != nil, o.HighThroughput, o.Quality)
}

// worstSampleError encodes img, decodes it, and returns the largest difference
// from planes, which are img's samples. A subsampled component is compared
// where it has samples: the decoder repeats each over the places between.
func worstSampleError(t *testing.T, img image.Image, planes [][]int, o Options) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	if err := Encode(&buf, img, &o); err != nil {
		t.Fatal(err)
	}
	dec, err := DecodeFloat(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if len(dec.Components) != len(planes) {
		t.Fatalf("decoded %d components, want %d", len(dec.Components), len(planes))
	}
	worst := 0
	for c, plane := range planes {
		sub := image.Pt(1, 1)
		if o.ComponentSubsampling != nil {
			sub = o.ComponentSubsampling[c]
		}
		if len(dec.Components[c]) != len(plane) {
			t.Fatalf("component %d has %d samples, want %d", c, len(dec.Components[c]), len(plane))
		}
		for i, v := range dec.Components[c] {
			if i%dec.Width%sub.X != 0 || i/dec.Width%sub.Y != 0 {
				continue
			}
			d := int(v) - plane[i]
			if d < 0 {
				d = -d
			}
			worst = max(worst, d)
		}
	}
	return worst, buf.Bytes()
}

// TestNoSampleIsFurtherThanQualityAllows holds the decoded samples to the
// documented budget, half a count at 8 bits and quality 100, twice that for
// each ten points below, and in proportion at 16 bits, with half a count for
// the decoder's rounding. The budget is written out here and not taken from
// errorBudget. At quality 100 an 8-bit image has to come back exactly.
func TestNoSampleIsFurtherThanQualityAllows(t *testing.T) {
	tried := 0
	for _, kind := range []string{"gray8", "gray16", "rgb8", "rgba16"} {
		img, planes, prec := lossyTestImage(kind, 97, 61)
		for _, o := range qualityLayouts {
			if o.ComponentSubsampling != nil {
				if len(planes) < 3 {
					continue
				}
				o.ComponentSubsampling = o.ComponentSubsampling[:len(planes)]
			}
			for _, q := range []int{100, 87, 75, 50, 21, 1} {
				// Under the race detector, one encode in ten.
				if tried++; underRaceDetector && tried%10 != 1 {
					continue
				}
				o.Quality = q
				worst, _ := worstSampleError(t, img, planes, o)
				budget := 0.5 * math.Pow(2, float64(prec-8)) * math.Pow(2, float64(100-q)/10)
				if float64(worst) > budget+0.5 {
					t.Errorf("%s: a sample is %d counts out, and the budget is %.2f", layoutName(kind, o), worst, budget)
				}
				if q == 100 && prec == 8 && worst != 0 {
					t.Errorf("%s: a sample is %d counts out, want an exact image", layoutName(kind, o), worst)
				}
			}
		}
	}
}

// TestEveryTileAndComponentIsMeasured encodes images that are flat but for
// noise in one component of one tile. Measured anywhere else the error is
// nothing, so a search that leaves a part out takes the largest step it is
// allowed and that part goes over the budget.
func TestEveryTileAndComponentIsMeasured(t *testing.T) {
	const w, h, tile = 80, 60, 40
	for _, sub := range []bool{false, true} {
		for comp := 0; comp < 4; comp++ {
			for corner := 0; corner < 4; corner++ {
				planes := make([][]int, 4)
				img := image.NewRGBA64(image.Rect(0, 0, w, h))
				for c := range planes {
					planes[c] = make([]int, w*h)
					for i := range planes[c] {
						x, y := i%w, i/w
						v := 32768
						if c == comp && x/tile == corner%2 && y/tile == corner/2 {
							v = lossyTestSample(x, y, c, w, h, 65535)
						}
						planes[c][i] = v
						img.Pix[8*i+2*c], img.Pix[8*i+2*c+1] = uint8(v>>8), uint8(v)
					}
				}
				o := Options{Format: FormatJ2K, NumResolutions: 4, TileSize: image.Pt(tile, tile), Quality: 80}
				if sub {
					o.ComponentSubsampling = []image.Point{{X: 1, Y: 1}, {X: 2, Y: 2}, {X: 2, Y: 2}, {X: 1, Y: 1}}
				}
				if worst, _ := worstSampleError(t, img, planes, o); worst > 512 {
					t.Errorf("noise in component %d of tile %d: %s: a sample is %d counts out, and the budget is 512",
						comp, corner, layoutName("rgba16", o), worst)
				}
			}
		}
	}
}

// TestStepsAreTheLargestThatKeepTheBudget tries every point of the grid above
// the one the encoder chose and requires each to be over the budget. The error
// is taken the long way, by reconstructing whole tile-components with the
// wavelet the decoder uses, and not with the encoder's own meter.
//
// Under the race detector it is three of the 36, which have between them gray and
// color, one tile and several, each quality, and a precision below the image's.
// The encoder measures on several goroutines, in the same way for each; what
// that build still holds is that they share nothing unguarded, and that pooled
// buffers overwritten at their return change no choice of steps. All 36 are
// tried without it.
func TestStepsAreTheLargestThatKeepTheBudget(t *testing.T) {
	tried := 0
	for _, c := range []struct {
		kind  string
		depth int // Options.Precision
	}{{"gray8", 0}, {"rgb8", 0}, {"rgba16", 0}, {"gray8", 1}, {"rgb8", 4}, {"rgba16", 6}} {
		kind := c.kind
		for _, tile := range []int{0, 19} {
			for _, q := range []int{100, 75, 40} {
				if tried++; underRaceDetector && tried != 1 && tried != 8 && tried != 24 {
					continue
				}
				o := Options{Format: FormatJ2K, NumResolutions: 4, TileSize: image.Pt(tile, tile), Quality: q, Precision: c.depth}
				img, _, prec := lossyTestImage(kind, 97, 61)
				prec = orDefault(c.depth, prec)
				e := newEncoder(nil, img, &o)
				if err := e.extractImageData(); err != nil {
					t.Fatal(err)
				}
				if err := e.preprocess(); err != nil {
					t.Fatal(err)
				}
				chosen := e.qcdSteps

				// The coefficients again, since the encoder has quantized its own.
				e = newEncoder(nil, img, &o)
				if err := e.extractImageData(); err != nil {
					t.Fatal(err)
				}
				comps := len(e.componentData)
				for c := range e.componentData {
					for i := range e.componentData[c] {
						e.componentData[c][i] -= 1 << (prec - 1)
					}
				}
				color := comps >= 3
				if color {
					e.ictData = make([][]float64, 3)
					for i := range e.componentData[0] {
						r, g, b := float64(e.componentData[0][i]), float64(e.componentData[1][i]), float64(e.componentData[2][i])
						e.ictData[0] = append(e.ictData[0], 0.299*r+0.587*g+0.114*b)
						e.ictData[1] = append(e.ictData[1], -0.16875*r-0.33126*g+0.5*b)
						e.ictData[2] = append(e.ictData[2], 0.5*r-0.41869*g-0.08131*b)
					}
				}
				parts, err := e.irreversibleParts(3)
				if err != nil {
					t.Fatal(err)
				}
				worst := func(steps []codestream.StepSize) float64 { return errorTheLongWay(parts, comps, color, steps, 4, prec) }

				top := searchTop
				if color {
					top = searchTopColor
				}
				limit := errorBudget(q, prec) - math.Ldexp(1, prec-strayBits)
				if got := worst(chosen); got > limit {
					t.Errorf("%s: the steps chosen are %.4f counts out, over %.4f", layoutName(kind, o), got, limit)
				}
				down := 0
				for ; down < 200; down++ {
					steps := packStepSizes(balancedStepSizes(top*budgetBelow(q, prec, down), 4), 4, prec)
					if steps[0] == chosen[0] {
						break
					}
					if got := worst(steps); got <= limit {
						t.Errorf("%s: grid point %d is only %.4f counts out of %.4f, and a smaller step was chosen", layoutName(kind, o), down, got, limit)
						break
					}
				}
				if down == 0 || down == 200 {
					t.Errorf("%s: the steps chosen are at grid point %d, so nothing above them was tried", layoutName(kind, o), down)
				}
			}
		}
	}
}

// errorTheLongWay returns the largest error steps cause in any sample.
func errorTheLongWay(parts []irrevPart, comps int, color bool, steps []codestream.StepSize, numRes, prec int) float64 {
	planes := make([][]float64, len(parts))
	for i, p := range parts {
		diff := make([]float64, len(p.coefs))
		w := p.x1 - p.x0
		codestream.ForEachSubbandAt(p.x0, p.y0, p.x1, p.y1, numRes, func(sb codestream.SubbandRect) {
			delta := steps[sb.Index].Delta(prec + codestream.BandGainLog2(sb.Res, sb.Detail))
			for y := sb.Y0; y < sb.Y0+sb.H; y++ {
				for x := sb.X0; x < sb.X0+sb.W; x++ {
					v := p.coefs[y*w+x]
					back := 0.0
					if q := math.Floor(math.Abs(v) / delta); q > 0 {
						back = math.Copysign((q+0.5)*delta, v)
					}
					diff[y*w+x] = back - v
				}
			}
		})
		dwt.ReconstructMultiLevel97Tile(diff, w, p.y1-p.y0, p.x0, p.y0, numRes-1)
		planes[i] = diff
	}
	worst, tiles := 0.0, len(parts)/comps
	for i, plane := range planes {
		for k, v := range plane {
			if color && i < 3*tiles {
				y, cb, cr := planes[i%tiles][k], planes[tiles+i%tiles][k], planes[2*tiles+i%tiles][k]
				v = [3]float64{y + 1.402*cr, y - 0.34413*cb - 0.71414*cr, y + 1.772*cb}[i/tiles]
			}
			worst = math.Max(worst, math.Abs(v))
		}
	}
	return worst
}

// qualityRise is how many bytes a file may gain when quality falls a point.
// The steps never shrink, but fewer or larger ones do not cost every byte
// boundary in the block coder's favor: over 14,400 encodes of 97x61 images the
// most was 3 bytes, and over the photographs and patterns defect 75 was
// measured on, 8.
const qualityRise = 8

// TestFilesDoNotGrowAsQualityFalls encodes at every quality. No step may be
// smaller than at the quality above, which follows from how the steps are
// chosen, and the file may be no larger but for qualityRise.
func TestFilesDoNotGrowAsQualityFalls(t *testing.T) {
	for _, kind := range []string{"gray8", "rgb8", "rgba16"} {
		img, _, prec := lossyTestImage(kind, 64, 48)
		for _, o := range []Options{
			{NumResolutions: 6}, {NumResolutions: 6, HighThroughput: true},
			{NumResolutions: 1}, {NumResolutions: 3, TileSize: image.Pt(19, 19)},
		} {
			o.Format = FormatJ2K
			var above []codestream.StepSize
			size, first := 0, 0
			for q := 100; q >= 1; q-- {
				// Under the race detector, every seventh and every eleventh, the ends among
				// them.
				if underRaceDetector && q%7 != 1 && q%11 != 1 {
					continue
				}
				o.Quality = q
				var buf bytes.Buffer
				if err := Encode(&buf, img, &o); err != nil {
					t.Fatal(err)
				}
				_, _, steps := parseQCD(t, buf.Bytes())
				for i := range above {
					if steps[i].Delta(prec) < above[i].Delta(prec) {
						t.Errorf("%s: the step of subband %d is %v, and %v at the quality above",
							layoutName(kind, o), i, steps[i].Delta(prec), above[i].Delta(prec))
					}
				}
				if above == nil {
					first = buf.Len()
				} else if buf.Len() > size+qualityRise {
					t.Errorf("%s: %d bytes, and %d at the quality above", layoutName(kind, o), buf.Len(), size)
				}
				above, size = steps, buf.Len()
			}
			if size*4 > first {
				t.Errorf("%s: %d bytes, and %d at quality 100: quality is not trading anything", layoutName(kind, o), size, first)
			}
		}
	}
}

// TestSynthesisL2Norms97 measures the norms the step sizes are shared by on
// the inverse transform: the root of the sum of squares of what one unit
// coefficient, well inside its subband, reconstructs.
func TestSynthesisL2Norms97(t *testing.T) {
	for band := 0; band < 2; band++ {
		for level := 1; level <= 13; level++ {
			n := 64 << level
			line := make([]float64, n)
			line[band*64+32] = 1
			dwt.ReconstructMultiLevel97(line, n, 1, level)
			sum := 0.0
			for _, v := range line {
				sum += v * v
			}
			if got, want := synthNorm97(band, level), math.Sqrt(sum); math.Abs(got/want-1) > 1e-5 {
				t.Errorf("band %d at level %d: norm %.10f, measured %.10f", band, level, got, want)
			}
		}
	}
}

// TestAStepDoesTheSameHarmInEverySubband reconstructs one unit coefficient of
// each subband of a 256x256 image and requires its step times the root of the
// sum of squares of that to be the base step, for every subband.
func TestAStepDoesTheSameHarmInEverySubband(t *testing.T) {
	const size, numRes, base = 256, 4, 3.0
	deltas := balancedStepSizes(base, numRes)
	codestream.ForEachSubbandAt(0, 0, size, size, numRes, func(sb codestream.SubbandRect) {
		plane := make([]float64, size*size)
		plane[(sb.Y0+sb.H/2)*size+sb.X0+sb.W/2] = 1
		dwt.ReconstructMultiLevel97(plane, size, size, numRes-1)
		sum := 0.0
		for _, v := range plane {
			sum += v * v
		}
		if got := deltas[sb.Index] * math.Sqrt(sum); math.Abs(got/base-1) > 1e-5 {
			t.Errorf("subband %d: a step of %.5f comes to %.5f, want %v", sb.Index, deltas[sb.Index], got, base)
		}
	})
}

// TestOneResolutionColorIsExactAtQuality100 is defect 21: with no wavelet the
// step was half a count in each of Y, Cb and Cr, whose errors the inverse color
// transform adds, and up to 6% of the samples of an 8-bit color image came back
// one count out.
func TestOneResolutionColorIsExactAtQuality100(t *testing.T) {
	for _, size := range []int{17, 64, 97} {
		img, planes, _ := lossyTestImage("rgb8", size, size)
		for _, ht := range []bool{false, true} {
			o := Options{Format: FormatJ2K, NumResolutions: 1, Quality: 100, HighThroughput: ht}
			if worst, _ := worstSampleError(t, img, planes, o); worst != 0 {
				t.Errorf("%d pixels, HT %v: a sample is %d counts out", size, ht, worst)
			}
		}
	}
}

// losslessMatrixHash is the SHA-256 of every codestream of
// TestLosslessFilesDoNotChange. The 126 integer files of the 162 are as commit
// 527f4b3 wrote them, before the steps of lossy files were chosen by
// measurement. The 36 float and half files differ from that commit's in one
// byte each, the high byte of Rsiz, which has declared their NLT segment since
// defect 154: 0xC2 where it was 0x40, and 0x82 where it was 0x00 without HT.
// The path is integers throughout, so it is the same on every platform.
const losslessMatrixHash = "c5f09642d5dc813c2bbd72050bc1a1298e31724700d377b6493f36d5dbb8443b"

// TestLosslessFilesDoNotChange encodes a matrix of lossless files, by every
// entry point, and holds them to losslessMatrixHash. Quality is set in half of
// them and has to make no difference: the float, half and signed 16-bit
// encoders are lossless whatever the options say.
func TestLosslessFilesDoNotChange(t *testing.T) {
	all := sha256.New()
	add := func(what string, encode func(w *bytes.Buffer, o *Options) error, o Options) {
		var plain, set bytes.Buffer
		if err := encode(&plain, &o); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		o.Quality = 40
		if err := encode(&set, &o); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if !bytes.Equal(plain.Bytes(), set.Bytes()) {
			t.Errorf("%s: quality changes a lossless file", what)
		}
		all.Write(plain.Bytes())
	}
	const w, h = 61, 47
	samples := make([]int16, w*h)
	half := make([]uint16, w*h)
	float := make([]float32, w*h)
	for i := range samples {
		v := lossyTestSample(i%w, i/w, 0, w, h, 65535)
		samples[i] = int16(v - 32768)
		half[i] = uint16(v & 0x7BFF)
		float[i] = float32(v)/1024 - 32
	}
	for _, o := range qualityLayouts {
		for _, kind := range []string{"gray8", "gray16", "rgb8", "rgba16"} {
			img, planes, _ := lossyTestImage(kind, w, h)
			lo := o
			lo.Lossless = true
			if o.ComponentSubsampling != nil {
				if len(planes) < 3 {
					continue
				}
				lo.ComponentSubsampling = o.ComponentSubsampling[:len(planes)]
			}
			add(layoutName(kind, lo), func(b *bytes.Buffer, o *Options) error { return Encode(b, img, o) }, lo)
		}
		if o.ComponentSubsampling != nil {
			continue
		}
		add(layoutName("int16", o), func(b *bytes.Buffer, o *Options) error {
			return EncodeInt16(b, &Int16Image{Width: w, Height: h, Components: [][]int16{samples}}, o)
		}, o)
		add(layoutName("half", o), func(b *bytes.Buffer, o *Options) error {
			return EncodeHalf(b, &HalfImage{Width: w, Height: h, Components: [][]uint16{half}}, o)
		}, o)
		add(layoutName("float", o), func(b *bytes.Buffer, o *Options) error {
			return EncodeFloat(b, &FloatImage{Width: w, Height: h, Components: [][]float32{float}}, o)
		}, o)
	}
	if got := hex.EncodeToString(all.Sum(nil)); got != losslessMatrixHash {
		t.Errorf("the lossless files hash to %s, want %s", got, losslessMatrixHash)
	}
}

// TestLossyEncodeMemory holds what a lossy encode needs to less than it did
// before the steps were chosen by measurement. The error is measured a block at
// a time, in scratch that is used again, so the search keeps no plane of its
// own: one of float64 would be 8 bytes a sample more.
//
// By allocatedSteadily this image takes 29.5 bytes a sample, the same number of
// bytes on every run, and took 40.9 at commit 527f4b3 (darwin/arm64, Go 1.27).
// The limit is between the first and what it would be with such a plane. It is
// what one worker needs: each more has scratch of its own, and on 16 processors
// an encode takes about 41. Counted there, and with the collector running, the
// figure passed the limit of 44 this had in 2 runs of 200.
func TestLossyEncodeMemory(t *testing.T) {
	const w, h, limit = 512, 384, 34
	img, planes, _ := lossyTestImage("rgb8", w, h)
	var grew uint64
	underHeapGuard(t.Name(), 256<<20, func() {
		grew = allocatedSteadily(func() {
			var buf bytes.Buffer
			if err := Encode(&buf, img, &Options{Format: FormatJ2K, NumResolutions: 6, Quality: 75}); err != nil {
				t.Error(err)
			}
		})
	})
	samples := uint64(w * h * len(planes))
	if grew > limit*samples*allocBudgetScale {
		t.Errorf("the encode allocated %d bytes, %.1f a sample, past %d", grew, float64(grew)/float64(samples), limit)
	}
}
