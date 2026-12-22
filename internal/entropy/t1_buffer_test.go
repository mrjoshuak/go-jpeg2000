package entropy

import (
	"fmt"
	"testing"
)

// The MQ coder's output buffer.
//
// EncodeFast5 used to allocate mqEstimate bytes and never grow them, so a
// code-block that coded to more panicked with an index out of range. These
// tests hold the encoder to blocks past that size. Every expected value in
// this file is this library's own: what is asserted is that the encoder does
// not panic and that this package's decoder returns the block it was given,
// which is a round trip. That the bytes are the ones the standard asks for is
// asserted elsewhere, against OpenJPEG (t1_openjpeg_test.go and the gate).

// noiseBlock is a block of uniform noise in bits magnitude bit-planes with
// random signs. Noise is what costs an adaptive coder most without being
// built for the purpose: every decision is a coin toss, so nothing compresses.
func noiseBlock(w, h, bits int, seed uint32) []int32 {
	out := make([]int32, w*h)
	s := seed
	for i := range out {
		s = s*1664525 + 1013904223
		v := s ^ (s >> 13)
		s = s*1664525 + 1013904223
		mag := int32((v ^ s>>7) & (1<<bits - 1))
		if s&0x10000 != 0 {
			mag = -mag
		}
		out[i] = mag
	}
	return out
}

// encodeDecode encodes data as a w by h code-block and decodes the result,
// failing the test if the encoder panics or the block does not come back.
// It returns the size of the encoded block.
func encodeDecode(t *testing.T, name string, w, h, band int, data []int32) int {
	t.Helper()
	n, _ := encodeDecodeBuffer(t, name, w, h, band, data)
	return n
}

// encodeDecodeBuffer is encodeDecode, and also returns the length the
// encoder left its output buffer at, which is more than mqEstimate plus
// mqPlaneRoom only if the buffer grew.
func encodeDecodeBuffer(t *testing.T, name string, w, h, band int, data []int32) (size, buffer int) {
	t.Helper()
	var enc []byte
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("%s: the encoder panicked: %v", name, r)
			}
		}()
		t1 := NewT1(w, h)
		t1.SetData(data)
		enc = append([]byte(nil), t1.Encode(band)...)
		buffer = len(t1.mqBuf)
	}()
	got := NewT1(w, h).Decode(enc, auditNumBPS(data), band)
	for i := range data {
		if got[i] != data[i] {
			t.Fatalf("%s: coefficient %d of %d decodes to %d, want %d (%d bytes)", name, i, len(data), got[i], data[i], len(enc))
		}
	}
	return len(enc), buffer
}

// TestEncodeBlockPastTheEstimate encodes blocks of noise that code to more
// bytes than the buffer used to hold: shapes that hold the 4096 coefficients
// ISO/IEC 15444-1 Table A.18 allows a code-block, and two larger ones the T1
// type also accepts.
//
// Each case is checked to be past the estimate, so the test cannot pass by
// the buffer happening to be big enough. On the encoder as it was, the first
// of them is "index out of range [16384] with length 16384".
func TestEncodeBlockPastTheEstimate(t *testing.T) {
	cases := []struct{ w, h, bits, band int }{
		{64, 64, 30, BandLL}, {64, 64, 30, BandHL}, {64, 64, 30, BandLH}, {64, 64, 30, BandHH},
		{64, 64, 31, BandHH}, {1024, 4, 30, BandHL}, {4, 1024, 31, BandLH},
		{128, 32, 31, BandLL}, {32, 128, 30, BandHH},
		{128, 128, 16, BandHL}, {256, 256, 15, BandLH},
	}
	for i, c := range cases {
		name := fmt.Sprintf("%dx%d noise in %d planes, band %d", c.w, c.h, c.bits, c.band)
		n := encodeDecode(t, name, c.w, c.h, c.band, noiseBlock(c.w, c.h, c.bits, uint32(1+i)))
		est := mqEstimate(c.w, c.h)
		t.Logf("%s: %d bytes against an estimate of %d", name, n, est)
		if n <= est {
			t.Errorf("%s: %d bytes, which is inside the estimate of %d, so this case tests nothing", name, n, est)
		}
	}
}

