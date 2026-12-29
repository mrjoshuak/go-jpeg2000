package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// optionNoise is a 16x16 8-bit image with no structure for a wrong header to
// hide behind.
func optionNoise(w, h int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, w, h))
	v := uint32(1)
	for i := range img.Pix {
		v = v*1664525 + 1013904223
		img.Pix[i] = uint8(v >> 24)
	}
	return img
}

// optionPlane returns a gray image's samples as one plane.
func optionPlane(img *image.Gray) [][]int32 {
	p := make([]int32, len(img.Pix))
	for i, v := range img.Pix {
		p[i] = int32(v)
	}
	return [][]int32{p}
}

// mainHeaderSegment returns the contents of the first segment of a marker in
// the main header of a raw codestream, after its length field. It walks the
// bytes by ISO/IEC 15444-1 A.1 and not with this package's parser.
func mainHeaderSegment(t *testing.T, cs []byte, marker uint16) []byte {
	t.Helper()
	for p := 2; p+4 <= len(cs); {
		m, n := binary.BigEndian.Uint16(cs[p:]), int(binary.BigEndian.Uint16(cs[p+2:]))
		if m == marker {
			return cs[p+4 : p+2+n]
		}
		if m == 0xFF90 { // SOT
			break
		}
		p += 2 + n
	}
	t.Fatalf("the main header has no 0x%04X", marker)
	return nil
}

// optionEntries is every encode entry point, on a 16x16 image of one
// component.
func optionEntries() map[string]func(w *bytes.Buffer, o *Options) error {
	const n = 16 * 16
	return map[string]func(w *bytes.Buffer, o *Options) error{
		"Encode": func(w *bytes.Buffer, o *Options) error { return Encode(w, optionNoise(16, 16), o) },
		"EncodeFloat": func(w *bytes.Buffer, o *Options) error {
			return EncodeFloat(w, &FloatImage{Width: 16, Height: 16, Components: [][]float32{make([]float32, n)}}, o)
		},
		"EncodeHalf": func(w *bytes.Buffer, o *Options) error {
			return EncodeHalf(w, &HalfImage{Width: 16, Height: 16, Components: [][]uint16{make([]uint16, n)}}, o)
		},
		"EncodeInt16": func(w *bytes.Buffer, o *Options) error {
			return EncodeInt16(w, &Int16Image{Width: 16, Height: 16, Components: [][]int16{make([]int16, n)}}, o)
		},
	}
}

// requireRefused holds an encode to an error that has every one of names in
// it, and to having written nothing.
func requireRefused(t *testing.T, err error, w *bytes.Buffer, names ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, and %d bytes written", w.Len())
	}
	for _, name := range names {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the error does not say %q: %v", name, err)
		}
	}
	if w.Len() != 0 {
		t.Errorf("%d bytes written before the error", w.Len())
	}
}

type optionRefusal struct {
	name  string
	field string
	set   func(o *Options)
}

func requireOptionRefusals(t *testing.T, cases []optionRefusal) {
	t.Helper()
	for _, c := range cases {
		for entry, encode := range optionEntries() {
			t.Run(c.name+"/"+entry, func(t *testing.T) {
				o := DefaultOptions()
				c.set(o)
				var w bytes.Buffer
				err := encode(&w, o)
				requireRefused(t, err, &w, "Options."+c.field)
			})
		}
	}
}

