package jpeg2000

import (
	"bytes"
	"image"
	"testing"
)

// The files these tests read are a reference encoder's, and what each is held
// to is a reference decoder's own output: opj_decompress -r for a reduced
// decode, and the source image for a lossless reconstruction. testdata/README
// has the commands.
//
// A rectangle of the reference grid goes down n resolution levels corner by
// corner, each corner to its ceiling over 2^n (ISO/IEC 15444-1 Equation B-14,
// from the tile-component's corners of B-12). The source is 45 by 35, and
// the files put it where the ceilings bite.

// crop45x35 returns the source of the fixtures: the 45 columns and 35 rows at
// the top left of mixed48x40.pgm.
func crop45x35(t *testing.T) []byte {
	t.Helper()
	pix, w, h := readOraclePGM(t, "mixed48x40.pgm")
	if w < 45 || h < 35 {
		t.Fatalf("mixed48x40.pgm is %dx%d", w, h)
	}
	out := make([]byte, 0, 45*35)
	for y := 0; y < 35; y++ {
		out = append(out, pix[y*w:y*w+45]...)
	}
	return out
}

// requireReduced decodes cs reduce levels down through the planar and the
// image entry points and holds both to the oracle's reduced decode.
func requireReduced(t *testing.T, cs []byte, reduce int, pgm string, wantW, wantH int) {
	t.Helper()
	want, w, h := readOraclePGM(t, pgm)
	if w != wantW || h != wantH {
		t.Fatalf("%s is %dx%d; by B-14 the image is %dx%d at that resolution", pgm, w, h, wantW, wantH)
	}
	cfg := &Config{ReduceResolution: reduce}

	f, err := DecodeFloatConfig(bytes.NewReader(cs), cfg)
	if err != nil {
		t.Fatalf("DecodeFloatConfig, %d levels down: %v", reduce, err)
	}
	if f.Width != w || f.Height != h || len(f.Components) != 1 {
		t.Fatalf("DecodeFloatConfig, %d levels down: %dx%d with %d components, the oracle's is %dx%d",
			reduce, f.Width, f.Height, len(f.Components), w, h)
	}
	// A reduced decode is a low-pass band of the wavelet, and its samples can
	// leave the range the image has: one here is -5. opj_decompress clips to
	// the component's range when it writes, and the planar entry point says
	// it does not, so the clip is made here.
	for i, v := range f.Components[0] {
		if v = min(max(v, 0), 255); v != float32(want[i]) {
			t.Fatalf("DecodeFloatConfig, %d levels down: sample %d is %v, the oracle's is %d", reduce, i, v, want[i])
		}
	}

	img, err := DecodeConfig(bytes.NewReader(cs), cfg)
	if err != nil {
		t.Fatalf("DecodeConfig, %d levels down: %v", reduce, err)
	}
	g, ok := img.(*image.Gray)
	if !ok || g.Bounds().Dx() != w || g.Bounds().Dy() != h {
		t.Fatalf("DecodeConfig, %d levels down: %T of %v, the oracle's is %dx%d gray", reduce, img, img.Bounds(), w, h)
	}
	for y := 0; y < h; y++ {
		if row := g.Pix[y*g.Stride : y*g.Stride+w]; !bytes.Equal(row, want[y*w:(y+1)*w]) {
			t.Fatalf("DecodeConfig, %d levels down: row %d differs from the oracle's", reduce, y)
		}
	}
}

// TestReducedDecodeOfAnOffsetImageMatchesOpenJPEG: the image is at (7, 5) on
// the reference grid, so its area is x = 7 to 51 and y = 5 to 39. One level
// down that is ceil(7/2) = 4 to ceil(52/2) = 26 and ceil(5/2) = 3 to
// ceil(40/2) = 20, which is 22 by 17; two levels down, 2 to 13 and 2 to 10,
// which is 11 by 8. This decoder reduced the lengths instead, ceil(45/2) by
// ceil(35/2), and returned 23 by 18 and 12 by 9.
func TestReducedDecodeOfAnOffsetImageMatchesOpenJPEG(t *testing.T) {
	cs := readOracle(t, "reduce-offset.j2k")
	requireOraclePGM(t, "the unreduced decode", cs, crop45x35(t), 45, 35)
	requireReduced(t, cs, 1, "reduce-offset.r1.pgm", 22, 17)
	requireReduced(t, cs, 2, "reduce-offset.r2.pgm", 11, 8)
}

// TestReducedDecodeWhereATileReducesToNothing: the image is at (0, 1) in
// tiles 32 by 34 from the same point, so its last row of tiles is the one
// line y = 35. One level down that line is ceil(35/2) = 18 to ceil(36/2) =
// 18: the tile-components there hold nothing, which B-14 allows, and the
// image is 23 by ceil(36/2) - ceil(1/2) = 17. This decoder refused the file
// ("tile 2 component 0 has empty bounds") where OpenJPEG decodes it.
func TestReducedDecodeWhereATileReducesToNothing(t *testing.T) {
	cs := readOracle(t, "reduce-empty-tile.j2k")
	requireOraclePGM(t, "the unreduced decode", cs, crop45x35(t), 45, 35)
	requireReduced(t, cs, 1, "reduce-empty-tile.r1.pgm", 23, 17)
}
