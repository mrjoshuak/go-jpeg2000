package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"testing"
)

// Irreversible coding of tiled images, write side.
//
// A tiled 9/7 codestream used to carry a QCD marker that did not describe its
// coefficients: the marker was written from step sizes nothing had been
// quantized with, and each tile was then quantized with a private step of
// 1/Quality. This library's decoder believed the marker, as every decoder
// must, and reconstructed the same wrong image OpenJPEG and OpenJPH did — so
// encode and decode agreed with each other and a comparison between them said
// nothing. What caught it was the size of the error against the source.
//
// The tests therefore do not compare this library with itself. The one in this
// file measures the decoded error against the source and against the bound the
// file's own QCD marker implies, using a decoder that lossy_oracle_test.go
// holds to what OpenJPEG and OpenJPH reconstruct from their own files. The one
// in lossy_tiled_quant_test.go involves no decoder at all: it recomputes the
// quantization indices from the standard's definitions and the step sizes in
// the marker as written.

// opaqueRGB is a three-component 8-bit image. Its color model cannot
// represent transparency, which is how the encoder knows to write three
// components and not four.
type opaqueRGB struct {
	w, h int
	pix  []uint8 // R, G, B interleaved
}

type opaqueRGBColor struct{ r, g, b uint8 }

func (c opaqueRGBColor) RGBA() (uint32, uint32, uint32, uint32) {
	return uint32(c.r) * 0x101, uint32(c.g) * 0x101, uint32(c.b) * 0x101, 0xffff
}

func (m *opaqueRGB) ColorModel() color.Model {
	return color.ModelFunc(func(c color.Color) color.Color {
		r, g, b, _ := c.RGBA()
		return opaqueRGBColor{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)}
	})
}
func (m *opaqueRGB) Bounds() image.Rectangle { return image.Rect(0, 0, m.w, m.h) }
func (m *opaqueRGB) At(x, y int) color.Color {
	i := 3 * (y*m.w + x)
	return opaqueRGBColor{m.pix[i], m.pix[i+1], m.pix[i+2]}
}

// lossyTestSample is a ramp across both axes with hash noise on top, different
// for each component and reaching both ends of the range. The ramp gives the
// lowpass bands real energy, the noise gives every detail band of every tile
// nonzero coefficients, and the spread puts samples on both sides of mid-gray.
func lossyTestSample(x, y, c, w, h, maxv int) int {
	ramp := (x*(3+c) + y*(5-c)) * maxv / (w*(3+c) + h*(5-c))
	if c == 1 {
		ramp = maxv - ramp
	}
	v := uint32(x)*0x9E3779B1 + uint32(y)*0x85EBCA77 + uint32(c)*0xC2B2AE3D
	v ^= v >> 15
	v *= 0x2C1B3C6D
	v ^= v >> 12
	noise := int(v%uint32(maxv/3+1)) - maxv/6
	return min(max(ramp+noise, 0), maxv)
}

// lossyTestImage builds one of the image kinds the encoder distinguishes and
// returns it with its samples as planes: "gray8", "gray16", "rgb8" (three
// components) or "rgba16" (four components, the first three under the color
// transform).
func lossyTestImage(kind string, w, h int) (image.Image, [][]int, int) {
	comps, maxv := 1, 255
	switch kind {
	case "gray16":
		maxv = 65535
	case "rgb8":
		comps = 3
	case "rgba16":
		comps, maxv = 4, 65535
	}
	planes := make([][]int, comps)
	for c := range planes {
		planes[c] = make([]int, w*h)
		for i := range planes[c] {
			planes[c][i] = lossyTestSample(i%w, i/w, c, w, h, maxv)
		}
	}
	switch kind {
	case "gray8":
		m := image.NewGray(image.Rect(0, 0, w, h))
		for i, v := range planes[0] {
			m.Pix[i] = uint8(v)
		}
		return m, planes, 8
	case "gray16":
		m := image.NewGray16(image.Rect(0, 0, w, h))
		for i, v := range planes[0] {
			m.Pix[2*i], m.Pix[2*i+1] = uint8(v>>8), uint8(v)
		}
		return m, planes, 16
	case "rgb8":
		m := &opaqueRGB{w: w, h: h, pix: make([]uint8, 3*w*h)}
		for c := 0; c < 3; c++ {
			for i, v := range planes[c] {
				m.pix[3*i+c] = uint8(v)
			}
		}
		return m, planes, 8
	default: // rgba16
		m := image.NewRGBA64(image.Rect(0, 0, w, h))
		for c := 0; c < 4; c++ {
			for i, v := range planes[c] {
				m.Pix[8*i+2*c], m.Pix[8*i+2*c+1] = uint8(v>>8), uint8(v)
			}
		}
		return m, planes, 16
	}
}

