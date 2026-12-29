package jpeg2000

import (
	"bytes"
	"errors"
	"image"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// completeFixtures are files whose packets are not one to each resolution of
// each component of each tile in each layer, by how many they have. The counts
// are OpenJPEG's SOP segments where the file has them, and otherwise B.6's
// arithmetic (testdata/README): several precincts to a resolution, resolutions
// of narrow tiles that hold no samples, several layers, tiles and components.
var completeFixtures = []struct {
	dir, name string
	packets   int
}{
	{"oracle", "layers-prec16-sop-eph.j2k", 84},
	{"oracle", "tpl-plt-sop-tiles.j2k", 108},
	{"oracle", "smallest-precincts.j2k", 1408},
	{"oracle", "reduce-empty-tile.j2k", 8},
	{"oracle", "narrow-tiles.j2c", 46},
	{"lossy", "ojph_gray16_40x30_t19x13.j2c", 28},
	{"oracle", "few-packets.j2k", 72},
	{"oracle", "depth5-rgb.j2k", 0},
	{"oracle", "poc.j2k", 0},
}

// TestCompleteIsTrueAtTheLastPacketAndNotBefore feeds each file its packets in
// the order of the codestream and backwards. Complete turns true with the last
// of them. It used to count one packet to a resolution: true after 7 of 22 of
// one file, and never for one with a narrow tile, whose low resolutions have
// no packets.
//
// A packet fed twice, one with no data, and addresses the file does not have,
// which are errors, change nothing.
func TestCompleteIsTrueAtTheLastPacketAndNotBefore(t *testing.T) {
	for _, f := range completeFixtures {
		cs := readFixture(t, f.dir, f.name)
		packets, err := ExtractPackets(cs)
		if err != nil {
			t.Fatalf("%s: %v", f.name, err)
		}
		if n := bytes.Count(cs, []byte{0xFF, 0x91, 0, 4}); f.packets != 0 && len(packets) != f.packets || n != 0 && n != len(packets) {
			t.Fatalf("%s: %d packets and %d SOP segments; it has %d", f.name, len(packets), n, f.packets)
		}
		h, err := parseMainHeader(cs)
		if err != nil {
			t.Fatal(err)
		}
		for _, backwards := range []bool{false, true} {
			pd, err := NewProgressiveDecoderFromCodestream(cs)
			if err != nil {
				t.Fatalf("%s: %v", f.name, err)
			}
			for i := range packets {
				if pd.Complete() {
					t.Fatalf("%s, backwards %v: Complete after %d of %d packets", f.name, backwards, i, len(packets))
				}
				p := packets[i]
				if backwards {
					p = packets[len(packets)-1-i]
				}
				for _, again := range []Packet{{Address: p.Address}, p, p, {Address: p.Address}} {
					if err := pd.FeedPacket(again); err != nil {
						t.Fatalf("%s: %+v: %v", f.name, p.Address, err)
					}
				}
				a := p.Address
				for _, none := range []PacketAddress{
					{Tile: uint16(h.NumTilesX * h.NumTilesY)},
					{Tile: a.Tile, Resolution: uint8(h.CodingStyle.NumResolutions())},
					{Tile: a.Tile, Component: uint8(h.NumComponents)},
					{Tile: a.Tile, Resolution: a.Resolution, Component: a.Component, Precinct: a.Precinct, Layer: uint16(h.CodingStyle.Layers())},
					{Tile: a.Tile, Resolution: a.Resolution, Component: a.Component, Precinct: 1 << 15},
				} {
					if err := pd.FeedPacket(Packet{Address: none, Data: []byte{0}}); err == nil {
						t.Fatalf("%s: a packet of %+v was taken, and the file has none", f.name, none)
					}
				}
				if n := len(pd.ReceivedPackets()); i%50 == 0 && n != i+1 {
					t.Fatalf("%s: %d packets received of %d fed", f.name, n, i+1)
				}
			}
			if !pd.Complete() || len(pd.ReceivedPackets()) != len(packets) {
				t.Errorf("%s, backwards %v: every packet fed, and Complete is %v with %d of %d received",
					f.name, backwards, pd.Complete(), len(pd.ReceivedPackets()), len(packets))
			}
		}
	}
}

// TestCompleteAsksOfEachPacketOnce holds the work Complete is kept up to date
// with to the packets fed: asked after every packet of a file of 65,536
// precincts, it looks at each a constant number of times. Looking through all
// that had arrived at every call would be 2^31 looks.
func TestCompleteAsksOfEachPacketOnce(t *testing.T) {
	const n = 1 << 16
	s := baseHeader(512, 512)
	s.levels, s.precincts = 1, []byte{0x88, 0x11}
	feed := func(count int) func() error {
		return func() error {
			pd, err := NewProgressiveDecoderFromCodestream(s.codestream())
			if err != nil {
				return err
			}
			if err := pd.FeedPacket(Packet{Data: []byte{0}}); err != nil {
				return err
			}
			for p := 0; p < count; p++ {
				if pd.Complete() {
					return errors.New("Complete before the last packet")
				}
				if err := pd.FeedPacket(Packet{Address: PacketAddress{Resolution: 1, Precinct: uint16(p)}, Data: []byte{0}}); err != nil {
					return err
				}
			}
			if pd.Complete() != (count == n) {
				return errors.New("Complete is wrong at the end")
			}
			return nil
		}
	}
	took, base, ok := timesControl("65,536 packets", 512<<20, 64, feed(n/16), feed(n))
	if !ok {
		t.Errorf("65,536 packets took %v, and 4,096 %v: past 64 times for 16 times as many", took, base)
	}
}

// TestAnyPrecinctOfAResolutionBringsTheImageToIt leaves one precinct out of
// OpenJPEG's file, each of the highest resolution in turn, the first among
// them. The image is full size, and wrong only near what was left out. The
// size used to follow the first precinct alone: without it the image was half
// the size. Then only one precinct of the highest resolution is fed, away from
// the corner, and its samples are the file's.
func TestAnyPrecinctOfAResolutionBringsTheImageToIt(t *testing.T) {
	cs := readOracle(t, "layers-prec16.j2k") // 64x64, 16x16 precincts, 4 across at the highest of 3
	want, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		t.Fatal(err)
	}
	packets, err := ExtractPackets(cs)
	if err != nil {
		t.Fatal(err)
	}
	for prec := 0; prec < 16; prec++ {
		var without, only []Packet
		for _, p := range packets {
			highest := p.Address.Resolution == 2
			if !highest || int(p.Address.Precinct) != prec {
				without = append(without, p)
			}
			if !highest || int(p.Address.Precinct) == prec {
				only = append(only, p)
			}
		}
		x0, y0 := prec%4*16, prec/4*16
		near := func(x, y, margin int) bool {
			return x >= x0-margin && x < x0+16+margin && y >= y0-margin && y < y0+16+margin
		}
		for name, fed := range map[string][]Packet{"without": without, "only": only} {
			img, err := feedInto(t, cs, fed).Reconstruct()
			if err != nil {
				t.Fatal(err)
			}
			if img.Width != 64 || img.Height != 64 {
				t.Fatalf("%s precinct %d of the highest resolution: %dx%d", name, prec, img.Width, img.Height)
			}
			for i, v := range img.Components[0] {
				x, y := i%64, i/64
				// The 5/3 filter reaches two samples past a precinct.
				right := name == "without" && !near(x, y, 2) || name == "only" && near(x, y, -2)
				if right && v != want.Components[0][i] {
					t.Fatalf("%s precinct %d of the highest resolution: sample (%d,%d) is %v, and %v in the file", name, prec, x, y, v, want.Components[0][i])
				}
			}
		}
	}
}

