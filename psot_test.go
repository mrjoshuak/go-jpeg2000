package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"testing"
)

// psotFile is an image, its codestream, and where each tile-part of that begins.
type psotFile struct {
	src *image.Gray
	cs  []byte
	at  []int
}

func newPsotFile(t *testing.T, w int, o *Options) psotFile {
	t.Helper()
	f := psotFile{src: tpImage(w, 64)}
	o.Format, o.Lossless, o.NumResolutions = FormatJ2K, true, 3
	var buf bytes.Buffer
	if err := Encode(&buf, f.src, o); err != nil {
		t.Fatal(err)
	}
	f.cs = buf.Bytes()
	for p := firstSOT(f.cs); p+14 <= len(f.cs); p += f.psot(p) {
		f.at = append(f.at, p)
	}
	return f
}

func (f psotFile) psot(p int) int { return int(binary.BigEndian.Uint32(f.cs[p+6:])) }

// with returns the codestream with the Psot of tile-part k set to n.
func (f psotFile) with(k, n int) []byte {
	cs := append([]byte{}, f.cs...)
	binary.BigEndian.PutUint32(cs[f.at[k]+6:], uint32(n))
	return cs
}

// packetBytes returns every packet the index holds, by its address.
func packetBytes(t *testing.T, cs []byte) (map[PacketAddress][]byte, error) {
	t.Helper()
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		return nil, err
	}
	held := map[PacketAddress][]byte{}
	for _, a := range idx.AllAddresses() {
		if data, err := idx.GetPacket(a); err == nil && len(data) > 0 {
			held[a] = data
		}
	}
	return held, nil
}

