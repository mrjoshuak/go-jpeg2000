package jpeg2000

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// Palettes whose index is not as deep as the file's other components. An
// image.Image holds its channels at one depth, and a channel that comes through
// a palette has the depth of its column (T.800 I.5.3.3), whatever the
// components have. Decode compared the components, and refused every such file.

// depthComponent is one component of a depthFixture: Ssiz, as SIZ and the bits
// per component box have it, and its subsampling.
type depthComponent struct {
	ssiz   byte
	dx, dy int
}

// depthFixture is a file OpenJPH coded and this test wrapped in boxes: three
// channels, each a column of 8 bits of the palette, from the component index.
type depthFixture struct {
	name          string
	width, height int
	x0, y0        int // the image offset
	components    []depthComponent
	index         int
	options       string
}

var (
	// thinIndex is an index of 3 bits and two components of 8 no channel uses.
	thinIndex = depthFixture{name: "palette-thin-index", width: 16, height: 12,
		components: []depthComponent{{2, 1, 1}, {7, 1, 1}, {7, 1, 1}}}
	// lastIndex is an index of 1 bit behind a signed component of 8 bits and one
	// of 12 no channel uses, each on a grid of its own, in tiles at an offset.
	lastIndex = depthFixture{name: "palette-last-index", width: 13, height: 11, x0: 3, y0: 5,
		components: []depthComponent{{0x87, 2, 2}, {11, 1, 2}, {0, 1, 1}}, index: 2,
		options: " -image_offset {3,5} -tile_size {9,7}"}
)

// yuv is the fixture's source, component by component. ojph_compress takes a
// row to be the image's width over XRsiz, wherever the image begins.
func (f depthFixture) yuv() []byte {
	var b []byte
	for c, ci := range f.components {
		bits := int(ci.ssiz&0x7F) + 1
		for y := 0; y < ceilDiv(f.y0+f.height, ci.dy)-ceilDiv(f.y0, ci.dy); y++ {
			for x := 0; x < ceilDiv(f.width, ci.dx); x++ {
				v := x*(3+c) + y*5
				if c == f.index {
					v = x/3 + y/4*3 + ends(1)(x, y)
				}
				v %= 1 << bits
				if ci.ssiz&0x80 != 0 {
					v -= 1 << (bits - 1)
				}
				b = append(b, byte(v))
				if bits > 8 {
					b = append(b, byte(v>>8))
				}
			}
		}
	}
	return b
}

// command is what coded the fixture, less the two files.
func (f depthFixture) command() string {
	var signed, depth, downsamp []string
	for _, ci := range f.components {
		signed = append(signed, fmt.Sprint(ci.ssiz&0x80 != 0))
		depth = append(depth, fmt.Sprint(ci.ssiz&0x7F+1))
		downsamp = append(downsamp, fmt.Sprintf("{%d,%d}", ci.dx, ci.dy))
	}
	return fmt.Sprintf("-num_decomps 2 -reversible true -dims {%d,%d} -num_comps %d -signed %s -bit_depth %s -downsamp %s%s", f.width, f.height,
		len(f.components), strings.Join(signed, ","), strings.Join(depth, ","), strings.Join(downsamp, ","), f.options)
}

// columns8 is a palette of three columns of 8 bits, and columns16 of 16.
func columns8(entries int) []byte {
	return pclrBody(entries, []byte{7, 7, 7}, func(e, c int) uint64 { return paletteValue(e, c, 8) })
}

func columns16(entries int) []byte {
	return pclrBody(entries, []byte{15, 15, 15}, func(e, c int) uint64 { return paletteValue(e, c, 16) })
}

// wrap returns the JP2 file of the codestream.
func (f depthFixture) wrap(t *testing.T, cs []byte) []byte {
	var bpcc []byte
	for _, ci := range f.components {
		bpcc = append(bpcc, ci.ssiz)
	}
	head := jp2hBox(t, cs, jp2Child{"bpcc", bpcc}, jp2Child{"pclr", columns8(1 << (f.components[f.index].ssiz + 1))},
		jp2Child{"cmap", cmapBody([3]int{f.index, 1, 0}, [3]int{f.index, 1, 1}, [3]int{f.index, 1, 2})})
	return editJP2(t, jp2File(ftypBox("jp2 ", "jp2 "), head, jp2Child{"jp2c", cs}), func(in []jp2Child) []jp2Child {
		for i := range in {
			if in[i].typ == "ihdr" {
				in[i].body[10] = 255 // BPC: the depths are in bpcc
			}
			if in[i].typ == "colr" {
				in[i].body = enumColr(16)
			}
		}
		return in
	})
}

