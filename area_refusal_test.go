package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"strings"
	"testing"
)

// areaPlanes is an image as its planes, whichever type a decode returns.
type areaPlanes struct {
	w, h   int
	planes [][]float64
}

func planesOfImage(img image.Image) areaPlanes {
	b := img.Bounds()
	p := areaPlanes{w: b.Dx(), h: b.Dy(), planes: make([][]float64, 4)}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			for c, v := range []uint32{r, g, bl, a} {
				p.planes[c] = append(p.planes[c], float64(v))
			}
		}
	}
	return p
}

func planesOf[T float32 | uint16 | int16](w, h int, comps [][]T) areaPlanes {
	p := areaPlanes{w: w, h: h}
	for _, comp := range comps {
		plane := make([]float64, len(comp))
		for i, v := range comp {
			plane[i] = float64(v)
		}
		p.planes = append(p.planes, plane)
	}
	return p
}

// areaEntry is a decode that takes an area. A panic is returned as an error
// that says so, so that one does not hide the rest.
type areaEntry struct {
	name string
	run  func(cs []byte, cfg *Config) (areaPlanes, error)
}

func (e areaEntry) decode(cs []byte, cfg *Config) (p areaPlanes, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("PANIC: %v", r)
		}
	}()
	return e.run(cs, cfg)
}

var (
	areaImage = areaEntry{"DecodeConfig", func(cs []byte, cfg *Config) (areaPlanes, error) {
		img, err := DecodeConfig(bytes.NewReader(cs), cfg)
		if err != nil {
			return areaPlanes{}, err
		}
		return planesOfImage(img), nil
	}}
	areaCost = areaEntry{"DecodeConfigCost", func(cs []byte, cfg *Config) (areaPlanes, error) {
		img, _, err := DecodeConfigCost(bytes.NewReader(cs), cfg)
		if err != nil {
			return areaPlanes{}, err
		}
		return planesOfImage(img), nil
	}}
	areaFloat = areaEntry{"DecodeFloatConfig", func(cs []byte, cfg *Config) (areaPlanes, error) {
		img, err := DecodeFloatConfig(bytes.NewReader(cs), cfg)
		if err != nil {
			return areaPlanes{}, err
		}
		return planesOf(img.Width, img.Height, img.Components), nil
	}}
	areaHalf = areaEntry{"DecodeHalfConfig", func(cs []byte, cfg *Config) (areaPlanes, error) {
		img, err := DecodeHalfConfig(bytes.NewReader(cs), cfg)
		if err != nil {
			return areaPlanes{}, err
		}
		return planesOf(img.Width, img.Height, img.Components), nil
	}}
	areaInt16 = areaEntry{"DecodeInt16Config", func(cs []byte, cfg *Config) (areaPlanes, error) {
		img, err := DecodeInt16Config(bytes.NewReader(cs), cfg)
		if err != nil {
			return areaPlanes{}, err
		}
		return planesOf(img.Width, img.Height, img.Components), nil
	}}
)

// areaFile is a file with the entry points that read it. The image is w by h
// with its corner at (ox, oy) of the reference grid.
type areaFile struct {
	name                 string
	cs                   []byte
	w, h, ox, oy, levels int
	entries              []areaEntry
}