// TestEncodeRefusesOptionsPastTheirFields asks for the value one past each
// end of the ranges ISO/IEC 15444-1 gives (Tables A.9, A.10, A.14 to A.16,
// A.18, A.21 and A.43), and for values that come out as another, valid one
// when cut to the width of the field.
func TestEncodeRefusesOptionsPastTheirFields(t *testing.T) {
	prec := func(p ...PrecinctSize) func(o *Options) { return func(o *Options) { o.PrecinctSizes = p } }
	cases := []optionRefusal{
		{"33 decomposition levels", "NumResolutions", func(o *Options) { o.NumResolutions = 34 }},
		{"resolutions that wrap to 1", "NumResolutions", func(o *Options) { o.NumResolutions = 257 }},
		{"negative resolutions", "NumResolutions", func(o *Options) { o.NumResolutions = -1 }},
		{"65536 layers", "NumLayers", func(o *Options) { o.NumLayers = 65536 }},
		{"layers that wrap to 1", "NumLayers", func(o *Options) { o.NumLayers = 65537 }},
		{"negative layers", "NumLayers", func(o *Options) { o.NumLayers = -1 }},
		{"order 5", "ProgressionOrder", func(o *Options) { o.ProgressionOrder = 5 }},
		{"order that wraps to LRCP", "ProgressionOrder", func(o *Options) { o.ProgressionOrder = 256 }},
		{"negative order", "ProgressionOrder", func(o *Options) { o.ProgressionOrder = -1 }},
		{"precinct exponent 16", "PrecinctSizes", prec(PrecinctSize{16, 15})},
		{"precinct exponent that wraps to 2", "PrecinctSizes", prec(PrecinctSize{15, 18})},
		{"precinct exponent 0 at resolution 1", "PrecinctSizes", prec(PrecinctSize{0, 0}, PrecinctSize{1, 0})},
		{"precinct exponent 0 repeated upward", "PrecinctSizes", prec(PrecinctSize{0, 1})},
		{"more precinct sizes than resolutions", "PrecinctSizes", func(o *Options) {
			o.NumResolutions, o.PrecinctSizes = 2, []PrecinctSize{{7, 7}, {7, 7}, {8, 8}}
		}},
		{"negative tile size", "TileSize", func(o *Options) { o.TileSize = image.Pt(8, -1) }},
		{"comment one byte too long", "Comment", func(o *Options) { o.Comment = strings.Repeat("c", 65532) }},
		{"quality 101", "Quality", func(o *Options) { o.Quality = 101 }},
		{"negative quality", "Quality", func(o *Options) { o.Quality = -1 }},
		{"colorspace past the last", "ColorSpace", func(o *Options) { o.ColorSpace = ColorSpaceYCbCr1 + 1 }},
		{"colorspace before the first", "ColorSpace", func(o *Options) { o.ColorSpace = ColorSpaceUnknown - 1 }},
		{"format JPX", "Format", func(o *Options) { o.Format = FormatJPX }},
		{"negative format", "Format", func(o *Options) { o.Format = -1 }},
		{"reserved profile", "Profile", func(o *Options) { o.Profile = 0x0008 }},
		{"broadcast level 12", "Profile", func(o *Options) { o.Profile = ProfileBroadcastSingle | 12 }},
		{"IMF sublevel past its level's", "Profile", func(o *Options) { o.Profile = ProfileIMF4K | 0x56 }},
		{"profile named in PRF", "Profile", func(o *Options) { o.Profile = 0x0FFF }},
		{"Part 2", "Profile", func(o *Options) { o.Profile = ProfilePart2 }},
		{"a Part 2 capability", "Profile", func(o *Options) { o.Profile = ProfilePart2 | 1 }},
	}
	if strconv.IntSize == 64 {
		wide := int64(1) << 31
		for _, v := range []int64{wide, 2 * wide, 2*wide + 8} {
			v := int(v)
			cases = append(cases, optionRefusal{fmt.Sprintf("tile size %d", v), "TileSize",
				func(o *Options) { o.TileSize = image.Pt(v, v) }})
		}
	}
	requireOptionRefusals(t, cases)
}