// TestEncodeNoiseInsideTheEstimate holds the other side of the line the test
// above draws: 4096 coefficients of noise in 29 bit-planes or fewer code to
// less than the estimate, so noise is past it from 30 planes and no sooner.
// The comments on mqEstimate and on TestEncodeAdversarialBlock say so.
func TestEncodeNoiseInsideTheEstimate(t *testing.T) {
	for i, bits := range []int{16, 24, 28, 29} {
		name := fmt.Sprintf("64x64 noise in %d planes", bits)
		n := encodeDecode(t, name, 64, 64, BandHH, noiseBlock(64, 64, bits, uint32(1+i)))
		est := mqEstimate(64, 64)
		t.Logf("%s: %d bytes against an estimate of %d", name, n, est)
		if n >= est {
			t.Errorf("%s: %d bytes, which is not inside the estimate of %d", name, n, est)
		}
	}
}

// TestEncodeBlockGrowsItsBuffer checks that the growth is what carries a
// block past the estimate, and that it happens only there.
//
// The buffer starts at mqEstimate plus mqPlaneRoom and is checked before each
// bit-plane, so it grows when a bit-plane starts with more than the estimate
// already written. A block built to cost 21.7 KB does that with bit-planes
// still to code, so encodePlanes stops and is called again: the bytes written
// before the buffer was replaced have to survive the copy, and the coder has
// to carry on from the state it stopped in, both of which the decode in
// encodeDecodeBuffer checks. A block
// that stays inside the estimate has to leave the buffer at the size it
// started with.
func TestEncodeBlockGrowsItsBuffer(t *testing.T) {
	start := mqEstimate(64, 64) + mqPlaneRoom(64, 64)

	data, _, _ := costliestBlock(64, 64, 31, BandHH, mqStateValues())
	n, buffer := encodeDecodeBuffer(t, "64x64 built for cost in 31 planes", 64, 64, BandHH, data)
	if n <= mqEstimate(64, 64) {
		t.Fatalf("the built block codes to %d bytes, inside the estimate, so it cannot make the buffer grow", n)
	}
	if buffer <= start {
		t.Errorf("a block of %d bytes left the buffer at %d bytes, the %d it starts with or less: it did not grow", n, buffer, start)
	}

	n, buffer = encodeDecodeBuffer(t, "64x64 noise in 12 planes", 64, 64, BandHH, noiseBlock(64, 64, 12, 5))
	if buffer != start {
		t.Errorf("a block of %d bytes left the buffer at %d bytes, want the %d it starts with", n, buffer, start)
	}
}

// TestMQPlaneRoomIsTheDerivedBound checks mqPlaneRoom's arithmetic against
// the figures its comment derives it from: ten decisions for a column of a
// stripe, fifteen shifts a decision, a byte for every seven shifts, two bytes
// of flush and one for the index.
func TestMQPlaneRoomIsTheDerivedBound(t *testing.T) {
	for _, c := range [][2]int{{1, 1}, {1, 4}, {4, 4}, {5, 7}, {64, 64}, {64, 61}, {1024, 4}, {4, 1024}, {128, 128}} {
		w, h := c[0], c[1]
		columns := w * ((h + 3) / 4)
		shifts := columns * 10 * 15
		bytes := (shifts + 6) / 7 // the smallest whole number of bytes that is at least shifts/7
		if got, want := mqPlaneRoom(w, h), bytes+2+1; got != want {
			t.Errorf("mqPlaneRoom(%d, %d) = %d, want %d: %d columns of a stripe, %d shifts, %d bytes, the flush and the index", w, h, got, want, columns, shifts, bytes)
		}
	}
}

// mqStep is the MQ encoder's interval arithmetic for one decision (ISO/IEC
// 15444-1 C.2.4 to C.2.6), without the code register: the state a context at
// state s moves to when decision d is coded with interval register a, the
// register afterwards, and how many times it was shifted to renormalize.
func mqStep(s uint8, a uint32, d uint8) (ns uint8, na uint32, shifts int) {
	qe := mqQe[s]
	a -= qe
	if d == s&1 {
		if a&0x8000 != 0 {
			return s, a, 0
		}
		if a < qe {
			a = qe
		}
		ns = mqNMPS[s]
	} else {
		if a >= qe {
			a = qe
		}
		ns = mqNLPS[s]
	}
	for a&0x8000 == 0 {
		a <<= 1
		shifts++
	}
	return ns, a, shifts
}

