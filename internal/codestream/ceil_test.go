package codestream

import "testing"

// The rounding every coordinate goes through, at the values where the usual
// way of writing it leaves a 32-bit int: ceil(a/2^n) for n past 30, and
// ceil(a/b) for a at 2^31-1, the largest coordinate SIZ is allowed here.
// Each expected value is the quotient worked by hand. On a 64-bit host the
// usual forms give the same answers, so these are for the linux/386 job.

func TestCeilShiftAtTheEdgesOfA32BitInt(t *testing.T) {
	const top = 1<<31 - 1
	for _, tc := range []struct{ a, n, want int }{
		{0, 0, 0}, {5, 0, 5}, {5, 1, 3}, {4, 2, 1}, {5, 2, 2},
		{0, 31, 0}, {0, 32, 0}, {1, 31, 1}, {1, 32, 1}, {1, 40, 1},
		{1 << 30, 30, 1}, {1<<30 + 1, 30, 2},
		// 2^31-1 is one short of 2^31: a half of it rounds up to 2^30, and
		// anything from 2^30 up leaves 2 and then 1.
		{top, 1, 1 << 30}, {top, 30, 2}, {top, 31, 1}, {top, 32, 1}, {top, 40, 1},
	} {
		if got := CeilShift(tc.a, tc.n); got != tc.want {
			t.Errorf("CeilShift(%d, %d) = %d, want ceil(%d / 2^%d) = %d", tc.a, tc.n, got, tc.a, tc.n, tc.want)
		}
	}
}

func TestCeilDivAtTheEdgesOfA32BitInt(t *testing.T) {
	const top = 1<<31 - 1
	for _, tc := range []struct{ a, b, want int }{
		{0, 255, 0}, {1, 255, 1}, {255, 255, 1}, {256, 255, 2},
		// 255 * 8,421,504 is 2,147,483,520, which leaves 127.
		{top, 255, 8421505},
		{top, 1, top}, {top, 2, 1 << 30}, {top, top, 1}, {top - 1, top, 1}, {top, top - 1, 2},
	} {
		if got := CeilDiv(tc.a, tc.b); got != tc.want {
			t.Errorf("CeilDiv(%d, %d) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

// TestTileBoundsWhereTheGridRunsPastTheImage holds a tile's rectangle to
// Equations B-7 to B-10: from max(XTOsiz + p*XTsiz, XOsiz) to
// min(XTOsiz + (p+1)*XTsiz, Xsiz), and the same down.
func TestTileBoundsWhereTheGridRunsPastTheImage(t *testing.T) {
	const top = 1<<31 - 1
	// A 100x60 image in 32x32 tiles from the origin: the last column of tiles
	// is 4 wide and the last row 28 high.
	h := &Header{ImageWidth: 100, ImageHeight: 60, TileWidth: 32, TileHeight: 32}
	if x0, y0, x1, y1 := h.TileBounds(3, 1); x0 != 96 || y0 != 32 || x1 != 100 || y1 != 60 {
		t.Errorf("tile (3,1) of a 100x60 image in 32x32 tiles is [%d,%d)x[%d,%d), want [96,100)x[32,60)", x0, x1, y0, y1)
	}
	// An image offset of (5,3) under a tile grid from (2,1): the first tile
	// begins at the image's corner, not the grid's.
	h = &Header{ImageWidth: 100, ImageHeight: 60, ImageXOffset: 5, ImageYOffset: 3,
		TileWidth: 32, TileHeight: 32, TileXOffset: 2, TileYOffset: 1}
	if x0, y0, x1, y1 := h.TileBounds(0, 0); x0 != 5 || y0 != 3 || x1 != 34 || y1 != 33 {
		t.Errorf("tile (0,0) is [%d,%d)x[%d,%d), want [5,34)x[3,33)", x0, x1, y0, y1)
	}
	// The last 128 columns and rows of the grid, in one tile of 2^31-1: the
	// tile's far corner by the equation is 2^32-130, past anything a 32-bit
	// int holds, and it is the image's that the tile ends at.
	h = &Header{ImageWidth: top, ImageHeight: top, ImageXOffset: top - 128, ImageYOffset: top - 128,
		TileWidth: top, TileHeight: top, TileXOffset: top - 128, TileYOffset: top - 128}
	if x0, y0, x1, y1 := h.TileBounds(0, 0); x0 != top-128 || y0 != top-128 || x1 != top || y1 != top {
		t.Errorf("the tile at the top of the grid is [%d,%d)x[%d,%d), want [%d,%d) each way", x0, x1, y0, y1, top-128, top)
	}
	// A column of the grid past the image has no samples.
	if x0, _, x1, _ := h.TileBounds(1, 0); x1 > x0 {
		t.Errorf("a tile past the image is [%d,%d), want it empty", x0, x1)
	}
}
