package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// Components quantized differently (ISO/IEC 15444-1 A.6.5), held to what the
// reference decoders return.
//
// OpenJPH writes a QCC of its own accord, for components of different depths
// and with -qfactor. With -qstep those QCCs all say what the QCD says, and
// opj_compress writes none, so such files are given theirs here: a QCC, or a QCD or QCC in a tile-part header, that says other step
// sizes than the coefficients were quantized with. That is a valid codestream
// of another image, and the reference decodes it.

// quantFixture is a file of testdata/oracle, the commands that make it and what
// is done to it after, and the decoder it is held to.
type quantFixture struct {
	name string // of the codestream; NAME.ref.raw and NAME.r1.raw are the reference's planes
	// source is the samples of each component, in the layout the encoder reads.
	source func() []byte
	input  string // the source's file name, which says its format to the encoder
	encode []string
	edit   func(t *testing.T, cs []byte) []byte

	// ref is the decoder. apart asks opj_decompress for one component at a
	// time: given three of which the second is subsampled, it takes them for
	// sYCC and writes RGB.
	ref   string
	apart bool

	like     bool // every component on the grid at one depth: every reader reads it
	signed   bool
	lossless bool
	atMost   int // the largest difference allowed from the reference
}

// quantPlane is a component of w by h samples: a slope, a texture and an edge.
func quantPlane(w, h, depth, seed int) []int {
	p := make([]int, w*h)
	top := 1<<depth - 1
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := top * (x*(3+seed) + y*(5-seed)) / (3*w + 5*h + seed*w)
			v += (x*x*7 + y*13*(seed+1) + x*y) % (top/6 + 1)
			if x > w/2 && y > h/3 {
				v = top - v
			}
			p[y*w+x] = min(max(v, 0), top)
		}
	}
	return p
}

// quantRGB is a binary PPM of three such components.
func quantRGB(w, h, depth int) []byte {
	out := []byte(fmt.Sprintf("P6\n%d %d\n%d\n", w, h, 1<<depth-1))
	var c [3][]int
	for i := range c {
		c[i] = quantPlane(w, h, depth, i)
	}
	for i := range c[0] {
		for _, p := range c {
			if depth > 8 {
				out = append(out, byte(p[i]>>8))
			}
			out = append(out, byte(p[i]))
		}
	}
	return out
}

// quantYUV is the planes one after the other, a sample deeper than eight bits
// in two bytes with the low one first: what ojph_compress reads as .yuv.
func quantYUV(size [][2]int, depth []int) []byte {
	var out []byte
	for c, s := range size {
		for _, v := range quantPlane(s[0], s[1], depth[c], c) {
			out = append(out, byte(v))
			if depth[c] > 8 {
				out = append(out, byte(v>>8))
			}
		}
	}
	return out
}

// otherSteps is a QCD body with other step sizes and the same bit-planes: each
// exponent is down by one, which doubles the step (Equation E-3), and there is
// a guard bit more (Equation E-2). flip changes the mantissas as well.
func otherSteps(body []byte, flip uint16) []byte {
	out := append([]byte(nil), body...)
	out[0] += 1 << 5
	for i := 1; i+1 < len(out); i += 2 {
		v := binary.BigEndian.Uint16(out[i:])
		binary.BigEndian.PutUint16(out[i:], (v-1<<11)^flip)
	}
	return out
}

// derivedBody is a scalar expounded QCD body cut down to a scalar derived one: the
// guard bits, style 1, and the step size of LL (Table A.28).
func derivedBody(body []byte) []byte { return []byte{body[0]&0xE0 | 1, body[1], body[2]} }

// derived is a codestream with its QCD cut down so.
func derived(t *testing.T, cs []byte) []byte {
	t.Helper()
	q := qcdBody(t, cs)
	if q[0]&0x1F != codestream.QuantizationScalarExpounded {
		t.Fatal("the QCD is not scalar expounded")
	}
	pos, n := mainSegment(t, cs, codestream.QCD)
	return splice(cs, pos, n, segment(codestream.QCD, derivedBody(q)...))
}

