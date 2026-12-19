package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// Codestreams holding fewer coding passes than their bit-planes allow, which
// is the normal state of a lossy JPEG 2000 file: a rate or quality target makes
// the encoder discard the trailing passes of most code-blocks, and a file with
// several quality layers holds fewer passes still in each prefix of them.
//
// Every expected value here is OpenJPEG's. The codestreams under
// testdata/truncated were written by opj_compress 2.5.4 and each reference
// raster is opj_decompress's decode of the same file, with "-l k" for the
// first k quality layers; testdata/truncated/README.md gives the command for
// each and regen.sh rebuilds them. Nothing this library wrote is involved, so
// these are not round trips.

// truncFixture is one codestream under testdata/truncated.
type truncFixture struct {
	name       string
	comps      int
	layers     int  // quality layers the codestream holds
	reversible bool // 5/3, so every step of the decode is integer arithmetic
	signed     bool
}

var truncFixtures = []truncFixture{
	// 8-bit gray, 9/7. The first keeps every coding pass: it is the control,
	// and decoded within the bound before truncation was handled at all.
	{name: "g8_i", comps: 1, layers: 1},
	{name: "g8_i_r10", comps: 1, layers: 1},
	{name: "g8_i_q40", comps: 1, layers: 1},
	{name: "g8_i_r20_8_2", comps: 1, layers: 3},
	{name: "g8_i_q30_40_50", comps: 1, layers: 3},
	// 8-bit gray, 5/3.
	{name: "g8_r_r20_8_2", comps: 1, layers: 3, reversible: true},
	{name: "g8_r_r12", comps: 1, layers: 1, reversible: true},
	// Code-block styles the block decoder has to honor while it counts passes:
	// reset, vertically causal context and segmentation symbols in three 5/3
	// layers, and those with predictable termination in a 9/7 file cut short.
	{name: "g8_r_m42_r20_8_2", comps: 1, layers: 3, reversible: true},
	{name: "g8_i_m58_r10", comps: 1, layers: 1},
	// Four tiles.
	{name: "g8_r_t48x32_r12", comps: 1, layers: 1, reversible: true},
	{name: "g8_i_t48x32_r8", comps: 1, layers: 1},
	// Three components: with the reversible color transform, with none, and
	// with the irreversible one.
	{name: "rgb8_r_r24_12_6", comps: 3, layers: 3, reversible: true},
	{name: "rgb8_i_q28_34_40_rlcp_nomct", comps: 3, layers: 3},
	{name: "rgb8_i_r12", comps: 3, layers: 1},
	// 16-bit over the whole range, and signed 12-bit.
	{name: "g16_i_r6", comps: 1, layers: 1},
	{name: "s12_i_r4", comps: 1, layers: 1, signed: true},
}

// truncOracleBound widens the bound for a fixture OpenJPEG itself decodes less
// exactly than one count.
//
// OpenJPEG runs the 9/7 synthesis in 32-bit floats, whose 24-bit significand
// leaves about eight fractional bits beside a 16-bit sample. Measured on the
// same 16-bit source encoded with every pass kept ("opj_compress -I"),
// OpenJPEG's decode is 0.84 counts RMS from the source and biased by +0.11,
// where this library's is 0.18 and unbiased, and the two differ from each
// other by up to 3. The truncated fixture differs by up to 3 as well, on the
// same number of samples. Three counts in 65536 still separates a correct
// decode from the defect, which moved these samples by hundreds.
var truncOracleBound = map[string]int{
	"g16_i_r6": 3,
}

// truncShortfall is a fixture this decoder does not yet bring within its
// bound, for a reason that is not the handling of truncated passes.
type truncShortfall struct {
	bound int    // the looser bound it is held to meanwhile; 0 for none
	why   string // what is wrong, and how it was told apart from truncation
}

// truncKnownShortfalls is a ratchet, checked in both directions like
// isoKnownFailures. A fixture outside its bound that is not listed fails the
// test. A fixture that is listed and comes within its bound also fails the
// test, so that whoever fixes the defect named here removes the entry and the
// fixture then holds the decoder to the bound. An entry is a debt, not an
// exemption.
var truncKnownShortfalls = map[string]truncShortfall{
	"rgb8_i_r12": {3, "the irreversible color transform is applied to components already rounded to integers, and its " +
		"result is rounded with int32(v + 0.5), which rounds a negative value up. The same source encoded with " +
		"every pass kept (opj_compress -I) decodes 409 of 4608 samples more than one count from OpenJPEG, by up " +
		"to 3 and half a count high on average; this fixture does the same on 435. The three components without " +
		"the color transform (rgb8_i_q28_34_40_rlcp_nomct) are within one count"},
	"g8_i_t48x32_r8": {0, "an irreversible tile away from the image origin is reconstructed wrongly whether or not " +
		"anything is truncated: the same source in the same four tiles with every pass kept (opj_compress -I -t 48,32) " +
		"decodes 2768 of 6144 samples more than one count from OpenJPEG, by up to 27, and this fixture 2760, by up " +
		"to 26. The reversible tiles (g8_r_t48x32_r12) are exact"},
}

