package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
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
// allocated and its error.
func costOf(what string, limit uint64, f func() error) (alloc uint64, err error) {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	underHeapGuard(what, limit, func() { err = f() })
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc, err
}

// clockFloor is the least a measure adds up to before it is taken. A clock
// that ticks every half millisecond, as the one on Windows does, reads a
// shorter run as nothing: a control of a third of a millisecond came back
// as 0s there, and no time is within any number of times nothing.
const clockFloor = 50 * time.Millisecond

// timesControl reports whether one run of f takes no more than times what
// one run of control takes, with the least time each took. A cost is held
// to a control timed in the same run and not to a fixed time, which a busy
// machine goes past with nothing wrong in the code. Each is run as many
// times in a row as add up to clockFloor, and its time is that over the
// count. The two are timed in turn, so that both see the machine as it is
// then, each run under a heap guard of limit bytes; and again, up to three
// rounds, only while f is over, the least of each kept. A stall is not
// taken for a cost, and a cost is not waited for more than three times.
func timesControl(what string, limit uint64, times int, control, f func() error) (took, base time.Duration, ok bool) {
	timed := func(what string, g func() error) time.Duration {
		for runs := 1; ; runs *= 4 {
			runtime.GC()
			start := time.Now()
			for i := 0; i < runs; i++ {
				underHeapGuard(what, limit, func() { _ = g() })
			}
			if all := time.Since(start); all >= clockFloor || runs >= 1<<14 {
				return all / time.Duration(runs)
			}
		}
	}
	took, base = time.Duration(1<<62), time.Duration(1<<62)
	for round := 0; round < 3; round++ {
		base = min(base, timed(what+", the control", control))
		took = min(took, timed(what, f))
		if took <= time.Duration(times)*base {
			return took, base, true
		}
	}
	return took, base, false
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
	alloc, err := costOf("256 TLM segments", 64<<20, func() error {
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
// count. A walk now stops where an earlier one has already been.
//
// What is held is a count: the walks from every candidate in turn, as the
// scan makes them, step on each segment once between them. When each walks
// the rest they step on 8,002,000 for 4,000 segments.
//
// The count does not say that a decode makes its walks in one scan, so the
// decode is timed too. Its control is the same 4,000 segments as COM segments
// in the header of one tile-part: one candidate and one walk through all of
// them, which no candidate after it can repeat. The SOT segments take about
// as long, and the limit is ten times. A longer run decides nothing more, and
// makes a scan that walks the rest again wait as the square of its length:
// with 96,000 segments a failing test took more than 300 s to say so.
func TestTheTilePartScanWalksASegmentOnce(t *testing.T) {
	const n = 4000
	segments := func(marker byte, candidates int) []byte {
		s := baseHeader(64, 64)
		s.tiles = 0
		cs := s.codestream()
		cs = cs[:len(cs)-2]
		for k := 0; k < n; k++ {
			m := byte(0x90)
			if k >= candidates {
				m = marker
			}
			// SOT, Lsot 10, Isot 0, Psot 0, TPsot 0, TNsot 1; a COM
			// carries the same ten bytes.
			cs = append(cs, 0xFF, m, 0, 10, 0, 0, 0, 0, 0, 0, 0, 1)
		}
		return append(cs, 0xFF, 0xD9)
	}
	cs, control := segments(0x90, n), segments(0x64, 1)

	scan := tilePartScan{cs: cs, limit: lastTilePartEnd(cs), tiles: 1}
	first, steps := firstSOT(cs), 0
	for k := 0; k < n; k++ {
		if _, fault := scan.header(first + 12*k + 12); fault == nil {
			t.Fatalf("the walk from SOT segment %d of %d reached an SOD, and there is none", k, n)
		}
		steps += len(scan.walked)
	}
	if steps != n {
		t.Errorf("the walks from %d SOT segments that reach no SOD stepped on %d segments between them, past one each", n, steps)
	}

	took, base, ok := timesControl("4,000 SOT segments with no SOD", 256<<20, 10,
		func() error { _, err := Decode(bytes.NewReader(control)); return err },
		func() error { _, err := Decode(bytes.NewReader(cs)); return err })
	t.Logf("%v, and the control %v: %.1f times", took, base, float64(took)/float64(base))
	if !ok {
		t.Errorf("decoding %d bytes of SOT segments that reach no SOD took %v, and the same segments as COM in one "+
			"tile-part header %v: past ten times", len(cs), took, base)
	}
}

// TestCountingTheResolutionsStopsAtTheRefusal: before it sets a tile up, a
// decode counts the resolutions of components of every tile with data, to
// refuse a codestream with more than maxDecodedResolutions of them and fewer
// bytes than their packets. It counted every tile to the end before
// deciding: 4,096 tiles of one sample, 16,384 components and 33 resolutions,
// 110 KB, took 11.8 s to be refused. The sums only grow, and the count
// stops once they decide.
//
// The refusal says how many tiles were counted, and that is what is held
// here, not a time. Every tile has its one sample in each component at its
// full resolution, so each tile counted adds at least 16,384 resolutions and
// as many packets, and the sums decide by the tile that takes them past
// maxDecodedResolutions.
func TestCountingTheResolutionsStopsAtTheRefusal(t *testing.T) {
	s := baseHeader(64, 64)
	s.xtsiz, s.ytsiz = 1, 1
	s.comps, s.levels = 16384, 32
	s.tiles = 64 * 64
	s.data = []byte{0}
	cs := s.codestream()
	_, err := costOf("4,096 tiles of 16,384 components", 256<<20, func() error {
		_, err := DecodeFloat(bytes.NewReader(cs))
		return err
	})
	if err == nil {
		t.Fatal("DecodeFloat decoded 4,096 tiles of 16,384 components from 110 KB")
	}
	m := regexp.MustCompile(`the (\d+) tile\(s\) counted`).FindStringSubmatch(err.Error())
	if m == nil {
		t.Fatalf("DecodeFloat refused a %d-byte codestream with %v, which does not say how many tiles it counted", len(cs), err)
	}
	counted, _ := strconv.Atoi(m[1])
	if most := maxDecodedResolutions/16384 + 1; counted > most {
		t.Errorf("a %d-byte codestream was refused after %d tiles were counted, and %d decide it (%v)", len(cs), counted, most, err)
	}
}

// tileHeaderCodestream writes tiles tiles of 8x8 samples and comps
// components, each tile in parts tile-parts whose headers hold a QCC for
// component 0, and an RGN for it where rgn is set, and data bytes of data.
func tileHeaderCodestream(comps, tiles, parts, data int, rgn bool) []byte {
	s := baseHeader(uint32(tiles*8), 8)
	s.xtsiz, s.ytsiz = 8, 8
	s.comps, s.levels = comps, 0
	s.tiles = 0
	cs := s.codestream()
	cs = cs[:len(cs)-2]
	// Ccoc and Crgn are two bytes from 257 components (A.6.5, A.6.3).
	comp := []byte{0}
	if comps >= 257 {
		comp = []byte{0, 0}
	}
	var hdr []byte
	// QCC: Lqcc, Cqcc, Sqcc no quantization with two guard bits, one
	// exponent.
	hdr = append(hdr, 0xFF, 0x5D, 0, byte(4+len(comp)))
	hdr = append(append(hdr, comp...), 0x40, 0x50)
	if rgn {
		// RGN: Lrgn, Crgn, Srgn 0, SPrgn 1.
		hdr = append(hdr, 0xFF, 0x5E, 0, byte(4+len(comp)))
		hdr = append(append(hdr, comp...), 0, 1)
	}
	for i := 0; i < tiles; i++ {
		for p := 0; p < parts; p++ {
			cs = append(cs, 0xFF, 0x90, 0, 10, byte(i>>8), byte(i))
			cs = binary.BigEndian.AppendUint32(cs, uint32(12+len(hdr)+2+data))
			cs = append(cs, byte(p), byte(parts))
			cs = append(cs, hdr...)
			cs = append(cs, 0xFF, 0x93)
			cs = append(cs, make([]byte, data)...)
		}
	}
	return append(cs, 0xFF, 0xD9)
}

// TestADecodeAppliesTileHeadersWithinABudget: a decode applies the
// tile-part headers of every tile that has them before it counts what the
// tiles cost, a pass over every component each and a region of interest
// kept for each. 256 tiles of 4,096 components each with a QCC and an RGN
// is 20 KB, and a million components' worth of tile headers. It is refused
// for that, and early: 16,384 tiles of 16,384 components, 557 KB, took 4.1 s
// and 300 MiB to be refused for its samples.
func TestADecodeAppliesTileHeadersWithinABudget(t *testing.T) {
	cs := tileHeaderCodestream(4096, 256, 1, 1, true)
	for _, entry := range []struct {
		name string
		run  func() error
	}{
		{"Decode", func() error { _, err := Decode(bytes.NewReader(cs)); return err }},
		{"DecodeFloat", func() error { _, err := DecodeFloat(bytes.NewReader(cs)); return err }},
	} {
		alloc, err := costOf("256 tile headers of 4,096 components, "+entry.name, 256<<20, entry.run)
		if !errors.Is(err, errTileHeaderBudget) {
			t.Errorf("%s: %v, want the tile-part headers refused (%v)", entry.name, err, errTileHeaderBudget)
		}
		if limit := uint64(8<<20) * allocBudgetScale; alloc > limit {
			t.Errorf("%s: a %d-byte codestream cost %d KiB, past %d", entry.name, len(cs), alloc>>10, limit>>10)
		}
	}
}

// TestTheIndexAppliesTileHeadersWithinABudget: the packet index applies a
// tile's tile-part headers again at each tile-part, over every component.
// Here they are 2,295 in nine tiles of 256, which is as many components as a
// packet's address tells apart.
//
// 1,020 tile-parts of tiles of 16,384 components, each with a QCC, in 137 KB
// churned through 1.1 GiB before the budget. That was not the headers: with a
// comment segment in place of each QCC the index churned through as much,
// before the budget and after it, making each component's place in the
// progression at each tile-part. An index of more than 256 components is
// refused since.
func TestTheIndexAppliesTileHeadersWithinABudget(t *testing.T) {
	cs := tileHeaderCodestream(256, 9, 255, 4, false)
	for _, entry := range []struct {
		name string
		run  func() error
	}{
		{"BuildPacketIndex", func() error { _, err := BuildPacketIndex(cs); return err }},
		{"ExtractPackets", func() error { _, err := ExtractPackets(cs); return err }},
	} {
		_, err := costOf("2,295 tile-part headers of 256 components, "+entry.name, 512<<20, entry.run)
		if !errors.Is(err, errTileHeaderBudget) {
			t.Errorf("%s: %v, want the tile-part headers refused (%v)", entry.name, err, errTileHeaderBudget)
		}
	}
}

// pocCodestream writes tiles tiles of 8x8 samples and comps components, one
// resolution each and a byte of data each, under entries POC entries in RPCL
// that name resolutions 1 to 1, which is none, of every component.
func pocCodestream(comps, tiles, entries int) []byte {
	s := baseHeader(uint32(tiles*8), 8)
	s.xtsiz, s.ytsiz = 8, 8
	s.comps, s.levels = comps, 0
	s.tiles = tiles
	s.data = []byte{0}
	for e := 0; e < entries; {
		// RSpoc 1, CSpoc 0, LYEpoc 1, REpoc 1, CEpoc, RPCL: CSpoc and
		// CEpoc are two bytes from 257 components (A.6.6), and a CEpoc of
		// one byte is 0 for 256.
		entry := []byte{1, 0, 0, 0, 1, 1, byte(comps >> 8), byte(comps), 2}
		if comps < 257 {
			entry = []byte{1, 0, 0, 1, 1, byte(comps), 2}
		}
		n := min(entries-e, 7281)
		s.segments = append(s.segments, 0xFF, 0x5F)
		s.segments = binary.BigEndian.AppendUint16(s.segments, uint16(2+len(entry)*n))
		s.segments = append(s.segments, bytes.Repeat(entry, n)...)
		e += n
	}
	return s.codestream()
}

// TestAProgressionEntryThatNamesNothingCostsNothing: a POC entry was
// charged against a budget for each resolution of each component it
// named, and one that names no resolution was charged nothing while the
// walk went through every component of its range for it, in every tile;
// the index then asked every entry again for each component and resolution
// to count the packets described. 29,124 such entries of 16,384
// components over four tiles, 311 KB, kept the index 2.7 s and a decode 1.7.
// The index is asked here about 7,281 entries of 256 components, as many as a
// packet's address tells apart, over 64 tiles.
//
// The control is the same tiles and components with no POC, whose packets
// are walked in the COD's order and counted with no entry to ask. The
// entries cost a decode about as long as the control and the index one and
// a half times as long; when they were walked, a decode sixty times as long
// and the index four hundred to six hundred. The limit is ten times.
func TestAProgressionEntryThatNamesNothingCostsNothing(t *testing.T) {
	for _, entry := range []struct {
		name                  string
		comps, tiles, entries int
		run                   func([]byte) error
	}{
		{"DecodeFloat", 16384, 4, 29124, func(cs []byte) error { _, err := DecodeFloat(bytes.NewReader(cs)); return err }},
		{"BuildPacketIndex", 256, 64, 7281, func(cs []byte) error { _, err := BuildPacketIndex(cs); return err }},
	} {
		cs, control := pocCodestream(entry.comps, entry.tiles, entry.entries), pocCodestream(entry.comps, entry.tiles, 0)
		took, base, ok := timesControl("POC entries that name nothing, "+entry.name, 512<<20, 10,
			func() error { return entry.run(control) },
			func() error { return entry.run(cs) })
		if !ok {
			t.Errorf("%s: a %d-byte codestream took %v, and the same tiles with no POC %v: past ten times", entry.name, len(cs), took, base)
		}
	}
}

// TestThePacketsDescribedAreCountedAsLayersOfSays holds what progressions finds, by
// going through the entries and by its entryTree, to the entries taken one at
// a time (A.6.6), on random ones.
func TestThePacketsDescribedAreCountedAsLayersOfSays(t *testing.T) {
	rng := uint64(1)
	next := func(n int) int {
		rng = rng*6364136223846793005 + 1442695040888963407
		return int((rng >> 33) % uint64(n))
	}
	runs := 0
	for trial := 0; trial < 300; trial++ {
		numRes, numComp := 1+next(6), 1+next(40)
		h := &codestream.Header{ComponentInfo: make([]codestream.ComponentInfo, numComp)}
		h.CodingStyle.NumLayers = uint16(1 + next(30))
		h.CodingStyle.NumDecompositions = uint8(numRes - 1)
		for e := next(200); e > 0; e-- {
			h.ProgressionOrderChanges = append(h.ProgressionOrderChanges, codestream.ProgressionOrderChange{
				ResolutionStart: uint8(next(numRes + 1)), ResolutionEnd: uint8(next(numRes + 2)),
				ComponentStart: uint16(next(numComp + 1)), ComponentEnd: uint16(next(numComp + 2)),
				LayerEnd: uint16(1 + next(1+next(40))),
			})
		}
		slow, fast := newProgressions(h), newProgressions(h)
		if len(h.ProgressionOrderChanges) > 0 {
			fast.tree = newEntryTree(fast.pocs, 0, len(fast.pocs), numRes)
		}
		sent := layersDescribed(h)
		for c := 0; c < numComp; c++ {
			for r := 0; r < numRes; r++ {
				var want []layerRun
				reached, layers := 0, h.CodingStyle.Layers()
				if len(h.ProgressionOrderChanges) == 0 {
					want, reached = []layerRun{{0, 0, int32(layers)}}, layers
				}
				for i, poc := range h.ProgressionOrderChanges {
					end := int(poc.ComponentEnd)
					if end == 0 {
						end = numComp
					}
					to := min(int(poc.LayerEnd), layers)
					if r >= int(poc.ResolutionStart) && r < int(poc.ResolutionEnd) && c >= int(poc.ComponentStart) && c < end && to > reached {
						want = append(want, layerRun{int32(i), int32(reached), int32(to)})
						reached = to
					}
				}
				for name, p := range map[string]*progressions{"one by one": slow, "by the tree": fast} {
					var got []layerRun
					e, to := 0, 0
					for {
						run, ok := p.from(c, r, e, to)
						if !ok {
							break
						}
						got = append(got, run)
						e, to = int(run.entry)+1, int(run.to)
					}
					if !slices.Equal(got, want) || p.sent(c, r) != reached {
						t.Fatalf("trial %d, component %d, resolution %d of entries %+v, %s: %v and %d layers sent, want %v and %d",
							trial, c, r, h.ProgressionOrderChanges, name, got, p.sent(c, r), want, reached)
					}
				}
				if got := sent[c*numRes+r]; got != reached {
					t.Fatalf("trial %d, component %d, resolution %d: layersDescribed says %d, want %d", trial, c, r, got, reached)
				}
				runs = max(runs, len(want))
			}
		}
	}
	if runs < 5 {
		t.Errorf("at most %d entries added to one resolution of a component", runs)
	}
}
