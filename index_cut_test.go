package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"
)

// The packet index of a codestream cut short. BuildPacketIndex and
// ExtractPackets read on from inside the packet a cut ran through, and listed
// what followed as packets (defect 63). A caller streaming from that index
// sent bytes that are not packets.

// underTolerantDefault runs f with Tolerant as the package default, which is
// how the two packet functions, having no Config, are asked for what there is
// of a codestream cut short.
func underTolerantDefault(f func()) {
	SetDefaultTolerance(Tolerant)
	defer SetDefaultTolerance(0)
	f()
}

// indexCutFixtures are the files the cuts below are made in, each written by
// another implementation (testdata/README) but for the two of the release
// whose PLT left the SOP segments out.
var indexCutFixtures = []struct {
	dir, name string
	// edit changes the file before it is cut; nil leaves it.
	edit func(t *testing.T, cs []byte) []byte
	what string
}{
	{"oracle", "layers-prec16.j2k", nil, "OpenJPEG, Part 1, four layers of 21 precincts"},
	{"oracle", "layers-prec16-sop-eph.j2k", nil, "the same with SOP and EPH on every packet"},
	{"oracle", "layers-tpl.j2k", nil, "OpenJPEG, a tile-part for each layer"},
	{"oracle", "c420-RPCL-plt.j2k", nil, "OpenJPEG, lengths from PLT"},
	{"oracle", "sop-plt.j2k", nil, "OpenJPEG, PLT and SOP"},
	{"oracle", "smallest-precincts.j2c", nil, "OpenJPH, HT, 340 packets"},
	{"oracle", "ht-placement-rev.j2c", nil, "OpenJPH, HT"},
	{"releases", "v1.5.12-sop-plt.j2k", nil, "PLT lengths without the SOP segments"},
	{"releases", "v1.5.12-sop-plt-ht.j2c", nil, "the same, HT"},
	{"oracle", "layers-prec16.j2k", lastPsotZero, "Part 1, a Psot of 0"},
	{"oracle", "layers-prec16-sop-eph.j2k", lastPsotZero, "SOP and EPH, a Psot of 0"},
	{"oracle", "c420-RPCL-plt.j2k", lastPsotZero, "PLT, a Psot of 0"},
	{"oracle", "smallest-precincts.j2c", lastPsotZero, "HT, a Psot of 0"},
}

// lastPsotZero gives the last tile-part of cs a Psot of 0, which says that it
// runs to the EOC marker (A.4.2). A cut of it has no length to disagree with.
func lastPsotZero(t *testing.T, cs []byte) []byte {
	t.Helper()
	parts, _ := walkCodestream(t, cs)
	out := append([]byte(nil), cs...)
	binary.BigEndian.PutUint32(out[parts[len(parts)-1].start+6:], 0)
	return out
}

