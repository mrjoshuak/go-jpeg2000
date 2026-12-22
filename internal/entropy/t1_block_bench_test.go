package entropy

import (
	"fmt"
	"testing"
)

// Benchmarks of the Part 1 block coder on one code-block, which is the unit
// the encoder and decoder spend their time in. They are what the December
// 2026 decisions about this package were measured with: slice indexing
// against unsafe.Pointer in EncodeFast5, the growing output buffer, and the
// builtin clear against assembly for the flag array.
//
//	go test -run '^$' -bench 'BenchmarkBlock(Encode|Decode)' -benchtime=1s -count=6 ./internal/entropy

// blockFixture builds one code-block of wavelet-like coefficients: sign and
// magnitude, with the given number of magnitude bits and the given share of
// zeros, which is what decides how much of each pass is skipped.
func blockFixture(w, h, bits int, zeroShare uint32, seed uint32) []int32 {
	out := make([]int32, w*h)
	s := seed
	for i := range out {
		s = s*1664525 + 1013904223
		if (s>>8)%100 < zeroShare {
			continue
		}
		mag := int32((s >> 16) & ((1 << bits) - 1))
		// Most coefficients are small: fold the magnitude toward zero.
		mag = mag * mag >> bits
		if s&1 != 0 {
			mag = -mag
		}
		out[i] = mag
	}
	return out
}

var blockCases = []struct {
	name      string
	w, h      int
	bits      int
	zeroShare uint32
}{
	{"64x64/dense/10bit", 64, 64, 10, 0},
	{"64x64/sparse/10bit", 64, 64, 10, 70},
	{"64x64/dense/14bit", 64, 64, 14, 0},
	{"32x32/dense/10bit", 32, 32, 10, 0},
	{"16x16/dense/10bit", 16, 16, 10, 0},
	{"4x4/dense/10bit", 4, 4, 10, 0},
	{"1024x4/dense/10bit", 1024, 4, 10, 0},
}

// BenchmarkBlockEncode is one code-block through the encoder as the root
// package drives it: resize a reused T1, which clears its flags, load the
// coefficients, encode.
func BenchmarkBlockEncode(b *testing.B) {
	for _, c := range blockCases {
		data := blockFixture(c.w, c.h, c.bits, c.zeroShare, 7)
		b.Run(c.name, func(b *testing.B) {
			t1 := NewT1(c.w, c.h)
			b.SetBytes(int64(c.w * c.h))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				t1.Resize(c.w, c.h)
				t1.SetData(data)
				t1.Encode(BandHL)
			}
		})
	}
}

// BenchmarkBlockDecode is one code-block through the decoder, every pass.
func BenchmarkBlockDecode(b *testing.B) {
	for _, c := range blockCases {
		data := blockFixture(c.w, c.h, c.bits, c.zeroShare, 7)
		enc := NewT1(c.w, c.h)
		enc.SetData(data)
		coded := append([]byte(nil), enc.Encode(BandHL)...)
		numBPS := auditNumBPS(data)
		b.Run(c.name, func(b *testing.B) {
			t1 := NewT1(c.w, c.h)
			if got, _ := t1.DecodePasses(coded, numBPS, NumPasses(numBPS), BandHL, 0); fmt.Sprint(got) != fmt.Sprint(data) {
				b.Fatal("the fixture does not decode to itself")
			}
			b.SetBytes(int64(c.w * c.h))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				t1.DecodePasses(coded, numBPS, NumPasses(numBPS), BandHL, 0)
			}
		})
	}
}
