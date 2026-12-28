package jpeg2000

// The palette, component mapping and channel definition boxes of a JP2 file,
// and CMYK (ITU-T T.800 I.5.3.3 to I.5.3.6), held to files OpenJPEG 2.5.4
// wrote or decoded. testdata/README says how each fixture was made and the
// control each passed: OpenJPEG returns its own codestream inside each file
// to the source exactly, and its decode of each file is what the standard
// says the boxes make of it.

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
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

func edits(fs ...func([]jp2Child) []jp2Child) func([]jp2Child) []jp2Child {
	return func(in []jp2Child) []jp2Child {
		for _, f := range fs {
			in = f(in)
		}
		return in
	}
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

// cmapBody is a component mapping box (I.5.3.5): component, mapping type and
// palette column for each channel.
func cmapBody(rows ...[3]int) []byte {
	var b []byte
	for _, r := range rows {
		b = binary.BigEndian.AppendUint16(b, uint16(r[0]))
		b = append(b, byte(r[1]), byte(r[2]))
	}
	return b
}

// pclrBody is a palette box (I.5.3.4) of entries rows whose columns have the
// given Bi bytes, each value v(e, c) stored in the bytes its depth takes.
func pclrBody(entries int, bi []byte, v func(e, c int) uint64) []byte {
	b := binary.BigEndian.AppendUint16(nil, uint16(entries))
	b = append(append(b, byte(len(bi))), bi...)
	for e := 0; e < entries; e++ {
		for c, x := range bi {
			n := (int(x&0x7F) + 8) / 8
			for k := n - 1; k >= 0; k-- {
				b = append(b, byte(v(e, c)>>(8*k)))
			}
		}
	}
	return b
}

// enumColr is an enumerated color specification (I.5.3.3).
func enumColr(enumCS uint32) []byte {
	return binary.BigEndian.AppendUint32([]byte{1, 0, 0}, enumCS)
}

// fixturePlane is plane c of the raw source the derived fixtures were coded
// from (testdata/README), 24x16.
func fixturePlane(c int) []uint8 {
	p := make([]uint8, 0, 24*16)
	for y := 0; y < 16; y++ {
		for x := 0; x < 24; x++ {
			p = append(p, uint8((x*(7+2*c)+y*(13-3*c)+(x*y)%(11+c)*17)%256))
		}
	}
	return p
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

// TestPaletteIsApplied reads an OpenJPEG codestream of one component of
// indices, in a file whose palette box has 256 entries of three columns and
// whose component mapping box takes each column through it. Decode returns the
// three colors, as OpenJPEG's decode does, where it used to return the
// indices as gray.
func TestPaletteIsApplied(t *testing.T) {
	w, h, rgb := oraclePPM(t, "pclr.opj.ppm")
	requireRGB(t, decodeBytes(t, readOracle(t, "pclr.jp2")), w, h, rgb)
}

// TestPaletteConformanceFile reads file9.jp2 of ISO/IEC 15444-4, the
// standard's own palette file: 768x512, one component of indices, 256 entries
// of three 8-bit columns. The expected digest is of the RGB samples of
// opj_decompress 2.5.4's decode of it (opj_decompress -i file9.jp2 -o
// file9.ppm), which equal every sample of the standard's reference image
// jp2_9.tif. Skipped where the conformance data is not fetched.
func TestPaletteConformanceFile(t *testing.T) {
	root, err := isoConformanceRoot()
	if err != nil {
		t.Skip(err)
	}
	file, err := os.ReadFile(filepath.Join(root, "input", "conformance", "file9.jp2"))
	if err != nil {
		t.Fatal(err)
	}
	m, ok := decodeBytes(t, file).(*image.RGBA)
	if !ok || m.Bounds() != image.Rect(0, 0, 768, 512) {
		t.Fatalf("Decode returned %T, want a 768x512 *image.RGBA", m)
	}
	rgb := make([]byte, 0, 768*512*3)
	for i := 0; i < len(m.Pix); i += 4 {
		rgb = append(rgb, m.Pix[i:i+3]...)
	}
	sum := sha256.Sum256(rgb)
	if got := hex.EncodeToString(sum[:]); got != "c189c30a239bc892b01981825c8d9e0568eede7ab26e128e46315acabc1bf1e0" {
		t.Errorf("the RGB samples hash to %s, not to those of OpenJPEG's decode and the reference image", got)
	}
}

// TestCMYKDecodesAsImageCMYK reads an OpenJPEG codestream of four 8-bit
// components in a file whose color specification is CMYK (EnumCS 12). Decode
// returns an *image.CMYK holding the four samples as they are stored, which is
// what opj_decompress writes to a TIFF from the same file. The samples mean
// what image.CMYK's do, 0 for no ink: OpenJPEG's color_cmyk_to_rgb inverts
// each before multiplying, and the RGB image.CMYK's color model gives is
// within one count of OpenJPEG's RGB decode of the file in every sample,
// which is its truncation in float against the standard library's
// arithmetic in integers.
func TestCMYKDecodesAsImageCMYK(t *testing.T) {
	m, ok := decodeBytes(t, readOracle(t, "cmyk.jp2")).(*image.CMYK)
	if !ok {
		t.Fatalf("Decode returned %T, want *image.CMYK", m)
	}
	planes := [4][]uint8{fixturePlane(0), fixturePlane(1), fixturePlane(2), fixturePlane(3)}
	for i := 0; i < 24*16; i++ {
		for c := 0; c < 4; c++ {
			if got, want := m.Pix[4*i+c], planes[c][i]; got != want {
				t.Fatalf("pixel %d channel %d is %d, and the file stores %d", i, c, got, want)
			}
		}
	}
	w, h, rgb := oraclePPM(t, "cmyk.opj.ppm")
	if m.Bounds() != image.Rect(0, 0, w, h) {
		t.Fatalf("decoded as %v, OpenJPEG's decode is %dx%d", m.Bounds(), w, h)
	}
	differ, peak := 0, 0
	for i := 0; i < w*h; i++ {
		r, g, b, _ := m.At(i%w, i/w).RGBA()
		for c, v := range []uint32{r >> 8, g >> 8, b >> 8} {
			d := int(v) - rgb[3*i+c]
			if d < 0 {
				d = -d
			}
			if d != 0 {
				differ++
			}
			if d > peak {
				peak = d
			}
		}
	}
	if peak > 1 {
		t.Errorf("%d of %d RGB samples differ from OpenJPEG's, the largest by %d", differ, 3*w*h, peak)
	}
}

// opjCMYK is one sample of OpenJPEG 2.5.4's color_cmyk_to_rgb (color.c) for an
// ink and a black of 8 bits. The function works each of red, green and blue
// from its own ink and the black alone, in single precision, and truncates.
func opjCMYK(ink, black uint8) int {
	scale := float32(1) / float32(255)
	i := float32(1) - float32(float32(ink)*scale)
	k := float32(1) - float32(float32(black)*scale)
	return int(float32(float32(255*i) * k))
}

// TestCMYKColorsAreWithinOneOfOpenJPEGs holds the color of every pair of an
// ink and a black, which is all a red, a green or a blue depends on, to one
// count of what opj_decompress makes of it. cmyk-pairs.jp2 holds each of the
// 65,536 pairs three times: at column x and row y its black is y and its inks
// are x, 255 - x and x XOR 0x55, each a rearrangement of a row. opjCMYK, which
// says what OpenJPEG makes of a pair, is held to opj_decompress's own picture
// of the file in every sample, so the bound is over OpenJPEG's output and not
// over a reading of its source. That picture is one build's; the subtest holds
// the bound over the build that is installed.
func TestCMYKColorsAreWithinOneOfOpenJPEGs(t *testing.T) {
	const file, picture = "cmyk-pairs.jp2", "cmyk-pairs.opj.png"
	inks := func(x int) [3]uint8 { return [3]uint8{uint8(x), uint8(255 - x), uint8(x ^ 0x55)} }
	rgbAt := func(img image.Image, x, y int) [3]int {
		r, g, b, _ := img.At(x, y).RGBA()
		return [3]int{int(r >> 8), int(g >> 8), int(b >> 8)}
	}
	m, ok := decodeBytes(t, readOracle(t, file)).(*image.CMYK)
	if !ok || m.Bounds() != image.Rect(0, 0, 256, 256) {
		t.Fatalf("Decode returned %T, want a 256x256 *image.CMYK", m)
	}
	theirs := oraclePNG(t, picture)
	if theirs.Bounds() != m.Bounds() {
		t.Fatalf("OpenJPEG's picture is %v, want %v", theirs.Bounds(), m.Bounds())
	}
	var seen [3][256][256]bool
	differ, worst := 0, 0
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			px, ink := m.CMYKAt(x, y), inks(x)
			if px.C != ink[0] || px.M != ink[1] || px.Y != ink[2] || int(px.K) != y {
				t.Fatalf("pixel (%d,%d) is %v, want the inks %v and the black %d", x, y, px, ink, y)
			}
			ours, openjpeg := rgbAt(m, x, y), rgbAt(theirs, x, y)
			for c := range ours {
				seen[c][ink[c]][y] = true
				if want := opjCMYK(ink[c], px.K); openjpeg[c] != want {
					t.Fatalf("control: channel %d of ink %d and black %d is %d in OpenJPEG's picture, and its arithmetic replayed gives %d",
						c, ink[c], px.K, openjpeg[c], want)
				}
				d := ours[c] - openjpeg[c]
				if d < 0 {
					d = -d
				}
				if d > 0 {
					differ++
				}
				if d > worst {
					worst = d
				}
			}
		}
	}
	for c := range seen {
		for ink := range seen[c] {
			for black := range seen[c][ink] {
				if !seen[c][ink][black] {
					t.Fatalf("control: channel %d never has ink %d with black %d", c, ink, black)
				}
			}
		}
	}
	t.Logf("%d of %d samples differ from OpenJPEG's, the largest by %d", differ, 3*256*256, worst)
	if worst > 1 {
		t.Errorf("a color is %d counts from OpenJPEG's, want 1 at most", worst)
	}

	// The picture kept is a clang build's, and opjCMYK replays that build's
	// arithmetic. Another build of opj_decompress rounds some pairs the other
	// way: OpenJPEG's build files compile it with -ffast-math where the
	// compiler is GCC and the build a release, and CI's, on Linux, writes a
	// blue of 170 for a yellow of 84 with no black, where the picture has 171.
	// So the opj_decompress here is held to one count of the picture kept, and
	// this decoder to one count of the opj_decompress here.
	t.Run("opj_decompress", func(t *testing.T) {
		w, h, rgb := opjPicture(t, openJPEG(t), readOracle(t, file))
		if w != 256 || h != 256 {
			t.Fatalf("opj_decompress wrote %dx%d", w, h)
		}
		differ, fromKept, fromOurs := 0, 0, 0
		for i, v := range rgb {
			x, y, c := i/3%256, i/3/256, i%3
			kept, ours := rgbAt(theirs, x, y)[c], rgbAt(m, x, y)[c]
			if v != kept {
				differ++
			}
			fromKept = max(fromKept, v-kept, kept-v)
			fromOurs = max(fromOurs, v-ours, ours-v)
		}
		t.Logf("%d of %d samples from the opj_decompress here are not the picture's, the largest by %d", differ, len(rgb), fromKept)
		if fromKept > 1 {
			t.Errorf("the opj_decompress here is %d counts from the picture kept, want 1 at most", fromKept)
		}
		if fromOurs > 1 {
			t.Errorf("a color is %d counts from the opj_decompress here, want 1 at most", fromOurs)
		}
	})
}