// requireWholePacketsOnly holds an index of cs, the first len(cs) bytes of a
// file, and what ExtractPackets returns for the same bytes, to the packets of
// the whole file: one that lies wholly before the cut is where the whole
// file's index has it, with the same bytes, and any other has no range and no
// bytes. It returns how many the index holds.
func requireWholePacketsOnly(t *testing.T, what string, whole *PacketIndex, cs []byte) int {
	t.Helper()
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatalf("%s: BuildPacketIndex: %v", what, err)
	}
	packets, err := ExtractPackets(cs)
	if err != nil {
		t.Fatalf("%s: ExtractPackets: %v", what, err)
	}
	if len(packets) != idx.Len() {
		t.Fatalf("%s: ExtractPackets returned %d packets and Len is %d", what, len(packets), idx.Len())
	}
	extracted := make(map[PacketAddress][]byte, len(packets))
	for _, p := range packets {
		extracted[p.Address] = p.Data
	}
	held := 0
	for _, a := range whole.AllAddresses() {
		want, _ := whole.Range(a)
		if want.Length == 0 {
			t.Fatalf("%s: the whole file has no bytes for %+v", what, a)
		}
		got, ok := idx.Range(a)
		if want.Offset+want.Length > len(cs) {
			if ok || len(extracted[a]) != 0 {
				t.Fatalf("%s: packet %+v is %d bytes at %d of the whole file, and is listed as %d bytes at %d (ExtractPackets: %d)",
					what, a, want.Length, want.Offset, got.Length, got.Offset, len(extracted[a]))
			}
			continue
		}
		if !ok || got != want {
			t.Fatalf("%s: packet %+v is %+v; in the whole file it is %+v", what, a, got, want)
		}
		wantData, _ := whole.GetPacket(a)
		if data, err := idx.GetPacket(a); err != nil || !bytes.Equal(data, wantData) || !bytes.Equal(extracted[a], wantData) {
			t.Fatalf("%s: packet %+v has other bytes than the whole file's (%v)", what, a, err)
		}
		held++
	}
	if n := len(idx.PacketsForRegion(0, 0, 1<<30, 1<<30, -1)); n != held {
		t.Fatalf("%s: PacketsForRegion offers %d packets over the whole image; %d lie before the cut", what, n, held)
	}
	return held
}

// TestAnIndexOfACutCodestreamHoldsOnlyItsWholePackets cuts each file at every
// byte. By default the index refuses a cut with ErrTruncated, wherever a
// strict decode does, and one it does not refuse holds only whole packets.
// Asked to be tolerant it is built from every cut past the main header, and
// holds the packets that lie wholly before the cut and nothing else.
//
// With the tile-part lengths of the file, every cut is refused but the ones
// where nothing says it is one: at the end of a tile-part, which leaves whole
// tile-parts, and between the last packet and EOC. With a Psot of 0 a cut
// between two packets is such a one too (B.11, A.4.2). There the index may
// refuse where a decode does not, when the cut takes an EPH marker and the
// packet's samples are whole without it.
func TestAnIndexOfACutCodestreamHoldsOnlyItsWholePackets(t *testing.T) {
	for _, f := range indexCutFixtures {
		t.Run(f.what, func(t *testing.T) {
			cs := readFixture(t, f.dir, f.name)
			if f.edit != nil {
				cs = f.edit(t, cs)
			}
			whole, err := BuildPacketIndex(cs)
			if err != nil {
				t.Fatal(err)
			}
			underHeapGuard(t.Name(), 512<<20, func() {
				sweepIndexCuts(t, cs, whole, f.edit == nil)
			})
		})
	}
}

// sweepIndexCuts is the sweep of one file. lengths says its tile-parts carry
// their lengths.
func sweepIndexCuts(t *testing.T, cs []byte, whole *PacketIndex, lengths bool) {
	step := 1
	if underRaceDetector {
		// An index or a decode of a cut is one goroutine, and the detector has
		// nothing to find in more of them.
		step = 53
	}
	first := firstSOT(cs)
	refused, most := 0, 0
	for n := 1; n < len(cs); n += step {
		c := cs[:n]
		what := fmt.Sprintf("cut to %d of %d bytes", n, len(cs))
		_, err := BuildPacketIndex(c)
		if _, extractErr := ExtractPackets(c); (err == nil) != (extractErr == nil) {
			t.Fatalf("%s: BuildPacketIndex returned %v and ExtractPackets %v", what, err, extractErr)
		}
		_, decodeErr := DecodeFloat(bytes.NewReader(c))
		// A decode refuses one with no tile-part of a tile, which has no packet
		// of it for an index to leave out.
		gone := decodeErr != nil && strings.Contains(decodeErr.Error(), "tiles are not in the codestream")
		if errors.Is(decodeErr, ErrTruncated) && !gone && !errors.Is(err, ErrTruncated) {
			t.Fatalf("%s: BuildPacketIndex returned %v; a decode refuses it: %v", what, err, decodeErr)
		}
		switch {
		case err == nil:
			requireWholePacketsOnly(t, what, whole, c)
		case !errors.Is(err, ErrTruncated):
			t.Fatalf("%s: BuildPacketIndex returned %v; want ErrTruncated", what, err)
		case lengths && decodeErr == nil:
			t.Fatalf("%s: a decode takes it for whole and BuildPacketIndex returned %v", what, err)
		default:
			refused++
		}
		underTolerantDefault(func() {
			if n >= first+2 {
				most = max(most, requireWholePacketsOnly(t, what+", tolerant", whole, c))
				return
			}
			if _, err := BuildPacketIndex(c); !errors.Is(err, ErrTruncated) {
				t.Fatalf("%s, inside the main header, tolerant: %v; want ErrTruncated", what, err)
			}
		})
	}
	if step == 1 && most != whole.Len() {
		t.Errorf("no cut held all %d packets; the one before EOC does", whole.Len())
	}
	if lengths && step == 1 && refused < len(cs)-10 {
		t.Errorf("%d of %d cuts refused", refused, len(cs)-1)
	}
}

