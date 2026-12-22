package jpeg2000

// Concurrency and buffer-reuse audit.
//
// Every pooled object in this module (the HT block decoder and encoder, the
// MQ block coder, the wavelet scratch lines) is shared between unrelated calls.
// A sequential round trip cannot see a use of one after it has gone back to its
// pool, because nothing else takes it in between. These tests run many calls
// on *different* inputs at once and compare each result, exactly, against what
// the same call returned on its own.
//
// The corpus deliberately mixes image sizes, code-block sizes, component
// counts, bit depths, block coders and tile grids in one run: a stale buffer
// only shows when the object that left it behind was used for something of a
// different shape.

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"runtime"
	"sync"
	"testing"
)

// auditRaceBuild reports whether the race detector is on. The alloc-budget
// tests already carry a build-tagged constant that says so.
const auditRaceBuild = allocBudgetScale > 1

type auditVariant struct {
	name string
	run  func(code []byte) ([]byte, error)
}

type auditCase struct {
	name     string
	lossless bool
	// sixteenBit marks an integer case with 16-bit samples, which Decode does
	// not return exactly; see TestAuditLosslessReferenceMatchesSource.
	sixteenBit bool
	// precincts and sopAndPLT mark the two configurations the progressive
	// decoder does not reconstruct correctly even alone; see
	// TestAuditProgressiveMatchesFullDecode.
	precincts bool
	sopAndPLT bool
	source    []byte // canonical bytes of the source, when a lossless decode must equal it
	encode    func() ([]byte, error)
	code      []byte
	variants  []auditVariant
	want      [][]byte
}

// ---- deterministic content -------------------------------------------------

type auditRNG uint32

func (r *auditRNG) next() uint32 {
	x := uint32(*r)
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	*r = auditRNG(x)
	return x
}

func newAuditRNG(seed int) *auditRNG {
	r := auditRNG(uint32(seed)*2654435761 + 0x9E3779B9)
	if r == 0 {
		r = 1
	}
	return &r
}

// auditSample mixes a gradient, a texture and noise so that every subband of
// every case carries coefficients that differ from every other case's.
func auditSample(r *auditRNG, x, y, seed, max int) int {
	v := (x*(3+seed%5)+y*(7+seed%3))%(max+1) + int(r.next()%uint32(max/4+1)) - max/8
	if (x/9+y/7+seed)%5 == 0 {
		v = int(r.next() % uint32(max+1))
	}
	if v < 0 {
		v = 0
	}
	if v > max {
		v = max
	}
	return v
}

func auditGray(w, h, seed int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, w, h))
	r := newAuditRNG(seed)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Pix[y*img.Stride+x] = uint8(auditSample(r, x, y, seed, 255))
		}
	}
	return img
}

func auditGray16(w, h, seed int) *image.Gray16 {
	img := image.NewGray16(image.Rect(0, 0, w, h))
	r := newAuditRNG(seed)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetGray16(x, y, color.Gray16{Y: uint16(auditSample(r, x, y, seed, 65535))})
		}
	}
	return img
}

func auditRGBA(w, h, seed int, opaque bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r := newAuditRNG(seed)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i+0] = uint8(auditSample(r, x, y, seed, 255))
			img.Pix[i+1] = uint8(auditSample(r, y, x, seed+1, 255))
			img.Pix[i+2] = uint8(auditSample(r, x+y, y, seed+2, 255))
			img.Pix[i+3] = 0xff
			if !opaque {
				img.Pix[i+3] = uint8(auditSample(r, x, x+y, seed+3, 255))
			}
		}
	}
	return img
}

func auditRGBA64(w, h, seed int) *image.RGBA64 {
	img := image.NewRGBA64(image.Rect(0, 0, w, h))
	r := newAuditRNG(seed)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA64(x, y, color.RGBA64{
				R: uint16(auditSample(r, x, y, seed, 65535)),
				G: uint16(auditSample(r, y, x, seed+1, 65535)),
				B: uint16(auditSample(r, x+y, y, seed+2, 65535)),
				A: uint16(auditSample(r, x, x+y, seed+3, 65535)),
			})
		}
	}
	return img
}

// auditRGB presents an RGBA as an opaque three-component image: the encoder's
// generic branch asks the colour model whether it can represent transparency.
type auditRGB struct{ *image.RGBA }

var auditRGBModel = color.ModelFunc(func(c color.Color) color.Color {
	r, g, b, _ := c.RGBA()
	return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), 0xff}
})

func (auditRGB) ColorModel() color.Model { return auditRGBModel }

func auditFloatImage(w, h, comps, seed int) *FloatImage {
	img := &FloatImage{Width: w, Height: h, BitDepth: 32, Signed: true,
		Components: make([][]float32, comps)}
	for c := 0; c < comps; c++ {
		img.Components[c] = hostileFloats(w*h, seed*7+c+1)
	}
	return img
}

func auditHalfImage(w, h, comps, seed int) *HalfImage {
	img := &HalfImage{Width: w, Height: h, Components: make([][]uint16, comps)}
	r := newAuditRNG(seed)
	for c := 0; c < comps; c++ {
		img.Components[c] = make([]uint16, w*h)
		for i := range img.Components[c] {
			img.Components[c][i] = uint16(r.next() >> 9)
		}
	}
	return img
}

// ---- canonical result bytes ------------------------------------------------

func auditImageBytes(img image.Image) ([]byte, error) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%T %v\n", img, img.Bounds())
	switch m := img.(type) {
	case *image.Gray:
		b.Write(m.Pix)
	case *image.Gray16:
		b.Write(m.Pix)
	case *image.RGBA:
		b.Write(m.Pix)
	case *image.RGBA64:
		b.Write(m.Pix)
	case *image.NRGBA:
		b.Write(m.Pix)
	case *image.NRGBA64:
		b.Write(m.Pix)
	default:
		return nil, fmt.Errorf("unexpected decoded image type %T", img)
	}
	return b.Bytes(), nil
}