var quantFixtures = []quantFixture{
	// The components differ in everything a component may: 61x37 samples of
	// the grid at (5,3), 1x1, 2x1 and 1x3 of it to a sample, 8, 12 and 10
	// bits, and tiles of 11x7. OpenJPH writes a QCC for each of the last two,
	// which are the QCD again over the irreversible wavelet: others are put in
	// their place.
	{
		name:   "quant-unlike-97.j2c",
		source: unlikeSource, input: "unlike.yuv",
		encode: unlikeCommand("-reversible", "false", "-qstep", "0.01"),
		edit: func(t *testing.T, cs []byte) []byte {
			q := qcdBody(t, cs)
			for i := 0; i < 2; i++ {
				pos, n := mainSegment(t, cs, codestream.QCC)
				cs = splice(cs, pos, n, nil)
			}
			return inMainHeader(t, inMainHeader(t, cs, qccFor(1, otherSteps(q, 0x155)...)), qccFor(2, otherSteps(otherSteps(q, 0), 0x2AA)...))
		},
		ref: "opj_decompress", apart: true, atMost: 1,
	},
	{
		name:   "quant-unlike-53.j2c",
		source: unlikeSource, input: "unlike.yuv",
		encode: unlikeCommand("-reversible", "true"),
		ref:    "opj_decompress", apart: true, lossless: true,
	},
	// The color transform over components quantized differently: what -qfactor
	// writes. Held to OpenJPH.
	{
		name:   "quant-ict-ht.j2c",
		source: func() []byte { return quantRGB(45, 31, 8) }, input: "rgb.ppm",
		encode: []string{"ojph_compress", "-i", "rgb.ppm", "-o", "OUT", "-reversible", "false", "-colour_trans", "true",
			"-qfactor", "60", "-num_decomps", "3", "-tile_size", "{19,17}"},
		ref: "ojph_expand", like: true, atMost: 1,
	},
	// The four places a quantization is said in, one tile for each that can be
	// in force for a component: tile 0 has the main header's QCD and QCC, tile
	// 1 a QCC over them, tile 2 a QCD, which comes before the main header's
	// QCC as well, and tile 3 a QCD and a QCC.
	{
		name:   "quant-tiles.j2k",
		source: func() []byte { return quantRGB(40, 36, 8) }, input: "rgb.ppm",
		encode: []string{"opj_compress", "-i", "rgb.ppm", "-o", "OUT", "-I", "-r", "4", "-n", "3", "-t", "20,18"},
		edit: func(t *testing.T, cs []byte) []byte {
			q := qcdBody(t, cs)
			one, two, three := otherSteps(q, 0), otherSteps(q, 0x3FF), otherSteps(otherSteps(q, 0), 0x155)
			qcd := func(body []byte) []byte { return segment(codestream.QCD, body...) }
			cs = inMainHeader(t, cs, qccFor(1, one...))
			cs = inTilePartHeader(t, cs, 1, qccFor(1, two...))
			cs = inTilePartHeader(t, cs, 2, qcd(three))
			cs = inTilePartHeader(t, cs, 3, qcd(two))
			return inTilePartHeader(t, cs, 3, qccFor(2, three...))
		},
		ref: "opj_decompress", like: true, atMost: 1,
	},
	// Signed samples, which DecodeInt16 reads and Decode does not.
	{
		name: "quant-signed.j2k",
		source: func() []byte {
			var out []byte
			for c := 0; c < 3; c++ {
				for _, v := range quantPlane(33, 29, 12, c) {
					out = binary.BigEndian.AppendUint16(out, uint16(v-2048))
				}
			}
			return out
		}, input: "signed.raw",
		encode: []string{"opj_compress", "-i", "signed.raw", "-o", "OUT", "-F", "33,29,3,12,s", "-I", "-r", "6", "-n", "3", "-mct", "0"},
		edit: func(t *testing.T, cs []byte) []byte {
			q := qcdBody(t, cs)
			return inMainHeader(t, inMainHeader(t, cs, qccFor(0, otherSteps(q, 0x2AA)...)), qccFor(2, otherSteps(q, 0)...))
		},
		ref: "opj_decompress", like: true, signed: true, atMost: 1,
	},
	// Scalar derived (Table A.28): the exponent and mantissa of LL alone, and
	// those of every other subband from them (Equation E-5). In the QCD, with
	// the other two styles in the QCCs.
	{
		name:   "quant-derived-97.j2k",
		source: func() []byte { return quantRGB(47, 38, 8) }, input: "rgb.ppm",
		encode: []string{"opj_compress", "-i", "rgb.ppm", "-o", "OUT", "-I", "-r", "5", "-n", "4", "-t", "31,29"},
		edit: func(t *testing.T, cs []byte) []byte {
			q := qcdBody(t, cs)
			exponents := []byte{q[0] &^ 0x1F}
			for i := 1; i < len(q); i += 2 {
				exponents = append(exponents, q[i]&0xF8) // the exponent alone, at the top of a byte (Table A.29)
			}
			cs = derived(t, cs)
			return inMainHeader(t, inMainHeader(t, cs, qccFor(1, exponents...)), qccFor(2, q...))
		},
		ref: "opj_decompress", like: true, atMost: 1,
	},
	// The same in a QCC, and in a tile's QCD, of a file from the HT coder.
	{
		name:   "quant-derived-ht.j2c",
		source: func() []byte { return quantRGB(45, 31, 8) }, input: "rgb.ppm",
		encode: []string{"ojph_compress", "-i", "rgb.ppm", "-o", "OUT", "-reversible", "false", "-colour_trans", "true",
			"-qstep", "0.02", "-num_decomps", "3", "-tile_size", "{23,31}"},
		edit: func(t *testing.T, cs []byte) []byte {
			d := derivedBody(qcdBody(t, cs))
			return inTilePartHeader(t, inMainHeader(t, cs, qccFor(2, d...)), 1, segment(codestream.QCD, d...))
		},
		ref: "opj_decompress", like: true, atMost: 1,
	},
	// Over the reversible wavelet, which has no step: the exponents say how
	// many bit-planes a subband has (Equation E-2), and nothing else.
	{
		name:   "quant-derived-53.j2k",
		source: func() []byte { return quantRGB(40, 36, 8) }, input: "rgb.ppm",
		encode: []string{"opj_compress", "-i", "rgb.ppm", "-o", "OUT", "-n", "3"},
		edit: func(t *testing.T, cs []byte) []byte {
			q := qcdBody(t, cs)
			return inMainHeader(t, cs, qccFor(1, q[0]|1, q[1], 0x55))
		},
		ref: "opj_decompress", like: true, lossless: true,
	},
	quantReservedBits,
}