// TestEncodeRefusesABlockSizeOrPrecisionItWouldReplace is the fields whose
// value was changed to a valid one: ISO/IEC 15444-1 Table A.18 for the
// code-blocks, and the 16 bits this encoder codes for Precision.
func TestEncodeRefusesABlockSizeOrPrecisionItWouldReplace(t *testing.T) {
	requireOptionRefusals(t, []optionRefusal{
		{"exponent 1", "CodeBlockSize", func(o *Options) { o.CodeBlockSize = image.Pt(1, 6) }},
		{"exponent 11", "CodeBlockSize", func(o *Options) { o.CodeBlockSize = image.Pt(2, 11) }},
		{"negative exponent", "CodeBlockSize", func(o *Options) { o.CodeBlockSize = image.Pt(-1, 6) }},
		{"samples for exponents", "CodeBlockSize", func(o *Options) { o.CodeBlockSize = image.Pt(32, 32) }},
		{"8192 samples", "CodeBlockSize", func(o *Options) { o.CodeBlockSize = image.Pt(7, 6) }},
		{"8192 samples by the default", "CodeBlockSize", func(o *Options) { o.CodeBlockSize = image.Pt(0, 7) }},
		{"HT 128x128", "HTBlockWidth", func(o *Options) { o.HTBlockWidth, o.HTBlockHeight = 128, 128 }},
		{"HT 128 by the default", "HTBlockWidth", func(o *Options) { o.HTBlockWidth = 128 }},
		{"HT width 48", "HTBlockWidth", func(o *Options) { o.HTBlockWidth = 48 }},
		{"HT height 2", "HTBlockWidth", func(o *Options) { o.HTBlockHeight = 2 }},
		{"HT height 2048", "HTBlockWidth", func(o *Options) { o.HTBlockHeight = 2048 }},
		{"HT negative width", "HTBlockWidth", func(o *Options) { o.HTBlockWidth = -64 }},
		{"17 bits", "Precision", func(o *Options) { o.Precision = 17 }},
		{"negative precision", "Precision", func(o *Options) { o.Precision = -8 }},
	})
}

// TestEncodeRefusesOptionsNotImplemented sets each field nothing is built
// for, alone.
func TestEncodeRefusesOptionsNotImplemented(t *testing.T) {
	requireOptionRefusals(t, []optionRefusal{
		{"ratio", "CompressionRatio is not implemented", func(o *Options) { o.CompressionRatio = 20 }},
		{"ratio not a number", "CompressionRatio is not implemented", func(o *Options) { o.CompressionRatio = math.NaN() }},
		{"precinct samples", "PrecinctSize is not implemented", func(o *Options) { o.PrecinctSize = []image.Point{{X: 128, Y: 128}} }},
		{"tile offset", "TileOffset is not implemented", func(o *Options) { o.TileOffset = image.Pt(0, 1) }},
		{"image offset", "ImageOffset is not implemented", func(o *Options) { o.ImageOffset = image.Pt(1, 0) }},
		{"profile", "ICCProfile is not implemented", func(o *Options) { o.ICCProfile = []byte{0} }},
	})
	for entry, encode := range optionEntries() {
		o := DefaultOptions()
		o.PrecinctSize, o.ICCProfile = []image.Point{}, []byte{}
		if err := encode(&bytes.Buffer{}, o); err != nil {
			t.Errorf("%s refuses empty lists, which ask for nothing: %v", entry, err)
		}
	}
}

// TestEncodeFloatAndHalfRefuseWhatWouldChangeSamples holds the two entry
// points that store samples as they are to refusing Precision and a factor
// other than 1, and to taking a list that leaves every component whole.
func TestEncodeFloatAndHalfRefuseWhatWouldChangeSamples(t *testing.T) {
	for _, entry := range []string{"EncodeFloat", "EncodeHalf"} {
		encode := optionEntries()[entry]
		for name, c := range map[string]struct {
			field string
			o     Options
		}{
			"precision":    {"Options.Precision", Options{Precision: 16}},
			"columns":      {"Options.ComponentSubsampling", Options{ComponentSubsampling: []image.Point{{X: 2, Y: 1}}}},
			"rows":         {"Options.ComponentSubsampling", Options{ComponentSubsampling: []image.Point{{X: 1, Y: 2}}}},
			"wrong length": {"ComponentSubsampling", Options{ComponentSubsampling: []image.Point{{X: 1, Y: 1}, {X: 1, Y: 1}}}},
		} {
			t.Run(entry+"/"+name, func(t *testing.T) {
				var w bytes.Buffer
				err := encode(&w, &c.o)
				requireRefused(t, err, &w, c.field)
			})
		}
		var plain, whole bytes.Buffer
		if err := encode(&plain, &Options{}); err != nil {
			t.Fatal(err)
		}
		if err := encode(&whole, &Options{ComponentSubsampling: []image.Point{{X: 1, Y: 1}}}); err != nil {
			t.Fatalf("%s refuses a factor of 1x1, which is what it writes: %v", entry, err)
		}
		if !bytes.Equal(plain.Bytes(), whole.Bytes()) {
			t.Errorf("%s: a factor of 1x1 changes the file", entry)
		}
	}
}

