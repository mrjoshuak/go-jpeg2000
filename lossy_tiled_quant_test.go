package jpeg2000

import (
	"fmt"
	"image"
	"math"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/dwt"
)

// TestLossyTiledIndicesAreQuantizedWithQCDSteps recomputes, without any
// decoder, the quantization indices a tiled irreversible encode has to
// produce, and compares them with the ones the encoder is about to code.
//
// Each piece of the recomputation is stated here rather than borrowed from the
// code under test:
//
//   - the transform's input is the DC level shifted sample, v − 2^(P−1)
//     (ISO/IEC 15444-1 G.1.2), and under the color transform Equation G-5
//     applied to those;
//   - each tile-component is transformed on its own, at its own coordinates;
//   - the subband a coefficient belongs to comes from tileBandGeom, the
//     Equation B-15 geometry the block coder places coefficients with, not the
//     walk the quantizer uses;
//   - the step size is Equation E-3 evaluated on the QCD marker the encoder
//     writes, parsed back from its bytes;
//   - the index is the Annex E quantizer, sign(c)·floor(|c|/Δ_b).
//
// It also checks what the marker's guard bits promise: Mb = G + ε_b − 1 has to
// cover the largest index in subband b over every tile, or the block coder
// emits magnitudes a decoder has no bit-plane for.
func TestLossyTiledIndicesAreQuantizedWithQCDSteps(t *testing.T) {
	cases := []struct {
		kind    string
		w, h    int
		tile    image.Point
		numRes  int
		quality int
		ht      bool
	}{
		{"gray8", 96, 64, image.Pt(32, 32), 6, 75, false}, // the reported case
		{"gray8", 96, 64, image.Pt(40, 40), 5, 75, true},  // origin odd at level 4
		{"gray8", 50, 38, image.Pt(19, 13), 4, 50, false}, // origins odd at levels 1 and 2
		{"gray8", 50, 38, image.Pt(19, 13), 1, 90, false}, // no wavelet levels
		{"gray8", 37, 29, image.Pt(1, 29), 3, 100, false}, // tiles one sample wide
		{"gray16", 40, 30, image.Pt(19, 13), 4, 75, true},
		{"rgb8", 36, 28, image.Pt(20, 12), 4, 75, false},
		{"rgb8", 36, 28, image.Pt(20, 12), 3, 100, true},
		{"rgba16", 36, 28, image.Pt(13, 28), 3, 60, false},
	}
	for _, c := range cases {
		name := fmt.Sprintf("%s_%dx%d_t%dx%d_res%d_q%d_ht%v",
			c.kind, c.w, c.h, c.tile.X, c.tile.Y, c.numRes, c.quality, c.ht)
		t.Run(name, func(t *testing.T) {
			img, planes, prec := lossyTestImage(c.kind, c.w, c.h)
			e := newEncoder(nil, img, &Options{
				Format: FormatJ2K, HighThroughput: c.ht, Lossless: false,
				NumResolutions: c.numRes, Quality: c.quality, TileSize: c.tile,
			})
			if err := e.extractImageData(); err != nil {
				t.Fatal(err)
			}
			if err := e.preprocess(); err != nil {
				t.Fatal(err)
			}
			numRes := e.numResolutions()
			if numRes != c.numRes {
				t.Fatalf("encoder settled on %d resolutions, the case asks for %d", numRes, c.numRes)
			}

			// The marker as it will be written.
			_, guard, steps := parseQCD(t, append([]byte{0xFF, 0x4F}, e.generateQCD()...))
			if want := 3*(numRes-1) + 1; len(steps) != want {
				t.Fatalf("QCD carries %d step sizes, want %d", len(steps), want)
			}

			// The transform's input.
			src := make([][]float64, len(planes))
			for ci := range planes {
				src[ci] = make([]float64, len(planes[ci]))
				for i, v := range planes[ci] {
					src[ci][i] = float64(v - 1<<uint(prec-1))
				}
			}
			if len(src) >= 3 {
				for i := range src[0] {
					r, g, b := src[0][i], src[1][i], src[2][i]
					src[0][i] = 0.299*r + 0.587*g + 0.114*b
					src[1][i] = -0.16875*r - 0.33126*g + 0.5*b
					src[2][i] = 0.5*r - 0.41869*g - 0.08131*b
				}
			}

			tilesX := (c.w + c.tile.X - 1) / c.tile.X
			tilesY := (c.h + c.tile.Y - 1) / c.tile.Y
			if len(e.irrevTiles) != tilesX*tilesY {
				t.Fatalf("encoder holds indices for %d tiles, the grid has %d", len(e.irrevTiles), tilesX*tilesY)
			}
			maxIndex := make([]int32, len(steps))
			wrong := 0
			for ty := 0; ty < tilesY; ty++ {
				for tx := 0; tx < tilesX; tx++ {
					x0, y0 := tx*c.tile.X, ty*c.tile.Y
					x1, y1 := min(x0+c.tile.X, c.w), min(y0+c.tile.Y, c.h)
					tw, th := x1-x0, y1-y0
					for ci := range src {
						coefs := make([]float64, tw*th)
						for y := 0; y < th; y++ {
							copy(coefs[y*tw:(y+1)*tw], src[ci][(y0+y)*c.w+x0:(y0+y)*c.w+x1])
						}
						dwt.DecomposeMultiLevel97Tile(coefs, tw, th, x0, y0, numRes-1)
						got := e.irrevTiles[ty*tilesX+tx][ci]
						if len(got) != len(coefs) {
							t.Fatalf("tile (%d,%d) component %d: %d indices for %d coefficients",
								tx, ty, ci, len(got), len(coefs))
						}
						for r := 0; r < numRes; r++ {
							for b := 0; b < 3; b++ {
								if r == 0 && b > 0 {
									continue
								}
								idx := codestream.BandIndex(r, b)
								delta := steps[idx].Delta(prec + codestream.BandGainLog2(r, b))
								sb := tileBandGeom(x0, y0, x1, y1, numRes, r, b)
								for y := 0; y < sb.height(); y++ {
									for x := 0; x < sb.width(); x++ {
										i := (sb.oy+y)*tw + sb.ox + x
										q := coefs[i] / delta
										// The quantizer truncates toward zero. The
										// tolerance covers only a coefficient that
										// sits on a bin edge to within floating
										// point rounding, which is relative: the
										// color transform is written out here and
										// in the encoder separately, and the two
										// need not round their last bit alike on
										// every architecture.
										tol := 1e-9 * math.Max(1, math.Abs(q))
										over := math.Abs(q) - math.Abs(float64(got[i]))
										signOK := got[i] == 0 || (got[i] > 0) == (q > 0)
										if over < -tol || over >= 1+tol || !signOK {
											if wrong < 5 {
												t.Errorf("tile (%d,%d) component %d res %d band %d: coefficient %.4f with step %.6f is index %d, want %d",
													tx, ty, ci, r, b, coefs[i], delta, got[i], int32(q))
											}
											wrong++
										}
										if m := got[i]; m > maxIndex[idx] {
											maxIndex[idx] = m
										} else if -m > maxIndex[idx] {
											maxIndex[idx] = -m
										}
									}
								}
							}
						}
					}
				}
			}
			if wrong > 0 {
				t.Errorf("%d indices are not the Annex E quantization of their coefficient by the step size QCD carries", wrong)
			}
			for idx, m := range maxIndex {
				bits := magnitudeBits(float64(m))
				if mb := guard + int(steps[idx].Exponent) - 1; bits+1 > mb {
					t.Errorf("subband %d: the largest index over all tiles needs %d bits, so the block coder emits an exponent of %d, above Mb=%d",
						idx, bits, bits+1, mb)
				}
			}
		})
	}
}

