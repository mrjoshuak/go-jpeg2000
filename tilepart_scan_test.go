package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"runtime"
	"strings"
	"testing"
)

// These tests are about how the decoder finds tile-parts, and what the encoder
// promises about the ones it writes. They take a codestream apart at the SOT
// segments (ISO/IEC 15444-1 A.4.2: marker 0xFF90, Lsot = 10, Isot, Psot,
// TPsot, TNsot) and put it back together rearranged, so every expectation is
// either the source image or a rule of the standard, not what the decoder
// happens to return.

// tpPart is one tile-part: its SOT fields, the marker segments between SOT and
// SOD, and the data after SOD.
type tpPart struct {
	tile, index, count int
	header, data       []byte
}

// tpSplit cuts a codestream into its main header and tile-parts by following
// each Psot.
func tpSplit(t *testing.T, cs []byte) (mainHeader []byte, parts []tpPart) {
	t.Helper()
	p := firstSOT(cs)
	if p == 0 {
		t.Fatal("no SOT after the main header")
	}
	mainHeader = cs[:p]
	for p+12 <= len(cs) && binary.BigEndian.Uint16(cs[p:]) == 0xFF90 {
		psot := int(binary.BigEndian.Uint32(cs[p+6:]))
		q := p + 12
		for binary.BigEndian.Uint16(cs[q:]) != 0xFF93 {
			q += 2 + int(binary.BigEndian.Uint16(cs[q+2:]))
		}
		parts = append(parts, tpPart{
			tile:   int(binary.BigEndian.Uint16(cs[p+4:])),
			index:  int(cs[p+10]),
			count:  int(cs[p+11]),
			header: cs[p+12 : q],
			data:   cs[q+2 : p+psot],
		})
		p += psot
	}
	if p+2 != len(cs) || cs[p] != 0xFF || cs[p+1] != 0xD9 {
		t.Fatalf("tile-parts end at byte %d of %d, not at EOC", p, len(cs))
	}
	return mainHeader, parts
}

// tpJoin writes a codestream from a main header and tile-parts, computing each
// Psot from what the tile-part actually holds.
func tpJoin(mainHeader []byte, parts []tpPart) []byte {
	out := append([]byte{}, mainHeader...)
	for _, p := range parts {
		out = append(out, 0xFF, 0x90, 0, 10, byte(p.tile>>8), byte(p.tile))
		out = binary.BigEndian.AppendUint32(out, uint32(14+len(p.header)+len(p.data)))
		out = append(out, byte(p.index), byte(p.count))
		out = append(out, p.header...)
		out = append(out, 0xFF, 0x93)
		out = append(out, p.data...)
	}
	return append(out, 0xFF, 0xD9)
}

// tpImage is a grey image with structure at every scale and no two rows alike,
// so a tile decoded from the wrong bytes, or a missing resolution, shows.
func tpImage(w, h int) *image.Gray {
	m := image.NewGray(image.Rect(0, 0, w, h))
	seed := uint32(w*131 + h)
	for i := range m.Pix {
		seed = seed*1664525 + 1013904223
		x, y := i%w, i/w
		m.Pix[i] = byte(20+(x*13+y*3)%200) ^ byte(seed>>29)
	}
	return m
}