// TestEncodeInt16RefusesPrecision asks for a valid Precision, the depth of the
// image among them, and for the same depth by the field that sets it.
func TestEncodeInt16RefusesPrecision(t *testing.T) {
	img := &Int16Image{Width: 2, Height: 2, BitDepth: 12, Components: [][]int16{{-2048, -1, 0, 2047}}}
	for _, p := range []int{1, 8, 12, 16} {
		var w bytes.Buffer
		err := EncodeInt16(&w, img, &Options{Precision: p})
		requireRefused(t, err, &w, "Options.Precision", "Int16Image.BitDepth")
	}
	var w bytes.Buffer
	if err := EncodeInt16(&w, img, &Options{}); err != nil {
		t.Fatal(err)
	}
	// Ssiz: signed, and the depth less one (ISO/IEC 15444-1 Table A.11).
	if got := mainHeaderSegment(t, w.Bytes(), 0xFF51)[36]; got != 0x8B {
		t.Errorf("Ssiz is 0x%02X, want 0x8B for 12 bits signed", got)
	}
}

// TestEncodeRefusesSubsamplingSIZCannotHold is XRsiz and YRsiz past 1 to 255
// (ISO/IEC 15444-1 Table A.9).
func TestEncodeRefusesSubsamplingSIZCannotHold(t *testing.T) {
	for _, p := range []image.Point{{X: 256, Y: 1}, {X: 1, Y: 257}, {X: -1, Y: 1}, {X: 1, Y: -2}} {
		for _, entry := range []string{"Encode", "EncodeInt16"} {
			var w bytes.Buffer
			err := optionEntries()[entry](&w, &Options{ComponentSubsampling: []image.Point{p}})
			requireRefused(t, err, &w, "Options.ComponentSubsampling[0]")
		}
	}
}

// TestEncodeRefusesAnImageNoFileHolds is an image SIZ cannot describe
// (ISO/IEC 15444-1 Table A.9: at least one sample, at most 16,384
// components), and one cut into more tiles than Isot numbers (A.4.2: 0 to
// 65,534).
func TestEncodeRefusesAnImageNoFileHolds(t *testing.T) {
	for _, r := range []image.Rectangle{image.Rect(0, 0, 0, 0), image.Rect(0, 0, 0, 5), image.Rect(3, 3, 8, 3)} {
		var w bytes.Buffer
		err := Encode(&w, image.NewGray(r), nil)
		requireRefused(t, err, &w, fmt.Sprintf("%dx%d", r.Dx(), r.Dy()))
	}

	const past = 16385
	f, h, i := &FloatImage{Width: 1, Height: 1}, &HalfImage{Width: 1, Height: 1}, &Int16Image{Width: 1, Height: 1}
	for c := 0; c < past; c++ {
		f.Components = append(f.Components, []float32{0})
		h.Components = append(h.Components, []uint16{0})
		i.Components = append(i.Components, []int16{0})
	}
	var w bytes.Buffer
	requireRefused(t, EncodeFloat(&w, f, nil), &w, "16385 components")
	requireRefused(t, EncodeHalf(&w, h, nil), &w, "16385 components")
	requireRefused(t, EncodeInt16(&w, i, nil), &w, "16385 components")

	for _, tlm := range []bool{false, true} {
		err := Encode(&w, optionNoise(256, 256), &Options{TileSize: image.Pt(1, 1), WriteTilePartLengths: tlm})
		requireRefused(t, err, &w, "Options.TileSize", "256x256 tiles")
	}
}