// quantReservedBits is a file in which each byte of style 0 has bits set that
// T.800 leaves unassigned (Table A.29): in the main header's QCD and QCC, in a QCD
// of tile 1 and in a QCC of tile 2. It is over the 9-7 wavelet, where they were
// taken for the top of a mantissa and scaled the step.
var quantReservedBits = quantFixture{
	name:   "quant-reserved-bits.j2k",
	source: func() []byte { return quantRGB(40, 36, 12) }, input: "rgb.ppm",
	encode: []string{"opj_compress", "-i", "rgb.ppm", "-o", "OUT", "-I", "-n", "3", "-t", "20,18"},
	edit: func(t *testing.T, cs []byte) []byte {
		pos, n := mainSegment(t, cs, codestream.QCD)
		q := qcdBody(t, cs)
		// The QCD as style 0, its exponents down by less and a guard bit more
		// for each (Equation E-2), and bits in the low three of every one.
		none := func(less, low byte) []byte {
			out := []byte{q[0]&0xE0 + less<<5}
			for i := 1; i < len(q); i += 2 {
				out = append(out, q[i]&0xF8-less<<3|low)
			}
			return out
		}
		cs = splice(cs, pos, n, segment(codestream.QCD, none(0, 7)...))
		cs = inMainHeader(t, cs, qccFor(1, none(1, 5)...))
		cs = inTilePartHeader(t, cs, 1, segment(codestream.QCD, none(1, 3)...))
		return inTilePartHeader(t, cs, 2, qccFor(2, none(2, 6)...))
	},
	ref: "opj_decompress", like: true, atMost: 1,
}

