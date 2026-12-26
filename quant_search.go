package jpeg2000

import (
	"math"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/dwt"
	"github.com/mrjoshuak/go-jpeg2000/internal/mct"
)

// The step sizes of an irreversible encode are found by measurement.
//
// quant.go can bound the error a set of step sizes causes, and a set chosen to
// keep that bound within the budget of Options.Quality keeps the promise the
// option makes, at a price: the bound has every coefficient wrong by a whole
// step with the worst sign, and the error of an image came to between a
// hundredth and a sixtieth of it, so a file carried six bit-planes nobody had
// asked for (defect 75). So the encoder takes larger steps, in the ratios that
// cost the least squared error for the bytes, reconstructs what a decoder will
// from them, and takes them down until the error it finds is within the
// budget. The steps the bound gives are where that ends if it ends nowhere
// sooner.
//
// Every product below that is added to something is converted to float64, so
// that it is rounded on every platform: the steps chosen, and so the file,
// depend on a comparison of these results.

// The largest base step the search considers, as a share of the budget. The
// inverse color transform adds the errors of three components, so an image is
// over the budget sooner with it. A photograph ends at a quarter to a half of
// the budget without it and an eighth to a quarter with it, more at the bottom
// of the quality scale.
const (
	searchTop      = 4.0
	searchTopColor = 2.4
)

// strayBits sets how much of the budget is left for a decoder whose arithmetic
// is not this one's: 2^-strayBits of the sample range, 1/32 of a count at 8
// bits. OpenJPEG works in 32-bit floating point, and its decode of 16-bit
// files with hard edges at full range was up to 5 counts in 65535 from this
// library's; OpenJPH's was 1. Without it a 64x64 color image whose worst error
// was 0.4957 counts here came back one count out through OpenJPEG.
const strayBits = 13

// ictErrorGain is how far the inverse color transform can carry an error of
// one count in each of Y, Cb and Cr into one output component: the largest sum
// of magnitudes in a row of its matrix (Equation G-6), that of blue.
const ictErrorGain = 1 + 1.772

// chooseSteps returns the step sizes and guard bits for the coefficients in
// parts, whose largest magnitude in each subband is bandMax.
//
// The base step is taken from a grid with ten points to an octave, which is
// also how the budget moves with quality, so the grids of two qualities are one
// grid. The step returned is the largest on it, no larger than searchTop
// allows, that keeps the error within the budget. A lower quality has a larger
// budget and a higher top, so the steps that would do for it include every one
// that would do for a higher quality, and its largest is no smaller. That
// holds only if the largest is what is found: the error does not fall evenly
// with the step, and a search that jumps to where it should be lands past it by
// a different amount at each quality. So every point is tried, from the top.
func (e *encoder) chooseSteps(parts []irrevPart, bandMax []float64, numRes, prec int) ([]codestream.StepSize, int) {
	quality := e.options.Quality
	color := e.numComponents >= 3 && e.mctApplies()
	top, room := searchTop, 1.0
	if color {
		top, room = searchTopColor, ictErrorGain
	}
	limit := errorBudget(quality, prec) - math.Ldexp(1, prec-strayBits)
	floor := idealStepSizes(numRes, quality, prec)
	for i := range floor {
		floor[i] = float64(floor[i] / room)
	}

	meter := newErrorMeter(parts, e.numComponents, color, numRes, prec)
	for down := 0; ; down++ {
		deltas := balancedStepSizes(float64(top*budgetBelow(quality, prec, down)), numRes)
		proven := true
		for i := range deltas {
			proven = proven && deltas[i] <= floor[i]
		}
		if proven {
			return fitSteps(packStepSizes(floor, numRes, prec), bandMax, numRes, prec)
		}
		steps, guard := fitSteps(packStepSizes(deltas, numRes, prec), bandMax, numRes, prec)
		if !meter.over(steps, limit) {
			return steps, guard
		}
	}
}

