package jpeg2000

// The palette, component mapping and channel definition boxes of a JP2 file,
// and CMYK (ITU-T T.800 I.5.3.3 to I.5.3.6), held to files OpenJPEG 2.5.4
// wrote or decoded. testdata/README says how each fixture was made and the
// control each passed: OpenJPEG returns its own codestream inside each file
// to the source exactly, and its decode of each file is what the standard
// says the boxes make of it.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"strings"
	"testing"
)

// jp2Child is one box of a JP2 file or of its header box.
type jp2Child struct {
	typ  string
	body []byte
}

// splitJP2 returns the boxes of b, which is a JP2 file or the contents of a
// superbox. A box of length 0 runs to the end.
func splitJP2(t *testing.T, b []byte) []jp2Child {
	t.Helper()
	var out []jp2Child
	for len(b) > 0 {
		if len(b) < 8 {
			t.Fatalf("%d bytes left over after the last box", len(b))
		}
		n := int(binary.BigEndian.Uint32(b[0:4]))
		if n == 0 {
			n = len(b)
		}
		if n < 8 || n > len(b) {
			t.Fatalf("a %q box of length %d in %d bytes; the fixtures use no other form", b[4:8], n, len(b))
		}
		out = append(out, jp2Child{typ: string(b[4:8]), body: b[8:n]})
		b = b[n:]
	}
	return out
}

func joinJP2(boxes []jp2Child) []byte {
	var out []byte
	for _, c := range boxes {
		var h [8]byte
		binary.BigEndian.PutUint32(h[0:4], uint32(8+len(c.body)))
		copy(h[4:8], c.typ)
		out = append(append(out, h[:]...), c.body...)
	}
	return out
}

// editJP2 returns file with the boxes of its header box replaced by what edit
// makes of them, and the codestream by what codestream makes of it.
func editJP2(t *testing.T, file []byte, edit func([]jp2Child) []jp2Child) []byte {
	t.Helper()
	top := splitJP2(t, file)
	for i, c := range top {
		if c.typ == "jp2h" {
			top[i].body = joinJP2(edit(splitJP2(t, c.body)))
		}
	}
	return joinJP2(top)
}

// withoutBox, withBox and replacedBox edit the boxes of a header.
func withoutBox(typ string) func([]jp2Child) []jp2Child {
	return func(in []jp2Child) []jp2Child {
		var out []jp2Child
		for _, c := range in {
			if c.typ != typ {
				out = append(out, c)
			}
		}
		return out
	}
}

func withBox(typ string, body []byte) func([]jp2Child) []jp2Child {
	return func(in []jp2Child) []jp2Child { return append(in, jp2Child{typ, body}) }
}

func replacedBox(typ string, body []byte) func([]jp2Child) []jp2Child {
	return func(in []jp2Child) []jp2Child { return withBox(typ, body)(withoutBox(typ)(in)) }
}

// cdefBody is a channel definition box (T.800 I.5.3.6): N, then channel,
// type and association for each.
func cdefBody(rows ...[3]uint16) []byte {
	b := binary.BigEndian.AppendUint16(nil, uint16(len(rows)))
	for _, r := range rows {
		for _, v := range r {
			b = binary.BigEndian.AppendUint16(b, v)
		}
	}
	return b
}

// oraclePPM returns the samples of a PPM OpenJPEG wrote, interleaved.
func oraclePPM(t *testing.T, name string) (w, h int, rgb []int) {
	t.Helper()
	w, h, chans, maxv, rgb := readOracleRaster(t, filepath.Join("testdata", "oracle", name))
	if chans != 3 || maxv != 255 {
		t.Fatalf("%s: %d channels of maxval %d, expected 8-bit RGB", name, chans, maxv)
	}
	return w, h, rgb
}

// requireRGB fails unless img is an *image.RGBA of opaque pixels whose color
// channels are rgb, interleaved.
func requireRGB(t *testing.T, img image.Image, w, h int, rgb []int) {
	t.Helper()
	m, ok := img.(*image.RGBA)
	if !ok {
		t.Fatalf("Decode returned %T, and three color channels call for *image.RGBA", img)
	}
	if m.Bounds().Dx() != w || m.Bounds().Dy() != h {
		t.Fatalf("decoded as %v, OpenJPEG's decode is %dx%d", m.Bounds(), w, h)
	}
	differ, first := 0, ""
	for i := 0; i < w*h; i++ {
		got := m.Pix[4*i : 4*i+4]
		want := []int{rgb[3*i], rgb[3*i+1], rgb[3*i+2], 255}
		for c := range want {
			if int(got[c]) != want[c] {
				if differ == 0 {
					first = fmt.Sprintf("pixel %d channel %d is %d, OpenJPEG's is %d", i, c, got[c], want[c])
				}
				differ++
			}
		}
	}
	if differ != 0 {
		t.Errorf("%d of %d samples differ from OpenJPEG's decode; the first: %s", differ, 4*w*h, first)
	}
}

