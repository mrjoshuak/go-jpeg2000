package entropy

import (
	"testing"
)

func TestT1_Encode(t *testing.T) {
	data := make([]int32, 16*16)
	for i := range data {
		data[i] = int32(i % 128)
		if i%5 == 0 {
			data[i] = -data[i]
		}
	}

	t1 := NewT1(16, 16)
	t1.SetData(data)
	encoded := t1.Encode(BandLL)

	if len(encoded) == 0 {
		t.Fatal("Encode returned empty result")
	}

	// Decode and verify roundtrip
	t1Dec := NewT1(16, 16)
	decoded := t1Dec.Decode(encoded, t1.numBPS, BandLL)
	for i := range data {
		if decoded[i] != data[i] {
			t.Errorf("position %d: got %d, want %d", i, decoded[i], data[i])
			break
		}
	}
}

func TestT1_Encode_LargerBlock(t *testing.T) {
	data := make([]int32, 64*64)
	for i := range data {
		data[i] = int32(i % 256)
		if i%3 == 0 {
			data[i] = -data[i]
		}
	}

	t1 := NewT1(64, 64)
	t1.SetData(data)
	encoded := t1.Encode(BandLL)

	if len(encoded) == 0 {
		t.Fatal("Encode returned empty result for 64x64 block")
	}

	// Decode and verify roundtrip
	t1Dec := NewT1(64, 64)
	decoded := t1Dec.Decode(encoded, t1.numBPS, BandLL)
	for i := range data {
		if decoded[i] != data[i] {
			t.Errorf("position %d: got %d, want %d", i, decoded[i], data[i])
			break
		}
	}
}

func TestT1_Encode_AllBandTypes(t *testing.T) {
	data := make([]int32, 32*32)
	for i := range data {
		data[i] = int32(i % 256)
	}

	bandTypes := []int{BandLL, BandHL, BandLH, BandHH}
	for _, bt := range bandTypes {
		t1 := NewT1(32, 32)
		t1.SetData(data)
		encoded := t1.Encode(bt)
		if len(encoded) == 0 {
			t.Errorf("Encode returned empty result for band type %d", bt)
			continue
		}

		// Decode and verify roundtrip for each band type
		t1Dec := NewT1(32, 32)
		decoded := t1Dec.Decode(encoded, t1.numBPS, bt)
		for i := range data {
			if decoded[i] != data[i] {
				t.Errorf("band %d position %d: got %d, want %d", bt, i, decoded[i], data[i])
				break
			}
		}
	}
}

func BenchmarkT1_Encode64(b *testing.B) {
	data := make([]int32, 64*64)
	for i := range data {
		data[i] = int32(i % 256)
		if i%3 == 0 {
			data[i] = -data[i]
		}
	}

	t1 := NewT1(64, 64)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t1.SetData(data)
		t1.Encode(BandLL)
	}
}

// TestT1_Encode_AllZeros: a code-block with no nonzero coefficient has no
// bit-planes to code. Encode returns nothing and leaves no truncation points,
// which is what the root encoder reads to leave the block out of its packet.
// The expectation is this library's own contract between the two.
func TestT1_Encode_AllZeros(t *testing.T) {
	t1 := NewT1(16, 16)
	t1.SetData(make([]int32, 16*16))
	if encoded := t1.Encode(BandLL); encoded != nil {
		t.Errorf("Encode returned %d bytes for a block of zeros, want none", len(encoded))
	}
	if tp := t1.TruncationPoints(); tp != nil {
		t.Errorf("Encode left %d truncation points for a block of zeros, want none", len(tp))
	}
}

// TestMQByteOutFollowsFigureC3 holds the encoder's byte-out to the BYTEOUT
// procedure of ISO/IEC 15444-1 Figure C.3, one case for each of its paths.
// The register and the byte before it are chosen, and every expected value
// is worked from the figure:
//
//   - the byte before is 0xFF: the next byte takes seven bits, C >> 20, and
//     the counter is 7 (the stuffed bit);
//   - no carry (C < 0x8000000): the next byte takes eight, C >> 19;
//   - a carry into a byte that does not become 0xFF: that byte is one more,
//     and the next takes eight bits of what is left;
//   - a carry that makes the byte before 0xFF: the carry bit is cleared and
//     the next byte takes seven.
func TestMQByteOutFollowsFigureC3(t *testing.T) {
	for _, c := range []struct {
		name            string
		before          byte
		c               uint32
		wantBefore, out byte
		wantC, wantCT   uint32
	}{
		{"after 0xFF", 0xFF, 0x0A5F1234, 0xFF, 0xA5, 0xF1234, 7},
		{"no carry", 0x12, 0x05A81234, 0x12, 0xB5, 0x01234, 8},
		{"carry", 0x12, 0x0DA81234, 0x13, 0xB5, 0x01234, 8},
		{"carry to 0xFF", 0xFE, 0x0DA81234, 0xFF, 0x5A, 0x81234, 7},
	} {
		buf := []byte{0x00, c.before, 0x00}
		bp, gotC, gotCT := mqByteOutLocal(buf, 1, c.c)
		if bp != 2 || buf[1] != c.wantBefore || buf[2] != c.out || gotC != c.wantC || gotCT != c.wantCT {
			t.Errorf("%s: byte before %#02x, C %#x: wrote %#02x at %d with the byte before now %#02x, C %#x, CT %d; Figure C.3 gives %#02x at 2, %#02x, %#x, %d",
				c.name, c.before, c.c, buf[2], bp, buf[1], gotC, gotCT, c.out, c.wantBefore, c.wantC, c.wantCT)
		}
	}
}