// fitSteps widens every step size by the same power of two until the indices
// fit and no subband declares more bit-planes than the block coder can place,
// and returns them with the guard bits they then need. Halving the exponent
// field doubles Δ_b, which drops one bit from every index and one from every
// Mb, and leaves Mb − (index bits) unchanged.
func fitSteps(steps []codestream.StepSize, bandMax []float64, numRes, prec int) ([]codestream.StepSize, int) {
	guard := guardBitsFor(bandMax, steps, numRes, prec)
	for indexBits(bandMax, steps, numRes, prec) > maxQuantIndexBits ||
		guard+maxStepExponent(steps)-1 > maxBandMb {
		widened := false
		for i := range steps {
			if steps[i].Exponent > 1 {
				steps[i].Exponent--
				widened = true
			}
		}
		if !widened {
			break
		}
		guard = guardBitsFor(bandMax, steps, numRes, prec)
	}
	return steps, guard
}

// errorMeter measures the error a set of step sizes causes in the samples.
//
// Everything after quantization is linear: the inverse wavelet, and the
// inverse color transform. So the error in the samples is what those make of
// the error in the coefficients, and neither the source samples nor the
// reconstructed ones are needed. What that leaves out is how far the forward
// and inverse color matrices, given to five digits, are from inverses of each
// other: at most 0.004 counts at 8 bits, and strayBits has room for it.
//
// It works through the image in blocks and stops at the first sample over the
// limit, so steps that are too large cost little to turn down. The block that
// turned down the last ones is looked at first. Steps are accepted only when
// every sample of every tile-component has been measured.
type errorMeter struct {
	numRes, prec int
	parts        []irrevPart
	bands        [][]codestream.SubbandRect // of each part, by subband index
	blocks       []errorBlock               // the ones that turned steps down last come first
	hot          errorBlock                 // the samples around the last one found over
	pool         sync.Pool                  // *errorScratch
}

// errorBlock is a rectangle of samples of one part, or of the three parts of a
// tile that share an inverse color transform.
type errorBlock struct {
	parts [3]int
	n     int // how many of parts are used
	r     dwt.Rect
}

// errorScratch is what measuring a block works in.
type errorScratch struct {
	synth [3]dwt.Region97
}

// The sizes of a block and of the patch tried before any block. A block is
// large enough that the samples around it, which its reconstruction needs too,
// are few beside its own.
const (
	errorBlockSize = 64
	errorPatchSize = 8
)

// newErrorMeter returns a meter for parts, which hold every tile of component
// 0, then every tile of component 1 and so on.
func newErrorMeter(parts []irrevPart, comps int, color bool, numRes, prec int) *errorMeter {
	m := &errorMeter{numRes: numRes, prec: prec, parts: parts, bands: make([][]codestream.SubbandRect, len(parts))}
	m.pool.New = func() any { return new(errorScratch) }
	tiles := len(parts) / comps
	for i, p := range parts {
		m.bands[i] = make([]codestream.SubbandRect, 3*(numRes-1)+1)
		codestream.ForEachSubbandAt(p.x0, p.y0, p.x1, p.y1, numRes, func(sb codestream.SubbandRect) {
			m.bands[i][sb.Index] = sb
		})
		b := errorBlock{parts: [3]int{i}, n: 1}
		if color && i < 3*tiles {
			if i >= tiles {
				continue
			}
			b = errorBlock{parts: [3]int{i, tiles + i, 2*tiles + i}, n: 3}
		}
		for y := p.y0; y < p.y1; y += errorBlockSize {
			for x := p.x0; x < p.x1; x += errorBlockSize {
				b.r = dwt.Rect{X0: x, Y0: y, X1: min(x+errorBlockSize, p.x1), Y1: min(y+errorBlockSize, p.y1)}
				m.blocks = append(m.blocks, b)
			}
		}
	}
	return m
}

// over reports whether steps move any sample by more than limit.
func (m *errorMeter) over(steps []codestream.StepSize, limit float64) bool {
	deltas := make([]float64, len(steps))
	for res := 0; res < m.numRes; res++ {
		for detail := 0; detail < 3 && (res > 0 || detail == 0); detail++ {
			i := codestream.BandIndex(res, detail)
			deltas[i] = steps[i].Delta(m.prec + codestream.BandGainLog2(res, detail))
		}
	}
	if m.hot.n > 0 && m.firstOver(&m.hot, deltas, limit) >= 0 {
		return true
	}

	// The blocks at the front are the likely ones, and are not worth a
	// goroutine; the rest are divided.
	front := min(4, len(m.blocks))
	for i := 0; i < front; i++ {
		if at := m.firstOver(&m.blocks[i], deltas, limit); at >= 0 {
			m.toFront(i, at)
			return true
		}
	}
	var found atomic.Int64
	inParallel(len(m.blocks)-front, func(i int) {
		if found.Load() != 0 {
			return
		}
		if at := m.firstOver(&m.blocks[front+i], deltas, limit); at >= 0 {
			found.CompareAndSwap(0, int64(front+i)*errorBlockSize*errorBlockSize+int64(at))
		}
	})
	if v := int(found.Load()); v != 0 {
		m.toFront(v/(errorBlockSize*errorBlockSize), v%(errorBlockSize*errorBlockSize))
		return true
	}
	return false
}