// TestACodestreamTruncatedAsTheStandardAllowsIndexesItsWholePackets cuts a
// file at every byte of its data and corrects it as ISO/IEC 15444-1 B.11 has
// a truncated codestream corrected: the tile-part length says what is there
// and an EOC marker follows. That is not a codestream cut short, and its last
// packet may be there only in part. The index lists that one as it lists a
// packet the codestream does not reach.
func TestACodestreamTruncatedAsTheStandardAllowsIndexesItsWholePackets(t *testing.T) {
	for _, name := range []string{"layers-prec16.j2k", "layers-prec16-sop-eph.j2k", "smallest-precincts.j2c"} {
		cs := readOracle(t, name)
		whole, err := BuildPacketIndex(cs)
		if err != nil {
			t.Fatal(err)
		}
		parts, _ := walkCodestream(t, cs)
		if len(parts) != 1 {
			t.Fatalf("%s has %d tile-parts; this corrects the length of one", name, len(parts))
		}
		sot := parts[0].start
		step := 1
		if underRaceDetector {
			step = 13
		}
		for n := sot + 14; n <= sot+parts[0].length; n += step {
			legal := append(append([]byte(nil), cs[:n]...), 0xFF, 0xD9)
			binary.BigEndian.PutUint32(legal[sot+6:], uint32(n-sot))
			idx, err := BuildPacketIndex(legal)
			if err != nil {
				t.Fatalf("%s truncated to %d bytes: %v", name, n, err)
			}
			for _, a := range whole.AllAddresses() {
				want, _ := whole.Range(a)
				got, ok := idx.Range(a)
				if inside := want.Offset+want.Length <= n; ok != inside || (inside && got != want) {
					t.Fatalf("%s truncated to %d bytes: packet %+v is at %+v (%v); in the whole file it is at %+v",
						name, n, a, got, ok, want)
				}
			}
		}
	}
}

// TestTheIndexOfACutFileEndsWhereItsLastWholePacketDoes holds the index to
// the packet offsets testdata/cut/README.md records for the cuts there: the
// cut packet begins at 517 or 217 of OpenJPEG's file and at 502 of OpenJPH's,
// so that is where the last packet before it ends. By default the index
// refuses each in the words a decode does.
func TestTheIndexOfACutFileEndsWhereItsLastWholePacketDoes(t *testing.T) {
	ends := map[string]int{
		"p1-between.j2k": 517, "p1-header.j2k": 517, "p1-body.j2k": 517, "p1-l0-header.j2k": 217, "p1-l0-body.j2k": 217,
		"ht-between.j2c": 502, "ht-header.j2c": 502, "ht-body.j2c": 502,
	}
	for _, name := range cutFiles {
		cs := readCut(t, name)
		_, err := BuildPacketIndex(cs)
		_, decodeErr := Decode(bytes.NewReader(cs))
		if !errors.Is(err, ErrTruncated) || !strings.HasSuffix(decodeErr.Error(), err.Error()) {
			t.Errorf("%s: BuildPacketIndex returned %v; Decode returns %v", name, err, decodeErr)
		}
		underTolerantDefault(func() {
			idx, err := BuildPacketIndex(cs)
			if err != nil {
				t.Errorf("%s, tolerant: %v", name, err)
				return
			}
			end := 0
			for _, a := range idx.AllAddresses() {
				if r, ok := idx.Range(a); ok {
					end = max(end, r.Offset+r.Length)
				}
			}
			if end != ends[name] {
				t.Errorf("%s: the last packet the index holds ends at %d; the one the cut falls in begins at %d", name, end, ends[name])
			}
		})
	}
}

