package entropy

// Pool contracts.
//
// GetT1, GetHTDecoder and GetHTEncoder hand out an object that was last used
// for some other code-block, of some other size, in some other subband. The
// contract every caller relies on is that this makes no difference: a reused
// object must give the result a new one gives.
//
// These tests state that directly and without concurrency. One object is used
// for block A and then, resized exactly as Get resizes it, for block B; B's
// result must equal what a freshly constructed object produces for B. Every
// ordered pair of a set of deliberately mismatched shapes is tried, so a
// larger use is followed by a smaller one and the other way round.

import (
	"bytes"
	"fmt"
	"sync"
	"testing"
)

type auditBlock struct {
	name string
	w, h int
	band int
	data []int32
}

func auditBlockData(w, h, seed int, dense bool, maxBits uint) []int32 {
	s := uint32(seed)*2654435761 + 12345
	next := func() uint32 {
		s ^= s << 13
		s ^= s >> 17
		s ^= s << 5
		return s
	}
	out := make([]int32, w*h)
	for i := range out {
		if !dense && next()%7 != 0 {
			continue
		}
		v := int32(next() & (1<<maxBits - 1))
		if next()&1 == 0 {
			v = -v
		}
		out[i] = v
	}
	// Never all zero: an empty block is signalled by omission, not coded.
	out[len(out)-1] = int32(seed%5) + 1
	return out
}

func auditBlocks() []auditBlock {
	return []auditBlock{
		{"64x64-dense-20bit", 64, 64, BandLL, auditBlockData(64, 64, 1, true, 20)},
		{"8x8-sparse-3bit", 8, 8, BandHH, auditBlockData(8, 8, 2, false, 3)},
		{"4x64-dense-9bit", 4, 64, BandHL, auditBlockData(4, 64, 3, true, 9)},
		{"64x4-sparse-14bit", 64, 4, BandLH, auditBlockData(64, 4, 4, false, 14)},
		{"1x1", 1, 1, BandLL, auditBlockData(1, 1, 5, true, 6)},
		{"3x5-dense-2bit", 3, 5, BandHH, auditBlockData(3, 5, 6, true, 2)},
		{"32x32-sparse-27bit", 32, 32, BandHL, auditBlockData(32, 32, 7, false, 27)},
		{"64x64-sparse-1bit", 64, 64, BandLH, auditBlockData(64, 64, 8, false, 1)},
		{"2x2-dense-11bit", 2, 2, BandLL, auditBlockData(2, 2, 9, true, 11)},
		{"17x33-dense-5bit", 17, 33, BandHH, auditBlockData(17, 33, 10, true, 5)},
		{"64x1-dense-16bit", 64, 1, BandHL, auditBlockData(64, 1, 11, true, 16)},
	}
}

func auditNumBPS(data []int32) int {
	m := int32(0)
	for _, v := range data {
		if v < 0 {
			v = -v
		}
		if v > m {
			m = v
		}
	}
	n := 0
	for m > 0 {
		n++
		m >>= 1
	}
	return n
}

func auditHTSegment(t testing.TB, b auditBlock) []byte {
	t.Helper()
	e := NewHTEncoder(b.w, b.h)
	e.SetData(b.data)
	seg := e.Encode(b.band)
	if seg == nil {
		t.Fatalf("%s: HT encoder produced no segment", b.name)
	}
	return append([]byte(nil), seg...)
}

func auditT1Encode(t1 *T1, b auditBlock) ([]byte, []int) {
	t1.SetData(b.data)
	enc := t1.Encode(b.band)
	return append([]byte(nil), enc...), append([]int(nil), t1.TruncationPoints()...)
}

