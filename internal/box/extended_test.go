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

// TestColorMethodsFollowTheFormat holds which rules a file type box puts the
// color specification boxes under, and what each reads: a JP2 file's box of
// method 3 or 5 is ignored (ISO/IEC 15444-1 Table I.9), and a JPH or JPX
// file's is read (ISO/IEC 15444-15 Table D.1, ISO/IEC 15444-2 Table M.22).
func TestColorMethodsFollowTheFormat(t *testing.T) {
	const other Type = 0x61626364
	for _, c := range []struct {
		name string
		ftyp *FileTypeBox
		want Type
	}{
		{"no file type box", nil, BrandJP2},
		{"jp2", &FileTypeBox{Brand: BrandJP2, Compatibility: []Type{BrandJP2}}, BrandJP2},
		{"jp2 that lists jph", &FileTypeBox{Brand: BrandJP2, Compatibility: []Type{BrandJPH, BrandJP2}}, BrandJP2},
		{"jph", &FileTypeBox{Brand: BrandJPH, Compatibility: []Type{BrandJPH}}, BrandJPH},
		{"jph that lists jp2", &FileTypeBox{Brand: BrandJPH, Compatibility: []Type{BrandJP2, BrandJPH}}, BrandJPH},
		{"jpx that lists jp2", &FileTypeBox{Brand: BrandJPX, Compatibility: []Type{BrandJPX, BrandJP2}}, BrandJPX},
		{"another that lists jph and jp2", &FileTypeBox{Brand: other, Compatibility: []Type{BrandJPH, BrandJP2}}, BrandJP2},
		{"another that lists jpx and jph", &FileTypeBox{Brand: other, Compatibility: []Type{BrandJPX, BrandJPH}}, BrandJPH},
		{"another that lists jpx", &FileTypeBox{Brand: other, Compatibility: []Type{BrandJPX}}, BrandJPX},
		{"another", &FileTypeBox{Brand: other}, BrandJP2},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.ftyp.Format(); got != c.want {
				t.Errorf("Format is %q, want %q", got, c.want)
			}
			reads := c.want != BrandJP2
			colr := func(body ...byte) []byte {
				b := &Box{Type: TypeColorSpec, Length: uint64(8 + len(body)), Contents: body}
				return b.Bytes()
			}
			h, err := ParseJP2Header(colr(5, 0, 1, 0, 9, 1, 2, 0, 10, 0x80), c.ftyp.ColorMethods()...)
			if err != nil {
				t.Fatal(err)
			}
			if (h.ColorSpec != nil) != reads {
				t.Fatalf("a box of method 5 is read: %v, want %v", h.ColorSpec != nil, reads)
			}
			if reads && *h.ColorSpec.CodePoints != (CodePoints{Primaries: 9, Transfer: 258, Matrix: 10, FullRange: true}) {
				t.Errorf("the code points are %+v", *h.ColorSpec.CodePoints)
			}
			h, err = ParseJP2Header(colr(3, 0, 1, 'i', 'c', 'c'), c.ftyp.ColorMethods()...)
			if err != nil {
				t.Fatal(err)
			}
			if (h.ColorSpec != nil) != reads || reads && string(h.ColorSpec.ICCProfile) != "icc" {
				t.Errorf("a box of method 3 gives %+v, read: want %v", h.ColorSpec, reads)
			}
			if _, err := ParseJP2Header(colr(5, 0, 1, 0, 9, 1, 2, 0, 10), c.ftyp.ColorMethods()...); (err != nil) != reads {
				t.Errorf("a box of method 5 without its last byte: %v", err)
			}
		})
	}
}

// TestABoxOfLength0InASuperBoxIsNamed: the boxes come with the error, since only
// the reader of the super-box knows whether it runs to the end of the file too
// (T.800 I.4).
func TestABoxOfLength0InASuperBoxIsNamed(t *testing.T) {
	contents := []byte("\x00\x00\x00\x08free\x00\x00\x00\x00colr\x01\x00\x00\x00\x00\x00\x10")
	got, err := SubBoxes(contents)
	if !errors.Is(err, ErrToEnd) || len(got) != 2 || got[0].ToEnd || !got[1].ToEnd || len(got[1].Contents) != 7 {
		t.Errorf("SubBoxes = %v, %v", got, err)
	}
	h, err := ParseJP2Header(contents)
	if !errors.Is(err, ErrToEnd) || h == nil || h.ColorSpec == nil || h.ColorSpec.EnumeratedColorspace != CSSRGB {
		t.Errorf("ParseJP2Header = %+v, %v", h, err)
	}
}
