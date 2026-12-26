package dwt

// Scratch-pool contracts.
//
// Every transform here borrows its working line from one of three pools and
// gives it back before returning; nothing a caller receives aliases a pooled
// buffer. What remains to go wrong is the other half of the contract: getIntBuf
// and its siblings return whatever the last borrower left, uncleared and
// possibly longer than asked for, so a transform is only correct if it writes
// every element it later reads.
//
// TestAuditScratchIsWrittenBeforeRead checks that by running each transform
// twice with the pools filled with two different sentinels: any read of an
// unwritten element makes the two results differ. TestAuditDWTConcurrent then
// runs the transforms from many goroutines, on different sizes, against their
// single-goroutine results.

import (
	"fmt"
	"math"
	"sync"
	"testing"
)

// auditDirtyPools fills buffers of all three scratch pools with a sentinel and
// returns them, so that the next borrowers receive them. It takes many at once
// so that they are distinct buffers rather than one buffer taken repeatedly.
func auditDirtyPools(sentinel int32) {
	const n, size = 12, 2048
	ints := make([][]int32, n)
	floats := make([][]float64, n)
	wides := make([][]int64, n)
	for i := 0; i < n; i++ {
		ints[i] = getIntBuf(size)
		floats[i] = getFloatBuf(size)
		wides[i] = getInt64Buf(size)
	}
	for i := 0; i < n; i++ {
		b := ints[i][:cap(ints[i])]
		for k := range b {
			b[k] = sentinel
		}
		f := floats[i][:cap(floats[i])]
		for k := range f {
			f[k] = float64(sentinel) * 1.5
		}
		w := wides[i][:cap(wides[i])]
		for k := range w {
			w[k] = int64(sentinel) << 20
		}
		putIntBuf(ints[i])
		putFloatBuf(floats[i])
		putInt64Buf(wides[i])
	}
}

type auditOp struct {
	name string
	run  func() []uint64
}

func auditInts(n, seed int, bits uint) []int32 {
	s := uint32(seed)*2654435761 + 97
	out := make([]int32, n)
	for i := range out {
		s ^= s << 13
		s ^= s >> 17
		s ^= s << 5
		out[i] = int32(s&(1<<bits-1)) - int32(1<<(bits-1))
	}
	return out
}

func auditBitsI32(d []int32) []uint64 {
	out := make([]uint64, len(d))
	for i, v := range d {
		out[i] = uint64(uint32(v))
	}
	return out
}

func auditBitsI64(d []int64) []uint64 {
	out := make([]uint64, len(d))
	for i, v := range d {
		out[i] = uint64(v)
	}
	return out
}

func auditBitsF64(d []float64) []uint64 {
	out := make([]uint64, len(d))
	for i, v := range d {
		out[i] = math.Float64bits(v)
	}
	return out
}

func auditFloats(d []int32) []float64 {
	out := make([]float64, len(d))
	for i, v := range d {
		out[i] = float64(v) / 3
	}
	return out
}

func auditWides(d []int32) []int64 {
	out := make([]int64, len(d))
	for i, v := range d {
		out[i] = int64(v) << 9
	}
	return out
}