func auditFloatBytes(f *FloatImage, withCost bool) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "float %dx%d c=%d depth=%d signed=%v", f.Width, f.Height, len(f.Components), f.BitDepth, f.Signed)
	if withCost {
		fmt.Fprintf(&b, " cost=%+v", f.Cost)
	}
	b.WriteByte('\n')
	var w [4]byte
	for _, c := range f.Components {
		for _, v := range c {
			u := math.Float32bits(v)
			w[0], w[1], w[2], w[3] = byte(u), byte(u>>8), byte(u>>16), byte(u>>24)
			b.Write(w[:])
		}
	}
	return b.Bytes()
}

func auditHalfBytes(h *HalfImage) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "half %dx%d c=%d cost=%+v\n", h.Width, h.Height, len(h.Components), h.Cost)
	for _, c := range h.Components {
		for _, v := range c {
			b.WriteByte(byte(v))
			b.WriteByte(byte(v >> 8))
		}
	}
	return b.Bytes()
}

// ---- decode variants -------------------------------------------------------

func auditDecodeVariant(name string, cfg func() *Config) auditVariant {
	return auditVariant{name: name, run: func(code []byte) ([]byte, error) {
		img, err := DecodeConfig(bytes.NewReader(code), cfg())
		if err != nil {
			return nil, err
		}
		return auditImageBytes(img)
	}}
}

func auditCostVariant(name string, cfg func() *Config) auditVariant {
	return auditVariant{name: name, run: func(code []byte) ([]byte, error) {
		img, cost, err := DecodeConfigCost(bytes.NewReader(code), cfg())
		if err != nil {
			return nil, err
		}
		b, err := auditImageBytes(img)
		if err != nil {
			return nil, err
		}
		return append(b, fmt.Sprintf("|cost=%+v", cost)...), nil
	}}
}

func auditFloatVariant(name string, cfg func() *Config) auditVariant {
	return auditVariant{name: name, run: func(code []byte) ([]byte, error) {
		f, err := DecodeFloatConfig(bytes.NewReader(code), cfg())
		if err != nil {
			return nil, err
		}
		return auditFloatBytes(f, true), nil
	}}
}

func auditHalfVariant(name string, cfg func() *Config) auditVariant {
	return auditVariant{name: name, run: func(code []byte) ([]byte, error) {
		h, err := DecodeHalfConfig(bytes.NewReader(code), cfg())
		if err != nil {
			return nil, err
		}
		return auditHalfBytes(h), nil
	}}
}

// auditProgressiveVariant feeds every packet of the codestream, in an order
// fixed by step, to a progressive decoder and reconstructs.
func auditProgressiveVariant(name string, step int) auditVariant {
	return auditVariant{name: name, run: func(code []byte) ([]byte, error) {
		pd, err := NewProgressiveDecoderFromCodestream(code)
		if err != nil {
			return nil, err
		}
		pkts, err := ExtractPackets(code)
		if err != nil {
			return nil, err
		}
		n := len(pkts)
		for i := 0; i < n; i++ {
			j := i
			if step < 0 {
				j = n - 1 - i
			}
			if err := pd.FeedPacket(pkts[j]); err != nil {
				return nil, err
			}
		}
		f, err := pd.Reconstruct()
		if err != nil {
			return nil, err
		}
		return auditFloatBytes(f, false), nil
	}}
}

func auditIndexVariant() auditVariant {
	return auditVariant{name: "packet-index", run: func(code []byte) ([]byte, error) {
		idx, err := BuildPacketIndex(code)
		if err != nil {
			return nil, err
		}
		var b bytes.Buffer
		read, total, plt := idx.IndexCost()
		fmt.Fprintf(&b, "n=%d read=%d total=%d plt=%v|", idx.Len(), read, total, plt)
		for _, a := range idx.AllAddresses() {
			rng, ok := idx.Range(a)
			data, err := idx.GetPacket(a)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&b, "%+v %+v %v %d|", a, rng, ok, len(data))
			b.Write(data)
		}
		fmt.Fprintf(&b, "region=%v", idx.PacketsForRegion(8, 8, 40, 40, -1))
		return b.Bytes(), nil
	}}
}

func auditMetadataVariant() auditVariant {
	return auditVariant{name: "metadata", run: func(code []byte) ([]byte, error) {
		m, err := DecodeMetadata(bytes.NewReader(code))
		if err != nil {
			return nil, err
		}
		return []byte(fmt.Sprintf("%+v", *m)), nil
	}}
}

func auditCfg(reduce, layers int, area *image.Rectangle) func() *Config {
	return func() *Config {
		c := &Config{ReduceResolution: reduce, QualityLayers: layers}
		if area != nil {
			a := *area
			c.DecodeArea = &a
		}
		return c
	}
}

// ---- the corpus ------------------------------------------------------------

var (
	auditCorpusOnce sync.Once
	auditCorpusVal  []*auditCase
	auditCorpusErr  error
	// auditCorpusErrs lists the decode variants whose sequential reference is
	// an error rather than an image.
	auditCorpusErrs []string
)

const auditErrPrefix = "ERROR: "

// auditOutcome folds an error into the result. A decode this library refuses
// on its own must be refused, with the same message, under concurrency too;
// treating the refusal as the expected outcome keeps such a case in the run.
func auditOutcome(b []byte, err error) []byte {
	if err != nil {
		return []byte(auditErrPrefix + err.Error())
	}
	return b
}

var auditSizes = [][2]int{
	{48, 40}, {97, 61}, {128, 128}, {33, 35}, {160, 112}, {72, 150}, {64, 64}, {141, 99}, {20, 131},
}