// TestACutHeaderIsIndexedForWhatTheCodestreamHolds indexes the largest image
// whose packets all have addresses, 2^23 samples a side in precincts of 2^15, its one tile-part declaring 2^32-1 bytes and holding two
// empty packets and the first byte of a third, and again with a PLT that
// gives the third 2^31-1. By default it is refused, and a tolerant index
// holds the two packets; either costs what the bytes there are cost.
func TestACutHeaderIsIndexedForWhatTheCodestreamHolds(t *testing.T) {
	s := baseHeader(1<<23, 1<<23)
	s.data, s.psot = []byte{0, 0, 0xFF}, 1<<32-1
	plain := bytes.TrimSuffix(s.codestream(), []byte{0xFF, 0xD9})
	sod := len(plain) - len(s.data) - 2
	plt := []byte{0xFF, 0x58, 0, 10, 0, 1, 1, 0x87, 0xFF, 0xFF, 0xFF, 0x7F}
	listed := append(append(append([]byte(nil), plain[:sod]...), plt...), plain[sod:]...)

	for name, cs := range map[string][]byte{"read": plain, "from PLT": listed} {
		var idx *PacketIndex
		var err, strictErr error
		var grew uint64
		underHeapGuard(t.Name()+", "+name, 256<<20, func() {
			grew = allocatedBy(func() {
				_, strictErr = BuildPacketIndex(cs)
				underTolerantDefault(func() { idx, err = BuildPacketIndex(cs) })
			})
		})
		if !errors.Is(strictErr, ErrTruncated) {
			t.Errorf("%s: BuildPacketIndex returned %v; want ErrTruncated", name, strictErr)
		}
		if err != nil {
			t.Errorf("%s, tolerant: %v", name, err)
			continue
		}
		held := 0
		for _, e := range idx.entries {
			if len(e.data) != 0 {
				held++
			}
		}
		if _, _, fromPLT := idx.IndexCost(); held != 2 || fromPLT != (name == "from PLT") {
			t.Errorf("%s: the index holds %d packets, from PLT %v; two are whole", name, held, fromPLT)
		}
		if limit := uint64(1<<20) * allocBudgetScale; grew > limit {
			t.Errorf("%s: indexing %d bytes allocated %d KiB", name, len(cs), grew>>10)
		}
	}
}

