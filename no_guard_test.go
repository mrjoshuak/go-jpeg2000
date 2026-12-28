package jpeg2000

import (
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestPart1BandOfNoBitPlaneDecodesAsOpenJPEGDoes holds every reader of samples to
// opj_decompress 2.5.4 on a Part 1 file whose LL band has no magnitude bit-plane:
// M_b = G + exponent - 1 (ISO/IEC 15444-1 Equation E-2), here 0 + 1 - 1. The file is
// 1-bit noise opj_compress wrote with no guard bits. It does not hold its source, so
// what it is held to is OpenJPEG's decode, whole and one level down. A decoder that
// gives the band one bit-plane returns other samples and no error.
func TestPart1BandOfNoBitPlaneDecodesAsOpenJPEGDoes(t *testing.T) {
	const w, h = 68, 70
	cs := readOracle(t, "noguard.j2k")
	pos, _ := mainSegment(t, cs, codestream.QCD)
	if cs[pos+4] != 0 || cs[pos+5] != 1<<3 {
		t.Fatalf("Sqcd 0x%02X and the first SPqcd 0x%02X, want no guard bits and an exponent of 1", cs[pos+4], cs[pos+5])
	}
	whole := readOracle(t, "noguard.opj.raw")
	reduced := readOracle(t, "noguard.r1.opj.raw")
	if len(whole) != w*h || len(reduced) != w/2*h/2 {
		t.Fatalf("OpenJPEG's decodes have %d and %d samples, want %d and %d", len(whole), len(reduced), w*h, w/2*h/2)
	}
	// The region everyDecode asks for.
	var region []byte
	for y := 7; y < 29; y++ {
		region = append(region, whole[y*w+5:y*w+37]...)
	}

	got, _ := everyDecode(t, "no guard bits", cs)
	for _, r := range []struct {
		name string
		want []byte
		one  int // what the reader returns for a sample of 1
	}{
		{"Decode", whole, 255},
		{"DecodeConfigCost", whole, 255},
		{"DecodeConfig at reduced resolution", reduced, 255},
		{"DecodeConfig of a region", region, 255},
		{"DecodeFloat", whole, 1},
		{"DecodeFloatConfig with a layer limit", whole, 1},
		{"ProgressiveDecoder fed every packet", whole, 1},
	} {
		pix, ok := got[r.name]
		delete(got, r.name)
		if !ok || len(pix) != len(r.want) {
			t.Errorf("%s: %d samples, OpenJPEG's decode has %d", r.name, len(pix), len(r.want))
			continue
		}
		wrong := 0
		for i, v := range pix {
			if v != int(r.want[i])*r.one {
				wrong++
			}
		}
		if wrong > 0 {
			t.Errorf("%s: %d of %d samples are not OpenJPEG's", r.name, wrong, len(pix))
		}
	}
	for name := range got {
		t.Errorf("%s: a reader this test has no reference for", name)
	}
}