// redeclared returns file with component c declared as ssiz, in SIZ and in the
// bits per component box.
func redeclared(t *testing.T, file []byte, c int, ssiz byte) []byte {
	t.Helper()
	top := splitJP2(t, append([]byte(nil), file...))
	for _, b := range top {
		switch b.typ {
		case "jp2c":
			siz, _ := mainSegment(t, b.body, codestream.SIZ)
			b.body[siz+4+2+32+2+3*c] = ssiz // Table A.9
		case "jp2h":
			for _, h := range splitJP2(t, b.body) {
				if h.typ == "bpcc" {
					h.body[c] = ssiz
				}
			}
		}
	}
	return joinJP2(top)
}

// raster returns the samples of a decoded image as a PNM has them, the colors
// apart from the opacity: a byte each, or two with the higher first.
func raster(t *testing.T, img image.Image) (rgb, alpha []byte) {
	t.Helper()
	var pix []byte
	size := 1
	switch m := img.(type) {
	case *image.RGBA:
		pix = m.Pix
	case *image.NRGBA:
		pix = m.Pix
	case *image.RGBA64:
		pix, size = m.Pix, 2
	default:
		t.Fatalf("decoded as a %T", img)
	}
	for i := 0; i < len(pix); i += 4 * size {
		rgb = append(rgb, pix[i:i+3*size]...)
		alpha = append(alpha, pix[i+3*size:i+4*size]...)
	}
	return rgb, alpha
}

func shortSum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b))[:16] }

// depthForm is a file made of one of the two fixtures by its boxes and by what
// it declares, and what a decode of it is: a picture, or the words of a refusal.
type depthForm struct {
	name string
	file func(t *testing.T) []byte
	// whole and half are the first 16 digits of the SHA-256 of the samples
	// opj_decompress 2.5.4 writes, at full size and with -r 1:
	//	opj_decompress -i FORM.jp2 -o whole.ppm
	//	opj_decompress -i FORM.jp2 -o half.ppm -r 1
	//	tail -c SAMPLES whole.ppm | shasum -a 256
	// SAMPLES being width by height by 3, and twice that of 16 bits.
	// TestThePaletteDepthPicturesAreOpenJPEGs runs them.
	whole, half string
	// opacity and halfOpacity are those of component 1 of the codestream, of a
	// form whose opacity it is.
	opacity, halfOpacity string
	// says is the refusal of a form no image.Image holds.
	says string
}

func (f depthFixture) with(edit ...func([]jp2Child) []jp2Child) func(*testing.T) []byte {
	return func(t *testing.T) []byte { return editJP2(t, readOracle(t, f.name+".jp2"), edits(edit...)) }
}

func (f depthFixture) declaring(c int, ssiz byte, edit ...func([]jp2Child) []jp2Child) func(*testing.T) []byte {
	return func(t *testing.T) []byte { return redeclared(t, f.with(edit...)(t), c, ssiz) }
}

func mapped(rows ...[3]int) func([]jp2Child) []jp2Child {
	return replacedBox("cmap", cmapBody(rows...))
}

var (
	col0, col1, col2 = [3]int{0, 1, 0}, [3]int{0, 1, 1}, [3]int{0, 1, 2}
	straightFourth   = withBox("cdef", cdefBody([3]uint16{0, 0, 1}, [3]uint16{1, 0, 2}, [3]uint16{2, 0, 3}, [3]uint16{3, 1, 0}))
)

const notAlike = "of different precisions as an image.Image "

