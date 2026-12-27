package jpeg2000

import (
	"bytes"
	"errors"
	"reflect"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// withEveryExponent gives every subband of a file with expounded quantization
// one exponent, and the file a count of guard bits. Two such files with the
// same guard bits hold one image whatever the exponents are: a higher one makes
// the coefficients more steps, and the steps smaller by as much (ISO/IEC
// 15444-1 Equations E-1 and E-3).
func withEveryExponent(t *testing.T, cs []byte, guard, exponent int) []byte {
	b := qcdBody(t, cs)
	if b[0]&31 != 2 {
		t.Fatalf("the QCD has style %d, want 2", b[0]&31)
	}
	b[0] = byte(guard<<5) | 2
	for i := 1; i < len(b); i += 2 {
		b[i] = byte(exponent<<3) | b[i]&7
	}
	return patched(codestream.QCD, 0, b...)(t, cs)
}

// TestHTBlocksPastTheCoefficientWordAreRefused holds defect 153. A lossy HT
// file whose coefficients need more than the 31 magnitude bit-planes of an
// int32 decoded with them held at 2^31 - 1, and no error. Each file here is
// one of a pair that holds one image: the other has an M_b of 24, where every
// coefficient fits. A file is decoded to that image or refused, and M_b alone
// refuses none.
func TestHTBlocksPastTheCoefficientWordAreRefused(t *testing.T) {
	base := oracleFile(t, "ht-placement-irv.j2c")
	decode := func(cs []byte, tol Tolerance) (*FloatImage, error) {
		return DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: tol})
	}
	refused := map[int]int{}
	for guard := 1; guard <= 7; guard++ {
		want, err := decode(withEveryExponent(t, base, guard, 25-guard), Strict)
		if err != nil {
			t.Fatalf("%d guard bits, M_b 24: %v", guard, err)
		}
		for exponent := 26 - guard; exponent <= 31; exponent++ {
			mb := guard + exponent - 1
			cs := withEveryExponent(t, base, guard, exponent)
			if got := parseHeader(t, cs).MaxBandMb(); got != mb {
				t.Fatalf("the file has M_b %d, want %d", got, mb)
			}
			got, err := decode(cs, Strict)
			if err == nil {
				if !reflect.DeepEqual(got.Components, want.Components) {
					t.Errorf("%d guard bits, M_b %d: not the samples of the file with M_b 24", guard, mb)
				}
				continue
			}
			refused[mb]++
			if mb <= 31 {
				t.Errorf("%d guard bits, M_b %d: %v", guard, mb, err)
			}
			if !errors.Is(err, ErrUnsupportedFeature) {
				t.Errorf("%d guard bits, M_b %d: %v does not wrap ErrUnsupportedFeature", guard, mb, err)
			}
		}
	}
	if refused[37] == 0 {
		t.Error("no file was refused, and one with M_b 37 has to be")
	}

	// Every entry point that returns samples, by default.
	const want = "magnitude bit-planes (they have 31 here)"
	cs := withEveryExponent(t, base, 7, 31)
	for _, e := range sampleEntryPoints {
		checkRefusal(t, e.name, e.run(cs), want)
	}

	// Nothing is wrong with the header, or with where the packets are.
	if _, err := DecodeMetadata(bytes.NewReader(cs)); err != nil {
		t.Errorf("DecodeMetadata: %v", err)
	}
	for _, e := range layoutEntryPoints {
		if err := e.run(cs); err != nil {
			t.Errorf("%s: %v", e.name, err)
		}
	}
}

// TestATolerantDecodeLeavesOutAnHTBlockPastTheWord holds what Tolerant does
// with the same blocks: each is as if it were not in the file, and listed. The
// file is one of a single code-block that does not fit, so the image has to be
// that of a file with no coefficients at all, one value throughout. With the
// magnitudes held at 2^31 - 1 instead it is not.
func TestATolerantDecodeLeavesOutAnHTBlockPastTheWord(t *testing.T) {
	var b bytes.Buffer
	if err := Encode(&b, optionNoise(32, 32), &Options{Format: FormatJ2K, HighThroughput: true, Quality: 90, NumResolutions: 1}); err != nil {
		t.Fatal(err)
	}
	cs := withEveryExponent(t, b.Bytes(), 7, 31)
	_, err := DecodeFloat(bytes.NewReader(cs))
	checkRefusal(t, "DecodeFloat", err, "an HT code-block whose coefficients need")

	var r Report
	got, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: &r})
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range got.Components[0] {
		if v != 128 {
			t.Fatalf("sample %d is %v, want 128: the block is not left out", i, v)
		}
	}
	if len(r.Tolerated) != 1 {
		t.Fatalf("the report has %d entries, want the one block: %v", len(r.Tolerated), r.Tolerated)
	}
	checkRefusal(t, "the report", r.Tolerated[0], "an HT code-block whose coefficients need")
	if errors.Is(r.Tolerated[0], ErrTruncated) {
		t.Errorf("%v wraps ErrTruncated, and nothing is missing from the file", r.Tolerated[0])
	}

	// The progressive decoder has nothing to list it in.
	defer SetDefaultTolerance(Strict)
	SetDefaultTolerance(Tolerant)
	checkRefusal(t, "ProgressiveDecoder, Tolerant by default", progressiveAll(cs), "an HT code-block whose coefficients need")
}