// TestEveryReaderTakesATilePartToEndInOnePlace gives tile-parts a Psot that is
// not their length. T.800 A.4.2: it is the length "from the beginning of the
// first byte of this SOT marker segment of the tile-part to the end of the data
// of that tile-part", and "only the last tile-part in the codestream may
// contain a 0 for Psot". The markers of the file say where each does end.
//
// By default every reader refuses the file. A tolerant decode returns every
// sample and lists what was wrong, and a tolerant index every packet.
func TestEveryReaderTakesATilePartToEndInOnePlace(t *testing.T) {
	one := newPsotFile(t, 64, DefaultOptions())
	o := DefaultOptions()
	o.TileSize = image.Pt(64, 64)
	tiles := newPsotFile(t, 128, o)
	o = DefaultOptions()
	o.TilePartsPerResolution = true
	parts := newPsotFile(t, 64, o)
	o = DefaultOptions()
	o.TilePartsPerResolution, o.WritePacketLengths = true, true
	plt := newPsotFile(t, 64, o)
	if len(one.at) != 1 || len(tiles.at) != 2 || len(parts.at) != 3 || len(plt.at) != 3 {
		t.Fatalf("%d, %d, %d and %d tile-parts, want 1, 2, 3 and 3", len(one.at), len(tiles.at), len(parts.at), len(plt.at))
	}
	// A file that does not say how many tile-parts its tile has (TNsot 0).
	untold := parts
	untold.cs = append([]byte{}, parts.cs...)
	for _, p := range untold.at {
		untold.cs[p+11] = 0
	}

	for _, c := range []struct {
		name string
		f    psotFile
		part int
		psot int
		cut  bool // what is wrong is that the tile-part has less than it declares
	}{
		{"one byte of EOC", one, 0, one.psot(one.at[0]) + 1, true},
		{"through EOC", one, 0, one.psot(one.at[0]) + 2, true},
		{"20 short", one, 0, one.psot(one.at[0]) - 20, false},
		{"no data", one, 0, 14, false},
		{"not as far as SOD", one, 0, 12, false},
		{"into the next tile", tiles, 0, tiles.psot(tiles.at[0]) + 40, true},
		{"past the end, a tile after it", tiles, 0, 1 << 30, true},
		{"over the next tile", tiles, 0, tiles.psot(tiles.at[0]) + tiles.psot(tiles.at[1]), true},
		{"0, a tile after it", tiles, 0, 0, false},
		{"short in the last tile", tiles, 1, tiles.psot(tiles.at[1]) - 20, false},
		{"into the next tile-part", parts, 0, parts.psot(parts.at[0]) + 5, true},
		{"short in the first tile-part", parts, 0, parts.psot(parts.at[0]) - 5, false},
		{"over the next tile-part", parts, 1, parts.psot(parts.at[1]) + parts.psot(parts.at[2]), true},
		{"over the next tile-part, their number not given", untold, 1, parts.psot(parts.at[1]) + parts.psot(parts.at[2]), true},
		{"0, a tile-part after it", parts, 1, 0, false},
		{"into the next tile-part, with PLT", plt, 0, plt.psot(plt.at[0]) + 5, true},
		{"short, with PLT", plt, 1, plt.psot(plt.at[1]) - 5, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			cs := c.f.with(c.part, c.psot)
			want, err := packetBytes(t, c.f.cs)
			if err != nil {
				t.Fatal(err)
			}

			_, decoded := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Strict})
			_, indexed := BuildPacketIndex(cs)
			_, extracted := ExtractPackets(cs)
			_, progressive := NewProgressiveDecoderFromCodestream(cs)
			for reader, err := range map[string]error{
				"DecodeConfig": decoded, "BuildPacketIndex": indexed, "ExtractPackets": extracted,
				"NewProgressiveDecoderFromCodestream": progressive,
			} {
				if err == nil {
					t.Errorf("%s took it with no error", reader)
					continue
				}
				if !bytes.Contains([]byte(err.Error()), []byte("Psot")) || errors.Is(err, ErrTruncated) != c.cut {
					t.Errorf("%s: %v; want one that names Psot, and ErrTruncated is %v", reader, err, c.cut)
				}
			}

			rep := &Report{}
			img, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: rep})
			if err != nil {
				t.Fatalf("tolerant: %v", err)
			}
			if !bytes.Equal(img.(*image.Gray).Pix, c.f.src.Pix) {
				t.Error("tolerant: samples are wrong")
			}
			if len(rep.Tolerated) != 1 {
				t.Errorf("tolerant: the report is %v, want the one Psot", rep.Tolerated)
			}

			SetDefaultTolerance(Tolerant)
			defer SetDefaultTolerance(Strict)
			got, err := packetBytes(t, cs)
			if err != nil {
				t.Fatalf("tolerant index: %v", err)
			}
			if len(got) != len(want) {
				t.Errorf("tolerant index: %d packets, want %d", len(got), len(want))
			}
			for a, data := range want {
				if !bytes.Equal(got[a], data) {
					t.Errorf("tolerant index: packet %v is not the file's", a)
				}
			}
			if _, err := NewProgressiveDecoderFromCodestream(cs); err != nil {
				t.Errorf("tolerant progressive: %v", err)
			}
		})
	}
}

// TestAPsotOfZeroIsLegalInTheLastTilePart holds the reading of what A.4.2
// allows, with an EOC marker and without one.
func TestAPsotOfZeroIsLegalInTheLastTilePart(t *testing.T) {
	o := DefaultOptions()
	o.TilePartsPerResolution = true
	f := newPsotFile(t, 64, o)
	want, err := packetBytes(t, f.cs)
	if err != nil {
		t.Fatal(err)
	}
	cs := f.with(len(f.at)-1, 0)
	for _, cs := range [][]byte{cs, cs[:len(cs)-2]} {
		if bad, err := tpWrong(t, cs, f.src); err != nil || bad != 0 {
			t.Errorf("%d samples wrong, err %v", bad, err)
		}
		if got, err := packetBytes(t, cs); err != nil || len(got) != len(want) {
			t.Errorf("index: %d packets, want %d, err %v", len(got), len(want), err)
		}
	}
}

