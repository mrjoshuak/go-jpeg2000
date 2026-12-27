package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"testing"
)

// TestAnAreaAtAReducedResolutionCostsWhatItReaches decodes areas at each
// reduction of files in small code-blocks. Each has to be the same part of the
// decode of the whole image at that reduction, to have entropy-decoded less
// than that did, and to account for the rest as skipped.
func TestAnAreaAtAReducedResolutionCostsWhatItReaches(t *testing.T) {
	const side = 128
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	for i := range img.Pix {
		img.Pix[i] = uint8(i*i>>7 ^ i*31)
	}
	encoded := func(o Options) []byte {
		o.Format, o.NumResolutions, o.CodeBlockSize = FormatJ2K, 4, image.Pt(3, 3)
		var buf bytes.Buffer
		if err := Encode(&buf, img, &o); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	for _, f := range []struct {
		name   string
		cs     []byte
		w, h   int
		ox, oy int
		levels int
	}{
		{"5/3", encoded(Options{Lossless: true}), side, side, 0, 0, 3},
		{"9/7", encoded(Options{Quality: 90}), side, side, 0, 0, 3},
		{"HT in tiles", encoded(Options{Lossless: true, HighThroughput: true, TileSize: image.Pt(50, 45)}), side, side, 0, 0, 3},
		{"4:2:0", encoded(Options{Lossless: true, ComponentSubsampling: []image.Point{{X: 1, Y: 1}, {X: 2, Y: 2}, {X: 2, Y: 2}, {X: 1, Y: 1}}}), side, side, 0, 0, 3},
		{"OpenJPEG's", readOracle(t, "blocks16.j2k"), 48, 40, 0, 0, 2},
		{"OpenJPEG's away from the origin", readOracle(t, "offset-97-61.j2k"), 64, 48, 97, 61, 2},
	} {
		up := func(v, r int) int { return (v + 1<<uint(r) - 1) >> uint(r) }
		for reduce := 0; reduce <= f.levels; reduce++ {
			full, err := DecodeFloatConfig(bytes.NewReader(f.cs), &Config{ReduceResolution: reduce})
			if err != nil {
				t.Fatalf("%s, %d down: %v", f.name, reduce, err)
			}
			total, least := full.Cost.Decoded+full.Cost.Skipped, full.Cost.Decoded
			for y := 0; y < f.h; y += 19 {
				for x := 0; x < f.w; x += 23 {
					area := image.Rect(x, y, min(x+16, f.w), min(y+16, f.h))
					name := fmt.Sprintf("%s, %d down, area %v", f.name, reduce, area)
					got, err := DecodeFloatConfig(bytes.NewReader(f.cs), &Config{ReduceResolution: reduce, DecodeArea: &area})
					x0, y0 := up(f.ox+area.Min.X, reduce)-up(f.ox, reduce), up(f.oy+area.Min.Y, reduce)-up(f.oy, reduce)
					x1, y1 := up(f.ox+area.Max.X, reduce)-up(f.ox, reduce), up(f.oy+area.Max.Y, reduce)-up(f.oy, reduce)
					if x0 == x1 || y0 == y1 {
						if !refusesArea(err, area, reduce) {
							t.Errorf("%s: %v; no sample is there", name, err)
						}
						continue
					}
					if err != nil {
						t.Fatalf("%s: %v", name, err)
					}
					want := areaPlanes{w: x1 - x0, h: y1 - y0}
					for _, comp := range full.Components {
						var p []float64
						for row := y0; row < y1; row++ {
							for _, v := range comp[row*full.Width+x0 : row*full.Width+x1] {
								p = append(p, float64(v))
							}
						}
						want.planes = append(want.planes, p)
					}
					requireAreaPlanes(t, name, planesOf(got.Width, got.Height, got.Components), want)
					if t.Failed() {
						return
					}
					if sum := got.Cost.Decoded + got.Cost.Skipped; sum != total {
						t.Errorf("%s: %d bytes decoded and %d skipped, of %d", name, got.Cost.Decoded, got.Cost.Skipped, total)
					}
					least = min(least, got.Cost.Decoded)
				}
			}
			t.Logf("%s, %d down: %d bytes for the whole, %d for the least area", f.name, reduce, full.Cost.Decoded, least)
			// 32 samples a side and more is several blocks across in each band.
			if f.w>>uint(reduce) >= 32 && f.w == side && least*2 > full.Cost.Decoded {
				t.Errorf("%s, %d down: the least a 16x16 area cost is %d bytes, and the whole image %d", f.name, reduce, least, full.Cost.Decoded)
			}
		}
	}
}

// TestEveryDecodeReportsResyncs damages a packet in the middle of files with SOP
// segments and requires the Cost of each kind of image to count the places
// lost, as DecodeConfigCost does for the first.
func TestEveryDecodeReportsResyncs(t *testing.T) {
	const w, h = 32, 32
	ints, half, float := make([]int16, w*h), make([]uint16, w*h), make([]float32, w*h)
	gray := image.NewGray(image.Rect(0, 0, w, h))
	for i := range ints {
		ints[i], half[i], float[i] = int16(i*201), uint16(0x3000+i), float32(i)
		gray.Pix[i] = uint8(i * 37)
	}
	damage := func(encode func(b *bytes.Buffer, o *Options) error) []byte {
		var buf bytes.Buffer
		if err := encode(&buf, &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 4, NumLayers: 2, EnableSOP: true}); err != nil {
			t.Fatal(err)
		}
		cs := buf.Bytes()
		at := bytes.Index(cs, []byte{0xFF, 0x91, 0, 4, 0, 3})
		if at < 0 {
			t.Fatal("no SOP segment of packet 3")
		}
		for i := at + 6; i < at+12; i++ {
			cs[i] ^= 0x55
		}
		return cs
	}
	cfg := &Config{Tolerance: Tolerant}
	counts := map[string]func() (DecodeCost, error){
		"DecodeConfigCost": func() (DecodeCost, error) {
			_, cost, err := DecodeConfigCost(bytes.NewReader(damage(func(b *bytes.Buffer, o *Options) error { return Encode(b, gray, o) })), cfg)
			return cost, err
		},
		"FloatImage": func() (DecodeCost, error) {
			img, err := DecodeFloatConfig(bytes.NewReader(damage(func(b *bytes.Buffer, o *Options) error {
				return EncodeFloat(b, &FloatImage{Width: w, Height: h, Components: [][]float32{float}}, o)
			})), cfg)
			if err != nil {
				return DecodeCost{}, err
			}
			return img.Cost, nil
		},
		"HalfImage": func() (DecodeCost, error) {
			img, err := DecodeHalfConfig(bytes.NewReader(damage(func(b *bytes.Buffer, o *Options) error {
				return EncodeHalf(b, &HalfImage{Width: w, Height: h, Components: [][]uint16{half}}, o)
			})), cfg)
			if err != nil {
				return DecodeCost{}, err
			}
			return img.Cost, nil
		},
		"Int16Image": func() (DecodeCost, error) {
			img, err := DecodeInt16Config(bytes.NewReader(damage(func(b *bytes.Buffer, o *Options) error {
				return EncodeInt16(b, &Int16Image{Width: w, Height: h, Components: [][]int16{ints}}, o)
			})), cfg)
			if err != nil {
				return DecodeCost{}, err
			}
			return img.Cost, nil
		},
	}
	for name, count := range counts {
		cost, err := count()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if cost.Resyncs == 0 {
			t.Errorf("%s: no resynchronization is reported for a file with a damaged packet: %+v", name, cost)
		}
	}
}
