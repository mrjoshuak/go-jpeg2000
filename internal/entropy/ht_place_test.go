package entropy

import "testing"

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
		got, truncated, need, _ := NewHTDecoder(w, h).DecodePlaced(seg, planes, maxExponent-2)
		if want := 7 + max(planes, 1) - 1; need != want { // the largest is 64
			t.Errorf("%d planes: the block is said to need %d bit-planes, want %d", planes, need, want)
		}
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
		got, need, _ := NewHTDecoder(2, 2).DecodePlaced64(seg64, planes, maxExponent-2)
		if want := 35 + planes - 1; need != want {
			t.Errorf("wide, %d planes: the block is said to need %d bit-planes, want %d", planes, need, want)
		}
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

	for _, c := range []struct {
		v     int64
		shift uint
		want  int64
	}{
		{5, 1, 11},
		{-5, 3, -44},
		{1 << 29, 1, 1<<30 + 1},
		{1, 30, 1<<30 + 1<<29},
		{1, 40, 1<<40 + 1<<39},
		{-3, 61, -(3<<61 + 1<<60)},
	} {
		if got := placeHT(c.v, c.shift); got != c.want {
			t.Errorf("placeHT(%d, %d): %d, want %d", c.v, c.shift, got, c.want)
		}
	}
}

// TestHTDecodePlacedCountsWhatABlockNeeds holds the count a caller refuses a
// block by: that of the block's own largest magnitude, so that the last one an
// int32 holds is returned and the next is told, and a block of zeros or one
// that is empty needs none wherever it is placed.
func TestHTDecodePlacedCountsWhatABlockNeeds(t *testing.T) {
	encode := func(v ...int32) []byte {
		enc := NewHTEncoder(2, 2)
		enc.SetData(v)
		return enc.Encode()
	}
	for _, c := range []struct {
		name         string
		seg          []byte
		planes, need int
	}{
		{"seven bits, 25 planes", encode(100, 0, -127, 3), 25, 31},
		{"seven bits, 26 planes", encode(100, 0, -127, 3), 26, 32},
		{"one bit, 31 planes", encode(0, 0, -1, 0), 31, 31},
		{"one bit, 38 planes", encode(0, 0, -1, 0), 38, 38},
		{"no segment", nil, 38, 0},
	} {
		got, _, need, _ := NewHTDecoder(2, 2).DecodePlaced(c.seg, c.planes, maxExponent-2)
		if need != c.need {
			t.Errorf("%s: needs %d bit-planes, want %d", c.name, need, c.need)
		}
		if c.need != 31 {
			continue
		}
		if want := -int32(1 << (c.need - 1)); got[2] > want {
			t.Errorf("%s: the largest coefficient is %d, want %d or below", c.name, got[2], want)
		}
	}

	// Coded to its last bit and past an int32 all the same.
	seg := EncodeCleanup64([]int64{1 << 34, 0, 0, 3}, 2, 2)
	if _, _, need, _ := NewHTDecoder(2, 2).DecodePlaced(seg, 1, maxExponent-2); need != 35 {
		t.Errorf("a coefficient of 2^34 with one plane left: needs %d bit-planes, want 35", need)
	}

	// The count is the block's own and not that of the one before it.
	d := NewHTDecoder(2, 2)
	d.DecodePlaced(encode(100, 0, -127, 3), 26, maxExponent-2)
	if _, _, need, _ := d.DecodePlaced(encode(0, 0, -1, 0), 2, maxExponent-2); need != 2 {
		t.Errorf("a decoder used again: needs %d bit-planes, want 2", need)
	}
	if _, _, need, _ := d.DecodePlaced(nil, 2, maxExponent-2); need != 0 {
		t.Errorf("a decoder used again on no segment: needs %d bit-planes, want 0", need)
	}
}