func unlikeSource() []byte {
	// ojph_compress reads ceil(61/2) = 31 columns of the second component. It has
	// 30, ceil(66/2)-ceil(5/2), so a line of the image is not a line of the file.
	return quantYUV([][2]int{{61, 37}, {31, 37}, {61, 13}}, []int{8, 12, 10})
}

func unlikeCommand(more ...string) []string {
	return append([]string{"ojph_compress", "-i", "unlike.yuv", "-o", "OUT", "-dims", "{61,37}", "-num_comps", "3",
		"-signed", "false", "-bit_depth", "8,12,10", "-downsamp", "{1,1},{2,1},{1,3}", "-image_offset", "{5,3}",
		"-tile_offset", "{2,1}", "-tile_size", "{11,7}", "-num_decomps", "2", "-prog_order", "CPRL"}, more...)
}

// quantTool is the path of a reference tool, or a skip where there is none.
func quantTool(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not on PATH", name)
	}
	return path
}

func runQuantTool(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(quantTool(t, args[0]), args[1:]...)
	cmd.Dir = dir
	if text, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, text)
	}
}

// make runs the fixture's command and makes its edit.
func (f quantFixture) make(t *testing.T) []byte {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, f.input), f.source(), 0o644); err != nil {
		t.Fatal(err)
	}
	args := append([]string(nil), f.encode...)
	for i, a := range args {
		if a == "OUT" {
			args[i] = f.name
		}
	}
	runQuantTool(t, dir, args...)
	cs, err := os.ReadFile(filepath.Join(dir, f.name))
	if err != nil {
		t.Fatal(err)
	}
	if f.edit != nil {
		cs = f.edit(t, cs)
	}
	return cs
}

