package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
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
	requireReducedArea(t, cs, reduce, nil, pgm, wantW, wantH)
}

// requireReducedArea is requireReduced for a part of the image: with an area
// the decode is of that rectangle, counted from the image's corner, and the
// oracle's decode is of the same rectangle at the same reduction.
func requireReducedArea(t *testing.T, cs []byte, reduce int, area *image.Rectangle, pgm string, wantW, wantH int) {
	t.Helper()
	want, w, h := readOraclePGM(t, pgm)
	if w != wantW || h != wantH {
		t.Fatalf("%s is %dx%d; by B-14 the image is %dx%d at that resolution", pgm, w, h, wantW, wantH)
	}
	cfg := &Config{ReduceResolution: reduce, DecodeArea: area}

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

// TestProgressiveDecoderReconstructsNarrowTilesInFull: the file is OpenJPH's,
// in tiles 19 by 13, with five decomposition levels. Its last column of tiles
// is x = 38 to 44, which is ceil(38/32) = 2 to ceil(45/32) = 2 at the
// coarsest resolution: nothing. A resolution with no samples has no precinct
// and no packet (B.6).
//
// The progressive decoder took the packet that does not exist for one that
// had not arrived, settled on a resolution where the narrow tiles are empty,
// and then failed to initialize them ("empty bounds 0x1"). With every packet
// fed it has to return the image, which for this lossless file is the source.
func TestProgressiveDecoderReconstructsNarrowTilesInFull(t *testing.T) {
	cs := readOracle(t, "narrow-tiles.j2c")
	src := crop45x35(t)
	requireOraclePGM(t, "the full decode", cs, src, 45, 35)

	pd, err := NewProgressiveDecoderFromCodestream(cs)
	if err != nil {
		t.Fatal(err)
	}
	pkts, err := ExtractPackets(cs)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pkts {
		if err := pd.FeedPacket(p); err != nil {
			t.Fatal(err)
		}
	}
	f, err := pd.Reconstruct()
	if err != nil {
		t.Fatalf("Reconstruct with every packet fed: %v", err)
	}
	if f.Width != 45 || f.Height != 35 || len(f.Components) != 1 {
		t.Fatalf("Reconstruct with every packet fed: %dx%d with %d components, want 45x35 with one",
			f.Width, f.Height, len(f.Components))
	}
	for i, v := range f.Components[0] {
		if v != float32(src[i]) {
			t.Fatalf("Reconstruct with every packet fed: sample %d is %v, the source has %d", i, v, src[i])
		}
	}
}

// TestProgressiveDecoderReconstructsWhereATileReducesToNothing: the file of
// TestReducedDecodeWhereATileReducesToNothing, three resolutions in four
// tiles, the last row of which is the one line y = 35. That is nothing at the
// two lower resolutions, so those tiles have packets at the highest one only.
//
// With no packet of the highest resolution fed the image is one level down,
// what opj_decompress -r 1 returns. With only the first tile's left out it is
// full size, since there is something of every resolution, and every sample of
// the other tiles is the source's. It used to be one level down then too, and
// before that at the lowest resolution: the decoder waited for the packets the
// one-line tiles do not have.
func TestProgressiveDecoderReconstructsWhereATileReducesToNothing(t *testing.T) {
	cs := readOracle(t, "reduce-empty-tile.j2k")
	down, dw, dh := readOraclePGM(t, "reduce-empty-tile.r1.pgm")
	if dw != 23 || dh != 17 {
		t.Fatalf("reduce-empty-tile.r1.pgm is %dx%d; by B-14 the image is 23x17 one level down", dw, dh)
	}
	full, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		t.Fatal(err)
	}
	h, _, err := parseMainHeader(cs)
	if err != nil {
		t.Fatal(err)
	}
	fx0, fy0, fx1, fy1 := h.TileBounds(0, 0)
	pkts, err := ExtractPackets(cs)
	if err != nil {
		t.Fatal(err)
	}
	for _, everyTile := range []bool{true, false} {
		held, lastRow := 0, 0
		var fed []Packet
		for _, p := range pkts {
			if p.Address.Tile >= 2 && p.Address.Resolution != 2 {
				t.Fatalf("a one-line tile has a packet at resolution %d, where it has no samples", p.Address.Resolution)
			}
			if p.Address.Resolution == 2 && (everyTile || p.Address.Tile == 0) {
				held++
				continue
			}
			if p.Address.Tile >= 2 {
				lastRow++
			}
			fed = append(fed, p)
		}
		if held == 0 || everyTile == (lastRow > 0) {
			t.Fatalf("%d packets held back and %d fed for the last row of tiles", held, lastRow)
		}
		f, err := feedInto(t, cs, fed).Reconstruct()
		if err != nil {
			t.Fatalf("every tile %v: %v", everyTile, err)
		}
		if everyTile {
			if f.Width != dw || f.Height != dh {
				t.Fatalf("with nothing of the highest resolution: %dx%d, and one level down is %dx%d", f.Width, f.Height, dw, dh)
			}
			// Clipped as opj_decompress clips: see requireReduced.
			for i, v := range f.Components[0] {
				if v = min(max(v, 0), 255); v != float32(down[i]) {
					t.Fatalf("with nothing of the highest resolution: sample %d is %v, the oracle's is %d", i, v, down[i])
				}
			}
			continue
		}
		if f.Width != full.Width || f.Height != full.Height {
			t.Fatalf("without the first tile's highest resolution: %dx%d, and the image is %dx%d", f.Width, f.Height, full.Width, full.Height)
		}
		for i, v := range f.Components[0] {
			x, y := i%f.Width+int(h.ImageXOffset), i/f.Width+int(h.ImageYOffset)
			if x >= fx0 && x < fx1 && y >= fy0 && y < fy1 {
				continue
			}
			if v != full.Components[0][i] {
				t.Fatalf("without the first tile's highest resolution: the sample at (%d,%d), of another tile, is %v, the source has %v", x, y, v, full.Components[0][i])
			}
		}
	}
}