// bound is how far a sample may be from OpenJPEG's.
//
// A reversible codestream is decoded in integers from end to end: the block
// decoder's magnitudes, the 5/3 synthesis and the reversible color transform
// are all exact, so two decoders that reconstruct a truncated coefficient at
// the same point must agree on every sample, truncated or not.
//
// An irreversible one goes through the 9/7 synthesis in floating point and
// ends in a rounding to the nearest integer. OpenJPEG does that arithmetic in
// 32-bit floats and this library in 64-bit, so a value that lands within a
// rounding error of a half is rounded differently by the two. That is worth
// one count and no more at 8 and 12 bits; see truncOracleBound for 16.
func (f truncFixture) bound() int {
	if f.reversible {
		return 0
	}
	if b, ok := truncOracleBound[f.name]; ok {
		return b
	}
	return 1
}

// refStem names the reference of the first k quality layers; k = 0 is the
// whole codestream.
func (f truncFixture) refStem(k int) string {
	if k == 0 {
		return f.name
	}
	return fmt.Sprintf("%s.l%d", f.name, k)
}

func truncPath(name string) string {
	return filepath.Join("testdata", "truncated", name)
}

// truncReference reads OpenJPEG's decode of a fixture, one plane per
// component.
func truncReference(t *testing.T, f truncFixture, k int) (planes [][]int32, w, h int) {
	t.Helper()
	for c := 0; c < f.comps; c++ {
		p, pw, ph, err := readPGX(truncPath(fmt.Sprintf("%s_%d.pgx", f.refStem(k), c)))
		if err != nil {
			t.Fatal(err)
		}
		if c > 0 && (pw != w || ph != h) {
			t.Fatalf("%s: component %d is %dx%d, component 0 is %dx%d", f.refStem(k), c, pw, ph, w, h)
		}
		planes, w, h = append(planes, p), pw, ph
	}
	return planes, w, h
}

// truncClip clips each plane to the range its component's precision and sign
// allow. A lossy decode overshoots that range at a sharp edge; the component
// planes this library hands its float and half paths keep the overshoot, and
// OpenJPEG clips it before writing a file that could not hold it anyway.
func truncClip(planes [][]int32, hdr *codestream.Header) {
	for c, p := range planes {
		ci := hdr.ComponentInfo[c]
		lo, hi := int32(0), int32(1)<<uint(ci.Precision())-1
		if ci.IsSigned() {
			lo, hi = -(int32(1) << uint(ci.Precision()-1)), int32(1)<<uint(ci.Precision()-1)-1
		}
		for i, v := range p {
			p[i] = clampInt32(v, lo, hi)
		}
	}
}

// truncDecoder parses a fixture's headers.
func truncDecoder(t *testing.T, data []byte) *decoder {
	t.Helper()
	d := newDecoder(bytes.NewReader(data))
	if err := d.readFormat(); err != nil {
		t.Fatal(err)
	}
	if err := d.parseCodestream(); err != nil {
		t.Fatal(err)
	}
	return d
}

// truncPlanes decodes a codestream to its component planes at their own
// precision and sign, which is the form the references are in.
func truncPlanes(t *testing.T, data []byte, cfg *Config) (planes [][]int32, w, h int) {
	t.Helper()
	d := truncDecoder(t, data)
	planes, w, h, err := d.decodePlanes(cfg)
	if err != nil {
		t.Fatal(err)
	}
	truncClip(planes, d.header)
	return planes, w, h
}

