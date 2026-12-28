package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"reflect"
	"strings"
	"testing"
)

// markerCase is a file whose tile-parts, or the bytes between them, were
// changed, and what a reader is to make of it.
type markerCase struct {
	name string
	cs   []byte
	src  *image.Gray
	want map[PacketAddress][]byte // the packets of the file before the change
	// strict is what the error of a strict reader says, empty where the file is
	// legal. missing says that the tile is listed as missing by a tolerant one,
	// which otherwise returns every sample and every packet.
	strict  string
	missing bool
	// more says that the file declares a tile-part it does not have, which a
	// decode lists.
	more bool
}

// tileParts returns the main header of a file and each of its tile-parts.
func (f psotFile) tileParts() (main []byte, parts [][]byte) {
	for _, p := range f.at {
		parts = append(parts, append([]byte{}, f.cs[p:p+f.psot(p)]...))
	}
	return append([]byte{}, f.cs[:f.at[0]]...), parts
}

func joined(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

var eocMarker = []byte{0xFF, 0xD9}

// threeParts is a file of one tile in a tile-part for each of its three
// resolutions.
func threeParts(t *testing.T) psotFile {
	t.Helper()
	o := DefaultOptions()
	o.TilePartsPerResolution = true
	f := newPsotFile(t, 64, o)
	if len(f.at) != 3 {
		t.Fatalf("%d tile-parts, want 3", len(f.at))
	}
	return f
}

func markerCases(t *testing.T) []markerCase {
	t.Helper()
	f := threeParts(t)
	want, err := packetBytes(t, f.cs)
	if err != nil {
		t.Fatal(err)
	}
	var out []markerCase
	add := func(name, strict string, missing bool, cs []byte) {
		out = append(out, markerCase{name: name, cs: cs, src: f.src, want: want, strict: strict, missing: missing})
	}

	for _, tnsot := range [][3]byte{
		{0, 0, 0}, {3, 0, 0}, {0, 3, 0}, {0, 0, 3}, // Table A.6
		// tolerated: these are wrong, and OpenJPH reads them
		{1, 3, 3}, {3, 2, 3}, {0, 2, 0},
		// tolerated: OpenJPEG reads it, and OpenJPH refuses it
		{2, 2, 2},
		// tolerated: both read it
		{3, 3, 4},
	} {
		cs := append([]byte{}, f.cs...)
		for i, p := range f.at {
			cs[p+11] = tnsot[i]
		}
		out = append(out, markerCase{name: fmt.Sprintf("TNsot %d", tnsot), cs: cs, src: f.src, want: want, more: tnsot == [3]byte{3, 3, 4}})
	}

	main, p := f.tileParts()
	add("a zero byte between tile-parts", "Psot", false, joined(main, p[0], []byte{0}, p[1], p[2], eocMarker))
	add("zeros before EOC", "Psot", false, joined(main, p[0], p[1], p[2], make([]byte, 5), eocMarker))
	add("a byte between tile-parts", "Psot", true, joined(main, p[0], []byte{0x55}, p[1], p[2], eocMarker))
	return out
}

// everyReader runs a codestream through each reader of tile-parts.
func everyReader(cs []byte) map[string]error {
	area := image.Rect(8, 8, 40, 40)
	out := map[string]error{}
	_, _, out["image.Decode"] = image.Decode(bytes.NewReader(cs))
	_, out["Decode"] = Decode(bytes.NewReader(cs))
	_, out["an area"] = DecodeConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
	_, out["reduced"] = DecodeConfig(bytes.NewReader(cs), &Config{ReduceResolution: 1})
	_, out["DecodeFloat"] = DecodeFloat(bytes.NewReader(cs))
	_, out["an area, DecodeFloat"] = DecodeFloatConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
	_, out["BuildPacketIndex"] = BuildPacketIndex(cs)
	_, out["ExtractPackets"] = ExtractPackets(cs)
	_, out["ProgressiveDecoder"] = NewProgressiveDecoderFromCodestream(cs)
	return out
}

// TestEveryReaderHasOneVerdictOnTileParts holds each reader to one answer about
// the tile-parts of a file.
//
// TNsot is "the correct number of tile-parts for that tile and zero" (T.800
// A.4.2, Table A.6). A wrong one that a reference reads past to the right samples
// is taken: the index went by it, and held one or two of these three packets.
// Measured with opj_decompress 2.5.4, and ojph_expand on an HT file with the same
// numbers. opj_decompress returns wrong samples for 1 3 3, 3 2 3 and 0 2 0.
//
// Where a tile-part ends by its Psot there is an SOT or EOC marker. Bytes that
// are in no tile-part are refused, though ojph_expand reads past them to the
// right samples; opj_decompress refuses them. A tile-part followed by bytes
// that are no marker cannot be told from one whose Psot is too short, and that
// one decodes to wrong samples: read on in silence, it would come back wherever
// Psot falls between two packets (defect 170).
func TestEveryReaderHasOneVerdictOnTileParts(t *testing.T) {
	for _, c := range markerCases(t) {
		t.Run(c.name, func(t *testing.T) {
			for reader, err := range everyReader(c.cs) {
				if c.strict == "" && err != nil {
					t.Errorf("%s: %v", reader, err)
				}
				if c.strict != "" && (err == nil || !strings.Contains(err.Error(), c.strict) || !strings.Contains(err.Error(), "A.4.2")) {
					t.Errorf("%s: %v; want one that names %s and A.4.2", reader, err, c.strict)
				}
			}
			// These read the main header alone.
			if _, err := DecodeMetadata(bytes.NewReader(c.cs)); err != nil {
				t.Errorf("DecodeMetadata: %v", err)
			}

			rep := &Report{}
			img, err := DecodeConfig(bytes.NewReader(c.cs), &Config{Tolerance: Tolerant, Report: rep})
			if err != nil {
				t.Fatalf("tolerant: %v", err)
			}
			wantListed := 1
			if c.strict == "" && !c.more {
				wantListed = 0
			} else if c.missing {
				wantListed = 2
			}
			if len(rep.Tolerated) != wantListed {
				t.Errorf("tolerant: the report is %v, want %d entries", rep.Tolerated, wantListed)
			}
			if !c.missing && !bytes.Equal(img.(*image.Gray).Pix, c.src.Pix) {
				t.Error("tolerant: samples are wrong")
			}

			SetDefaultTolerance(Tolerant)
			defer SetDefaultTolerance(Strict)
			held, err := packetBytes(t, c.cs)
			if err != nil {
				t.Fatalf("tolerant index: %v", err)
			}
			want := c.want
			if c.missing {
				want = map[PacketAddress][]byte{}
			}
			if !reflect.DeepEqual(held, want) {
				t.Errorf("tolerant index: %d packets, want the %d of the file", len(held), len(want))
			}
		})
	}
}

// TestATilePartOfATileTheImageDoesNotHaveIsRefused puts a tile-part of another
// tile into a file of one tile: Isot is the number of a tile of the image, from
// 0 (T.800 A.4.2). It was passed over with no error.
//
// opj_decompress 2.5.4 exits 1 with "Invalid tile number 7" where it is not the
// last, and has stopped before it where it is; ojph_expand exits 255 with "wrong
// tile index" wherever it is.
func TestATilePartOfATileTheImageDoesNotHaveIsRefused(t *testing.T) {
	for _, ht := range []bool{false, true} {
		o := DefaultOptions()
		o.TilePartsPerResolution, o.HighThroughput = true, ht
		f := newPsotFile(t, 64, o)
		want, err := packetBytes(t, f.cs)
		if err != nil || len(want) != 3 {
			t.Fatalf("%d packets, want 3, err %v", len(want), err)
		}
		main, p := f.tileParts()
		stray := func(tile byte) []byte {
			tp := append([]byte{}, p[0]...)
			tp[5], tp[11] = tile, 1
			return tp
		}
		for name, cs := range map[string][]byte{
			"first":                    joined(main, stray(7), p[0], p[1], p[2], eocMarker),
			"in the middle":            joined(main, p[0], stray(7), p[1], p[2], eocMarker),
			"last":                     joined(main, p[0], p[1], p[2], stray(7), eocMarker),
			"the first number too big": joined(main, p[0], stray(1), p[1], p[2], eocMarker),
			"twice":                    joined(main, p[0], stray(7), p[1], stray(7), p[2], eocMarker),
		} {
			t.Run(fmt.Sprintf("HT %v, %s", ht, name), func(t *testing.T) {
				for reader, err := range everyReader(cs) {
					if err == nil || !strings.Contains(err.Error(), "malformed") || !strings.Contains(err.Error(), "Isot") || errors.Is(err, ErrTruncated) {
						t.Errorf("%s: %v; want one that says malformed and names Isot", reader, err)
					}
				}
				rep := &Report{}
				img, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: rep})
				if err != nil {
					t.Fatalf("tolerant: %v", err)
				}
				if !bytes.Equal(img.(*image.Gray).Pix, f.src.Pix) {
					t.Error("tolerant: samples are wrong")
				}
				if len(rep.Tolerated) != 1 || !strings.Contains(rep.Tolerated[0].Error(), "Isot") {
					t.Errorf("tolerant: the report is %v, want the one Isot", rep.Tolerated)
				}
				SetDefaultTolerance(Tolerant)
				defer SetDefaultTolerance(Strict)
				if held, err := packetBytes(t, cs); err != nil || !reflect.DeepEqual(held, want) {
					t.Errorf("tolerant index: %d packets, want the 3 of the file, err %v", len(held), err)
				}
				if _, err := NewProgressiveDecoderFromCodestream(cs); err != nil {
					t.Errorf("tolerant progressive: %v", err)
				}
			})
		}
	}
}

