package dwt

import "github.com/mrjoshuak/go-jpeg2000/internal/codestream"

// Rect is a rectangle of samples in absolute coordinates, X1 and Y1 outside it.
type Rect struct{ X0, Y0, X1, Y1 int }

// reach97 is how many samples to either side the inverse 9-7 takes a sample
// from: one for each lifting step.
const reach97 = 4

// Region97 reconstructs part of a tile-component from its 9-7 coefficients,
// reading only the ones that part depends on. Its buffers are kept from one
// call to the next; it is not for concurrent use.
type Region97 struct {
	levels []regionLevel
}

type regionLevel struct{ buf, row []float64 }

// Reconstruct returns the samples of the region r of the tile-component tile,
// which was decomposed levels times, row by row. They are valid until the next
// call.
//
// read fills dst with coefficients of one row of a subband, starting at column
// x of row y. res and detail name the subband as codestream.SubbandRect does,
// and x and y count from its corner.
func (g *Region97) Reconstruct(tile Rect, levels int, r Rect, read func(dst []float64, res, detail, x, y int)) []float64 {
	for len(g.levels) <= levels {
		g.levels = append(g.levels, regionLevel{})
	}
	out, stride := g.level(tile, levels, 0, r, read)
	w, h := r.X1-r.X0, r.Y1-r.Y0
	for y := 1; y < h; y++ {
		copy(out[y*w:(y+1)*w], out[y*stride:y*stride+w])
	}
	return out[:w*h]
}

// level returns the lowpass samples of r after n decompositions, and the
// distance between its rows.
func (g *Region97) level(tile Rect, levels, n int, r Rect, read func(dst []float64, res, detail, x, y int)) ([]float64, int) {
	b := Rect{codestream.CeilShift(tile.X0, n), codestream.CeilShift(tile.Y0, n),
		codestream.CeilShift(tile.X1, n), codestream.CeilShift(tile.Y1, n)}
	s := &g.levels[n]
	if n == levels {
		w := r.X1 - r.X0
		s.buf = grow(s.buf, w*(r.Y1-r.Y0))
		for y := r.Y0; y < r.Y1; y++ {
			read(s.buf[(y-r.Y0)*w:(y-r.Y0+1)*w], 0, 0, r.X0-b.X0, y-b.Y0)
		}
		return s.buf, w
	}

	// The coefficients the region depends on, even coordinates lowpass and
	// odd ones highpass.
	e := Rect{max(r.X0-reach97, b.X0), max(r.Y0-reach97, b.Y0), min(r.X1+reach97, b.X1), min(r.Y1+reach97, b.Y1)}
	w, h := e.X1-e.X0, e.Y1-e.Y0
	s.buf, s.row = grow(s.buf, w*h), grow(s.row, w)
	lowRect := Rect{(e.X0 + 1) >> 1, (e.Y0 + 1) >> 1, (e.X1 + 1) >> 1, (e.Y1 + 1) >> 1}
	var low []float64
	var lowStride int
	if lowRect.X1 > lowRect.X0 && lowRect.Y1 > lowRect.Y0 {
		low, lowStride = g.level(tile, levels, n+1, lowRect, read)
	}

	// A line of one sample is not filtered: it is kept, or halved if odd.
	scaleX, scaleY := [2]float64{k97, k97Inv}, [2]float64{k97, k97Inv}
	if b.X1-b.X0 == 1 {
		scaleX = [2]float64{1, 0.5}
	}
	if b.Y1-b.Y0 == 1 {
		scaleY = [2]float64{1, 0.5}
	}
	res := levels - n
	details := [2][2]int{{-1, codestream.DetailHL}, {codestream.DetailLH, codestream.DetailHH}}
	for y := e.Y0; y < e.Y1; y++ {
		line := s.buf[(y-e.Y0)*w : (y-e.Y0+1)*w]
		for px := 0; px < 2; px++ {
			first := e.X0 + (e.X0+px)&1 // the first column of this parity
			count := (e.X1 - first + 1) / 2
			if count <= 0 {
				continue
			}
			from := s.row[:count]
			py := y & 1
			switch detail := details[py][px]; {
			case detail < 0:
				from = low[(y>>1-lowRect.Y0)*lowStride:][:count]
			case px == 0:
				read(from, res, detail, first>>1-(b.X0+1)>>1, y>>1-b.Y0>>1)
			case py == 0:
				read(from, res, detail, first>>1-b.X0>>1, y>>1-(b.Y0+1)>>1)
			default:
				read(from, res, detail, first>>1-b.X0>>1, y>>1-b.Y0>>1)
			}
			scale := float64(scaleX[px] * scaleY[py])
			for i, v := range from {
				line[first-e.X0+2*i] = float64(v * scale)
			}
		}
		if b.X1-b.X0 > 1 {
			for i, c := range inverseLifts {
				liftLine(line, e.X0, b.X0, b.X1, i&1, c)
			}
		}
	}
	if b.Y1-b.Y0 > 1 {
		for i, c := range inverseLifts {
			liftLines(s.buf, w, e.Y0, e.Y1, b.Y0, b.Y1, i&1, c)
		}
	}
	return s.buf[(r.Y0-e.Y0)*w+r.X0-e.X0:], w
}

// inverseLifts are the lifting steps of the inverse 9-7, the first and third on
// even coordinates and the others on odd ones.
var inverseLifts = [4]float64{-delta97, -gamma97, -beta97, -alpha97}

// grow returns buf with room for n samples.
func grow(buf []float64, n int) []float64 {
	if cap(buf) < n {
		return make([]float64, n)
	}
	return buf[:n]
}

// liftLine is one lifting step on part of a line that begins at from. The
// line itself is lo to hi, and is mirrored past those ends; where the part ends
// short of them, the samples there have a neighbor missing and are left.
func liftLine(part []float64, from, lo, hi, parity int, c float64) {
	to := from + len(part)
	i := from + (from+parity)&1
	if i == from {
		if from == lo && i+1 < to {
			part[0] += float64(2 * c * part[1])
		}
		i += 2
	}
	for ; i+1 < to; i += 2 {
		part[i-from] += float64(c * (part[i-1-from] + part[i+1-from]))
	}
	if i == to-1 && to == hi {
		part[i-from] += float64(2 * c * part[i-1-from])
	}
}

// liftLines is liftLine down the columns of a part w samples wide.
func liftLines(part []float64, w, from, to, lo, hi, parity int, c float64) {
	for i := from + (from+parity)&1; i < to; i += 2 {
		above, below := i-1, i+1
		if above < from {
			if from != lo {
				continue
			}
			above = below
		}
		if below >= to {
			if to != hi {
				continue
			}
			below = i - 1
		}
		line := part[(i-from)*w:][:w]
		a, b := part[(above-from)*w:][:w], part[(below-from)*w:][:w]
		for x := range line {
			line[x] += float64(c * (a[x] + b[x]))
		}
	}
}