// TestTheIndexAndTheProgressiveDecoderReadWhatADecodeReads: files whose tiles
// are so small that most resolutions hold no samples and have no packets. Both
// counted a packet for each, and refused the files for having more packets than
// bytes: OpenJPEG's, 1x1 at (1,1) in four components, six resolutions and 18
// layers, and this library's own, 1x32 in tiles of 1x3 and 33 resolutions.
//
// A third has such a tile beside one with samples at every resolution, and the
// progressive decoder is given the packets of that tile alone: it does not wait
// for the resolutions that are empty there, which the image has.
func TestTheIndexAndTheProgressiveDecoderReadWhatADecodeReads(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 1, 32))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 37)
	}
	var own bytes.Buffer
	if err := Encode(&own, img, &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 33, NumLayers: 2, TileSize: image.Pt(1, 3)}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		name    string
		cs      []byte
		packets int
	}{{"OpenJPEG's", readOracle(t, "few-packets.j2k"), 4 * 18}, {"this library's", own.Bytes(), 128}} {
		idx, err := BuildPacketIndex(f.cs)
		if err != nil {
			t.Fatalf("%s: BuildPacketIndex: %v", f.name, err)
		}
		if idx.Len() != f.packets {
			t.Errorf("%s: %d packets; it has %d", f.name, idx.Len(), f.packets)
		}
		packets, err := ExtractPackets(f.cs)
		if err != nil {
			t.Fatal(err)
		}
		pd := feedInto(t, f.cs, packets)
		got, err := pd.Reconstruct()
		if err != nil || !pd.Complete() {
			t.Fatalf("%s: Reconstruct: %v, Complete %v", f.name, err, pd.Complete())
		}
		want, err := DecodeFloat(bytes.NewReader(f.cs))
		if err != nil || !sameImage(got, want) {
			t.Errorf("%s: fed packet by packet it is not the decode (%v)", f.name, err)
		}
	}

	column := readOracle(t, "last-column-tile.j2c")
	packets, err := ExtractPackets(column)
	if err != nil {
		t.Fatal(err)
	}
	var last []Packet
	resolutions := map[uint16]map[int]bool{0: {}, 1: {}}
	for _, p := range packets {
		resolutions[p.Address.Tile][int(p.Address.Resolution)] = true
		if p.Address.Tile == 1 {
			last = append(last, p)
		}
	}
	if len(resolutions[0]) != 3 || len(resolutions[1]) != 1 || !resolutions[1][2] {
		t.Fatalf("the resolutions with packets are %v, want all three of tile 0 and the highest of tile 1", resolutions)
	}
	got, err := feedInto(t, column, last).Reconstruct()
	if err != nil {
		t.Fatal(err)
	}
	want, err := DecodeFloat(bytes.NewReader(column))
	if err != nil {
		t.Fatal(err)
	}
	if got.Width != 34 || got.Height != 5 {
		t.Fatalf("the packets of the last column's tile give %dx%d, want 34x5", got.Width, got.Height)
	}
	for y := 0; y < 5; y++ {
		source := float32((33*7 + y*53 + 33*y%13*5 + 20) % 256)
		if at := y*34 + 33; got.Components[0][at] != source || want.Components[0][at] != source {
			t.Errorf("row %d of the last column is %v, DecodeFloat has %v and the source %v", y, got.Components[0][at], want.Components[0][at], source)
		}
	}
}