// TestMQDecisionShiftsAtMostFifteen checks the step mqPlaneRoom's bound
// stands on, over every context state and every value of the interval
// register: no decision renormalizes by more than 15 shifts.
func TestMQDecisionShiftsAtMostFifteen(t *testing.T) {
	most := 0
	for s := 0; s < len(mqQe); s++ {
		for a := uint32(0x8000); a <= 0xFFFF; a++ {
			for d := uint8(0); d < 2; d++ {
				if _, _, n := mqStep(uint8(s), a, d); n > most {
					most = n
				}
			}
		}
	}
	if most != 15 {
		t.Errorf("a decision shifts the interval register up to %d places; mqPlaneRoom assumes 15", most)
	}
}

// mqStateValues returns what each context state is worth to someone choosing
// decisions to make the coder shift as much as it can.
//
// It is the relative value function of an average-cost problem: one context
// is asked for a decision, the cost is the shifts the decision causes, and
// the interval register the context finds next time is anywhere in
// [0x8000, 0xFFFF], the other contexts having moved it in between. Value
// iteration solves it. Choosing by "shifts now plus the value of the state
// this leaves" makes the encoder spend 1.33 bits a decision, where noise
// costs it 1.08. Looking ahead in one context with the register it leaves
// behind, which is exact for a block coded in a single context, does worse
// than noise on a real block.
func mqStateValues() *[94]float64 {
	var h [94]float64
	for it := 0; it < 200; it++ {
		var nh [94]float64
		for s := range nh {
			sum, n := 0.0, 0
			for a := uint32(0x8000); a <= 0xFFFF; a += 61 {
				best := -1.0
				for d := uint8(0); d < 2; d++ {
					ns, _, sh := mqStep(uint8(s), a, d)
					if v := float64(sh) + h[ns]; v > best {
						best = v
					}
				}
				sum += best
				n++
			}
			nh[s] = sum / float64(n)
		}
		base := nh[0]
		for s := range nh {
			nh[s] -= base
		}
		h = nh
	}
	return &h
}

// costliestBlock builds a code-block of numBPS bit-planes that is as
// expensive to code as this file knows how to make one.
//
// It walks the block as the coder does (D.3: significance propagation,
// magnitude refinement and cleanup for each bit-plane, in stripes of four
// rows) and, each time the walk reaches a decision, picks the value that
// costs more: the shifts it causes now plus what the state it leaves the
// context in is worth, from mqStateValues. The coefficients are whatever
// those decisions spell. It returns them with the number of decisions made
// and the shifts they caused, which is the size of the coded block in bits.
func costliestBlock(w, h, numBPS, band int, worth *[94]float64) (data []int32, decisions, shifts int) {
	t := NewT1(w, h)
	t.bandType = band
	a := uint32(0x8000)
	var ctxs [NumContexts]uint8
	resetContexts(&ctxs)
	pick := func(ctx int) int {
		s := ctxs[ctx]
		best, bestV := 0, -1.0
		for d := 0; d < 2; d++ {
			ns, _, sh := mqStep(s, a, uint8(d))
			if v := float64(sh) + worth[ns]; v > bestV {
				best, bestV = d, v
			}
		}
		var sh int
		ctxs[ctx], a, sh = mqStep(s, a, uint8(best))
		decisions++
		shifts += sh
		return best
	}
	mag := make([]int32, w*h)
	significant := func(x, y int, bit int32) {
		mag[y*w+x] |= bit
		ctx, pred := t.getSCContext(x, y)
		if pick(ctx)^pred != 0 {
			t.setFlag(x, y, T1SignNeg)
		}
		t.setFlag(x, y, T1Sig)
		t.updateNeighborFlags(x, y)
	}
	for bp := numBPS - 1; bp >= 0; bp-- {
		bit := int32(1) << bp
		for y0 := 0; y0 < h; y0 += 4 {
			for x := 0; x < w; x++ {
				for y := y0; y < y0+4 && y < h; y++ {
					if t.hasFlag(x, y, T1Sig) || !t.hasSignificantNeighbor(x, y) {
						continue
					}
					if pick(t.getZCContext(x, y, band)) != 0 {
						significant(x, y, bit)
					}
					t.setFlag(x, y, T1Visit)
				}
			}
		}
		for y0 := 0; y0 < h; y0 += 4 {
			for x := 0; x < w; x++ {
				for y := y0; y < y0+4 && y < h; y++ {
					if !t.hasFlag(x, y, T1Sig) || t.hasFlag(x, y, T1Visit) {
						continue
					}
					if pick(t.getMRContext(x, y)) != 0 {
						mag[y*w+x] |= bit
					}
					t.setFlag(x, y, T1Refine)
				}
			}
		}
		for y0 := 0; y0 < h; y0 += 4 {
			for x := 0; x < w; x++ {
				first := y0
				if t.canUseRunLength(x, y0, bp) {
					if pick(CtxRL) == 0 {
						continue
					}
					first = y0 + (pick(CtxUni)<<1 | pick(CtxUni))
					significant(x, first, bit)
					first++
				}
				for y := first; y < y0+4 && y < h; y++ {
					if t.hasFlag(x, y, T1Visit) {
						t.clearFlag(x, y, T1Visit)
						continue
					}
					if t.hasFlag(x, y, T1Sig) {
						continue
					}
					if pick(t.getZCContext(x, y, band)) != 0 {
						significant(x, y, bit)
					}
				}
			}
		}
	}
	for i, m := range mag {
		if t.hasFlag(i%w, i/w, T1SignNeg) {
			mag[i] = -m
		}
	}
	return mag, decisions, shifts
}

