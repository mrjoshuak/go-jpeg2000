package jpeg2000

import (
	"bytes"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestADamagedHTBlockIsRefusedOrLeftOut holds defect 161: an HT code-block whose
// bytes cannot be those of one decoded as zeros, with no error in either mode and
// nothing in the Report.
//
// Each file has the Scup of its last code-block changed, which is in the last two
// bytes of the block and so of the file, before its EOC marker. The packets are
// where they were, so only the block decoder can see it. The first file is one
// code-block, and the second has coefficients of 64 bits, which another path of
// the decoder reads.
func TestADamagedHTBlockIsRefusedOrLeftOut(t *testing.T) {
	var b bytes.Buffer
	if err := Encode(&b, optionNoise(32, 32), &Options{Format: FormatJ2K, HighThroughput: true, Lossless: true, NumResolutions: 1}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		name string
		cs   []byte
		wide bool
	}{
		{"one block", b.Bytes(), false},
		{"wide", oracleFile(t, "float24x16.j2c"), true},
	} {
		if got := parseHeader(t, f.cs).WideSamples(); got != f.wide {
			t.Fatalf("%s: WideSamples is %v", f.name, got)
		}
		n := len(f.cs) - 2
		if f.cs[n] != 0xFF || f.cs[n+1] != 0xD9 {
			t.Fatalf("%s: the file does not end in an EOC marker", f.name)
		}
		for _, scup := range []int{0, 1, 4095} {
			cs := append([]byte(nil), f.cs...)
			cs[n-1], cs[n-2] = byte(scup>>4), cs[n-2]&0xF0|byte(scup&15)
			if dir := os.Getenv("J2K_DUMP"); dir != "" {
				name := strings.ReplaceAll(f.name, " ", "-") + "-scup" + []string{"0", "1", "big"}[min(scup, 2)]
				for ext, data := range map[string][]byte{".j2c": cs, ".base.j2c": f.cs} {
					if err := os.WriteFile(filepath.Join(dir, name+ext), data, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			refused := func(name string, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), "an HT code-block is damaged: its Scup is") {
					t.Errorf("%s, Scup %d, %s: %v", f.name, scup, name, err)
				}
				if !errors.Is(err, ErrTruncated) || errors.Is(err, ErrUnsupportedFeature) {
					t.Errorf("%s, Scup %d, %s: %v is not of the kind of damaged bytes", f.name, scup, name, err)
				}
			}
			_, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: Strict})
			refused("DecodeFloat", err)
			if !f.wide {
				_, err := Decode(bytes.NewReader(cs))
				refused("Decode", err)
				// It has no report to list the block in, so it refuses it.
				SetDefaultTolerance(Tolerant)
				err = progressiveAll(cs)
				SetDefaultTolerance(Strict)
				refused("ProgressiveDecoder, Tolerant by default", err)
			}

			var r Report
			got, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: &r})
			if err != nil {
				t.Fatalf("%s, Scup %d, tolerant: %v", f.name, scup, err)
			}
			if len(r.Tolerated) != 1 {
				t.Fatalf("%s, Scup %d: the report has %d entries, want the one block: %v", f.name, scup, len(r.Tolerated), r.Tolerated)
			}
			refused("the report", r.Tolerated[0])
			for i, v := range got.Components[0] {
				if !f.wide && v != 128 {
					t.Fatalf("Scup %d: sample %d is %v, want 128: the block is not left out", scup, i, v)
				}
			}
		}
	}
}

// TestAWrongScupInRangeIsRefusedOrLeftOut holds defect 182: with the Scup of its last
// code-block changed to another in range, each of these files decoded to wrong samples
// with no error in either mode, 987 and 1,014 of 1,024 in the first two and 21 to 384
// of 384 in the wide one. opj_decompress 2.5.4 and ojph_expand 0.33.0 refuse the first two.
//
// The bound on the exponents takes the bit-planes the packet header skips, which each
// path of the decoder hands to the block decoder itself.
func TestAWrongScupInRangeIsRefusedOrLeftOut(t *testing.T) {
	ramp := image.NewGray(image.Rect(0, 0, 32, 32))
	for i := range ramp.Pix {
		ramp.Pix[i] = byte(i * 7)
	}
	encode := func(m image.Image) []byte {
		var b bytes.Buffer
		if err := Encode(&b, m, &Options{Format: FormatJ2K, HighThroughput: true, Lossless: true, NumResolutions: 1}); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	noise, wide := encode(optionNoise(32, 32)), oracleFile(t, "float24x16.j2c")
	for _, c := range []struct {
		name      string
		cs        []byte
		own, scup int
		want      string
	}{
		{"ramp", encode(ramp), 235, 234, "an exponent bound that none of its samples reaches"},
		{"noise", noise, 234, 238, "an exponent bound of 18, past the 10 that 8 skipped bit-planes leave it"},
		{"wide", wide, 27, 26, "an exponent bound of 49, past the 34 that 32 skipped bit-planes leave it"},
		{"wide", wide, 27, 21, "180 bits from its VLC part, which has 156"},
		{"wide", wide, 27, 36, "3012 bits from its MagSgn part, which has 2949"},
	} {
		n := len(c.cs) - 2
		if own := int(c.cs[n-1])<<4 | int(c.cs[n-2]&15); own != c.own {
			t.Fatalf("%s: the last block has a Scup of %d, want %d", c.name, own, c.own)
		}
		cs := append([]byte(nil), c.cs...)
		cs[n-1], cs[n-2] = byte(c.scup>>4), cs[n-2]&0xF0|byte(c.scup&15)
		refused := func(how string, err error) {
			t.Helper()
			if err == nil || !strings.Contains(err.Error(), "an HT code-block is damaged: ") || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s, Scup %d, %s: %v, want an error saying %q", c.name, c.scup, how, err, c.want)
			}
			if !errors.Is(err, ErrTruncated) || errors.Is(err, ErrUnsupportedFeature) {
				t.Errorf("%s, Scup %d, %s: %v is not of the kind of damaged bytes", c.name, c.scup, how, err)
			}
		}
		_, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: Strict})
		refused("DecodeFloat", err)
		if c.name != "wide" {
			_, err := Decode(bytes.NewReader(cs))
			refused("Decode", err)
			refused("ProgressiveDecoder", progressiveAll(cs))
		}

		var r Report
		got, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: &r})
		if err != nil {
			t.Fatalf("%s, Scup %d, tolerant: %v", c.name, c.scup, err)
		}
		if len(r.Tolerated) != 1 {
			t.Fatalf("%s, Scup %d: the report has %d entries, want the one block: %v", c.name, c.scup, len(r.Tolerated), r.Tolerated)
		}
		refused("the report", r.Tolerated[0])
		for i, v := range got.Components[0] {
			if c.name != "wide" && v != 128 {
				t.Fatalf("%s: sample %d is %v, want 128: the block is not left out", c.name, i, v)
			}
		}
	}
}
