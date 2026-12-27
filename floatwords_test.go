package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"math"
	"math/rand"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// Decodes of floating-point files that are not exact. What each sample has to
// be is worked out here from the source, or is OpenJPEG's decode of the same
// words as 16-bit integers. No reference decodes these files as floats and gets
// them right: OpenJPH keeps the low bits of a word that does not fit, as this
// package did, and OpenJPEG does not read the NLT marker segment.

// halfWord is a half's bit pattern as the integer the codestream holds: type 3
// of ISO/IEC 15444-2, a negative pattern with its magnitude bits turned, which
// puts the integers in the order of the values. wordHalf is its inverse, and
// floatWord and wordFloat are the same at 32 bits.
func halfWord(h uint16) int64 {
	if h&0x8000 != 0 {
		return int64(int16(h ^ 0x7FFF))
	}
	return int64(h)
}

func wordHalf(v int64) uint16 {
	if v < 0 {
		return uint16(v) ^ 0x7FFF
	}
	return uint16(v)
}

func floatWord(f float32) int64 {
	b := math.Float32bits(f)
	if b&0x80000000 != 0 {
		return int64(int32(b ^ 0x7FFFFFFF))
	}
	return int64(b)
}

func wordFloat(v int64) float32 {
	if v < 0 {
		return math.Float32frombits(uint32(v) ^ 0x7FFFFFFF)
	}
	return math.Float32frombits(uint32(v))
}

// The words of the largest finite values: 0x7BFF, 65504, and 0x7F7FFFFF. Those
// of their negatives are one further from zero.
const (
	mostHalf  = int64(0x7BFF)
	mostFloat = int64(0x7F7FFFFF)
)

func finiteWord(v, most int64) int64 { return max(min(v, most), -most-1) }

func isFiniteFloat(f float32) bool   { return !math.IsInf(float64(f), 0) && !math.IsNaN(float64(f)) }
func signed16(b []byte, i int) int64 { return int64(int16(binary.LittleEndian.Uint16(b[2*i:]))) }

// lowpass53 takes a plane one level down: the lowpass half of the reversible
// 5/3 analysis (ISO/IEC 15444-1 F.4.8.1), columns and then rows, in 64 bits.
func lowpass53(p []int64, w, h int) ([]int64, int, int) {
	line := func(x []int64) []int64 {
		n := len(x)
		if n == 1 {
			return x
		}
		at := func(i int) int64 { // whole-sample symmetric extension (F.3.7)
			if i < 0 {
				i = -i
			}
			if i >= n {
				i = 2*(n-1) - i
			}
			return x[i]
		}
		high := func(k int) int64 { return at(2*k+1) - (at(2*k)+at(2*k+2))>>1 }
		out := make([]int64, (n+1)/2)
		for k := range out {
			out[k] = x[2*k] + (high(k-1)+high(k)+2)>>2
		}
		return out
	}
	nw, nh := (w+1)/2, (h+1)/2
	mid := make([]int64, w*nh)
	for x := 0; x < w; x++ {
		col := make([]int64, h)
		for y := range col {
			col[y] = p[y*w+x]
		}
		for y, v := range line(col) {
			mid[y*w+x] = v
		}
	}
	out := make([]int64, 0, nw*nh)
	for y := 0; y < nh; y++ {
		out = append(out, line(mid[y*w:(y+1)*w])...)
	}
	return out, nw, nh
}

