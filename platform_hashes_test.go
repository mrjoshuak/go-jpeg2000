package jpeg2000

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"runtime"
	"testing"
)

// platformCases are the encodes TestResultsAreTheSameOnEveryPlatform runs,
// and the hashes of what each writes and of what Decode reads back from it.
// The hashes were taken on darwin/arm64 with Go 1.27 and are this library's
// own output, so the test holds results to each other across platforms and
// says nothing about whether they are right; the gate's oracle rows do that.
//
// The 9/7 transform, the irreversible color transform and quantization are
// floating point, and the Go specification lets a compiler fuse x*y+z into
// one rounding on some architectures and not on others. These nine agreed on
// every platform while arm64 fused; platformLossyCases holds ones that did
// not.
var platformCases = []struct {
	name    string
	rgb     bool
	opts    Options
	encoded string // the first 16 bytes of the SHA-256 of the codestream, in hex
	decoded string // the same of the decoded samples, as image.Image.At gives them
}{
	{"gray, 5/3, Part 1", false, Options{Lossless: true, NumResolutions: 4},
		"b30562a59c508cfc1f9dab1431c36bf5", "eae1dc8ccb5228aca5336967914e3817"},
	{"rgb, 5/3, Part 1", true, Options{Lossless: true, NumResolutions: 4},
		"f0a0766941106f411246f7691b1e8a93", "db8670bda30f3e775b55965720adc41f"},
	{"gray, 9/7 quality 15, Part 1", false, Options{Quality: 15, NumResolutions: 4},
		"55bed04211b62181e2d03420f83955d5", "42bf9e847dd1a6c8ab31c33794291c49"},
	{"rgb, 9/7 quality 15, Part 1", true, Options{Quality: 15, NumResolutions: 4},
		"239ef4af46735443c7ca02adbbe139a2", "ab5f219dd1d59efbd3165682bb077f65"},
	{"rgb, 9/7 quality 15, 32x32 tiles, Part 1", true, Options{Quality: 15, NumResolutions: 3, TileSize: image.Pt(32, 32)},
		"310df7a25c628fe5d112015e69fe1a54", "7cc89290d3ad109b2f3b3d4f03b03894"},
	{"gray, 5/3, HT", false, Options{Lossless: true, NumResolutions: 4, HighThroughput: true},
		"7bfadda1338f8d80e03312c5b5367fba", "eae1dc8ccb5228aca5336967914e3817"},
	{"rgb, 5/3, HT", true, Options{Lossless: true, NumResolutions: 4, HighThroughput: true},
		"d38efa9cd5f8a8c010860cae71700ad3", "db8670bda30f3e775b55965720adc41f"},
	{"gray, 9/7 quality 15, HT", false, Options{Quality: 15, NumResolutions: 4, HighThroughput: true},
		"ab34bdcb19d23e06fa76141e8604e113", "42bf9e847dd1a6c8ab31c33794291c49"},
	{"rgb, 9/7 quality 15, HT", true, Options{Quality: 15, NumResolutions: 4, HighThroughput: true},
		"9fead079a4dea6552a937849af4fcd99", "ab5f219dd1d59efbd3165682bb077f65"},
}

