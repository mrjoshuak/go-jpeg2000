package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// TestATilePartThatRunsToTheEndDoesNotHoldTheEOCMarker holds the two readers
// that find tile-parts to A.4.2: a tile-part with a Psot of 0 contains all
// the data until the EOC marker, which is not the marker. Its two bytes,
// 0xFFD9, used to be handed to the packet reader with the rest, and 0xFF
// begins a packet that is not empty.
//
// The header is an image of 2^23 samples a side in six
// resolutions, the largest whose packets have addresses, with nothing after SOD. A precinct is at most 32768x32768
// samples (Table A.21), so the first of its lowest resolution is that, in
// 512x512 code-blocks, and while a precinct was built whole a reader that
// took the marker for a packet built it: 24 MiB in the packet index, which
// has no sample limit to refuse the image first. That cost is how this was
// found and it is gone: a code-block is set up when a packet includes it,
// and the marker's bits run out before they include one. With no packet
// there is nothing to build, and the index costs what reading 96 bytes
// costs.
//
// So the second header is one where the marker reads as a whole packet: a
// 1x1 image in two resolutions, the higher of which has no code-block in
// any band, holding one empty packet for the lower. A packet for a precinct
// with no code-block is one bit, and after a byte of 0xFF the reader steps
// over the byte that follows (B.10.1), so a reader that takes 0xFFD9 for
// data lists it as the higher resolution's packet.
//
// The control is that nothing a codestream holds is lost by it. A file
// OpenJPEG wrote is given a Psot of 0, with its EOC and without, and each
// has to read exactly as the file does: every packet at its place, and the
// samples.
func TestATilePartThatRunsToTheEndDoesNotHoldTheEOCMarker(t *testing.T) {
	t.Run("a header with nothing after SOD", func(t *testing.T) {
		s := baseHeader(1<<23, 1<<23)
		s.psot = 0
		cs := s.codestream()
		if !bytes.HasSuffix(cs, []byte{0xFF, 0x93, 0xFF, 0xD9}) {
			t.Fatalf("the codestream does not end with SOD and EOC: % x", cs[len(cs)-4:])
		}
		var idx *PacketIndex
		var err error
		var grew uint64
		underHeapGuard(t.Name(), 256<<20, func() { grew = allocatedBy(func() { idx, err = BuildPacketIndex(cs) }) })
		if err != nil {
			t.Fatalf("BuildPacketIndex: %v", err)
		}
		// The resolutions are 2^23, 2^22, 2^21, 2^20, 2^19 and 2^18 samples
		// a side, in precincts of 2^15: 2^16, 2^14, 2^12, 2^10, 2^8 and
		// 2^6 of them (B.6), one packet each, and none in the codestream.
		const packets = 1<<16 + 1<<14 + 1<<12 + 1<<10 + 1<<8 + 1<<6
		if want := int(min(uint64(packets), uint64(math.MaxInt))); idx.Len() != want {
			t.Errorf("the index counts %d packets; the header describes %d", idx.Len(), uint64(packets))
		}
		if held := idx.PacketsForRegion(0, 0, 1<<23, 1<<23, -1); len(held) != 0 {
			t.Errorf("the index holds %d packets of a codestream with no byte after SOD: %+v", len(held), held)
		}
		if limit := uint64(1<<20) * allocBudgetScale; grew > limit {
			t.Errorf("indexing a %d-byte codestream with no byte after SOD allocated %d KiB; the EOC marker is not a packet", len(cs), grew>>10)
		}
	})

	t.Run("a marker that reads as a whole packet", func(t *testing.T) {
		s := baseHeader(1, 1)
		s.levels = 1
		s.data, s.psot = []byte{0x00}, 0
		cs := s.codestream()
		if !bytes.HasSuffix(cs, []byte{0xFF, 0x93, 0x00, 0xFF, 0xD9}) {
			t.Fatalf("the codestream does not end with SOD, one empty packet and EOC: % x", cs[len(cs)-5:])
		}
		idx, err := BuildPacketIndex(cs)
		if err != nil {
			t.Fatalf("BuildPacketIndex: %v", err)
		}
		// One layer, two resolutions, one component, one precinct each
		// (B.12.1.1): the lower resolution's packet and then the higher's.
		addrs := idx.AllAddresses()
		if len(addrs) != 2 || addrs[0].Resolution != 0 || addrs[1].Resolution != 1 {
			t.Fatalf("the index lists %+v; the header describes one packet for each of two resolutions", addrs)
		}
		if got, ok := idx.Range(addrs[0]); !ok || got != (PacketRange{Offset: len(cs) - 3, Length: 1}) {
			t.Errorf("the lower resolution's packet is at %+v (%v); it is the one byte at %d", got, ok, len(cs)-3)
		}
		if got, ok := idx.Range(addrs[1]); ok {
			t.Errorf("the index lists the higher resolution's packet at %+v; the data ends with the lower's, and those bytes are the EOC marker", got)
		}
	})

	t.Run("a file given a Psot of 0", func(t *testing.T) {
		whole, err := os.ReadFile(filepath.Join("testdata", "oracle", "layers-prec16.j2k"))
		if err != nil {
			t.Fatal(err)
		}
		sot := bytes.Index(whole, []byte{0xFF, 0x90, 0x00, 0x0A})
		if sot < 0 || !bytes.HasSuffix(whole, []byte{0xFF, 0xD9}) ||
			int(binary.BigEndian.Uint32(whole[sot+6:])) != len(whole)-2-sot {
			t.Fatalf("the fixture is not one tile-part that ends at EOC")
		}
		want, err := BuildPacketIndex(whole)
		if err != nil {
			t.Fatal(err)
		}
		wantImg, err := DecodeFloat(bytes.NewReader(whole))
		if err != nil {
			t.Fatal(err)
		}
		toEnd := append([]byte{}, whole...)
		binary.BigEndian.PutUint32(toEnd[sot+6:], 0)
		for name, cs := range map[string][]byte{"with its EOC": toEnd, "without": toEnd[:len(toEnd)-2]} {
			idx, err := BuildPacketIndex(cs)
			if err != nil {
				t.Errorf("%s: BuildPacketIndex: %v", name, err)
				continue
			}
			for _, a := range want.AllAddresses() {
				w, _ := want.Range(a)
				if got, ok := idx.Range(a); !ok || got != w {
					t.Errorf("%s: packet %+v is at %+v (%v); in the file it is at %+v", name, a, got, ok, w)
					break
				}
			}
			img, err := DecodeFloat(bytes.NewReader(cs))
			if err != nil {
				t.Errorf("%s: DecodeFloat: %v", name, err)
				continue
			}
			for i, v := range img.Components[0] {
				if v != wantImg.Components[0][i] {
					t.Errorf("%s: sample %d is %v; the file's is %v", name, i, v, wantImg.Components[0][i])
					break
				}
			}
		}
	})
}