// truncInt16Planes decodes a signed codestream through DecodeInt16Config and
// returns its samples as component planes.
func truncInt16Planes(t *testing.T, data []byte, cfg *Config) (planes [][]int32, w, h int) {
	t.Helper()
	img, err := DecodeInt16Config(bytes.NewReader(data), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, comp := range img.Components {
		p := make([]int32, len(comp))
		for i, v := range comp {
			p[i] = int32(v)
		}
		planes = append(planes, p)
	}
	return planes, img.Width, img.Height
}

// truncImagePlanes decodes an unsigned codestream through DecodeConfig and
// returns its samples as component planes.
func truncImagePlanes(t *testing.T, data []byte, cfg *Config) (planes [][]int32, w, h int) {
	t.Helper()
	img, err := DecodeConfig(bytes.NewReader(data), cfg)
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	w, h = b.Dx(), b.Dy()
	switch m := img.(type) {
	case *image.Gray:
		p := make([]int32, w*h)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				p[y*w+x] = int32(m.GrayAt(b.Min.X+x, b.Min.Y+y).Y)
			}
		}
		return [][]int32{p}, w, h
	case *image.Gray16:
		p := make([]int32, w*h)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				p[y*w+x] = int32(m.Gray16At(b.Min.X+x, b.Min.Y+y).Y)
			}
		}
		return [][]int32{p}, w, h
	case *image.RGBA:
		planes = [][]int32{make([]int32, w*h), make([]int32, w*h), make([]int32, w*h)}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				c := m.RGBAAt(b.Min.X+x, b.Min.Y+y)
				planes[0][y*w+x], planes[1][y*w+x], planes[2][y*w+x] = int32(c.R), int32(c.G), int32(c.B)
			}
		}
		return planes, w, h
	}
	t.Fatalf("DecodeConfig returned a %T, which this test does not unpack", img)
	return nil, 0, 0
}

// truncProgressivePlanes feeds a ProgressiveDecoder every packet of a
// codestream, or with k > 0 only those of its first k quality layers, and
// returns what it reconstructs.
func truncProgressivePlanes(t *testing.T, data []byte, k int) (planes [][]int32, w, h int) {
	t.Helper()
	packets, err := ExtractPackets(data)
	if err != nil {
		t.Fatal(err)
	}
	pd, err := NewProgressiveDecoderFromCodestream(data)
	if err != nil {
		t.Fatal(err)
	}
	fed := 0
	for _, p := range packets {
		if k > 0 && int(p.Address.Layer) >= k {
			continue
		}
		if err := pd.FeedPacket(p); err != nil {
			t.Fatal(err)
		}
		fed++
	}
	if fed == 0 {
		t.Fatal("no packet was fed")
	}
	img, err := pd.Reconstruct()
	if err != nil {
		t.Fatal(err)
	}
	for _, comp := range img.Components {
		p := make([]int32, len(comp))
		for i, v := range comp {
			p[i] = int32(v)
		}
		planes = append(planes, p)
	}
	truncClip(planes, pd.header)
	return planes, img.Width, img.Height
}

// truncDiff summarizes how a decode differs from its reference.
type truncDiff struct {
	samples int
	differ  int // samples that are not equal
	beyond  int // samples further apart than the bound
	peak    int // largest absolute difference
}

func truncCompare(t *testing.T, got, want [][]int32, gw, gh, ww, wh, bound int) truncDiff {
	t.Helper()
	if gw != ww || gh != wh || len(got) != len(want) {
		t.Fatalf("decoded %d planes of %dx%d, the reference is %d planes of %dx%d",
			len(got), gw, gh, len(want), ww, wh)
	}
	var d truncDiff
	for c := range want {
		if len(got[c]) != len(want[c]) {
			t.Fatalf("component %d: %d samples decoded, the reference has %d", c, len(got[c]), len(want[c]))
		}
		for i, v := range want[c] {
			e := int(got[c][i]) - int(v)
			if e < 0 {
				e = -e
			}
			d.samples++
			if e > 0 {
				d.differ++
			}
			if e > bound {
				d.beyond++
			}
			if e > d.peak {
				d.peak = e
			}
		}
	}
	return d
}

// truncHold holds one decode of a fixture to its bound, or to its entry in
// truncKnownShortfalls.
func truncHold(t *testing.T, f truncFixture, got, want [][]int32, gw, gh, ww, wh int) {
	t.Helper()
	d := truncCompare(t, got, want, gw, gh, ww, wh, f.bound())
	known, listed := truncKnownShortfalls[f.name]
	switch {
	case !listed && d.beyond > 0:
		t.Errorf("%d of %d samples are more than %d from OpenJPEG's decode (peak difference %d, %d samples differ at all)",
			d.beyond, d.samples, f.bound(), d.peak, d.differ)
	case listed && d.beyond == 0:
		t.Errorf("every sample is now within %d of OpenJPEG's decode; remove %s from truncKnownShortfalls (it was listed as: %s)",
			f.bound(), f.name, known.why)
	case listed && known.bound > 0 && d.peak > known.bound:
		t.Errorf("peak difference %d from OpenJPEG's decode, above the %d this known shortfall is held to (%d of %d samples are more than %d away)",
			d.peak, known.bound, d.beyond, d.samples, f.bound())
	}
}

// truncLayerLimits lists the quality-layer limits a fixture is decoded at: 0,
// meaning all of them, and every proper prefix.
func truncLayerLimits(f truncFixture) []int {
	limits := []int{0}
	for k := 1; k < f.layers; k++ {
		limits = append(limits, k)
	}
	return limits
}