// platformLossyCases are lossy encodes of noise, which has far more samples
// on the edge of a quantization step than a picture. Defect 80 is in the
// 8-bit color ones without a wavelet: at a quality that is a multiple of ten
// the step is a power of two, a weighted sum of three integers is often an
// exact multiple of it, and whether the sum was rounded once or twice then
// decides its index. The seeds of those are ones for which the arm64 build
// wrote another file than amd64 at commit 527f4b3, before the products were
// made explicit; of 400 seeds, 352
// did at quality 100. The hashes are what the amd64 build of that commit
// wrote, so they also say that files written on amd64 did not change. The
// qualities with a wavelet go down to 5, since above about 40 this image
// comes back exactly and its decode says nothing about rounding.
var platformLossyCases = []struct {
	name    string
	img     image.Image
	opts    Options
	encoded string
	decoded string
}{
	{"rgb, no wavelet, quality 100, Part 1", platformNoise(11), Options{Quality: 100, NumResolutions: 1},
		"5d4d6ff8c4ecd3c98c950e4cda88ba95", "5fa3564ab3cdf7a22e5132994ff496ee"},
	{"rgb, no wavelet, quality 95, Part 1", platformNoise(117), Options{Quality: 95, NumResolutions: 1},
		"3ac2ad9a2212110255acfe0c6b5350a3", "d6a8db3a63a1763c0626f4c16f6d1fad"},
	{"rgb, no wavelet, quality 90, Part 1", platformNoise(11), Options{Quality: 90, NumResolutions: 1},
		"7a42643e212c50aad5682947034b4aab", "a310cf97b5d56b1f30715eae8517718f"},
	{"rgb, no wavelet, quality 80, Part 1", platformNoise(11), Options{Quality: 80, NumResolutions: 1},
		"45bac9d29702b264a19594e9a97795da", "e95c1a60d2283878ad0e4f83bf10659f"},
	{"rgb, no wavelet, quality 70, Part 1", platformNoise(11), Options{Quality: 70, NumResolutions: 1},
		"cbb907aa24f0c82535a074488d13454d", "72e9aa3a3863cddaf2dfce38b9d5686c"},
	{"rgb, no wavelet, quality 60, Part 1", platformNoise(11), Options{Quality: 60, NumResolutions: 1},
		"8887855dce04119a77dead9bd8f12be5", "d16a0ceda79700e25b2b3aa2e31f5cff"},
	{"rgb 16-bit, no wavelet, quality 100, Part 1", platformNoise16(11), Options{Quality: 100, NumResolutions: 1},
		"574d613459334f25c6c61604d78b0fd7", "f42411f4052ebf7e931f2016307fff4f"},
	{"gray, no wavelet, quality 80, Part 1", platformNoiseGray(11), Options{Quality: 80, NumResolutions: 1},
		"0f8e5640a48e092434a252b1de476c88", "cee42d940942fb86e0e4bbff16da0c33"},
	{"rgb, 9/7 with 2 resolutions, quality 100, Part 1", platformNoise(11), Options{Quality: 100, NumResolutions: 2},
		"8408d83f3ec235c8b3f433cffb6f5f34", "61d1a31ad7085aa9fd3568edcc2c4348"},
	{"gray, 9/7 with 2 resolutions, quality 100, Part 1", platformNoiseGray(11), Options{Quality: 100, NumResolutions: 2},
		"f327ce471332b5ea8be3ed01af1814db", "bf8c8857d42b8c870893e9cf3f94df2a"},
	{"rgb, 9/7 with 4 resolutions, quality 25, Part 1", platformNoise(11), Options{Quality: 25, NumResolutions: 4},
		"75821ac77d0648a4e79564ebe2d3f755", "f8b676a48a117ce5d2fbdb845fe8aec6"},
	{"gray, 9/7 with 4 resolutions, quality 25, Part 1", platformNoiseGray(11), Options{Quality: 25, NumResolutions: 4},
		"feb29e15564b833201fb1899a98916e7", "6dc6a527ef92a25742a533916bcee0b3"},
	{"rgb, 9/7 with 6 resolutions, quality 5, Part 1", platformNoise(11), Options{Quality: 5, NumResolutions: 6},
		"fa5a24d71bc704e694bdc55f1d741d29", "7936c23c9abd9cc8c693a55a32c5519b"},
	{"gray, 9/7 with 6 resolutions, quality 5, Part 1", platformNoiseGray(11), Options{Quality: 5, NumResolutions: 6},
		"74f74db8b603c6fc180c6f9941640dfa", "11b098c6554375c231cdd6b2b571a07f"},
	{"rgb, 9/7 in 21x19 tiles, quality 10, Part 1", platformNoise(11), Options{Quality: 10, NumResolutions: 3, TileSize: image.Pt(21, 19)},
		"50c6c366d6bf5b02a32d3c0d3e31ef27", "3b3853ba9751751b0d7e80b0163f9028"},
	{"rgb, no wavelet, quality 100, HT", platformNoise(11), Options{Quality: 100, NumResolutions: 1, HighThroughput: true},
		"56c245cb71e9a0da12bf081c0366ce5d", "5fa3564ab3cdf7a22e5132994ff496ee"},
	{"rgb, no wavelet, quality 95, HT", platformNoise(117), Options{Quality: 95, NumResolutions: 1, HighThroughput: true},
		"5419a093d41cd829c1838ddfa295748a", "d6a8db3a63a1763c0626f4c16f6d1fad"},
	{"rgb, no wavelet, quality 90, HT", platformNoise(11), Options{Quality: 90, NumResolutions: 1, HighThroughput: true},
		"29ce973bec39b5b6b474e116e2e72325", "a310cf97b5d56b1f30715eae8517718f"},
	{"rgb, no wavelet, quality 80, HT", platformNoise(11), Options{Quality: 80, NumResolutions: 1, HighThroughput: true},
		"88f96c39179b941752748ab8d776ff49", "e95c1a60d2283878ad0e4f83bf10659f"},
	{"rgb, no wavelet, quality 70, HT", platformNoise(11), Options{Quality: 70, NumResolutions: 1, HighThroughput: true},
		"9f5c021343a016cdd74dc66d63ab1c5b", "72e9aa3a3863cddaf2dfce38b9d5686c"},
	{"rgb, no wavelet, quality 60, HT", platformNoise(11), Options{Quality: 60, NumResolutions: 1, HighThroughput: true},
		"671657ab05a263ada021859c4f3b76f4", "d16a0ceda79700e25b2b3aa2e31f5cff"},
	{"rgb 16-bit, no wavelet, quality 100, HT", platformNoise16(11), Options{Quality: 100, NumResolutions: 1, HighThroughput: true},
		"b74176e027e2c4115b52dd6ffac7c474", "f42411f4052ebf7e931f2016307fff4f"},
	{"gray, no wavelet, quality 80, HT", platformNoiseGray(11), Options{Quality: 80, NumResolutions: 1, HighThroughput: true},
		"c01eed5faa873a088b494dac05802aa1", "cee42d940942fb86e0e4bbff16da0c33"},
	{"rgb, 9/7 with 2 resolutions, quality 100, HT", platformNoise(11), Options{Quality: 100, NumResolutions: 2, HighThroughput: true},
		"daf7b2a69df4f738cf91f53d621f0d4b", "61d1a31ad7085aa9fd3568edcc2c4348"},
	{"gray, 9/7 with 2 resolutions, quality 100, HT", platformNoiseGray(11), Options{Quality: 100, NumResolutions: 2, HighThroughput: true},
		"4a3ef71acc11925223b1075726b287ba", "bf8c8857d42b8c870893e9cf3f94df2a"},
	{"rgb, 9/7 with 4 resolutions, quality 25, HT", platformNoise(11), Options{Quality: 25, NumResolutions: 4, HighThroughput: true},
		"cd66549db3709e919ad8ee7a979c47f5", "f8b676a48a117ce5d2fbdb845fe8aec6"},
	{"gray, 9/7 with 4 resolutions, quality 25, HT", platformNoiseGray(11), Options{Quality: 25, NumResolutions: 4, HighThroughput: true},
		"ff32ecf969b6dfa66aa1b98be7c8b909", "6dc6a527ef92a25742a533916bcee0b3"},
	{"rgb, 9/7 with 6 resolutions, quality 5, HT", platformNoise(11), Options{Quality: 5, NumResolutions: 6, HighThroughput: true},
		"29ce94334998785c77f22427e32d1d3c", "7936c23c9abd9cc8c693a55a32c5519b"},
	{"gray, 9/7 with 6 resolutions, quality 5, HT", platformNoiseGray(11), Options{Quality: 5, NumResolutions: 6, HighThroughput: true},
		"39b8c8106439e3bc6be724a9e647bbcf", "11b098c6554375c231cdd6b2b571a07f"},
	{"rgb, 9/7 in 21x19 tiles, quality 10, HT", platformNoise(11), Options{Quality: 10, NumResolutions: 3, TileSize: image.Pt(21, 19), HighThroughput: true},
		"b13e1a79b6a2c68391f1dabbee003de9", "3b3853ba9751751b0d7e80b0163f9028"},
}