func auditIntegerCases() []*auditCase {
	type kind struct {
		name string
		make func(w, h, seed int) (image.Image, []byte)
	}
	canon := func(img image.Image) []byte {
		b, err := auditImageBytes(img)
		if err != nil {
			panic(err)
		}
		return b
	}
	kinds := []kind{
		{"gray8", func(w, h, s int) (image.Image, []byte) { m := auditGray(w, h, s); return m, canon(m) }},
		{"gray16", func(w, h, s int) (image.Image, []byte) { m := auditGray16(w, h, s); return m, canon(m) }},
		{"rgb8", func(w, h, s int) (image.Image, []byte) {
			m := auditRGBA(w, h, s, true)
			return auditRGB{m}, canon(m)
		}},
		{"rgba8", func(w, h, s int) (image.Image, []byte) { m := auditRGBA(w, h, s, false); return m, canon(m) }},
		{"rgba16", func(w, h, s int) (image.Image, []byte) { m := auditRGBA64(w, h, s); return m, canon(m) }},
	}
	type coder struct {
		name     string
		ht       bool
		lossless bool
	}
	coders := []coder{
		{"p1-lossless", false, true},
		{"p1-lossy", false, false},
		{"ht-lossless", true, true},
		{"ht-lossy", true, false},
	}
	cbExps := []image.Point{{6, 6}, {5, 5}, {4, 4}, {6, 4}, {3, 5}, {5, 6}}
	htBlocks := [][2]int{{64, 64}, {32, 32}, {16, 16}, {64, 16}, {8, 32}, {32, 64}}
	tiles := []image.Point{{64, 64}, {50, 37}, {96, 48}}
	orders := []ProgressionOrder{LRCP, RLCP, RPCL, PCRL, CPRL}

	var out []*auditCase
	n := 0
	for _, k := range kinds {
		for _, cd := range coders {
			for tiled := 0; tiled < 2; tiled++ {
				n++
				seed := n
				size := auditSizes[n%len(auditSizes)]
				w, h := size[0], size[1]
				o := &Options{
					Format:           FormatJ2K,
					Lossless:         cd.lossless,
					Quality:          60 + (n*7)%40,
					NumResolutions:   3 + n%3,
					NumLayers:        1,
					ProgressionOrder: orders[n%len(orders)],
					HighThroughput:   cd.ht,
					EnableSOP:        n%5 == 1,
					EnableEPH:        n%5 == 2 || n%7 == 3,
				}
				if cd.ht {
					o.HTBlockWidth, o.HTBlockHeight = htBlocks[n%len(htBlocks)][0], htBlocks[n%len(htBlocks)][1]
				} else {
					o.CodeBlockSize = cbExps[n%len(cbExps)]
					o.NumLayers = 1 + n%3
				}
				if tiled == 1 {
					o.TileSize = tiles[n%len(tiles)]
				}
				// The features are spread on different periods so that none of
				// them only ever appears together with another.
				if n%4 == 3 {
					for i := 0; i < o.NumResolutions; i++ {
						o.PrecinctSizes = append(o.PrecinctSizes, PrecinctSize{WidthExp: 5, HeightExp: 5})
					}
				}
				if n%6 == 0 {
					o.WritePacketLengths = true
				}
				if n%11 == 0 {
					o.Format = FormatJP2
				}
				img, src := k.make(w, h, seed)
				name := fmt.Sprintf("%s/%s/%dx%d/tiled=%d/res=%d/lay=%d/ord=%d/prec=%v/sop=%v/eph=%v/plt=%v",
					k.name, cd.name, w, h, tiled, o.NumResolutions, o.NumLayers, o.ProgressionOrder,
					len(o.PrecinctSizes) > 0, o.EnableSOP, o.EnableEPH, o.WritePacketLengths)
				opts := *o
				c := &auditCase{
					name:       name,
					lossless:   cd.lossless,
					sixteenBit: k.name == "gray16" || k.name == "rgba16",
					precincts:  len(o.PrecinctSizes) > 0,
					sopAndPLT:  o.EnableSOP && o.WritePacketLengths,
					source:     src,
					encode: func() ([]byte, error) {
						oo := opts
						oo.PrecinctSizes = append([]PrecinctSize(nil), opts.PrecinctSizes...)
						var buf bytes.Buffer
						if err := Encode(&buf, img, &oo); err != nil {
							return nil, err
						}
						return buf.Bytes(), nil
					},
				}
				area := image.Rect(w/4, h/4, w/4+w/2, h/4+h/2)
				corner := image.Rect(0, 0, w/3+1, h/3+1)
				c.variants = []auditVariant{
					auditDecodeVariant("decode", auditCfg(0, 0, nil)),
					auditDecodeVariant("reduce1", auditCfg(1, 0, nil)),
					auditDecodeVariant("reduce2", auditCfg(2, 0, nil)),
					auditCostVariant("region", auditCfg(0, 0, &area)),
					auditCostVariant("region-corner-reduce1", auditCfg(1, 0, &corner)),
					auditFloatVariant("float", auditCfg(0, 0, nil)),
					auditMetadataVariant(),
				}
				if o.NumLayers > 1 {
					c.variants = append(c.variants, auditDecodeVariant("layers1", auditCfg(0, 1, nil)))
				}
				if o.Format == FormatJ2K {
					c.variants = append(c.variants, auditIndexVariant())
					// A progressive decoder decodes each packet on its own, which
					// is only defined for a single quality layer.
					if o.NumLayers == 1 {
						c.variants = append(c.variants,
							auditProgressiveVariant("progressive", 1),
							auditProgressiveVariant("progressive-reversed", -1))
					}
				}
				out = append(out, c)
			}
		}
	}
	return out
}