// reference is what the fixture's decoder returns for cs, reduce levels down:
// each component's own samples.
func (f quantFixture) reference(t *testing.T, cs []byte, reduce int) [][]int32 {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, f.name), cs, 0o644); err != nil {
		t.Fatal(err)
	}
	level := strconv.Itoa(reduce)
	if f.ref == "ojph_expand" {
		runQuantTool(t, dir, "ojph_expand", "-i", f.name, "-o", "out.ppm", "-skip_res", level)
		w, h, chans, _, samples := readOracleRaster(t, filepath.Join(dir, "out.ppm"))
		out := make([][]int32, chans)
		for i, v := range samples[:w*h*chans] {
			out[i%chans] = append(out[i%chans], int32(v))
		}
		return out
	}
	const comps = 3
	var out [][]int32
	if !f.apart {
		runQuantTool(t, dir, "opj_decompress", "-i", f.name, "-o", "out.pgx", "-r", level)
	}
	for c := 0; c < comps; c++ {
		name := fmt.Sprintf("out_%d.pgx", c)
		if f.apart {
			runQuantTool(t, dir, "opj_decompress", "-i", f.name, "-o", "one.pgx", "-r", level, "-c", strconv.Itoa(c))
			name = "one_0.pgx"
		}
		p, _, _, err := readPGX(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

// quantPlanes reads the checked-in planes of a reference: the samples of each
// component one after the other, two bytes each with the high one first.
func quantPlanes(t *testing.T, name string, sizes []int, signed bool) [][]int32 {
	t.Helper()
	raw := readOracle(t, name)
	var out [][]int32
	for _, n := range sizes {
		if len(raw) < 2*n {
			t.Fatalf("%s is short", name)
		}
		p := make([]int32, n)
		for i := range p {
			v := binary.BigEndian.Uint16(raw[2*i:])
			if p[i] = int32(v); signed {
				p[i] = int32(int16(v))
			}
		}
		out, raw = append(out, p), raw[2*n:]
	}
	if len(raw) != 0 {
		t.Fatalf("%s has %d bytes more than the components have samples", name, len(raw))
	}
	return out
}

// ownPlanes decodes cs to each component's own samples, reduce levels down.
func ownPlanes(t *testing.T, cs []byte, reduce int) [][]int32 {
	t.Helper()
	img, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{ReduceResolution: reduce})
	if err != nil {
		t.Fatal(err)
	}
	h := parseHeader(t, cs)
	out := make([][]int32, len(img.Components))
	down := func(v uint32, sub uint8) int { return codestream.CeilShift(ceilDivInt(int(v), int(sub)), reduce) }
	x0, y0 := codestream.CeilShift(int(h.ImageXOffset), reduce), codestream.CeilShift(int(h.ImageYOffset), reduce)
	for c, plane := range img.Components {
		ci := h.ComponentInfo[c]
		dx, dy := int(ci.SubsamplingX), int(ci.SubsamplingY)
		for y := down(h.ImageYOffset, ci.SubsamplingY); y < down(h.ImageHeight, ci.SubsamplingY); y++ {
			for x := down(h.ImageXOffset, ci.SubsamplingX); x < down(h.ImageWidth, ci.SubsamplingX); x++ {
				// The first place inside the image that the sample covers.
				px, py := max(x*dx-x0, 0), max(y*dy-y0, 0)
				if px >= img.Width || py >= img.Height {
					// A reduced image can end before the last sample's place.
					out[c] = append(out[c], outsideReduced)
					continue
				}
				out[c] = append(out[c], int32(plane[py*img.Width+px]))
			}
		}
	}
	return out
}

// outsideReduced stands for a sample ownPlanes has no place to read from.
const outsideReduced = -1 << 30

// holdTo compares planes with a reference's.
func holdTo(t *testing.T, what string, got, want [][]int32, atMost int) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d components, the reference has %d", what, len(got), len(want))
	}
	for c := range want {
		if len(got[c]) != len(want[c]) {
			t.Fatalf("%s: component %d has %d samples, the reference has %d", what, c, len(got[c]), len(want[c]))
		}
		differ, most, compared := 0, 0, 0
		for i, v := range want[c] {
			if got[c][i] == outsideReduced {
				continue
			}
			compared++
			if d := int(got[c][i] - v); d != 0 {
				differ++
				most = max(most, d, -d)
			}
		}
		t.Logf("%s: component %d: %d of %d samples differ, by at most %d", what, c, differ, compared, most)
		// What is left is the rounding of single against double precision, so
		// few samples have it.
		if most > atMost || differ > compared/20 || compared < len(want[c])*3/4 {
			t.Errorf("%s: component %d: %d of %d samples differ from the reference, by at most %d", what, c, differ, compared, most)
		}
	}
}

func sizesOf(planes [][]int32) []int {
	var n []int
	for _, p := range planes {
		n = append(n, len(p))
	}
	return n
}

// TestComponentsQuantizedDifferentlyAreTheReferencesSamples decodes each file
// whole and a level down, by its samples.
func TestComponentsQuantizedDifferentlyAreTheReferencesSamples(t *testing.T) {
	for _, f := range quantFixtures {
		t.Run(f.name, func(t *testing.T) {
			cs := readOracle(t, f.name)
			// A QCC can say what the QCD says, and then the file shows nothing.
			h := parseHeader(t, cs)
			first, apart := h.QuantizationFor(0), false
			for c := 1; c < int(h.NumComponents); c++ {
				apart = apart || !reflect.DeepEqual(h.QuantizationFor(c), first)
			}
			if !apart {
				t.Fatal("the main header quantizes every component alike")
			}
			for reduce, ref := range []string{".ref.raw", ".r1.raw"} {
				got := ownPlanes(t, cs, reduce)
				holdTo(t, fmt.Sprintf("%d levels down", reduce), got, quantPlanes(t, f.name+ref, sizesOf(got), f.signed), f.atMost)
			}
		})
	}
}

