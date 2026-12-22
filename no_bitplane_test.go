package jpeg2000

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// A code-block the packet header leaves no bit-plane.
//
// The header gives each block the number of its missing most significant
// bit-planes, P, and the block has M_b - P left, M_b being what its subband
// has at most (ISO/IEC 15444-1 B.10.5, Equation E-2). No encoder here writes a
// block with none left and data to decode. Lowering a subband's exponent in
// the QCD does: it lowers M_b by as much and changes nothing else, so every
// block of the band keeps its P and loses that many bit-planes.
//
// The two files are the same image, 48 by 40 in 16 by 16 code-blocks, from
// each reference encoder. What a block with nothing left means depends on the
// block coder, and the tests below hold each to what the references do with
// the edited file. testdata/README has the commands.

// lowerExponents returns cs with exponents of its QCD lowered by n: all of
// them, or with last set only the last, which is the HH band of the highest
// resolution. The QCD has to be of the reversible style, one byte a subband
// with the exponent in its top five bits (A.6.4).
func lowerExponents(t *testing.T, cs []byte, n int, last bool) []byte {
	t.Helper()
	pos, size := mainSegment(t, cs, codestream.QCD)
	if style := cs[pos+4] & 0x1f; style != 0 {
		t.Fatalf("the fixture's QCD has style %d, want 0 (no quantization)", style)
	}
	out := append([]byte(nil), cs...)
	first := pos + 5
	if last {
		first = pos + size - 1
	}
	for i := first; i < pos+size; i++ {
		if int(out[i]>>3) < n {
			t.Fatalf("subband %d has exponent %d, which cannot be lowered by %d", i-pos-5, out[i]>>3, n)
		}
		out[i] -= byte(n) << 3
	}
	return out
}

// TestHTCodeBlockLeftNoBitPlaneIsRefused: every block ojph_compress writes
// has one bit-plane left, the one its cleanup pass ends at. Lowering the
// exponents by one leaves each none, which puts the end of its cleanup pass
// one bit-plane below the lowest: with S_blk = P skipped the pass yields
// N_b = S_blk + 1 magnitude bits (ISO/IEC 15444-15 B.3 and 7.6), here
// M_b + 1 of them, where a subband has M_b bit-planes at most.
//
// The references do not agree on such a file. opj_decompress 2.5.4 stops:
// "Malformed HT codeblock. Decoding this codeblock is stopped. There are 9
// zero bitplanes in 8 bitplanes." ojph_expand 0.33.0 decodes it, each
// coefficient at half its magnitude rounded toward zero, to an image 1,910
// of whose 1,920 samples are not the unedited file's. Lowered by two, both
// stop. This decoder skipped the blocks at either count and returned an
// image with no error, 1,901 samples of it other than OpenJPH's.
//
// With nothing both references say the block is, the decoder has to say it
// does not decode it.
func TestHTCodeBlockLeftNoBitPlaneIsRefused(t *testing.T) {
	cs := readOracle(t, "blocks16-ht.j2c")
	src, w, h := readOraclePGM(t, "mixed48x40.pgm")
	requireOraclePGM(t, "the unedited file", cs, src, w, h)

	for _, below := range []int{1, 2} {
		edited := lowerExponents(t, cs, below, false)
		want := fmt.Sprintf("an HT code-block whose cleanup pass is placed below the lowest bit-plane (by %d)", below)
		for _, e := range sampleEntryPoints {
			err := e.run(edited)
			switch {
			case err == nil:
				t.Errorf("exponents lowered by %d, %s: returned no error", below, e.name)
			case !errors.Is(err, ErrUnsupportedFeature):
				t.Errorf("exponents lowered by %d, %s: the error does not wrap ErrUnsupportedFeature: %v", below, e.name, err)
			case !strings.Contains(err.Error(), want):
				t.Errorf("exponents lowered by %d, %s: the error does not name the feature.\n  got:  %v\n  want: %s",
					below, e.name, err, want)
			}
		}
		// Where the packets are does not depend on it, and neither does the header.
		for _, e := range layoutEntryPoints {
			if err := e.run(edited); err != nil {
				t.Errorf("exponents lowered by %d, %s: refused a codestream whose packets are where they always are: %v",
					below, e.name, err)
			}
		}
		if _, err := DecodeMetadata(bytes.NewReader(edited)); err != nil {
			t.Errorf("exponents lowered by %d, DecodeMetadata: %v", below, err)
		}
	}

	// A block that is not decoded is not judged. With the one band of the
	// highest resolution edited, a decode one level down does not read it,
	// and returns what it returns of the unedited file; both references
	// decode the edited file one level down as well.
	top := lowerExponents(t, cs, 1, true)
	if _, err := Decode(bytes.NewReader(top)); !errors.Is(err, ErrUnsupportedFeature) {
		t.Errorf("the highest HH band lowered by 1, Decode: %v, want a refusal", err)
	}
	half := &Config{ReduceResolution: 1}
	whole, err := DecodeFloatConfig(bytes.NewReader(cs), half)
	if err != nil {
		t.Fatal(err)
	}
	reduced, err := DecodeFloatConfig(bytes.NewReader(top), half)
	if err != nil {
		t.Fatalf("the highest HH band lowered by 1, one level down: %v", err)
	}
	if differ, total := samePlanes(whole, reduced); differ != 0 {
		t.Errorf("the highest HH band lowered by 1, one level down: %d of %d samples differ from the unedited file's", differ, total)
	}
}