func auditFloatCases() []*auditCase {
	var out []*auditCase
	n := 0
	for _, comps := range []int{1, 3, 4} {
		for tiled := 0; tiled < 2; tiled++ {
			n++
			size := auditSizes[(n*2+1)%len(auditSizes)]
			w, h := size[0], size[1]
			img := auditFloatImage(w, h, comps, n)
			o := Options{Format: FormatJ2K, NumResolutions: 2 + n%4, NumLayers: 1,
				HTBlockWidth: []int{64, 32, 16}[n%3], HTBlockHeight: []int{32, 64, 16}[n%3]}
			if tiled == 1 {
				o.TileSize = image.Point{40 + 8*n, 32 + 4*n}
			}
			src := auditFloatBytes(&FloatImage{Width: w, Height: h, BitDepth: 32, Signed: true, Components: img.Components}, false)
			area := image.Rect(w/5, h/5, w/5+w/2, h/5+h/2)
			c := &auditCase{
				name:     fmt.Sprintf("float32/c=%d/%dx%d/tiled=%d/res=%d", comps, w, h, tiled, o.NumResolutions),
				lossless: true,
				source:   src,
				encode: func() ([]byte, error) {
					oo := o
					var buf bytes.Buffer
					if err := EncodeFloat(&buf, img, &oo); err != nil {
						return nil, err
					}
					return buf.Bytes(), nil
				},
				variants: []auditVariant{
					auditFloatVariant("float", auditCfg(0, 0, nil)),
					auditFloatVariant("float-reduce1", auditCfg(1, 0, nil)),
					auditFloatVariant("float-region", auditCfg(0, 0, &area)),
					auditIndexVariant(),
					auditMetadataVariant(),
				},
			}
			out = append(out, c)
		}
	}
	return out
}

func auditHalfCases() []*auditCase {
	var out []*auditCase
	n := 0
	for _, comps := range []int{1, 3} {
		for _, ht := range []bool{false, true} {
			for tiled := 0; tiled < 2; tiled++ {
				n++
				size := auditSizes[(n*3+2)%len(auditSizes)]
				w, h := size[0], size[1]
				img := auditHalfImage(w, h, comps, n)
				o := Options{Format: FormatJ2K, NumResolutions: 2 + n%4, NumLayers: 1, HighThroughput: ht,
					CodeBlockSize: image.Point{4 + n%3, 6 - n%3},
					HTBlockWidth:  []int{64, 32, 16}[n%3], HTBlockHeight: []int{16, 64, 32}[n%3]}
				if tiled == 1 {
					o.TileSize = image.Point{48, 40}
				}
				area := image.Rect(w/5, h/5, w/5+w/2, h/5+h/2)
				c := &auditCase{
					name:     fmt.Sprintf("half/c=%d/ht=%v/%dx%d/tiled=%d/res=%d", comps, ht, w, h, tiled, o.NumResolutions),
					lossless: true,
					source:   auditHalfBytes(img),
					encode: func() ([]byte, error) {
						oo := o
						var buf bytes.Buffer
						if err := EncodeHalf(&buf, img, &oo); err != nil {
							return nil, err
						}
						return buf.Bytes(), nil
					},
					variants: []auditVariant{
						auditHalfVariant("half", auditCfg(0, 0, nil)),
						auditHalfVariant("half-reduce1", auditCfg(1, 0, nil)),
						auditHalfVariant("half-region", auditCfg(0, 0, &area)),
						auditFloatVariant("float", auditCfg(0, 0, nil)),
						auditIndexVariant(),
					},
				}
				out = append(out, c)
			}
		}
	}
	return out
}

// auditCorpus builds every case once, sequentially: the codestreams are
// encoded with GOMAXPROCS(1), which selects the single-goroutine branch of the
// code-block encoder, and every decode variant is run on its own with nothing
// else in flight. Those results are what the concurrent runs are held to.
func auditCorpus(t testing.TB) []*auditCase {
	t.Helper()
	auditCorpusOnce.Do(func() {
		prev := runtime.GOMAXPROCS(1)
		defer runtime.GOMAXPROCS(prev)

		var cases []*auditCase
		cases = append(cases, auditIntegerCases()...)
		cases = append(cases, auditFloatCases()...)
		cases = append(cases, auditHalfCases()...)
		for _, c := range cases {
			code, err := c.encode()
			if err != nil {
				auditCorpusErr = fmt.Errorf("%s: encode: %w", c.name, err)
				return
			}
			c.code = code
			c.want = make([][]byte, len(c.variants))
			for i, v := range c.variants {
				c.want[i] = auditOutcome(v.run(code))
				if bytes.HasPrefix(c.want[i], []byte(auditErrPrefix)) {
					auditCorpusErrs = append(auditCorpusErrs, c.name+" :: "+v.name+": "+string(c.want[i]))
				}
			}
		}
		auditCorpusVal = cases
	})
	if auditCorpusErr != nil {
		t.Fatalf("building the audit corpus: %v", auditCorpusErr)
	}
	return auditCorpusVal
}

// ---- running ---------------------------------------------------------------

type auditTask struct {
	name string
	run  func() error
}

func auditDiff(got, want []byte) string {
	if len(got) != len(want) {
		return fmt.Sprintf("length %d, want %d", len(got), len(want))
	}
	n, first := 0, -1
	for i := range got {
		if got[i] != want[i] {
			n++
			if first < 0 {
				first = i
			}
		}
	}
	return fmt.Sprintf("%d of %d bytes differ, first at %d (got 0x%02x, want 0x%02x)",
		n, len(got), first, got[first], want[first])
}

func auditDecodeTasks(cases []*auditCase) []auditTask {
	var tasks []auditTask
	for _, c := range cases {
		for i, v := range c.variants {
			c, i, v := c, i, v
			tasks = append(tasks, auditTask{
				name: c.name + " :: " + v.name,
				run: func() error {
					got := auditOutcome(v.run(c.code))
					if !bytes.Equal(got, c.want[i]) {
						return fmt.Errorf("result differs from the sequential result: %s", auditDiff(got, c.want[i]))
					}
					return nil
				},
			})
		}
	}
	return tasks
}

func auditEncodeTasks(cases []*auditCase) []auditTask {
	var tasks []auditTask
	for _, c := range cases {
		c := c
		tasks = append(tasks, auditTask{
			name: c.name + " :: encode",
			run: func() error {
				got, err := c.encode()
				if err != nil {
					return err
				}
				if !bytes.Equal(got, c.code) {
					return fmt.Errorf("codestream differs from the sequential encode: %s", auditDiff(got, c.code))
				}
				return nil
			},
		})
	}
	return tasks
}

