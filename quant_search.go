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
// bits. It is headroom for decoders nobody here has measured, and not a bound.
// OpenJPEG can need more, and what it needs is worked out for each image: see
// openjpegHighpass.
const strayBits = 13

// OpenJPEG 2.5.4 scales the highpass coefficients of the inverse 9-7 by
// 13318/8192 (two_invK, src/lib/openjp2/dwt.c line 3363, "Historic value for 2
// / opj_invK"), where the standard's 2/K is 1.625786 (F.3.8.2), so each comes
// out at openjpegHighpass of its size, once along each axis it is highpass on.
// At five levels that moves a sample of the worst image by 2.4e-4 of the range,
// twice what strayBits leaves, and by more with more levels: a sample of an
// 8-bit image came back one count out at Quality 100 (defect 197).
//
// So a set of steps has to keep two errors within the budget: that of a decoder
// that follows the standard, less strayBits, and that of OpenJPEG, less
// openjpegRoom. The first always holds, so a file is within the budget in a
// decoder that uses the standard's value too, and stays so if OpenJPEG corrects
// its own.
const openjpegHighpass = 13318.0 / 8192 / 2 * 1.230174104914001

// What openjpegRoom leaves for, besides the constant.
const (
	// openjpegFloatBits is for 32-bit arithmetic: 2^-17 of the range, half a
	// count at 16 bits. It is a measurement with headroom, not a bound: the
	// most TestOpenJPEGsFloatsStayInTheirRoom finds is under a sixth of it.
	// That is on a replay of OpenJPEG's operations in test code, with a multiply
	// and add rounded twice and once, and not on a build of it, which may round
	// in another order (GCC's release build has -ffast-math).
	// TestReplayIsOpenJPEGsDecode holds the build installed to this room. Three
	// of 2.5.4 were tried: arm64 by clang and by GCC 16 with -ffast-math, and
	// x86-64 by clang with -ffast-math.
	openjpegFloatBits = 17

	// colorMismatch is how far the forward and inverse color matrices, given
	// to five digits, are from inverses of each other, as a share of the
	// range: a bound, reached in blue.
	colorMismatch = 1.615e-5

	// highpassSpread bounds, for each level, how much larger the highpass part
	// of an error can be in a sample than the error is in any, HH counted
	// twice. The most is 7.38, at the third level. That is computed for a tile
	// of any size and origin at the first five levels, which is a bound, and
	// for a sample of them at the sixth to the ninth, where it is 7.26:
	// TestHighpassSpreadIsABound.
	highpassSpread = 8

	// boundLevels is the most levels highpassSpread is proven for.
	boundLevels = 5
)

// openjpegRoom is how much of the budget is left for what replaying OpenJPEG's
// constant does not show: its 32-bit arithmetic, the color matrices, and the
// constant's effect on the error of quantization, which is no more than the
// budget in any sample.
//
// The last needs no ictErrorGain in color. The constant does the same linear
// thing to each of Y, Cb and Cr, so doing it before the inverse color transform
// is doing it to red, green and blue after, whose errors are the ones the budget
// is for.
func openjpegRoom(budget float64, levels, prec int, color bool) float64 {
	share := math.Ldexp(1, -openjpegFloatBits)
	if color {
		share += colorMismatch
	}
	return math.Ldexp(share, prec) + float64(budget*(highpassSpread*(1-openjpegHighpass)*float64(levels)))
}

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
	budget := errorBudget(quality, prec)
	limit := budget - math.Ldexp(1, prec-strayBits)
	floor := idealStepSizes(numRes, quality, prec)
	for i := range floor {
		floor[i] = float64(floor[i] / room)
	}

	meter := newErrorMeter(parts, e.numComponents, color, numRes, prec)
	meter.holdOpenJPEG(budget - openjpegRoom(budget, numRes-1, prec, color))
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
// other: at most 0.004 counts at 8 bits, and strayBits and openjpegRoom have
// room for it.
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
	openjpeg     float64                    // the most a sample of OpenJPEG's decode may be out
	constantMost float64                    // the most its constant can move a sample
	scales       [][]float64                // of each part, what openjpegScales returns
}