// areaFiles are a 16x16 image of each kind, whole and in tiles, and files of
// OpenJPEG's and OpenJPH's: two whose image is not at the origin, one in
// tiles, one of which has no row a level down, a JP2 file with a palette, and
// one with subsampled components (testdata/README).
func areaFiles(t *testing.T) []areaFile {
	t.Helper()
	const n = 16
	gray, color := image.NewGray(image.Rect(0, 0, n, n)), image.NewNRGBA(image.Rect(0, 0, n, n))
	ints, half, float := make([]int16, n*n), make([]uint16, n*n), make([]float32, n*n)
	for i := 0; i < n*n; i++ {
		gray.Pix[i] = uint8(i * 37)
		color.Pix[4*i], color.Pix[4*i+1], color.Pix[4*i+2], color.Pix[4*i+3] = uint8(i), uint8(i*7), uint8(i*31), 255
		ints[i], half[i], float[i] = int16(i*201-20000), uint16(0x3000+i*13), float32(math.Sin(float64(i)))
	}
	var files []areaFile
	for _, o := range []Options{{}, {TileSize: image.Pt(5, 7)}, {HighThroughput: true}, {HighThroughput: true, TileSize: image.Pt(9, 11)}} {
		add := func(kind string, encode func(b *bytes.Buffer, o *Options) error, entries ...areaEntry) {
			o := o
			o.Lossless, o.NumResolutions = true, 4
			if kind != "RGBA in JP2" {
				o.Format = FormatJ2K
			} else {
				o.Format = FormatJP2
			}
			var buf bytes.Buffer
			if err := encode(&buf, &o); err != nil {
				t.Fatal(err)
			}
			m, err := DecodeMetadata(bytes.NewReader(buf.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, areaFile{fmt.Sprintf("%s, HT %v, tiles %v", kind, o.HighThroughput, o.TileSize),
				buf.Bytes(), n, n, 0, 0, m.NumResolutions - 1, entries})
		}
		add("gray", func(b *bytes.Buffer, o *Options) error { return Encode(b, gray, o) }, areaImage, areaCost, areaFloat)
		add("RGBA in JP2", func(b *bytes.Buffer, o *Options) error { return Encode(b, color, o) }, areaImage)
		add("int16", func(b *bytes.Buffer, o *Options) error {
			return EncodeInt16(b, &Int16Image{Width: n, Height: n, Components: [][]int16{ints}}, o)
		}, areaInt16)
		add("half", func(b *bytes.Buffer, o *Options) error {
			return EncodeHalf(b, &HalfImage{Width: n, Height: n, Components: [][]uint16{half}}, o)
		}, areaHalf)
		add("float", func(b *bytes.Buffer, o *Options) error {
			return EncodeFloat(b, &FloatImage{Width: n, Height: n, Components: [][]float32{float}}, o)
		}, areaFloat)
	}
	return append(files,
		areaFile{"reduce-offset.j2k", readOracle(t, "reduce-offset.j2k"), 45, 35, 7, 5, 2, []areaEntry{areaImage, areaFloat}},
		areaFile{"reduce-empty-tile.j2k", readOracle(t, "reduce-empty-tile.j2k"), 45, 35, 0, 1, 2, []areaEntry{areaImage, areaFloat}},
		areaFile{"pclr.jp2", readOracle(t, "pclr.jp2"), 24, 16, 0, 0, 2, []areaEntry{areaImage}},
		areaFile{"rpcl-subsampled.j2k", readOracle(t, "rpcl-subsampled.j2k"), 64, 16, 0, 0, 1, []areaEntry{areaFloat}},
	)
}

// refusesArea reports whether err is the refusal of an area, naming what was
// asked for.
func refusesArea(err error, a image.Rectangle, reduce int) bool {
	return err != nil && strings.Contains(err.Error(), fmt.Sprintf(
		"is in Config.DecodeArea (%d,%d)-(%d,%d) with Config.ReduceResolution %d", a.Min.X, a.Min.Y, a.Max.X, a.Max.Y, reduce))
}

// TestEveryOneSampleAreaIsDecodedOrRefused asks for each single sample of small
// images as the area, at every reduction each file allows, through every decode
// that takes an area. r levels down a resolution has its samples where the
// reference grid has multiples of 2^r (ISO/IEC 15444-1 Equation B-14), so an
// area on one returns that sample of the full decode at the reduction, and any
// other is refused. The image decodes panicked for those.
func TestEveryOneSampleAreaIsDecodedOrRefused(t *testing.T) {
	refused, decoded := map[int]int{}, 0
	for fileNo, f := range areaFiles(t) {
		for _, e := range f.entries {
			for reduce := 0; reduce <= f.levels; reduce++ {
				full, err := e.decode(f.cs, &Config{ReduceResolution: reduce})
				if err != nil {
					t.Fatalf("%s, %s, %d down: %v", f.name, e.name, reduce, err)
				}
				step := 1 << uint(reduce)
				up := func(v int) int { return (v + step - 1) / step }
				bad := 0
				for i := 0; i < f.w*f.h && bad < 3; i++ {
					// Under the race detector, one sample in 61: a decode is one
					// goroutine, and the detector has nothing to find in more.
					if underRaceDetector && i%61 != 0 {
						continue
					}
					x, y := i%f.w, i/f.w
					area := image.Rect(x, y, x+1, y+1)
					got, err := e.decode(f.cs, &Config{ReduceResolution: reduce, DecodeArea: &area})
					at := fmt.Sprintf("%s, %s, %d down, the sample at (%d,%d)", f.name, e.name, reduce, x, y)
					if (f.ox+x)%step != 0 || (f.oy+y)%step != 0 {
						if fileNo == 0 && e.name == "DecodeConfig" {
							refused[reduce]++
						}
						if !refusesArea(err, area, reduce) {
							t.Errorf("%s: %dx%d and %v; no sample is there, and the area is to be refused by name", at, got.w, got.h, err)
							bad++
						}
						continue
					}
					if err != nil || got.w != 1 || got.h != 1 {
						t.Errorf("%s: %dx%d and %v, want one sample", at, got.w, got.h, err)
						bad++
						continue
					}
					decoded++
					j := ((f.oy+y)/step-up(f.oy))*full.w + (f.ox+x)/step - up(f.ox)
					for c := range full.planes {
						if got.planes[c][0] != full.planes[c][j] {
							t.Errorf("%s: component %d is %v, and %v in the full decode", at, c, got.planes[c][0], full.planes[c][j])
							bad++
						}
					}
				}
			}
		}
	}
	// The counts of the 16x16 image that panicked, from the audit that found it.
	if !underRaceDetector && (refused[1] != 192 || refused[2] != 240 || refused[3] != 252) {
		t.Errorf("of the 256 areas of the 16x16 image %v were refused at each reduction; want 192, 240 and 252", refused)
	}
	t.Logf("%d areas of one sample decoded", decoded)
}

// TestAnAreaOutsideTheImageIsRefused asks for areas that do not meet the image
// and for empty ones, which opj_decompress refuses too, and for areas partly
// outside, which it clips with a warning. The areas are counted from the
// image's corner, wherever that is on the reference grid.
func TestAnAreaOutsideTheImageIsRefused(t *testing.T) {
	for _, f := range areaFiles(t) {
		w, h := f.w, f.h
		for _, e := range f.entries {
			for reduce := 0; reduce <= f.levels; reduce++ {
				for _, a := range []image.Rectangle{
					{}, // empty, at the corner
					{Min: image.Pt(3, 3), Max: image.Pt(3, 3)},
					{Min: image.Pt(3, 3), Max: image.Pt(3, 9)},
					{Min: image.Pt(9, 9), Max: image.Pt(3, 3)}, // reversed
					{Min: image.Pt(0, 9), Max: image.Pt(w, 3)},
					image.Rect(w, 0, w+8, h), // touching each edge
					image.Rect(0, h, w, h+8),
					image.Rect(-8, 0, 0, h),
					image.Rect(0, -8, w, 0),
					image.Rect(1000, 1000, 1100, 1100),
					image.Rect(math.MaxInt32-8, 0, math.MaxInt32, h),
					image.Rect(math.MinInt32, math.MinInt32, -1, -1),
				} {
					a := a
					got, err := e.decode(f.cs, &Config{DecodeArea: &a, ReduceResolution: reduce})
					if !refusesArea(err, a, reduce) {
						t.Errorf("%s, %s, %d down, area %v: %dx%d and %v; want it refused by name", f.name, e.name, reduce, a, got.w, got.h, err)
					}
				}

				// Partly outside: the same as the part inside, and all of the
				// image where the area holds it.
				for _, c := range []struct{ asked, inside image.Rectangle }{
					{image.Rect(-5, -5, 9, 9), image.Rect(0, 0, 9, 9)},
					{image.Rect(w-9, h-9, w+50, h+50), image.Rect(w-9, h-9, w, h)},
					{image.Rect(math.MinInt32, 0, math.MaxInt32, 8), image.Rect(0, 0, w, 8)},
				} {
					c := c
					got, err := e.decode(f.cs, &Config{DecodeArea: &c.asked, ReduceResolution: reduce})
					want, werr := e.decode(f.cs, &Config{DecodeArea: &c.inside, ReduceResolution: reduce})
					if err != nil || werr != nil {
						t.Errorf("%s, %s, %d down, area %v: %v; the part inside: %v", f.name, e.name, reduce, c.asked, err, werr)
						continue
					}
					requireAreaPlanes(t, fmt.Sprintf("%s, %s, %d down, area %v", f.name, e.name, reduce, c.asked), got, want)
				}
				all := image.Rect(-1000, -1000, 1000, 1000)
				got, err := e.decode(f.cs, &Config{DecodeArea: &all, ReduceResolution: reduce})
				want, werr := e.decode(f.cs, &Config{ReduceResolution: reduce})
				if err != nil || werr != nil {
					t.Errorf("%s, %s, %d down, an area around the image: %v; with none: %v", f.name, e.name, reduce, err, werr)
					continue
				}
				requireAreaPlanes(t, fmt.Sprintf("%s, %s, %d down, an area around the image", f.name, e.name, reduce), got, want)
			}
		}
	}
}

func requireAreaPlanes(t *testing.T, name string, got, want areaPlanes) {
	t.Helper()
	if got.w != want.w || got.h != want.h || len(got.planes) != len(want.planes) {
		t.Errorf("%s: %dx%d in %d planes, want %dx%d in %d", name, got.w, got.h, len(got.planes), want.w, want.h, len(want.planes))
		return
	}
	for c := range want.planes {
		for i, v := range want.planes[c] {
			if got.planes[c][i] != v {
				t.Errorf("%s: component %d sample %d is %v, want %v", name, c, i, got.planes[c][i], v)
				return
			}
		}
	}
}