// TestDecodeAreaAtAReducedResolutionIsCutOnTheReferenceGrid: a decode area is
// counted from the image's corner, and the image's corner is at its offset on
// the reference grid. A corner of the area at x is therefore at XOsiz + x,
// which is ceil((XOsiz + x) / 2^n) n levels down, in an output that starts at
// ceil(XOsiz / 2^n) (ISO/IEC 15444-1 Equation B-14). The decoder reduced x by
// itself, ceil(x / 2^n), which is that only where XOsiz is a multiple of 2^n.
//
// The first file's image is at (7, 5). Asked for whole as the area it has to
// be what it is with no area, 22 by 17 and 11 by 8; it was 23 by 18 and 12 by
// 9. Its rectangle from (1, 1) to (21, 21) is columns ceil(8/2) - ceil(7/2) =
// 0 to ceil(28/2) - 4 = 10 one level down, and the same rows; the decoder
// returned columns and rows 1 to 11, the right size and the wrong samples.
// From (10, 6) to (40, 30) two levels down the columns are 5 - 2 = 3 to 12 -
// 2 = 10 either way, and the rows ceil(11/4) - ceil(5/4) = 1 to ceil(35/4) -
// 2 = 7, where it returned 2 to 8. The second file's image is at (0, 1) in
// tiles from the same point, and its rectangle from (3, 3) to (33, 31) is
// rows ceil(4/2) - ceil(1/2) = 1 to 16 - 1 = 15 one level down, not 2 to 16.
//
// Each is held to opj_decompress -d -r, given the rectangle moved by the
// image's offset, since it counts from the grid's origin.
func TestDecodeAreaAtAReducedResolutionIsCutOnTheReferenceGrid(t *testing.T) {
	for _, c := range []struct {
		file   string
		area   image.Rectangle
		reduce int
		oracle string
		w, h   int
	}{
		{"reduce-offset.j2k", image.Rect(0, 0, 45, 35), 1, "reduce-offset.r1.pgm", 22, 17},
		{"reduce-offset.j2k", image.Rect(0, 0, 45, 35), 2, "reduce-offset.r2.pgm", 11, 8},
		{"reduce-offset.j2k", image.Rect(1, 1, 21, 21), 1, "reduce-offset.area-1-1-21-21.r1.pgm", 10, 10},
		{"reduce-offset.j2k", image.Rect(10, 6, 40, 30), 2, "reduce-offset.area-10-6-40-30.r2.pgm", 7, 6},
		{"reduce-empty-tile.j2k", image.Rect(3, 3, 33, 31), 1, "reduce-empty-tile.area-3-3-33-31.r1.pgm", 15, 14},
	} {
		t.Run(fmt.Sprintf("%s/%v/%d", c.file, c.area, c.reduce), func(t *testing.T) {
			requireReducedArea(t, readOracle(t, c.file), c.reduce, &c.area, c.oracle, c.w, c.h)
		})
	}
}

// TestReducedGeometryAtTheTopOfTheGrid: a coordinate of the reference grid
// can be 2^31 - 1, which SIZ holds Xsiz and Ysiz to and which is the largest
// int a 32-bit target has, and a file can have 33 resolutions. A reduced
// corner is a ceiling over 2^n, and a ceiling that adds before it divides
// wraps there: (x + 1) / 2 at x = 2^31 - 1 is negative in 32 bits, and so is
// x + 2^n - 1. The expected numbers are worked in 64 bits.
//
// On a 64-bit target nothing here can wrap and the test passes either way;
// it is the linux/386 run that holds the arithmetic.
func TestReducedGeometryAtTheTopOfTheGrid(t *testing.T) {
	const top = codestream.MaxDimension
	ceil := func(x, n int) int64 { return (int64(x) + int64(1)<<uint(n) - 1) >> uint(n) }

	for _, c := range [][2]int{{top - 61, top}, {top - 1, top}, {0, top}, {top/2 + 1, top}, {7, 68}} {
		for n := 0; n <= 33; n++ {
			want := ceil(c[1], n) - ceil(c[0], n)
			if got := reducedExtent(c[0], c[1], n); int64(got) != want {
				t.Errorf("the area [%d, %d) %d levels down: %d samples, want %d", c[0], c[1], n, got, want)
			}
		}
	}

	// A decode area of an image 61 by 43 whose far corner is the last sample
	// of the grid: the rectangle it is cut to, each corner reduced on the
	// grid less the image's reduced corner.
	x0, y0 := top-61, top-43
	h := &codestream.Header{
		ImageXOffset: uint32(x0), ImageYOffset: uint32(y0),
		ImageWidth: top, ImageHeight: top,
	}
	for _, area := range []image.Rectangle{image.Rect(1, 1, 21, 21), image.Rect(10, 6, 61, 43), image.Rect(0, 0, 61, 43)} {
		for n := 1; n <= 33; n++ {
			want := image.Rect(
				int(ceil(x0+area.Min.X, n)-ceil(x0, n)), int(ceil(y0+area.Min.Y, n)-ceil(y0, n)),
				int(ceil(x0+area.Max.X, n)-ceil(x0, n)), int(ceil(y0+area.Max.Y, n)-ceil(y0, n)))
			got := decodeRegion(&Config{DecodeArea: &area}, h, n)
			if got == nil || *got != want {
				t.Errorf("the area %v %d levels down is cut to %v, want %v", area, n, got, want)
			}
		}
	}
}
