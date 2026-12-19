package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"testing"
)

// tlmEntry is one tile-part as either marker describes it: which tile it
// belongs to and how many bytes it spans, SOT marker to the last data byte.
type tlmEntry struct {
	tile   int
	length uint32
}

// readTLMAndSOT reads a codestream's tile-part map twice, independently of the
// encoder: once from the TLM segments in the main header, and once from the
// SOT segments themselves, each found by following the previous one's Psot.
//
// The layout is ISO/IEC 15444-1 A.7.1. A TLM segment is the marker 0xFF55,
// Ltlm (two bytes, counting everything after the marker), Ztlm (one byte, the
// segment's index), Stlm (one byte), then the entries. Stlm bits 4-5 are ST,
// the size in bytes of each entry's tile index (0 means the index is absent
// and implied by order); bit 6 is SP, 0 for a two-byte length and 1 for a
// four-byte one. A.4.2 gives SOT: marker 0xFF90, Lsot = 10, Isot (two bytes),
// Psot (four bytes), TPsot, TNsot.
func readTLMAndSOT(cs []byte) (tlm, sot []tlmEntry, stlm, ztlm []byte, err error) {
	if len(cs) < 4 || cs[0] != 0xFF || cs[1] != 0x4F {
		return nil, nil, nil, nil, fmt.Errorf("no SOC")
	}
	pos := 2
	for {
		if pos+4 > len(cs) {
			return nil, nil, nil, nil, fmt.Errorf("main header runs off the end")
		}
		marker := binary.BigEndian.Uint16(cs[pos:])
		if marker == 0xFF90 {
			break
		}
		segLen := int(binary.BigEndian.Uint16(cs[pos+2:]))
		if marker == 0xFF55 {
			z, s := cs[pos+4], cs[pos+5]
			ztlm, stlm = append(ztlm, z), append(stlm, s)
			st, sp := int(s>>4)&3, int(s>>6)&1
			body := cs[pos+6 : pos+2+segLen]
			for i := 0; i < len(body); {
				e := tlmEntry{tile: -1}
				switch st {
				case 1:
					e.tile = int(body[i])
				case 2:
					e.tile = int(binary.BigEndian.Uint16(body[i:]))
				case 3:
					return nil, nil, nil, nil, fmt.Errorf("ST = 3 is reserved")
				}
				i += st
				if sp == 1 {
					e.length = binary.BigEndian.Uint32(body[i:])
					i += 4
				} else {
					e.length = uint32(binary.BigEndian.Uint16(body[i:]))
					i += 2
				}
				tlm = append(tlm, e)
			}
		}
		pos += 2 + segLen
	}
	for pos+12 <= len(cs) && binary.BigEndian.Uint16(cs[pos:]) == 0xFF90 {
		psot := binary.BigEndian.Uint32(cs[pos+6:])
		if psot == 0 {
			psot = uint32(len(cs) - 2 - pos) // to EOC
		}
		sot = append(sot, tlmEntry{int(binary.BigEndian.Uint16(cs[pos+4:])), psot})
		pos += int(psot)
	}
	if pos+2 != len(cs) || cs[pos] != 0xFF || cs[pos+1] != 0xD9 {
		return nil, nil, nil, nil, fmt.Errorf("tile-parts end at byte %d of %d, not at EOC", pos, len(cs))
	}
	return tlm, sot, stlm, ztlm, nil
}

