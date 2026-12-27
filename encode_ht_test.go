package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// htCases is HT files of both transforms, by the options that move the
// magnitude bound.
func htCases() map[string]Options {
	cases := map[string]Options{}
	for _, res := range []int{1, 2, 5} {
		cases[fmt.Sprintf("lossless, %d resolutions", res)] = Options{HighThroughput: true, Lossless: true, NumResolutions: res}
		for _, q := range []int{20, 100} {
			cases[fmt.Sprintf("quality %d, %d resolutions", q, res)] = Options{HighThroughput: true, Quality: q, NumResolutions: res}
		}
	}
	cases["lossless, tiled, 16 bits"] = Options{HighThroughput: true, Lossless: true, NumResolutions: 3, TileSize: image.Pt(20, 30), Precision: 16}
	cases["lossy, tiled, 16 bits"] = Options{HighThroughput: true, NumResolutions: 3, TileSize: image.Pt(20, 30), Precision: 16}
	return cases
}

// TestCAPSaysWhatAnHTFileHolds holds the HT fields of the main header to
// ISO/IEC 15444-15 (ITU-T T.814, 06/2019) Annex A: Rsiz bit 14 (A.2), Pcap
// bit 15 alone, every bit of Ccap15 (A.3) and the code-block style (A.4). The
// magnitude bound is worked out from the QCD in the same file by 8.7.3, and
// the field has to be the smallest that covers it.
func TestCAPSaysWhatAnHTFileHolds(t *testing.T) {
	check := func(t *testing.T, cs []byte) {
		siz, capab := mainHeaderSegment(t, cs, 0xFF51), mainHeaderSegment(t, cs, 0xFF50)
		cod, qcd := mainHeaderSegment(t, cs, 0xFF52), mainHeaderSegment(t, cs, 0xFF5C)
		if siz[0]&0x40 == 0 {
			t.Error("bit 14 of Rsiz is clear")
		}
		if len(capab) != 6 || !bytes.Equal(capab[:4], []byte{0, 2, 0, 0}) {
			t.Fatalf("Pcap and one Ccap are % X, want 00 02 00 00 and two bytes", capab)
		}
		if cod[8] != 0x40 {
			t.Errorf("the code-block style is 0x%02X, want 0x40: HT, and no reserved bit", cod[8])
		}
		reversible := cod[9] == 1
		levels, guard := int(cod[5]), int(qcd[0]>>5)
		bound := 0
		for b := 0; b < 3*levels+1; b++ {
			// Exponents: eight bits each without quantization, sixteen with
			// (T.800 Tables A.29 and A.30), the exponent in the top five.
			exp := int(qcd[1+b*map[bool]int{true: 1, false: 2}[reversible]] >> 3)
			mb, nb := guard+exp-1, levels
			if b > 0 {
				nb = levels - (b-1)/3
			}
			if !reversible {
				mb -= nb - 1 // magnitudes below 2^(B+nb-1)
			}
			bound = max(bound, mb)
		}
		p := 0
		for ; p < 31; p++ {
			b := p + 8
			if p >= 20 {
				b = 4*(p-19) + 27
			}
			if b >= bound {
				break
			}
		}
		want := uint16(p)
		if !reversible {
			want |= 0x20
		}
		if got := uint16(capab[4])<<8 | uint16(capab[5]); got != want {
			t.Errorf("Ccap15 is 0x%04X, want 0x%04X (reversible %t, B %d)", got, want, reversible, bound)
		}
	}
	for name, o := range htCases() {
		t.Run(name, func(t *testing.T) {
			var w bytes.Buffer
			if err := Encode(&w, transformImage(50, 40), &o); err != nil {
				t.Fatal(err)
			}
			check(t, w.Bytes())
		})
	}
	t.Run("float", func(t *testing.T) {
		img := &FloatImage{Width: 16, Height: 16}
		for c := 0; c < 3; c++ {
			p := make([]float32, 256)
			for i := range p {
				p[i] = float32(math.Sin(float64(i*(c+3)))) * 1e9
			}
			img.Components = append(img.Components, p)
		}
		var w bytes.Buffer
		if err := EncodeFloat(&w, img, &Options{NumResolutions: 3}); err != nil {
			t.Fatal(err)
		}
		check(t, w.Bytes())
	})
}

// TestOpenJPHReadsTheHTFiles has ojph_expand return the source from gray
// files with the same header fields. At quality 100 an 8-bit lossy file is
// exact.
func TestOpenJPHReadsTheHTFiles(t *testing.T) {
	expand, err := exec.LookPath("ojph_expand")
	if err != nil {
		t.Skip("ojph_expand is not on PATH")
	}
	compress, err := exec.LookPath("ojph_compress")
	if err != nil {
		t.Skip("ojph_compress is not on PATH")
	}
	img := optionNoise(50, 40)
	pgm := append([]byte("P5\n50 40\n255\n"), img.Pix...)
	dir := t.TempDir()
	run := func(t *testing.T, in string) []byte {
		out := in + ".pgm"
		if text, err := exec.Command(expand, "-i", in, "-o", out).CombinedOutput(); err != nil {
			t.Fatalf("ojph_expand: %v\n%s", err, text)
		}
		raw, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return raw[max(0, len(raw)-len(img.Pix)):]
	}
	src, control := filepath.Join(dir, "src.pgm"), filepath.Join(dir, "control.j2c")
	if err := os.WriteFile(src, pgm, 0o644); err != nil {
		t.Fatal(err)
	}
	if text, err := exec.Command(compress, "-i", src, "-o", control, "-reversible", "true").CombinedOutput(); err != nil {
		t.Fatalf("control: ojph_compress: %v\n%s", err, text)
	}
	if !bytes.Equal(run(t, control), img.Pix) {
		t.Fatal("control: ojph_expand does not return the samples of ojph_compress's own file")
	}
	n := 0
	for name, o := range htCases() {
		if o.Precision != 0 {
			continue
		}
		n++
		in := filepath.Join(dir, fmt.Sprintf("%d.j2c", n))
		t.Run(name, func(t *testing.T) {
			var w bytes.Buffer
			if err := Encode(&w, img, &o); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(in, w.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			got := run(t, in)
			if strings.HasPrefix(name, "quality 20") {
				// 128 counts allowed, half the range: a file read at all.
				if len(got) != len(img.Pix) {
					t.Errorf("ojph_expand returns %d samples, want %d", len(got), len(img.Pix))
				}
				return
			}
			if !bytes.Equal(got, img.Pix) {
				t.Error("ojph_expand returns other samples")
			}
		})
	}
}
