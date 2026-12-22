package entropy

import (
	"fmt"
	"testing"
)

// Benchmarks of clearing the flag array: the assembly routine each
// architecture had (clearFlags_neon, clearFlags_avx, behind clearFlagsFast)
// against Go's builtin clear. They exist to decide whether the assembly
// earns its place, and go when it does.
//
//	go test -run '^$' -bench 'BenchmarkClearFlags|BenchmarkBlockClear' -benchtime=0.5s -count=10 ./internal/entropy
//
// Both variants of every case run in the one binary, so the comparison is
// not between two layouts of the coding loops.

// clearSizes are the code-block shapes the flag array is cleared for: the
// squares from 4x4 to 64x64 and the two widest blocks ISO/IEC 15444-1 Table
// A.18 allows. The array holds (w+2)*(h+2) flags.
var clearSizes = []struct{ w, h int }{
	{4, 4}, {8, 8}, {16, 16}, {32, 32}, {64, 64}, {1024, 4}, {4, 1024},
}

// resizeBuiltin is T1.resize with the builtin clear in place of
// clearFlagsFast, and nothing else changed.
func (t *T1) resizeBuiltin(width, height int) {
	t.width = width
	t.height = height

	dataSize := width * height
	if cap(t.data) < dataSize {
		t.data = make([]int32, dataSize)
	} else {
		t.data = t.data[:dataSize]
	}

	flagsSize := (width + 2) * (height + 2)
	if cap(t.flags) < flagsSize {
		t.flags = make([]T1Flags, flagsSize)
	} else {
		t.flags = t.flags[:flagsSize]
		clear(t.flags)
	}
}

// TestResizeBuiltinClearsLikeResize checks the benchmark's stand-in against
// the function it stands in for: after either, every flag is zero.
func TestResizeBuiltinClearsLikeResize(t *testing.T) {
	for _, c := range clearSizes {
		for _, builtin := range []bool{false, true} {
			t1 := NewT1(c.w, c.h)
			for i := range t1.flags {
				t1.flags[i] = 0xFF
			}
			if builtin {
				t1.resizeBuiltin(c.w, c.h)
			} else {
				t1.resize(c.w, c.h)
			}
			if len(t1.flags) != (c.w+2)*(c.h+2) {
				t.Fatalf("%dx%d, builtin=%v: %d flags, want %d", c.w, c.h, builtin, len(t1.flags), (c.w+2)*(c.h+2))
			}
			for i, f := range t1.flags {
				if f != 0 {
					t.Fatalf("%dx%d, builtin=%v: flag %d is %#x after the resize", c.w, c.h, builtin, i, f)
				}
			}
		}
	}
}

// BenchmarkClearFlags is the clear alone.
func BenchmarkClearFlags(b *testing.B) {
	for _, c := range clearSizes {
		flags := make([]T1Flags, (c.w+2)*(c.h+2))
		name := fmt.Sprintf("%dx%d", c.w, c.h)
		b.Run(name+"/asm", func(b *testing.B) {
			b.SetBytes(int64(len(flags)))
			for i := 0; i < b.N; i++ {
				clearFlagsFast(flags)
			}
		})
		b.Run(name+"/builtin", func(b *testing.B) {
			b.SetBytes(int64(len(flags)))
			for i := 0; i < b.N; i++ {
				clear(flags)
			}
		})
	}
}

// BenchmarkBlockClearEncode is one code-block through the encoder as the
// root package drives it (resize a reused T1, load the coefficients, encode),
// with each way of clearing the flags in the resize.
func BenchmarkBlockClearEncode(b *testing.B) {
	for _, c := range blockCases {
		data := blockFixture(c.w, c.h, c.bits, c.zeroShare, 7)
		b.Run(c.name+"/asm", func(b *testing.B) {
			t1 := NewT1(c.w, c.h)
			b.SetBytes(int64(c.w * c.h))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				t1.resize(c.w, c.h)
				t1.SetData(data)
				t1.Encode(BandHL)
			}
		})
		b.Run(c.name+"/builtin", func(b *testing.B) {
			t1 := NewT1(c.w, c.h)
			b.SetBytes(int64(c.w * c.h))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				t1.resizeBuiltin(c.w, c.h)
				t1.SetData(data)
				t1.Encode(BandHL)
			}
		})
	}
}

// There is no decode benchmark here because there is nothing to compare: the
// decoder takes a new T1 for each code-block (NewT1, whose flags the
// allocator has zeroed) and DecodePasses clears them itself with a Go loop.
// clearFlagsFast has one caller, T1.resize, and resize is reached only from
// the encoder's GetT1 and from T1.Resize.