// auditRunConcurrent starts workers goroutines together and has each run
// perWorker tasks, walking the task list from its own offset with its own
// stride so that neighbours are always on different inputs.
func auditRunConcurrent(t *testing.T, tasks []auditTask, workers, perWorker int) {
	t.Helper()
	if len(tasks) == 0 {
		t.Fatal("no tasks")
	}
	strides := []int{1, 7, 11, 13, 17, 19, 23, 29, 31, 37}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []string
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			stride := strides[w%len(strides)]
			for i := 0; i < perWorker; i++ {
				task := tasks[(w*len(tasks)/workers+i*stride)%len(tasks)]
				if err := task.run(); err != nil {
					mu.Lock()
					failures = append(failures, task.name+": "+err.Error())
					mu.Unlock()
				}
			}
		}(w)
	}
	close(start)
	wg.Wait()
	for i, f := range failures {
		if i == 12 {
			t.Errorf("... and %d more", len(failures)-i)
			break
		}
		t.Error(f)
	}
	if len(failures) > 0 {
		t.Errorf("%d of %d concurrent operations disagreed with their sequential result", len(failures), workers*perWorker)
	}
}

// auditLoad returns the goroutine count and the tasks each runs. There are
// more goroutines than processors on purpose: the scheduler then moves an
// operation off its P in mid-flight and lets another take the pooled object it
// was last holding, which is the interleaving a use-after-Put needs.
func auditLoad(perWorker int) (workers, n int) {
	workers = 3 * runtime.GOMAXPROCS(0)
	workers = min(max(workers, 8), 48)
	if auditRaceBuild {
		perWorker = (perWorker + 7) / 8
	}
	if testing.Short() {
		perWorker = (perWorker + 1) / 2
	}
	return workers, perWorker
}

// ---- tests -----------------------------------------------------------------

// TestAuditCorpusShape guards the corpus itself: it is only worth anything if
// it really does mix the shapes it claims to.
func TestAuditCorpusShape(t *testing.T) {
	cases := auditCorpus(t)
	variants := 0
	for _, c := range cases {
		variants += len(c.variants)
	}
	t.Logf("%d cases, %d decode variants, %d of which the sequential decoder refuses", len(cases), variants, len(auditCorpusErrs))
	for _, e := range auditCorpusErrs {
		t.Log("refused: " + e)
	}
	if len(auditCorpusErrs) > variants/10 {
		t.Errorf("%d of %d reference decodes are errors; the corpus is not exercising the decoder", len(auditCorpusErrs), variants)
	}
	if len(cases) < 50 {
		t.Errorf("corpus has %d cases, want at least 50", len(cases))
	}
}

// TestAuditLosslessReferenceMatchesSource checks that the sequential reference
// is itself right where that is knowable: a lossless codestream decodes to its
// source. Without it the concurrent tests would only show agreement with
// whatever the sequential path does.
func TestAuditLosslessReferenceMatchesSource(t *testing.T) {
	known16 := 0
	for _, c := range auditCorpus(t) {
		if !c.lossless || c.source == nil {
			continue
		}
		got := c.want[0]
		want := c.source
		if bytes.HasPrefix(got, []byte(auditErrPrefix)) {
			t.Errorf("%s: %s", c.name, got)
			continue
		}
		// The canonical form leads with a one-line description, which differs
		// between a source and its decode (the decode carries a cost, and the
		// three-component source is a wrapper type); compare the samples.
		gi, wi := bytes.IndexByte(got, '\n'), bytes.IndexByte(want, '\n')
		if bytes.Equal(got[gi+1:], want[wi+1:]) {
			continue
		}
		if c.sixteenBit {
			// Not a concurrency defect and not this audit's to fix: Decode
			// returns every 16-bit sample above 32768 one count low. See
			// TestOutOfScope16BitDecodeIsOffByOne in audit_out_of_scope_test.go.
			known16++
			continue
		}
		t.Errorf("%s: lossless decode differs from the source: %s", c.name, auditDiff(got[gi+1:], want[wi+1:]))
	}
	if known16 > 0 {
		t.Logf("%d lossless 16-bit cases differ from their source, by the known off-by-one in createImage", known16)
	}
}

// TestAuditSequentialOrderIndependent runs every decode variant again, one at
// a time, in two orders different from the order the references were made in.
// A pooled object that carries state from one use into the next makes a result
// depend on what ran before it, and that needs no concurrency to show.
func TestAuditSequentialOrderIndependent(t *testing.T) {
	tasks := auditDecodeTasks(auditCorpus(t))
	prev := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(prev)
	bad := 0
	check := func(i int) {
		if err := tasks[i].run(); err != nil {
			bad++
			if bad <= 12 {
				t.Errorf("%s: %v", tasks[i].name, err)
			}
		}
	}
	step := 1
	if auditRaceBuild || testing.Short() {
		step = 5
	}
	for i := len(tasks) - 1; i >= 0; i -= step {
		check(i)
	}
	for i := 0; i < len(tasks); i += step {
		check((i * 101) % len(tasks))
	}
	if bad > 0 {
		t.Errorf("%d results depended on what was decoded before them", bad)
	}
}

// TestAuditSequentialEncodeOrderIndependent is the same for the encoder: every
// case encoded again, in reverse, with the parallel code-block path live, must
// reproduce the bytes the single-goroutine encode wrote.
func TestAuditSequentialEncodeOrderIndependent(t *testing.T) {
	tasks := auditEncodeTasks(auditCorpus(t))
	for i := len(tasks) - 1; i >= 0; i-- {
		if err := tasks[i].run(); err != nil {
			t.Errorf("%s: %v", tasks[i].name, err)
		}
	}
}

// TestAuditConcurrentDecode decodes many different codestreams at once, by
// every decode entry point, and holds each result to its sequential one.
func TestAuditConcurrentDecode(t *testing.T) {
	tasks := auditDecodeTasks(auditCorpus(t))
	workers, n := auditLoad(200)
	auditRunConcurrent(t, tasks, workers, n)
}

