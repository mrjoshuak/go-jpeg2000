package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/dwt"
)

// Options.Quality promises its limit for OpenJPEG's decode too, whose inverse
// 9-7 is not the standard's (openjpegHighpass). These tests hold it with a
// replay of that decode, in 32-bit floating point and in the order
// src/lib/openjp2 has: t1.c line 1793, dwt.c line 3353, mct.c line 331. The
// replay shares nothing with the encoder's, and is itself held to what
// opj_decompress 2.5.4 wrote.

// openjpegReplay is an inverse with a choice of what sets OpenJPEG apart.
type openjpegReplay struct {
	twoOverK float64
	round    func(float64) float64 // after every operation
	fused    bool                  // a multiply and add round once, as some builds of OpenJPEG do
}

func toFloat32(v float64) float64 { return float64(float32(v)) }
func exactly(v float64) float64   { return v }

var (
	asOpenJPEG          = openjpegReplay{twoOverK: 13318.0 / 8192, round: toFloat32}
	asOpenJPEGFused     = openjpegReplay{twoOverK: 13318.0 / 8192, round: toFloat32, fused: true}
	asOpenJPEGUnrounded = openjpegReplay{twoOverK: 13318.0 / 8192, round: exactly}
	asTheStandard       = openjpegReplay{twoOverK: 2 / 1.230174104914001, round: exactly}
)

// mulAdd is a*b + c.
func (o openjpegReplay) mulAdd(a, b, c float64) float64 {
	if o.fused {
		return o.round(float64(a*b) + c)
	}
	return o.round(o.round(a*b) + c)
}

// line is the inverse of one row or column whose first sample is at origin, in
// place, the samples interleaved.
func (o openjpegReplay) line(x []float64, origin int) {
	n, low := len(x), origin&1
	if n == 1 {
		// OpenJPEG has halved the step of a highpass subband and leaves the
		// sample alone; the standard halves the sample (F.3.6).
		if low == 1 {
			x[0] /= 2
		}
		return
	}
	k, half := o.round(1.230174105), o.twoOverK/2
	for i := range x {
		if i&1 == low {
			x[i] = o.round(x[i] * k)
		} else {
			x[i] = o.round(x[i] * half)
		}
	}
	for step, c := range [4]float64{0.443506852, 0.882911075, -0.052980118, -1.586134342} {
		c = o.round(-c)
		for i := (low + step) & 1; i < n; i += 2 {
			switch i {
			case 0:
				x[i] = o.mulAdd(o.round(x[1]+x[1]), c, x[i])
			case n - 1:
				x[i] = o.mulAdd(o.round(x[i-1]+x[i-1]), c, x[i])
			default:
				x[i] = o.mulAdd(o.round(x[i-1]+x[i+1]), c, x[i])
			}
		}
	}
}

// inverse replaces the coefficients of p by samples.
func (o openjpegReplay) inverse(coefs []float64, p irrevPart, levels int) {
	stride := p.x1 - p.x0
	var buf []float64
	for l := levels - 1; l >= 0; l-- {
		x0, x1 := codestream.CeilShift(p.x0, l), codestream.CeilShift(p.x1, l)
		y0, y1 := codestream.CeilShift(p.y0, l), codestream.CeilShift(p.y1, l)
		do := func(at, step, from, to int) {
			n := to - from
			buf = append(buf[:0], make([]float64, n)...)
			lows := (to+1)/2 - (from+1)/2
			for i := range buf {
				if (from+i)&1 == 0 {
					buf[i] = coefs[at+step*((from+i)/2-(from+1)/2)]
				} else {
					buf[i] = coefs[at+step*(lows+(from+i)/2-from/2)]
				}
			}
			o.line(buf, from)
			for i, v := range buf {
				coefs[at+step*i] = v
			}
		}
		for y := 0; y < y1-y0; y++ {
			do(y*stride, 1, x0, x1)
		}
		for x := 0; x < x1-x0; x++ {
			do(x, stride, y0, y1)
		}
	}
}

// qualityCase is an image at the point where the encoder chooses its steps.
type qualityCase struct {
	parts               []irrevPart
	comps, levels, prec int
	color               bool
	source              [][]int // of each component
	width               int
}

