package entropy

import (
	"math"
	"testing"
)

// TestHTDecodePlaced holds the placement of an HT cleanup pass that ends
// above the lowest bit-plane to the arithmetic the two texts give.
//
// With planes bit-planes left to the block, the pass's magnitude mu is worth
// mu * 2^(planes-1): ISO/IEC 15444-15 7.6 makes its bits the magnitude bits
// MSB_1 to MSB_(S_blk+1), and ISO/IEC 15444-1 Equation E-1 gives MSB_i the
// weight 2^(M_b - i). A coefficient whose low planes were not decoded is
// reconstructed at q + r 2^(M_b - N_b) (Equations E-6 and E-8), and with r =
// 1/2 that adds 2^(planes-2). So 5 with two planes left is 5*2 + 1 = 11, and
// with four it is 5*8 + 4 = 44; zero stays zero, having no interval to be in
// the middle of.
//
// The same values are what a reference decoder holds: it stores (v_n + 2) <<
// (p - 1) with v_n + 2 = 2*mu + 1, which is twice the numbers here.
func TestHTDecodePlaced(t *testing.T) {
	const w, h = 8, 8
	src := make([]int32, w*h)
	for i := range src {
		switch i % 4 {
		case 0:
			src[i] = int32(i + 1)
		case 1:
			src[i] = -int32(i + 3)
		case 2:
			src[i] = 0
		default:
			src[i] = 5
		}
	}
	enc := NewHTEncoder(w, h)
	enc.SetData(src)
	seg := enc.Encode()
	if seg == nil {
		t.Fatal("the encoder produced no segment")
	}
	for planes := -1; planes <= 4; planes++ {
		got, truncated := NewHTDecoder(w, h).DecodePlaced(seg, planes)
		for i, v := range src {
			want, mark := v, false
			if planes > 1 && v != 0 {
				m := v
				if m < 0 {
					m = -m
				}
				m = m<<(planes-1) + 1<<(planes-2)
				if v < 0 {
					m = -m
				}
				want, mark = m, true
			}
			if got[i] != want {
				t.Fatalf("%d planes: coefficient %d is %d, want %d (the pass holds %d)", planes, i, got[i], want, v)
			}
			if (truncated != nil && truncated[i]) != mark {
				t.Fatalf("%d planes: coefficient %d (%d) marked as holding its half: %v, want %v", planes, i, v, !mark, mark)
			}
		}
		if planes <= 1 && truncated != nil {
			t.Errorf("%d planes: a block coded to its last bit has coefficients marked", planes)
		}
	}

	// The wide word, for coefficients past 32 bits.
	src64 := []int64{1 << 34, -(1<<34 + 7), 0, 3}
	seg64 := EncodeCleanup64(src64, 2, 2)
	if seg64 == nil {
		t.Fatal("the encoder produced no wide segment")
	}
	for planes := 1; planes <= 3; planes++ {
		got := NewHTDecoder(2, 2).DecodePlaced64(seg64, planes)
		for i, v := range src64 {
			want := v
			if planes > 1 && v != 0 {
				m := v
				if m < 0 {
					m = -m
				}
				m = m<<(planes-1) + 1<<(planes-2)
				if v < 0 {
					m = -m
				}
				want = m
			}
			if got[i] != want {
				t.Fatalf("wide, %d planes: coefficient %d is %d, want %d", planes, i, got[i], want)
			}
		}
	}

	// A magnitude that no longer fits its word is held at the word's end and
	// keeps its sign: a block coded to the standard cannot hold one, and a
	// wrapped one would come back with the other sign.
	for _, c := range []struct {
		v     int64
		shift uint
		limit int64
		want  int64
	}{
		{5, 1, math.MaxInt32, 11},
		{-5, 3, math.MaxInt32, -44},
		{1 << 29, 1, math.MaxInt32, 1<<30 + 1},
		{1 << 29, 2, math.MaxInt32, math.MaxInt32},
		{-(1 << 29), 2, math.MaxInt32, -math.MaxInt32},
		{1, 31, math.MaxInt32, math.MaxInt32},
		{1, 40, math.MaxInt32, math.MaxInt32},
		{1, 40, math.MaxInt64, 1<<40 + 1<<39},
		{-3, 61, math.MaxInt64, -(3<<61 + 1<<60)},
		{4, 61, math.MaxInt64, math.MaxInt64},
		{1, 63, math.MaxInt64, math.MaxInt64},
		{1, 200, math.MaxInt64, math.MaxInt64},
		{math.MinInt64, 1, math.MaxInt64, -math.MaxInt64},
	} {
		if got := placeHT(c.v, c.shift, c.limit); got != c.want {
			t.Errorf("placeHT(%d, %d) within %d: %d, want %d", c.v, c.shift, c.limit, got, c.want)
		}
	}
}