// platformNoise is 61x47 samples of 8-bit RGB noise from a fixed generator.
func platformNoise(seed uint32) image.Image {
	m := image.NewRGBA(image.Rect(0, 0, 61, 47))
	for i := range m.Pix {
		if i%4 == 3 {
			m.Pix[i] = 255
			continue
		}
		seed = seed*1664525 + 1013904223
		m.Pix[i] = uint8(seed >> 24)
	}
	return m
}

// platformNoiseGray is the same of one 8-bit component.
func platformNoiseGray(seed uint32) image.Image {
	m := image.NewGray(image.Rect(0, 0, 61, 47))
	for i := range m.Pix {
		seed = seed*1664525 + 1013904223
		m.Pix[i] = uint8(seed >> 24)
	}
	return m
}

// platformNoise16 is the same of three 16-bit components.
func platformNoise16(seed uint32) image.Image {
	m := image.NewRGBA64(image.Rect(0, 0, 61, 47))
	for i := range m.Pix {
		if i%8 >= 6 {
			m.Pix[i] = 255
			continue
		}
		seed = seed*1664525 + 1013904223
		m.Pix[i] = uint8(seed >> 24)
	}
	return m
}

// platformImage is a fixed image of odd size, so that every subband edge is
// a case: a smooth ramp, a few hard edges and noise from a fixed generator.
func platformImage(rgb bool) image.Image {
	const w, h = 61, 47
	seed := uint32(12345)
	noise := func() int {
		seed = seed*1664525 + 1013904223
		return int(seed>>24) % 23
	}
	sample := func(x, y, c int) uint8 {
		v := 3*x + 2*y + 40*c + noise()
		if (x/8+y/8)%3 == 0 {
			v += 90
		}
		return uint8(v)
	}
	if !rgb {
		m := image.NewGray(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				m.SetGray(x, y, color.Gray{Y: sample(x, y, 0)})
			}
		}
		return m
	}
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			m.SetRGBA(x, y, color.RGBA{R: sample(x, y, 0), G: sample(x, y, 1), B: sample(x, y, 2), A: 255})
		}
	}
	return m
}

func shortHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// samplesOf is every sample of m as At gives it, 16 bits each, row by row,
// after the bounds: the same bytes whatever concrete type Decode returned.
func samplesOf(m image.Image) []byte {
	b := m.Bounds()
	var buf bytes.Buffer
	for _, v := range []int{b.Min.X, b.Min.Y, b.Max.X, b.Max.Y} {
		_ = binary.Write(&buf, binary.BigEndian, int32(v))
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := m.At(x, y).RGBA()
			_ = binary.Write(&buf, binary.BigEndian, [4]uint16{uint16(r), uint16(g), uint16(bl), uint16(a)})
		}
	}
	return buf.Bytes()
}

// TestResultsAreTheSameOnEveryPlatform encodes the images of the two tables
// above, lossless and lossy, Part 1 and HT, gray and color, with and without
// a wavelet, decodes each, and requires the hash of every codestream and
// every decoded image to be the one written there. CI runs it on linux/amd64,
// linux/arm64, linux/386, macOS and Windows, so a result that depends on the
// platform fails on the platform it differs on. On a failure it prints the
// hashes as this platform computes them.
func TestResultsAreTheSameOnEveryPlatform(t *testing.T) {
	var got bytes.Buffer
	bad := 0
	check := func(name string, img image.Image, opts Options, encoded, decoded string) {
		var cs bytes.Buffer
		if err := Encode(&cs, img, &opts); err != nil {
			t.Fatalf("%s: encode: %v", name, err)
		}
		m, err := Decode(bytes.NewReader(cs.Bytes()))
		if err != nil {
			t.Fatalf("%s: decode: %v", name, err)
		}
		enc, dec := shortHash(cs.Bytes()), shortHash(samplesOf(m))
		fmt.Fprintf(&got, "\t%q: %q, %q,\n", name, enc, dec)
		if enc != encoded {
			bad++
			t.Errorf("%s: the codestream (%d bytes) hashes to %s on %s/%s, and to %s where the table was made",
				name, cs.Len(), enc, runtime.GOOS, runtime.GOARCH, encoded)
		}
		if dec != decoded {
			bad++
			t.Errorf("%s: the decoded image hashes to %s on %s/%s, and to %s where the table was made",
				name, dec, runtime.GOOS, runtime.GOARCH, decoded)
		}
	}
	for _, c := range platformCases {
		check(c.name, platformImage(c.rgb), c.opts, c.encoded, c.decoded)
	}
	for _, c := range platformLossyCases {
		check(c.name, c.img, c.opts, c.encoded, c.decoded)
	}
	if bad > 0 {
		t.Logf("the hashes on %s/%s:\n%s", runtime.GOOS, runtime.GOARCH, got.String())
	}
}