func tpEncode(t *testing.T, img *image.Gray, ht bool, numRes, tile int) []byte {
	t.Helper()
	o := DefaultOptions()
	o.Format = FormatJ2K
	o.Lossless = true
	o.HighThroughput = ht
	o.ProgressionOrder = RPCL
	o.NumResolutions = numRes
	o.TilePartsPerResolution = true
	if tile > 0 {
		o.TileSize = image.Pt(tile, tile)
	}
	var buf bytes.Buffer
	if err := Encode(&buf, img, o); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// tpWrong returns how many samples of a decode differ from the source.
func tpWrong(t *testing.T, cs []byte, want *image.Gray) (int, error) {
	t.Helper()
	got, err := Decode(bytes.NewReader(cs))
	if err != nil {
		return 0, err
	}
	g, ok := got.(*image.Gray)
	if !ok || len(g.Pix) != len(want.Pix) {
		t.Fatalf("decoded %T %v, want *image.Gray %v", got, got.Bounds(), want.Bounds())
	}
	bad := 0
	for i := range want.Pix {
		if g.Pix[i] != want.Pix[i] {
			bad++
		}
	}
	return bad, nil
}

// TestTilePartPerResolutionHoldsForEmptyResolutions checks that tile-part k of
// a tile is resolution k even when some resolutions of that tile have no
// packets.
//
// A 101x101 image in 50x50 tiles has a 1-pixel-wide last column and row of
// tiles. Halved five times those tiles have no samples at the lowest levels,
// so those resolutions have no precincts and no packets (B.6). The encoder
// used to start a tile-part only when a packet of a new resolution arrived, so
// such a tile got three tile-parts for six resolutions and tile-part 0 was
// resolution 3. OpenJPH writes six, three of them empty.
func TestTilePartPerResolutionHoldsForEmptyResolutions(t *testing.T) {
	const numRes = 6
	src := tpImage(101, 101)
	for _, ht := range []bool{false, true} {
		t.Run(fmt.Sprintf("ht=%v", ht), func(t *testing.T) {
			cs := tpEncode(t, src, ht, numRes, 50)
			_, parts := tpSplit(t, cs)
			seen := map[int]int{}
			empty := 0
			for _, p := range parts {
				if p.index != seen[p.tile] {
					t.Fatalf("tile %d: TPsot %d where %d was due", p.tile, p.index, seen[p.tile])
				}
				if p.count != numRes {
					t.Errorf("tile %d tile-part %d: TNsot = %d, want %d", p.tile, p.index, p.count, numRes)
				}
				if len(p.data) == 0 {
					empty++
				}
				seen[p.tile]++
			}
			if len(seen) != 9 {
				t.Fatalf("%d tiles, want 9", len(seen))
			}
			for tile, n := range seen {
				if n != numRes {
					t.Errorf("tile %d has %d tile-parts for %d resolutions", tile, n, numRes)
				}
			}
			// The fixture must actually contain the case under test.
			if empty == 0 {
				t.Error("no tile-part is empty: the fixture no longer has an empty resolution")
			}
			if bad, err := tpWrong(t, cs, src); err != nil || bad != 0 {
				t.Errorf("decode: %d samples wrong, err %v", bad, err)
			}
		})
	}
}

// TestDecodeDoesNotSearchMarkerSegmentsForSOT decodes legal codestreams in
// which a COM segment's text reads as an SOT segment followed by SOD.
//
// A marker segment's body is arbitrary bytes. The scan for tile-parts used to
// run through tile-part headers, and through the main header, so it took the
// comment for the tile's next tile-part: 7,393 of 7,680 samples wrong with the
// segment in a tile-part header and 7,639 with it in the main header, no error,
// on a file OpenJPEG and OpenJPH both decode exactly.
func TestDecodeDoesNotSearchMarkerSegmentsForSOT(t *testing.T) {
	src := tpImage(96, 80)
	cs := tpEncode(t, src, true, 4, 0)
	mainHeader, parts := tpSplit(t, cs)
	if len(parts) != 4 {
		t.Fatalf("%d tile-parts, want 4", len(parts))
	}
	// "SOT, Lsot 10, tile 0, Psot 32, TPsot n, TNsot 4, SOD" and filler.
	lookalike := func(tpsot byte) []byte {
		body := []byte{0xFF, 0x90, 0, 10, 0, 0, 0, 0, 0, 32, tpsot, 4, 0xFF, 0x93,
			1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18}
		// COM: marker, Lcom, Rcom = 0 (binary), then the body.
		return append([]byte{0xFF, 0x64, 0, byte(4 + len(body)), 0, 0}, body...)
	}

	t.Run("tile-part header", func(t *testing.T) {
		edited := append([]tpPart{}, parts...)
		edited[1].header = append(append([]byte{}, parts[1].header...), lookalike(2)...)
		if bad, err := tpWrong(t, tpJoin(mainHeader, edited), src); err != nil || bad != 0 {
			t.Errorf("%d of %d samples wrong, err %v", bad, len(src.Pix), err)
		}
	})
	t.Run("main header", func(t *testing.T) {
		withCOM := append(append([]byte{}, mainHeader...), lookalike(0)...)
		if bad, err := tpWrong(t, tpJoin(withCOM, parts), src); err != nil || bad != 0 {
			t.Errorf("%d of %d samples wrong, err %v", bad, len(src.Pix), err)
		}
	})
}

// TestDecodeAcceptsInterleavedTileParts checks the one reordering the standard
// allows: tile-parts of different tiles may interleave, as long as each tile's
// own arrive in order (A.4.2).
func TestDecodeAcceptsInterleavedTileParts(t *testing.T) {
	src := tpImage(128, 96)
	mainHeader, parts := tpSplit(t, tpEncode(t, src, false, 3, 64))
	byIndex := map[int][]tpPart{}
	for _, p := range parts {
		byIndex[p.index] = append(byIndex[p.index], p)
	}
	// Every tile's tile-part 0, then every tile's tile-part 1, and so on: the
	// order in which a prefix of the file is the whole image at a resolution.
	var interleaved []tpPart
	for k := 0; k < 3; k++ {
		interleaved = append(interleaved, byIndex[k]...)
	}
	if len(interleaved) != len(parts) || len(parts) != 4*3 {
		t.Fatalf("%d tile-parts regrouped into %d, want 12", len(parts), len(interleaved))
	}
	if bad, err := tpWrong(t, tpJoin(mainHeader, interleaved), src); err != nil || bad != 0 {
		t.Errorf("%d samples wrong, err %v", bad, err)
	}
}

// TestDecodeRefusesTilePartsOutOfOrder checks that a tile whose tile-parts are
// not in TPsot order is an error. Before, the parts that happened to be in
// sequence were decoded and the rest dropped, with a nil error: a plausible
// image of the right size missing whole resolutions.
func TestDecodeRefusesTilePartsOutOfOrder(t *testing.T) {
	src := tpImage(96, 80)
	mainHeader, parts := tpSplit(t, tpEncode(t, src, true, 4, 0))
	if len(parts) != 4 {
		t.Fatalf("%d tile-parts, want 4", len(parts))
	}
	pick := func(order ...int) []tpPart {
		var out []tpPart
		for _, i := range order {
			out = append(out, parts[i])
		}
		return out
	}
	for name, order := range map[string][]int{
		"swapped":      {0, 2, 1, 3},
		"one missing":  {0, 2, 3},
		"repeated":     {0, 1, 1, 2, 3},
		"first absent": {1, 2, 3},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := tpWrong(t, tpJoin(mainHeader, pick(order...)), src)
			if err == nil || !strings.Contains(err.Error(), "tile-parts must appear in order") {
				t.Errorf("tile-parts %v: err = %v, want an out-of-order error", order, err)
			}
		})
	}
	// A codestream that simply stops early is not out of order: that is the
	// prefix a per-resolution split exists to allow.
	t.Run("prefix", func(t *testing.T) {
		prefix := tpJoin(mainHeader, pick(0, 1))
		if _, err := tpWrong(t, prefix[:len(prefix)-2], src); err != nil {
			t.Errorf("a prefix of the tile-parts was refused: %v", err)
		}
		// Closed with an EOC marker it says that it is complete, and it is cut
		// short, not out of order.
		if _, err := tpWrong(t, prefix, src); !errors.Is(err, ErrTruncated) {
			t.Errorf("a prefix closed with EOC: %v, want ErrTruncated", err)
		}
	})
}

