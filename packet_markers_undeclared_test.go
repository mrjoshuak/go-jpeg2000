package jpeg2000

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"math/rand"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// SOP and EPH markers that the coding style does not declare (defect 165).
// They were read as packet data: 10,787 and 10,723 of the 10,800 samples of a
// Part 1 file came back wrong with no error, as they do from OpenJPEG.

// withScod returns cs with bits of the Scod of its main header cleared and set.
func withScod(t *testing.T, cs []byte, clear, set byte) []byte {
	t.Helper()
	at := bytes.Index(cs, []byte{0xFF, 0x52})
	if at < 0 || at > firstSOT(cs) {
		t.Fatal("no COD in the main header")
	}
	cs = append([]byte(nil), cs...)
	cs[at+4] = cs[at+4]&^clear | set
	return cs
}

// packetReaders is every way into the packets of a codestream, by name, under
// the tolerance in force. packets are those of the file cs was made from.
func packetReaders(cs []byte, packets []Packet) map[string]func() error {
	corner := image.Rect(0, 0, 8, 8)
	return map[string]func() error{
		"DecodeConfig": func() error { _, err := DecodeConfig(bytes.NewReader(cs), nil); return err },
		"DecodeConfig, one resolution less": func() error {
			_, err := DecodeConfig(bytes.NewReader(cs), &Config{ReduceResolution: 1})
			return err
		},
		"DecodeConfig, an area": func() error {
			_, err := DecodeConfig(bytes.NewReader(cs), &Config{DecodeArea: &corner})
			return err
		},
		"DecodeFloat":      func() error { _, err := DecodeFloat(bytes.NewReader(cs)); return err },
		"BuildPacketIndex": func() error { _, err := BuildPacketIndex(cs); return err },
		"ExtractPackets":   func() error { _, err := ExtractPackets(cs); return err },
		"ProgressiveDecoder": func() error {
			pd, err := NewProgressiveDecoderFromCodestream(cs)
			if err != nil {
				return err
			}
			for _, p := range packets {
				if err := pd.FeedPacket(p); err != nil {
					return err
				}
			}
			_, err = pd.Reconstruct()
			return err
		},
	}
}

// markerFiles is files with SOP segments and EPH markers in every form the
// readers tell apart: both block coders, both writers, PLT and none, tiles,
// layers and tile-parts, and segments in front of some packets only.
func markerFiles(t *testing.T) map[string][]byte {
	files := map[string][]byte{}
	for _, name := range []string{"layers-prec16-sop-eph.j2k", "sop-plt.j2k", "sop-every-other.j2k", "sop-first-of-part.j2k"} {
		files[name] = readOracle(t, name)
	}
	img := image.NewGray(image.Rect(0, 0, 60, 45))
	rand.New(rand.NewSource(165)).Read(img.Pix)
	for i := range img.Pix {
		img.Pix[i] = img.Pix[i]/8 + uint8(i%60*3)
	}
	for _, ht := range []bool{false, true} {
		for _, plt := range []bool{false, true} {
			var buf bytes.Buffer
			o := &Options{Lossless: true, HighThroughput: ht, NumResolutions: 4, EnableSOP: true, EnableEPH: true, WritePacketLengths: plt}
			if err := Encode(&buf, img, o); err != nil {
				t.Fatal(err)
			}
			files[fmt.Sprintf("this package's, HT %v, PLT %v", ht, plt)] = buf.Bytes()
		}
	}
	return files
}

func TestUndeclaredPacketMarkersAreRefusedByName(t *testing.T) {
	defer SetDefaultTolerance(Strict)
	const sop, eph = codestream.CodingStyleSOP, codestream.CodingStyleEPH
	for name, cs := range markerFiles(t) {
		packets, err := ExtractPackets(cs)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, c := range []struct {
			what  string
			clear byte
			want  error
		}{
			{"as written", 0, nil},
			{"SOP undeclared", sop, errUndeclaredSOP},
			{"EPH undeclared", eph, errUndeclaredEPH},
			{"both undeclared", sop | eph, errUndeclaredSOP},
		} {
			for _, tolerance := range []Tolerance{Strict, Tolerant} {
				SetDefaultTolerance(tolerance)
				for how, read := range packetReaders(withScod(t, cs, c.clear, 0), packets) {
					if err := read(); !errors.Is(err, c.want) {
						t.Errorf("%s, %s, tolerance %v: %s: got error %v, want %v", name, c.what, tolerance, how, err, c.want)
					}
				}
			}
		}
	}
}

