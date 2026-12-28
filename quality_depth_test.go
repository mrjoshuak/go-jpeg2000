package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Quality under 8 bits. The difference it allows falls with the depth until it
// is half a count, which the decoder's rounding takes away, and no further
// (defect 132). qualityAllows writes the budget out, so nothing here takes it
// from errorBudget.

// shallowKinds are the images the tests below take down to fewer bits: one
// component, three with the color transform and four with it, from 8 bits and
// from 16.
var shallowKinds = []string{"gray8", "gray16", "rgb8", "rgba16"}

// shallowImage is lossyTestImage with its samples as a file of depth bits
// holds them, which is Options.Precision's shift.
func shallowImage(kind string, w, h, depth int) (image.Image, [][]int) {
	img, planes, prec := lossyTestImage(kind, w, h)
	for _, plane := range planes {
		for i := range plane {
			plane[i] >>= prec - depth
		}
	}
	return img, planes
}

// shallowLayout is o for an image of comps components at depth bits, and false
// for a subsampled layout of an image too small in components to have one.
func shallowLayout(o Options, comps, depth int) (Options, bool) {
	o.Precision = depth
	if o.ComponentSubsampling != nil {
		if comps < 3 {
			return o, false
		}
		o.ComponentSubsampling = o.ComponentSubsampling[:comps]
	}
	return o, true
}

// TestErrorBudgetStopsAtHalfACount holds the budget at every depth and quality
// to that of 8 bits in proportion, to the last bit, or to half a count where
// that is less.
func TestErrorBudgetStopsAtHalfACount(t *testing.T) {
	for depth := 1; depth <= 16; depth++ {
		for q := 0; q <= 100; q++ {
			points := 100 - orDefault(q, 100)
			want := max(0.5, math.Ldexp(tenthPowers[points%10], points/10+depth-9))
			if got := errorBudget(q, depth); got != want {
				t.Errorf("errorBudget(%d, %d) = %v, want %v", q, depth, got, want)
			}
		}
	}
}

// TestNoSampleUnder8BitsIsFurtherThanQualityAllows is
// TestNoSampleIsFurtherThanQualityAllows at 1 to 7 bits. Where the difference
// allowed is half a count the image has to come back exactly.
func TestNoSampleUnder8BitsIsFurtherThanQualityAllows(t *testing.T) {
	tried := 0
	for depth := 1; depth < 8; depth++ {
		for _, kind := range shallowKinds {
			img, planes := shallowImage(kind, 53, 41, depth)
			// A third of the layouts at each depth, and all of them in three.
			for i, layout := range qualityLayouts {
				o, ok := shallowLayout(layout, len(planes), depth)
				if !ok || i%3 != depth%3 {
					continue
				}
				exact := 100 - 10*(8-depth)
				for _, q := range []int{100, exact, exact - 1, exact - 15, 1} {
					// Under the race detector, one encode in ten.
					if tried++; underRaceDetector && tried%10 != 1 {
						continue
					}
					o.Quality = q
					if worst, _ := worstSampleError(t, img, planes, o); worst > qualityAllows(q, depth) {
						t.Errorf("%d bits, %s: a sample is %d counts out, and %d is allowed",
							depth, layoutName(kind, o), worst, qualityAllows(q, depth))
					}
				}
			}
		}
	}
}