// decodedPlanes reads a decoded image's samples out of its pixel buffer, so
// that nothing between the decoder and the comparison rescales or
// premultiplies them.
func decodedPlanes(t *testing.T, img image.Image, comps int) [][]int {
	t.Helper()
	b := img.Bounds()
	n := b.Dx() * b.Dy()
	planes := make([][]int, comps)
	for c := range planes {
		planes[c] = make([]int, n)
	}
	switch m := img.(type) {
	case *image.Gray:
		for i := 0; i < n; i++ {
			planes[0][i] = int(m.Pix[i])
		}
	case *image.Gray16:
		for i := 0; i < n; i++ {
			planes[0][i] = int(m.Pix[2*i])<<8 | int(m.Pix[2*i+1])
		}
	case *image.RGBA:
		for c := 0; c < comps; c++ {
			for i := 0; i < n; i++ {
				planes[c][i] = int(m.Pix[4*i+c])
			}
		}
	case *image.RGBA64:
		for c := 0; c < comps; c++ {
			for i := 0; i < n; i++ {
				planes[c][i] = int(m.Pix[8*i+2*c])<<8 | int(m.Pix[8*i+2*c+1])
			}
		}
	default:
		t.Fatalf("decoded an unexpected %T", img)
	}
	return planes
}

// lossyTiledCases is the set of tiled irreversible encodes the round trip is
// run over, for each image kind and each block coder. It is a covering set and
// not a cross product: every grid at one setting, and one grid — the one with
// the most ways to go wrong — at every resolution count and Quality. The full
// cross product costs four times as much under the race detector and finds
// nothing this does not.
var lossyTiledCases = []struct {
	w, h    int
	tile    image.Point
	numRes  int
	quality int
}{
	// The reported case: 32x32 tiles divide the image, six resolutions and
	// Quality 75 are the defaults.
	{96, 64, image.Pt(32, 32), 6, 75},
	// The second column of tiles starts at 40, odd only at the fourth level.
	{96, 64, image.Pt(40, 40), 5, 75},
	// Tile origins odd at the first level and the second; a 12-sample last
	// row and column. Every resolution count against every Quality.
	{50, 38, image.Pt(19, 13), 1, 100}, {50, 38, image.Pt(19, 13), 1, 75}, {50, 38, image.Pt(19, 13), 1, 40},
	{50, 38, image.Pt(19, 13), 2, 100}, {50, 38, image.Pt(19, 13), 2, 75}, {50, 38, image.Pt(19, 13), 2, 40},
	{50, 38, image.Pt(19, 13), 3, 100}, {50, 38, image.Pt(19, 13), 3, 75}, {50, 38, image.Pt(19, 13), 3, 40},
	{50, 38, image.Pt(19, 13), 5, 100}, {50, 38, image.Pt(19, 13), 5, 75}, {50, 38, image.Pt(19, 13), 5, 40},
	// One row of tiles, the last one five samples wide.
	{37, 29, image.Pt(16, 29), 3, 75},
	// Tiles one sample wide: half of them are a single highpass column.
	{21, 17, image.Pt(1, 5), 3, 100},
	{21, 17, image.Pt(1, 5), 2, 75},
}

