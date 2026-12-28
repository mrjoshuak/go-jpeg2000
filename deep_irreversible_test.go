package jpeg2000

import (
	"bytes"
	"image"
	"os"
	"os/exec"
	"path/filepath"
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

	// The stored reference is one build's decode. The build CI makes for
	// amd64 returns other samples than it, and the builds for arm64 return it.
	// So the ojph_expand here is held to one count of the stored reference,
	// which is what rounding in two builds can differ by, and Decode to one
	// count of the ojph_expand here.
	t.Run("ojph_expand", func(t *testing.T) {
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
		_, _, _, _, here := readOracleRaster(t, out)
		if len(here) != len(want) {
			t.Fatalf("ojph_expand wrote %d samples, and the stored reference has %d", len(here), len(want))
		}
		differ, fromStored := 0, 0
		for i, v := range here {
			if v != want[i] {
				differ++
			}
			fromStored = max(fromStored, v-want[i], want[i]-v)
		}
		t.Logf("%d of %d samples from the ojph_expand here are not the stored ones, the largest by %d", differ, len(want), fromStored)
		if fromStored > 1 {
			t.Errorf("the ojph_expand here is %d counts from the stored reference, want 1 at most", fromStored)
		}
		img, err := Decode(read())
		if err != nil {
			t.Fatal(err)
		}
		oursDiffer, fromOurs := 0, 0
		for i, v := range here {
			x, y := i/3%w, i/3/w
			r, g, b, _ := img.At(img.Bounds().Min.X+x, img.Bounds().Min.Y+y).RGBA()
			ours := int([3]uint32{r, g, b}[i%3])
			if v != ours {
				oursDiffer++
			}
			fromOurs = max(fromOurs, v-ours, ours-v)
		}
		t.Logf("%d of %d samples of Decode are not the ojph_expand here's, the largest by %d", oursDiffer, len(here), fromOurs)
		if fromOurs > 1 {
			t.Errorf("Decode is %d counts from the ojph_expand here, want 1 at most", fromOurs)
		}
	})
}

// TestTwelveBitIrreversibleFileIsWithinOneOfOpenJPEG holds the decode of a
// 12-bit 9-7 file to opj_decompress's, to one count, on an image built to put
// the two furthest apart. TestDeepIrreversibleHTFileDecodesAsOpenJPH says why
// they differ. The inverse transform is linear, so of all images the one that
// moves the last sample most is known: 0 at each pixel whose weight in it is
// negative, and 4095 at the others. At this size and five decomposition levels
// that is by 0.97, before quantization and rounding. Deeper samples or more
// levels can pass one count, so the claim stops here. The file is held to one
// count of its source as well.
func TestTwelveBitIrreversibleFileIsWithinOneOfOpenJPEG(t *testing.T) {
	const name = "deep12-97-worst"
	raster := func(name string) []int {
		t.Helper()
		w, h, chans, maxv, v := readOracleRaster(t, filepath.Join("testdata", "oracle", name))
		if w != 64 || h != 64 || chans != 1 || maxv != 4095 {
			t.Fatalf("%s is %dx%d of %d channels to %d", name, w, h, chans, maxv)
		}
		return v
	}
	source := raster(name + ".pgm")
	for file, reference := range map[string]string{
		name + ".j2k":    name + ".opj.pgm",
		name + "-ht.j2c": name + "-ht.opj.pgm",
	} {
		cs := readOracle(t, file)
		siz, _ := mainSegment(t, cs, codestream.SIZ)
		cod, _ := mainSegment(t, cs, codestream.COD)
		if depth, levels, transform := cs[siz+40]+1, cs[cod+9], cs[cod+13]; depth != 12 || levels != 5 || transform != 0 {
			t.Fatalf("%s: %d bits, %d levels and transform %d, want 12, 5 and 9-7", file, depth, levels, transform)
		}
		opj := raster(reference)
		hold := func(how string, got []int) {
			t.Helper()
			for _, ref := range []struct {
				what string
				want []int
			}{{"opj_decompress's", opj}, {"the source's", source}} {
				beyond, most := 0, 0
				for i, v := range got {
					d := min(max(v, 0), 4095) - ref.want[i]
					if d = max(d, -d); d > 1 {
						beyond++
					}
					most = max(most, d)
				}
				if beyond > 0 {
					t.Errorf("%s, %s: %d of %d samples are more than 1 from %s, the furthest by %d",
						file, how, beyond, len(got), ref.what, most)
				}
			}
		}

		for how, cfg := range map[string]*Config{"DecodeConfig": {}, "MatchOpenJPEG": {MatchOpenJPEG: true}} {
			img, err := DecodeConfig(bytes.NewReader(cs), cfg)
			if err != nil {
				t.Fatalf("%s, %s: %v", file, how, err)
			}
			g, ok := img.(*image.Gray16)
			if !ok || g.Rect != image.Rect(0, 0, 64, 64) {
				t.Fatalf("%s, %s: returned %T of %v", file, how, img, img.Bounds())
			}
			got := make([]int, 64*64)
			for i := range got {
				got[i] = int(g.Gray16At(i%64, i/64).Y >> 4)
			}
			hold(how, got)
		}
		f, err := DecodeFloat(bytes.NewReader(cs))
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		got := make([]int, 0, 64*64)
		for _, v := range f.Components[0] {
			got = append(got, int(v))
		}
		if len(got) != len(opj) {
			t.Fatalf("%s: DecodeFloat returned %d samples, want %d", file, len(got), len(opj))
		}
		hold("DecodeFloat", got)
		if err := progressiveMatches(cs); err != nil {
			t.Errorf("%s, ProgressiveDecoder: %v", file, err)
		}
	}
}