// TestDeclaredPacketMarkersThatAreNotThereAreNoError is the reverse: an SOP
// segment "may or may not" be there (A.8.1), and releases of this library
// before v1.5.9 declared EPH and wrote none.
func TestDeclaredPacketMarkersThatAreNotThereAreNoError(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 60, 45))
	rand.New(rand.NewSource(166)).Read(img.Pix)
	for _, ht := range []bool{false, true} {
		var buf bytes.Buffer
		if err := Encode(&buf, img, &Options{Lossless: true, HighThroughput: ht, NumResolutions: 4}); err != nil {
			t.Fatal(err)
		}
		packets, err := ExtractPackets(buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		cs := withScod(t, buf.Bytes(), 0, codestream.CodingStyleSOP|codestream.CodingStyleEPH)
		for how, read := range packetReaders(cs, packets) {
			if err := read(); err != nil {
				t.Errorf("HT %v: %s: %v", ht, how, err)
			}
		}
		got, err := Decode(bytes.NewReader(cs))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.(*image.Gray).Pix, img.Pix) {
			t.Errorf("HT %v: the samples are not those encoded", ht)
		}
	}
}

// TestAnEPHMarkerAfterOneHeaderAndNotAnotherIsDamage: every header has the
// marker or none has, so in a file whose first header has none, two bytes like
// it after a later one are damage to that packet. With SOP segments a tolerant
// decode leaves the packet out and goes on.
func TestAnEPHMarkerAfterOneHeaderAndNotAnotherIsDamage(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 60, 45))
	rand.New(rand.NewSource(167)).Read(img.Pix)
	var buf bytes.Buffer
	if err := Encode(&buf, img, &Options{Lossless: true, NumResolutions: 4, EnableSOP: true}); err != nil {
		t.Fatal(err)
	}
	cs := buf.Bytes()
	second := bytes.Index(cs, []byte{0xFF, 0x91, 0, 4, 0, 1})
	if second < 0 {
		t.Fatal("no second packet")
	}
	copy(cs[second+sopSegmentLen:], []byte{0, 0xFF, 0x92}) // an empty packet, and the marker
	if _, err := Decode(bytes.NewReader(cs)); !errors.Is(err, ErrTruncated) {
		t.Errorf("Decode: got error %v, want one that wraps ErrTruncated", err)
	}
	if _, err := BuildPacketIndex(cs); !errors.Is(err, ErrTruncated) {
		t.Errorf("BuildPacketIndex: got error %v, want one that wraps ErrTruncated", err)
	}
	report := &Report{}
	if _, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: report}); err != nil || len(report.Tolerated) == 0 {
		t.Errorf("a tolerant decode: error %v, %d tolerated, want none and at least one", err, len(report.Tolerated))
	}
}

// TestWhatComesFirstInAPacketIsWhatItIsRefusedFor gives every reader a packet
// with an undeclared marker and a value no codestream holds. The SOP segment is
// before the header, so it is named, whatever the tolerance. The value is before
// the EPH marker, and where the header ends is not known once it is refused, so
// the value is named, and a tolerant reader loses the packet and goes on.
func TestWhatComesFirstInAPacketIsWhatItIsRefusedFor(t *testing.T) {
	sop := []byte{0xFF, 0x91, 0, 4, 0, 0}
	for _, ht := range []bool{false, true} {
		b := readOneBlock(t, ht)
		n, most := uint64(len(b.data)), uint64(maxLength)
		if ht {
			most = maxHTCleanupLength
		}
		withEPH := func(packet []byte) []byte {
			header := packet[:len(packet)-len(b.data)]
			return append(append(append([]byte(nil), header...), 0xFF, 0x92), b.data...)
		}
		// The marker alone is seen where it was put.
		for _, tolerance := range []Tolerance{Strict, Tolerant} {
			b.requireMarkerNamed(t, "EPH alone", tolerance, errUndeclaredEPH, withEPH(b.packet(b.zero, 12, n)))
		}
		for _, c := range []struct {
			says   string
			packet []byte
		}{
			{"more than", b.packet(b.zero, 64, 1<<40)},
			// Refused at the last bit of its header, with the marker next.
			{"more than", b.packet(b.zero, 64, most+1)},
			{"zero bit-planes", b.packet(maxZeroPlanes+1, 12, n)},
		} {
			b.requireRefused(t, coderName(ht)+", EPH", c.says, withEPH(c.packet))
			for _, tolerance := range []Tolerance{Strict, Tolerant} {
				b.requireMarkerNamed(t, "SOP, "+c.says, tolerance, errUndeclaredSOP, append(sop[:6:6], c.packet...))
				b.requireMarkerNamed(t, "SOP and EPH, "+c.says, tolerance, errUndeclaredSOP, append(sop[:6:6], withEPH(c.packet)...))
			}
		}
	}
}

