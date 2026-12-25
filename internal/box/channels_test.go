package box

// The palette, component mapping and channel definition boxes, and the color
// specification rules of the header, held to the byte layouts of ITU-T T.800
// I.5.3.3 to I.5.3.6, written out here rather than built with this package.

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

// TestParsePaletteReadsEachColumnAtItsDepth reads a palette of two entries in
// three columns: 8 bits unsigned (B 0x07), 12 bits signed (0x8B, two bytes),
// and 38 bits unsigned (0x25, five bytes), each entry big-endian in the bytes
// its depth takes (I.5.3.4).
func TestParsePaletteReadsEachColumnAtItsDepth(t *testing.T) {
	data := []byte{
		0x00, 0x02, // NE
		0x03,             // NPC
		0x07, 0x8B, 0x25, // B0, B1, B2
		0xAB, 0x0F, 0xFF, 0x3F, 0xFF, 0xFF, 0xFF, 0xFF, // entry 0
		0x01, 0x00, 0x02, 0x00, 0x00, 0x00, 0x00, 0x03, // entry 1
		0xEE, // after the entries: ignored
	}
	p, err := ParsePalette(data)
	if err != nil {
		t.Fatalf("ParsePalette: %v", err)
	}
	if !reflect.DeepEqual(p.Depth, []int{8, 12, 38}) || !reflect.DeepEqual(p.Signed, []bool{false, true, false}) {
		t.Errorf("depths %v and signs %v, want [8 12 38] and [false true false]", p.Depth, p.Signed)
	}
	want := [][]uint64{{0xAB, 0x01}, {0x0FFF, 0x0002}, {0x3FFFFFFFFF, 0x03}}
	if !reflect.DeepEqual(p.Entries, want) {
		t.Errorf("entries %x, want %x", p.Entries, want)
	}
}

// TestParsePaletteRefusesWhatItCannotHold holds each count of the box to
// I.5.3.4 and to the bytes the box has.
func TestParsePaletteRefusesWhatItCannotHold(t *testing.T) {
	for _, c := range []struct {
		name string
		data []byte
		want string
	}{
		{"no counts", []byte{0, 1}, "its counts alone take 3"},
		{"no entries", []byte{0, 0, 1, 7}, "has 0 entries"},
		{"1025 entries", []byte{4, 1, 1, 7}, "has 1025 entries"},
		{"no columns", []byte{0, 1, 0}, "has no columns"},
		{"no depths", []byte{0, 1, 2, 7}, "too few for the depths of its 2 columns"},
		{"a column of 39 bits", []byte{0, 1, 1, 0x26, 0, 0, 0, 0, 0}, "39 bits deep"},
		{"an entry short", []byte{0, 2, 1, 7, 9}, "need 2"},
		{"1024 entries of 255 columns of 38 bits in 258 bytes", append([]byte{4, 0, 255}, bytes.Repeat([]byte{0x25}, 255)...), "need 1305600"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := ParsePalette(c.data); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %v, want one saying %q", err, c.want)
			}
		})
	}
}

// TestParseComponentMapReadsEachChannel reads two channel records of four
// bytes, CMP (2), MTYP (1) and PCOL (1), I.5.3.5, and refuses a box that is
// not a whole number of them.
func TestParseComponentMapReadsEachChannel(t *testing.T) {
	m, err := ParseComponentMap([]byte{0x01, 0x02, 1, 5, 0x00, 0x00, 0, 0})
	if err != nil {
		t.Fatalf("ParseComponentMap: %v", err)
	}
	want := []ComponentMapping{{Component: 0x0102, Type: 1, Column: 5}, {Component: 0, Type: 0, Column: 0}}
	if !reflect.DeepEqual(m, want) {
		t.Errorf("got %+v, want %+v", m, want)
	}
	for _, n := range []int{0, 5} {
		if _, err := ParseComponentMap(make([]byte, n)); err == nil || !strings.Contains(err.Error(), "holds 4 for each channel") {
			t.Errorf("%d bytes: error %v, want one saying it holds 4 for each channel", n, err)
		}
	}
}