// TestUnder8BitsNoBytesBuyLessThanHalfACount requires one file from every
// quality at which the difference allowed would be half a count or less: 90 to
// 100 at 7 bits, 30 to 100 at 1. The quality below the last of them has to give
// another, so the budget does not stop short of where it should.
func TestUnder8BitsNoBytesBuyLessThanHalfACount(t *testing.T) {
	tried := 0
	for depth := 1; depth < 8; depth++ {
		for _, kind := range shallowKinds {
			img, planes := shallowImage(kind, 97, 61, depth)
			for _, layout := range []Options{
				{NumResolutions: 6}, {NumResolutions: 6, HighThroughput: true},
				{NumResolutions: 3, TileSize: image.Pt(19, 19)},
				{NumResolutions: 3, ComponentSubsampling: []image.Point{{X: 1, Y: 1}, {X: 2, Y: 2}, {X: 2, Y: 1}, {X: 1, Y: 1}}},
			} {
				o, ok := shallowLayout(layout, len(planes), depth)
				if !ok {
					continue
				}
				// Under the race detector, one layout in five.
				if tried++; underRaceDetector && tried%5 != 1 {
					continue
				}
				o.Format = FormatJ2K
				encode := func(q int) []byte {
					o.Quality = q
					var buf bytes.Buffer
					if err := Encode(&buf, img, &o); err != nil {
						t.Fatal(err)
					}
					return buf.Bytes()
				}
				last := 100 - 10*(8-depth)
				want := encode(last)
				for _, q := range []int{0, 100, 99, (100 + last) / 2, last + 1} {
					if got := encode(q); !bytes.Equal(got, want) {
						t.Errorf("%d bits, %s: %d bytes, and a different file of %d at quality %d, which is exact too",
							depth, layoutName(kind, o), len(got), len(want), last)
					}
				}
				if bytes.Equal(encode(last-10), want) {
					t.Errorf("%d bits, %s: the file is that of quality %d, and twice the difference is allowed",
						depth, layoutName(kind, o), last)
				}
			}
		}
	}
}

// TestFilesUnder8BitsDoNotGrowAsQualityFalls is
// TestFilesDoNotGrowAsQualityFalls at 1 to 7 bits.
func TestFilesUnder8BitsDoNotGrowAsQualityFalls(t *testing.T) {
	for depth := 1; depth < 8; depth++ {
		for _, kind := range []string{"gray8", "rgba16"} {
			img, planes := shallowImage(kind, 64, 48, depth)
			for _, layout := range []Options{{NumResolutions: 6}, {NumResolutions: 3, HighThroughput: true, TileSize: image.Pt(19, 19)}} {
				o, _ := shallowLayout(layout, len(planes), depth)
				o.Format = FormatJ2K
				size := 0
				// The qualities above the first here give the same file: see
				// TestUnder8BitsNoBytesBuyLessThanHalfACount.
				for q := 101 - 10*(8-depth); q >= 1; q-- {
					// Under the race detector, every seventh.
					if underRaceDetector && q%7 != 1 {
						continue
					}
					o.Quality = q
					var buf bytes.Buffer
					if err := Encode(&buf, img, &o); err != nil {
						t.Fatal(err)
					}
					if size > 0 && buf.Len() > size+qualityRise {
						t.Errorf("%d bits, %s: %d bytes, and %d at the quality above", depth, layoutName(kind, o), buf.Len(), size)
					}
					size = buf.Len()
				}
			}
		}
	}
}

// TestOpenJPEGFindsNoSampleUnder8BitsFurtherThanQualityAllows has
// opj_decompress read files of 1 to 7 bits, Part 1 and HT, at the quality where
// the difference allowed comes down to half a count, above it and below it, and
// holds what it returns to what the first test above holds our decode to. The
// layouts take turns, so that each depth and kind has several and each layout
// several depths.
func TestOpenJPEGFindsNoSampleUnder8BitsFurtherThanQualityAllows(t *testing.T) {
	tool := openJPEG(t)
	turn := 0
	for depth := 1; depth < 8; depth++ {
		for _, kind := range shallowKinds {
			img, planes := shallowImage(kind, 53, 41, depth)
			exact := 100 - 10*(8-depth)
			for _, q := range []int{100, exact, exact - 5, exact - 25} {
				o, ok := shallowLayout(qualityLayouts[turn%len(qualityLayouts)], len(planes), depth)
				for turn += 5; !ok; turn += 5 {
					o, ok = shallowLayout(qualityLayouts[turn%len(qualityLayouts)], len(planes), depth)
				}
				o.Quality = q
				var buf bytes.Buffer
				if err := Encode(&buf, img, &o); err != nil {
					t.Fatal(err)
				}
				for c, got := range opjPlanes(t, tool, buf.Bytes(), len(planes)) {
					want := subsampledPlane(planes[c], 53, 41, o, c)
					if len(got) != len(want) {
						t.Fatalf("%d bits, %s: opj_decompress returns %d samples of component %d, want %d",
							depth, layoutName(kind, o), len(got), c, len(want))
					}
					if worst := farthestCount(got, want); worst > qualityAllows(q, depth) {
						t.Errorf("%d bits, %s: opj_decompress returns a sample of component %d that is %d counts out, and %d is allowed",
							depth, layoutName(kind, o), c, worst, qualityAllows(q, depth))
					}
				}
			}
		}
	}
}