// TestTheLargestTNsotSaysWhatIsMissing takes the last of three tile-parts from a
// tile whose first says there are two. The next says three, so one is missing,
// and a decode that needs it is refused.
func TestTheLargestTNsotSaysWhatIsMissing(t *testing.T) {
	main, p := threeParts(t).tileParts()
	for _, tnsot := range [][2]byte{{2, 3}, {3, 2}} {
		p[0][11], p[1][11] = tnsot[0], tnsot[1]
		cs := joined(main, p[0], p[1], eocMarker)
		if _, err := Decode(bytes.NewReader(cs)); !errors.Is(err, ErrTruncated) {
			t.Errorf("TNsot %d: %v, want ErrTruncated", tnsot, err)
		}
		if held, err := packetBytes(t, cs); err != nil || len(held) != 2 {
			t.Errorf("TNsot %d: the index has %d packets, want 2, err %v", tnsot, len(held), err)
		}
	}
}

// TestACodeThatIsNoMarkerInATilePartHeaderIsNamed puts 0x1234 where a marker of a
// tile-part header belongs: "The first byte of every marker is 0xFF" (T.800
// A.1). The tile was taken for one that is not in the file, and the file for
// one cut short.
func TestACodeThatIsNoMarkerInATilePartHeaderIsNamed(t *testing.T) {
	f := newPsotFile(t, 64, DefaultOptions())
	cs := append([]byte{}, f.cs[:f.at[0]+12]...)
	cs = append(cs, 0x12, 0x34, 0, 4, 0, 0)
	cs = append(cs, f.cs[f.at[0]+12:]...)
	binary.BigEndian.PutUint32(cs[f.at[0]+6:], uint32(f.psot(f.at[0])+6))
	for reader, err := range everyReader(cs) {
		if err == nil || !strings.Contains(err.Error(), "malformed") || !strings.Contains(err.Error(), "0x1234") || errors.Is(err, ErrTruncated) {
			t.Errorf("%s: %v; want one that says malformed and 0x1234", reader, err)
		}
	}
	rep := &Report{}
	if _, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: rep}); err != nil || len(rep.Tolerated) != 2 {
		t.Errorf("tolerant: %v, report %v; want the header and the tile listed", err, rep.Tolerated)
	}
}

