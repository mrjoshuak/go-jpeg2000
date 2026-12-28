package jpeg2000

import (
	"bytes"
	"errors"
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
