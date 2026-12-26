package jpeg2000

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// A packet fed to the progressive decoder with bytes missing from its end
// (defect 105). Its coding passes were counted and its later layers read after
// it, so the image was further from the source than one without it, with no
// error. A partial download is what the decoder is for.

// feedInto returns a decoder of cs fed the packets given, in their order.
func feedInto(t *testing.T, cs []byte, packets []Packet) *ProgressiveDecoder {
	t.Helper()
	pd, err := NewProgressiveDecoderFromCodestream(cs)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range packets {
		if err := pd.FeedPacket(p); err != nil {
			t.Fatal(err)
		}
	}
	return pd
}

// sameImage reports whether two images have the same size and samples.
func sameImage(a, b *FloatImage) bool {
	if a.Width != b.Width || a.Height != b.Height || len(a.Components) != len(b.Components) {
		return false
	}
	for c := range a.Components {
		if !sameSamples(a.Components[c], b.Components[c]) {
			return false
		}
	}
	return true
}

// samePrecinct reports whether two packets are layers of one precinct.
func samePrecinct(a, b PacketAddress) bool {
	b.Layer = a.Layer
	return a == b
}

// requireShortPacket holds a decoder that has been fed, in any order, every
// packet of a file with one of them short, to its contract: by default no
// image and an ErrTruncated that names the packet, and under a tolerant
// default the image want.
func requireShortPacket(t *testing.T, what string, pd *ProgressiveDecoder, a PacketAddress, want *FloatImage) {
	t.Helper()
	img, err := pd.Reconstruct()
	name := fmt.Sprintf("tile %d, resolution %d, layer %d, component %d, precinct %d ", a.Tile, a.Resolution, a.Layer, a.Component, a.Precinct)
	if img != nil || !errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "feed the whole packet") {
		t.Fatalf("%s: Reconstruct returned an image (%v) and %v; want no image and an ErrTruncated naming %s", what, img != nil, err, name)
	}
	underTolerantDefault(func() { img, err = pd.Reconstruct() })
	if err != nil {
		t.Fatalf("%s, tolerant: %v", what, err)
	}
	if !sameImage(img, want) {
		t.Fatalf("%s, tolerant: not the image of the packets without it and the later layers of its precinct", what)
	}
}

// TestAShortPacketGivesNoImageOrTheOneWithoutIt feeds every packet of a file
// with one of them short, for every length from a byte to one less than whole,
// and for every packet of the file or a choice of them. The cuts fall in the
// header and in the body, and both are counted.
//
// What the tolerant image is held to is the image of whole packets only: all
// but the short one and the later layers of its precinct, never fed. That one
// is itself held to a decode, where the file is cut so that its packets are
// the ones left out (TestAFileCutShortFedPacketByPacketIsItsTolerantDecode).
//
// The files are OpenJPEG's, Part 1 in three layers and in four, OpenJPH's, HT,
// and OpenJPEG's in two tiles with SOP and in three components.
func TestAShortPacketGivesNoImageOrTheOneWithoutIt(t *testing.T) {
	for _, f := range []struct {
		name  string
		every int // one packet in so many
	}{{"tpl-plt.j2k", 5}, {"layers-tpl.j2k", 1}, {"ht-placement-rev.j2c", 1}, {"tpr-tiles.j2c", 5}, {"tpl-plt-sop-tiles.j2k", 7}, {"depth5-rgb.j2k", 2}} {
		cs := readOracle(t, f.name)
		packets, err := ExtractPackets(cs)
		if err != nil {
			t.Fatal(err)
		}
		h, _, err := parseMainHeader(cs)
		if err != nil {
			t.Fatal(err)
		}
		inHeader, inBody := 0, 0
		for i := 0; i < len(packets); i += f.every {
			short := packets[i]
			var rest []Packet
			for _, p := range packets {
				if !samePrecinct(p.Address, short.Address) || p.Address.Layer < short.Address.Layer {
					rest = append(rest, p)
				}
			}
			want, err := feedInto(t, cs, rest).Reconstruct()
			if err != nil {
				t.Fatal(err)
			}
			for n := 1; n < len(short.Data); n++ {
				if underRaceDetector && n%9 != 1 {
					continue
				}
				fed := append([]Packet(nil), packets...)
				fed[i].Data = short.Data[:n]
				pd := feedInto(t, cs, fed)
				requireShortPacket(t, fmt.Sprintf("%s, packet %d cut to %d of %d bytes", f.name, i, n, len(short.Data)), pd, short.Address, want)
				if short.Address.Layer == 0 {
					// A first layer is read with nothing before it.
					r := newPktReader(short.Data[:n], h)
					set := newPrecinctSetOfTile(h, short.Address)
					if readPacketStart(r) {
						_ = readPacketBody(r, set.build(int(short.Address.Precinct)), 0, false)
					}
					if r.short {
						inBody++
					} else {
						inHeader++
					}
				}
			}
		}
		if inHeader == 0 || inBody == 0 {
			t.Errorf("%s: %d cuts of a first layer's packet in its header and %d in its body; both are wanted", f.name, inHeader, inBody)
		}
	}
}