func truncSubtestName(f truncFixture, k int) string {
	if k == 0 {
		return f.name
	}
	return fmt.Sprintf("%s/first_%d_of_%d_layers", f.name, k, f.layers)
}

func truncConfig(k int) *Config {
	if k == 0 {
		return nil
	}
	return &Config{QualityLayers: k}
}

// TestTruncatedPassesMatchOpenJPEG decodes each fixture, whole and limited to
// each prefix of its quality layers with Config.QualityLayers, and holds every
// sample to OpenJPEG's decode of the same thing: exactly for a reversible
// codestream and within one count for an irreversible one (see bound).
//
// A decoder that runs every coding pass of every bit-plane whatever the packet
// headers say fails this on every fixture but the control and the one that
// loses only passes that code nothing. Measured on the decoder as it was,
// 5660 of the 6144 samples of g8_i_r10 differed from OpenJPEG's, 4692 of them
// by more than one count and by up to 24.
func TestTruncatedPassesMatchOpenJPEG(t *testing.T) {
	for _, f := range truncFixtures {
		data, err := os.ReadFile(truncPath(f.name + ".j2k"))
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range truncLayerLimits(f) {
			t.Run(truncSubtestName(f, k), func(t *testing.T) {
				want, ww, wh := truncReference(t, f, k)
				got, gw, gh := truncPlanes(t, data, truncConfig(k))
				truncHold(t, f, got, want, gw, gh, ww, wh)
			})
		}
	}
}

// TestTruncatedPassesThroughDecodeConfig makes the same comparison through the
// public integer API, which is what a caller gets: DecodeConfig, and for the
// signed fixture DecodeInt16Config, since the image types DecodeConfig returns
// have no signed sample to put it in.
func TestTruncatedPassesThroughDecodeConfig(t *testing.T) {
	for _, f := range truncFixtures {
		data, err := os.ReadFile(truncPath(f.name + ".j2k"))
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range truncLayerLimits(f) {
			t.Run(truncSubtestName(f, k), func(t *testing.T) {
				want, ww, wh := truncReference(t, f, k)
				decode := truncImagePlanes
				if f.signed {
					decode = truncInt16Planes
				}
				got, gw, gh := decode(t, data, truncConfig(k))
				truncHold(t, f, got, want, gw, gh, ww, wh)
			})
		}
	}
}

// TestTruncatedPassesThroughProgressiveDecoder makes the same comparison
// through ProgressiveDecoder, which decodes whatever packets it has been fed:
// all of them, and for a codestream with several quality layers the packets of
// each prefix of its layers, which must reconstruct what "opj_decompress -l k"
// does.
//
// It used to read every packet as if it were a first layer and decode every
// pass of every block it named. Measured on the decoder as it was, feeding it
// all eighteen packets of g8_i_r20_8_2 left 6137 of 6144 samples more than one
// count from OpenJPEG's decode, by up to 215.
func TestTruncatedPassesThroughProgressiveDecoder(t *testing.T) {
	for _, f := range truncFixtures {
		data, err := os.ReadFile(truncPath(f.name + ".j2k"))
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range truncLayerLimits(f) {
			t.Run(truncSubtestName(f, k), func(t *testing.T) {
				want, ww, wh := truncReference(t, f, k)
				got, gw, gh := truncProgressivePlanes(t, data, k)
				truncHold(t, f, got, want, gw, gh, ww, wh)
			})
		}
	}
}

// TestTruncatedFixturesAreTruncated checks the fixtures have the signal the
// tests above depend on: the control holds every coding pass of every
// code-block, and each of the others, whole and at every layer limit, holds at
// least one code-block with fewer passes than its bit-planes allow. A fixture
// OpenJPEG happened to write in full would pass those tests on any decoder.
func TestTruncatedFixturesAreTruncated(t *testing.T) {
	for _, f := range truncFixtures {
		data, err := os.ReadFile(truncPath(f.name + ".j2k"))
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range truncLayerLimits(f) {
			d := truncDecoder(t, data)
			if _, _, _, err := d.decodePlanes(truncConfig(k)); err != nil {
				t.Fatal(err)
			}
			control := f.name == "g8_i"
			switch {
			case d.mqBlocks == 0:
				t.Errorf("%s: no code-block was decoded", truncSubtestName(f, k))
			case control && d.truncatedBlocks != 0:
				t.Errorf("%s: %d of %d code-blocks are truncated; the control is meant to keep every pass",
					truncSubtestName(f, k), d.truncatedBlocks, d.mqBlocks)
			case !control && d.truncatedBlocks == 0:
				t.Errorf("%s: none of its %d code-blocks is truncated, so it tests nothing here",
					truncSubtestName(f, k), d.mqBlocks)
			}
		}
	}
}