// subsampledPlane is the samples of plane that component c has in a file
// written with o.
func subsampledPlane(plane []int, w, h int, o Options, c int) []int {
	if o.ComponentSubsampling == nil {
		return plane
	}
	var out []int
	for y := 0; y < h; y += o.ComponentSubsampling[c].Y {
		for x := 0; x < w; x += o.ComponentSubsampling[c].X {
			out = append(out, plane[y*w+x])
		}
	}
	return out
}

// farthestCount is the largest difference between two planes of one length.
func farthestCount(got []int32, want []int) int {
	most := 0
	for i, v := range got {
		d := int(v) - want[i]
		most = max(most, d, -d)
	}
	return most
}

// TestOpenJPHFindsNoSampleUnder8BitsFurtherThanQualityAllows is the same of
// ojph_expand, for gray HT files.
func TestOpenJPHFindsNoSampleUnder8BitsFurtherThanQualityAllows(t *testing.T) {
	expand, err := exec.LookPath("ojph_expand")
	if err != nil {
		t.Skip("ojph_expand is not on PATH")
	}
	const w, h = 53, 41
	dir := t.TempDir()
	for depth := 1; depth < 8; depth++ {
		img, planes := shallowImage("gray8", w, h, depth)
		exact := 100 - 10*(8-depth)
		for _, c := range []struct {
			o        Options
			lossless bool
		}{
			{Options{Lossless: true}, true}, // the control
			{Options{Quality: 100}, false}, {Options{Quality: exact}, false},
			{Options{Quality: exact - 5}, false}, {Options{Quality: exact - 25, TileSize: image.Pt(19, 19)}, false},
		} {
			o := c.o
			o.Format, o.HighThroughput, o.NumResolutions, o.Precision = FormatJ2K, true, 4, depth
			var buf bytes.Buffer
			if err := Encode(&buf, img, &o); err != nil {
				t.Fatal(err)
			}
			in := filepath.Join(dir, fmt.Sprintf("%d-%d-%v.j2c", depth, o.Quality, c.lossless))
			if err := os.WriteFile(in, buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			if text, err := exec.Command(expand, "-i", in, "-o", in+".pgm").CombinedOutput(); err != nil {
				t.Fatalf("%d bits: ojph_expand: %v\n%s", depth, err, text)
			}
			gw, gh, _, maxv, got := readOracleRaster(t, in+".pgm")
			if gw != w || gh != h || maxv != 1<<depth-1 {
				t.Fatalf("%d bits: ojph_expand returns %dx%d to %d", depth, gw, gh, maxv)
			}
			allowed := 0
			if !c.lossless {
				allowed = qualityAllows(o.Quality, depth)
			}
			most := 0
			for i, v := range got {
				d := v - planes[0][i]
				most = max(most, d, -d)
			}
			if most > allowed {
				t.Errorf("%d bits, %s: ojph_expand returns a sample %d counts out, and %d is allowed",
					depth, layoutName("gray8", o), most, allowed)
			}
		}
	}
}
