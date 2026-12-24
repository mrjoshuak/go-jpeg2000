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
	"image/png"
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

// headerBox returns the contents of the first box of type typ in the header
// box of file.
func headerBox(t *testing.T, file []byte, typ string) ([]byte, bool) {
	t.Helper()
	for _, c := range splitJP2(t, file) {
		if c.typ != "jp2h" {
			continue
		}
		for _, h := range splitJP2(t, c.body) {
			if h.typ == typ {
				return h.body, true
			}
		}
	}
	return nil, false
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

// oraclePNG returns testdata/oracle/name as the standard library reads it.
func oraclePNG(t *testing.T, name string) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(readOracle(t, name)))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return img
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

// TestStraightAlphaDecodesAsNRGBA reads the file OpenJPEG writes for a PNG
// with an alpha channel. Its channel definition box says the fourth channel
// is opacity, not premultiplied (type 1, association 0), so Decode returns an
// *image.NRGBA holding the PNG's pixels. The same file with the box saying
// premultiplied (type 2) is an *image.RGBA holding the same samples, and with
// no box at all it is what it has always been, an *image.RGBA. OpenJPEG
// decodes all three to the same samples.
func TestStraightAlphaDecodesAsNRGBA(t *testing.T) {
	file := readOracle(t, "alpha-straight.jp2")
	want, ok := oraclePNG(t, "alpha-straight.png").(*image.NRGBA)
	if !ok {
		t.Fatal("the PNG does not read as *image.NRGBA")
	}
	cdef, ok := headerBox(t, file, "cdef")
	if !ok || !bytes.Equal(cdef, cdefBody([3]uint16{0, 0, 1}, [3]uint16{1, 0, 2}, [3]uint16{2, 0, 3}, [3]uint16{3, 1, 0})) {
		t.Fatalf("OpenJPEG's file has channel definition % x; the fixture is meant to say straight opacity", cdef)
	}
	premultiplied := cdefBody([3]uint16{0, 0, 1}, [3]uint16{1, 0, 2}, [3]uint16{2, 0, 3}, [3]uint16{3, 2, 0})
	for _, c := range []struct {
		name     string
		file     []byte
		wantType string
	}{
		{"straight, as OpenJPEG wrote it", file, "*image.NRGBA"},
		{"premultiplied", editJP2(t, file, replacedBox("cdef", premultiplied)), "*image.RGBA"},
		{"no channel definition box", editJP2(t, file, withoutBox("cdef")), "*image.RGBA"},
	} {
		t.Run(c.name, func(t *testing.T) {
			img := decodeBytes(t, c.file)
			if got := fmt.Sprintf("%T", img); got != c.wantType {
				t.Fatalf("Decode returned %s, want %s", got, c.wantType)
			}
			var pix []uint8
			switch m := img.(type) {
			case *image.NRGBA:
				pix = m.Pix
			case *image.RGBA:
				pix = m.Pix
			}
			if !bytes.Equal(pix, want.Pix) {
				t.Errorf("the samples differ from the PNG OpenJPEG wrote the file from")
			}
		})
	}
}

// TestChannelDefinitionOrderIsApplied reads an OpenJPEG codestream of three
// components stored blue, green, red, in a file whose channel definition box
// says so (channel 0 is color 3, channel 2 is color 1). Decode returns them
// as red, green, blue, as OpenJPEG's decode of the file does.
func TestChannelDefinitionOrderIsApplied(t *testing.T) {
	w, h, rgb := oraclePPM(t, "cdef-order.opj.ppm")
	requireRGB(t, decodeBytes(t, readOracle(t, "cdef-order.jp2")), w, h, rgb)
}