// optionLimit is the last valid value of a field: where the main header has
// to say it, and the samples of the file.
type optionLimit struct {
	name   string
	encode func(w *bytes.Buffer) error
	marker uint16
	at     int    // offset into the segment, after its length
	want   []byte // the bytes there
	planes [][]int32
}

func optionLimits() []optionLimit {
	// The most tiles and the most components. Coding that many one at a time
	// is nearly all of the time these tests take, so under the race detector
	// there are fewer, over the same code; the gate runs the full counts.
	tilesX, tilesY, components := 257, 255, 16384
	if underRaceDetector {
		tilesX, tilesY, components = 17, 15, 64
	}

	img := optionNoise(16, 16)
	gray := func(o Options) func(w *bytes.Buffer) error {
		if o.Quality == 0 {
			o.Lossless = true
		}
		return func(w *bytes.Buffer) error { return Encode(w, img, &o) }
	}
	const siz, cod, com = 0xFF51, 0xFF52, 0xFF64
	comment := strings.Repeat("0123456789", 6554)[:65531]

	eight, tiles := optionPlane(img), optionNoise(tilesX, tilesY)
	oneBit, sixteen := make([]int32, len(img.Pix)), make([]int32, len(img.Pix))
	for i, v := range eight[0] {
		oneBit[i], sixteen[i] = v>>7, v*65535/255
	}
	many := &Int16Image{Width: 1, Height: 1}
	var manyPlanes [][]int32
	for c := 0; c < components; c++ {
		v := int16(c*7 - 30000)
		many.Components = append(many.Components, []int16{v})
		manyPlanes = append(manyPlanes, []int32{int32(v)})
	}

	return []optionLimit{
		{"1 resolution", gray(Options{NumResolutions: 1}), cod, 5, []byte{0}, eight},
		{"33 resolutions", gray(Options{NumResolutions: 33}), cod, 5, []byte{32}, eight},
		{"65535 layers", gray(Options{NumLayers: 65535, HighThroughput: true}), cod, 2, []byte{0xFF, 0xFF}, eight},
		{"CPRL", gray(Options{ProgressionOrder: CPRL}), cod, 1, []byte{4}, eight},
		{"precinct exponents 15", gray(Options{NumResolutions: 2, PrecinctSizes: []PrecinctSize{{15, 15}}}), cod, 10, []byte{0xFF, 0xFF}, eight},
		{"precinct exponents 0 and 1", gray(Options{NumResolutions: 2, PrecinctSizes: []PrecinctSize{{0, 0}, {1, 1}}}), cod, 10, []byte{0x00, 0x11}, eight},
		{"precinct exponent 0 for the only resolution", gray(Options{NumResolutions: 1, PrecinctSizes: []PrecinctSize{{0, 0}}}), cod, 10, []byte{0x00}, eight},
		{"code-blocks 1024x4", gray(Options{CodeBlockSize: image.Pt(10, 2)}), cod, 6, []byte{8, 0}, eight},
		{"code-blocks 4x1024", gray(Options{CodeBlockSize: image.Pt(2, 10)}), cod, 6, []byte{0, 8}, eight},
		{"code-blocks 4x4", gray(Options{CodeBlockSize: image.Pt(2, 2)}), cod, 6, []byte{0, 0}, eight},
		{"HT code-blocks 1024x4", gray(Options{HighThroughput: true, HTBlockWidth: 1024, HTBlockHeight: 4}), cod, 6, []byte{8, 0}, eight},
		{"HT code-blocks 4x1024", gray(Options{HighThroughput: true, HTBlockWidth: 4, HTBlockHeight: 1024}), cod, 6, []byte{0, 8}, eight},
		{"HT code-blocks 4x4", gray(Options{HighThroughput: true, HTBlockWidth: 4, HTBlockHeight: 4}), cod, 6, []byte{0, 0}, eight},
		{"tiles of 2^31-1", gray(Options{TileSize: image.Pt(math.MaxInt32, math.MaxInt32)}), siz, 18,
			[]byte{0x7F, 0xFF, 0xFF, 0xFF, 0x7F, 0xFF, 0xFF, 0xFF}, eight},
		{fmt.Sprintf("%d tiles", tilesX*tilesY), func(w *bytes.Buffer) error {
			return Encode(w, tiles, &Options{Lossless: true, NumResolutions: 1, TileSize: image.Pt(1, 1)})
		}, siz, 18, []byte{0, 0, 0, 1, 0, 0, 0, 1}, optionPlane(tiles)},
		{"comment of 65531 bytes", gray(Options{Comment: comment}), com, 0, append([]byte{0, 1}, comment...), eight},
		{"quality 100", gray(Options{Quality: 100}), cod, 9, []byte{0}, eight},
		{"precision 1", gray(Options{Precision: 1}), siz, 36, []byte{0}, [][]int32{oneBit}},
		{"precision 16", gray(Options{Precision: 16}), siz, 36, []byte{15}, [][]int32{sixteen}},
		{"subsampling 255", gray(Options{ComponentSubsampling: []image.Point{{X: 255, Y: 255}}}), siz, 37, []byte{255, 255}, [][]int32{eight[0][:1]}},
		{"IMF 8K, level 11, sublevel 9", gray(studioOptions(ProfileIMF8K|0x9B, false)), siz, 0, []byte{0x06, 0x9B}, eight},
		{"the profile an HT file reports", gray(Options{Profile: 0x4000, HighThroughput: true}), siz, 0, []byte{0x40, 0x00}, eight},
		{fmt.Sprintf("%d components", components), func(w *bytes.Buffer) error {
			return EncodeInt16(w, many, &Options{})
		}, siz, 34, []byte{byte(components >> 8), byte(components)}, manyPlanes},
	}
}