// TestSubbandWalkMatchesBlockPlacement pins the two descriptions of subband
// geometry to each other: codestream.ForEachSubbandAt, which the quantizer and
// the dequantizer walk, and tileBandGeom, which the block coder places and
// reads coefficients with. They are separate implementations of Equation B-15,
// and the defect in the tile decoder was exactly that the two disagreed for a
// tile away from the origin — a block was placed by its real coordinates and
// then dequantized with the step size of whatever band the origin-zero layout
// put there.
func TestSubbandWalkMatchesBlockPlacement(t *testing.T) {
	for numRes := 1; numRes <= 6; numRes++ {
		for x0 := 0; x0 <= 41; x0++ {
			for _, y0 := range []int{0, 1, 6, 13, 40} {
				for _, w := range []int{1, 2, 3, 5, 16, 19, 40} {
					for _, h := range []int{1, 4, 13} {
						codestream.ForEachSubbandAt(x0, y0, x0+w, y0+h, numRes, func(sb codestream.SubbandRect) {
							g := tileBandGeom(x0, y0, x0+w, y0+h, numRes, sb.Res, sb.Detail)
							gw, gh := max(g.width(), 0), max(g.height(), 0)
							if sb.W != gw || sb.H != gh {
								t.Fatalf("%dx%d at (%d,%d) numRes=%d res %d band %d: walk says %dx%d, block placement says %dx%d",
									w, h, x0, y0, numRes, sb.Res, sb.Detail, sb.W, sb.H, gw, gh)
							}
							if sb.W > 0 && sb.H > 0 && (sb.X0 != g.ox || sb.Y0 != g.oy) {
								t.Fatalf("%dx%d at (%d,%d) numRes=%d res %d band %d: walk puts it at (%d,%d), block placement at (%d,%d)",
									w, h, x0, y0, numRes, sb.Res, sb.Detail, sb.X0, sb.Y0, g.ox, g.oy)
							}
						})
					}
				}
			}
		}
	}
}