// TestAuditConcurrentDecodeHT narrows the same run to the HT codestreams, so
// that every goroutine is contending for the one HT decoder pool.
func TestAuditConcurrentDecodeHT(t *testing.T) {
	var ht []*auditCase
	for _, c := range auditCorpus(t) {
		if bytes.Contains([]byte(c.name), []byte("/ht-")) || bytes.Contains([]byte(c.name), []byte("float32/")) ||
			bytes.Contains([]byte(c.name), []byte("ht=true")) {
			ht = append(ht, c)
		}
	}
	if len(ht) < 20 {
		t.Fatalf("only %d HT cases", len(ht))
	}
	workers, n := auditLoad(200)
	auditRunConcurrent(t, auditDecodeTasks(ht), workers, n)
}

// TestAuditConcurrentEncode encodes many different images at once and compares
// every codestream byte for byte with the single-goroutine encode.
func TestAuditConcurrentEncode(t *testing.T) {
	tasks := auditEncodeTasks(auditCorpus(t))
	workers, n := auditLoad(48)
	auditRunConcurrent(t, tasks, workers, n)
}

// TestAuditConcurrentEncodeAndDecode runs both directions at once: the block
// coders of the two directions share the wavelet scratch pools, and the MQ
// encoder pool is live while the decoders allocate their own.
func TestAuditConcurrentEncodeAndDecode(t *testing.T) {
	cases := auditCorpus(t)
	dec := auditDecodeTasks(cases)
	enc := auditEncodeTasks(cases)
	var tasks []auditTask
	for i := 0; i < len(dec); i++ {
		tasks = append(tasks, dec[i])
		if i%4 == 0 {
			tasks = append(tasks, enc[(i/4)%len(enc)])
		}
	}
	workers, n := auditLoad(160)
	auditRunConcurrent(t, tasks, workers, n)
}