// TestLossyTiledRoundTripWithinQCDBound encodes tiled irreversible images,
// decodes them, and holds the error against the source to the bound the
// file's own QCD marker implies, Σ_b Δ_b·A_b, exactly as
// TestIrreversibleRoundTripWithinBound does for an untiled image.
//
// This is a round trip: the decoder is this library's. What it is compared
// with is not: the source image, and a bound read out of the file's markers.
// On the code this replaces, the reported case — a 96x64 image at Quality 75 in
// 32x32 tiles — came back more than 100 counts out against a bound under 3,
// from this decoder and from OpenJPEG alike.
//
// The same image is encoded untiled as well, and each is held to its own
// bound: the tiled error has no claim to be smaller than the untiled one, but
// it is entitled to no more room.
//
// Under the race detector it is one case in five, of every kind of image with
// both block coders, and every case with some kind. Encode measures and codes on
// several goroutines in the same way for each; what that build still holds is
// that they share nothing unguarded, and that pooled buffers overwritten at their
// return take no sample past the bound. Every case is encoded without it.
func TestLossyTiledRoundTripWithinQCDBound(t *testing.T) {
	tried := 0
	for _, kind := range []string{"gray8", "gray16", "rgb8", "rgba16"} {
		for _, ht := range []bool{false, true} {
			for _, c := range lossyTiledCases {
				if tried++; underRaceDetector && tried%5 != 1 {
					continue
				}
				name := fmt.Sprintf("%s_%dx%d_t%dx%d_ht%v_res%d_q%d",
					kind, c.w, c.h, c.tile.X, c.tile.Y, ht, c.numRes, c.quality)
				t.Run(name, func(t *testing.T) {
					img, want, prec := lossyTestImage(kind, c.w, c.h)
					for _, tile := range []image.Point{c.tile, {}} {
						var buf bytes.Buffer
						if err := Encode(&buf, img, &Options{
							Format: FormatJ2K, HighThroughput: ht, Lossless: false,
							NumResolutions: c.numRes, Quality: c.quality, TileSize: tile,
						}); err != nil {
							t.Fatalf("Encode with tiles %v: %v", tile, err)
						}
						h := parseHeader(t, buf.Bytes())
						fileRes := int(h.CodingStyle.NumDecompositions) + 1
						_, _, steps := parseQCD(t, buf.Bytes())
						bound := reconstructionBound(steps, fileRes, prec)

						dec, err := Decode(bytes.NewReader(buf.Bytes()))
						if err != nil {
							t.Fatalf("Decode with tiles %v: %v", tile, err)
						}
						got := decodedPlanes(t, dec, len(want))
						for ci := range want {
							limit := bound
							if len(want) >= 3 && ci < 3 {
								limit *= ictErrorGain
							}
							worst, total := 0, 0
							for i := range want[ci] {
								d := got[ci][i] - want[ci][i]
								if d < 0 {
									d = -d
								}
								total += d
								if d > worst {
									worst = d
								}
							}
							if float64(worst) > limit+0.5 {
								t.Errorf("tiles %v component %d: worst sample error %d exceeds the bound %.3f the file's step sizes imply",
									tile, ci, worst, limit)
							}
							// Quality 100 sizes the steps for half a count, and
							// in practice returns an 8-bit image exactly or with
							// some samples one count out: the most measured over
							// these cases is a mean absolute error of 0.098.
							// Rounding the color transform's output before the
							// wavelet, as the encoder used to, costs 0.32 on its
							// own with every step size unchanged — so the bound
							// above cannot see it and this can. The limit sits
							// between the two.
							if mae := float64(total) / float64(len(want[ci])); c.quality == 100 && prec == 8 && mae > 0.2 {
								t.Errorf("tiles %v component %d: mean absolute error %.3f at Quality 100, want at most 0.2",
									tile, ci, mae)
							}
						}
					}
				})
			}
		}
	}
}