func encodeHalfFile(t *testing.T, w, h int, planes [][]uint16, o Options) []byte {
	t.Helper()
	o.Format = FormatJ2K
	var buf bytes.Buffer
	if err := EncodeHalf(&buf, &HalfImage{Width: w, Height: h, Components: planes}, &o); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeFloatFile(t *testing.T, w, h int, planes [][]float32, o Options) []byte {
	t.Helper()
	o.Format = FormatJ2K
	var buf bytes.Buffer
	if err := EncodeFloat(&buf, &FloatImage{Width: w, Height: h, Components: planes}, &o); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// halves decodes a half file through both entry points that take one, requires
// them to agree, and returns the patterns.
func halves(t *testing.T, name string, cs []byte, cfg *Config) *HalfImage {
	t.Helper()
	h, err := DecodeHalfConfig(bytes.NewReader(cs), cfg)
	if err != nil {
		t.Fatalf("%s: DecodeHalfConfig: %v", name, err)
	}
	f, err := DecodeFloatConfig(bytes.NewReader(cs), cfg)
	if err != nil {
		t.Fatalf("%s: DecodeFloatConfig: %v", name, err)
	}
	for c := range h.Components {
		for i, v := range h.Components[c] {
			if got, want := math.Float32bits(f.Components[c][i]), math.Float32bits(halfToFloat32(v)); got != want {
				t.Fatalf("%s: component %d sample %d: DecodeFloatConfig has %08x, DecodeHalfConfig %04x", name, c, i, got, v)
			}
		}
	}
	return h
}

func requireHalves(t *testing.T, name string, got []uint16, want func(i int) uint16) {
	t.Helper()
	for i, v := range got {
		if w := want(i); v != w {
			t.Errorf("%s: sample %d is %04x (%v), want %04x (%v)", name, i, v, halfToFloat32(v), w, halfToFloat32(w))
			return
		}
	}
}

// brightPoint is a black image with one 3x3 light, its corner at (lx, ly).
func brightPoint(w, h, lx, ly int, v float32) []float32 {
	p := make([]float32, w*h)
	for y := ly; y < ly+3; y++ {
		for x := lx; x < lx+3; x++ {
			p[y*w+x] = v
		}
	}
	return p
}

// TestReducedFloatDecodeIsTheNearestFiniteValue decodes float files at every
// reduction they allow and holds each sample to the lowpass of the source's
// words, or the nearest finite value where that passes the largest one. A light
// on black passes a half's from about 29 at one level down.
func TestReducedFloatDecodeIsTheNearestFiniteValue(t *testing.T) {
	const w, h, levels = 33, 31, 4
	type source struct {
		name string
		w, h int
		pix  []float32
	}
	var sources []source
	for _, v := range []float32{1, 29, 30, 48, 1000, 65504} {
		for at := 12; at < 16; at++ {
			sources = append(sources, source{fmt.Sprintf("a light of %v at %d", v, at), w, h, brightPoint(w, h, at, at, v)})
		}
	}
	checker := make([]float32, w*h)
	for i := range checker {
		checker[i] = 500
		if (i%w+i/w)%2 == 1 {
			checker[i] = -500
		}
	}
	sources = append(sources, source{"both signs in a checkerboard", w, h, checker},
		source{"three samples", 3, 1, []float32{-65504, -65504, 65504}},
		source{"three samples the other way", 3, 1, []float32{65504, 65504, -65504}})

	over := map[string]int{}
	for _, s := range sources {
		half := make([]uint16, len(s.pix))
		wide := make([]float32, len(s.pix))
		for i, v := range s.pix {
			half[i] = float32ToHalf(v)
			// The same shape where 32-bit words overflow: 65504 becomes the
			// largest finite value.
			wide[i] = v * (math.MaxFloat32 / 65504)
			if v == 65504 || v == -65504 {
				wide[i] = float32(math.Copysign(math.MaxFloat32, float64(v)))
			}
		}
		for _, ht := range []bool{false, true} {
			if ht && s.h == 1 {
				continue // written with no levels, so there is nothing to reduce
			}
			name := fmt.Sprintf("%s, half, HT %v", s.name, ht)
			o := Options{NumResolutions: levels + 1, HighThroughput: ht}
			cs := encodeHalfFile(t, s.w, s.h, [][]uint16{half}, o)
			requireHalves(t, name+", in full", halves(t, name, cs, nil).Components[0], func(i int) uint16 { return half[i] })
			p, pw, ph := make([]int64, len(half)), s.w, s.h
			for i, v := range half {
				p[i] = halfWord(v)
			}
			for r := 1; r <= levels; r++ {
				p, pw, ph = lowpass53(p, pw, ph)
				at := fmt.Sprintf("%s, %d down", name, r)
				got := halves(t, at, cs, &Config{ReduceResolution: r})
				if got.Width != pw || got.Height != ph {
					t.Fatalf("%s: %dx%d, want %dx%d", at, got.Width, got.Height, pw, ph)
				}
				for _, v := range p {
					if v != finiteWord(v, mostHalf) {
						over["half"]++
					}
				}
				requireHalves(t, at, got.Components[0], func(i int) uint16 { return wordHalf(finiteWord(p[i], mostHalf)) })
			}
		}
		if s.h == 1 {
			continue // the 32-bit path is always HT
		}
		cs := encodeFloatFile(t, s.w, s.h, [][]float32{wide}, Options{NumResolutions: levels + 1})
		p, pw, ph := make([]int64, len(wide)), s.w, s.h
		for i, v := range wide {
			p[i] = floatWord(v)
		}
		for r := 0; r <= levels; r++ {
			if r > 0 {
				p, pw, ph = lowpass53(p, pw, ph)
			}
			got, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{ReduceResolution: r})
			if err != nil {
				t.Fatalf("%s, 32 bits, %d down: %v", s.name, r, err)
			}
			for i, v := range got.Components[0] {
				if p[i] != finiteWord(p[i], mostFloat) {
					over["float"]++
				}
				if want := wordFloat(finiteWord(p[i], mostFloat)); math.Float32bits(v) != math.Float32bits(want) {
					t.Errorf("%s, 32 bits, %d down: sample %d is %v, want %v", s.name, r, i, v, want)
					break
				}
			}
		}
	}
	if over["half"] == 0 || over["float"] == 0 {
		t.Errorf("samples past the largest finite value: %v; without any at each width nothing was tested", over)
	}
}

// asHalf makes a 16-bit signed file a half file, with the NLT marker segment
// ojph_compress writes in one: Cnlt 65535, BDnlt 0x8F, Tnlt 3.
func asHalf(t *testing.T, cs []byte) []byte {
	t.Helper()
	return inMainHeader(t, cs, segment(codestream.NLT, 0xFF, 0xFF, 0x8F, 3))
}

// TestHalfFileAtEachNumberOfLayers decodes a file OpenJPEG wrote in eight
// layers from each number of them, and one it wrote with coding passes left
// out, and holds them to opj_decompress's decodes, which hold a word to 16 bits
// and so need only the step from there to the largest finite value.
func TestHalfFileAtEachNumberOfLayers(t *testing.T) {
	const n = 32 * 32
	cs := asHalf(t, readOracle(t, "half-layers.j2k"))
	ref := readOracle(t, "half-layers.opj.raw")
	if len(ref) != 7*n*2 {
		t.Fatalf("half-layers.opj.raw has %d bytes", len(ref))
	}
	check := func(name string, cs, ref []byte, cfg *Config) {
		held := 0
		got := halves(t, name, cs, cfg).Components[0]
		requireHalves(t, name, got, func(i int) uint16 {
			v := signed16(ref, i)
			if v != finiteWord(v, mostHalf) {
				held++
			}
			return wordHalf(finiteWord(v, mostHalf))
		})
		t.Logf("%s: %d of %d samples at the largest finite value for one past it", name, held, n)
	}
	for l := 1; l <= 7; l++ {
		check(fmt.Sprintf("%d of 8 layers", l), cs, ref[(l-1)*2*n:], &Config{QualityLayers: l})
	}
	check("passes left out", asHalf(t, readOracle(t, "half-cutpasses.j2k")), readOracle(t, "half-cutpasses.opj.raw"), nil)

	// The source, by the expression in testdata/README.
	full := halves(t, "all 8 layers", cs, &Config{QualityLayers: 8}).Components[0]
	requireHalves(t, "all 8 layers", full, func(i int) uint16 {
		x, y := i%32, i/32
		switch {
		case y < 16 && x < 16:
			if x%8 >= 3 && x%8 <= 5 && y%8 >= 3 && y%8 <= 5 {
				return 0x7BFF
			}
			return 0
		case y < 16:
			if (x+y)%2 == 1 {
				return 0x7BFF
			}
			return 0xFBFF
		case x < 16:
			return uint16(15360 + (x*37+y*53+x*y*7)%4096)
		case x*5%7 < 3:
			return 30000
		}
		return wordHalf(int64(y - 30000))
	})

	// Every number of layers of a 32-bit file of the same kind of content.
	pix := brightPoint(32, 32, 13, 13, math.MaxFloat32)
	for i := 0; i < 32*12; i++ {
		pix[i] = float32(math.Copysign(math.MaxFloat32, float64((i+i/32)%2)-0.5))
	}
	cs = encodeFloatFile(t, 32, 32, [][]float32{pix}, Options{NumResolutions: 4, NumLayers: 5, CodeBlockSize: image.Pt(3, 3)})
	for l := 1; l <= 5; l++ {
		got, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{QualityLayers: l})
		if err != nil {
			t.Fatalf("32 bits, %d of 5 layers: %v", l, err)
		}
		for i, v := range got.Components[0] {
			if !isFiniteFloat(v) || l == 5 && v != pix[i] {
				t.Errorf("32 bits, %d of 5 layers: sample %d is %v; the source has %v", l, i, v, pix[i])
				break
			}
		}
	}
}

