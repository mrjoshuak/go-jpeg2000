package jpeg2000

import (
	"fmt"
	"runtime"
	"sort"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/dwt"
)

// TestMeterFindsTheOneSampleOverInAnyBlock has one sample over the limit, in a
// block as far on as a long thin image has them: 2^19 blocks are a gray image
// of one row and 33,554,432 columns. The blocks before it hold nothing, so the
// meter costs its list of them and no samples.
//
// A block number times the 4,096 samples of a block is 2^31 at block 2^19 and
// 2^32 at block 2^20, which an int of 32 bits has as a negative number and as 0.
//
// The race detector is slow over so many blocks, and gets the last at the front
// and the first that a goroutine finds.
func TestMeterFindsTheOneSampleOverInAnyBlock(t *testing.T) {
	const size = errorBlockSize
	steps := []codestream.StepSize{{Exponent: 4}} // 16 counts at 8 bits, so a coefficient of 3 is taken for 0
	for _, c := range []struct {
		block, at int
		patch     dwt.Rect // what is around the sample, inside its block
	}{
		{3, 0, dwt.Rect{X1: 4, Y1: 4}},
		{4, 0, dwt.Rect{X1: 4, Y1: 4}},
		{1<<19 - 1, size*size - 1, dwt.Rect{X0: 59, Y0: 59, X1: 64, Y1: 64}},
		{1 << 19, 0, dwt.Rect{X1: 4, Y1: 4}},
		{1<<20 - 1, size*size - 1, dwt.Rect{X0: 59, Y0: 59, X1: 64, Y1: 64}},
		{1 << 20, 0, dwt.Rect{X1: 4, Y1: 4}},
		{1<<20 + 1, 0, dwt.Rect{X1: 4, Y1: 4}},
	} {
		if underRaceDetector && c.block > 4 {
			continue
		}
		t.Run(fmt.Sprintf("block %d, sample %d", c.block, c.at), func(t *testing.T) {
			part := irrevPart{coefs: make([]float64, size*size), x1: size, y1: size}
			m := newErrorMeter([]irrevPart{part}, 1, false, 1, 8)
			m.holdOpenJPEG(1)
			m.blocks = append(make([]errorBlock, c.block), m.blocks[0])

			if m.over(steps, 1) {
				t.Fatal("over the limit with no sample that is")
			}
			part.coefs[c.at] = 3
			if !m.over(steps, 1) {
				t.Fatal("not over the limit, and one sample is 3 counts out where 1 is allowed")
			}
			if m.blocks[0].n != 1 || m.blocks[c.block].n != 0 {
				t.Errorf("the block that is over was not made the first")
			}
			if m.hot.n != 1 || m.hot.r != c.patch {
				t.Errorf("the samples looked at first the next time are %v, want %v", m.hot.r, c.patch)
			}
		})
	}
}

// TestInRangesCoversEveryLineOnce asks for the ranges of as many rows or columns
// as an image can have on up to 2,048 processors, where their product is 2^31, 2^32
// and more. The ranges have to be in order, each hold a line, and cover 0 to n once:
// a line left out is one the wavelet transform does not reach.
func TestInRangesCoversEveryLineOnce(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))
	for _, c := range []struct{ n, procs, ranges int }{
		{0, 4, 1},
		{1, 4, 1},
		{32, 4, 1},
		{33, 4, 2},
		{100, 4, 4},
		{1000, 7, 7},
		{1<<26 - 1, 32, 32},
		{1 << 26, 32, 32}, // 2^31
		{1 << 20, 2048, 2048},
		{1 << 26, 64, 64}, // 2^32
		{1<<26 + 1, 64, 64},
		{1 << 28, 256, 256}, // 2^36
		{1<<28 - 1, 2048, 2048},
	} {
		t.Run(fmt.Sprintf("%d on %d", c.n, c.procs), func(t *testing.T) {
			runtime.GOMAXPROCS(c.procs)
			calls := make(chan [2]int, c.ranges+1)
			inRanges(c.n, func(from, to int) { calls <- [2]int{from, to} })
			close(calls)
			var got [][2]int
			for r := range calls {
				got = append(got, r)
			}
			if len(got) != c.ranges {
				t.Fatalf("%d ranges, want %d", len(got), c.ranges)
			}
			sort.Slice(got, func(i, j int) bool { return got[i][0] < got[j][0] })
			next := 0
			for i, r := range got {
				if r[0] != next || r[1] <= r[0] && c.n > 0 {
					t.Fatalf("range %d is %d to %d, and the lines before it end at %d", i, r[0], r[1], next)
				}
				if lines := r[1] - r[0]; lines != c.n/c.ranges && lines != c.n/c.ranges+1 {
					t.Fatalf("range %d has %d lines of %d in %d ranges", i, lines, c.n, c.ranges)
				}
				next = r[1]
			}
			if next != c.n {
				t.Fatalf("the ranges end at %d, want %d", next, c.n)
			}
		})
	}
}