// TestEveryReaderAppliesTheQuantizationOfTheComponent puts the same bytes
// through every reader. DecodeFloat is held to the reference above, and the
// others to it.
func TestEveryReaderAppliesTheQuantizationOfTheComponent(t *testing.T) {
	for _, f := range quantFixtures {
		t.Run(f.name, func(t *testing.T) {
			cs := readOracle(t, f.name)
			whole := planes(t, cs)
			w, h := whole.Width, whole.Height
			m, err := DecodeMetadata(bytes.NewReader(cs))
			if err != nil || m.Width != w || m.Height != h || m.NumComponents != len(whole.Components) {
				t.Errorf("DecodeMetadata: %+v, %v", m, err)
			}
			if c, _, err := image.DecodeConfig(bytes.NewReader(cs)); f.like && !f.signed && (err != nil || c.Width != w || c.Height != h) {
				t.Errorf("image.DecodeConfig: %+v, %v", c, err)
			}
			for _, e := range layoutEntryPoints {
				if err := e.run(cs); err != nil {
					t.Errorf("%s: %v", e.name, err)
				}
			}

			area := image.Rect(7, 5, 29, 23)
			part, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
			if err != nil {
				t.Fatal(err)
			}
			for c, p := range part.Components {
				for i, v := range p {
					x, y := area.Min.X+i%part.Width, area.Min.Y+i/part.Width
					if want := whole.Components[c][y*w+x]; v != want {
						t.Fatalf("component %d of an area at (%d,%d): %v, the whole image has %v", c, x, y, v, want)
					}
				}
			}
			if !f.like {
				return
			}
			if err := progressiveMatches(cs); err != nil {
				t.Errorf("progressive decoder: %v", err)
			}
			if f.signed {
				got, err := DecodeInt16(bytes.NewReader(cs))
				if err != nil {
					t.Fatal(err)
				}
				for c, p := range got.Components {
					for i, v := range p {
						if float32(v) != whole.Components[c][i] {
							t.Fatalf("DecodeInt16: component %d, sample %d: %d against %v", c, i, v, whole.Components[c][i])
						}
					}
				}
				return
			}
			for _, e := range sampleEntryPoints {
				if err := e.run(cs); err != nil {
					t.Errorf("%s: %v", e.name, err)
				}
			}
			img, err := Decode(bytes.NewReader(cs))
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < w*h; i++ {
				r, g, b, _ := img.At(img.Bounds().Min.X+i%w, img.Bounds().Min.Y+i/w).RGBA()
				down := 16 - m.BitsPerComponent[0]
				got := [3]float32{float32(r >> down), float32(g >> down), float32(b >> down)}
				if want := [3]float32{whole.Components[0][i], whole.Components[1][i], whole.Components[2][i]}; got != want {
					t.Fatalf("Decode: sample %d is %v, DecodeFloat has %v", i, got, want)
				}
			}
		})
	}
}