// notFinite is an image with areas of each infinity and of NaNs, and single
// ones of every payload bit, among samples of every size and sign.
func notFinite(w, h int, seed int64) (half []uint16, wide []float32) {
	r := rand.New(rand.NewSource(seed))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v, f := uint16(r.Uint32()), r.Uint32()
			switch {
			case x < w/2 && y < h/4:
				v, f = 0x7C00, 0x7F800000
			case x < w/2 && y < h/2:
				v, f = 0xFC00, 0xFF800000
			case x >= w/2 && y < h/4:
				v, f = 0x7E01, 0x7FC00001
			case x >= w/2 && y < h/2:
				v, f = 0xFFFF, 0xFFFFFFFF
			}
			half, wide = append(half, v), append(wide, math.Float32frombits(f))
		}
	}
	return half, wide
}

// TestOnlyAWholeLosslessDecodeReturnsInfinitiesAndNaNs holds a file with both
// to coming back bit for bit from a full decode, and finite from a decode of
// each kind that is approximate.
func TestOnlyAWholeLosslessDecodeReturnsInfinitiesAndNaNs(t *testing.T) {
	const w, h = 48, 48
	half, wide := notFinite(w, h, 109)
	base := Options{NumResolutions: 4, NumLayers: 3, CodeBlockSize: image.Pt(4, 4), ProgressionOrder: RLCP}
	with := func(edit func(*Options)) Options {
		o := base
		edit(&o)
		return o
	}
	perLevel := with(func(o *Options) { o.TilePartsPerResolution = true })
	tiled := with(func(o *Options) { o.TileSize = image.Pt(24, 24) })
	sop := with(func(o *Options) { o.EnableSOP = true })

	lastPart := func(cs []byte) int {
		parts, _ := walkCodestream(t, cs)
		return parts[len(parts)-1].start
	}
	for _, c := range []struct {
		name string
		o    Options
		edit func(cs []byte) []byte
		cfg  *Config
	}{
		{"one level down", base, nil, &Config{ReduceResolution: 1}},
		{"at the lowest resolution", base, nil, &Config{ReduceResolution: 3}},
		{"one of three layers", base, nil, &Config{QualityLayers: 1}},
		{"two of three layers", base, nil, &Config{QualityLayers: 2}},
		{"a tolerant decode of a file cut short", base, func(cs []byte) []byte { return cs[:len(cs)*3/4] }, &Config{Tolerance: Tolerant}},
		// Not damage: it ends after a whole tile-part, and has every tile.
		{"the last tile-part not there", perLevel, func(cs []byte) []byte { return cs[:lastPart(cs)] }, nil},
		{"a tile not there", tiled, func(cs []byte) []byte { return cs[:lastPart(cs)] }, &Config{Tolerance: Tolerant}},
		{"a packet lost, found again by SOP", sop, func(cs []byte) []byte {
			out := append([]byte(nil), cs...)
			at := bytes.Index(out, []byte{0xFF, 0x91, 0, 4, 0, 5})
			if at < 0 {
				t.Fatal("no SOP segment of packet 5")
			}
			for i := at + 6; i < at+18; i++ {
				out[i] ^= 0x55
			}
			return out
		}, &Config{Tolerance: Tolerant}},
	} {
		for _, bits := range []int{16, 32} {
			name := fmt.Sprintf("%s, %d bits", c.name, bits)
			var cs []byte
			if bits == 16 {
				cs = encodeHalfFile(t, w, h, [][]uint16{half}, c.o)
				requireHalves(t, name+": in full", halves(t, name, cs, nil).Components[0], func(i int) uint16 { return half[i] })
			} else {
				cs = encodeFloatFile(t, w, h, [][]float32{wide}, c.o)
				requireFloatBits(t, name+": in full", cs, nil, wide)
			}
			if c.edit != nil {
				cs = c.edit(cs)
			}
			got, err := DecodeFloatConfig(bytes.NewReader(cs), c.cfg)
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			requireFinite(t, name, got)
			if bits == 16 {
				halves(t, name, cs, c.cfg)
			}
		}
	}

	// An irreversible transform with every coding pass there: OpenJPH's file of
	// the words, some of which its own decoder returns past the finite ones,
	// and its file of 32-bit floats.
	lossy := asHalf(t, readOracle(t, "half-lossy.j2c"))
	ref := readOracle(t, "half-lossy.ojph.raw")
	past := 0
	for i, v := range halves(t, "9/7", lossy, nil).Components[0] {
		v, want := halfWord(v), signed16(ref, i)
		if want != finiteWord(want, mostHalf) {
			past++
		}
		// OpenJPH synthesizes in 32-bit floats and rounds once more.
		if d := v - finiteWord(want, mostHalf); d < -1 || d > 1 {
			t.Errorf("9/7: sample %d is word %d, OpenJPH's is %d", i, v, want)
			break
		}
	}
	if past == 0 {
		t.Error("9/7: no word passes the largest finite one, so nothing was tested")
	}
	requireFinite(t, "9/7, 32 bits", planes(t, readOracle(t, "float24x16-lossy.j2c")))
}