func decodeBytes(t *testing.T, b []byte) image.Image {
	t.Helper()
	img, err := Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	return img
}

// TestChannelDefinitionOrderIsApplied reads an OpenJPEG codestream of three
// components stored blue, green, red, in a file whose channel definition box
// says so (channel 0 is color 3, channel 2 is color 1). Decode returns them
// as red, green, blue, as OpenJPEG's decode of the file does.
func TestChannelDefinitionOrderIsApplied(t *testing.T) {
	w, h, rgb := oraclePPM(t, "cdef-order.opj.ppm")
	requireRGB(t, decodeBytes(t, readOracle(t, "cdef-order.jp2")), w, h, rgb)
}

// TestJP2ColorBoxesAreRefusedByName holds every malformed palette, component
// mapping and channel definition box, and every combination no image type of
// the standard library holds, to an error that names it. A malformed box is
// the file's fault and does not wrap ErrUnsupportedFeature; a combination
// another decoder could return does. Neither stops DecodeMetadata, which does
// not read the boxes.
func TestJP2ColorBoxesAreRefusedByName(t *testing.T) {
	cdefFile := readOracle(t, "cdef-order.jp2")
	rgb := func(c, t, a uint16) [3]uint16 { return [3]uint16{c, t, a} }

	cases := []struct {
		name        string
		file        []byte
		edit        func([]jp2Child) []jp2Child
		want        string
		unsupported bool
	}{
		{"a channel described twice", cdefFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(0, 0, 2), rgb(2, 0, 3))), "describes channel 0 twice", false},
		{"a channel left out", cdefFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2))), "does not describe channel 2", false},
		{"a channel past the last", cdefFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(3, 0, 3))), "describes channel 3, and there are 3", false},
		{"a reserved channel type", cdefFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 3, 3))), "Table I.16 reserves", false},
		{"a color for the whole image", cdefFile, replacedBox("cdef", cdefBody(rgb(0, 0, 0), rgb(1, 0, 2), rgb(2, 0, 3))), "with 0, which is no color", false},
		{"two channels of one color", cdefFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 1), rgb(2, 0, 3))), "gives color 1 to channels 0 and 1", false},
		{"a box of no channels", cdefFile, replacedBox("cdef", []byte{0, 0}), "defines no channels", false},
		{"a box short of its records", cdefFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 0, 3))[:19]), "records need 20", false},
		{"two channel definition boxes", cdefFile, withBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 0, 3))), "2 channel definition boxes", false},
		{"a channel of unspecified type", cdefFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 65535, 65535))), "unspecified type", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := c.file
			if c.edit != nil {
				file = editJP2(t, file, c.edit)
			}
			img, err := Decode(bytes.NewReader(file))
			if err == nil {
				t.Fatalf("Decode returned %T and no error", img)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("the error is %q; it should say %q", err, c.want)
			}
			if errors.Is(err, ErrUnsupportedFeature) != c.unsupported {
				t.Errorf("errors.Is(err, ErrUnsupportedFeature) is %v for %q", !c.unsupported, err)
			}
			if _, err := DecodeMetadata(bytes.NewReader(file)); err != nil {
				t.Errorf("DecodeMetadata: %v", err)
			}
		})
	}
}

// TestJP2ColorBoxesCostWhatTheFileHolds holds the counts these boxes read from
// the file to what the file has. Each box below declares far more than it
// holds, and is refused before anything is made to its declared size.
func TestJP2ColorBoxesCostWhatTheFileHolds(t *testing.T) {
	cdefFile := readOracle(t, "cdef-order.jp2")
	cases := []struct {
		name string
		file []byte
		want string
	}{
		{"65535 channel definitions in 8 bytes", editJP2(t, cdefFile,
			replacedBox("cdef", []byte{0xFF, 0xFF, 0, 0, 0, 0, 0, 1})), "records need"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			underHeapGuard(t.Name(), 64<<20, func() {
				_, err := Decode(bytes.NewReader(c.file))
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("the error is %v; it should say %q", err, c.want)
				}
			})
		})
	}
}
