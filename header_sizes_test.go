package jpeg2000

import (
	"bytes"
	"runtime"
	"testing"
	"time"
)

// These tests hold reader costs that follow from how often a header repeats
// something, where header_extremes_test.go holds what one header's fields
// declare. Each runs its call under a heap guard of its own.

// withMainSegments returns cs with seg written at the end of its main
// header, before the first SOT.
func withMainSegments(cs, seg []byte) []byte {
	p := firstSOT(cs)
	out := append([]byte{}, cs[:p]...)
	out = append(out, seg...)
	return append(out, cs[p:]...)
}

// costOf runs f under a heap guard of limit bytes and returns what it
// allocated, how long it took and its error.
func costOf(what string, limit uint64, f func() error) (alloc uint64, took time.Duration, err error) {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	underHeapGuard(what, limit, func() { err = f() })
	took = time.Since(start)
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc, took, err
}

// TestTLMSegmentsAreJoinedOnce: TLM segments are one list in the order of
// their Ztlm (A.7.1), and the parser joined the list again at each segment,
// copying all the segments before it. 256 segments of four entries each, 3
// KB of TLM, cost DecodeMetadata about 2 MiB; the entries are 8 KiB, and
// the list made once is as much again.
func TestTLMSegmentsAreJoinedOnce(t *testing.T) {
	var seg []byte
	for z := 0; z < 256; z++ {
		// Ltlm 12: Ztlm, Stlm 0 (no tile index, two-byte lengths), four
		// lengths.
		seg = append(seg, 0xFF, 0x55, 0, 12, byte(z), 0)
		seg = append(seg, make([]byte, 8)...)
	}
	cs := withMainSegments(baseHeader(64, 64).codestream(), seg)
	alloc, _, err := costOf("256 TLM segments", 64<<20, func() error {
		_, err := DecodeMetadata(bytes.NewReader(cs))
		return err
	})
	if err != nil {
		t.Fatalf("DecodeMetadata: %v", err)
	}
	if limit := uint64(256<<10) * allocBudgetScale; alloc > limit {
		t.Errorf("a %d-byte codestream with 256 TLM segments cost DecodeMetadata %d KiB, past %d", len(cs), alloc>>10, limit>>10)
	}
}

// TestTheTilePartScanWalksASegmentOnce: the decoder finds tile-parts by
// looking for SOT and walking the marker segments after it to SOD. Here
// every segment is itself an SOT segment and none leads to SOD, so each is a
// candidate whose walk fails, and each walk went on through every segment
// after it: 0.19 s for 16,000 of them, 16 times that for each fourfold
// count. 96,000, 1.1 MB, took about 7 s. A walk now stops where an earlier
// one has already been.
func TestTheTilePartScanWalksASegmentOnce(t *testing.T) {
	s := baseHeader(64, 64)
	s.tiles = 0
	cs := s.codestream()
	cs = cs[:len(cs)-2]
	for k := 0; k < 96000; k++ {
		// SOT, Lsot 10, Isot 0, Psot 0, TPsot 0, TNsot 1.
		cs = append(cs, 0xFF, 0x90, 0, 10, 0, 0, 0, 0, 0, 0, 0, 1)
	}
	cs = append(cs, 0xFF, 0xD9)
	_, took, _ := costOf("96,000 SOT segments with no SOD", 256<<20, func() error {
		_, err := Decode(bytes.NewReader(cs))
		return err
	})
	if limit := time.Second * allocBudgetScale; took > limit {
		t.Errorf("decoding %d bytes of SOT segments that reach no SOD took %v, past %v", len(cs), took, limit)
	}
}

// TestCountingTheResolutionsStopsAtTheRefusal: before it sets a tile up, a
// decode counts the resolutions of components of every tile with data, to
// refuse a codestream with more than maxDecodedResolutions of them and fewer
// bytes than their packets. It counted every tile to the end before
// deciding: 4,096 tiles of one sample, 16,384 components and 33 resolutions,
// 110 KB, took 11.8 s to be refused. The sums only grow, and the count
// stops once they decide.
func TestCountingTheResolutionsStopsAtTheRefusal(t *testing.T) {
	s := baseHeader(64, 64)
	s.xtsiz, s.ytsiz = 1, 1
	s.comps, s.levels = 16384, 32
	s.tiles = 64 * 64
	s.data = []byte{0}
	cs := s.codestream()
	_, took, err := costOf("4,096 tiles of 16,384 components", 256<<20, func() error {
		_, err := DecodeFloat(bytes.NewReader(cs))
		return err
	})
	if err == nil {
		t.Fatal("DecodeFloat decoded 4,096 tiles of 16,384 components from 110 KB")
	}
	if limit := 2 * time.Second * allocBudgetScale; took > limit {
		t.Errorf("a %d-byte codestream took %v to be refused (%v), past %v", len(cs), took, err, limit)
	}
}