// TestPacketsWithNoAddressAreRefusedByName: PacketAddress holds a component in
// 8 bits and a precinct in 16. Past them two packets had one address, and
// GetPacket returned either: 88 of the 600 of OpenJPEG's file of 300 components.
// The index, ExtractPackets and the progressive decoder refuse such a file and
// name what it has too many of; a decode, which needs no addresses, reads it.
// At the most each field holds they do not.
func TestPacketsWithNoAddressAreRefusedByName(t *testing.T) {
	refused := func(what string, cs []byte, want string) {
		t.Helper()
		_, err := BuildPacketIndex(cs)
		_, extractErr := ExtractPackets(cs)
		_, progressiveErr := NewProgressiveDecoderFromCodestream(cs)
		for entry, err := range map[string]error{"BuildPacketIndex": err, "ExtractPackets": extractErr, "NewProgressiveDecoderFromCodestream": progressiveErr} {
			if want == "" && err != nil {
				t.Errorf("%s: %s: %v", what, entry, err)
			}
			if want != "" && (!errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), want)) {
				t.Errorf("%s: %s returned %v; want ErrUnsupportedFeature and %q", what, entry, err, want)
			}
		}
	}
	cs := readOracle(t, "components300.j2k")
	refused("300 components", cs, "more than 256 components (300 here")
	img, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		t.Fatal(err)
	}
	for c, plane := range img.Components {
		for i, v := range plane {
			if want := float32((i%9*7 + i/9*13 + c*5) % 256); v != want {
				t.Fatalf("300 components: component %d sample %d is %v, the source has %v", c, i, v, want)
			}
		}
	}
	for _, n := range []int{256, 257} {
		s := baseHeader(9, 7)
		s.comps = n
		want := ""
		if n > 256 {
			want = "more than 256 components (257 here"
		}
		refused("components", s.codestream(), want)
	}
	// 2x2 precincts at the highest of two resolutions: 65,536 and 65,792. The
	// second is refused in a tile that is not the first, too.
	for _, w := range []uint32{512, 514} {
		s := baseHeader(w, 512)
		s.levels, s.precincts = 1, []byte{0x88, 0x11}
		want := ""
		if w > 512 {
			want = "more than 65,536 precincts of one resolution (tile 0, component 0, resolution 1 has 65792"
		}
		refused("precincts", s.codestream(), want)
	}
	s := baseHeader(1024, 1024)
	s.levels, s.precincts = 1, []byte{0x88, 0x11}
	s.xtsiz, s.ytsiz, s.xtosiz, s.ytosiz = 600, 600, 0, 0
	s.xosiz, s.yosiz, s.tiles = 400, 400, 4
	s.data = []byte{0}
	refused("precincts of the last tile", s.codestream(), "")
	s.xosiz, s.yosiz, s.xtsiz, s.ytsiz = 0, 0, 1000, 1000
	refused("precincts of the first tile", s.codestream(), "(tile 0, component 0, resolution 1 has 250000")
	s.xosiz, s.yosiz, s.xsiz, s.ysiz = 900, 900, 2000, 2000
	refused("precincts of the last tile", s.codestream(), "(tile 3, component 0, resolution 1 has 250000")
}