// TestATileWhoseBytesAreLostIsNotShown takes bytes out of a tile-part, which
// leaves its Psot too large as a wrong Psot would. Its markers say where it
// ends, and its packets do not end there, so a tolerant reader has nothing to
// show that they are what they are read as: the tile is left as absent, and
// listed, and the other tile is whole.
func TestATileWhoseBytesAreLostIsNotShown(t *testing.T) {
	o := DefaultOptions()
	o.TileSize = image.Pt(64, 64)
	f := newPsotFile(t, 128, o)
	from := f.at[0] + 14 + 200
	cs := append(append([]byte{}, f.cs[:from]...), f.cs[from+37:]...)

	if _, err := Decode(bytes.NewReader(cs)); !errors.Is(err, ErrTruncated) {
		t.Errorf("strict: %v, want ErrTruncated", err)
	}
	rep := &Report{}
	img, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: rep})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Tolerated) != 2 {
		t.Errorf("the report is %v, want the Psot and the tile", rep.Tolerated)
	}
	got := img.(*image.Gray)
	for y := 0; y < 64; y++ {
		for x := 0; x < 128; x++ {
			want := f.src.GrayAt(x, y).Y
			if x < 64 {
				want = 128 // a sample of a tile with no packets
			}
			if got.GrayAt(x, y).Y != want {
				t.Fatalf("sample (%d,%d) is %d, want %d", x, y, got.GrayAt(x, y).Y, want)
			}
		}
	}

	SetDefaultTolerance(Tolerant)
	defer SetDefaultTolerance(Strict)
	held, err := packetBytes(t, cs)
	if err != nil {
		t.Fatal(err)
	}
	for a := range held {
		if a.Tile == 0 {
			t.Errorf("the index has packet %v of the tile", a)
		}
	}
	if len(held) != 3 {
		t.Errorf("the index has %d packets, want the 3 of the other tile", len(held))
	}
}

// TestATilePartHeaderThatCannotBeReadIsNamed breaks the header of the last
// tile-part of a tile that does not say how many it has. The decode passed over
// it, and returned an image without its packets and no error.
func TestATilePartHeaderThatCannotBeReadIsNamed(t *testing.T) {
	o := DefaultOptions()
	o.TilePartsPerResolution = true
	f := newPsotFile(t, 64, o)
	for name, at := range map[string]int{"SOD": f.at[2] + 12, "Lsot": f.at[2] + 2} {
		cs := append([]byte{}, f.cs...)
		for _, p := range f.at {
			cs[p+11] = 0
		}
		cs[at] = 0x12
		if _, err := Decode(bytes.NewReader(cs)); err == nil {
			t.Errorf("%s: decoded with no error", name)
		}
		if _, err := BuildPacketIndex(cs); err == nil {
			t.Errorf("%s: indexed with no error", name)
		}
		rep := &Report{}
		if _, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: rep}); err != nil || len(rep.Tolerated) == 0 {
			t.Errorf("%s: tolerant: %v, report %v", name, err, rep.Tolerated)
		}
	}
}

// TestAnSOPNumberIsNotTakenForAMarker puts the number 0xFF90 in an SOP segment
// (A.8.1) that the search for the next marker comes to, with bytes after it
// that make it an SOT segment and its SOD.
func TestAnSOPNumberIsNotTakenForAMarker(t *testing.T) {
	cs := []byte{0xFF, 0x91, 0, 4, 0xFF, 0x90, 0, 10, 0, 0, 0, 0, 0, 0, 0, 1, 0xFF, 0x93, 0x55, 0xFF, 0xD9}
	s := tilePartScan{cs: cs, limit: len(cs) - 2}
	if q := s.next(0, s.limit, true); q >= 0 {
		t.Errorf("a marker at %d", q)
	}
	if q := s.next(4, s.limit, true); q != 4 {
		t.Errorf("without the SOP segment in front the SOT is at %d, want 4", q)
	}
}