// TestEncodeAdversarialBlock encodes the most expensive blocks this file can
// build.
//
// Noise passes the estimate only from 30 bit-planes up, and the encoder is
// never handed that many: the irreversible path holds a quantization index
// to 28 bits (maxQuantIndexBits in the root package), and the reversible one
// to the sample depth and a few bits of filter gain. A block built against
// the coder passes it from 24 planes up, which is inside what the
// irreversible path produces. Every case of 4096 coefficients in 24 planes
// or more is checked to be past the estimate.
//
// The model's count of shifts is compared with the size of what the encoder
// wrote. That is what says the walk in costliestBlock is the encoder's walk:
// with a context or an order wrong, the decisions would cost the real coder
// something else.
func TestEncodeAdversarialBlock(t *testing.T) {
	worth := mqStateValues()
	for _, c := range []struct{ w, h, numBPS, band int }{
		{64, 64, 31, BandHL}, {64, 64, 28, BandHH}, {64, 64, 28, BandLL}, {64, 64, 24, BandLH},
		{1024, 4, 28, BandHL}, {4, 1024, 28, BandLH}, {256, 16, 25, BandHH}, {128, 32, 31, BandLL},
		{64, 64, 23, BandHH}, {64, 64, 20, BandLH}, {64, 64, 12, BandHH}, {64, 64, 1, BandLL},
		{32, 32, 28, BandHH}, {5, 7, 28, BandHL}, {128, 128, 13, BandHH},
	} {
		name := fmt.Sprintf("%dx%d built for cost in %d planes, band %d", c.w, c.h, c.numBPS, c.band)
		data, decisions, shifts := costliestBlock(c.w, c.h, c.numBPS, c.band, worth)
		if got := auditNumBPS(data); got != c.numBPS {
			t.Errorf("%s: the block has %d bit-planes", name, got)
			continue
		}
		n := encodeDecode(t, name, c.w, c.h, c.band, data)
		// Eight shifts make a byte, seven after a byte of 0xFF, and the
		// flush adds up to two.
		if lo, hi := shifts/8, shifts/8+shifts/800+4; n < lo || n > hi {
			t.Errorf("%s: %d bytes, and the model's %d shifts say %d to %d", name, n, shifts, lo, hi)
		}
		est := mqEstimate(c.w, c.h)
		t.Logf("%s: %d bytes against an estimate of %d; %d decisions at %.3f bits each", name, n, est, decisions, float64(shifts)/float64(decisions))
		if c.w*c.h == 4096 && c.numBPS >= 24 && n <= est {
			t.Errorf("%s: %d bytes is inside the estimate of %d, so this case tests nothing", name, n, est)
		}
	}
}