func newQualityCase(t *testing.T, img image.Image, o Options) *qualityCase {
	t.Helper()
	e := newEncoder(nil, img, &o)
	if err := e.extractImageData(); err != nil {
		t.Fatal(err)
	}
	c := &qualityCase{comps: e.numComponents, levels: e.numResolutions() - 1, prec: e.maxPrecision(), width: e.width}
	for _, plane := range e.componentData {
		s := make([]int, len(plane))
		for i := range plane {
			s[i] = int(plane[i])
			plane[i] -= 1 << (c.prec - 1)
		}
		c.source = append(c.source, s)
	}
	if c.color = c.comps >= 3 && !o.DisableColorTransform; c.color {
		e.ictData = make([][]float64, 3)
		for i := range e.componentData[0] {
			r, g, b := float64(e.componentData[0][i]), float64(e.componentData[1][i]), float64(e.componentData[2][i])
			e.ictData[0] = append(e.ictData[0], 0.299*r+0.587*g+0.114*b)
			e.ictData[1] = append(e.ictData[1], -0.16875*r-0.33126*g+0.5*b)
			e.ictData[2] = append(e.ictData[2], 0.5*r-0.41869*g-0.08131*b)
		}
	}
	var err error
	if c.parts, err = e.irreversibleParts(c.levels); err != nil {
		t.Fatal(err)
	}
	return c
}

// chosenSteps is what the encoder settles on for img.
func chosenSteps(t *testing.T, img image.Image, o Options) []codestream.StepSize {
	t.Helper()
	e := newEncoder(nil, img, &o)
	if err := e.extractImageData(); err != nil {
		t.Fatal(err)
	}
	if err := e.preprocess(); err != nil {
		t.Fatal(err)
	}
	return e.qcdSteps
}

// decode quantizes the image with steps, or not at all where they are nil, and
// returns each component as o reconstructs it, before rounding to integers.
func (c *qualityCase) decode(o openjpegReplay, steps []codestream.StepSize) [][]float64 {
	tiles := len(c.parts) / c.comps
	out := make([][]float64, c.comps)
	planes := make([][]float64, len(c.parts))
	for i, p := range c.parts {
		w := p.x1 - p.x0
		coefs := append([]float64(nil), p.coefs...)
		codestream.ForEachSubbandAt(p.x0, p.y0, p.x1, p.y1, c.levels+1, func(sb codestream.SubbandRect) {
			if steps == nil {
				return
			}
			delta := steps[sb.Index].Delta(c.prec + codestream.BandGainLog2(sb.Res, sb.Detail))
			for y := sb.Y0; y < sb.Y0+sb.H; y++ {
				for x := sb.X0; x < sb.X0+sb.W; x++ {
					v := coefs[y*w+x]
					coefs[y*w+x] = 0
					if q := math.Floor(math.Abs(v) / delta); q > 0 {
						coefs[y*w+x] = o.round(math.Copysign((q+0.5)*delta, v))
					}
				}
			}
		})
		o.inverse(coefs, p, c.levels)
		planes[i] = coefs
	}
	for i, p := range c.parts {
		if i%tiles == 0 {
			out[i/tiles] = make([]float64, len(c.source[0]))
		}
		for k, v := range planes[i] {
			if c.color && i < 3*tiles {
				y, cb, cr := planes[i%tiles][k], planes[tiles+i%tiles][k], planes[2*tiles+i%tiles][k]
				switch i / tiles {
				case 0:
					v = o.mulAdd(cr, o.round(1.402), y)
				case 1:
					v = o.mulAdd(cr, -o.round(0.71414), o.mulAdd(cb, -o.round(0.34413), y))
				case 2:
					v = o.mulAdd(cb, o.round(1.772), y)
				}
			}
			w := p.x1 - p.x0
			out[i/tiles][(p.y0+k/w)*c.width+p.x0+k%w] = v + math.Ldexp(1, c.prec-1)
		}
	}
	return out
}

// furthest returns the largest distance of a sample of got from the source,
// once got is cut to the range as a decoder cuts it.
func (c *qualityCase) furthest(got [][]float64) float64 {
	most := 0.0
	for k, plane := range got {
		for i, v := range plane {
			v = min(max(v, 0), math.Ldexp(1, c.prec)-1)
			most = max(most, math.Abs(v-float64(c.source[k][i])))
		}
	}
	return most
}

// checkQuality requires OpenJPEG's decode of what the encoder writes for img to
// be within the limit, and the standard's.
func checkQuality(t *testing.T, name string, img image.Image, o Options) (openjpeg float64) {
	t.Helper()
	c := newQualityCase(t, img, o)
	steps := chosenSteps(t, img, o)
	budget := 0.5 * math.Pow(2, math.Max(float64(c.prec-8)+float64(100-orDefault(o.Quality, 100))/10, 0))
	for _, d := range []struct {
		who string
		how openjpegReplay
	}{{"OpenJPEG", asOpenJPEG}, {"OpenJPEG, fused", asOpenJPEGFused}, {"the standard", asTheStandard}} {
		got := c.furthest(c.decode(d.how, steps))
		if got > budget {
			t.Errorf("%s: a sample decodes %.4f counts from the source by %s, and the limit is %.4f", name, got, d.who, budget)
		}
		if d.who == "OpenJPEG" {
			openjpeg = got
		}
	}
	return openjpeg
}