// TestAnEmptyPacketIsToldFromOneThatIsNotThere cuts a tile after one empty
// packet, a zero byte (B.10.3), of its two. The packet that is there has a
// range and a byte, the other has neither, and an address the header does not
// describe is an error.
func TestAnEmptyPacketIsToldFromOneThatIsNotThere(t *testing.T) {
	s := baseHeader(16, 16)
	s.levels, s.data, s.psot = 1, []byte{0}, 16
	cs := bytes.TrimSuffix(s.codestream(), []byte{0xFF, 0xD9})
	underTolerantDefault(func() {
		idx, err := BuildPacketIndex(cs)
		if err != nil {
			t.Fatal(err)
		}
		packets, err := ExtractPackets(cs)
		if err != nil || len(packets) != 2 {
			t.Fatalf("ExtractPackets returned %d packets and %v; the header describes two", len(packets), err)
		}
		for i, want := range []int{1, 0} {
			a := PacketAddress{Resolution: uint8(i)}
			r, ok := idx.Range(a)
			data, err := idx.GetPacket(a)
			if ok != (want > 0) || r.Length != want || err != nil || len(data) != want ||
				packets[i].Address != a || len(packets[i].Data) != want {
				t.Errorf("resolution %d: Range %+v %v, GetPacket %d bytes and %v, ExtractPackets %+v; want %d bytes",
					i, r, ok, len(data), err, packets[i], want)
			}
		}
		if _, err := idx.GetPacket(PacketAddress{Resolution: 2}); err == nil {
			t.Error("GetPacket returned no error for a resolution the header does not have")
		}
	})
}

// TestAFileThatDeclaresEPHAndHasNoneIsIndexedWhole sets the bit of Scod that
// says every packet header is followed by an EPH marker in files that have
// none, which is what releases of this library before v1.5.9 wrote with
// EnableEPH. No marker is missing at the end of such a file: every packet is
// where it is without the bit.
func TestAFileThatDeclaresEPHAndHasNoneIsIndexedWhole(t *testing.T) {
	endsEmpty := 0
	for _, name := range []string{"layers-prec16.j2k", "layers-tpl.j2k", "smallest-precincts.j2c", "tpl-plt.j2k"} {
		cs := readOracle(t, name)
		want, err := ExtractPackets(cs)
		if err != nil {
			t.Fatal(err)
		}
		// An empty packet to end on: the last packet's bytes are made one.
		for _, empty := range []bool{false, true} {
			c := append([]byte(nil), cs...)
			c[bytes.Index(c, []byte{0xFF, 0x52})+4] |= 0x04
			if last := len(want[len(want)-1].Data); empty {
				if name == "tpl-plt.j2k" {
					continue // its PLT has the length
				}
				endsEmpty++
				parts, _ := walkCodestream(t, c)
				c = append(c[:len(c)-2-last], 0, 0xFF, 0xD9)
				sot := parts[len(parts)-1].start
				binary.BigEndian.PutUint32(c[sot+6:], uint32(len(c)-2-sot))
				want[len(want)-1].Data = []byte{0}
			}
			got, err := ExtractPackets(c)
			if err != nil || len(got) != len(want) {
				t.Fatalf("%s: %d packets and %v; there are %d", name, len(got), err, len(want))
			}
			for i := range want {
				if !bytes.Equal(got[i].Data, want[i].Data) {
					t.Errorf("%s, ending on an empty packet %v: packet %d of %d is %d bytes; it has %d", name, empty, i, len(want), len(got[i].Data), len(want[i].Data))
					break
				}
			}
		}
	}
	if endsEmpty == 0 {
		t.Error("no file ended on an empty packet")
	}

	// A flat image with a tile-part for each resolution: an empty packet to
	// a tile-part, so that none is followed by anything to show it has no EPH.
	var buf bytes.Buffer
	flat := image.NewGray(image.Rect(0, 0, 32, 32))
	for i := range flat.Pix {
		flat.Pix[i] = 128
	}
	if err := Encode(&buf, flat, &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 3, TilePartsPerResolution: true}); err != nil {
		t.Fatal(err)
	}
	c := buf.Bytes()
	c[bytes.Index(c, []byte{0xFF, 0x52})+4] |= 0x04
	got, err := ExtractPackets(c)
	if err != nil || len(got) != 3 {
		t.Fatalf("a flat image in three tile-parts: %d packets and %v", len(got), err)
	}
	for _, p := range got {
		if len(p.Data) != 1 {
			t.Errorf("a flat image in three tile-parts: packet %+v is %d bytes; an empty one is 1", p.Address, len(p.Data))
		}
	}
}