// TestAnotherPartOfTheStandardIsNamedBeforeTheAddresses: OpenJPEG's file of a
// Part 2 multiple component transform is refused for that by the index and the
// progressive decoder, and so is a codestream of 300 components that has a Part
// 2 marker segment in its main header or in a tile-part's: what it is comes
// before how much of it there is.
func TestAnotherPartOfTheStandardIsNamedBeforeTheAddresses(t *testing.T) {
	many := readOracle(t, "components300.j2k")
	dco := segment(codestream.DCO, 0, 0)
	for _, f := range []struct {
		name string
		cs   []byte
		want string
	}{
		{"mct-array.j2k", readOracle(t, "mct-array.j2k"), "a multiple component transform ("},
		{"300 components, DCO in the main header", inMainHeader(t, many, dco), "a variable DC offset (DCO"},
		{"300 components, DCO in a tile-part header", inTilePartHeader(t, many, 0, dco), "a variable DC offset (DCO"},
		{"300 components", many, "more than 256 components"},
	} {
		_, indexErr := BuildPacketIndex(f.cs)
		_, extractErr := ExtractPackets(f.cs)
		_, progressiveErr := NewProgressiveDecoderFromCodestream(f.cs)
		for entry, err := range map[string]error{"BuildPacketIndex": indexErr, "ExtractPackets": extractErr, "NewProgressiveDecoderFromCodestream": progressiveErr} {
			if !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), f.want) {
				t.Errorf("%s: %s returned %v; want %q", f.name, entry, err, f.want)
			}
		}
	}
}