// qualityFixture is a source in testdata/quality, found by a search for images
// that OpenJPEG decoded past the limit when strayBits was all that was left for
// it (defect 197).
type qualityFixture struct {
	name                   string
	depth, quality, levels int
}

var qualityFixtures = []qualityFixture{
	{"d8-gray-q100-n5", 8, 100, 5}, {"d8-rgb-q100-n5", 8, 100, 5},
	{"d12-gray-q95-n5", 12, 95, 5}, {"d12-rgb-q95-n5", 12, 95, 5},
	{"d12-gray-q100-n5", 12, 100, 5}, {"d12-rgb-q100-n5", 12, 100, 5},
	{"d12-gray-q100-n7", 12, 100, 7}, {"d12-rgb-q100-n7", 12, 100, 7},
	{"d16-gray-q100-n5", 16, 100, 5}, {"d16-rgb-q100-n5", 16, 100, 5},
}

func (f qualityFixture) options() Options {
	return Options{Format: FormatJ2K, NumResolutions: f.levels + 1, Quality: f.quality, Precision: f.depth}
}

// image returns the source, whose PNG has 16 bits a sample with the image's in
// the top of them, as Encode takes them.
func (f qualityFixture) image(t *testing.T) image.Image {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "quality", f.name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if g, ok := m.(*image.Gray16); ok {
		return g
	}
	d := m.Bounds()
	return deepRGB{d.Dx(), d.Dy(), func(x, y, c int) uint16 {
		r, g, b, _ := m.At(x, y).RGBA()
		return uint16([3]uint32{r, g, b}[c])
	}}
}

// TestQualityHoldsForOpenJPEG encodes the images that broke the limit through
// opj_decompress, and requires them to keep it.
func TestQualityHoldsForOpenJPEG(t *testing.T) {
	for _, f := range qualityFixtures {
		o := f.options()
		checkQuality(t, f.name, f.image(t), o)
	}
}

// TestReplayIsOpenJPEGsDecode holds the replay to opj_decompress 2.5.4: to its
// decode, kept in testdata/quality, of two files written before defect 197 was
// fixed, each with a sample past the limit; and where the tool is installed, to
// its decode of every source as it is encoded now. The replay is not rounded,
// so it may be half a count and what float32 leaves from the integer.
func TestReplayIsOpenJPEGsDecode(t *testing.T) {
	// compare returns the largest distance of the raster from the source, and by
	// how much more than rounding it is from the replay.
	compare := func(t *testing.T, name string, c *qualityCase, steps []codestream.StepSize, raster string) (out int, apart float64) {
		t.Helper()
		_, _, chans, _, want := readOracleRaster(t, raster)
		if chans != c.comps || len(want) != c.comps*len(c.source[0]) {
			t.Fatalf("%s: %d samples of %d components", name, len(want), chans)
		}
		near := 0.5 + math.Ldexp(1, c.prec-openjpegFloatBits)
		got := c.decode(asOpenJPEG, steps)
		for i, w := range want {
			v := min(max(got[i%chans][i/chans], 0), math.Ldexp(1, c.prec)-1)
			if math.Abs(v-float64(w)) > near {
				t.Fatalf("%s: sample %d of component %d is %.4f by the replay and %d by opj_decompress", name, i/chans, i%chans, v, w)
			}
			apart = max(apart, math.Abs(v-float64(w))-0.5)
			d := w - c.source[i%chans][i/chans]
			out = max(out, max(d, -d))
		}
		return out, apart
	}

	for _, f := range qualityFixtures[:2] {
		base := filepath.Join("testdata", "quality", f.name+".before")
		cs, err := os.ReadFile(base + ".j2k")
		if err != nil {
			t.Fatal(err)
		}
		at, _ := mainSegment(t, cs, codestream.QCD)
		steps := make([]codestream.StepSize, 3*f.levels+1)
		for i := range steps {
			v := int(cs[at+5+2*i])<<8 | int(cs[at+6+2*i])
			steps[i].Exponent, steps[i].Mantissa = uint8(v>>11), uint16(v&2047)
		}
		c := newQualityCase(t, f.image(t), f.options())
		ext := map[int]string{1: ".pgm", 3: ".ppm"}[c.comps]
		compare(t, f.name+" before the fix", c, steps, base+".opj"+ext)
		if got := c.furthest(c.decode(asOpenJPEG, steps)); got <= 0.5 {
			t.Errorf("%s before the fix: %.4f counts from the source, want more than half", f.name, got)
		}
		if got := c.furthest(c.decode(asTheStandard, steps)); got > 0.5 {
			t.Errorf("%s before the fix: %.4f counts from the source by the standard, want no more than half", f.name, got)
		}
	}

	t.Run("opj_decompress", func(t *testing.T) {
		decompress, err := exec.LookPath("opj_decompress")
		if err != nil {
			t.Skip("opj_decompress is not installed")
		}
		dir := t.TempDir()
		for _, f := range qualityFixtures {
			for _, tile := range []int{0, 33} {
				o := f.options()
				o.TileSize = image.Pt(tile, tile)
				img := f.image(t)
				var cs bytes.Buffer
				if err := Encode(&cs, img, &o); err != nil {
					t.Fatal(err)
				}
				c := newQualityCase(t, img, o)
				name := fmt.Sprintf("%s-%d", f.name, tile)
				in := filepath.Join(dir, name+".j2k")
				out := filepath.Join(dir, name+map[int]string{1: ".pgm", 3: ".ppm"}[c.comps])
				if err := os.WriteFile(in, cs.Bytes(), 0o600); err != nil {
					t.Fatal(err)
				}
				if msg, err := exec.Command(decompress, "-i", in, "-o", out).CombinedOutput(); err != nil {
					t.Fatalf("%s: %v\n%s", name, err, msg)
				}
				// The tool installed is held to the limit and to the replay, and
				// not to a picture: builds of it round differently.
				worst, apart := compare(t, name, c, chosenSteps(t, img, o), out)
				budget := errorBudget(f.quality, f.depth)
				t.Logf("%s: at most %d from the source, of %.2f; %.4f more than rounding from the replay", name, worst, budget, apart)
				// A sample is under the limit before it is rounded, so as written
				// it is at most the largest whole n with n - 0.5 under the limit.
				if worst > int(math.Ceil(budget+0.5))-1 {
					t.Errorf("%s: a sample opj_decompress wrote is %d from the source, and the limit is %.4f", name, worst, budget)
				}
			}
		}
	})
}

