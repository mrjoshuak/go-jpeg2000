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