// TestEncodeWritesTheLastValidValueOfEachOption reads the field each option
// goes to out of the bytes.
func TestEncodeWritesTheLastValidValueOfEachOption(t *testing.T) {
	for _, c := range optionLimits() {
		t.Run(c.name, func(t *testing.T) {
			var w bytes.Buffer
			if err := c.encode(&w); err != nil {
				t.Fatal(err)
			}
			seg := mainHeaderSegment(t, w.Bytes(), c.marker)
			if len(seg) < c.at+len(c.want) || !bytes.Equal(seg[c.at:c.at+len(c.want)], c.want) {
				t.Fatalf("0x%04X does not hold % X at byte %d", c.marker, c.want[:min(len(c.want), 8)], c.at)
			}
			if _, err := DecodeFloat(bytes.NewReader(w.Bytes())); err != nil {
				t.Errorf("this package does not read it: %v", err)
			}
		})
	}
}

// opjPlanes returns the samples opj_decompress writes for a codestream of n
// components, one PGX file each.
func opjPlanes(t *testing.T, tool string, cs []byte, n int) [][]int32 {
	t.Helper()
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.j2k"), filepath.Join(dir, "out.pgx")
	if err := os.WriteFile(in, cs, 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := exec.Command(tool, "-i", in, "-o", out).CombinedOutput()
	if err != nil {
		t.Fatalf("opj_decompress: %v\n%s", err, text[max(0, len(text)-600):])
	}
	planes := make([][]int32, n)
	for c := range planes {
		if planes[c], _, _, err = readPGX(filepath.Join(dir, fmt.Sprintf("out_%d.pgx", c))); err != nil {
			t.Fatal(err)
		}
	}
	return planes
}

// openJPEG returns the path of opj_decompress, after the control: OpenJPEG
// returns the samples of a file it wrote itself. Without the tools the test
// is skipped; scripts/validate.sh has a row that requires it to have run.
func openJPEG(t *testing.T) string {
	t.Helper()
	compress, err := exec.LookPath("opj_compress")
	if err != nil {
		t.Skip("opj_compress is not on PATH")
	}
	decompress, err := exec.LookPath("opj_decompress")
	if err != nil {
		t.Skip("opj_decompress is not on PATH")
	}
	dir := t.TempDir()
	img := optionNoise(16, 16)
	in, out := filepath.Join(dir, "c.pgm"), filepath.Join(dir, "c.j2k")
	if err := os.WriteFile(in, append([]byte("P5\n16 16\n255\n"), img.Pix...), 0o644); err != nil {
		t.Fatal(err)
	}
	if text, err := exec.Command(compress, "-i", in, "-o", out, "-n", "3").CombinedOutput(); err != nil {
		t.Fatalf("control: opj_compress: %v\n%s", err, text)
	}
	cs, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(opjPlanes(t, decompress, cs, 1), optionPlane(img)) {
		t.Fatal("control: opj_decompress does not return the samples of opj_compress's own file")
	}
	return decompress
}

// TestOpenJPEGReadsTheLastValidValueOfEachOption has opj_decompress return
// the samples of the same files.
func TestOpenJPEGReadsTheLastValidValueOfEachOption(t *testing.T) {
	tool := openJPEG(t)
	for _, c := range optionLimits() {
		t.Run(c.name, func(t *testing.T) {
			var w bytes.Buffer
			if err := c.encode(&w); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(opjPlanes(t, tool, w.Bytes(), len(c.planes)), c.planes) {
				t.Error("opj_decompress returns other samples")
			}
		})
	}
}

// transformCases is images of four components and the multiple component
// transformation bit SGcod has to carry. ISO/IEC 15444-1 G.2 and G.3: "The
// three components input into the RCT shall have the same separation on the
// reference grid and the same bit-depth". The first three images have planes
// of one size on grids that differ.
var transformCases = []struct {
	name    string
	w, h    int
	factors []image.Point
	want    byte
}{
	{"one column", 1, 8, []image.Point{{X: 1, Y: 1}, {X: 2, Y: 1}, {X: 2, Y: 1}, {X: 1, Y: 1}}, 0},
	{"one row", 8, 1, []image.Point{{X: 1, Y: 1}, {X: 1, Y: 1}, {X: 1, Y: 2}, {X: 1, Y: 1}}, 0},
	{"four columns by 2 and 3", 4, 6, []image.Point{{X: 2, Y: 1}, {X: 3, Y: 1}, {X: 3, Y: 1}, {X: 1, Y: 1}}, 0},
	{"4:2:0", 8, 8, []image.Point{{X: 1, Y: 1}, {X: 2, Y: 2}, {X: 2, Y: 2}, {X: 1, Y: 1}}, 0},
	{"one coarser grid for all three", 8, 8, []image.Point{{X: 2, Y: 2}, {X: 2, Y: 2}, {X: 2, Y: 2}, {X: 1, Y: 1}}, 1},
	{"not subsampled", 8, 8, nil, 1},
}

func transformImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	copy(img.Pix, optionNoise(4*w, h).Pix)
	return img
}