// TestEncodeBlockSeededSearch is a seeded search for a block the encoder
// mishandles: noise and built blocks over the legal shapes, every band, bit
// depths from 1 to 31 and densities from sparse to full, each one encoded and
// decoded. It reports the block that came closest to, or went furthest past,
// the estimate.
func TestEncodeBlockSeededSearch(t *testing.T) {
	rounds := 150
	if testing.Short() {
		rounds = 40
	}
	shapes := [][2]int{{64, 64}, {32, 32}, {16, 16}, {4, 4}, {1024, 4}, {4, 1024}, {256, 16}, {16, 256}, {128, 32}, {8, 512}, {64, 61}, {63, 64}, {37, 5}, {1, 1}, {1, 64}, {64, 1}, {3, 1024}}
	worth := mqStateValues()
	s := uint32(20261219)
	next := func(n int) int {
		s = s*1664525 + 1013904223
		return int((s >> 8) % uint32(n))
	}
	var top float64
	var topName string
	for i := 0; i < rounds; i++ {
		sh := shapes[next(len(shapes))]
		w, h := sh[0], sh[1]
		bits := 1 + next(31)
		band := next(4)
		var data []int32
		var name string
		if next(8) == 0 {
			data, _, _ = costliestBlock(w, h, bits, band, worth)
			name = fmt.Sprintf("round %d: %dx%d built for cost in %d planes, band %d", i, w, h, bits, band)
		} else {
			seed := uint32(next(1 << 20))
			data = noiseBlock(w, h, bits, seed)
			// Thin the noise: zero a share of the coefficients, in runs or
			// singly, so the run-length and zero-coding paths are reached.
			share, run := next(100), 1+next(40)
			for j := 0; j < len(data); j += run {
				if next(100) < share {
					for k := j; k < j+run && k < len(data); k++ {
						data[k] = 0
					}
				}
			}
			name = fmt.Sprintf("round %d: %dx%d noise in %d planes, seed %d, %d%% zeroed in runs of %d, band %d", i, w, h, bits, seed, share, run, band)
		}
		n := encodeDecode(t, name, w, h, band, data)
		if r := float64(n) / float64(mqEstimate(w, h)); r > top {
			top, topName = r, name
		}
	}
	t.Logf("largest against the estimate: %.3f of it, %s", top, topName)
}

// FuzzT1EncodeDecode builds a code-block from arbitrary bytes, encodes it and
// decodes it. The encoder must not panic and the block must come back.
//
// Run with: go test -fuzz=FuzzT1EncodeDecode -fuzztime=60s ./internal/entropy
func FuzzT1EncodeDecode(f *testing.F) {
	f.Add(uint8(6), uint8(6), uint8(31), uint8(3), []byte{0xFF, 0x00, 0xA5, 0x5A, 0x01})
	f.Add(uint8(10), uint8(2), uint8(30), uint8(1), []byte{0x80, 0x7F, 0x33})
	f.Add(uint8(2), uint8(10), uint8(16), uint8(2), []byte{0x01})
	f.Add(uint8(0), uint8(0), uint8(1), uint8(0), []byte{})
	f.Fuzz(func(t *testing.T, xcb, ycb, bits, band uint8, seed []byte) {
		// Exponents as Table A.18 bounds them: each from 0 to 10 here, where
		// the standard starts at 2, and at most 4096 coefficients.
		we, he := int(xcb%11), int(ycb%11)
		for we+he > 12 {
			if we >= he {
				we--
			} else {
				he--
			}
		}
		w, h := 1<<we, 1<<he
		planes := 1 + int(bits%31)
		data := make([]int32, w*h)
		if len(seed) > 0 {
			// The bytes are the high bytes of the coefficients, repeated,
			// and a generator they seed fills in the rest.
			s := uint32(len(seed))
			for i := range data {
				s = (s+uint32(seed[i%len(seed)]))*1664525 + 1013904223
				v := int32(uint32(seed[i%len(seed)])<<24|s>>8) >> (31 - planes)
				if v == -1<<planes {
					v++
				}
				data[i] = v
			}
		}
		encodeDecode(t, fmt.Sprintf("%dx%d in %d planes, band %d", w, h, planes, band%4), w, h, int(band%4), data)
	})
}