func auditEqualInts[T comparable](a, b []T) (int, bool) {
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

// TestAuditHTDecoderReuse: an HT decoder used for A and then for B decodes B
// exactly as a new decoder does, for every ordered pair of shapes. This is the
// property commit 985cdde restored (stale coefficients across pooled blocks).
func TestAuditHTDecoderReuse(t *testing.T) {
	blocks := auditBlocks()
	segs := make([][]byte, len(blocks))
	for i, b := range blocks {
		segs[i] = auditHTSegment(t, b)
		got := NewHTDecoder(b.w, b.h).Decode(segs[i], auditNumBPS(b.data), b.band)
		if i, ok := auditEqualInts(got, b.data); !ok {
			t.Fatalf("%s: a new decoder does not round-trip (first difference at %d)", b.name, i)
		}
	}
	d := NewHTDecoder(64, 64)
	for i, a := range blocks {
		for j, b := range blocks {
			d.Resize(a.w, a.h)
			d.Decode(segs[i], auditNumBPS(a.data), a.band)
			d.Resize(b.w, b.h)
			got := d.Decode(segs[j], auditNumBPS(b.data), b.band)
			if k, ok := auditEqualInts(got, b.data); !ok {
				t.Errorf("%s after %s: reused decoder differs from the source at sample %d", b.name, a.name, k)
			}
		}
	}
}

// TestAuditHTDecoderReuseAfterRejectedInput: the early returns of
// DecodeSegments must leave no trace of the previous block either. A decoder
// that last held a dense block and is then given a segment it rejects returns
// what a new decoder returns for that segment.
func TestAuditHTDecoderReuseAfterRejectedInput(t *testing.T) {
	blocks := auditBlocks()
	dense := blocks[0]
	seg := auditHTSegment(t, dense)
	bad := [][]byte{
		nil,
		{0x12},
		{0x00, 0x00},             // Scup 0: below the minimum
		{0xFF, 0xFF, 0xFF, 0xFF}, // Scup larger than the segment
		{0x31, 0x55, 0x9A, 0x02, 0x00},
		seg[:len(seg)/2],
		seg[:3],
	}
	for _, b := range blocks[1:] {
		for k, in := range bad {
			d := NewHTDecoder(64, 64)
			d.Resize(dense.w, dense.h)
			d.Decode(seg, 20, dense.band)
			d.Resize(b.w, b.h)
			got := append([]int32(nil), d.Decode(in, 8, b.band)...)
			want := NewHTDecoder(b.w, b.h).Decode(in, 8, b.band)
			if i, ok := auditEqualInts(got, want); !ok {
				t.Errorf("%s, rejected input %d: reused decoder differs from a new one at sample %d", b.name, k, i)
			}
			// And the wide entry point.
			d.Resize(dense.w, dense.h)
			d.Decode64(seg, 20, dense.band)
			d.Resize(b.w, b.h)
			got64 := append([]int64(nil), d.Decode64(in, 8, b.band)...)
			want64 := NewHTDecoder(b.w, b.h).Decode64(in, 8, b.band)
			if i, ok := auditEqualInts(got64, want64); !ok {
				t.Errorf("%s, rejected input %d: reused wide decoder differs from a new one at sample %d", b.name, k, i)
			}
		}
	}
}

// TestAuditHTDecoderWideNarrowReuse alternates the 64-bit and 32-bit entry
// points on one decoder. They write different buffers selected by a flag on
// the decoder, so the flag and both buffers have to be right after each.
func TestAuditHTDecoderWideNarrowReuse(t *testing.T) {
	blocks := auditBlocks()
	type wideBlock struct {
		auditBlock
		data64 []int64
		seg64  []byte
	}
	var wides []wideBlock
	for i, b := range blocks {
		w := wideBlock{auditBlock: b, data64: make([]int64, len(b.data))}
		for k, v := range b.data {
			w.data64[k] = int64(v) << uint(i%4*9) // up to 27 more bits: past int32
		}
		w.seg64 = EncodeCleanup64(w.data64, b.w, b.h)
		if w.seg64 == nil {
			t.Fatalf("%s: wide encoder produced no segment", b.name)
		}
		wides = append(wides, w)
	}
	segs := make([][]byte, len(blocks))
	for i, b := range blocks {
		segs[i] = auditHTSegment(t, b)
	}
	d := NewHTDecoder(64, 64)
	for i, a := range wides {
		for j, b := range blocks {
			// wide A, narrow B, wide A again
			d.Resize(a.w, a.h)
			got64 := d.Decode64(a.seg64, NumBitPlanes64(a.data64), a.band)
			if k, ok := auditEqualInts(got64, a.data64); !ok {
				t.Fatalf("wide %s (step %d,%d): differs from the source at %d", a.name, i, j, k)
			}
			d.Resize(b.w, b.h)
			got := d.Decode(segs[j], auditNumBPS(b.data), b.band)
			if k, ok := auditEqualInts(got, b.data); !ok {
				t.Errorf("narrow %s after wide %s: differs from the source at %d", b.name, a.name, k)
			}
			c := wides[(i+j+1)%len(wides)]
			d.Resize(c.w, c.h)
			got64 = d.Decode64(c.seg64, NumBitPlanes64(c.data64), c.band)
			if k, ok := auditEqualInts(got64, c.data64); !ok {
				t.Errorf("wide %s after narrow %s: differs from the source at %d", c.name, b.name, k)
			}
		}
	}
}

// TestAuditHTEncoderReuse: an HT encoder used for A and then for B writes the
// bytes a new encoder writes for B.
func TestAuditHTEncoderReuse(t *testing.T) {
	blocks := auditBlocks()
	want := make([][]byte, len(blocks))
	for i, b := range blocks {
		want[i] = auditHTSegment(t, b)
	}
	e := NewHTEncoder(64, 64)
	for _, a := range blocks {
		for j, b := range blocks {
			e.Resize(a.w, a.h)
			e.SetData(a.data)
			e.Encode(a.band)
			e.Resize(b.w, b.h)
			e.SetData(b.data)
			if got := e.Encode(b.band); !bytes.Equal(got, want[j]) {
				t.Errorf("%s after %s: reused encoder wrote %d bytes that differ from a new encoder's %d",
					b.name, a.name, len(got), len(want[j]))
			}
		}
	}
}

// TestAuditT1Reuse: the MQ block coder used for A and then for B writes the
// bytes and truncation points a new coder writes for B, and those bytes decode
// to B.
func TestAuditT1Reuse(t *testing.T) {
	blocks := auditBlocks()
	wantEnc := make([][]byte, len(blocks))
	wantTP := make([][]int, len(blocks))
	for i, b := range blocks {
		wantEnc[i], wantTP[i] = auditT1Encode(NewT1(b.w, b.h), b)
		dec := NewT1(b.w, b.h).Decode(wantEnc[i], auditNumBPS(b.data), b.band)
		if k, ok := auditEqualInts(dec, b.data); !ok {
			t.Fatalf("%s: a new T1 does not round-trip (first difference at %d)", b.name, k)
		}
	}
	t1 := NewT1(64, 64)
	for _, a := range blocks {
		for j, b := range blocks {
			t1.Resize(a.w, a.h)
			auditT1Encode(t1, a)
			t1.Resize(b.w, b.h)
			enc, tp := auditT1Encode(t1, b)
			if !bytes.Equal(enc, wantEnc[j]) {
				t.Errorf("%s after %s: reused T1 wrote %d bytes that differ from a new T1's %d",
					b.name, a.name, len(enc), len(wantEnc[j]))
			}
			if k, ok := auditEqualInts(tp, wantTP[j]); !ok {
				t.Errorf("%s after %s: truncation points differ at %d: %v, want %v", b.name, a.name, k, tp, wantTP[j])
			}
		}
	}
}

// TestAuditT1DecodeReuse: T1.Decode on an object that has already encoded or
// decoded something else. The decoders in this module construct a T1 per
// block today; this pins what pooling them would rely on.
func TestAuditT1DecodeReuse(t *testing.T) {
	blocks := auditBlocks()
	enc := make([][]byte, len(blocks))
	for i, b := range blocks {
		enc[i], _ = auditT1Encode(NewT1(b.w, b.h), b)
	}
	t1 := NewT1(64, 64)
	for i, a := range blocks {
		for j, b := range blocks {
			t1.Resize(a.w, a.h)
			if (i+j)%2 == 0 {
				auditT1Encode(t1, a)
			} else {
				t1.Decode(enc[i], auditNumBPS(a.data), a.band)
			}
			t1.Resize(b.w, b.h)
			got := t1.Decode(enc[j], auditNumBPS(b.data), b.band)
			if k, ok := auditEqualInts(got, b.data); !ok {
				t.Errorf("%s after %s: reused T1 decodes differently from the source at %d", b.name, a.name, k)
			}
		}
	}
}

// TestAuditSetDataShortInput: SetData copies what it is given and leaves the
// rest of the block as it was. On a new object the rest is zero; on a pooled
// one it is the previous block's coefficients, so the same call encodes
// different bytes depending on what the object did last.
//
// Every caller in this module passes exactly width*height samples, so nothing
// reaches this today. It is the same shape as the defects that did.
func TestAuditSetDataShortInput(t *testing.T) {
	blocks := auditBlocks()
	prev := blocks[0] // 64x64 dense
	b := blocks[1]    // 8x8
	short := b.data[:len(b.data)/2]
	short[0] = 3 // not all zero

	t.Run("HTEncoder", func(t *testing.T) {
		fresh := NewHTEncoder(b.w, b.h)
		fresh.SetData(short)
		want := append([]byte(nil), fresh.Encode(b.band)...)

		e := NewHTEncoder(64, 64)
		e.Resize(prev.w, prev.h)
		e.SetData(prev.data)
		e.Encode(prev.band)
		e.Resize(b.w, b.h)
		e.SetData(short)
		if got := e.Encode(b.band); !bytes.Equal(got, want) {
			t.Errorf("reused HT encoder wrote %d bytes for a half-filled block, a new one %d: "+
				"the unfilled half still holds the previous block", len(got), len(want))
		}
	})
	t.Run("T1", func(t *testing.T) {
		want, _ := auditT1Encode(NewT1(b.w, b.h), auditBlock{w: b.w, h: b.h, band: b.band, data: short})

		t1 := NewT1(64, 64)
		t1.Resize(prev.w, prev.h)
		auditT1Encode(t1, prev)
		t1.Resize(b.w, b.h)
		got, _ := auditT1Encode(t1, auditBlock{w: b.w, h: b.h, band: b.band, data: short})
		if !bytes.Equal(got, want) {
			t.Errorf("reused T1 wrote %d bytes for a half-filled block, a new one %d: "+
				"the unfilled half still holds the previous block", len(got), len(want))
		}
	})
}

// TestAuditEntropyPoolsRoundTrip goes through the pools themselves: Get, use
// on A, Put, Get, use on B. In one goroutine the second Get normally returns
// the object just Put, so this is the reuse the tests above construct by hand,
// as the callers actually perform it.
func TestAuditEntropyPoolsRoundTrip(t *testing.T) {
	blocks := auditBlocks()
	segs := make([][]byte, len(blocks))
	wantEnc := make([][]byte, len(blocks))
	wantTP := make([][]int, len(blocks))
	for i, b := range blocks {
		segs[i] = auditHTSegment(t, b)
		wantEnc[i], wantTP[i] = auditT1Encode(NewT1(b.w, b.h), b)
	}
	for i := range blocks {
		for j, b := range blocks {
			if err := auditPoolStep(blocks, segs, wantEnc, wantTP, i); err != nil {
				t.Fatal(err)
			}
			if err := auditPoolStep(blocks, segs, wantEnc, wantTP, j); err != nil {
				t.Errorf("%s after %s: %v", b.name, blocks[i].name, err)
			}
		}
	}
}

// auditPoolStep runs block i through all three pools the way the codec does —
// copying what it needs before the Put — and checks each result.
func auditPoolStep(blocks []auditBlock, segs, wantEnc [][]byte, wantTP [][]int, i int) error {
	b := blocks[i]

	d := GetHTDecoder(b.w, b.h)
	got := append([]int32(nil), d.Decode(segs[i], auditNumBPS(b.data), b.band)...)
	PutHTDecoder(d)
	if k, ok := auditEqualInts(got, b.data); !ok {
		return fmt.Errorf("pooled HT decoder: sample %d differs from the source", k)
	}

	e := GetHTEncoder(b.w, b.h)
	e.SetData(b.data)
	seg := append([]byte(nil), e.Encode(b.band)...)
	PutHTEncoder(e)
	if !bytes.Equal(seg, segs[i]) {
		return fmt.Errorf("pooled HT encoder: %d bytes differ from a new encoder's %d", len(seg), len(segs[i]))
	}

	t1 := GetT1(b.w, b.h)
	enc, tp := auditT1Encode(t1, b)
	PutT1(t1)
	if !bytes.Equal(enc, wantEnc[i]) {
		return fmt.Errorf("pooled T1: %d bytes differ from a new T1's %d", len(enc), len(wantEnc[i]))
	}
	if k, ok := auditEqualInts(tp, wantTP[i]); !ok {
		return fmt.Errorf("pooled T1: truncation points differ at %d", k)
	}
	return nil
}

// TestAuditEntropyPoolsConcurrent runs the same steps from many goroutines, on
// different blocks, so that objects move between them through the pools.
func TestAuditEntropyPoolsConcurrent(t *testing.T) {
	blocks := auditBlocks()
	segs := make([][]byte, len(blocks))
	wantEnc := make([][]byte, len(blocks))
	wantTP := make([][]int, len(blocks))
	for i, b := range blocks {
		segs[i] = auditHTSegment(t, b)
		wantEnc[i], wantTP[i] = auditT1Encode(NewT1(b.w, b.h), b)
	}
	const workers = 32
	rounds := 60
	if testing.Short() {
		rounds = 15
	}
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	start := make(chan struct{})
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			for r := 0; r < rounds; r++ {
				i := (w*3 + r*7) % len(blocks)
				if err := auditPoolStep(blocks, segs, wantEnc, wantTP, i); err != nil {
					errs <- fmt.Errorf("worker %d round %d, %s: %w", w, r, blocks[i].name, err)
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
