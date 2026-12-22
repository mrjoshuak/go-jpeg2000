package jpeg2000

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestHTCleanupPassAboveTheLowestBitPlaneIsRefused holds the decoder to the
// bit-plane an HT code-block is coded down to.
//
// The packet header leaves a block a number of bit-planes: the band's M_b
// (ISO/IEC 15444-1 Equation E-2) less the count in the header's
// zero-bit-plane field. For an HT block (ISO/IEC 15444-15 clause 7) that
// number says where the cleanup pass ends, and one means at the lowest
// bit-plane. The HT block decoder was handed the number and did not read it:
// every block came back as if coded to its last bit.
//
// The file is OpenJPH's, where every block has one plane left. Raising each
// exponent in its QCD by one raises every M_b by one and changes nothing
// else, so every block then has two. ojph_expand 0.33.0 decodes the result
// to other samples, all 384 of them; this decoder returned the unedited
// file's, with no error. It has to say it cannot place the block.
func TestHTCleanupPassAboveTheLowestBitPlaneIsRefused(t *testing.T) {
	cs, _ := nltFixture(t, "float24x16-depth16.j2c", 0x8f)
	if _, err := DecodeHalf(bytes.NewReader(cs)); err != nil {
		t.Fatalf("the unedited file: %v", err)
	}

	// QCD (A.6.4): Sqcd, then for the reversible style one byte a subband
	// with the exponent in its top five bits.
	pos, n := mainSegment(t, cs, codestream.QCD)
	if style := cs[pos+4] & 0x1f; style != 0 {
		t.Fatalf("the fixture's QCD has style %d, want 0 (no quantization)", style)
	}
	raised := append([]byte(nil), cs...)
	for i := pos + 5; i < pos+n; i++ {
		if raised[i]>>3 >= 31 {
			t.Fatalf("subband %d already has the largest exponent", i-pos-5)
		}
		raised[i] += 1 << 3
	}

	const want = "an HT code-block whose cleanup pass ends above the lowest bit-plane (1 not coded below it)"
	entries := append(append([]entryPoint{}, sampleEntryPoints...), entryPoint{"DecodeHalf", func(cs []byte) error {
		_, err := DecodeHalf(bytes.NewReader(cs))
		return err
	}})
	for _, e := range entries {
		err := e.run(raised)
		switch {
		case err == nil:
			t.Errorf("%s: returned no error", e.name)
		case !errors.Is(err, ErrUnsupportedFeature):
			t.Errorf("%s: the error does not wrap ErrUnsupportedFeature: %v", e.name, err)
		case !strings.Contains(err.Error(), want):
			t.Errorf("%s: the error does not name the feature.\n  got:  %v\n  want: %s", e.name, err, want)
		}
	}
	// Where the packets are does not depend on it, and neither does the header.
	for _, e := range layoutEntryPoints {
		if err := e.run(raised); err != nil {
			t.Errorf("%s: refused a codestream whose packets are where they always are: %v", e.name, err)
		}
	}
	if _, err := DecodeMetadata(bytes.NewReader(raised)); err != nil {
		t.Errorf("DecodeMetadata: %v", err)
	}
}