// highpassParts returns, for each level of a line of n samples from origin, the
// matrices that take the samples to what the highpass part of the level puts
// into each, and to what the lowpass part it splits puts in.
func highpassParts(n, origin, levels int) (high, low [][][]float64) {
	high, low = make([][][]float64, levels), make([][][]float64, levels)
	for l := range high {
		high[l], low[l] = make([][]float64, n), make([][]float64, n)
		for i := range high[l] {
			high[l][i], low[l][i] = make([]float64, n), make([]float64, n)
		}
	}
	for at := 0; at < n; at++ {
		x := make([]float64, n)
		x[at] = 1
		dwt.DecomposeMultiLevel97Tile(x, n, 1, origin, 0, levels)
		for l := 0; l < levels; l++ {
			from := codestream.CeilShift(origin+n, l+1) - codestream.CeilShift(origin, l+1)
			to := codestream.CeilShift(origin+n, l) - codestream.CeilShift(origin, l)
			h, w := make([]float64, n), make([]float64, n)
			if to > 1 { // one sample is not split
				copy(h[from:to], x[from:to])
			}
			copy(w[:to], x[:to])
			dwt.ReconstructMultiLevel97Tile(h, n, 1, origin, 0, levels)
			dwt.ReconstructMultiLevel97Tile(w, n, 1, origin, 0, levels)
			for i := range h {
				high[l][i][at], low[l][i][at] = h[i], w[i]
			}
		}
	}
	return high, low
}

// constantsWorst returns what the highpass part of an image, counted once for
// each axis, puts into the sample at (sx, sy) of a square tile from each of its
// samples. The image OpenJPEG's constant moves that sample of most is at one
// end of the range where this is positive and at the other where it is not.
func constantsWorst(high, low [][][]float64, sx, sy int) []float64 {
	n := len(high[0])
	row := make([]float64, n*n)
	for l := range high {
		for y := 0; y < n; y++ {
			for x := 0; x < n; x++ {
				row[y*n+x] += low[l][sy][y]*high[l][sx][x] + high[l][sy][y]*low[l][sx][x]
			}
		}
	}
	return row
}