// TestAShortPacketIsFoundWhateverTheOrder feeds the packets of OpenJPEG's
// files, one of a middle layer short, forwards, backwards, by layer from the
// last, which brings the short one before the layers under it, and with the
// short one first and last. Then it leaves the layer before the short one
// out: the short one cannot be read, takes no part and is no error, and is
// found when that layer comes.
func TestAShortPacketIsFoundWhateverTheOrder(t *testing.T) {
	cs := readOracle(t, "layers-tpl.j2k")
	packets, err := ExtractPackets(cs)
	if err != nil {
		t.Fatal(err)
	}
	short := -1
	for i, p := range packets {
		if p.Address.Layer == 2 && p.Address.Resolution == 1 {
			short = i
		}
	}
	a := packets[short].Address
	whole := packets[short]
	packets[short].Data = whole.Data[:len(whole.Data)-1]
	var before, without []Packet // of its precinct, the layers before it; and all but the one just before
	for _, p := range packets {
		if !samePrecinct(p.Address, a) || p.Address.Layer < a.Layer {
			before = append(before, p)
		}
		if !samePrecinct(p.Address, a) || p.Address.Layer != a.Layer-1 {
			without = append(without, p)
		}
	}
	want, err := feedInto(t, cs, before).Reconstruct()
	if err != nil {
		t.Fatal(err)
	}

	backwards := make([]Packet, 0, len(packets))
	for i := range packets {
		backwards = append(backwards, packets[len(packets)-1-i])
	}
	var byLayer, others []Packet
	for l := 3; l >= 0; l-- {
		for _, p := range packets {
			if int(p.Address.Layer) == l {
				byLayer = append(byLayer, p)
			}
		}
	}
	for i, p := range packets {
		if i != short {
			others = append(others, p)
		}
	}
	for name, order := range map[string][]Packet{
		"forwards":                 packets,
		"backwards":                backwards,
		"from the last layer":      byLayer,
		"with the short one first": append([]Packet{packets[short]}, others...),
		"with the short one last":  append(append([]Packet{}, others...), packets[short]),
	} {
		if len(order) != len(packets) {
			t.Fatalf("%s: %d packets of %d", name, len(order), len(packets))
		}
		requireShortPacket(t, "fed "+name, feedInto(t, cs, order), a, want)
	}

	pd := feedInto(t, cs, without)
	if _, err := pd.Reconstruct(); err != nil {
		t.Errorf("the layer before the short one has not arrived: %v; nothing can say yet that it is short", err)
	}
	for _, p := range packets {
		if samePrecinct(p.Address, a) && p.Address.Layer == a.Layer-1 {
			pd.FeedPacket(p)
		}
	}
	requireShortPacket(t, "the layer before the short one last", pd, a, want)
}