// auditOps lists every pooled transform over a spread of lengths, origins and
// rectangle shapes. Each op builds its own input, so ops are independent.
func auditOps() []auditOp {
	var ops []auditOp
	add := func(name string, run func() []uint64) { ops = append(ops, auditOp{name, run}) }

	for _, n := range []int{1, 2, 3, 4, 5, 8, 9, 31, 64, 97, 255, 600} {
		for _, i0 := range []int{0, 1, 6, 13} {
			n, i0 := n, i0
			seed := n*31 + i0
			add(fmt.Sprintf("line53/n=%d/i0=%d", n, i0), func() []uint64 {
				d := auditInts(n, seed, 12)
				Forward53Line(d, n, i0)
				out := auditBitsI32(d)
				Inverse53Line(d, n, i0)
				return append(out, auditBitsI32(d)...)
			})
			add(fmt.Sprintf("line97/n=%d/i0=%d", n, i0), func() []uint64 {
				d := auditFloats(auditInts(n, seed, 12))
				Forward97Line(d, n, i0)
				out := auditBitsF64(d)
				Inverse97Line(d, n, i0)
				return append(out, auditBitsF64(d)...)
			})
			add(fmt.Sprintf("line53x64/n=%d/i0=%d", n, i0), func() []uint64 {
				d := auditWides(auditInts(n, seed, 30))
				Forward53Line64(d, n, i0)
				out := auditBitsI64(d)
				Inverse53Line64(d, n, i0)
				return append(out, auditBitsI64(d)...)
			})
		}
		n := n
		add(fmt.Sprintf("origin53/n=%d", n), func() []uint64 {
			d := auditInts(n, n, 12)
			Forward53(d, n)
			out := auditBitsI32(d)
			Inverse53(d, n)
			out = append(out, auditBitsI32(d)...)
			Forward53_32bit(d, n)
			out = append(out, auditBitsI32(d)...)
			Inverse53_32bit(d, n)
			return append(out, auditBitsI32(d)...)
		})
		add(fmt.Sprintf("origin97/n=%d", n), func() []uint64 {
			d := auditFloats(auditInts(n, n, 12))
			Forward97(d, n)
			out := auditBitsF64(d)
			Inverse97(d, n)
			return append(out, auditBitsF64(d)...)
		})
	}

	rects := []struct{ w, h, x0, y0, levels int }{
		{1, 1, 0, 0, 1}, {5, 3, 0, 0, 2}, {3, 5, 1, 1, 2}, {16, 16, 0, 0, 3}, {33, 17, 7, 3, 4},
		{17, 64, 0, 5, 5}, {64, 9, 11, 0, 3}, {70, 41, 96, 37, 5}, {2, 90, 1, 0, 2}, {128, 2, 0, 1, 2},
	}
	for _, r := range rects {
		r := r
		seed := r.w*131 + r.h
		tag := fmt.Sprintf("%dx%d@%d,%d/l=%d", r.w, r.h, r.x0, r.y0, r.levels)
		add("multi53/"+tag, func() []uint64 {
			d := auditInts(r.w*r.h, seed, 12)
			DecomposeMultiLevel53(d, r.w, r.h, r.levels)
			out := auditBitsI32(d)
			ReconstructMultiLevel53(d, r.w, r.h, r.levels)
			out = append(out, auditBitsI32(d)...)
			DecomposeMultiLevel53_32bit(d, r.w, r.h, r.levels)
			out = append(out, auditBitsI32(d)...)
			ReconstructMultiLevel53_32bit(d, r.w, r.h, r.levels)
			return append(out, auditBitsI32(d)...)
		})
		add("multi97/"+tag, func() []uint64 {
			d := auditFloats(auditInts(r.w*r.h, seed, 12))
			DecomposeMultiLevel97(d, r.w, r.h, r.levels)
			out := auditBitsF64(d)
			ReconstructMultiLevel97(d, r.w, r.h, r.levels)
			return append(out, auditBitsF64(d)...)
		})
		add("tile53/"+tag, func() []uint64 {
			d := auditInts(r.w*r.h, seed, 12)
			DecomposeMultiLevel53Tile(d, r.w, r.h, r.x0, r.y0, r.levels)
			out := auditBitsI32(d)
			ReconstructMultiLevel53Tile(d, r.w, r.h, r.x0, r.y0, r.levels)
			return append(out, auditBitsI32(d)...)
		})
		add("tile97/"+tag, func() []uint64 {
			d := auditFloats(auditInts(r.w*r.h, seed, 12))
			DecomposeMultiLevel97Tile(d, r.w, r.h, r.x0, r.y0, r.levels)
			out := auditBitsF64(d)
			ReconstructMultiLevel97Tile(d, r.w, r.h, r.x0, r.y0, r.levels)
			return append(out, auditBitsF64(d)...)
		})
		add("tile53x64/"+tag, func() []uint64 {
			d := auditWides(auditInts(r.w*r.h, seed, 30))
			DecomposeMultiLevel53Tile64(d, r.w, r.h, r.x0, r.y0, r.levels)
			out := auditBitsI64(d)
			ReconstructMultiLevel53Tile64(d, r.w, r.h, r.x0, r.y0, r.levels)
			return append(out, auditBitsI64(d)...)
		})
		add("single2D/"+tag, func() []uint64 {
			d := auditInts(r.w*r.h, seed, 12)
			forward2D53Stride(d, r.w, r.w, r.h)
			out := auditBitsI32(d)
			inverse2D53Stride(d, r.w, r.w, r.h)
			out = append(out, auditBitsI32(d)...)
			forward2D53Stride32bit(d, r.w, r.w, r.h)
			out = append(out, auditBitsI32(d)...)
			inverse2D53Stride32bit(d, r.w, r.w, r.h)
			out = append(out, auditBitsI32(d)...)
			f := auditFloats(d)
			forward2D97Stride(f, r.w, r.w, r.h, alone)
			out = append(out, auditBitsF64(f)...)
			inverse2D97Stride(f, r.w, r.w, r.h)
			return append(out, auditBitsF64(f)...)
		})
	}
	return ops
}