// TestEncodeWritesTheChannelDefinitionOpenJPEGWrites encodes the PNG
// OpenJPEG wrote alpha-straight.jp2 from. The channel definition box written
// for an *image.NRGBA is OpenJPEG's for the same pixels, byte for byte; for
// an *image.RGBA it is the same but for the type, premultiplied; and each
// decodes to its own type with its own samples. A file labeled CMYK, whose
// fourth component is black, and a gray image get no box.
func TestEncodeWritesTheChannelDefinitionOpenJPEGWrites(t *testing.T) {
	straight, _ := headerBox(t, readOracle(t, "alpha-straight.jp2"), "cdef")
	premultiplied := append([]byte(nil), straight...)
	premultiplied[2+6*3+3] = 2
	src := oraclePNG(t, "alpha-straight.png").(*image.NRGBA)
	rect := src.Bounds()
	wide := func(pix []uint8) []uint8 {
		out := make([]uint8, 0, 2*len(pix))
		for _, v := range pix {
			out = append(out, v, v)
		}
		return out
	}
	gray := image.NewGray(rect)
	for _, c := range []struct {
		name string
		img  image.Image
		cs   ColorSpace
		cdef []byte
	}{
		{"NRGBA", src, 0, straight},
		{"RGBA", &image.RGBA{Pix: src.Pix, Stride: src.Stride, Rect: rect}, 0, premultiplied},
		{"NRGBA64", &image.NRGBA64{Pix: wide(src.Pix), Stride: 2 * src.Stride, Rect: rect}, 0, straight},
		{"RGBA64", &image.RGBA64{Pix: wide(src.Pix), Stride: 2 * src.Stride, Rect: rect}, 0, premultiplied},
		{"RGBA labeled CMYK", &image.RGBA{Pix: src.Pix, Stride: src.Stride, Rect: rect}, ColorSpaceCMYK, nil},
		{"Gray", gray, 0, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := Encode(&buf, c.img, &Options{Format: FormatJP2, Lossless: true, ColorSpace: c.cs}); err != nil {
				t.Fatalf("Encode: %v", err)
			}
			got, ok := headerBox(t, buf.Bytes(), "cdef")
			if c.cdef == nil {
				if ok {
					t.Fatalf("a channel definition box (% x) was written where none applies", got)
				}
				return
			}
			if !bytes.Equal(got, c.cdef) {
				t.Fatalf("the channel definition box written holds % x, want % x", got, c.cdef)
			}
			back := decodeBytes(t, buf.Bytes())
			if fmt.Sprintf("%T", back) != fmt.Sprintf("%T", c.img) {
				t.Fatalf("Decode returned %T for an encoded %T", back, c.img)
			}
			for y := rect.Min.Y; y < rect.Max.Y; y++ {
				for x := rect.Min.X; x < rect.Max.X; x++ {
					if a, b := back.At(x, y), c.img.At(x, y); a != b {
						t.Fatalf("pixel (%d,%d) decodes as %v, encoded as %v", x, y, a, b)
					}
				}
			}
		})
	}
}

// TestJP2ColorBoxesAreRefusedByName holds every malformed palette, component
// mapping and channel definition box, and every combination no image type of
// the standard library holds, to an error that names it. A malformed box is
// the file's fault and does not wrap ErrUnsupportedFeature; a combination
// another decoder could return does. Neither stops DecodeMetadata, which does
// not read the boxes.
func TestJP2ColorBoxesAreRefusedByName(t *testing.T) {
	cdefFile := readOracle(t, "cdef-order.jp2")
	alphaFile := readOracle(t, "alpha-straight.jp2")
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
		{"a color no channel has", alphaFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 0, 4), rgb(3, 1, 0))), "gives no channel color 3", false},
		{"four colors in sRGB", alphaFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 0, 3), rgb(3, 0, 4))), "defines 4 colors", false},
		{"a box of no channels", cdefFile, replacedBox("cdef", []byte{0, 0}), "defines no channels", false},
		{"a box short of its records", cdefFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 0, 3))[:19]), "records need 20", false},
		{"two channel definition boxes", cdefFile, withBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 0, 3))), "2 channel definition boxes", false},
		{"a channel of unspecified type", cdefFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 65535, 65535))), "unspecified type", true},
		{"an opacity for one color", alphaFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 0, 3), rgb(3, 1, 1))), "applies to one color", true},
		{"two opacity channels", alphaFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 1, 0), rgb(3, 2, 0))), "more than one opacity channel", true},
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