func (b oneBlock) requireMarkerNamed(t *testing.T, what string, tolerance Tolerance, want error, packet []byte) {
	t.Helper()
	defer SetDefaultTolerance(Strict)
	SetDefaultTolerance(tolerance)
	_, errs := b.read(b.file(packet), packet)
	for how, err := range errs {
		if !errors.Is(err, want) || isPacketValue(err) {
			t.Errorf("%s, tolerance %v: %s: got error %v, want %v", what, tolerance, how, err, want)
		}
	}
}

// TestAWalkThatGoesOnPastAValueStillNamesTheMarker: with SOP segments a
// tolerant reader goes on at the next packet, and that one has an undeclared
// EPH marker. The file is malformed, and is refused as any such file is. A
// tolerant index ends a tile at its first damaged packet, reads none after it and
// returns none, so it has no marker to name.
func TestAWalkThatGoesOnPastAValueStillNamesTheMarker(t *testing.T) {
	defer SetDefaultTolerance(Strict)
	img := image.NewGray(image.Rect(0, 0, 60, 45))
	rand.New(rand.NewSource(169)).Read(img.Pix)
	var buf bytes.Buffer
	if err := Encode(&buf, img, &Options{Lossless: true, NumResolutions: 3, EnableSOP: true, EnableEPH: true}); err != nil {
		t.Fatal(err)
	}
	cs := withScod(t, buf.Bytes(), codestream.CodingStyleEPH, 0)
	packets, err := ExtractPackets(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(cs, packets[0].Data)
	if at < 0 || len(packets[0].Data) < 30 {
		t.Fatalf("the first packet is at %d, of %d bytes", at, len(packets[0].Data))
	}
	copy(cs[at+6:], append([]byte{0xC0}, make([]byte, 20)...)) // more than 74 zeros
	packets[0].Data = cs[at : at+len(packets[0].Data)]
	for how, read := range packetReaders(cs, packets) {
		SetDefaultTolerance(Strict)
		if err := read(); !isPacketValue(err) {
			t.Errorf("strict: %s: got error %v, want the value refused", how, err)
		}
		SetDefaultTolerance(Tolerant)
		want := errUndeclaredEPH
		if how == "BuildPacketIndex" || how == "ExtractPackets" {
			want = nil
		}
		if err := read(); !errors.Is(err, want) {
			t.Errorf("tolerant: %s: got error %v, want %v", how, err, want)
		}
	}
	got, err := ExtractPackets(cs)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range got {
		if len(p.Data) > 0 {
			t.Errorf("the tolerant index has %d bytes for %+v, after the damage", len(p.Data), p.Address)
		}
	}
}

// TestPacketsFromAnIndexPLTPlacedAreRefusedWhereTheyHaveAMarker states a limit
// of the packet index. Where PLT places the packets it reads the first of each
// tile and no other, so markers that begin at a later packet are not seen, and
// the packets it returns have them. Their bytes are where the index says. What
// decodes them, the progressive decoder, refuses each packet that has one.
func TestPacketsFromAnIndexPLTPlacedAreRefusedWhereTheyHaveAMarker(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 60, 45))
	rand.New(rand.NewSource(168)).Read(img.Pix)
	encode := func(o Options) ([]byte, []Packet) {
		o.Lossless, o.NumResolutions, o.WritePacketLengths = true, 4, true
		var buf bytes.Buffer
		if err := Encode(&buf, img, &o); err != nil {
			t.Fatal(err)
		}
		packets, err := ExtractPackets(buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		return buf.Bytes(), packets
	}
	plain, first := encode(Options{})
	for _, c := range []struct {
		with Options
		want error
	}{{Options{EnableSOP: true}, errUndeclaredSOP}, {Options{EnableEPH: true}, errUndeclaredEPH}} {
		_, marked := encode(c.with)
		// The first packet without the marker and the later ones with it, under
		// a header that declares none.
		pd := feedInto(t, plain, append([]Packet{first[0]}, marked[1:]...))
		if _, err := pd.Reconstruct(); !errors.Is(err, c.want) {
			t.Errorf("got error %v, want %v", err, c.want)
		}
	}
}
