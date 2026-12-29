package jpeg2000

import (
	"fmt"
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
