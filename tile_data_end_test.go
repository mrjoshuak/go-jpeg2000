package jpeg2000

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
// The walk of the tile-parts looks for the marker in the data too, and either
// finds it in those two headers. Two places it does not look are left to
// lastTilePartEnd: an SOP segment the codestream ends inside, which the search
// steps over whole and the marker with it, and a tile-part header without SOD.
// Those are run through every reader.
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

	for _, ht := range []bool{false, true} {
		for _, tiles := range []int{1, 2} {
			name := fmt.Sprintf(", HT %v, tiles %d", ht, tiles)
			t.Run("an SOP segment it ends inside"+name, func(t *testing.T) { eocInsideAnSOPSegment(t, ht, tiles) })
			t.Run("a header without SOD"+name, func(t *testing.T) { eocInsideATilePartHeader(t, ht, tiles) })
		}
	}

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

// sopFileToEOC returns a file of tiles 24x24 tiles with an SOP segment in front of
// each packet, one tile-part a tile and a Psot of 0 in the last, and where that
// tile-part begins.
func sopFileToEOC(t *testing.T, ht bool, tiles int) (cs []byte, last int) {
	t.Helper()
	o := DefaultOptions()
	o.Format, o.Lossless, o.NumResolutions = FormatJ2K, true, 3
	o.EnableSOP, o.HighThroughput = true, ht
	o.TileSize = image.Pt(24, 24)
	var buf bytes.Buffer
	if err := Encode(&buf, tpImage(24*tiles, 24), o); err != nil {
		t.Fatal(err)
	}
	cs = buf.Bytes()
	parts, _ := walkCodestream(t, cs)
	if len(parts) != tiles {
		t.Fatalf("%d tile-parts, want %d", len(parts), tiles)
	}
	last = parts[tiles-1].start
	binary.BigEndian.PutUint32(cs[last+6:], 0)
	return cs, last
}

// everyResult is what each reader of tile-parts returns for a codestream, under
// one tolerance.
func everyResult(cs []byte, tol Tolerance) map[string]interface{} {
	SetDefaultTolerance(tol)
	defer SetDefaultTolerance(Strict)
	type result struct {
		held interface{}
		err  string
		went []string // the report
	}
	out := map[string]interface{}{}
	put := func(reader string, held interface{}, rep *Report, err error) {
		r := result{held: held, err: fmt.Sprint(err)}
		if rep != nil {
			for _, e := range rep.Tolerated {
				r.went = append(r.went, e.Error())
			}
		}
		out[reader] = r
	}
	area := image.Rect(5, 5, 17, 17)
	for name, cfg := range map[string]Config{"": {}, ", an area": {DecodeArea: &area}, ", reduced": {ReduceResolution: 1}} {
		rep := &Report{}
		cfg.Report = rep
		img, err := DecodeConfig(bytes.NewReader(cs), &cfg)
		put("Decode"+name, img, rep, err)
		var planes [][]float32
		f, err := DecodeFloatConfig(bytes.NewReader(cs), &cfg)
		if err == nil {
			planes = f.Components
		}
		put("DecodeFloat"+name, planes, rep, err)
	}
	md, err := DecodeMetadata(bytes.NewReader(cs))
	put("DecodeMetadata", md, nil, err)

	held := map[PacketAddress]PacketRange{}
	idx, err := BuildPacketIndex(cs)
	if err == nil {
		for _, a := range idx.AllAddresses() {
			held[a], _ = idx.Range(a)
		}
	}
	put("BuildPacketIndex", held, nil, err)
	packets, err := ExtractPackets(cs)
	put("ExtractPackets", packets, nil, err)

	var planes [][]float32
	pd, err := NewProgressiveDecoderFromCodestream(cs)
	for _, p := range packets {
		if err == nil && len(p.Data) > 0 {
			err = pd.FeedPacket(p)
		}
	}
	if err == nil {
		var f *FloatImage
		if f, err = pd.Reconstruct(); err == nil {
			planes = f.Components
		}
	}
	put("ProgressiveDecoder", planes, nil, err)
	return out
}