func requireFloatBits(t *testing.T, name string, cs []byte, cfg *Config, want []float32) {
	t.Helper()
	got, err := DecodeFloatConfig(bytes.NewReader(cs), cfg)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	for i, v := range got.Components[0] {
		if math.Float32bits(v) != math.Float32bits(want[i]) {
			t.Fatalf("%s: sample %d is %08x, want %08x", name, i, math.Float32bits(v), math.Float32bits(want[i]))
		}
	}
}

func requireFinite(t *testing.T, name string, img *FloatImage) {
	t.Helper()
	for c := range img.Components {
		for i, v := range img.Components[c] {
			if !isFiniteFloat(v) {
				t.Errorf("%s: component %d sample %d is %v", name, c, i, v)
				return
			}
		}
	}
}

// TestProgressiveHalfWordsAreFiniteUntilEveryPacketHasArrived feeds a half file
// with infinities and NaNs to the progressive decoder a packet at a time. It
// returns words and not floats: each is a finite one's until the last packet,
// and the file's own after it.
func TestProgressiveHalfWordsAreFiniteUntilEveryPacketHasArrived(t *testing.T) {
	const w, h = 48, 48
	half, _ := notFinite(w, h, 7)
	for name, o := range map[string]Options{
		"one precinct a resolution": {NumResolutions: 3, NumLayers: 2},
		// Complete counts one precinct a resolution, and is true long
		// before the end here.
		"small precincts": {NumResolutions: 3, PrecinctSizes: []PrecinctSize{{4, 4}, {4, 4}, {4, 4}}},
		"tiles":           {NumResolutions: 3, TileSize: image.Pt(24, 24)},
	} {
		cs := encodeHalfFile(t, w, h, [][]uint16{half}, o)
		pd, err := NewProgressiveDecoderFromCodestream(cs)
		if err != nil {
			t.Fatal(err)
		}
		pkts, err := ExtractPackets(cs)
		if err != nil {
			t.Fatal(err)
		}
		for n, p := range pkts {
			if err := pd.FeedPacket(p); err != nil {
				t.Fatal(err)
			}
			img, err := pd.Reconstruct()
			if err != nil {
				t.Fatalf("%s, %d packets: %v", name, n+1, err)
			}
			for i, v := range img.Components[0] {
				word := int64(v)
				if n+1 < len(pkts) && word != finiteWord(word, mostHalf) {
					t.Errorf("%s, %d of %d packets: sample %d is %d, past the finite words", name, n+1, len(pkts), i, word)
					break
				}
				if n+1 == len(pkts) && word != halfWord(half[i]) {
					t.Errorf("%s, every packet: sample %d is %d, want %d", name, i, word, halfWord(half[i]))
					break
				}
			}
		}
	}
}