// TestAuditSharedProgressiveHeader reconstructs from several progressive
// decoders that share one parsed header, at once. The header is read-only to
// every decoder; this pins that.
//
// The case is one the progressive decoder reconstructs correctly. It used to
// be the first tiled gray8 HT case, which is written with SOP and PLT, where
// the packet index is six bytes early for each SOP (defect 25): the decoders
// here were sharing a header over packets cut in the wrong places, and
// agreeing with each other about the garbage. That stopped passing when a
// code-block cut that way began to be refused (checkHTPlacement), which is
// how it was noticed.
func TestAuditSharedProgressiveHeader(t *testing.T) {
	var c *auditCase
	for _, k := range auditCorpus(t) {
		if bytes.Contains([]byte(k.name), []byte("gray16/ht-lossless")) && bytes.Contains([]byte(k.name), []byte("tiled=1")) &&
			!k.sopAndPLT && !k.precincts {
			c = k
			break
		}
	}
	if c == nil {
		t.Fatal("no suitable case")
	}
	header, _, err := parseMainHeader(c.code)
	if err != nil {
		t.Fatal(err)
	}
	pkts, err := ExtractPackets(c.code)
	if err != nil {
		t.Fatal(err)
	}
	one := func() ([]byte, error) {
		pd, err := NewProgressiveDecoder(header)
		if err != nil {
			return nil, err
		}
		for _, p := range pkts {
			if err := pd.FeedPacket(p); err != nil {
				return nil, err
			}
		}
		f, err := pd.Reconstruct()
		if err != nil {
			return nil, err
		}
		return auditFloatBytes(f, false), nil
	}
	want, err := one()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := 0; r < 4; r++ {
				got, err := one()
				if err != nil {
					errs <- err
					return
				}
				if !bytes.Equal(got, want) {
					errs <- fmt.Errorf("reconstruction differs: %s", auditDiff(got, want))
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// TestAuditSharedPacketIndex reads one packet index from many goroutines.
func TestAuditSharedPacketIndex(t *testing.T) {
	var c *auditCase
	for _, k := range auditCorpus(t) {
		if bytes.Contains([]byte(k.name), []byte("rgb8/p1-lossless")) {
			c = k
			break
		}
	}
	idx, err := BuildPacketIndex(c.code)
	if err != nil {
		t.Fatal(err)
	}
	addrs := idx.AllAddresses()
	want := make([][]byte, len(addrs))
	for i, a := range addrs {
		if want[i], err = idx.GetPacket(a); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for r := 0; r < 50; r++ {
				i := (g*7 + r*3) % len(addrs)
				got, err := idx.GetPacket(addrs[i])
				if err != nil {
					errs <- err
					return
				}
				if !bytes.Equal(got, want[i]) {
					errs <- fmt.Errorf("packet %d differs", i)
					return
				}
				idx.PacketsForRegion(0, 0, 16+r, 16+g, -1)
				idx.Range(addrs[i])
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// ---- caller-owned objects shared between calls -----------------------------

// TestAuditSharedConfigAndOptions passes one *Config to every concurrent
// decode and one *Options to every concurrent integer and half-float encode.
// Both belong to the caller and are read-only to the library; under -race this
// pins that, and without it every result is still held to its sequential one.
func TestAuditSharedConfigAndOptions(t *testing.T) {
	gray := auditGray(96, 80, 401)
	rgba := auditRGBA(64, 72, 402, false)
	half := auditHalfImage(40, 56, 3, 403)

	shared := &Options{Format: FormatJ2K, Quality: 70, NumResolutions: 4, NumLayers: 2,
		CodeBlockSize: image.Point{X: 5, Y: 5}, TileSize: image.Point{X: 48, Y: 48},
		PrecinctSizes: []PrecinctSize{{WidthExp: 5, HeightExp: 5}}}
	area := image.Rect(8, 8, 56, 40)
	cfg := &Config{DecodeArea: &area, QualityLayers: 1}

	encoders := []func(o *Options) ([]byte, error){
		func(o *Options) ([]byte, error) {
			var b bytes.Buffer
			err := Encode(&b, gray, o)
			return b.Bytes(), err
		},
		func(o *Options) ([]byte, error) {
			var b bytes.Buffer
			err := Encode(&b, rgba, o)
			return b.Bytes(), err
		},
		func(o *Options) ([]byte, error) {
			var b bytes.Buffer
			err := EncodeHalf(&b, half, o)
			return b.Bytes(), err
		},
	}
	decode := func(code []byte, c *Config) ([]byte, error) {
		img, cost, err := DecodeConfigCost(bytes.NewReader(code), c)
		if err != nil {
			return nil, err
		}
		b, err := auditImageBytes(img)
		return append(b, fmt.Sprintf(" cost=%+v", cost)...), err
	}

	// Sequential references, each from private copies of the shared objects.
	wantCode := make([][]byte, len(encoders))
	wantImg := make([][]byte, 2)
	for i, enc := range encoders {
		o := *shared
		o.PrecinctSizes = append([]PrecinctSize(nil), shared.PrecinctSizes...)
		code, err := enc(&o)
		if err != nil {
			t.Fatalf("reference encode %d: %v", i, err)
		}
		wantCode[i] = code
	}
	for i := range wantImg {
		a := area
		img, err := decode(wantCode[i], &Config{DecodeArea: &a, QualityLayers: 1})
		if err != nil {
			t.Fatalf("reference decode %d: %v", i, err)
		}
		wantImg[i] = img
	}

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	start := make(chan struct{})
	for g := 0; g < 24; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			<-start
			for r := 0; r < 6; r++ {
				i := (g + r) % len(encoders)
				code, err := encoders[i](shared)
				if err != nil {
					errs <- err
					return
				}
				if !bytes.Equal(code, wantCode[i]) {
					errs <- fmt.Errorf("encode %d with the shared Options: %s", i, auditDiff(code, wantCode[i]))
					return
				}
				j := (g + r) % len(wantImg)
				img, err := decode(wantCode[j], cfg)
				if err != nil {
					errs <- err
					return
				}
				if !bytes.Equal(img, wantImg[j]) {
					errs <- fmt.Errorf("decode %d with the shared Config: %s", j, auditDiff(img, wantImg[j]))
					return
				}
			}
		}(g)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// TestAuditEncodeFloatLeavesOptionsAlone: the Options a caller passes are the
// caller's. EncodeHalf copies them before forcing Lossless and says why;
// EncodeFloat writes Lossless = true through the caller's pointer.
//
// Sequentially that means an Encode which follows an EncodeFloat with the same
// Options silently becomes lossless. Concurrently it is a data race, and an
// integer Encode already in flight can read Lossless as false when it writes
// its COD marker and as true when it picks its wavelet.
func TestAuditEncodeFloatLeavesOptionsAlone(t *testing.T) {
	gray := auditGray(64, 48, 501)
	fimg := auditFloatImage(24, 24, 1, 502)

	o := DefaultOptions()
	o.Format = FormatJ2K
	before := *o

	var want bytes.Buffer
	if err := Encode(&want, gray, o); err != nil {
		t.Fatal(err)
	}
	var f bytes.Buffer
	if err := EncodeFloat(&f, fimg, o); err != nil {
		t.Fatal(err)
	}
	if o.Lossless != before.Lossless {
		t.Errorf("EncodeFloat changed the caller's Options: Lossless is now %v, was %v", o.Lossless, before.Lossless)
	}
	var got bytes.Buffer
	if err := Encode(&got, gray, o); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want.Bytes()) {
		t.Errorf("the same Encode call wrote %d bytes before an EncodeFloat that shared its Options and %d after",
			want.Len(), got.Len())
	}
}

// TestAuditEncodeFloatSharedOptionsConcurrent is the concurrent form: integer
// encodes and float encodes sharing one Options, each held to the codestream
// it writes alone. With -race the write in EncodeFloat is reported directly.
func TestAuditEncodeFloatSharedOptionsConcurrent(t *testing.T) {
	gray := auditGray(64, 48, 503)
	fimg := auditFloatImage(24, 24, 1, 504)

	newOpts := func() *Options {
		o := DefaultOptions()
		o.Format = FormatJ2K
		return o
	}
	var wantGray, wantFloat bytes.Buffer
	if err := Encode(&wantGray, gray, newOpts()); err != nil {
		t.Fatal(err)
	}
	if err := EncodeFloat(&wantFloat, fimg, newOpts()); err != nil {
		t.Fatal(err)
	}

	shared := newOpts()
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	start := make(chan struct{})
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			<-start
			for r := 0; r < 4; r++ {
				var b bytes.Buffer
				if g%2 == 0 {
					if err := Encode(&b, gray, shared); err != nil {
						errs <- err
						return
					}
					if !bytes.Equal(b.Bytes(), wantGray.Bytes()) {
						errs <- fmt.Errorf("integer encode sharing Options with EncodeFloat wrote %d bytes, %d alone",
							b.Len(), wantGray.Len())
						return
					}
					continue
				}
				if err := EncodeFloat(&b, fimg, shared); err != nil {
					errs <- err
					return
				}
				if !bytes.Equal(b.Bytes(), wantFloat.Bytes()) {
					errs <- fmt.Errorf("float encode: %s", auditDiff(b.Bytes(), wantFloat.Bytes()))
					return
				}
			}
		}(g)
	}
	close(start)
	wg.Wait()
	close(errs)
	n := 0
	for err := range errs {
		if n++; n <= 3 {
			t.Error(err)
		}
	}
}

// TestAuditProgressiveMatchesFullDecode ties the progressive decoder's
// reference to something outside itself. It has its own code-block loop and
// its own pooled-decoder call site, which no comparison against the source
// reaches; fed every packet of a single-layer codestream it must reconstruct
// the samples DecodeFloat returns.
func TestAuditProgressiveMatchesFullDecode(t *testing.T) {
	find := func(c *auditCase, name string) []byte {
		for i, v := range c.variants {
			if v.name == name {
				return c.want[i]
			}
		}
		return nil
	}
	payload := func(b []byte) (string, []byte) {
		i := bytes.IndexByte(b, '\n')
		return string(b[:i]), b[i+1:]
	}
	compared, ht, known := 0, 0, 0
	for _, c := range auditCorpus(t) {
		prog, full := find(c, "progressive"), find(c, "float")
		if prog == nil || full == nil || bytes.HasPrefix(prog, []byte(auditErrPrefix)) || bytes.HasPrefix(full, []byte(auditErrPrefix)) {
			continue
		}
		if c.precincts || c.sopAndPLT {
			// Not concurrency defects and not this audit's to fix: the
			// progressive decoder misplaces code-blocks under an explicit
			// precinct partition, and the packet index mislocates packets when
			// SOP and PLT are both written. Both fail alone; see
			// TestOutOfScopeProgressiveWithPrecincts and
			// TestOutOfScopePacketIndexWithSOPAndPLT.
			known++
			continue
		}
		ph, pp := payload(prog)
		_, fp := payload(full)
		if len(pp) != len(fp) {
			// The progressive decoder settled on a reduced resolution; not
			// comparable sample for sample.
			t.Logf("%s: progressive reconstruction is %s, not full size; skipped", c.name, ph)
			continue
		}
		compared++
		if bytes.Contains([]byte(c.name), []byte("/ht-")) {
			ht++
		}
		if !bytes.Equal(pp, fp) {
			t.Errorf("%s: progressive reconstruction differs from DecodeFloat: %s", c.name, auditDiff(pp, fp))
		}
	}
	t.Logf("%d cases compared, %d of them HT; %d left out for the two known progressive defects", compared, ht, known)
	if compared < 10 || ht < 5 {
		t.Errorf("only %d cases (%d HT) were comparable; the progressive reference is not anchored", compared, ht)
	}
}

// TestAuditProgressiveMultiLayerRepeatable: Reconstruct walks its received
// packets by ranging over a map. For a single quality layer the order does not
// matter, because each code-block is written by one packet. With several
// layers the packets of a code-block overwrite one another, so the image is
// whichever layer the map happened to yield last, and two reconstructions of
// the same packets differ.
//
// This is the sequential cousin of a result that depends on which goroutine
// finished first. It says nothing about whether any of the results is right:
// a packet of a later layer cannot be decoded on its own at all.
func TestAuditProgressiveMultiLayerRepeatable(t *testing.T) {
	img := auditGray(96, 80, 601)
	var buf bytes.Buffer
	o := &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 4, NumLayers: 3}
	if err := Encode(&buf, img, o); err != nil {
		t.Fatal(err)
	}
	run := auditProgressiveVariant("progressive", 1).run
	distinct := map[string]bool{}
	const runs = 24
	for i := 0; i < runs; i++ {
		got, err := run(buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		distinct[string(got)] = true
	}
	if len(distinct) != 1 {
		t.Errorf("%d reconstructions of the same packets of a 3-layer codestream gave %d different images", runs, len(distinct))
	}
}

// ---- contract questions, off by default ------------------------------------
//
// The two tests below show behaviour that is a defect only if the type is
// meant to allow it, which its documentation does not say either way. They run
// when J2K_AUDIT_CONTRACT is set.

func auditContract(t *testing.T) {
	t.Helper()
	if os.Getenv("J2K_AUDIT_CONTRACT") == "" {
		t.Skip("a contract question rather than a defect; set J2K_AUDIT_CONTRACT=1 to run")
	}
}

// TestAuditContractPacketIndexKeepsInput: BuildPacketIndex keeps views of the
// codestream it was given, and GetPacket copies out of them later. A caller
// that reuses the buffer after building the index gets the new contents.
func TestAuditContractPacketIndexKeepsInput(t *testing.T) {
	auditContract(t)
	var buf bytes.Buffer
	if err := Encode(&buf, auditGray(64, 64, 602), &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 3}); err != nil {
		t.Fatal(err)
	}
	cs := append([]byte(nil), buf.Bytes()...)
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	addr := idx.AllAddresses()[1]
	before, err := idx.GetPacket(addr)
	if err != nil {
		t.Fatal(err)
	}
	for i := range cs {
		cs[i] = 0xEE
	}
	after, err := idx.GetPacket(addr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("GetPacket returned different bytes once the caller had reused the slice it gave BuildPacketIndex")
	}
}

// TestAuditContractProgressiveFeedWhileReconstructing feeds one progressive
// decoder from one goroutine while another reconstructs from it, which is the
// arrangement its purpose suggests. Run it with -race: FeedPacket writes the
// packet map that Reconstruct ranges over. Without the detector the runtime
// may stop the process with "concurrent map iteration and map write".
func TestAuditContractProgressiveFeedWhileReconstructing(t *testing.T) {
	auditContract(t)
	var buf bytes.Buffer
	o := &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 5, HighThroughput: true}
	if err := Encode(&buf, auditGray(128, 128, 603), o); err != nil {
		t.Fatal(err)
	}
	pd, err := NewProgressiveDecoderFromCodestream(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	pkts, err := ExtractPackets(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for _, p := range pkts {
			pd.FeedPacket(p)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 8; i++ {
			pd.Reconstruct()
		}
	}()
	wg.Wait()
}

// TestAuditFirstLayerIsNotEmpty anchors the one thing about a multi-layer
// codestream that no comparison with the source can see: where the layer
// boundaries fall. They come from the truncation points the MQ coder records,
// which live on a pooled T1; if they are lost, every code-block lands whole in
// the last layer, the full decode is still exact, and the first layer decodes
// to a flat image.
func TestAuditFirstLayerIsNotEmpty(t *testing.T) {
	checked := 0
	for _, c := range auditCorpus(t) {
		for i, v := range c.variants {
			if v.name != "layers1" || bytes.HasPrefix(c.want[i], []byte(auditErrPrefix)) {
				continue
			}
			payload := c.want[i][bytes.IndexByte(c.want[i], '\n')+1:]
			var seen [256]bool
			distinct := 0
			for _, b := range payload {
				if !seen[b] {
					seen[b] = true
					distinct++
				}
			}
			checked++
			if distinct < 8 {
				t.Errorf("%s: the first quality layer decodes to an image with %d distinct byte values; it carries no data", c.name, distinct)
			}
		}
	}
	if checked < 8 {
		t.Errorf("only %d multi-layer cases", checked)
	}
}