// TestAShortPacketAndAWholeOne feeds one packet twice. The whole one wins in
// either order: after the short one it replaces it and clears the error, and
// before it, it stays, because the short one is the first bytes of what is
// held. Data that is not that replaces what is held, as it always has. A
// packet with no data is one that has not arrived, before and after.
func TestAShortPacketAndAWholeOne(t *testing.T) {
	for _, name := range []string{"layers-tpl.j2k", "ht-placement-rev.j2c"} {
		cs := readOracle(t, name)
		packets, err := ExtractPackets(cs)
		if err != nil {
			t.Fatal(err)
		}
		want, err := DecodeFloat(bytes.NewReader(cs))
		if err != nil {
			t.Fatal(err)
		}
		for i, p := range packets {
			short := Packet{Address: p.Address, Data: p.Data[:max(1, len(p.Data)/2)]}
			none := Packet{Address: p.Address}
			for what, again := range map[string][]Packet{
				"short then whole":          {short, p},
				"whole then short":          {p, short},
				"none then whole then none": {none, p, none},
			} {
				fed := append(append(append([]Packet{}, packets[:i]...), again...), packets[i+1:]...)
				pd := feedInto(t, cs, fed)
				got, err := pd.Reconstruct()
				if err != nil || !sameImage(got, want) {
					t.Fatalf("%s, packet %d fed %s: %v, or not the decode of the file", name, i, what, err)
				}
				if !pd.Complete() {
					t.Errorf("%s, packet %d fed %s: not Complete", name, i, what)
				}
			}
			// Never whole, and never there: the same as not fed.
			left := append(append([]Packet{}, packets[:i]...), packets[i+1:]...)
			pd := feedInto(t, cs, append(append([]Packet{}, left...), none))
			missing, err := feedInto(t, cs, left).Reconstruct()
			if err != nil {
				t.Fatal(err)
			}
			if got, err := pd.Reconstruct(); err != nil || !sameImage(got, missing) || pd.Complete() || len(pd.ReceivedPackets()) != len(left) {
				t.Errorf("%s, packet %d fed with no data: %v, Complete %v, %d received; it has not arrived", name, i, err, pd.Complete(), len(pd.ReceivedPackets()))
			}
			// Other bytes replace it, short as they are.
			other := Packet{Address: p.Address, Data: append([]byte(nil), short.Data...)}
			other.Data[0] ^= 0xFF
			pd = feedInto(t, cs, append(append([]Packet{}, packets...), other))
			if !bytes.Equal(pd.receivedPkts[p.Address], other.Data) {
				t.Errorf("%s, packet %d: other data fed after it did not replace it", name, i)
			}
		}
	}
}

// TestAFileCutShortFedPacketByPacketIsItsTolerantDecode cuts files at the end
// of each packet, indexes what is left tolerantly and feeds the packets. The
// image is the tolerant decode of the cut file wherever a packet of every
// resolution is there, so that both are of the whole size, which is what ties
// the images the tests above compare to a decode.
func TestAFileCutShortFedPacketByPacketIsItsTolerantDecode(t *testing.T) {
	for _, name := range []string{"layers-tpl.j2k", "layers-prec16.j2k", "ht-placement-rev.j2c"} {
		cs := readOracle(t, name)
		idx, err := BuildPacketIndex(cs)
		if err != nil {
			t.Fatal(err)
		}
		held := 0
		for _, a := range idx.AllAddresses() {
			r, _ := idx.Range(a)
			cut := cs[:r.Offset+r.Length]
			want, err := DecodeFloatConfig(bytes.NewReader(cut), &Config{Tolerance: Tolerant})
			if err != nil {
				t.Fatal(err)
			}
			var packets []Packet
			underTolerantDefault(func() { packets, err = ExtractPackets(cut) })
			if err != nil {
				t.Fatal(err)
			}
			got, err := feedInto(t, cs, packets).Reconstruct()
			if err != nil {
				t.Fatalf("%s cut to %d: %v", name, len(cut), err)
			}
			if got.Width != want.Width {
				continue
			}
			held++
			if !sameImage(got, want) {
				t.Fatalf("%s cut to %d: fed packet by packet it is not the tolerant decode", name, len(cut))
			}
		}
		if held == 0 {
			t.Errorf("%s: no cut gave an image of the whole size", name)
		}
	}
}

// newPrecinctSetOfTile is the partition a packet's precinct is in, for a test
// to read the packet with.
func newPrecinctSetOfTile(h *codestream.Header, a PacketAddress) *precinctSet {
	g, _, _, _, _ := headerGrid(h, a.Tile)
	return g.set(int(a.Component), int(a.Resolution))
}