// TestPart1CodeBlockLeftNoBitPlaneIsZeros: the HH band of the highest
// resolution has four code-blocks, two with P = 2 and two with P = 3, under
// an M_b of 11. Lowering its exponent by 8 leaves M_b = 3: two blocks have no
// bit-plane left and two have one. By 9, M_b = 2: two have none and two are
// one past that. By 10 all four are past it.
//
// A Part 1 block's missing bit-planes "are all taken to be zero" (B.10.5),
// which for these is every bit-plane the band has, and the coding passes the
// block still carries have no bit-plane to belong to. opj_decompress 2.5.4
// decodes all three files and reports nothing; its decodes of the second and
// third are the same image. OpenJPH does not read a Part 1 file, so OpenJPEG
// is the one reference there is. This decoder has to return what it returns,
// from every entry point.
//
// The count of blocks the Part 1 block decoder was run on shows the files are
// what the paragraph above says: none skipped at 7, which leaves every block
// a bit-plane, then two, four and four.
func TestPart1CodeBlockLeftNoBitPlaneIsZeros(t *testing.T) {
	cs := readOracle(t, "blocks16.j2k")
	src, w, h := readOraclePGM(t, "mixed48x40.pgm")
	requireOraclePGM(t, "the unedited file", cs, src, w, h)

	decoded := func(cs []byte) int {
		d := truncDecoder(t, cs)
		if _, _, _, err := d.decodePlanes(nil); err != nil {
			t.Fatal(err)
		}
		return d.mqBlocks
	}
	all := decoded(cs)

	for _, c := range []struct {
		lower, skipped int
		oracle         string
	}{
		{7, 0, ""},
		{8, 2, "blocks16.hh-8.pgm"},
		{9, 4, "blocks16.hh-9.pgm"},
		{10, 4, "blocks16.hh-9.pgm"},
	} {
		edited := lowerExponents(t, cs, c.lower, true)
		if got := all - decoded(edited); got != c.skipped {
			t.Fatalf("the highest HH band lowered by %d: %d code-blocks left no bit-plane, want %d", c.lower, got, c.skipped)
		}
		if c.oracle == "" {
			continue
		}
		what := fmt.Sprintf("the highest HH band lowered by %d", c.lower)
		want, ow, oh := readOraclePGM(t, c.oracle)
		if bytes.Equal(want, src) {
			t.Fatalf("%s is the unedited image, so it shows nothing", c.oracle)
		}
		// With a band gone a sample can leave the range the image has: one
		// here is 256. opj_decompress clips to the component's range when it
		// writes, and the planar entry points say they do not, so the clip
		// is made here.
		sameClipped := func(entry string, f *FloatImage) {
			t.Helper()
			if f.Width != ow || f.Height != oh || len(f.Components) != 1 {
				t.Fatalf("%s, %s: %dx%d with %d components, OpenJPEG's decode is %dx%d",
					what, entry, f.Width, f.Height, len(f.Components), ow, oh)
			}
			for i, v := range f.Components[0] {
				if v = min(max(v, 0), 255); v != float32(want[i]) {
					t.Fatalf("%s, %s: sample %d is %v, OpenJPEG's is %d", what, entry, i, v, want[i])
				}
			}
		}
		sameClipped("DecodeFloat", planes(t, edited))

		img, err := Decode(bytes.NewReader(edited))
		if err != nil {
			t.Fatalf("%s, Decode: %v", what, err)
		}
		g, ok := img.(*image.Gray)
		if !ok || g.Bounds().Dx() != ow || g.Bounds().Dy() != oh {
			t.Fatalf("%s, Decode: %T of %v, want %dx%d gray", what, img, img.Bounds(), ow, oh)
		}
		for y := 0; y < oh; y++ {
			if !bytes.Equal(g.Pix[y*g.Stride:y*g.Stride+ow], want[y*ow:(y+1)*ow]) {
				t.Fatalf("%s, Decode: row %d differs from OpenJPEG's decode", what, y)
			}
		}

		pd, err := NewProgressiveDecoderFromCodestream(edited)
		if err != nil {
			t.Fatal(err)
		}
		pkts, err := ExtractPackets(edited)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range pkts {
			if err := pd.FeedPacket(p); err != nil {
				t.Fatal(err)
			}
		}
		f, err := pd.Reconstruct()
		if err != nil {
			t.Fatalf("%s, ProgressiveDecoder: %v", what, err)
		}
		sameClipped("ProgressiveDecoder", f)
	}
}
