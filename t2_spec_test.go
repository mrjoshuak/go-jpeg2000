package jpeg2000

import (
	"bytes"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// Two things the packet layer takes straight from ISO/IEC 15444-1 Annex B,
// asserted on the code that reads and writes packets. Both were asserted
// before only on a second packet layer in internal/tcd and a bit reader and
// writer in internal/bio, which no codestream ever went through; the cases
// came over when those were deleted, and every expected value here is worked
// from the clause named and not taken from either implementation.

// TestPacketWalkOrdersB12 holds forEachPacket to the five progression orders
// of B.12.1 for a tile with two layers, two resolutions and two components
// and one precinct in each resolution, where the position loops of the last
// three orders have a single step. The expected sequences are the loop nests
// of B.12.1.1 to B.12.1.5 written out.
func TestPacketWalkOrdersB12(t *testing.T) {
	type pk struct{ l, r, c, p int }
	cases := []struct {
		name  string
		order codestream.ProgressionOrder
		want  []pk
	}{
		// B.12.1.1: for each layer, for each resolution, for each component.
		{"LRCP", codestream.LRCP, []pk{
			{0, 0, 0, 0}, {0, 0, 1, 0}, {0, 1, 0, 0}, {0, 1, 1, 0},
			{1, 0, 0, 0}, {1, 0, 1, 0}, {1, 1, 0, 0}, {1, 1, 1, 0},
		}},
		// B.12.1.2: for each resolution, for each layer, for each component.
		{"RLCP", codestream.RLCP, []pk{
			{0, 0, 0, 0}, {0, 0, 1, 0}, {1, 0, 0, 0}, {1, 0, 1, 0},
			{0, 1, 0, 0}, {0, 1, 1, 0}, {1, 1, 0, 0}, {1, 1, 1, 0},
		}},
		// B.12.1.3: for each resolution, for each position, for each
		// component, for each layer.
		{"RPCL", codestream.RPCL, []pk{
			{0, 0, 0, 0}, {1, 0, 0, 0}, {0, 0, 1, 0}, {1, 0, 1, 0},
			{0, 1, 0, 0}, {1, 1, 0, 0}, {0, 1, 1, 0}, {1, 1, 1, 0},
		}},
		// B.12.1.4: for each position, for each component, for each
		// resolution, for each layer.
		{"PCRL", codestream.PCRL, []pk{
			{0, 0, 0, 0}, {1, 0, 0, 0}, {0, 1, 0, 0}, {1, 1, 0, 0},
			{0, 0, 1, 0}, {1, 0, 1, 0}, {0, 1, 1, 0}, {1, 1, 1, 0},
		}},
		// B.12.1.5: for each component, for each position, for each
		// resolution, for each layer.
		{"CPRL", codestream.CPRL, []pk{
			{0, 0, 0, 0}, {1, 0, 0, 0}, {0, 1, 0, 0}, {1, 1, 0, 0},
			{0, 0, 1, 0}, {1, 0, 1, 0}, {0, 1, 1, 0}, {1, 1, 1, 0},
		}},
	}
	one := func(res, comp int) int { return 1 }
	pos := newPosInfo(0, 0, 8, 8, 2, 2,
		func(int) (int, int) { return 1, 1 }, func(int) (int, int) { return 15, 15 })
	for _, c := range cases {
		var got []pk
		forEachPacket(c.order, 2, 2, 2, one, pos, func(l, r, comp, p int) bool {
			got = append(got, pk{l, r, comp, p})
			return true
		})
		if len(got) != len(c.want) {
			t.Errorf("%s: visited %d packets, want %d: %v", c.name, len(got), len(c.want), got)
			continue
		}
		for i := range c.want {
			if got[i] != c.want[i] {
				t.Errorf("%s: packet %d is layer %d, resolution %d, component %d, precinct %d; B.12.1 puts layer %d, resolution %d, component %d, precinct %d there",
					c.name, i, got[i].l, got[i].r, got[i].c, got[i].p, c.want[i].l, c.want[i].r, c.want[i].c, c.want[i].p)
				break
			}
		}
	}
}

// TestPacketHeaderBitStuffingB101 holds the packet-header bit writer and
// reader to the stuffing rule of B.10.1: a byte that follows one of 0xFF
// carries seven bits under a zero, and a header may not end on 0xFF, so the
// stuffed bit is sent in a byte of its own if the header would have.
//
// Each case is a string of header bits and the bytes B.10.1 packs them
// into, worked by hand. The reader is then given those bytes and has to
// return the bits, followed by the zeros the last byte was padded with.
func TestPacketHeaderBitStuffingB101(t *testing.T) {
	cases := []struct {
		name string
		bits string
		want []byte
	}{
		{"three bits, padded to a byte", "101", []byte{0xA0}},
		{"one whole byte", "10101010", []byte{0xAA}},
		{"a byte of 0xFF, then seven bits fill the next", "11111111" + "1111111", []byte{0xFF, 0x7F}},
		{"a byte of 0xFF, then four bits padded to seven", "11111111" + "1111", []byte{0xFF, 0x78}},
		{"a header that ends on 0xFF", "11111111", []byte{0xFF, 0x00}},
		{"sixteen ones: eight, seven, and one in a third byte", "1111111111111111", []byte{0xFF, 0x7F, 0x80}},
		{"0xFF in the middle", "00000000" + "11111111" + "0000000" + "11111111", []byte{0x00, 0xFF, 0x00, 0xFF, 0x00}},
	}
	for _, c := range cases {
		var w pktWriter
		for _, b := range c.bits {
			w.writeBit(uint32(b - '0'))
		}
		w.flush()
		if !bytes.Equal(w.buf, c.want) {
			t.Errorf("%s: the writer packed %q into % X, and B.10.1 packs it into % X", c.name, c.bits, w.buf, c.want)
		}

		r := &pktReader{data: c.want}
		for i, b := range c.bits {
			if got := r.readBit(); got != uint32(b-'0') {
				t.Errorf("%s: the reader's bit %d of % X is %d, want %c", c.name, i, c.want, got, b)
				break
			}
		}
		if r.overrun {
			t.Errorf("%s: the reader ran past % X reading the %d bits it holds", c.name, c.want, len(c.bits))
		}
	}

	// After the header the reader is aligned to the next byte. A header whose
	// last byte of bits is 0xFF is followed by the byte that holds the
	// stuffed bit, and the alignment has to step over it: the packet body
	// begins after it, not in it.
	r := &pktReader{data: []byte{0xFF, 0x00, 0xA5}}
	if got := r.readBits(8); got != 0xFF {
		t.Fatalf("the reader's first eight bits of FF 00 A5 are %#x, want 0xff", got)
	}
	r.align()
	if r.pos != 2 {
		t.Errorf("after a header that ends on 0xFF the reader is at byte %d, want 2: the byte after the stuffed one", r.pos)
	}

	// A header that stops inside a byte is aligned to the end of that byte.
	r = &pktReader{data: []byte{0xA0, 0xA5}}
	r.readBits(3)
	r.align()
	if r.pos != 1 {
		t.Errorf("after three header bits the reader is at byte %d, want 1", r.pos)
	}
}