var depthForms = []depthForm{
	{name: "an index of 3 bits and two unused components of 8", file: thinIndex.with(), whole: "71e10617dbc09c01", half: "b75105bd4986c622"},
	{name: "an index of 1 bit behind two unused components, unlike in depth, sign and grid", file: lastIndex.with(), whole: "f028ec3c944083ef", half: "15beff217d2e3cea"},
	{name: "an index of 8 bits behind an unused component of 3", whole: "5df2734022c0eaf0", half: "4ca8f3619e2f4278",
		file: thinIndex.with(replacedBox("pclr", columns8(256)), mapped([3]int{1, 1, 0}, [3]int{1, 1, 1}, [3]int{1, 1, 2}))},
	{name: "an index of 3 bits through columns of 16", file: thinIndex.with(replacedBox("pclr", columns16(8)), mapped(col0, col1, col2)), whole: "bcc74b9bcd9110c1", half: "84f9aeb89c454c4f"},
	{name: "an unused component that is signed", file: thinIndex.declaring(1, 0x87), whole: "71e10617dbc09c01", half: "b75105bd4986c622"},
	// opj_decompress 2.5.4 refuses it: "Invalid component index 3 (>= 3)", a
	// cdef of more channels than there are components. Each channel of the text
	// is 8 bits (I.5.3.5, I.5.3.6). Its colors are those of the first form, and
	// its opacity is component 1, which opj_decompress writes of the codestream
	// alone (-o c.pgx, c_1.pgx).
	{name: "an opacity that is a component of 8 bits", file: thinIndex.with(mapped(col0, col1, col2, [3]int{1, 0, 0}), straightFourth),
		whole: "71e10617dbc09c01", half: "b75105bd4986c622", opacity: "5f699ed9864f99e4", halfOpacity: "34ba579bdc661d2f"},

	{name: "a component of 3 bits behind columns of 8", file: thinIndex.with(mapped(col0, col1, [3]int{0, 0, 0})),
		says: "returning channels " + notAlike + "(channel 2 has 3 bits, channel 0 has 8)"},
	{name: "a component of 3 bits in front of columns of 8", file: thinIndex.with(mapped([3]int{0, 0, 0}, col1, col2)),
		says: "returning channels " + notAlike + "(channel 1 has 8 bits, channel 0 has 3)"},
	{name: "a component of 8 bits beside columns of 16", file: thinIndex.with(replacedBox("pclr", columns16(8)), mapped(col0, col1, [3]int{1, 0, 0})),
		says: "returning channels " + notAlike + "(channel 2 has 8 bits, channel 0 has 16)"},
	{name: "two components of unlike depths beside a column", file: thinIndex.declaring(2, 5, mapped(col0, [3]int{1, 0, 0}, [3]int{2, 0, 0})),
		says: "returning components " + notAlike + "(component 2 has 6 bits, component 1 has 8; DecodeFloat returns each as it is)"},
	{name: "a signed index", file: thinIndex.declaring(0, 0x82), says: "returning signed samples as an image.Image (component 0 is signed;"},
	{name: "a channel that is a signed component", file: thinIndex.declaring(1, 0x87, mapped(col0, col1, [3]int{1, 0, 0})),
		says: "returning signed samples as an image.Image (component 1 is signed;"},
	{name: "an unused component too deep to decode", file: thinIndex.declaring(2, 34),
		says: "decoding integer samples deeper than 31 bits (component 2 has 35 bits)"},
	{name: "no palette", file: thinIndex.with(withoutBox("pclr"), withoutBox("cmap")),
		says: "returning components " + notAlike + "(component 1 has 8 bits, component 0 has 3; DecodeFloat returns each as it is)"},
}