// TestTLMListsEveryTilePartBeyond256Tiles checks the TLM marker against the
// SOT segments it describes, on both sides of the point where a tile index
// stops fitting in one byte.
//
// TLM used to write a one-byte index always. An image of 289 tiles then listed
// tile 256 as tile 0, 257 as 1, and so on to the end: 33 wrong entries.
// OpenJPEG reports "tile 256 has no registered tile-part in TLM marker
// segments" and falls back to walking the codestream, so the pixels are right
// and nothing fails. The only test of the marker listed three tiles.
func TestTLMListsEveryTilePartBeyond256Tiles(t *testing.T) {
	for _, tc := range []struct {
		perSide  int
		wantStlm byte
	}{
		{16, 0x50}, // 256 tiles, indices 0..255: the last case one byte serves
		{17, 0x60}, // 289 tiles: the first that needs two
		{20, 0x60}, // 400 tiles
	} {
		for _, ht := range []bool{false, true} {
			name := fmt.Sprintf("%dtiles/ht=%v", tc.perSide*tc.perSide, ht)
			t.Run(name, func(t *testing.T) {
				const tileSide = 8
				side := tc.perSide * tileSide
				img := image.NewGray(image.Rect(0, 0, side, side))
				seed := uint32(tc.perSide)
				for i := range img.Pix {
					seed = seed*1664525 + 1013904223
					img.Pix[i] = byte(seed >> 24)
				}
				o := DefaultOptions()
				o.Format = FormatJ2K
				o.Lossless = true
				o.HighThroughput = ht
				o.NumResolutions = 2
				o.TileSize = image.Pt(tileSide, tileSide)
				o.WritePacketLengths = true
				var buf bytes.Buffer
				if err := Encode(&buf, img, o); err != nil {
					t.Fatal(err)
				}

				tlm, sot, stlm, _, err := readTLMAndSOT(buf.Bytes())
				if err != nil {
					t.Fatal(err)
				}
				if want := tc.perSide * tc.perSide; len(sot) != want {
					t.Fatalf("%d SOT segments, want one per tile: %d", len(sot), want)
				}
				for i, s := range sot {
					if s.tile != i {
						t.Fatalf("SOT %d is for tile %d: the fixture is not what this test assumes", i, s.tile)
					}
				}
				if len(stlm) != 1 || stlm[0] != tc.wantStlm {
					t.Errorf("Stlm = %#02x, want one segment with %#02x", stlm, tc.wantStlm)
				}
				if len(tlm) != len(sot) {
					t.Fatalf("TLM lists %d tile-parts, the codestream has %d", len(tlm), len(sot))
				}
				bad := 0
				for i := range sot {
					if tlm[i] == sot[i] {
						continue
					}
					if bad < 3 {
						t.Errorf("entry %d: TLM says tile %d, %d bytes; SOT says tile %d, %d bytes",
							i, tlm[i].tile, tlm[i].length, sot[i].tile, sot[i].length)
					}
					bad++
				}
				if bad > 0 {
					t.Errorf("%d of %d TLM entries disagree with the tile-parts", bad, len(sot))
				}

				// The markers must not cost the image anything.
				got, err := Decode(bytes.NewReader(buf.Bytes()))
				if err != nil {
					t.Fatal(err)
				}
				g, ok := got.(*image.Gray)
				if !ok || !bytes.Equal(g.Pix, img.Pix) {
					t.Errorf("the image does not survive: decoded %T", got)
				}
			})
		}
	}
}