func auditSame(a, b []uint64) (int, bool) {
	if len(a) != len(b) {
		return -1, false
	}
	for i := range a {
		if a[i] != b[i] {
			return i, false
		}
	}
	return 0, true
}

// TestAuditDirtyPoolsReachBorrowers checks the instrument: after
// auditDirtyPools, a borrower really does receive a sentinel-filled buffer.
// Without this the test below could pass by never seeing a dirty buffer.
func TestAuditDirtyPoolsReachBorrowers(t *testing.T) {
	if poolPoison {
		// Put overwrites every buffer with its own sentinel, which replaces
		// this test's and is the stronger instrument.
		t.Skip("scratch buffers are poisoned on Put in this build")
	}
	seen := 0
	for try := 0; try < 20; try++ {
		auditDirtyPools(0x5A5A5A5A)
		a, b, c := getIntBuf(8), getFloatBuf(8), getInt64Buf(8)
		if a[3] == 0x5A5A5A5A && b[3] == float64(0x5A5A5A5A)*1.5 && c[3] == int64(0x5A5A5A5A)<<20 {
			seen++
		}
		putIntBuf(a)
		putFloatBuf(b)
		putInt64Buf(c)
	}
	// The race detector makes sync.Pool drop a quarter of what is put back, so
	// a borrower sometimes gets a new buffer; it must not be always.
	if seen < 10 {
		t.Fatalf("a borrower received a dirtied buffer in only %d of 20 tries", seen)
	}
}

// TestAuditScratchIsWrittenBeforeRead runs every transform with the pools
// holding two different sentinels. The results must not depend on which.
func TestAuditScratchIsWrittenBeforeRead(t *testing.T) {
	for _, op := range auditOps() {
		auditDirtyPools(0x5A5A5A5A)
		a := op.run()
		auditDirtyPools(-0x12345679)
		b := op.run()
		if i, ok := auditSame(a, b); !ok {
			t.Errorf("%s: result depends on what the scratch pool held (first difference at %d)", op.name, i)
		}
	}
}

// TestAuditDWTConcurrent runs every transform from many goroutines at once and
// compares each result with the one computed alone.
func TestAuditDWTConcurrent(t *testing.T) {
	ops := auditOps()
	want := make([][]uint64, len(ops))
	for i, op := range ops {
		want[i] = op.run()
	}
	const workers = 32
	per := 3 * len(ops)
	if testing.Short() {
		per = len(ops)
	}
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	start := make(chan struct{})
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			for r := 0; r < per; r++ {
				i := (w*len(ops)/workers + r*(2*w+1)) % len(ops)
				if k, ok := auditSame(ops[i].run(), want[i]); !ok {
					errs <- fmt.Errorf("worker %d, %s: differs from the sequential result at %d", w, ops[i].name, k)
					return
				}
			}
		}(w)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