// TestTheQuantFixturesAreWhatTheirCommandsMake makes each file again where the
// tools are on PATH, and holds this decoder to the reference's own decode of it.
// A lossless file is the same bytes; the coefficients of the others are floating
// point, which a platform may round its own way. With J2K_WRITE_QUANT_FIXTURES
// set it writes them, and the planes of the reference beside each.
func TestTheQuantFixturesAreWhatTheirCommandsMake(t *testing.T) {
	for _, f := range quantFixtures {
		t.Run(f.name, func(t *testing.T) {
			cs := f.make(t)
			path := filepath.Join("testdata", "oracle", f.name)
			write := os.Getenv("J2K_WRITE_QUANT_FIXTURES") != ""
			if write {
				if err := os.WriteFile(path, cs, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for reduce, suffix := range []string{".ref.raw", ".r1.raw"} {
				ref := f.reference(t, cs, reduce)
				if write {
					var raw []byte
					for _, p := range ref {
						for _, v := range p {
							raw = binary.BigEndian.AppendUint16(raw, uint16(v))
						}
					}
					if err := os.WriteFile(path+suffix, raw, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				holdTo(t, fmt.Sprintf("%d levels down", reduce), ownPlanes(t, cs, reduce), ref, f.atMost)
				if f.lossless && reduce == 0 {
					if got := quantPlanes(t, f.name+suffix, sizesOf(ref), f.signed); !reflect.DeepEqual(got, ref) {
						t.Error("the checked-in planes are not what the reference returns")
					}
				}
			}
			if f.lossless && !bytes.Equal(cs, readOracle(t, f.name)) {
				t.Error("the command makes another file than the one checked in")
			}
		})
	}
}

// TestADerivedExponentBelowZeroIsRefusedByName: Equation E-5 gives the exponent
// of a subband as a difference, and T.800 states no least value for it. The
// header is a valid one, so every reader refuses it as unsupported. In a tile-part
// header it is not seen by a reader of the main header.
func TestADerivedExponentBelowZeroIsRefusedByName(t *testing.T) {
	const base = "quant-derived-97.j2k"
	low := []byte{7<<5 | codestream.QuantizationScalarDerived, 0, 0} // 7 guard bits, and 0 for LL
	// 1 guard bit, so that Equation E-2 gives the last subbands fewer than no
	// bit-planes: the same verdict.
	few := []byte{1<<5 | codestream.QuantizationScalarDerived, 0, 0}
	const want = "scalar derived quantization with an exponent below 0 ("
	testExtCases(t, []extCase{
		{"QCD", base, func(t *testing.T, cs []byte) []byte {
			pos, n := mainSegment(t, cs, codestream.QCD)
			return splice(cs, pos, n, segment(codestream.QCD, low...))
		}, want + "QCD: 0 for LL", false, true},
		{"QCC", base, addMain(codestream.QCC, append([]byte{0}, low...)...), want + "QCC component 0: 0 for LL", false, true},
		{"tile QCD", base, addTile(codestream.QCD, low...), want + "QCD: 0 for LL", true, false},
		{"tile QCC", base, addTile(codestream.QCC, append([]byte{0}, low...)...), want + "QCC component 0: 0 for LL", true, false},
		{"QCC, M_b below 0", base, addMain(codestream.QCC, append([]byte{0}, few...)...), want + "QCC component 0: 0 for LL", false, true},
		{"tile QCD, M_b below 0", base, addTile(codestream.QCD, few...), want + "QCD: 0 for LL", true, false},
	})
}

// TestBitsThatAreAssignedToNothingAreIgnored sets the bits that ISO/IEC 15444-1
// leaves unassigned in a COD, a COC, a QCD and a QCC, in the main header and in a
// tile-part header. "The decoder shall ignore these bits" (A.1.3): every reader
// does with the file what it does with it as it was, and returns its samples.
//
// Of the bits of a code-block's width and height (Table A.18) no reference is a
// witness: opj_decompress and ojph_expand refuse a file with one set.
func TestBitsThatAreAssignedToNothingAreIgnored(t *testing.T) {
	// set is a body with bits set in the bytes from one place to another.
	set := func(body []byte, from, to int, bits byte) []byte {
		out := append([]byte(nil), body...)
		for i := from; i < to; i++ {
			out[i] |= bits
		}
		return out
	}
	replaced := func(m codestream.Marker, from, to int, bits byte) extEdit {
		return func(t *testing.T, cs []byte) []byte {
			pos, n := mainSegment(t, cs, m)
			if to < 0 {
				return splice(cs, pos, n, segment(m, set(cs[pos+4:pos+n], from, n-4, bits)...))
			}
			return splice(cs, pos, n, segment(m, set(cs[pos+4:pos+n], from, to, bits)...))
		}
	}
	// with is the file with a segment more, as it should be and with the bits.
	type pair struct{ plain, bits extEdit }
	with := func(tile bool, seg func(cod, qcd []byte) []byte, from, to int, bits byte) pair {
		put := func(change bool) extEdit {
			return func(t *testing.T, cs []byte) []byte {
				pos, n := mainSegment(t, cs, codestream.COD)
				s := seg(cs[pos+4:pos+n], qcdBody(t, cs))
				if change {
					end := to
					if end < 0 {
						end = len(s)
					}
					s = set(s, from, end, bits)
				}
				if tile {
					return inTilePartHeader(t, cs, 0, s)
				}
				return inMainHeader(t, cs, s)
			}
		}
		return pair{put(false), put(true)}
	}
	coc := func(cod, _ []byte) []byte { return cocFor(1, cod[0]&1, append([]byte(nil), cod[5:]...)...) }
	cod := func(cod, _ []byte) []byte { return segment(codestream.COD, cod...) }
	qcd := func(_, q []byte) []byte { return segment(codestream.QCD, q...) }
	qcc := func(_, q []byte) []byte { return qccFor(1, q...) }
	for _, base := range []string{"depth5-rgb.j2k", "quant-reserved-bits.j2k"} {
		for _, c := range []struct {
			name string
			pair
		}{
			{"COD, width and height of a code-block", pair{csEdits(), replaced(codestream.COD, 6, 8, 0xF0)}},
			{"COC, width and height of a code-block", with(false, coc, 4+1+1+1, 4+1+1+3, 0xF0)},
			{"tile COD, width and height of a code-block", with(true, cod, 4+6, 4+8, 0xF0)},
			{"tile COC, width and height of a code-block", with(true, coc, 4+1+1+1, 4+1+1+3, 0xF0)},
			{"QCD, exponents without a mantissa", pair{
				func(t *testing.T, cs []byte) []byte { return lowBitsOff(t, cs) }, replaced(codestream.QCD, 1, -1, 7)}},
			{"QCC, exponents without a mantissa", with(false, qcc, 4+1+1, -1, 7)},
			{"tile QCD, exponents without a mantissa", with(true, qcd, 4+1, -1, 7)},
			{"tile QCC, exponents without a mantissa", with(true, qcc, 4+1+1, -1, 7)},
		} {
			t.Run(base+"/"+c.name, func(t *testing.T) {
				cs := lowBitsOff(t, oracleFile(t, base))
				plain, bits := c.plain(t, cs), c.bits(t, cs)
				if bytes.Equal(plain, bits) || len(plain) != len(bits) {
					t.Fatal("the bits are not all that is changed")
				}
				if got, want := planes(t, bits), planes(t, plain); !reflect.DeepEqual(got.Components, want.Components) {
					t.Error("DecodeFloat: other samples than with the bits clear")
				}
				got, err := Decode(bytes.NewReader(bits))
				if want, werr := Decode(bytes.NewReader(plain)); err != nil || werr != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("Decode: another image than with the bits clear (%v, %v)", err, werr)
				}
				gm, gerr := DecodeMetadata(bytes.NewReader(bits))
				if wm, werr := DecodeMetadata(bytes.NewReader(plain)); gerr != nil || werr != nil || !reflect.DeepEqual(gm, wm) {
					t.Errorf("DecodeMetadata: %+v, %v; with the bits clear %+v, %v", gm, gerr, wm, werr)
				}
				if _, _, err := image.DecodeConfig(bytes.NewReader(bits)); err != nil {
					t.Errorf("image.DecodeConfig: %v", err)
				}
				gi, gerr := BuildPacketIndex(bits)
				if wi, werr := BuildPacketIndex(plain); gerr != nil || werr != nil || !reflect.DeepEqual(gi.entries, wi.entries) {
					t.Errorf("BuildPacketIndex: other packets than with the bits clear (%v, %v)", gerr, werr)
				}
				for _, e := range append(append([]entryPoint(nil), sampleEntryPoints...), layoutEntryPoints...) {
					if err := e.run(bits); err != nil {
						t.Errorf("%s: %v", e.name, err)
					}
				}
			})
		}
	}
}

// lowBitsOff is a codestream with the unassigned bits of its main QCD clear.
func lowBitsOff(t *testing.T, cs []byte) []byte {
	t.Helper()
	pos, n := mainSegment(t, cs, codestream.QCD)
	q := qcdBody(t, cs)
	if q[0]&0x1F != codestream.QuantizationNone {
		t.Fatal("the QCD has mantissas")
	}
	for i := 1; i < len(q); i++ {
		q[i] &= 0xF8
	}
	return splice(cs, pos, n, segment(codestream.QCD, q...))
}