// highpassNorms returns the most that the highpass part of a level, and the
// lowpass part it splits, put into any sample of a line of n from origin, for
// samples no larger than 1.
func highpassNorms(n, origin, level int) (high, low float64) {
	highs, lows := make([]float64, n), make([]float64, n)
	x, h := make([]float64, n), make([]float64, n)
	split := codestream.CeilShift(origin+n, level) - codestream.CeilShift(origin, level)
	whole := codestream.CeilShift(origin+n, level-1) - codestream.CeilShift(origin, level-1)
	for at := 0; at < n; at++ {
		clear(x)
		clear(h)
		x[at] = 1
		dwt.DecomposeMultiLevel97Tile(x, n, 1, origin, 0, level)
		clear(x[whole:])
		if whole > 1 { // one sample is not split
			copy(h[split:whole], x[split:whole])
		}
		dwt.ReconstructMultiLevel97Tile(h, n, 1, origin, 0, level)
		dwt.ReconstructMultiLevel97Tile(x, n, 1, origin, 0, level)
		for i := range h {
			highs[i] += math.Abs(h[i])
			lows[i] += math.Abs(x[i])
		}
	}
	for i := range highs {
		high, low = max(high, highs[i]), max(low, lows[i])
	}
	return high, low
}

// TestHighpassSpreadIsABound computes how large the highpass part of an image
// can be. The transform is linear, so it is the largest sum of magnitudes over
// what a sample takes from the others. In two dimensions a level's part is
// highpass along one axis or the other, HH in both, which is at most twice the
// product of what the highpass part and the part it splits come to along a line.
//
// A sample takes from fewer than 7<<level to either side, and the filters fall
// alike on origins 1<<level apart. So every origin below that, at every length
// to 14<<level, has every case there is at a level. The first three levels are
// done here, and have the most, 7.377 at the third. The fourth and fifth were
// done the same way once (7.358 and 7.281) and the sixth to the ninth on lines
// taken at random (7.256 and less); their worst lines are here.
//
// Under the race detector it is one length in thirteen at each origin of the
// first three levels, and every line of the others. Each is transformed on one
// goroutine, in which the detector has nothing to find; what that build still
// holds is that scratch overwritten at its return takes no line past the bound.
// Every length is done without it.
func TestHighpassSpreadIsABound(t *testing.T) {
	type line struct{ n, origin int }
	lines := map[int][]line{4: {{86, 5}, {50, 5}}, 5: {{173, 11}, {104, 0}}, 6: {{776, 40}, {681, 17}}}
	for level := 1; level <= 3; level++ {
		for origin := 0; origin < 1<<level; origin++ {
			for n := 1; n <= 14<<level; n++ {
				if underRaceDetector && (n+origin)%13 != 1 {
					continue
				}
				lines[level] = append(lines[level], line{n, origin})
			}
		}
	}
	sum := 0.0
	for level := 1; level <= 6; level++ {
		high, low := 0.0, 0.0
		for _, l := range lines[level] {
			h, w := highpassNorms(l.n, l.origin, level)
			high, low = max(high, h), max(low, w)
		}
		t.Logf("level %d: highpass %.4f, the part it splits %.4f, twice the product %.4f", level, high, low, 2*high*low)
		if 2*high*low > highpassSpread {
			t.Errorf("level %d: the highpass part is up to %.4f times the largest sample, and highpassSpread is %d", level, 2*high*low, highpassSpread)
		}
		// openjpegMost is to be no less than the levels come to together.
		sum += 2 * high * low
		if got, want := openjpegMost(level, 16), 32768*sum*(1-openjpegHighpass); got < want {
			t.Errorf("%d levels: openjpegMost is %.4f counts, and the constant can move a sample by %.4f", level, got, want)
		}
		if level > boundLevels && !math.IsInf(openjpegMost(level, 16), 1) {
			t.Errorf("%d levels: openjpegMost is %.4f, and nothing is proven there", level, openjpegMost(level, 16))
		}
	}
}

// TestConstantMovesColorsAsItMovesPlanes holds what the constant does to red,
// green and blue through the color transform to what it does to each as a gray
// image, which is why openjpegRoom has no gain for color. They differ by the
// constant's share of colorMismatch.
func TestConstantMovesColorsAsItMovesPlanes(t *testing.T) {
	r := rand.New(rand.NewSource(5))
	noise := make([]uint16, 3*33*33)
	for i := range noise {
		noise[i] = uint16(r.Intn(2) * 65535)
	}
	color := deepRGB{33, 33, func(x, y, c int) uint16 { return noise[3*(y*33+x)+c] }}
	o := Options{Format: FormatJ2K, NumResolutions: 5, Precision: 16}
	moved := func(img image.Image) [][]float64 {
		c := newQualityCase(t, img, o)
		with, without := c.decode(asOpenJPEGUnrounded, nil), c.decode(asTheStandard, nil)
		for k := range with {
			for i := range with[k] {
				with[k][i] -= without[k][i]
			}
		}
		return with
	}
	together := moved(color)
	most := 0.0
	for k := range together {
		g := image.NewGray16(image.Rect(0, 0, 33, 33))
		for i := 0; i < 33*33; i++ {
			g.Pix[2*i], g.Pix[2*i+1] = uint8(noise[3*i+k]>>8), uint8(noise[3*i+k])
		}
		for i, v := range moved(g)[0] {
			most = max(most, math.Abs(v))
			if math.Abs(v-together[k][i]) > 0.001 {
				t.Fatalf("sample %d of component %d moves by %.4f in color and %.4f alone", i, k, together[k][i], v)
			}
		}
	}
	if most < 1 {
		t.Errorf("the most a sample moves is %.4f counts, too little to compare", most)
	}
}