// toFront makes block i the first, and the patch of it around its sample at
// the one tried before any block.
func (m *errorMeter) toFront(i, at int) {
	b := m.blocks[i]
	copy(m.blocks[1:i+1], m.blocks[:i])
	m.blocks[0] = b

	x := b.r.X0 + at%(b.r.X1-b.r.X0) - errorPatchSize/2
	y := b.r.Y0 + at/(b.r.X1-b.r.X0) - errorPatchSize/2
	m.hot = b
	m.hot.r = dwt.Rect{X0: max(x, b.r.X0), Y0: max(y, b.r.Y0),
		X1: min(x+errorPatchSize, b.r.X1), Y1: min(y+errorPatchSize, b.r.Y1)}
}

// firstOver returns the index in b, row by row, of a sample that deltas move
// by more than limit, or -1 if there is none.
func (m *errorMeter) firstOver(b *errorBlock, deltas []float64, limit float64) int {
	s := m.pool.Get().(*errorScratch)
	defer m.pool.Put(s)
	var planes [3][]float64
	for i := 0; i < b.n; i++ {
		part := b.parts[i]
		p, bands := m.parts[part], m.bands[part]
		planes[i] = s.synth[i].Reconstruct(dwt.Rect{X0: p.x0, Y0: p.y0, X1: p.x1, Y1: p.y1}, m.numRes-1, b.r,
			func(dst []float64, res, detail, x, y int) {
				sb := codestream.BandIndex(res, detail)
				row := (bands[sb].Y0+y)*(p.x1-p.x0) + bands[sb].X0 + x
				quantizationErrors(dst, p.coefs[row:row+len(dst)], deltas[sb])
			})
	}
	if b.n == 3 {
		mct.InverseICT(planes[0], planes[1], planes[2])
	}
	for _, plane := range planes[:b.n] {
		for at, v := range plane {
			if math.Abs(v) > limit {
				return at
			}
		}
	}
	return -1
}

// quantizationErrors sets dst to what a decoder will have in place of each
// coefficient, less the coefficient.
func quantizationErrors(dst, coefs []float64, delta float64) {
	dst = dst[:len(coefs)]
	for i, v := range coefs {
		// On the magnitude, with the sign put back after: a branch on either
		// is one the processor guesses wrong half the time. An index n stands
		// for (2n+1)/2 steps, and 0 for none.
		a := math.Abs(v)
		n := int64(quantizeIndex(a, delta))
		diff := float64(float64(2*n+min(n, 1))*(delta/2)) - a
		dst[i] = math.Float64frombits(math.Float64bits(diff) ^ math.Float64bits(v)&(1<<63))
	}
}

// rangeLines is the fewest rows or columns inRanges gives a goroutine of its
// own.
const rangeLines = 32

// inRanges is a dwt.Share that uses as many goroutines as GOMAXPROCS allows
// and n is worth.
func inRanges(n int, f func(from, to int)) {
	ranges := min((n+rangeLines-1)/rangeLines, runtime.GOMAXPROCS(0))
	if ranges <= 1 {
		f(0, n)
		return
	}
	inParallel(ranges, func(i int) { f(i*n/ranges, (i+1)*n/ranges) })
}

// inParallel calls f for 0 to n-1 and returns when every call has, on as many
// goroutines as GOMAXPROCS allows.
func inParallel(n int, f func(i int)) {
	workers := min(n, runtime.GOMAXPROCS(0))
	if workers <= 1 {
		for i := 0; i < n; i++ {
			f(i)
		}
		return
	}
	next := make(chan int, n)
	for i := 0; i < n; i++ {
		next <- i
	}
	close(next)
	var wg sync.WaitGroup
	for ; workers > 0; workers-- {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				f(i)
			}
		}()
	}
	wg.Wait()
}
