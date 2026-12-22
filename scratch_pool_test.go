//go:build !race && !j2kpoison

package jpeg2000

import (
	"bytes"
	"runtime"
	"runtime/debug"
	"testing"
	"time"
)

// TestAScratchBufferLeftInThePoolCostsALaterDecodeNoTime decodes an image of
// one row, 2^20 samples wide, and then, with no collection between, an image
// of 16,384 components of one sample, and holds the second to the time it
// takes from empty pools.
//
// The wavelet transforms keep their scratch in a pool at the size of the
// widest line they have been given, and hand it to whatever decode asks
// next: after the row, each of the 16,384 components is given 4 MiB to
// transform one sample in. That costs nothing as long as nothing is done to
// the whole of a buffer, and this is what holds it. It was found in the
// build that does do something to the whole of one: under the j2kpoison tag
// and under the race detector a buffer is overwritten when it goes back to
// its pool, to catch a transform that reads what it did not write, and there
// this sequence took 24 seconds where the components alone take 0.2. Those
// two builds pay that by design, so the test is not in them. In an ordinary
// build it is 81 ms from empty pools and from 82 to 98 after the row.
//
// It is run on one processor and with the collector off, because a pool
// keeps what it is given for each processor and empties itself across
// collections, and the measurement is of a buffer that is still there. The
// control says that it is: a second decode of the row, straight after the
// first, has to allocate at least 4 MiB less than the first did, which is
// the row's scratch coming back out of the pool.
func TestAScratchBufferLeftInThePoolCostsALaterDecodeNoTime(t *testing.T) {
	row := baseHeader(1<<20, 1)
	row.data = []byte{0} // one empty packet (B.10.3), so the tile is opened
	many := baseHeader(1, 1)
	many.comps, many.data = 16384, []byte{0}
	rowCS, manyCS := row.codestream(), many.codestream()

	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	decode := func(what string, cs []byte, width, comps int) (time.Duration, uint64) {
		t.Helper()
		var took time.Duration
		var img *FloatImage
		var err error
		grew := allocatedBy(func() {
			underHeapGuard(t.Name()+", "+what, 512<<20, func() {
				start := time.Now()
				img, err = DecodeFloat(bytes.NewReader(cs))
				took = time.Since(start)
			})
		})
		if err != nil {
			t.Fatalf("%s: DecodeFloat: %v", what, err)
		}
		if img.Width != width || img.Height != 1 || len(img.Components) != comps {
			t.Fatalf("%s: decoded %dx%d in %d components; the header says %dx1 in %d",
				what, img.Width, img.Height, len(img.Components), width, comps)
		}
		return took, grew
	}
	emptyPools := func() {
		// A pool keeps what it holds through one collection and not two.
		runtime.GC()
		runtime.GC()
	}

	// The components from empty pools, the best of three.
	alone := time.Duration(1 << 62)
	for i := 0; i < 3; i++ {
		emptyPools()
		took, _ := decode("the components alone", manyCS, 1, 16384)
		alone = min(alone, took)
	}

	// The same after the row. Three tries, so that one stall on a busy
	// machine is not taken for a cost; a cost is there every time, and one
	// of ten times the limit is not tried again.
	limit := 4*alone + 100*time.Millisecond
	var after time.Duration
	for try := 0; try < 3; try++ {
		emptyPools()
		_, first := decode("the row", rowCS, 1<<20, 1)
		_, second := decode("the row again", rowCS, 1<<20, 1)
		if second+4<<20 > first {
			t.Fatalf("the row cost %d KiB and then %d KiB: its scratch, 4 MiB for a line of 2^20, did not come back "+
				"out of the pool, so nothing here says what a buffer left there costs", first>>10, second>>10)
		}
		after, _ = decode("the components after the row", manyCS, 1, 16384)
		if after <= limit || after > 10*limit {
			break
		}
	}
	t.Logf("16,384 components decode in %v from empty pools and in %v after an image of one row", alone, after)
	if after > limit {
		t.Errorf("16,384 components took %v after an image of one row of 2^20 samples and %v from empty pools: "+
			"the scratch the row left in the pool is costing the decode that is handed it", after, alone)
	}
}