// TestAPaletteIndexNeedNotBeAsDeepAsTheOtherComponents puts each form through
// every reader that returns an image or its Config, strict and tolerant, by
// Config and by the program's default. A form is one picture, OpenJPEG's, in
// all of them, or one refusal.
func TestAPaletteIndexNeedNotBeAsDeepAsTheOtherComponents(t *testing.T) {
	std := func(b []byte) (image.Image, error) { m, _, err := image.Decode(bytes.NewReader(b)); return m, err }
	by := func(c Config) func([]byte) (image.Image, error) {
		return func(b []byte) (image.Image, error) {
			var report Report
			c.Report = &report
			img, err := DecodeConfig(bytes.NewReader(b), &c)
			if len(report.Tolerated) != 0 {
				err = fmt.Errorf("listed as tolerated: %v (%v)", report.Tolerated, err)
			}
			return img, err
		}
	}
	area := image.Rect(3, 2, 10, 9)
	readers := []struct {
		name string
		half bool
		area bool
		run  func([]byte) (image.Image, error)
	}{
		{name: "Decode", run: func(b []byte) (image.Image, error) { return Decode(bytes.NewReader(b)) }},
		{name: "image.Decode", run: std},
		{name: "image.Decode under a tolerant default", run: func(b []byte) (img image.Image, err error) {
			underTolerantDefault(func() { img, err = std(b) })
			return img, err
		}},
		{name: "DecodeConfigCost", run: func(b []byte) (image.Image, error) {
			img, _, err := DecodeConfigCost(bytes.NewReader(b), nil)
			return img, err
		}},
		{name: "strict", run: by(Config{Tolerance: Strict})},
		{name: "tolerant", run: by(Config{Tolerance: Tolerant})},
		{name: "MatchOpenJPEG", run: by(Config{MatchOpenJPEG: true})},
		{name: "reduced", half: true, run: by(Config{ReduceResolution: 1})},
		{name: "reduced, tolerant", half: true, run: by(Config{ReduceResolution: 1, Tolerance: Tolerant})},
		{name: "reduced, MatchOpenJPEG", half: true, run: by(Config{ReduceResolution: 1, MatchOpenJPEG: true})},
		{name: "an area", area: true, run: by(Config{DecodeArea: &area})},
		{name: "an area, tolerant", area: true, run: by(Config{DecodeArea: &area, Tolerance: Tolerant})},
		{name: "an area, MatchOpenJPEG", area: true, run: by(Config{DecodeArea: &area, MatchOpenJPEG: true})},
	}
	for _, f := range depthForms {
		t.Run(f.name, func(t *testing.T) {
			file := f.file(t)
			refused := func(reader string, err error) {
				if !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(fmt.Sprint(err), f.says) {
					t.Errorf("%s: %v; want a refusal that has %q", reader, err, f.says)
				}
			}
			var whole image.Image
			for _, r := range readers {
				img, err := r.run(file)
				if f.says != "" {
					refused(r.name, err)
					continue
				}
				if err != nil {
					t.Errorf("%s: %v", r.name, err)
					continue
				}
				rgb, alpha := raster(t, img)
				want, opacity := f.whole, f.opacity
				if r.half {
					want, opacity = f.half, f.halfOpacity
				}
				if r.area {
					// That part of the whole image, which is OpenJPEG's by now.
					// opj_decompress -d gives no area of HT code-blocks.
					cropped := whole.(interface {
						SubImage(image.Rectangle) image.Image
					}).SubImage(area)
					if img.Bounds() != image.Rect(0, 0, area.Dx(), area.Dy()) {
						t.Errorf("%s: decoded as %v", r.name, img.Bounds())
						continue
					}
					for i := 0; i < area.Dx()*area.Dy(); i++ {
						x, y := i%area.Dx(), i/area.Dx()
						if got, want := img.At(x, y), cropped.At(area.Min.X+x, area.Min.Y+y); got != want {
							t.Fatalf("%s: (%d,%d) is %v, and %v in the whole image", r.name, x, y, got, want)
						}
					}
					continue
				}
				if got := shortSum(rgb); got != want {
					t.Errorf("%s: the colors are %s, OpenJPEG's %s", r.name, got, want)
				}
				if got := shortSum(alpha); opacity != "" && got != opacity {
					t.Errorf("%s: the opacity is %s, OpenJPEG's component 1 %s", r.name, got, opacity)
				}
				if _, straight := img.(*image.NRGBA); straight != (opacity != "") {
					t.Errorf("%s: decoded as a %T", r.name, img)
				}
				if whole == nil {
					whole = img
				}
			}
			config := func() {
				c, _, err := image.DecodeConfig(bytes.NewReader(file))
				if f.says != "" {
					refused("image.DecodeConfig", err)
				} else if err != nil || whole == nil || c.ColorModel != whole.ColorModel() || image.Pt(c.Width, c.Height) != whole.Bounds().Size() {
					t.Errorf("image.DecodeConfig: %dx%d, %v; it is not the image's size and color model", c.Width, c.Height, err)
				}
				if m, err := DecodeMetadata(bytes.NewReader(file)); err != nil || m.NumComponents != 3 {
					t.Errorf("DecodeMetadata: %v, %v", m, err)
				}
			}
			config()
			underTolerantDefault(config)
		})
	}
}