// TestParseChannelDefReadsEachRecord reads N, then Cn, Typ and Asoc for each
// channel, two bytes each (I.5.3.6), ignores bytes after the last record, and
// refuses a count of zero or one the box is too short for. ChannelDefBytes
// writes the same layout: the bytes below are the box OpenJPEG writes for an
// RGB image with straight alpha (testdata/oracle/alpha-straight.jp2).
func TestParseChannelDefReadsEachRecord(t *testing.T) {
	openjpeg := []byte{
		0, 4,
		0, 0, 0, 0, 0, 1,
		0, 1, 0, 0, 0, 2,
		0, 2, 0, 0, 0, 3,
		0, 3, 0, 1, 0, 0,
	}
	want := []ChannelDefinition{
		{0, ChannelColor, 1}, {1, ChannelColor, 2}, {2, ChannelColor, 3}, {3, ChannelOpacity, AssocWholeImage},
	}
	got, err := ParseChannelDef(append(append([]byte(nil), openjpeg...), 0xEE))
	if err != nil {
		t.Fatalf("ParseChannelDef: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if b := ChannelDefBytes(want); !bytes.Equal(b, openjpeg) {
		t.Errorf("ChannelDefBytes wrote % x, OpenJPEG writes % x", b, openjpeg)
	}
	for _, c := range []struct {
		data []byte
		want string
	}{
		{[]byte{0}, "its count alone takes 2"},
		{[]byte{0, 0}, "defines no channels"},
		{openjpeg[:len(openjpeg)-1], "its 4 records need 26"},
		{[]byte{0xFF, 0xFF, 0, 0, 0, 0, 0, 1}, "its 65535 records need"},
	} {
		if _, err := ParseChannelDef(c.data); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("% x: error %v, want one saying %q", c.data, err, c.want)
		}
	}
}

// TestParseJP2HeaderKeepsTheFirstColorSpecification holds the header to
// I.5.3.3, "A conforming JP2 reader shall ignore all Colour Specification
// boxes after the first", and to Table I.9, by which a box whose METH is not
// 1 or 2 is ignored entirely and so is not the first. The palette, component
// mapping and channel definition boxes are kept as they are, every one, in
// order; CreateJP2Header writes extra boxes after the color specification.
func TestParseJP2HeaderKeepsTheFirstColorSpecification(t *testing.T) {
	colr := func(body ...byte) *Box {
		return &Box{Type: TypeColorSpec, Length: uint64(8 + len(body)), Contents: body}
	}
	other := func(typ Type, body ...byte) *Box {
		return &Box{Type: typ, Length: uint64(8 + len(body)), Contents: body}
	}
	h := CreateJP2Header(4, 4, 3, 7, CSSRGB,
		colr(1, 0, 0, 0, 0, 0, 18),     // a second, enumerated: ignored
		colr(1, 0),                     // a malformed third: ignored, not read
		other(TypeChannelDef, 0, 1, 2), // kept as it is
		other(TypePalette, 9),
		other(TypeComponentMap, 8),
		other(TypeChannelDef, 0, 3),
	)
	got, err := ParseJP2Header(h.Contents)
	if err != nil {
		t.Fatalf("ParseJP2Header: %v", err)
	}
	if got.ColorSpec == nil || got.ColorSpec.Method != 1 || got.ColorSpec.EnumeratedColorspace != CSSRGB {
		t.Errorf("color specification %+v, want the first box's, EnumCS 16", got.ColorSpec)
	}
	if !reflect.DeepEqual(got.ChannelDef, [][]byte{{0, 1, 2}, {0, 3}}) ||
		!reflect.DeepEqual(got.Palette, [][]byte{{9}}) || !reflect.DeepEqual(got.ComponentMap, [][]byte{{8}}) {
		t.Errorf("kept cdef %v, pclr %v, cmap %v", got.ChannelDef, got.Palette, got.ComponentMap)
	}

	// METH 3 first: ignored, and the enumerated box after it is the first.
	ihdr := (&ImageHeaderBox{Height: 4, Width: 4, NumComponents: 4, BitsPerComponent: 7, CompressionType: 7}).Bytes()
	body := append((&Box{Type: TypeImageHeader, Length: uint64(8 + len(ihdr)), Contents: ihdr}).Bytes(),
		colr(3, 0, 0, 'p', 'r', 'o', 'f').Bytes()...)
	body = append(body, colr(1, 0, 0, 0, 0, 0, CSCMYK).Bytes()...)
	got, err = ParseJP2Header(body)
	if err != nil {
		t.Fatalf("ParseJP2Header: %v", err)
	}
	if got.ColorSpec == nil || got.ColorSpec.Method != 1 || got.ColorSpec.EnumeratedColorspace != CSCMYK {
		t.Errorf("color specification %+v, want the enumerated box after the METH 3 one, EnumCS 12", got.ColorSpec)
	}

	// A malformed first box is the file's fault.
	if _, err := ParseJP2Header(colr(1, 0).Bytes()); err == nil {
		t.Error("a first color specification of two bytes was not refused")
	}
}