// TestColorTransformNeedsOneGrid reads the transform bit out of COD.
func TestColorTransformNeedsOneGrid(t *testing.T) {
	for _, c := range transformCases {
		for _, lossless := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/lossless=%t", c.name, lossless), func(t *testing.T) {
				var w bytes.Buffer
				if err := Encode(&w, transformImage(c.w, c.h), &Options{Lossless: lossless, ComponentSubsampling: c.factors}); err != nil {
					t.Fatal(err)
				}
				if got := mainHeaderSegment(t, w.Bytes(), 0xFF52)[4]; got != c.want {
					t.Errorf("the multiple component transformation field is %d, want %d", got, c.want)
				}
			})
		}
	}
}

// TestOpenJPEGReadsComponentsOnUnequalGrids has opj_decompress return the
// samples of the same images, lossless.
func TestOpenJPEGReadsComponentsOnUnequalGrids(t *testing.T) {
	tool := openJPEG(t)
	for _, c := range transformCases {
		t.Run(c.name, func(t *testing.T) {
			img := transformImage(c.w, c.h)
			var w bytes.Buffer
			if err := Encode(&w, img, &Options{Lossless: true, ComponentSubsampling: c.factors}); err != nil {
				t.Fatal(err)
			}
			want := make([][]int32, 4)
			for comp := range want {
				f := image.Pt(1, 1)
				if c.factors != nil {
					f = c.factors[comp]
				}
				for y := 0; y < c.h; y += f.Y {
					for x := 0; x < c.w; x += f.X {
						want[comp] = append(want[comp], int32(img.Pix[y*img.Stride+4*x+comp]))
					}
				}
			}
			if got := opjPlanes(t, tool, w.Bytes(), 4); !reflect.DeepEqual(got, want) {
				t.Errorf("opj_decompress returns %v, want %v", got, want)
			}
		})
	}
}