// errorBlock is a rectangle of samples of one part, or of the three parts of a
// tile that share an inverse color transform.
type errorBlock struct {
	parts [3]int
	n     int // how many of parts are used
	r     dwt.Rect

	replayed bool        // replayOpenJPEG has been asked about it
	moved    *movedBlock // nil where OpenJPEG's constant moves no sample enough to matter
}

// movedBlock is how far OpenJPEG's constant moves each sample of a rectangle,
// row by row, in each of the parts of its block. It is kept only for a block
// where that is more than strayBits leaves beyond openjpegRoom, and is a float64
// for each of its samples, so all of them are at most one more plane for each
// component. Every block that is replayed is kept where openjpegRoom, which
// grows with the budget, is itself more than strayBits leaves: at five levels,
// from Quality 45 down in gray and 47 in color, at 8 bits and more. Few are
// replayed there.
type movedBlock struct {
	r      dwt.Rect
	planes [3][]float64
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

// holdOpenJPEG has over hold OpenJPEG's error to openjpeg from then on, as well
// as the standard's to its limit.
//
// OpenJPEG's error in a sample is the standard's and what the constant does to
// the sample, which has to be worked out for the image. It is only where it
// could matter: a block whose largest error leaves room for the most the
// constant can do to any image needs no more, and at a low Quality that is
// nearly all of them.
func (m *errorMeter) holdOpenJPEG(openjpeg float64) {
	m.openjpeg = openjpeg
	m.constantMost = openjpegMost(m.numRes-1, m.prec)
	m.scales = make([][]float64, len(m.parts))
	for i, p := range m.parts {
		m.scales[i] = openjpegScales(p, m.numRes)
	}
}

// openjpegMost is the most OpenJPEG's constant can move a sample of any image:
// the samples are within half the range of its middle, and highpassSpread is
// how much larger their highpass part can be. That is proven to boundLevels, and
// past it there is no most.
func openjpegMost(levels, prec int) float64 {
	if levels > boundLevels {
		return math.Inf(1)
	}
	return math.Ldexp(highpassSpread*(1-openjpegHighpass)*float64(levels), prec-1)
}

// replayOpenJPEG works out how far OpenJPEG's constant moves each sample of b.
// It is done once for a block: what the constant does to the image does not
// depend on the steps, and openjpegRoom has what it does to their error.
//
// Where no sample moves by more than openjpeg-limit, an error within limit is
// within openjpeg after it, and there is nothing to keep.
func (m *errorMeter) replayOpenJPEG(b *errorBlock, limit float64) {
	b.replayed = true
	s := m.pool.Get().(*errorScratch)
	defer m.pool.Put(s)
	planes := m.reconstruct(s, b, func(dst, coefs []float64, part, band int) {
		scale := m.scales[part][band]
		for i, v := range coefs {
			dst[i] = float64(v * scale)
		}
	})
	most := 0.0
	for _, plane := range planes[:b.n] {
		for _, v := range plane {
			most = max(most, math.Abs(v))
		}
	}
	if most <= m.openjpeg-limit {
		return
	}
	b.moved = &movedBlock{r: b.r}
	for i, plane := range planes[:b.n] {
		b.moved.planes[i] = append([]float64(nil), plane...)
	}
}

// openjpegScales returns what OpenJPEG's constant adds to a coefficient of each
// subband of p, as a share of it. A row or column of one sample is not
// transformed, and OpenJPEG does not scale it.
func openjpegScales(p irrevPart, numRes int) []float64 {
	scales := make([]float64, 3*(numRes-1)+1)
	for res := 1; res < numRes; res++ {
		n := numRes - 1 - res
		across, down := openjpegHighpass, openjpegHighpass
		if codestream.CeilShift(p.x1, n)-codestream.CeilShift(p.x0, n) == 1 {
			across = 1
		}
		if codestream.CeilShift(p.y1, n)-codestream.CeilShift(p.y0, n) == 1 {
			down = 1
		}
		for detail, scale := range [3]float64{across, down, across * down} {
			scales[codestream.BandIndex(res, detail)] = scale - 1
		}
	}
	return scales
}

// reconstruct returns the samples of b in each of its parts that the inverse
// wavelet and color transform make of what fill puts in dst for coefs, a run of
// the coefficients of a part and band. They are valid until s is used again.
func (m *errorMeter) reconstruct(s *errorScratch, b *errorBlock, fill func(dst, coefs []float64, part, band int)) [3][]float64 {
	var planes [3][]float64
	for i := 0; i < b.n; i++ {
		part := b.parts[i]
		p, bands := m.parts[part], m.bands[part]
		planes[i] = s.synth[i].Reconstruct(dwt.Rect{X0: p.x0, Y0: p.y0, X1: p.x1, Y1: p.y1}, m.numRes-1, b.r,
			func(dst []float64, res, detail, x, y int) {
				sb := codestream.BandIndex(res, detail)
				row := (bands[sb].Y0+y)*(p.x1-p.x0) + bands[sb].X0 + x
				fill(dst, p.coefs[row:row+len(dst)], part, sb)
			})
	}
	if b.n == 3 {
		mct.InverseICT(planes[0], planes[1], planes[2])
	}
	return planes
}

// over reports whether steps move any sample by more than limit, or any sample
// of OpenJPEG's decode by more than holdOpenJPEG was given.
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
	// The block and the sample are kept apart: a number made of both passes
	// what an int of 32 bits holds at block 2^19.
	type sample struct{ block, at int }
	var found atomic.Pointer[sample] // nil while there is none
	inParallel(len(m.blocks)-front, func(i int) {
		if found.Load() != nil {
			return
		}
		if at := m.firstOver(&m.blocks[front+i], deltas, limit); at >= 0 {
			found.CompareAndSwap(nil, &sample{front + i, at})
		}
	})
	if v := found.Load(); v != nil {
		m.toFront(v.block, v.at)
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
	m.hot.replayed = true // it is a first look, and the block decides
	m.hot.r = dwt.Rect{X0: max(x, b.r.X0), Y0: max(y, b.r.Y0),
		X1: min(x+errorPatchSize, b.r.X1), Y1: min(y+errorPatchSize, b.r.Y1)}
}

// firstOver returns the index in b, row by row, of a sample that deltas move
// by more than limit, or OpenJPEG's decode of it by more than m.openjpeg, or -1
// if there is none.
func (m *errorMeter) firstOver(b *errorBlock, deltas []float64, limit float64) int {
	s := m.pool.Get().(*errorScratch)
	defer m.pool.Put(s)
	planes := m.reconstruct(s, b, func(dst, coefs []float64, _, band int) {
		quantizationErrors(dst, coefs, deltas[band])
	})
	most := 0.0
	for _, plane := range planes[:b.n] {
		for at, v := range plane {
			v = math.Abs(v)
			if v > limit {
				return at
			}
			most = max(most, v)
		}
	}
	if !b.replayed && most+m.constantMost > m.openjpeg {
		m.replayOpenJPEG(b, limit)
	}
	if b.moved == nil {
		return -1
	}
	for i, plane := range planes[:b.n] {
		w, stride := b.r.X1-b.r.X0, b.moved.r.X1-b.moved.r.X0
		moved := b.moved.planes[i][(b.r.Y0-b.moved.r.Y0)*stride+b.r.X0-b.moved.r.X0:]
		for at, v := range plane {
			if math.Abs(v+moved[at/w*stride+at%w]) > m.openjpeg {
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
//
// The ranges are as even as whole numbers let them be, the longer ones first. No
// product here is larger than n: i*n is past an int of 32 bits for a long image
// on many processors.
func inRanges(n int, f func(from, to int)) {
	ranges := min((n+rangeLines-1)/rangeLines, runtime.GOMAXPROCS(0))
	if ranges <= 1 {
		f(0, n)
		return
	}
	size, longer := n/ranges, n%ranges
	start := func(i int) int { return i*size + min(i, longer) }
	inParallel(ranges, func(i int) { f(start(i), start(i+1)) })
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