// TestColorConversionsAreTheSameOnEveryPlatform holds each conversion to sRGB
// that computes in floating point to a hash of what it returns for the same
// 100,000 pixels at each depth. The hashes are what the amd64 build of commit
// 527f4b3 returned, before the products were made explicit; arm64 differed
// then in sYCC, YCbCr(2) and e-sYCC.
func TestColorConversionsAreTheSameOnEveryPlatform(t *testing.T) {
	for _, c := range []struct {
		name string
		conv colorConversion
		want string
	}{
		{"sYCC", convertSYCCToRGB, "f1ebf96e456236f6ceb934b33e47033c"},
		{"YCbCr(2)", convertYCbCr601ToRGB, "19a60984138df51b8593e4994a5b6223"},
		{"BT.601 video", convertBT601VideoToRGB, "e16ec0fc9582f5b598432542f5e029be"},
		{"BT.709 video", convertBT709VideoToRGB, "2cc51186c5b81a2bde5ec76ec945b536"},
		{"e-sRGB", convertESRGBToRGB, "e02012800e68a93c7655ea5e927d2604"},
		{"e-sYCC", convertEYCCToRGB, "7d7a0757bbed39f3b8007b7b7c0bdec8"},
		{"e-sYCC as OpenJPEG", convertEYCCAsOpenJPEG, "5089f947e9e94dd39652aaebcf68843e"},
	} {
		var out bytes.Buffer
		for _, precision := range []int{8, 10, 12, 16} {
			seed := uint32(20061)
			var planes [3][]int32
			for i := range planes {
				planes[i] = make([]int32, 100000)
				for j := range planes[i] {
					seed = seed*1664525 + 1013904223
					planes[i][j] = int32(seed >> (32 - precision))
				}
			}
			c.conv(planes[:], precision)
			for i := range planes {
				_ = binary.Write(&out, binary.BigEndian, planes[i])
			}
		}
		if got := shortHash(out.Bytes()); got != c.want {
			t.Errorf("%s: hashes to %s on %s/%s, want %s", c.name, got, runtime.GOOS, runtime.GOARCH, c.want)
		}
	}
}