// eocInsideAnSOPSegment truncates a file inside its last SOP segment and closes
// it with an EOC marker, as B.11 allows. The search for the marker steps over the
// six bytes of a segment (A.8.1), and with four or five of them there it stepped
// over the marker too: a file that is complete was cut short, and an HT one was
// refused for refinement passes it does not have. Nothing of the packet is there
// however many of the bytes are, so each reader returns what it does where the
// segment begins.
//
// The samples are those of opj_decompress 2.5.4 for the file that ends where the
// segment begins, Part 1 and HT, and of ojph_expand 0.33.0 -resilient true for the
// HT files that end four and five bytes into it. opj_decompress refuses
// both, "Failed to decode tile 1/1" for one tile, with exit status 1.
func eocInsideAnSOPSegment(t *testing.T, ht bool, tiles int) {
	reference := map[int]string{
		1: "c218f3685c92d3cddfbe2c5914bfcad2aa7c35b6cad5b9042e5e83c811d4865d",
		2: "c11ef701abfc1d17f2fc23bc1a6feee5c0fc5a3c991f6978022793bc6ab5ccce",
	}[tiles]
	cs, last := sopFileToEOC(t, ht, tiles)
	segment := bytes.LastIndex(cs, []byte{0xFF, 0x91, 0, 4})
	if segment < last {
		t.Fatal("no SOP segment in the last tile-part")
	}
	want := map[Tolerance]map[string]interface{}{}
	for n := 0; n < 6; n++ {
		b := joined(cs[:segment+n], eocMarker)
		img, err := Decode(bytes.NewReader(b))
		if err != nil {
			t.Errorf("%d bytes of the segment: Decode: %v", n, err)
		} else if sum := fmt.Sprintf("%x", sha256.Sum256(img.(*image.Gray).Pix)); sum != reference {
			t.Errorf("%d bytes of the segment: not the samples the reference decoders return", n)
		}
		for reader, err := range everyReader(b) {
			if err != nil {
				t.Errorf("%d bytes of the segment: %s: %v", n, reader, err)
			}
		}
		for _, tol := range []Tolerance{Strict, Tolerant} {
			got := everyResult(b, tol)
			if n == 0 {
				want[tol] = got
				continue
			}
			for reader, r := range got {
				if !reflect.DeepEqual(r, want[tol][reader]) {
					t.Errorf("%d bytes of the segment, tolerance %d: %s does not return what it does with none", n, tol, reader)
				}
			}
		}
	}
}

// eocInsideATilePartHeader ends a codestream with an EOC marker where a marker
// segment of its last tile-part header, or SOD, should be. The marker says that
// the codestream is complete (A.4.4), so the header is malformed and nothing was
// cut off: with the marker taken for bytes of the header the file was one cut
// short, a progressive decoder waited for the rest of it, and a tolerant index
// was returned. opj_decompress 2.5.4 ("Failed to decode tile") and ojph_expand
// 0.33.0 ("File terminated early before start of data is found") refuse the files
// that end after SOT, with exit status 1 and 255.
//
// The control is the same bytes without the marker, which are a cut file.
func eocInsideATilePartHeader(t *testing.T, ht bool, tiles int) {
	cs, last := sopFileToEOC(t, ht, tiles)
	for name, header := range map[string][]byte{
		"after SOT":           nil,
		"in a COM segment":    {0xFF, 0x64, 0, 8, 0, 1},
		"after a COM segment": {0xFF, 0x64, 0, 6, 0, 1, 0, 0},
	} {
		cut := joined(cs[:last+12], header)
		ends := joined(cut, eocMarker)
		malformed := func(reader string, err error) {
			if err == nil || !strings.Contains(err.Error(), "malformed") || errors.Is(err, ErrTruncated) {
				t.Errorf("%s: %s: %v; want one that says malformed, and not cut short", name, reader, err)
			}
		}
		for reader, err := range everyReader(ends) {
			malformed(reader, err)
		}
		for reader, err := range everyReader(cut) {
			// A progressive decoder is given a prefix, and the rest later.
			if want := reader != "ProgressiveDecoder"; errors.Is(err, ErrTruncated) != want || !want && err != nil {
				t.Errorf("%s, without EOC: %s: %v", name, reader, err)
			}
		}

		rep := &Report{}
		if _, err := DecodeConfig(bytes.NewReader(ends), &Config{Tolerance: Tolerant, Report: rep}); err != nil {
			t.Errorf("%s: tolerant: %v", name, err)
		}
		if len(rep.Tolerated) != 2 { // the header, and the tile that is not there
			t.Errorf("%s: tolerant: the report is %v, want 2 entries", name, rep.Tolerated)
		} else {
			malformed("the report", rep.Tolerated[0])
		}
		func() {
			SetDefaultTolerance(Tolerant)
			defer SetDefaultTolerance(Strict)
			_, err := BuildPacketIndex(ends)
			malformed("tolerant index", err)
		}()
	}
}