// TestGenerateTLMContinuesIntoFurtherSegments checks the segment arithmetic of
// A.7.1 at its limits. Ltlm is 16 bits and counts itself, Ztlm and Stlm, so one
// segment carries at most (65535-4)/5 = 13106 entries with a one-byte tile
// index and (65535-4)/6 = 10921 with a two-byte one. One more entry than that
// used to mean no TLM at all, with no error.
func TestGenerateTLMContinuesIntoFurtherSegments(t *testing.T) {
	for _, tc := range []struct {
		name         string
		n            int
		tileOf       func(i int) int
		wantSegments []int // entries in each segment
		wantStlm     byte
	}{
		{"one byte, exactly full", 13106, func(i int) int { return i % 256 }, []int{13106}, 0x50},
		{"one byte, one over", 13107, func(i int) int { return i % 256 }, []int{13106, 1}, 0x50},
		{"two byte, exactly full", 10921, func(i int) int { return i }, []int{10921}, 0x60},
		{"two byte, one over", 10922, func(i int) int { return i }, []int{10921, 1}, 0x60},
		{"two byte, three segments", 30000, func(i int) int { return i }, []int{10921, 10921, 8158}, 0x60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			idx := make([]int, tc.n)
			lens := make([]uint32, tc.n)
			for i := range idx {
				idx[i] = tc.tileOf(i)
				lens[i] = uint32(1000000 + i) // needs the four-byte length
			}
			seg, err := generateTLM(idx, lens)
			if err != nil {
				t.Fatal(err)
			}
			// Wrap the segments in the least a codestream needs to be walked:
			// SOC before, and one empty tile-part and EOC after.
			cs := append([]byte{0xFF, 0x4F}, seg...)
			cs = append(cs, 0xFF, 0x90, 0, 10, 0, 0, 0, 0, 0, 14, 0, 1, 0xFF, 0x93, 0xFF, 0xD9)
			tlm, _, stlm, ztlm, err := readTLMAndSOT(cs)
			if err != nil {
				t.Fatal(err)
			}
			if len(ztlm) != len(tc.wantSegments) {
				t.Fatalf("%d segments, want %d", len(ztlm), len(tc.wantSegments))
			}
			pos := 0
			for z, want := range tc.wantSegments {
				if int(ztlm[z]) != z {
					t.Errorf("segment %d has Ztlm %d", z, ztlm[z])
				}
				if stlm[z] != tc.wantStlm {
					t.Errorf("segment %d has Stlm %#02x, want %#02x", z, stlm[z], tc.wantStlm)
				}
				per := 5
				if tc.wantStlm == 0x60 {
					per = 6
				}
				ltlm := int(binary.BigEndian.Uint16(seg[pos+2:]))
				if ltlm != 4+per*want {
					t.Errorf("segment %d has Ltlm %d, want %d for %d entries", z, ltlm, 4+per*want, want)
				}
				pos += 2 + ltlm
			}
			if pos != len(seg) {
				t.Errorf("segments account for %d of %d bytes", pos, len(seg))
			}
			if len(tlm) != tc.n {
				t.Fatalf("%d entries read back, want %d", len(tlm), tc.n)
			}
			for i, e := range tlm {
				if e.tile != idx[i] || e.length != lens[i] {
					t.Fatalf("entry %d reads back as tile %d, %d bytes; want tile %d, %d bytes",
						i, e.tile, e.length, idx[i], lens[i])
				}
			}
		})
	}
}

// TestGenerateTLMRefusesWhatItCannotWrite checks that a tile-part list the
// marker cannot express is an error, not a codestream without the marker.
func TestGenerateTLMRefusesWhatItCannotWrite(t *testing.T) {
	// 256 segments of 10921 two-byte-index entries is the most a main header
	// holds; one more entry needs a 257th segment, and Ztlm is one byte.
	n := 256*10921 + 1
	idx := make([]int, n)
	lens := make([]uint32, n)
	for i := range idx {
		idx[i] = 300
		lens[i] = 14
	}
	if _, err := generateTLM(idx, lens); err == nil {
		t.Error("a list needing 257 TLM segments was accepted")
	}
	// Each full segment is the marker, Ltlm, Ztlm and Stlm (6 bytes) and
	// 10921 six-byte entries.
	const fullSegment = 6 + 10921*6
	if seg, err := generateTLM(idx[:n-1], lens[:n-1]); err != nil || len(seg) != 256*fullSegment {
		t.Errorf("256 full segments: %d bytes, err %v; want %d bytes", len(seg), err, 256*fullSegment)
	}
	if _, err := generateTLM([]int{0x10000}, []uint32{14}); err == nil {
		t.Error("tile index 65536 was accepted; Ttlm is at most two bytes")
	}
	if _, err := generateTLM([]int{0, 1}, []uint32{14}); err == nil {
		t.Error("two tile indices for one length were accepted")
	}
	if seg, err := generateTLM(nil, nil); err != nil || seg != nil {
		t.Errorf("no tile-parts: got %d bytes, err %v; want nothing", len(seg), err)
	}
}