// TestPositionOrdersTakePowersOfTwoOnly is ISO/IEC 15444-1 B.12.1.3 and
// B.12.1.4: "XRsiz and YRsiz values must be powers of two for each component".
// The other three orders have no such rule.
func TestPositionOrdersTakePowersOfTwoOnly(t *testing.T) {
	for order := LRCP; order <= CPRL; order++ {
		for _, f := range []image.Point{{X: 3, Y: 1}, {X: 1, Y: 6}, {X: 4, Y: 128}} {
			t.Run(fmt.Sprintf("%s/%dx%d", order, f.X, f.Y), func(t *testing.T) {
				factors := []image.Point{{X: 1, Y: 1}, {X: 1, Y: 1}, f, {X: 1, Y: 1}}
				var w bytes.Buffer
				err := Encode(&w, transformImage(20, 20), &Options{ProgressionOrder: order, ComponentSubsampling: factors})
				if f.X != 4 && (order == RPCL || order == PCRL) {
					requireRefused(t, err, &w, "Options.ComponentSubsampling[2]", order.String(), "B.12.1.3")
				} else if err != nil {
					t.Error(err)
				}
			})
		}
	}
}

// TestPositionOrdersNameTheRuleForANegativeFactor has -2^31, which an int of 32
// bits holds as the one bit of 2^31, beside other factors below 0. They are refused
// for what the order asks of a factor, whichever they are.
func TestPositionOrdersNameTheRuleForANegativeFactor(t *testing.T) {
	for _, order := range []ProgressionOrder{RPCL, PCRL} {
		for _, v := range []int{-1, -2, -3, -1 << 30, math.MinInt32} {
			for _, f := range []image.Point{{X: v, Y: 1}, {X: 1, Y: v}} {
				var w bytes.Buffer
				err := Encode(&w, transformImage(20, 20), &Options{ProgressionOrder: order,
					ComponentSubsampling: []image.Point{{X: 1, Y: 1}, f, {X: 1, Y: 1}, {X: 1, Y: 1}}})
				want := fmt.Sprintf("jpeg2000: Options.ComponentSubsampling[1] is %dx%d, and the factors must be powers of two in %s order "+
					"(ISO/IEC 15444-1 B.12.1.3 and B.12.1.4)", f.X, f.Y, order)
				if err == nil || err.Error() != want {
					t.Errorf("%v\nwant %s", err, want)
				}
				if w.Len() != 0 {
					t.Errorf("%dx%d in %s order: %d bytes written with a refusal", f.X, f.Y, order, w.Len())
				}
			}
		}
	}
}

// TestOptionsAreCheckedInEveryOrder asks for a value past its range with
// each progression order. 257 resolutions once reached the packet walk of
// RPCL and divided by zero there.
func TestOptionsAreCheckedInEveryOrder(t *testing.T) {
	for order := LRCP; order <= CPRL; order++ {
		var cases []optionRefusal
		for _, n := range []int{-1, 34, 65, 257, 1 << 20} {
			n := n
			cases = append(cases, optionRefusal{fmt.Sprintf("%s/%d resolutions", order, n), "NumResolutions",
				func(o *Options) { o.ProgressionOrder, o.NumResolutions = order, n }})
		}
		cases = append(cases, optionRefusal{order.String() + "/65537 layers", "NumLayers",
			func(o *Options) { o.ProgressionOrder, o.NumLayers = order, 65537 }})
		requireOptionRefusals(t, cases)
	}
}