// TestEncodeWritesTheChannelDefinitionOpenJPEGWrites encodes the PNG
// OpenJPEG wrote alpha-straight.jp2 from. The channel definition box written
// for an *image.NRGBA is OpenJPEG's for the same pixels, byte for byte; for
// an *image.RGBA it is the same but for the type, premultiplied; and each
// decodes to its own type with its own samples. An *image.CMYK, whose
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
		{"CMYK", &image.CMYK{Pix: src.Pix, Stride: src.Stride, Rect: rect}, ColorSpaceCMYK, nil},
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
// mapping and channel definition box, every combination no image type of the
// standard library holds, and YCCK in every shape, to an error that names it. A malformed box is
// the file's fault and does not wrap ErrUnsupportedFeature; a combination
// another decoder could return does. Neither stops DecodeMetadata, which does
// not read the boxes.
func TestJP2ColorBoxesAreRefusedByName(t *testing.T) {
	pclrFile := readOracle(t, "pclr.jp2")
	cdefFile := readOracle(t, "cdef-order.jp2")
	alphaFile := readOracle(t, "alpha-straight.jp2")
	cmykFile := readOracle(t, "cmyk.jp2")
	pal, _ := headerBox(t, pclrFile, "pclr")
	cmap3 := cmapBody([3]int{0, 1, 0}, [3]int{0, 1, 1}, [3]int{0, 1, 2})
	setPal := func(f func(b []byte) []byte) []byte { return f(append([]byte(nil), pal...)) }
	rgb := func(c, t, a uint16) [3]uint16 { return [3]uint16{c, t, a} }

	// Encode does not label 16 bits CMYK, nor anything YCCK, so the label is put on afterward.
	var deep bytes.Buffer
	if err := Encode(&deep, image.NewRGBA64(image.Rect(0, 0, 8, 8)), &Options{Format: FormatJP2, Lossless: true}); err != nil {
		t.Fatal(err)
	}
	cmyk16 := editJP2(t, deep.Bytes(), edits(withoutBox("cdef"), replacedBox("colr", enumColr(12))))
	ycck16 := editJP2(t, deep.Bytes(), edits(withoutBox("cdef"), replacedBox("colr", enumColr(13))))
	signedIndex := append([]byte(nil), pclrFile...)
	if at := bytes.Index(signedIndex, []byte{0xFF, 0x51}); at < 0 {
		t.Fatal("no SIZ in the palette fixture")
	} else {
		signedIndex[at+40] = 0x87 // Ssiz of component 0: signed, 8 bits (A.5.1)
	}

	cases := []struct {
		name        string
		file        []byte
		edit        func([]jp2Child) []jp2Child
		want        string
		unsupported bool
	}{
		{"a palette box with no component mapping box", pclrFile, withoutBox("cmap"), "no component mapping box", false},
		{"a component mapping box with no palette box", pclrFile, withoutBox("pclr"), "and no palette box", false},
		{"two palette boxes", pclrFile, withBox("pclr", pal), "2 palette boxes", false},
		{"a palette of no entries", pclrFile, replacedBox("pclr", setPal(func(b []byte) []byte { b[0], b[1] = 0, 0; return b })), "has 0 entries", false},
		{"a palette of 1025 entries", pclrFile, replacedBox("pclr", setPal(func(b []byte) []byte { b[0], b[1] = 4, 1; return b })), "has 1025 entries", false},
		{"a palette of no columns", pclrFile, replacedBox("pclr", setPal(func(b []byte) []byte { b[2] = 0; return b })), "has no columns", false},
		{"a palette column 39 bits deep", pclrFile, replacedBox("pclr", setPal(func(b []byte) []byte { b[3] = 38; return b })), "39 bits deep", false},
		{"a palette box short of its entries", pclrFile, replacedBox("pclr", pal[:len(pal)-1]), "bytes of entries", false},
		{"a palette box of two bytes", pclrFile, replacedBox("pclr", pal[:2]), "its counts alone take 3", false},
		{"an index past the palette", pclrFile, replacedBox("pclr", pclrBody(16, []byte{7, 7, 7}, func(e, c int) uint64 { return uint64(e) })), "holds the palette index", false},
		{"a component mapping box of 13 bytes", pclrFile, replacedBox("cmap", append(cmap3, 0)), "is 13 bytes", false},
		{"a channel from a component the codestream lacks", pclrFile, replacedBox("cmap", cmapBody([3]int{1, 1, 0}, [3]int{0, 1, 1}, [3]int{0, 1, 2})), "comes from component 1", false},
		{"a mapping of type 2", pclrFile, replacedBox("cmap", cmapBody([3]int{0, 2, 0}, [3]int{0, 1, 1}, [3]int{0, 1, 2})), "mapping type 2", false},
		{"a palette column past the palette's", pclrFile, replacedBox("cmap", cmapBody([3]int{0, 1, 3}, [3]int{0, 1, 1}, [3]int{0, 1, 2})), "palette column 3", false},
		{"a direct channel with a palette column", pclrFile, replacedBox("cmap", cmapBody([3]int{0, 0, 1}, [3]int{0, 1, 1}, [3]int{0, 1, 2})), "mapping type 0 and palette column 1", false},
		{"a palette column of signed values", pclrFile, replacedBox("pclr", setPal(func(b []byte) []byte { b[3] = 0x87; return b })), "signed values", true},
		{"palette columns of different depths", pclrFile, replacedBox("pclr", pclrBody(256, []byte{7, 7, 15}, func(e, c int) uint64 { return uint64(e) })), "different precisions", true},
		{"a palette column of 32 bits", pclrFile, replacedBox("pclr", pclrBody(256, []byte{31, 31, 31}, func(e, c int) uint64 { return uint64(e) })), "of 32 bits", true},
		{"a palette indexed by signed samples", signedIndex, nil, "returning signed samples as an image.Image", true},

		{"a channel described twice in the place of another", cdefFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(0, 0, 2), rgb(2, 0, 3))), "does not describe channel 1", false},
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
		{"a channel of unspecified type", alphaFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 0, 3), rgb(3, 65535, 65535))), "unspecified type", true},
		{"an opacity for one color", alphaFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 0, 3), rgb(3, 1, 1))), "applies to one color", true},
		{"two opacity channels and no blue", alphaFile, replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 1, 0), rgb(3, 2, 0))), "defines 2 colors", false},
		{"gray with an opacity", pclrFile, edits(
			replacedBox("cmap", cmapBody([3]int{0, 1, 0}, [3]int{0, 1, 1})),
			replacedBox("colr", enumColr(17)),
			withBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 1, 0)))), "gray image with an opacity", true},

		{"CMYK of three channels", cdefFile, edits(withoutBox("cdef"), replacedBox("colr", enumColr(12))), "(EnumCS 12) has 4", false},
		{"CMYK with a fifth channel", pclrFile, edits(
			replacedBox("cmap", cmapBody([3]int{0, 1, 0}, [3]int{0, 1, 1}, [3]int{0, 1, 2}, [3]int{0, 1, 0}, [3]int{0, 1, 1})),
			replacedBox("colr", enumColr(12))), "CMYK with 5 channels", true},
		{"CMYK of 16 bits", cmyk16, nil, "CMYK of 16 bits", true},
		{"CMYK with an opacity", cmykFile, withBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 0, 3), rgb(3, 1, 0))), "defines 3 colors", false},

		{"YCCK of four channels", cmykFile, replacedBox("colr", enumColr(13)), "YCCK (EnumCS 13)", true},
		{"YCCK of three channels", cdefFile, edits(withoutBox("cdef"), replacedBox("colr", enumColr(13))), "YCCK (EnumCS 13)", true},
		{"YCCK with a channel definition box", cmykFile, edits(replacedBox("colr", enumColr(13)),
			withBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 0, 2), rgb(2, 0, 3), rgb(3, 0, 4)))), "YCCK (EnumCS 13)", true},
		{"YCCK through a palette", pclrFile, edits(
			replacedBox("cmap", cmapBody([3]int{0, 1, 0}, [3]int{0, 1, 1}, [3]int{0, 1, 2}, [3]int{0, 1, 0})),
			replacedBox("colr", enumColr(13))), "YCCK (EnumCS 13)", true},
		{"YCCK of 16 bits", ycck16, nil, "YCCK (EnumCS 13)", true},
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
// holds, and is refused before anything is made to its declared size. A
// palette that would turn a component that only just fits the sample budget
// into three channels is refused before the component is decoded: the
// codestream's SIZ says 16384x16384, and the file is 1.5 KB.
func TestJP2ColorBoxesCostWhatTheFileHolds(t *testing.T) {
	pclrFile := readOracle(t, "pclr.jp2")
	cdefFile := readOracle(t, "cdef-order.jp2")
	big := append([]byte(nil), pclrFile...)
	at := bytes.Index(big, []byte{0xFF, 0x51})
	if at < 0 {
		t.Fatal("no SIZ in the palette fixture")
	}
	for _, off := range []int{6, 10, 22, 26} { // Xsiz, Ysiz, XTsiz, YTsiz (A.5.1)
		binary.BigEndian.PutUint32(big[at+off:], 16384)
	}
	cases := []struct {
		name string
		file []byte
		want string
	}{
		{"a palette of 1024 entries of 255 columns of 38 bits, in 258 bytes", editJP2(t, pclrFile,
			replacedBox("pclr", append([]byte{4, 0, 255}, bytes.Repeat([]byte{37}, 255)...))), "bytes of entries"},
		{"65535 channel definitions in 8 bytes", editJP2(t, cdefFile,
			replacedBox("cdef", []byte{0xFF, 0xFF, 0, 0, 0, 0, 0, 1})), "records need"},
		{"three palette channels of a component the size of the budget", big, "palette channels"},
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

// TestESYCCIsConvertedInTheChannelDefinitionsOrder reads esycc-cdef.jp2,
// OpenJPEG's e-sYCC file with a channel definition box that says its
// components are stored Cr, Cb, Y (testdata/README). The colorspace is
// converted on the channels in the order the box gives. Decode converts them
// as PIMA 7667 Annex B defines (convertEYCCToRGB of the planes in that
// order), and with Config.MatchOpenJPEG as opj_decompress 2.5.4 does, which
// applies the box (opj_jp2_apply_cdef) and then its own conversion: its
// decode, esycc-cdef.ppm, with no sample differing, which is not esycc.ppm.
func TestESYCCIsConvertedInTheChannelDefinitionsOrder(t *testing.T) {
	data := readOracle(t, "esycc-cdef.jp2")
	w, h, opj := oraclePPM(t, "esycc-cdef.ppm")
	if _, _, plain := oraclePPM(t, "esycc.ppm"); fmt.Sprint(plain) == fmt.Sprint(opj) {
		t.Fatal("OpenJPEG decodes the file with the box as it decodes the file without; the fixture shows nothing")
	}
	f, err := DecodeFloat(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	planes := make([][]int32, 3)
	for c, comp := range []int{2, 1, 0} { // Y, Cb, Cr: channels 2, 1 and 0
		planes[c] = make([]int32, w*h)
		for i, v := range f.Components[comp] {
			planes[c][i] = int32(v)
		}
	}
	convertEYCCToRGB(planes, 8)
	want := make([]int, 0, 3*w*h)
	for i := 0; i < w*h; i++ {
		want = append(want, int(planes[0][i]), int(planes[1][i]), int(planes[2][i]))
	}
	requireRGB(t, decodeBytes(t, data), w, h, want)

	img, err := DecodeConfig(bytes.NewReader(data), &Config{MatchOpenJPEG: true})
	if err != nil {
		t.Fatal(err)
	}
	m, ok := img.(*image.RGBA)
	if !ok {
		t.Fatalf("DecodeConfig with MatchOpenJPEG returned %T", img)
	}
	furthest, standard := 0, 0
	for i := 0; i < w*h; i++ {
		for c := 0; c < 3; c++ {
			d := int(m.Pix[4*i+c]) - opj[3*i+c]
			furthest = max(furthest, d, -d)
			if int(m.Pix[4*i+c]) == want[3*i+c] {
				standard++
			}
		}
	}
	if furthest != 0 {
		t.Errorf("with MatchOpenJPEG a sample is %d from OpenJPEG's decode", furthest)
	}
	if standard == 3*w*h {
		t.Error("with MatchOpenJPEG the samples are the standard's conversion, not OpenJPEG's")
	}
}

// TestESRGBIsConvertedAtThePalettesDepth reads pclr.jp2 with a palette of
// three 16-bit columns over its 8-bit indices, labeled e-sRGB (EnumCS 20).
// PIMA 7667 defines e-sRGB at 10, 12 and 16 bits; the channels the palette
// makes are 16, so the file is converted, at 16 bits, where the depth of the
// component of indices used to decide: it was refused as e-sRGB of 8 bits.
// The expected samples are the palette applied to the indices (T.800
// I.5.3.4), then convertESRGBToRGB at 16 bits.
func TestESRGBIsConvertedAtThePalettesDepth(t *testing.T) {
	entry := func(e, c int) uint64 { return uint64((e*(97+31*c) + 11*c) * 251 % 65536) }
	pal := pclrBody(256, []byte{15, 15, 15}, entry)
	data := editJP2(t, readOracle(t, "pclr.jp2"), edits(replacedBox("pclr", pal), replacedBox("colr", enumColr(20))))
	f, err := DecodeFloat(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	planes := make([][]int32, 3)
	for c := range planes {
		planes[c] = make([]int32, len(f.Components[0]))
		for i, v := range f.Components[0] {
			planes[c][i] = int32(entry(int(v), c))
		}
	}
	convertESRGBToRGB(planes, 16)
	m, ok := decodeBytes(t, data).(*image.RGBA64)
	if !ok {
		t.Fatalf("Decode returned %T, want *image.RGBA64", m)
	}
	for i := range planes[0] {
		for c := 0; c < 3; c++ {
			got := int32(m.Pix[8*i+2*c])<<8 | int32(m.Pix[8*i+2*c+1])
			if got != planes[c][i] {
				t.Fatalf("pixel %d channel %d is %d, and e-sRGB of the palette's entry converts to %d", i, c, got, planes[c][i])
			}
		}
	}
}

// TestAPaletteEntryDeeperThanItsColumnIsRefused holds defect 176. T.800 I.5.3.4
// stores a value in the low-order bits of whole bytes, "padded with zeros". One
// with a bit set above them was taken for a value past the column's largest, and
// came out white, or, where the bit was the 32nd, negative, and black. Every
// depth that leaves padding is tried with its lowest and its highest padding bit,
// in a palette of three columns and the last of its entries.
func TestAPaletteEntryDeeperThanItsColumnIsRefused(t *testing.T) {
	g := image.NewGray(image.Rect(0, 0, 2, 1))
	g.Pix[1] = 1
	src := encodeJP2(t, g, 0)
	file := func(depth int, pad uint64) []byte {
		b := byte(depth - 1)
		pal := pclrBody(2, []byte{b, b, b}, func(e, c int) uint64 {
			v := uint64(1)<<depth - 1
			if e == 1 && c == 2 {
				return v | pad
			}
			return v
		})
		return editJP2(t, src, edits(withBox("pclr", pal), replacedBox("colr", enumColr(16)),
			withBox("cmap", cmapBody([3]int{0, 1, 0}, [3]int{0, 1, 1}, [3]int{0, 1, 2}))))
	}
	for depth := 1; depth <= 38; depth++ {
		bits := (depth + 7) / 8 * 8
		if depth <= 31 {
			// The largest value of the column is not padding.
			img, err := Decode(bytes.NewReader(file(depth, 0)))
			if err != nil {
				t.Fatalf("depth %d: %v", depth, err)
			}
			if r, gg, b, _ := img.At(1, 0).RGBA(); r != 0xFFFF || gg != 0xFFFF || b != 0xFFFF {
				t.Errorf("depth %d: the largest value is %v, want white", depth, img.At(1, 0))
			}
		}
		for _, bit := range []int{depth, bits - 1} {
			if bit >= bits || bit < depth {
				continue
			}
			f := file(depth, 1<<bit)
			_, derr := Decode(bytes.NewReader(f))
			_, _, cerr := image.DecodeConfig(bytes.NewReader(f))
			_, terr := DecodeConfig(bytes.NewReader(f), &Config{Tolerance: Tolerant, MatchOpenJPEG: true})
			for how, err := range map[string]error{"Decode": derr, "image.DecodeConfig": cerr, "DecodeConfig": terr} {
				if err == nil || errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), "entry 1 of column 2 of the palette box (pclr)") {
					t.Errorf("depth %d, bit %d: %s: %v; want a fault of the palette", depth, bit, how, err)
				}
			}
			// The index is the component, and no palette is applied to it.
			p, err := DecodeFloat(bytes.NewReader(f))
			if err != nil || p.Components[0][0] != 0 || p.Components[0][1] != 1 {
				t.Errorf("depth %d, bit %d: DecodeFloat: %v", depth, bit, err)
			}
			if _, err := DecodeMetadata(bytes.NewReader(f)); err != nil {
				t.Errorf("depth %d, bit %d: DecodeMetadata: %v", depth, bit, err)
			}
		}
	}
}
