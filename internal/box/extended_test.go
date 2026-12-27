package box

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"testing"
)

// The layouts are those of ITU-T T.800 (06/2019) I.4 and I.5.2 and of T.801
// (06/2021) M.6.3 and M.11.1, worked out by hand.

func TestFileTypeListsItsBrandAndItsCompatibilityList(t *testing.T) {
	ftyp := &FileTypeBox{}
	if err := ftyp.Parse([]byte("jpx \x00\x00\x00\x00jpxbjp2 ")); err != nil {
		t.Fatal(err)
	}
	for brand, want := range map[Type]bool{BrandJPX: true, BrandJP2: true, BrandJPH: false, BrandJPM: false} {
		if got := ftyp.Lists(brand); got != want {
			t.Errorf("Lists(%q) = %v, want %v", brand.String(), got, want)
		}
	}
}

func TestSubBoxes(t *testing.T) {
	a, b := &Box{Type: TypeXML, Length: 11, Contents: []byte("abc")}, &Box{Type: TypeOpacity, Length: 8, Contents: []byte{}}
	got, err := SubBoxes(append(a.Bytes(), b.Bytes()...))
	if err != nil {
		t.Fatal(err)
	}
	if want := []*Box{a, b}; !reflect.DeepEqual(got, want) {
		t.Errorf("SubBoxes = %v, want %v", got, want)
	}
	if _, err := SubBoxes(a.Bytes()[:10]); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a box cut short: %v", err)
	}
}

// TestReaderRequirements reads the box of T.801 Table M.9: of five features
// with the masks 1000, 0110, 0100, 0010 and 0001, the first two are supported,
// which covers a Display Contents mask of 1110.
func TestReaderRequirements(t *testing.T) {
	const srgb, single, multiple, compositing, metadata = 100, 101, 102, 103, 104
	table := func(dcm byte) []byte {
		return []byte{1, 0xF0, dcm, 0, 5, 0, srgb, 0x80, 0, single, 0x60, 0, multiple, 0x40, 0, compositing, 0x20, 0, metadata, 0x10, 0, 0}
	}
	supported := func(q Requirement) bool { return q.Feature == srgb || q.Feature == single }
	r, err := ParseReaderRequirements(table(0xE0))
	if err != nil {
		t.Fatal(err)
	}
	if m := r.Missing(supported); m != nil {
		t.Errorf("missing %v, want none", m)
	}
	r, err = ParseReaderRequirements(table(0xF0))
	if err != nil {
		t.Fatal(err)
	}
	if m := r.Missing(supported); len(m) != 1 || m[0].Feature != metadata {
		t.Errorf("missing %v, want feature %d", m, metadata)
	}

	// Masks of two bytes, and a vendor's feature.
	vendor := append([]byte{2, 1, 0, 1, 0, 0, 0, 0, 1}, append(make([]byte, 16), 1, 0)...)
	r, err = ParseReaderRequirements(vendor)
	if err != nil {
		t.Fatal(err)
	}
	if m := r.Missing(supported); len(m) != 1 || !m[0].Vendor {
		t.Errorf("missing %v, want the vendor's feature", m)
	}

	for n := 0; n < len(vendor); n++ {
		if _, err := ParseReaderRequirements(vendor[:n]); err == nil {
			t.Errorf("%d of %d bytes: no error", n, len(vendor))
		}
	}
	if _, err := ParseReaderRequirements([]byte{9}); err == nil {
		t.Error("a mask of nine bytes: no error")
	}
}

func TestReadBoxIf(t *testing.T) {
	wantXML := func(ty Type) bool { return ty == TypeXML }
	xml := (&Box{Type: TypeXML, Length: 11, Contents: []byte("abc")}).Bytes()
	uuid := (&Box{Type: TypeUUID, Length: 12, Contents: []byte("abcd")}).Bytes()
	long := []byte{0, 0, 0, 1, 'u', 'u', 'i', 'd', 0, 0, 0, 0, 0, 0, 0, 18, 1, 2}

	r := NewReader(bytes.NewReader(append(append(append([]byte{}, uuid...), long...), xml...)))
	for _, want := range []struct {
		ty       Type
		contents []byte
	}{{TypeUUID, nil}, {TypeUUID, nil}, {TypeXML, []byte("abc")}} {
		b, err := r.ReadBoxIf(wantXML)
		if err != nil || b.Type != want.ty || !bytes.Equal(b.Contents, want.contents) {
			t.Fatalf("%v, %v; want %q holding %q", b, err, want.ty.String(), want.contents)
		}
	}
	if _, err := r.ReadBoxIf(wantXML); err != io.EOF {
		t.Errorf("at the end: %v, want io.EOF", err)
	}

	for _, c := range []struct {
		name string
		data []byte
		want error // nil for any
	}{
		{"cut in its contents", uuid[:10], io.ErrUnexpectedEOF},
		{"cut in its header", uuid[:5], io.ErrUnexpectedEOF},
		{"cut in its long length", long[:11], io.ErrUnexpectedEOF},
		{"shorter than its header", []byte{0, 0, 0, 7, 'u', 'u', 'i', 'd'}, nil},
		{"longer than an int64", []byte{0, 0, 0, 1, 'u', 'u', 'i', 'd', 255, 255, 255, 255, 255, 255, 255, 255, 1}, io.ErrUnexpectedEOF},
	} {
		_, err := NewReader(bytes.NewReader(c.data)).ReadBoxIf(wantXML)
		if err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// A length of zero runs to the end of the file (I.4).
	b, err := NewReader(bytes.NewReader([]byte{0, 0, 0, 0, 'u', 'u', 'i', 'd', 1, 2, 3})).ReadBoxIf(wantXML)
	if err != nil || b.Type != TypeUUID {
		t.Errorf("a box to the end of the file: %v, %v", b, err)
	}
}