// TestPacketIndexRefusesTilePartsOutOfOrder: the packet index refuses the
// files the decoder refuses for the order of their tile-parts, and in the
// decoder's words. "The tile-parts of this tile shall appear in the
// codestream in this order", the order of TPsot from zero (ISO/IEC 15444-1
// A.4.2). opj_decompress 2.5.4 refuses a file with tile-part 1 before
// tile-part 0 ("Invalid tile part index for tile number 0. Got 1, expected
// 0"), and so does ojph_expand 0.33.0 ("wrong tile part index").
//
// The index never looked at TPsot. It took the tile-parts as they came and
// numbered the packets of each on from those before it, so an index of a
// file the decoder refused held packets under the wrong addresses; and a file
// could repeat a tile-part without end, each one making the walk step over
// every packet already found: 2.9 s for a file of 131,068 bytes.
func TestPacketIndexRefusesTilePartsOutOfOrder(t *testing.T) {
	src := tpImage(96, 80)
	mainHeader, parts := tpSplit(t, tpEncode(t, src, true, 4, 0))
	if len(parts) != 4 {
		t.Fatalf("%d tile-parts, want 4", len(parts))
	}
	pick := func(order ...int) []tpPart {
		var out []tpPart
		for _, i := range order {
			out = append(out, parts[i])
		}
		return out
	}
	entries := map[string]func([]byte) error{
		"BuildPacketIndex": func(cs []byte) error { _, err := BuildPacketIndex(cs); return err },
		"ExtractPackets":   func(cs []byte) error { _, err := ExtractPackets(cs); return err },
	}
	for name, order := range map[string][]int{
		"swapped":      {0, 2, 1, 3},
		"one missing":  {0, 2, 3},
		"repeated":     {0, 1, 1, 2, 3},
		"first absent": {1, 2, 3},
	} {
		cs := tpJoin(mainHeader, pick(order...))
		_, decodeErr := tpWrong(t, cs, src)
		if decodeErr == nil {
			t.Fatalf("%s: the decoder accepts the file, so it is not the case this test is about", name)
		}
		for entry, run := range entries {
			err := run(cs)
			switch {
			case err == nil:
				t.Errorf("%s, tile-parts %v: %s returned no error; the decoder says: %v", name, order, entry, decodeErr)
			case !strings.HasSuffix(decodeErr.Error(), err.Error()):
				t.Errorf("%s, tile-parts %v: %s says %q, and the decoder %q", name, order, entry, err, decodeErr)
			}
		}
	}
	// In order, whole or stopping early, there is nothing to refuse.
	for name, order := range map[string][]int{"whole": {0, 1, 2, 3}, "a prefix": {0, 1}} {
		cs := tpJoin(mainHeader, pick(order...))
		for entry, run := range entries {
			if err := run(cs); err != nil {
				t.Errorf("%s: %s refused tile-parts in order: %v", name, entry, err)
			}
		}
	}
}