// TestColorMismatchIsABound multiplies the two color matrices out.
func TestColorMismatchIsABound(t *testing.T) {
	forward := [3][3]float64{{0.299, 0.587, 0.114}, {-0.16875, -0.33126, 0.5}, {0.5, -0.41869, -0.08131}}
	inverse := [3][3]float64{{1, 0, 1.402}, {1, -0.34413, -0.71414}, {1, 1.772, 0}}
	most := 0.0
	for i := range inverse {
		sum := 0.0
		for j := range forward {
			v := 0.0
			if i == j {
				v = -1
			}
			for k := range forward {
				v += inverse[i][k] * forward[k][j]
			}
			sum += math.Abs(v)
		}
		most = max(most, sum/2) // the samples are taken about the middle of the range
	}
	if most > colorMismatch || most < 0.99*colorMismatch {
		t.Errorf("the matrices miss each other by up to %.4g of the range, and colorMismatch is %.4g", most, colorMismatch)
	}
}

// worstImage is the image of one or three equal components that OpenJPEG's
// constant moves the sample at (sx, sy) of its last tile most, with noise of
// amp of the range taken off the ends.
func worstImage(r *rand.Rand, n, tile, levels, comps int, amp float64) image.Image {
	last := (n - 1) / tile * tile
	high, low := highpassParts(n-last, last, levels)
	row := constantsWorst(high, low, n-last-1, n-last-1)
	planes := make([][]uint16, comps)
	for c := range planes {
		planes[c] = make([]uint16, n*n)
		for i := range planes[c] {
			x, y := i%n%tile%(n-last), i/n%tile%(n-last)
			v := r.Float64() * amp
			if row[y*(n-last)+x] > 0 {
				v = 1 - v
			}
			planes[c][i] = uint16(v * 65535)
		}
	}
	if comps == 1 {
		g := image.NewGray16(image.Rect(0, 0, n, n))
		for i, v := range planes[0] {
			g.Pix[2*i], g.Pix[2*i+1] = uint8(v>>8), uint8(v)
		}
		return g
	}
	return deepRGB{n, n, func(x, y, c int) uint16 { return planes[c][y*n+x] }}
}

// TestOpenJPEGsFloatsStayInTheirRoom measures how far 32-bit arithmetic takes
// OpenJPEG's decode from the same decode in 64 bits, with and without fused
// operations, on noise and on the images its constant moves most. The most
// found has to be within a quarter of what openjpegFloatBits leaves.
//
// Under the race detector it is one image in seven, of one component and of
// three and of each amount of noise among them, with and without fused
// operations. The steps are chosen on several goroutines in the same way for
// each; what that build still holds is that they share nothing unguarded, and
// that pooled buffers overwritten at their return take no sample past the room.
// Every image is decoded without it.
func TestOpenJPEGsFloatsStayInTheirRoom(t *testing.T) {
	r := rand.New(rand.NewSource(197))
	most := 0.0
	tried := 0
	for levels := 1; levels <= 8; levels++ {
		for _, comps := range []int{1, 3} {
			for _, amp := range []float64{0, 0.01, 1} {
				if tried++; underRaceDetector && tried%7 != 1 {
					continue
				}
				o := Options{Format: FormatJ2K, NumResolutions: levels + 1, Precision: 16}
				img := worstImage(r, 64, 64, levels, comps, amp)
				c := newQualityCase(t, img, o)
				steps := chosenSteps(t, img, o)
				exact := c.decode(asOpenJPEGUnrounded, steps)
				for _, how := range []openjpegReplay{asOpenJPEG, asOpenJPEGFused} {
					for k, plane := range c.decode(how, steps) {
						for i, v := range plane {
							most = max(most, math.Abs(v-exact[k][i]))
						}
					}
				}
			}
		}
	}
	room := math.Ldexp(1, 16-openjpegFloatBits)
	t.Logf("at most %.4f counts of 65535, of %.4f left for it", most, room)
	if most > room/4 {
		t.Errorf("32-bit arithmetic is up to %.4f counts of 65535 out, and a quarter of the room for it is %.4f", most, room/4)
	}
}