// hasPLT reports whether any tile-part header of a codestream carries a PLT
// segment (marker 0xFF58, A.7.3), walking each header from SOT to SOD.
func hasPLT(t *testing.T, cs []byte) bool {
	t.Helper()
	pos := firstSOT(cs)
	if pos == 0 {
		t.Fatal("no SOT after the main header")
	}
	for pos+12 <= len(cs) && binary.BigEndian.Uint16(cs[pos:]) == 0xFF90 {
		psot := int(binary.BigEndian.Uint32(cs[pos+6:]))
		for q := pos + 12; binary.BigEndian.Uint16(cs[q:]) != 0xFF93; {
			if binary.BigEndian.Uint16(cs[q:]) == 0xFF58 {
				return true
			}
			q += 2 + int(binary.BigEndian.Uint16(cs[q+2:]))
		}
		pos += psot
	}
	return false
}

// TestWriteTilePartLengthsWritesTLMAlone checks that the option writes the
// marker it names and not the other one.
//
// TLM and PLT change no pixel, so a decode cannot tell whether either is
// there: the markers are read out of the bytes. The three settings are tried
// side by side so the test also shows what it is distinguishing: neither
// marker by default, TLM alone with WriteTilePartLengths, both with
// WritePacketLengths.
func TestWriteTilePartLengthsWritesTLMAlone(t *testing.T) {
	src := tpImage(96, 80)
	for _, tc := range []struct {
		name             string
		tile             int
		perResolution    bool
		wantTileParts    int
		tlmOnly, pktLens bool
		wantTLM, wantPLT bool
	}{
		{"neither", 0, true, 4, false, false, false, false},
		{"TLM alone, one tile, per resolution", 0, true, 4, true, false, true, false},
		{"TLM alone, four tiles", 48, false, 4, true, false, true, false},
		{"TLM alone, four tiles, per resolution", 48, true, 16, true, false, true, false},
		{"both", 0, true, 4, false, true, true, true},
		{"both options set", 0, true, 4, true, true, true, true},
	} {
		for _, ht := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/ht=%v", tc.name, ht), func(t *testing.T) {
				o := DefaultOptions()
				o.Format = FormatJ2K
				o.Lossless = true
				o.HighThroughput = ht
				o.ProgressionOrder = RPCL
				o.NumResolutions = 4
				o.TilePartsPerResolution = tc.perResolution
				o.WriteTilePartLengths = tc.tlmOnly
				o.WritePacketLengths = tc.pktLens
				if tc.tile > 0 {
					o.TileSize = image.Pt(tc.tile, tc.tile)
				}
				var buf bytes.Buffer
				if err := Encode(&buf, src, o); err != nil {
					t.Fatal(err)
				}
				tlm, sot, _, _, err := readTLMAndSOT(buf.Bytes())
				if err != nil {
					t.Fatal(err)
				}
				if len(sot) != tc.wantTileParts {
					t.Fatalf("%d tile-parts, want %d", len(sot), tc.wantTileParts)
				}
				if got := len(tlm) > 0; got != tc.wantTLM {
					t.Errorf("TLM present = %v, want %v", got, tc.wantTLM)
				}
				if tc.wantTLM {
					if len(tlm) != len(sot) {
						t.Fatalf("TLM lists %d tile-parts, the codestream has %d", len(tlm), len(sot))
					}
					for i := range sot {
						if tlm[i] != sot[i] {
							t.Errorf("entry %d: TLM says tile %d, %d bytes; SOT says tile %d, %d bytes",
								i, tlm[i].tile, tlm[i].length, sot[i].tile, sot[i].length)
						}
					}
				}
				if got := hasPLT(t, buf.Bytes()); got != tc.wantPLT {
					t.Errorf("PLT present = %v, want %v", got, tc.wantPLT)
				}
				if bad, err := tpWrong(t, buf.Bytes(), src); err != nil || bad != 0 {
					t.Errorf("decode: %d samples wrong, err %v", bad, err)
				}
			})
		}
	}
}