// TestDecodeSurvivesAnOverstatedPsot checks that a tile-part claiming more
// bytes than it has does not hide the tile-part after it, and does not take
// that tile-part's bytes as its own data. It is refused by default, and is what
// a tolerant decode reads; see TestEveryReaderTakesATilePartToEndInOnePlace.
func TestDecodeSurvivesAnOverstatedPsot(t *testing.T) {
	src := tpImage(128, 64)
	o := DefaultOptions()
	o.Format, o.Lossless, o.NumResolutions = FormatJ2K, true, 3
	o.TileSize = image.Pt(64, 64)
	var buf bytes.Buffer
	if err := Encode(&buf, src, o); err != nil {
		t.Fatal(err)
	}
	cs := buf.Bytes()
	p := firstSOT(cs)
	psot := binary.BigEndian.Uint32(cs[p+6:])
	// Reach 40 bytes into the second tile's tile-part.
	binary.BigEndian.PutUint32(cs[p+6:], psot+40)
	if _, err := Decode(bytes.NewReader(cs)); !errors.Is(err, ErrTruncated) {
		t.Errorf("by default: %v, want ErrTruncated", err)
	}
	SetDefaultTolerance(Tolerant)
	defer SetDefaultTolerance(Strict)
	if bad, err := tpWrong(t, cs, src); err != nil || bad != 0 {
		t.Errorf("%d of %d samples wrong, err %v", bad, len(src.Pix), err)
	}
}

// hostileMainHeader is the main header of a valid 8x8 single-tile codestream,
// for hostile tile-part sequences to be appended to.
func hostileMainHeader(t *testing.T) []byte {
	t.Helper()
	o := DefaultOptions()
	o.Format, o.Lossless, o.NumResolutions = FormatJ2K, true, 3
	var buf bytes.Buffer
	if err := Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8)), o); err != nil {
		t.Fatal(err)
	}
	cs := buf.Bytes()
	return append([]byte{}, cs[:firstSOT(cs)]...)
}