// TestReplayIsLeftOutOnlyWhereItCannotMatter takes the steps the encoder tries,
// from the largest down, and requires the meter to say the same of each as one
// that replays OpenJPEG's constant on every block, and the encoder to choose the
// first both let through. Some blocks have to be left out, and some replayed.
func TestReplayIsLeftOutOnlyWhereItCannotMatter(t *testing.T) {
	type try struct {
		name string
		img  image.Image
		o    Options
	}
	var tries []try
	for _, f := range qualityFixtures {
		tries = append(tries, try{f.name, f.image(t), f.options()})
	}
	r := rand.New(rand.NewSource(6))
	for i, q := range []int{100, 97, 90, 75, 50, 30, 10, 1} {
		for _, depth := range []int{4, 8, 12, 16} {
			levels := 1 + (i+depth/4)%6
			tile := []int{0, 33}[i%2]
			o := Options{Format: FormatJ2K, NumResolutions: levels + 1, Quality: q, Precision: depth, TileSize: image.Pt(tile, tile)}
			name := fmt.Sprintf("%d bits, Quality %d, %d levels, tiles %d", depth, q, levels, tile)
			tries = append(tries, try{name, worstImage(r, 96, orDefault(tile, 96), levels, 1+2*(i/2%2), []float64{0.02, 1}[depth/8%2]), o})
		}
	}
	left, replayed := 0, 0
	for i, c := range tries {
		if underRaceDetector && i%7 != 0 {
			continue
		}
		q := newQualityCase(t, c.img, c.o)
		numRes, budget := q.levels+1, errorBudget(c.o.Quality, q.prec)
		limit := budget - math.Ldexp(1, q.prec-strayBits)
		meter := func() *errorMeter {
			m := newErrorMeter(q.parts, q.comps, q.color, numRes, q.prec)
			m.holdOpenJPEG(budget - openjpegRoom(budget, q.levels, q.prec, q.color))
			return m
		}
		m, always := meter(), meter()
		always.constantMost = math.Inf(1)
		top := searchTop
		if q.color {
			top = searchTopColor
		}
		for down := 0; ; down++ {
			steps := packStepSizes(balancedStepSizes(top*budgetBelow(c.o.Quality, q.prec, down), numRes), numRes, q.prec)
			got, want := m.over(steps, limit), always.over(steps, limit)
			if got != want {
				t.Fatalf("%s: grid point %d is over: %v, and %v where every block is replayed", c.name, down, got, want)
			}
			if !got {
				if chosen := chosenSteps(t, c.img, c.o); chosen[0] != steps[0] {
					t.Errorf("%s: the encoder chose %v, and grid point %d is the first within the limits, %v", c.name, chosen[0], down, steps[0])
				}
				break
			}
			if down == 200 {
				t.Fatalf("%s: no steps are within the limits", c.name)
			}
		}
		for _, b := range m.blocks {
			if b.replayed {
				replayed++
			} else {
				left++
			}
		}
	}
	if left == 0 || replayed == 0 {
		t.Errorf("%d blocks were left out and %d replayed, want some of each", left, replayed)
	}
}

// TestOpenJPEGsRoomIsLeft holds openjpegRoom to its three terms, and OpenJPEG's
// decode of an image, in 64 bits, to the limit less the room for its 32-bit
// arithmetic. The image was found by a search with the room left out: the steps
// chosen without it put a sample 127.99 counts from the source, of 128.
func TestOpenJPEGsRoomIsLeft(t *testing.T) {
	const budget, levels, prec = 128.0, 4, 16
	gray := math.Ldexp(1, prec-openjpegFloatBits) + budget*highpassSpread*levels*(1-13318.0/8192*1.230174104914001/2)
	for _, c := range []struct {
		color bool
		want  float64
	}{{false, gray}, {true, gray + colorMismatch*65536}} {
		if got := openjpegRoom(budget, levels, prec, c.color); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("openjpegRoom, color %v: %.6f, want %.6f", c.color, got, c.want)
		}
	}

	f := qualityFixture{"d16-gray-q100-n5-room", 16, 100, 5}
	c, steps := newQualityCase(t, f.image(t), f.options()), chosenSteps(t, f.image(t), f.options())
	if got, want := c.furthest(c.decode(asOpenJPEGUnrounded, steps)), budget-math.Ldexp(1, prec-openjpegFloatBits); got > want {
		t.Errorf("OpenJPEG's decode is %.4f counts from the source before its arithmetic, want no more than %.4f", got, want)
	}
}

