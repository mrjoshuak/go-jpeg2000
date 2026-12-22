package jpeg2000

import (
	"bytes"
	"errors"
	"image"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// raiseQCDExponents returns the codestream with every exponent of its main
// QCD moved by n (A.6.4): one byte a subband with the exponent in its top
// five bits for the style with no quantization, two bytes a subband with it
// in the top five of the sixteen for the scalar expounded style.
//
// Raising an exponent by one raises M_b, the number of magnitude bit-planes
// the subband declares (ISO/IEC 15444-1 Equation E-2), by one, and changes
// nothing else of the file. An HT code-block's cleanup pass then sits one
// bit-plane higher. For the expounded style it also halves the step size
// (Equation E-3), so the coefficients are twice as many steps of half the
// size and the image is the one the unedited file holds.
func raiseQCDExponents(t *testing.T, cs []byte, n int) []byte {
	t.Helper()
	pos, size := mainSegment(t, cs, codestream.QCD)
	out := append([]byte(nil), cs...)
	stride := 1
	switch style := cs[pos+4] & 0x1f; style {
	case 0:
	case 2:
		stride = 2
	default:
		t.Fatalf("the QCD has style %d, which this does not edit", style)
	}
	for i := pos + 5; i < pos+size; i += stride {
		if e := int(out[i]>>3) + n; e < 0 || e > 31 {
			t.Fatalf("subband %d: an exponent of %d does not fit its five bits", (i-pos-5)/stride, e)
		}
		out[i] = byte(int(out[i]) + n<<3)
	}
	return out
}

// TestHTCleanupPassAboveTheLowestBitPlaneIsPlaced holds the decode of an HT
// code-block whose cleanup pass ends above its lowest bit-plane, which is how
// an HT encoder working to a rate leaves a block.
//
// Where the pass sits is in ISO/IEC 15444-15: it yields N_b = S_blk + 1
// magnitude bits (7.6), S_blk being the planes the packet header counts as
// skipped (B.3), and those are Part 1's magnitude bits, the i-th worth
// 2^(M_b - i) (ISO/IEC 15444-1 Equation E-1). So what the pass decodes is
// worth 2^(M_b - N_b) times itself, and a coefficient whose low planes were
// not decoded is reconstructed inside the interval they leave (Equations E-6
// and E-8). entropy.HTDecoder.DecodePlaced quotes the clauses.
//
// No encoder here writes such a block, so the files are OpenJPH's with every
// exponent of the QCD raised by one, two and three: every block then has two,
// three and four planes left where it had one. The images they are held to
// are ojph_expand 0.33.0's decodes of the same edited files (testdata/README);
// opj_decompress 2.5.4 returns the same samples from the reversible ones and
// differs in 2 of 1,920, by one, from the irreversible ones, as it does on
// the unedited file. Those two are a check and not two witnesses: the HT
// block decoders of OpenJPEG, OpenJPH and Grok carry one notice (Aous Naman,
// Kakadu Software, The University of New South Wales). What they are checked
// against is the clauses above.
//
// The reversible decode has to be the reference's sample for sample, from
// every entry point that returns samples. The irreversible one is held to
// what the unedited file meets against its own reference image.
//
// Before, the decoder did not read the count: it returned the unedited
// file's image for every one of these, with no error. Then it refused them.
func TestHTCleanupPassAboveTheLowestBitPlaneIsPlaced(t *testing.T) {
	type planes struct {
		name string
		pix  []int
		w, h int
	}
	clip := func(v float64) int {
		switch {
		case v < 0:
			return 0
		case v > 255:
			return 255
		}
		return int(v + 0.5)
	}
	fromFloat := func(name string, f *FloatImage, err error) planes {
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		p := planes{name: name, w: f.Width, h: f.Height}
		for _, v := range f.Components[0] {
			p.pix = append(p.pix, clip(float64(v)))
		}
		return p
	}
	fromImage := func(name string, img image.Image, err error) planes {
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		g, ok := img.(*image.Gray)
		if !ok {
			t.Fatalf("%s: returned %T", name, img)
		}
		p := planes{name: name, w: g.Rect.Dx(), h: g.Rect.Dy()}
		for y := g.Rect.Min.Y; y < g.Rect.Max.Y; y++ {
			for x := g.Rect.Min.X; x < g.Rect.Max.X; x++ {
				p.pix = append(p.pix, int(g.GrayAt(x, y).Y))
			}
		}
		return p
	}
	progressive := func(cs []byte) (*FloatImage, error) {
		pd, err := NewProgressiveDecoderFromCodestream(cs)
		if err != nil {
			return nil, err
		}
		pkts, err := ExtractPackets(cs)
		if err != nil {
			return nil, err
		}
		for _, p := range pkts {
			if err := pd.FeedPacket(p); err != nil {
				return nil, err
			}
		}
		return pd.Reconstruct()
	}
	// The whole image, from every entry point that returns one.
	whole := func(cs []byte) []planes {
		r := func() *bytes.Reader { return bytes.NewReader(cs) }
		var out []planes
		img, err := Decode(r())
		out = append(out, fromImage("Decode", img, err))
		img, err = DecodeConfig(r(), &Config{})
		out = append(out, fromImage("DecodeConfig", img, err))
		img, _, err = DecodeConfigCost(r(), nil)
		out = append(out, fromImage("DecodeConfigCost", img, err))
		f, err := DecodeFloat(r())
		out = append(out, fromFloat("DecodeFloat", f, err))
		f, err = DecodeFloatConfig(r(), &Config{QualityLayers: 1})
		out = append(out, fromFloat("DecodeFloatConfig with a layer limit", f, err))
		f, err = progressive(cs)
		out = append(out, fromFloat("ProgressiveDecoder fed every packet", f, err))
		return out
	}
	// How far a decode is from a reference image: samples that differ, and
	// the most any does.
	distance := func(got planes, want []byte, w, h int) (differ, peak int) {
		if got.w != w || got.h != h || len(got.pix) != len(want) {
			t.Fatalf("%s: %dx%d with %d samples, the reference is %dx%d", got.name, got.w, got.h, len(got.pix), w, h)
		}
		for i, v := range got.pix {
			d := v - int(want[i])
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
		return differ, peak
	}

	src, w, h := readOraclePGM(t, "ht-placement.pgm")

	// Reversible: the reference's samples, and not the unedited file's.
	rev := readOracle(t, "ht-placement-rev.j2c")
	for _, p := range whole(rev) {
		if differ, _ := distance(p, src, w, h); differ != 0 {
			t.Fatalf("%s: the unedited file does not decode to its source (%d samples)", p.name, differ)
		}
	}
	for up := 1; up <= 3; up++ {
		cs := raiseQCDExponents(t, rev, up)
		want, ww, wh := readOraclePGM(t, "ht-placement-rev-up"+string(rune('0'+up))+".pgm")
		moved := 0
		for i := range want {
			if want[i] != src[i] {
				moved++
			}
		}
		if moved < len(want)*9/10 {
			t.Fatalf("%d planes up: the reference image differs from the source in only %d of %d samples, so it would not tell a block placed from one that is not", up, moved, len(want))
		}
		for _, p := range whole(cs) {
			if differ, peak := distance(p, want, ww, wh); differ != 0 {
				t.Errorf("reversible, %d planes up, %s: %d of %d samples differ from the reference's, by at most %d", up, p.name, differ, len(want), peak)
			}
		}
		// A region is a piece of the same image.
		area := image.Rect(5, 7, 37, 29)
		img, err := DecodeConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
		got := fromImage("DecodeConfig of a region", img, err)
		var piece []byte
		for y := area.Min.Y; y < area.Max.Y; y++ {
			piece = append(piece, want[y*ww+area.Min.X:y*ww+area.Max.X]...)
		}
		if differ, peak := distance(got, piece, area.Dx(), area.Dy()); differ != 0 {
			t.Errorf("reversible, %d planes up, %s: %d of %d samples differ from the reference's, by at most %d", up, got.name, differ, len(piece), peak)
		}
	}
	// One resolution level down, against the reference's decode at that level.
	{
		cs := raiseQCDExponents(t, rev, 1)
		want, ww, wh := readOraclePGM(t, "ht-placement-rev-up1-r1.pgm")
		img, err := DecodeConfig(bytes.NewReader(cs), &Config{ReduceResolution: 1})
		got := fromImage("DecodeConfig at reduced resolution", img, err)
		if differ, peak := distance(got, want, ww, wh); differ != 0 {
			t.Errorf("reversible, 1 plane up, %s: %d of %d samples differ from the reference's, by at most %d", got.name, differ, len(want), peak)
		}
	}

	// Irreversible: within what the unedited file meets against its own
	// reference image, at every entry point.
	irv := readOracle(t, "ht-placement-irv.j2c")
	base, bw, bh := readOraclePGM(t, "ht-placement-irv.pgm")
	limit := map[string][2]int{}
	for _, p := range whole(irv) {
		differ, peak := distance(p, base, bw, bh)
		if peak > 1 {
			t.Fatalf("%s: the unedited irreversible file is %d from its reference image", p.name, peak)
		}
		limit[p.name] = [2]int{differ, peak}
	}
	for up := 1; up <= 3; up++ {
		cs := raiseQCDExponents(t, irv, up)
		want, ww, wh := readOraclePGM(t, "ht-placement-irv-up"+string(rune('0'+up))+".pgm")
		for _, p := range whole(cs) {
			differ, peak := distance(p, want, ww, wh)
			if l := limit[p.name]; differ > l[0] || peak > l[1] {
				t.Errorf("irreversible, %d planes up, %s: %d of %d samples differ from the reference's, by at most %d; the unedited file has %d, by at most %d",
					up, p.name, differ, len(want), peak, l[0], l[1])
			}
		}
	}

	// What is still refused: a block the header leaves no bit-plane, where
	// the references part (OpenJPEG stops, OpenJPH halves the block).
	lowered := raiseQCDExponents(t, rev, -1)
	const want = "an HT code-block whose cleanup pass is placed below the lowest bit-plane (by 1)"
	for _, e := range sampleEntryPoints {
		err := e.run(lowered)
		switch {
		case err == nil:
			t.Errorf("exponents lowered by one, %s: returned no error", e.name)
		case !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), want):
			t.Errorf("exponents lowered by one, %s: %v, want a refusal naming %q", e.name, err, want)
		}
	}
	// Where the packets are does not depend on any of it, and neither does
	// the header.
	for _, cs := range [][]byte{raiseQCDExponents(t, rev, 2), lowered} {
		for _, e := range layoutEntryPoints {
			if err := e.run(cs); err != nil {
				t.Errorf("%s: refused a codestream whose packets are where they always are: %v", e.name, err)
			}
		}
		if _, err := DecodeMetadata(bytes.NewReader(cs)); err != nil {
			t.Errorf("DecodeMetadata: %v", err)
		}
	}
}