// TestNoReaderGoesPastEOC puts the rest of a codestream after an EOC marker.
// "The EOC marker indicates the end of the codestream" (T.800 A.4.4), so every
// reader is to return what it does for the file that stops there: a decode
// read on, and the index did not. opj_decompress and ojph_expand stop there too.
func TestNoReaderGoesPastEOC(t *testing.T) {
	f := threeParts(t)
	main, p := f.tileParts()
	psot := func(part []byte, n uint32) []byte {
		out := append([]byte{}, part...)
		binary.BigEndian.PutUint32(out[6:], n)
		return out
	}
	untold := func(part []byte) []byte {
		out := append([]byte{}, part...)
		out[11] = 0
		return out
	}
	n := uint32(len(p[1]))
	for _, c := range []struct {
		name string
		head []byte // up to the EOC marker
		rest []byte
	}{
		{"a tile-part", joined(main, p[0], p[1]), p[2]},
		{"a tile-part, their number not given", joined(main, untold(p[0]), untold(p[1])), untold(p[2])},
		{"a tile-part, after a Psot of 0", joined(main, p[0], psot(p[1], 0)), p[2]},
		{"a tile-part, after a Psot past the end", joined(main, p[0], psot(p[1], 1<<30)), p[2]},
		{"zeros", joined(main, p[0], p[1], p[2]), make([]byte, 9)},
		{"zeros, after a Psot of 0", joined(main, p[0], p[1], psot(p[2], 0)), make([]byte, 9)},
	} {
		t.Run(c.name, func(t *testing.T) {
			ends, goesOn := joined(c.head, eocMarker), joined(c.head, eocMarker, c.rest, eocMarker)
			want := everyReader(ends)
			for reader, err := range everyReader(goesOn) {
				if (err == nil) != (want[reader] == nil) || errors.Is(err, ErrTruncated) != errors.Is(want[reader], ErrTruncated) {
					t.Errorf("%s: %v; without what follows EOC %v", reader, err, want[reader])
				}
			}
			for _, tol := range []Tolerance{Strict, Tolerant} {
				a, errA := DecodeConfig(bytes.NewReader(ends), &Config{Tolerance: tol})
				b, errB := DecodeConfig(bytes.NewReader(goesOn), &Config{Tolerance: tol})
				if (errA == nil) != (errB == nil) || errA == nil && !bytes.Equal(a.(*image.Gray).Pix, b.(*image.Gray).Pix) {
					t.Errorf("tolerance %d: not the image of the file that ends at EOC (%v, %v)", tol, errA, errB)
				}
			}
			SetDefaultTolerance(Tolerant)
			defer SetDefaultTolerance(Strict)
			a, errA := packetBytes(t, ends)
			b, errB := packetBytes(t, goesOn)
			if errA != nil || errB != nil || !reflect.DeepEqual(a, b) {
				t.Errorf("index: %d packets, and %d without what follows EOC (%v, %v)", len(b), len(a), errB, errA)
			}
		})
	}

	// A Psot that leads over an EOC marker to an SOT marker.
	cs := joined(main, p[0], psot(p[1], n+2), eocMarker, p[2], eocMarker)
	for reader, err := range everyReader(cs) {
		if err == nil || !strings.Contains(err.Error(), "Psot") {
			t.Errorf("a Psot over EOC: %s: %v; want an error that names Psot", reader, err)
		}
	}
}

