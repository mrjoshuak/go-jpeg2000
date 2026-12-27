package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// everyDecode returns what each entry point that returns samples gives for a
// codestream of one 8-bit component, by the entry point's name, and the
// number of resynchronizations the one that reports them counted.
func everyDecode(t *testing.T, what string, cs []byte) (out map[string][]int, resyncs int) {
	t.Helper()
	out = map[string][]int{}
	fromImage := func(name string, img image.Image, err error) {
		if err != nil {
			t.Fatalf("%s, %s: %v", what, name, err)
		}
		g, ok := img.(*image.Gray)
		if !ok {
			t.Fatalf("%s, %s: returned %T", what, name, img)
		}
		var pix []int
		for y := g.Rect.Min.Y; y < g.Rect.Max.Y; y++ {
			for x := g.Rect.Min.X; x < g.Rect.Max.X; x++ {
				pix = append(pix, int(g.GrayAt(x, y).Y))
			}
		}
		out[name] = pix
	}
	fromFloat := func(name string, f *FloatImage, err error) {
		if err != nil {
			t.Fatalf("%s, %s: %v", what, name, err)
		}
		var pix []int
		for _, v := range f.Components[0] {
			pix = append(pix, int(v))
		}
		out[name] = pix
	}
	r := func() *bytes.Reader { return bytes.NewReader(cs) }
	img, err := Decode(r())
	fromImage("Decode", img, err)
	img, cost, err := DecodeConfigCost(r(), nil)
	fromImage("DecodeConfigCost", img, err)
	img, err = DecodeConfig(r(), &Config{ReduceResolution: 1})
	fromImage("DecodeConfig at reduced resolution", img, err)
	area := image.Rect(5, 7, 37, 29)
	img, err = DecodeConfig(r(), &Config{DecodeArea: &area})
	fromImage("DecodeConfig of a region", img, err)
	f, err := DecodeFloat(r())
	fromFloat("DecodeFloat", f, err)
	f, err = DecodeFloatConfig(r(), &Config{QualityLayers: 1})
	fromFloat("DecodeFloatConfig with a layer limit", f, err)
	pd, err := NewProgressiveDecoderFromCodestream(cs)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	pkts, err := ExtractPackets(cs)
	if err != nil {
		t.Fatalf("%s: ExtractPackets: %v", what, err)
	}
	for _, p := range pkts {
		if err := pd.FeedPacket(p); err != nil {
			t.Fatalf("%s: FeedPacket: %v", what, err)
		}
	}
	f, err = pd.Reconstruct()
	fromFloat("ProgressiveDecoder fed every packet", f, err)
	return out, cost.Resyncs
}

// TestSOPInFrontOfSomePacketsIsRead holds the decode of a codestream whose
// packets do not all have an SOP marker segment in front of them.
//
// "If SOP marker segments are allowed (by signalling in the COD marker
// segment, see A.6.1), each packet in any given tile-part may or may not be
// appended with an SOP marker segment. However, whether or not the SOP
// marker segment is used, the count in the Nsop is incremented for each
// packet" (ISO/IEC 15444-1 A.8.1). So a file says the same with some of its
// segments taken out, the ones that stay keeping their numbers.
//
// The files are OpenJPEG's, written with -SOP -EPH -PLT in four tiles and
// two layers, made over four ways: a segment in front of every other packet
// of a tile-part, of every third, of the first alone, and of none.
// opj_decompress 2.5.4 returns the source image from each, saying "Expected
// SOP marker" for each packet without one (testdata/README). Each has to
// decode as the file it was made from does, at every entry point that
// returns samples, and without a resynchronization, since nothing in it is
// lost.
//
// The tile decoder took a packet with no segment, once its tile had shown
// one, for a place lost, and scanned on to the next segment: with a segment
// in front of every other packet it returned 1,914 of the 1,920 samples
// wrong, counted 13 resynchronizations and gave no error. With one in front
// of the first packet alone there was no later segment to scan to, and the
// decode was right by that accident.
func TestSOPInFrontOfSomePacketsIsRead(t *testing.T) {
	src, w, h := readOraclePGM(t, "mixed48x40.pgm")
	opj := readOracle(t, "sop-plt.j2k")
	whole, resyncs := everyDecode(t, "OpenJPEG's file", opj)
	if resyncs != 0 {
		t.Fatalf("OpenJPEG's file: %d resynchronizations", resyncs)
	}
	if got := whole["Decode"]; len(got) != w*h {
		t.Fatalf("OpenJPEG's file decodes to %d samples, want %d", len(got), w*h)
	}
	for i, v := range whole["Decode"] {
		if v != int(src[i]) {
			t.Fatalf("OpenJPEG's file: sample %d is %d, the source has %d", i, v, src[i])
		}
	}
	for _, c := range []struct {
		file string
		what string
		keep func(part, packet int) bool
		sops int
	}{
		{"sop-every-other.j2k", "an SOP in front of every other packet", func(_, k int) bool { return k%2 == 0 }, 17},
		{"sop-every-third.j2k", "an SOP in front of every third packet", func(_, k int) bool { return k%3 == 0 }, 12},
		{"sop-first-of-part.j2k", "an SOP in front of the first packet of a tile-part only", func(_, k int) bool { return k == 0 }, 4},
		{"sop-none.j2k", "no SOP at all", func(_, _ int) bool { return false }, 0},
	} {
		cs := readOracle(t, c.file)
		if !bytes.Equal(cs, sopOnSome(t, opj, c.keep)) {
			t.Fatalf("%s is not OpenJPEG's file with %s", c.file, c.what)
		}
		if n := bytes.Count(cs, []byte{0xFF, 0x91, 0x00, 0x04}); n != c.sops {
			t.Fatalf("%s holds %d SOP segments, want %d of the 34", c.file, n, c.sops)
		}
		got, resyncs := everyDecode(t, c.what, cs)
		if resyncs != 0 {
			t.Errorf("%s: %d resynchronizations in a file that has lost nothing", c.what, resyncs)
		}
		for name, want := range whole {
			differ := 0
			if len(got[name]) != len(want) {
				t.Errorf("%s, %s: %d samples, and OpenJPEG's file gives %d", c.what, name, len(got[name]), len(want))
				continue
			}
			for i, v := range got[name] {
				if v != want[i] {
					differ++
				}
			}
			if differ != 0 {
				t.Errorf("%s, %s: %d of %d samples differ from the decode of the file it was made from", c.what, name, differ, len(want))
			}
		}
	}
}

