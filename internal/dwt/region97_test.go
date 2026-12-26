package dwt

import (
	"fmt"
	"math"
	"math/rand"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestRegion97MatchesTheWholeTransform reconstructs regions of tile-components
// of every phase and of sizes down to one sample, and compares them with the
// same samples of ReconstructMultiLevel97Tile, the transform the decoder uses.
// The region comes from code of its own, so the two agree only if both are
// right. A coefficient read outside its subband panics here.
func TestRegion97MatchesTheWholeTransform(t *testing.T) {
	rng := rand.New(rand.NewSource(97))
	var g Region97
	for _, size := range [][2]int{{1, 1}, {1, 9}, {2, 1}, {3, 2}, {5, 7}, {16, 16}, {37, 23}, {64, 50}} {
		for _, origin := range [][2]int{{0, 0}, {1, 0}, {0, 3}, {5, 7}, {19, 38}} {
			for _, levels := range []int{0, 1, 2, 5} {
				w, h := size[0], size[1]
				tile := Rect{origin[0], origin[1], origin[0] + w, origin[1] + h}
				coefs := make([]float64, w*h)
				for i := range coefs {
					coefs[i] = rng.NormFloat64() * 100
				}
				whole := append([]float64(nil), coefs...)
				ReconstructMultiLevel97Tile(whole, w, h, tile.X0, tile.Y0, levels)

				bands := make([]codestream.SubbandRect, 3*levels+1)
				codestream.ForEachSubbandAt(tile.X0, tile.Y0, tile.X1, tile.Y1, levels+1, func(sb codestream.SubbandRect) { bands[sb.Index] = sb })
				read := func(dst []float64, res, detail, x, y int) {
					sb := bands[codestream.BandIndex(res, detail)]
					if x < 0 || y < 0 || x+len(dst) > sb.W || y >= sb.H {
						panic(fmt.Sprintf("read of %d at (%d, %d) in a %dx%d subband", len(dst), x, y, sb.W, sb.H))
					}
					copy(dst, coefs[(sb.Y0+y)*w+sb.X0+x:])
				}
				for n := 0; n < 8; n++ {
					r := tile
					if n > 0 {
						r.X0 += rng.Intn(w)
						r.Y0 += rng.Intn(h)
						r.X1 = r.X0 + 1 + rng.Intn(tile.X1-r.X0)
						r.Y1 = r.Y0 + 1 + rng.Intn(tile.Y1-r.Y0)
					}
					got := g.Reconstruct(tile, levels, r, read)
					for i, v := range got {
						x, y := r.X0+i%(r.X1-r.X0), r.Y0+i/(r.X1-r.X0)
						if want := whole[(y-tile.Y0)*w+x-tile.X0]; math.Abs(v-want) > 1e-9 {
							t.Fatalf("tile %v, %d levels, region %v: sample (%d, %d) is %v, want %v", tile, levels, r, x, y, v, want)
						}
					}
				}
			}
		}
	}
}

// TestColumnBatchesMatchSingleLines checks that transforming columns together,
// and in ranges, gives each of them the bits Forward97 gives it alone.
func TestColumnBatchesMatchSingleLines(t *testing.T) {
	rng := rand.New(rand.NewSource(8))
	thirds := func(n int, f func(from, to int)) {
		for i := 0; i < 3; i++ {
			f(i*n/3, (i+1)*n/3)
		}
	}
	for _, w := range []int{1, 7, 8, 9, 30} {
		for _, h := range []int{1, 2, 3, 16, 33} {
			data := make([]float64, w*h)
			for i := range data {
				data[i] = float64(rng.Intn(65536) - 32768)
			}
			want := append([]float64(nil), data...)
			col := make([]float64, h)
			for x := 0; x < w; x++ {
				for y := range col {
					col[y] = want[y*w+x]
				}
				Forward97(col, h)
				for y := range col {
					want[y*w+x] = col[y]
				}
			}
			for y := 0; y < h; y++ {
				Forward97(want[y*w:(y+1)*w], w)
			}
			forward2D97Stride(data, w, w, h, thirds)
			for i := range data {
				if data[i] != want[i] {
					t.Fatalf("%dx%d: coefficient %d is %v, want %v", w, h, i, data[i], want[i])
				}
			}
		}
	}
}