// TestDecodeTilePartScanIsLinear feeds the decoder 150,000 empty tile-parts.
//
// Each later SOT used to be checked against every tile-part range already
// recorded, so the scan was quadratic: 6.3 s for this 2 MB input, against
// 2 ms before tile-parts were followed at all.
//
// The control is a sixteenth of the tile-parts. A linear scan takes sixteen
// times as long for sixteen times as many, a quadratic one 256 times, and
// the limit is 64 times, a factor of four from each. The control goes
// through the same scan, and is a control all the same for what is held
// here: a scan made quadratic slows it a sixteenth as much.
func TestDecodeTilePartScanIsLinear(t *testing.T) {
	parts := func(size int) []byte {
		cs := hostileMainHeader(t)
		for tile := 0; len(cs) < size; tile++ {
			for part := 0; part < 256; part++ {
				cs = append(cs, 0xFF, 0x90, 0, 10, byte(tile>>8), byte(tile), 0, 0, 0, 14, byte(part), 0, 0xFF, 0x93)
			}
		}
		return append(cs, 0xFF, 0xD9)
	}
	cs, control := parts(2<<20), parts(2<<20/16)
	took, base, ok := timesControl("150,000 empty tile-parts", 256<<20, 64,
		func() error { _, err := Decode(bytes.NewReader(control)); return err },
		func() error { _, err := Decode(bytes.NewReader(cs)); return err })
	if !ok {
		t.Errorf("decoding %d bytes of empty tile-parts took %v, and %d bytes of them %v: past 64 times", len(cs), took, len(control), base)
	}
}

// TestDecodeTilePartsNeverOverlap feeds the decoder 256 tile-part headers of
// one tile nested inside each other's COM segments, each with Psot = 0 and so
// each claiming the rest of the file as its data.
//
// The decoder joins a tile's tile-parts into one buffer. Taking every claim at
// its word made that buffer 256 times the file: 1033 MB allocated for a 4 MB
// input, and a nil error. Tile-parts cannot overlap, so a tile's data cannot
// exceed the codestream; the budget here is the one fuzz_decode_test.go holds
// every hostile input to.
func TestDecodeTilePartsNeverOverlap(t *testing.T) {
	var nest []byte
	for part := 255; part >= 0; part-- {
		tp := []byte{0xFF, 0x90, 0, 10, 0, 0, 0, 0, 0, 0, byte(part), 0}
		if nest != nil {
			tp = append(tp, 0xFF, 0x64, byte((len(nest)+2)>>8), byte(len(nest)+2))
			tp = append(tp, nest...)
		}
		nest = append(tp, 0xFF, 0x93)
	}
	cs := append(hostileMainHeader(t), nest...)
	cs = append(cs, bytes.Repeat([]byte{0x55}, 4<<20)...)
	cs = append(cs, 0xFF, 0xD9)

	// The same claim made without nesting: 256 tile-parts one after another,
	// each with a Psot that runs to one byte short of EOC. None of those
	// lengths ends on a marker, so none is believed, and each tile-part's data
	// must be cut where the next one starts.
	seq := hostileMainHeader(t)
	const fill = 4 << 20
	total := len(seq) + 256*14 + fill + 2
	for part := 0; part < 256; part++ {
		seq = append(seq, 0xFF, 0x90, 0, 10, 0, 0)
		seq = binary.BigEndian.AppendUint32(seq, uint32(total-3-(len(seq)-6)))
		seq = append(seq, byte(part), 0, 0xFF, 0x93)
	}
	seq = append(seq, bytes.Repeat([]byte{0x55}, fill)...)
	seq = append(seq, 0xFF, 0xD9)
	if len(seq) != total {
		t.Fatalf("built %d bytes, planned %d", len(seq), total)
	}

	for name, input := range map[string][]byte{"nested in COM": cs, "overstated Psot": seq} {
		t.Run(name, func(t *testing.T) {
			d := newDecoder(bytes.NewReader(input))
			d.codestream = input
			if err := d.parseCodestream(); err != nil {
				t.Fatal(err)
			}
			claimed := 0
			for _, parts := range d.indexTileParts() {
				for _, r := range parts {
					claimed += r[1] - r[0]
				}
			}
			if claimed > len(input) {
				t.Errorf("tile-parts claim %d bytes of a %d-byte codestream", claimed, len(input))
			}

			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			_, _ = Decode(bytes.NewReader(input))
			runtime.ReadMemStats(&after)
			const budget = 64 << 20
			if got := after.TotalAlloc - before.TotalAlloc; got > budget {
				t.Errorf("decoding a %d MB input allocated %d MB, over the %d MB budget",
					len(input)>>20, got>>20, budget>>20)
			}
		})
	}
}