// TestAStrayByteIsNotTakenForAPacket gives a tile a tile-part too few and a byte
// too many, so that its packets, with the byte read as one that is empty, are as
// many as they should be and end where the data does. Nothing then shows that
// they are the packets they are read as, and the tile is left out.
func TestAStrayByteIsNotTakenForAPacket(t *testing.T) {
	src := tpImage(64, 64)
	o := DefaultOptions()
	o.Format, o.Lossless, o.NumResolutions, o.NumLayers = FormatJ2K, true, 1, 4
	var buf bytes.Buffer
	if err := Encode(&buf, src, o); err != nil {
		t.Fatal(err)
	}
	packets, err := ExtractPackets(buf.Bytes())
	if err != nil || len(packets) != 4 {
		t.Fatalf("%d packets, want 4, err %v", len(packets), err)
	}
	part := func(i byte, data ...[]byte) []byte {
		body := joined(data...)
		tp := []byte{0xFF, 0x90, 0, 10, 0, 0, 0, 0, 0, 0, i, 2, 0xFF, 0x93}
		binary.BigEndian.PutUint32(tp[6:], uint32(len(tp)+len(body)))
		return append(tp, body...)
	}
	main := buf.Bytes()[:firstSOT(buf.Bytes())]
	cs := joined(main, part(0, packets[0].Data), []byte{0}, part(1, packets[1].Data, packets[2].Data), eocMarker)

	rep := &Report{}
	img, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: rep})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Tolerated) != 2 {
		t.Errorf("the report is %v, want the Psot and the tile", rep.Tolerated)
	}
	for i, v := range img.(*image.Gray).Pix {
		if v != 128 { // a sample of a tile with no packets
			t.Fatalf("sample %d is %d, want 128", i, v)
		}
	}
	SetDefaultTolerance(Tolerant)
	defer SetDefaultTolerance(Strict)
	if held, err := packetBytes(t, cs); err != nil || len(held) != 0 {
		t.Errorf("the index has %d packets of the tile, err %v", len(held), err)
	}
}

// TestAPLTThatCannotBeReadIsForTheIndexToRefuse breaks a PLT segment. PLT is
// optional (T.800 A.7.3): a decode returns every sample without it, and the
// index, which goes by it, refuses the file.
func TestAPLTThatCannotBeReadIsForTheIndexToRefuse(t *testing.T) {
	o := DefaultOptions()
	o.TilePartsPerResolution, o.WritePacketLengths = true, true
	f := newPsotFile(t, 64, o)
	at := f.at[1] + 12
	if binary.BigEndian.Uint16(f.cs[at:]) != 0xFF58 {
		t.Fatal("no PLT segment after SOT")
	}
	cs := append([]byte{}, f.cs...)
	cs[at+1+int(binary.BigEndian.Uint16(cs[at+2:]))] |= 0x80 // the last length goes on
	img, err := Decode(bytes.NewReader(cs))
	if err != nil || !bytes.Equal(img.(*image.Gray).Pix, f.src.Pix) {
		t.Errorf("Decode: samples are wrong, or %v", err)
	}
	if _, err := BuildPacketIndex(cs); err == nil || !strings.Contains(err.Error(), "PLT") {
		t.Errorf("BuildPacketIndex: %v, want an error that names PLT", err)
	}
}
