package jpeg2000

// Tiled encoding.
//
// A tiled image is not one codestream with a larger SIZ: it is one tile-part
// per tile, each with its own SOT/SOD pair and its own packets, and each tile
// is transformed and coded independently of its neighbours. The encoder used
// to write the tile grid into SIZ and then ignore it, emitting a single
// tile-part that held the whole image's packets. Every conforming decoder
// reads that as tile 0 of a grid it was told is smaller — OpenJPH stops with
// "Error decoding a codeblock" (ojph_codeblock.cpp:221) — while this
// library's own decoder, sharing the same mistake, read it back perfectly.

import (
	"fmt"

	"github.com/mrjoshuak/go-jpeg2000/internal/dwt"
)

// tileDims returns the tile size to record in SIZ. A tile larger than the
// image is legal and yields a 1x1 grid.
func (e *encoder) tileDims() (int, int) {
	tw, th := e.width, e.height
	if e.options != nil {
		if e.options.TileSize.X > 0 {
			tw = e.options.TileSize.X
		}
		if e.options.TileSize.Y > 0 {
			th = e.options.TileSize.Y
		}
	}
	if tw < 1 {
		tw = 1
	}
	if th < 1 {
		th = 1
	}
	return tw, th
}

// tileExtent returns the size of the largest tile the grid actually contains,
// which is the tile size clipped to the image.
func (e *encoder) tileExtent() (int, int) {
	tw, th := e.tileDims()
	return min(tw, e.width), min(th, e.height)
}

// tileGrid returns the number of tiles across and down.
func (e *encoder) tileGrid() (int, int) {
	tw, th := e.tileDims()
	if e.width <= 0 || e.height <= 0 {
		return 1, 1
	}
	return (e.width + tw - 1) / tw, (e.height + th - 1) / th
}

// numTiles returns the number of tiles in the grid.
func (e *encoder) numTiles() int {
	nx, ny := e.tileGrid()
	return nx * ny
}

// tileBounds returns the image-coordinate bounds of one tile. The encoder
// always writes zero image and tile offsets, so tile (tx, ty) starts at
// (tx*XTsiz, ty*YTsiz) and is clipped to the image.
func (e *encoder) tileBounds(tileIdx int) (x0, y0, x1, y1 int) {
	nx, _ := e.tileGrid()
	tw, th := e.tileDims()
	tx, ty := tileIdx%nx, tileIdx/nx
	x0, y0 = tx*tw, ty*th
	return x0, y0, min(x0+tw, e.width), min(y0+th, e.height)
}

// encodeTileGrid encodes every tile of a multi-tile image, in raster order,
// as a tile-part of its own.
func (e *encoder) encodeTileGrid() ([]byte, error) {
	var buf []byte
	for idx := 0; idx < e.numTiles(); idx++ {
		part, err := e.encodeTileAt(idx)
		if err != nil {
			return nil, fmt.Errorf("tile %d: %w", idx, err)
		}
		buf = append(buf, part...)
	}
	return buf, nil
}

// encodeTileAt encodes one tile of a multi-tile image.
//
// The tile's samples are cut out of the (level-shifted, colour-transformed)
// component planes, transformed at the tile's own absolute origin, and coded
// with the subband geometry that origin implies.
func (e *encoder) encodeTileAt(tileIdx int) ([]byte, error) {
	x0, y0, x1, y1 := e.tileBounds(tileIdx)
	w, h := x1-x0, y1-y0
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("empty bounds [%d,%d)x[%d,%d)", x0, x1, y0, y1)
	}

	var comps [][]int32
	var comps64 [][]int64
	switch {
	case e.wide:
		comps64 = e.wideTiles[tileIdx]
	case !e.options.Lossless:
		// Transformed and quantized before the main header was written, for
		// every tile; see transformIrreversible. Transforming here instead,
		// and quantizing with anything but the step sizes QCD already carries,
		// is the defect that path replaced.
		comps = e.irrevTiles[tileIdx]
	default:
		numLevels := e.numResolutions() - 1
		comps = make([][]int32, e.numComponents)
		for c := 0; c < e.numComponents; c++ {
			cx0, cy0, cx1, cy1 := e.tileComponentBounds(tileIdx, c)
			pw, _ := e.planeDims(c)
			tile, ok := cutTileComponent(e.componentData[c], pw, cx0, cy0, cx1, cy1)
			if !ok {
				return nil, fmt.Errorf("component %d is short of samples", c)
			}
			// The same transform preprocess applies to a single-tile image,
			// with the origin made explicit: the subband a sample lands in
			// depends on whether its coordinate is even, and a tile does not
			// generally start at an even coordinate once it has been halved a
			// few times.
			dwt.DecomposeMultiLevel53Tile(tile, cx1-cx0, cy1-cy0, cx0, cy0, numLevels)
			comps[c] = tile
		}
	}

	jobs, layout := e.collectJobs(comps, comps64, x0, y0, x1, y1)
	encoded, numBPS, passes := e.encodeJobs(jobs)
	data, pktLens, breaks := e.assembleTileData(layout, jobs, encoded, numBPS, passes)
	return e.createTileParts(tileIdx, data, pktLens, breaks), nil
}

// tileComponentBounds returns the absolute coordinates of one component of one
// tile, on that component's own grid.
//
// The tile's corners are on the reference grid; a component subsampled by
// XRsiz covers ceil(x/XRsiz) of it (B.3). So the rectangle cut out of the
// component's plane, and the origin the wavelet is anchored at, are the
// component's own — not the tile's. With no subsampling the two coincide.
func (e *encoder) tileComponentBounds(tileIdx, c int) (cx0, cy0, cx1, cy1 int) {
	x0, y0, x1, y1 := e.tileBounds(tileIdx)
	dx, dy := 1, 1
	if c < len(e.compDX) {
		dx, dy = e.compDX[c], e.compDY[c]
	}
	return ceilDivInt(x0, dx), ceilDivInt(y0, dy), ceilDivInt(x1, dx), ceilDivInt(y1, dy)
}

// cutTileComponent copies the rectangle [cx0, cx1) x [cy0, cy1) out of a
// component plane planeWidth samples wide. It reports false if the plane does
// not hold that rectangle.
func cutTileComponent[T int32 | float64](plane []T, planeWidth, cx0, cy0, cx1, cy1 int) ([]T, bool) {
	cw, ch := cx1-cx0, cy1-cy0
	out := make([]T, cw*ch)
	for row := 0; row < ch; row++ {
		src := (cy0+row)*planeWidth + cx0
		if src < 0 || src+cw > len(plane) {
			return nil, false
		}
		copy(out[row*cw:(row+1)*cw], plane[src:src+cw])
	}
	return out, true
}