// TestSOPNumberShowsLostPackets holds what the decoder does when packets are
// gone from a tile and the next SOP segment says so.
//
// Nsop is the "packet sequence number. The first packet in a coded tile is
// assigned the value zero. For every successive packet in this coded tile
// this number is incremented by one" (ISO/IEC 15444-1 A.8.1). So a segment
// numbered n stands in front of packet n. With packets 7 and 8 of a tile
// taken out, the walk comes to packet 7 standing on the segment of packet 9:
// two packets are lost, and what follows is packet 9. That is what the same
// tile says with packets 7 and 8 empty, which is a codestream with nothing
// wrong in it, and the two have to decode alike, the first with one
// resynchronization, asked to be tolerant, and the second with none. By
// default the first is refused (defect 110).
//
// The file is OpenJPEG's with its length markers taken out, so that none
// goes stale. The packets taken out are of the second layer, which no later
// packet of the tile is read against.
//
// Before, the number was not read. The segment of packet 9 was taken for
// packet 7's and its packet read as packet 7, and so on down the tile: 878
// of the 1,920 samples came back other than with the two packets empty, and
// two resynchronizations were counted on the way, for the parses that then
// went wrong.
func TestSOPNumberShowsLostPackets(t *testing.T) {
	cs := stripLengthMarkers(t, readOracle(t, "sop-plt.j2k"))
	parts := pltParts(t, cs)
	first := parts[0]
	pkts := sopPackets(t, cs[first.start:first.end])
	if len(pkts) != 12 {
		t.Fatalf("the first tile has %d packets, want 12: six a layer", len(pkts))
	}
	// The tile with the packets numbered in keep, each behind the SOP
	// segment of its own number, and the others either gone or empty: a
	// header of one zero bit and the EPH this file has after every packet
	// header (B.10.3, A.8.2).
	rebuild := func(gone map[int]bool, leaveEmpty bool) []byte {
		sot := bytes.LastIndex(cs[:first.start], []byte{0xFF, 0x90, 0x00, 0x0A})
		out := append([]byte(nil), cs[:first.start]...)
		for k, body := range pkts {
			if gone[k] && !leaveEmpty {
				continue
			}
			out = append(out, 0xFF, 0x91, 0x00, 0x04, byte(k>>8), byte(k))
			if gone[k] {
				body = []byte{0x00, byte(codestream.EPH >> 8), byte(codestream.EPH & 0xFF)}
			}
			out = append(out, body...)
		}
		binary.BigEndian.PutUint32(out[sot+6:], uint32(len(out)-sot))
		return append(out, cs[first.end:]...)
	}
	if whole := rebuild(nil, false); !bytes.Equal(whole, cs) {
		t.Fatal("the tile put together again from its packets is not the file")
	}
	lost := rebuild(map[int]bool{7: true, 8: true}, false)
	emptied := rebuild(map[int]bool{7: true, 8: true}, true)

	whole, resyncs := everyDecode(t, "the whole file", cs)
	if resyncs != 0 {
		t.Fatalf("the whole file: %d resynchronizations", resyncs)
	}
	want, resyncs := everyDecode(t, "packets 7 and 8 empty", emptied)
	if resyncs != 0 {
		t.Errorf("packets 7 and 8 empty: %d resynchronizations in a codestream with nothing wrong in it", resyncs)
	}
	for name, err := range map[string]error{
		"Decode":      func() error { _, err := Decode(bytes.NewReader(lost)); return err }(),
		"DecodeFloat": func() error { _, err := DecodeFloat(bytes.NewReader(lost)); return err }(),
	} {
		if !errors.Is(err, ErrTruncated) {
			t.Errorf("packets 7 and 8 gone: %s returned %v; want ErrTruncated", name, err)
		}
	}
	var got map[string][]int
	underTolerantDefault(func() { got, resyncs = everyDecode(t, "packets 7 and 8 gone", lost) })
	if resyncs != 1 {
		t.Errorf("packets 7 and 8 gone: %d resynchronizations, want 1: the segment of packet 9 where packet 7 was to be", resyncs)
	}
	changed := 0
	for i, v := range want["Decode"] {
		if v != whole["Decode"][i] {
			changed++
		}
	}
	if changed == 0 {
		t.Fatal("the image is the same without packets 7 and 8, so losing them would not show")
	}
	// The progressive decoder is fed packets by their addresses and has no
	// walk to lose its place in; the index of the damaged file is not this
	// test's subject.
	for _, name := range []string{"Decode", "DecodeConfigCost", "DecodeConfig at reduced resolution",
		"DecodeConfig of a region", "DecodeFloat", "DecodeFloatConfig with a layer limit"} {
		differ := 0
		for i, v := range got[name] {
			if v != want[name][i] {
				differ++
			}
		}
		if differ != 0 || len(got[name]) != len(want[name]) {
			t.Errorf("%s: %s", name, fmt.Sprintf("%d of %d samples differ from the decode with the two packets empty", differ, len(want[name])))
		}
	}
}