// TestQualityHoldsForOpenJPEGAtEveryLevel holds the image the constant moves
// most to the limit, for each number of levels and each layout of tiles, of odd
// sizes among them, so that a tile starts on an odd row and column.
func TestQualityHoldsForOpenJPEGAtEveryLevel(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	tried := 0
	for levels := 1; levels <= 8; levels++ {
		for _, tile := range []int{64, 33, 32, 21} {
			for _, comps := range []int{1, 3} {
				for _, depth := range []int{8, 12, 16} {
					if tried++; underRaceDetector && tried%11 != 1 {
						continue
					}
					o := Options{Format: FormatJ2K, NumResolutions: levels + 1, Precision: depth,
						TileSize: image.Pt(tile, tile), Quality: []int{100, 95, 60}[tried%3]}
					checkQuality(t, fmt.Sprintf("%d levels, tiles of %d, %d components, %d bits, Quality %d", levels, tile, comps, depth, o.Quality),
						worstImage(r, 64, tile, levels, comps, 0.02), o)
				}
			}
		}
	}
}

// TestQualityHoldsForOpenJPEGOnSmallImages is the same for images and tiles of
// one to a few samples a side, at every number of levels and every depth Encode
// takes.
func TestQualityHoldsForOpenJPEGOnSmallImages(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	tried := 0
	for _, size := range []image.Point{{X: 1, Y: 1}, {X: 1, Y: 7}, {X: 2, Y: 1}, {X: 3, Y: 2}, {X: 5, Y: 5}, {X: 9, Y: 4}} {
		for _, tile := range []image.Point{{}, {X: 1, Y: 1}, {X: 1, Y: 3}, {X: 3, Y: 1}, {X: 3, Y: 3}} {
			for levels := 0; levels <= 32; levels++ {
				if tried++; underRaceDetector && tried%11 != 1 {
					continue
				}
				depth := 1 + tried%16
				var img image.Image
				noise := make([]uint16, 3*size.X*size.Y)
				for i := range noise {
					noise[i] = [3]uint16{0, 65535, uint16(r.Intn(65536))}[r.Intn(3)]
				}
				if tried%2 == 0 {
					g := image.NewGray16(image.Rect(0, 0, size.X, size.Y))
					for i := 0; i < size.X*size.Y; i++ {
						g.Pix[2*i], g.Pix[2*i+1] = uint8(noise[i]>>8), uint8(noise[i])
					}
					img = g
				} else {
					img = deepRGB{size.X, size.Y, func(x, y, c int) uint16 { return noise[3*(y*size.X+x)+c] }}
				}
				checkQuality(t, fmt.Sprintf("%v in tiles of %v, %d levels, %d bits", size, tile, levels, depth), img,
					Options{Format: FormatJ2K, NumResolutions: levels + 1, Precision: depth, TileSize: tile})
			}
		}
	}
}

// TestMeterMovesSamplesAsOpenJPEG holds what the encoder's meter says the
// constant does to each sample to the difference of two whole inverses, one with
// it and one without.
func TestMeterMovesSamplesAsOpenJPEG(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	for _, size := range []int{1, 2, 3, 9, 70} {
		for _, tile := range []int{1, 3, 33, 70} {
			for _, levels := range []int{1, 2, 5, 9} {
				for _, comps := range []int{1, 3} {
					if size/tile > 9 {
						continue
					}
					tile := min(tile, size)
					o := Options{Format: FormatJ2K, NumResolutions: levels + 1, Precision: 16, TileSize: image.Pt(tile, tile)}
					c := newQualityCase(t, worstImage(r, size, tile, levels, comps, 1), o)
					with, without := c.decode(asOpenJPEGUnrounded, nil), c.decode(asTheStandard, nil)
					m := newErrorMeter(c.parts, c.comps, c.color, levels+1, c.prec)
					m.holdOpenJPEG(0)
					for i := range m.blocks {
						m.replayOpenJPEG(&m.blocks[i], 1) // nothing is small enough to leave out
					}
					tiles, seen := len(c.parts)/c.comps, 0
					for _, b := range m.blocks {
						w := b.r.X1 - b.r.X0
						for i, plane := range b.moved.planes[:b.n] {
							for k, v := range plane {
								comp, at := b.parts[i]/tiles, (b.r.Y0+k/w)*size+b.r.X0+k%w
								seen++
								if want := with[comp][at] - without[comp][at]; math.Abs(v-want) > 1e-6 {
									t.Fatalf("%d square, tiles of %d, %d levels: sample %d of component %d moves by %g, want %g", size, tile, levels, at, comp, v, want)
								}
							}
						}
					}
					if seen != comps*size*size {
						t.Fatalf("%d square, tiles of %d: %d samples seen", size, tile, seen)
					}
				}
			}
		}
	}
}