// TestHalfWordOutsideTheWidthIsFiniteInAWholeDecode decodes made files whose
// coefficients put words far outside 16 bits, and outside 32, with nothing left
// out. Such a file is damaged or was never lossless. A word outside the width
// is the largest finite value of its sign, and one inside it is kept.
func TestHalfWordOutsideTheWidthIsFiniteInAWholeDecode(t *testing.T) {
	r := rand.New(rand.NewSource(109))
	outside := map[int]int{}
	for _, comps := range []int{1, 3} {
		for _, levels := range []int{0, 1} {
			for _, guard := range []int{2, 3} {
				for size := 15; size <= 31; size++ {
					s := rangeSpec{prec: 16, signed: true, levels: levels, rct: comps == 3, guard: guard}
					for c := 0; c < comps; c++ {
						bands := make([][]int32, 1+3*levels)
						for b := range bands {
							for i := 0; i < 16>>uint(2*levels); i++ {
								bands[b] = append(bands[b], int32(r.Int63n(1<<uint(size)))*int32(1-2*r.Intn(2)))
							}
						}
						s.bands = append(s.bands, bands)
					}
					name := fmt.Sprintf("%d components, %d levels, %d guard bits, coefficients of %d bits", comps, levels, guard, size)
					got := halves(t, name, asHalf(t, s.codestream(nil)), nil)
					for c, want := range s.want() {
						requireHalves(t, fmt.Sprintf("%s, component %d", name, c), got.Components[c], func(i int) uint16 {
							v := want[i]
							if v < math.MinInt32 || v > math.MaxInt32 {
								outside[32]++
							}
							if v < math.MinInt16 || v > math.MaxInt16 {
								outside[16]++
								v = finiteWord(v, mostHalf)
							}
							return wordHalf(v)
						})
					}
				}
			}
		}
	}
	if outside[16] == 0 || outside[32] == 0 {
		t.Errorf("words outside 16 and 32 bits: %v; without both nothing was tested", outside)
	}
}

