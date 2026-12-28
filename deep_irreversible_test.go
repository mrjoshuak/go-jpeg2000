package jpeg2000

import (
	"bytes"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestDeepIrreversibleHTFileDecodesAsOpenJPH holds every reader of samples to
// ojph_expand 0.33.0's decode of a 16-bit 9-7 file ojph_compress wrote, to one
// count: three components under the irreversible color transform, noise of 0
// and 65535, with an offset and in tiles.
//
// One count is what rounding in two right decoders can differ by, and the
// width of the samples is what makes it a test: opj_decompress 2.5.4 is more
// than 1 from ojph_expand in 2,217 of the 5,760 samples of this file, and
// further on other images, because its inverse transform multiplies the highpass samples
// by 1.625732422 where 2/K is 1.625786 (dwt.c, two_invK). This decoder with
// that constant is as far away, in 2,215 samples.
func TestDeepIrreversibleHTFileDecodesAsOpenJPH(t *testing.T) {
	const name = "deep16-97-ht"
	cs := readOracle(t, name+".j2c")
	siz, _ := mainSegment(t, cs, codestream.SIZ)
	cod, _ := mainSegment(t, cs, codestream.COD)
	for c := 0; c < 3; c++ {
		if d := cs[siz+40+3*c]; d != 15 {
			t.Fatalf("Ssiz of component %d is %d, want 15, which is 16 bits unsigned", c, d)
		}
	}
	if style, transform := cs[cod+12], cs[cod+13]; style != 0x40 || transform != 0 {
		t.Fatalf("code-block style 0x%02X and transform %d, want HT and 9-7", style, transform)
	}
	w, h, chans, maxv, want := readOracleRaster(t, filepath.Join("testdata", "oracle", name+".ppm"))
	if w != 48 || h != 40 || chans != 3 || maxv != 65535 {
		t.Fatalf("the reference is %dx%d of %d channels to %d", w, h, chans, maxv)
	}

	// check holds what a reader returned for area to the same part of want.
	check := func(how string, area image.Rectangle, err error, at func(c, x, y int) float64) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v", how, err)
			return
		}
		beyond, most := 0, 0.0
		for y := 0; y < area.Dy(); y++ {
			for x := 0; x < area.Dx(); x++ {
				for c := 0; c < 3; c++ {
					// A plane holds what the coding overshot, which the PPM can not.
					v := min(max(at(c, x, y), 0), 65535)
					d := v - float64(want[((area.Min.Y+y)*w+area.Min.X+x)*3+c])
					if d = max(d, -d); d > 1 {
						beyond++
					}
					most = max(most, d)
				}
			}
		}
		if beyond > 0 {
			t.Errorf("%s: %d of %d samples are more than 1 from ojph_expand's, the furthest by %v",
				how, beyond, area.Dx()*area.Dy()*3, most)
		}
	}
	pixels := func(how string, area image.Rectangle, m image.Image, err error) {
		t.Helper()
		if err == nil && m.Bounds().Size() != area.Size() {
			t.Errorf("%s: returned %v, want %v", how, m.Bounds(), area.Size())
			return
		}
		check(how, area, err, func(c, x, y int) float64 {
			b := m.Bounds().Min
			r, g, b16, _ := m.At(b.X+x, b.Y+y).RGBA()
			return float64([3]uint32{r, g, b16}[c])
		})
	}
	planes := func(how string, area image.Rectangle, m *FloatImage, err error) {
		t.Helper()
		if err == nil && (m.Width != area.Dx() || m.Height != area.Dy() || len(m.Components) != 3) {
			t.Errorf("%s: returned %d planes of %dx%d, want 3 of %v", how, len(m.Components), m.Width, m.Height, area.Size())
			return
		}
		check(how, area, err, func(c, x, y int) float64 { return float64(m.Components[c][y*m.Width+x]) })
	}
	read := func() *bytes.Reader { return bytes.NewReader(cs) }
	whole, area := image.Rect(0, 0, w, h), image.Rect(7, 11, 41, 38)

	img, err := Decode(read())
	pixels("Decode", whole, img, err)
	img, _, err = image.Decode(read())
	pixels("image.Decode", whole, img, err)
	img, err = DecodeConfig(read(), &Config{MatchOpenJPEG: true})
	pixels("DecodeConfig with MatchOpenJPEG", whole, img, err)
	img, _, err = DecodeConfigCost(read(), &Config{})
	pixels("DecodeConfigCost", whole, img, err)
	img, err = DecodeConfig(read(), &Config{DecodeArea: &area})
	pixels("DecodeConfig of an area", area, img, err)

	f, err := DecodeFloat(read())
	planes("DecodeFloat", whole, f, err)
	f, err = DecodeFloatConfig(read(), &Config{DecodeArea: &area})
	planes("DecodeFloatConfig of an area", area, f, err)

	pd, err := NewProgressiveDecoderFromCodestream(cs)
	if err != nil {
		t.Fatal(err)
	}
	packets, err := ExtractPackets(cs)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range packets {
		if err := pd.FeedPacket(p); err != nil {
			t.Fatal(err)
		}
	}
	f, err = pd.Reconstruct()
	planes("ProgressiveDecoder", whole, f, err)

	t.Run("ojph_expand returns the stored reference", func(t *testing.T) {
		expand, err := exec.LookPath("ojph_expand")
		if err != nil {
			t.Skip("ojph_expand is not on PATH")
		}
		in, out := filepath.Join(t.TempDir(), "in.j2c"), filepath.Join(t.TempDir(), "out.ppm")
		if err := os.WriteFile(in, cs, 0o644); err != nil {
			t.Fatal(err)
		}
		if text, err := exec.Command(expand, "-i", in, "-o", out).CombinedOutput(); err != nil {
			t.Fatalf("ojph_expand: %v\n%s", err, text)
		}
		if _, _, _, _, got := readOracleRaster(t, out); !slices.Equal(got, want) {
			t.Error("ojph_expand returns other samples than the stored ones")
		}
	})
}