// TestSOPInFrontOfSomePacketsOfAnHTFileIsRead is the same for an HT
// codestream, whose packets go through the same walk.
//
// No reference writes one to start from: ojph_compress writes no SOP, and
// opj_compress writes no HT. So the file is this library's own, HT and
// lossless with SOP and EPH, 21 packets in one tile-part, with the segments
// taken out as in the Part 1 files and the rest keeping their numbers (A.8.1
// allows it for any packet). What it has to decode to is its source image,
// and to what the file it was made from decodes to at every entry point. The
// references were asked by hand, on files made the same way: opj_decompress
// 2.5.4 and ojph_expand 0.33.0 both return the source with a segment in
// front of every other packet and with none.
func TestSOPInFrontOfSomePacketsOfAnHTFileIsRead(t *testing.T) {
	const size = 64
	img := image.NewGray(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.Pix[y*size+x] = uint8(20 + (x*13+y*3)%200)
		}
	}
	src := img.Pix
	var buf bytes.Buffer
	if err := Encode(&buf, img, &Options{
		HighThroughput: true, Lossless: true, Format: FormatJ2K, NumResolutions: 3,
		EnableSOP: true, EnableEPH: true,
		PrecinctSizes: []PrecinctSize{{4, 4}, {4, 4}, {4, 4}},
	}); err != nil {
		t.Fatal(err)
	}
	cs := buf.Bytes()
	parts := pltParts(t, cs)
	if len(parts) != 1 {
		t.Fatalf("the fixture has %d tile-parts, want one", len(parts))
	}
	first := parts[0]
	bodies := sopPackets(t, cs[first.start:first.end])
	if len(bodies) != 21 {
		t.Fatalf("the file has %d packets, want 21", len(bodies))
	}
	whole, resyncs := everyDecode(t, "the HT file", cs)
	if resyncs != 0 {
		t.Fatalf("the HT file: %d resynchronizations", resyncs)
	}
	for i, v := range whole["Decode"] {
		if v != int(src[i]) {
			t.Fatalf("the HT file: sample %d is %d, the source has %d", i, v, src[i])
		}
	}
	for _, c := range []struct {
		what string
		keep func(k int) bool
	}{
		{"an SOP in front of every other packet", func(k int) bool { return k%2 == 0 }},
		{"an SOP in front of every third packet", func(k int) bool { return k%3 == 0 }},
		{"an SOP in front of the first packet only", func(k int) bool { return k == 0 }},
		{"no SOP at all", func(int) bool { return false }},
	} {
		sot := bytes.LastIndex(cs[:first.start], []byte{0xFF, 0x90, 0x00, 0x0A})
		made := append([]byte(nil), cs[:first.start]...)
		for k, body := range bodies {
			if c.keep(k) {
				made = append(made, 0xFF, 0x91, 0x00, 0x04, byte(k>>8), byte(k))
			}
			made = append(made, body...)
		}
		binary.BigEndian.PutUint32(made[sot+6:], uint32(len(made)-sot))
		made = append(made, cs[first.end:]...)

		got, resyncs := everyDecode(t, "HT, "+c.what, made)
		if resyncs != 0 {
			t.Errorf("HT, %s: %d resynchronizations in a file that has lost nothing", c.what, resyncs)
		}
		for name, want := range whole {
			differ := len(got[name]) - len(want)
			for i := 0; differ == 0 && i < len(want); i++ {
				if got[name][i] != want[i] {
					differ = 1
					for j := i + 1; j < len(want); j++ {
						if got[name][j] != want[j] {
							differ++
						}
					}
				}
			}
			if differ != 0 {
				t.Errorf("HT, %s, %s: %d of %d samples differ from the decode of the file it was made from", c.what, name, differ, len(want))
			}
		}
	}
}