// TestFullLosslessFloatDecodeIsExact is the matrix of what must not change: a
// whole lossless file comes back bit for bit, infinities and NaNs included,
// from both coders, in tiles, layers, precincts and colors.
func TestFullLosslessFloatDecodeIsExact(t *testing.T) {
	area := image.Rect(5, 3, 30, 29)
	n, tried := 0, 0
	for _, size := range [][2]int{{1, 1}, {3, 1}, {17, 33}, {48, 48}} {
		w, h := size[0], size[1]
		for _, comps := range []int{1, 3, 4} {
			var half [][]uint16
			var wide [][]float32
			for c := 0; c < comps; c++ {
				a, b := notFinite(w, h, int64(c+1))
				half, wide = append(half, a), append(wide, b)
			}
			for i, o := range []Options{
				{NumResolutions: 1}, {NumResolutions: 4}, {NumResolutions: 6, NumLayers: 4},
				{NumResolutions: 3, HighThroughput: true},
				{NumResolutions: 3, TileSize: image.Pt(20, 20), TilePartsPerResolution: true, ProgressionOrder: RLCP},
				{NumResolutions: 3, PrecinctSizes: []PrecinctSize{{4, 4}, {4, 4}, {4, 4}}, ProgressionOrder: RPCL, EnableSOP: true, EnableEPH: true},
				{NumResolutions: 3, PrecinctSizes: []PrecinctSize{{4, 4}, {4, 4}, {4, 4}}, ProgressionOrder: CPRL, WritePacketLengths: true},
			} {
				// Under the race detector, one file in three.
				if tried++; underRaceDetector && tried%3 != 1 {
					continue
				}
				name := fmt.Sprintf("%dx%d, %d components, options %d", w, h, comps, i)
				hs := encodeHalfFile(t, w, h, half, o)
				fs := encodeFloatFile(t, w, h, wide, o)
				for _, cfg := range []*Config{nil, {Tolerance: Tolerant}, {QualityLayers: 9}, {DecodeArea: &area}} {
					at := func(i int) int { return i }
					if cfg != nil && cfg.DecodeArea != nil {
						if w < area.Max.X || h < area.Max.Y {
							continue
						}
						at = func(i int) int { return (i/area.Dx()+area.Min.Y)*w + i%area.Dx() + area.Min.X }
					}
					got := halves(t, name, hs, cfg)
					f, err := DecodeFloatConfig(bytes.NewReader(fs), cfg)
					if err != nil {
						t.Fatalf("%s: %v", name, err)
					}
					for c := range half {
						requireHalves(t, name, got.Components[c], func(i int) uint16 { return half[c][at(i)] })
						for i, v := range f.Components[c] {
							if math.Float32bits(v) != math.Float32bits(wide[c][at(i)]) {
								t.Fatalf("%s, 32 bits: component %d sample %d is %08x, want %08x", name, c, i,
									math.Float32bits(v), math.Float32bits(wide[c][at(i)]))
							}
						}
					}
					n++
				}
			}
		}
	}
	t.Logf("%d decodes at each width", n)
}