// TestThePaletteDepthPicturesAreOpenJPEGs holds the two files to the commands of
// testdata/README, where OpenJPH is installed, and with
// J2K_WRITE_PALETTE_FIXTURES set writes them; and the samples of every form that
// is read to those of opj_decompress, where OpenJPEG is.
func TestThePaletteDepthPicturesAreOpenJPEGs(t *testing.T) {
	t.Run("the files", func(t *testing.T) {
		compress, err := exec.LookPath("ojph_compress")
		if err != nil {
			t.Skip("ojph_compress is not on PATH")
		}
		for _, f := range []depthFixture{thinIndex, lastIndex} {
			dir := t.TempDir()
			src, out := filepath.Join(dir, "in.yuv"), filepath.Join(dir, "out.j2c")
			if err := os.WriteFile(src, f.yuv(), 0o644); err != nil {
				t.Fatal(err)
			}
			args := append([]string{"-i", src, "-o", out}, strings.Fields(f.command())...)
			if text, err := exec.Command(compress, args...).CombinedOutput(); err != nil {
				t.Fatalf("ojph_compress %s: %v\n%s", f.command(), err, text)
			}
			cs, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if os.Getenv("J2K_WRITE_PALETTE_FIXTURES") != "" {
				if err := os.WriteFile(filepath.Join("testdata", "oracle", f.name+".jp2"), f.wrap(t, cs), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(f.wrap(t, cs), readOracle(t, f.name+".jp2")) {
				t.Errorf("%s: ojph_compress %s makes another file than the one kept", f.name, f.command())
			}
		}
	})
	t.Run("the pictures", func(t *testing.T) {
		decompress := openJPEG(t)
		// written returns the samples of the picture opj_decompress writes to
		// name of a file, or of the one it calls kept.
		written := func(file []byte, ext, name, kept string, samples int, options ...string) string {
			t.Helper()
			dir := t.TempDir()
			in := filepath.Join(dir, "in"+ext)
			if err := os.WriteFile(in, file, 0o644); err != nil {
				t.Fatal(err)
			}
			text, err := exec.Command(decompress, append([]string{"-i", in, "-o", filepath.Join(dir, name)}, options...)...).CombinedOutput()
			if err != nil {
				return string(text)
			}
			b, err := os.ReadFile(filepath.Join(dir, kept))
			if err != nil || len(b) < samples {
				t.Fatalf("%s: %d bytes for %d samples: %v", kept, len(b), samples, err)
			}
			return shortSum(b[len(b)-samples:])
		}
		for _, f := range depthForms {
			if f.says != "" {
				continue
			}
			file, colors := f.file(t), f.file(t)
			if f.opacity != "" {
				if text := written(file, ".jp2", "o.ppm", "o.ppm", 0); !strings.Contains(text, "Invalid component index 3 (>= 3)") {
					t.Errorf("%s: opj_decompress does not refuse it as it did: hold the whole form to it. It says %s", f.name, text)
				}
				colors = thinIndex.with()(t)
			}
			c, _, err := image.DecodeConfig(bytes.NewReader(file))
			if err != nil {
				t.Errorf("%s: %v", f.name, err)
				continue
			}
			size := 1
			if pclr, _ := headerBox(t, file, "pclr"); pclr[3] == 15 {
				size = 2
			}
			h := parseHeader(t, codestreamOf(t, file))
			half := reducedExtent(int(h.ImageXOffset), int(h.ImageWidth), 1) * reducedExtent(int(h.ImageYOffset), int(h.ImageHeight), 1)
			for _, p := range []struct {
				want, opacity string
				pixels        int
				options       []string
			}{{f.whole, f.opacity, c.Width * c.Height, nil}, {f.half, f.halfOpacity, half, []string{"-r", "1"}}} {
				if got := written(colors, ".jp2", "o.ppm", "o.ppm", p.pixels*3*size, p.options...); got != p.want {
					t.Errorf("%s %v: opj_decompress writes %s, and %s is kept", f.name, p.options, got, p.want)
				}
				if p.opacity == "" {
					continue
				}
				if got := written(codestreamOf(t, file), ".j2k", "o.pgx", "o_1.pgx", p.pixels, p.options...); got != p.opacity {
					t.Errorf("%s %v: opj_decompress writes component 1 as %s, and %s is kept", f.name, p.options, got, p.opacity)
				}
			}
		}
	})
}
