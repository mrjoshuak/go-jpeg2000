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

	"github.com/mrjoshuak/go-jpeg2000/internal/box"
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
		"bfeb1e99d5b7407038dc7b463cfcf0be", "9c1d4d70aa3c8c1bcbe6379bd4575c34"},
	{"rgb, 9/7 quality 15, Part 1", true, Options{Quality: 15, NumResolutions: 4},
		"8c44a6025d513bf025fb27dd4c1db0be", "cd0455e8737541f1ac5dccf94bfe9380"},
	{"rgb, 9/7 quality 15, 32x32 tiles, Part 1", true, Options{Quality: 15, NumResolutions: 3, TileSize: image.Pt(32, 32)},
		"3f41d21e6960854662e42e9fe5acc363", "38ba2ceda1a362603842449644c55190"},
	{"gray, 5/3, HT", false, Options{Lossless: true, NumResolutions: 4, HighThroughput: true},
		"7bfadda1338f8d80e03312c5b5367fba", "eae1dc8ccb5228aca5336967914e3817"},
	{"rgb, 5/3, HT", true, Options{Lossless: true, NumResolutions: 4, HighThroughput: true},
		"d38efa9cd5f8a8c010860cae71700ad3", "db8670bda30f3e775b55965720adc41f"},
	{"gray, 9/7 quality 15, HT", false, Options{Quality: 15, NumResolutions: 4, HighThroughput: true},
		"977bcd3e745bab3110727ce3c1ff2dd2", "9c1d4d70aa3c8c1bcbe6379bd4575c34"},
	{"rgb, 9/7 quality 15, HT", true, Options{Quality: 15, NumResolutions: 4, HighThroughput: true},
		"745a51418bfc3453f2b6d966e3a16b50", "cd0455e8737541f1ac5dccf94bfe9380"},
}

// platformLossyCases are lossy encodes of noise, which has far more samples
// on the edge of a quantization step than a picture. Defect 80 was in the
// 8-bit color ones without a wavelet: where the step is a power of two, a
// weighted sum of three integers is often an exact multiple of it, and
// whether the sum was rounded once or twice then decides its index. The steps are
// seldom such a number, so few images show it: with the products in
// mct.ForwardICT left to the compiler, arm64 writes another file for 2 to 4 of
// 1,500 seeds at each of qualities 100, 90, 80 and 70. The seeds of those rows
// are among them.
//
// The steps are chosen by comparing measured errors, so a platform that
// measured another error could choose other steps, and every file here would
// say so. The hashes were made again when that came in, and are the same on
// darwin/arm64 and darwin/amd64.
var platformLossyCases = []struct {
	name    string
	img     image.Image
	opts    Options
	encoded string
	decoded string
}{
	{"rgb, no wavelet, quality 100, Part 1", platformNoise(47), Options{Quality: 100, NumResolutions: 1},
		"ce5e1a6da7d377e6884450ffb4f7818a", "7480def78dcb1f802f5ed3412e55a337"},
	{"rgb, no wavelet, quality 95, Part 1", platformNoise(117), Options{Quality: 95, NumResolutions: 1},
		"5b2c2f65c53603ed9ab58adfa1afff04", "9350590d25fad16eb8cd196dc6398dc1"},
	{"rgb, no wavelet, quality 90, Part 1", platformNoise(47), Options{Quality: 90, NumResolutions: 1},
		"ba4885fd5224f76cfc466778aedb9642", "290478f31ae96686378a2d7423d1811a"},
	{"rgb, no wavelet, quality 80, Part 1", platformNoise(797), Options{Quality: 80, NumResolutions: 1},
		"c061c3a892cf4d30574294b362a69b58", "d7ecc64ac8228c8b3addb675d3f60ac0"},
	{"rgb, no wavelet, quality 70, Part 1", platformNoise(1297), Options{Quality: 70, NumResolutions: 1},
		"ed6af0bc73d74f83bcce6d571c7b2f91", "0870ada6385d8b6fc330589cde2f8c49"},
	{"rgb, no wavelet, quality 60, Part 1", platformNoise(11), Options{Quality: 60, NumResolutions: 1},
		"92654e22c91ce0fb0507bdcf877d3b71", "75dde5cc6e9c7c2977cd5f0ebb538a08"},
	{"rgb 16-bit, no wavelet, quality 100, Part 1", platformNoise16(11), Options{Quality: 100, NumResolutions: 1},
		"3f918698c8bdc1f6e1d4938d453acc04", "8376ef9484fe194a1c4a596957639c4c"},
	{"gray, no wavelet, quality 80, Part 1", platformNoiseGray(11), Options{Quality: 80, NumResolutions: 1},
		"0f8e5640a48e092434a252b1de476c88", "cee42d940942fb86e0e4bbff16da0c33"},
	{"rgb, 9/7 with 2 resolutions, quality 100, Part 1", platformNoise(11), Options{Quality: 100, NumResolutions: 2},
		"c65827afa1cee1f6d34354537b5201d7", "61d1a31ad7085aa9fd3568edcc2c4348"},
	{"gray, 9/7 with 2 resolutions, quality 100, Part 1", platformNoiseGray(11), Options{Quality: 100, NumResolutions: 2},
		"785cfb90d732ff93309e024e9c25abc1", "bf8c8857d42b8c870893e9cf3f94df2a"},
	{"rgb, 9/7 with 4 resolutions, quality 25, Part 1", platformNoise(11), Options{Quality: 25, NumResolutions: 4},
		"4465ef30238a652e31d18f975d48215f", "2a6996b5f4725b59f180557a89c796b3"},
	{"gray, 9/7 with 4 resolutions, quality 25, Part 1", platformNoiseGray(11), Options{Quality: 25, NumResolutions: 4},
		"c8d4c453b1a40aca59d5a537d64a2c6c", "7013ae0f67db79e8bfc3ffeb0678872b"},
	{"rgb, 9/7 with 6 resolutions, quality 5, Part 1", platformNoise(11), Options{Quality: 5, NumResolutions: 6},
		"4f46044d3fd3556dfd6423f920f6936e", "6bde24e24454ef4494566f812ebf226f"},
	{"gray, 9/7 with 6 resolutions, quality 5, Part 1", platformNoiseGray(11), Options{Quality: 5, NumResolutions: 6},
		"8f0737c36b4058bada8c23fd52009af2", "2e08c2afb9017147cffc5ecc22c5b898"},
	{"rgb, 9/7 in 21x19 tiles, quality 10, Part 1", platformNoise(11), Options{Quality: 10, NumResolutions: 3, TileSize: image.Pt(21, 19)},
		"5b16fd6e763addebc07dfe75764e7e82", "51cda6d0490bf5a640051b4aff6ff71f"},
	{"rgb, no wavelet, quality 100, HT", platformNoise(47), Options{Quality: 100, NumResolutions: 1, HighThroughput: true},
		"b6a7e4dd1570a11b082ccfc8b8306e4b", "7480def78dcb1f802f5ed3412e55a337"},
	{"rgb, no wavelet, quality 95, HT", platformNoise(117), Options{Quality: 95, NumResolutions: 1, HighThroughput: true},
		"c7d95da5a780fbec733163e213c94b9b", "9350590d25fad16eb8cd196dc6398dc1"},
	{"rgb, no wavelet, quality 90, HT", platformNoise(47), Options{Quality: 90, NumResolutions: 1, HighThroughput: true},
		"148a68756ea0cf9c4e357c15964b0f73", "290478f31ae96686378a2d7423d1811a"},
	{"rgb, no wavelet, quality 80, HT", platformNoise(797), Options{Quality: 80, NumResolutions: 1, HighThroughput: true},
		"e69db10a2953b2b75f5169c9a1771d72", "d7ecc64ac8228c8b3addb675d3f60ac0"},
	{"rgb, no wavelet, quality 70, HT", platformNoise(1297), Options{Quality: 70, NumResolutions: 1, HighThroughput: true},
		"9bce0dd14b528d0614c814d2c2199721", "0870ada6385d8b6fc330589cde2f8c49"},
	{"rgb, no wavelet, quality 60, HT", platformNoise(11), Options{Quality: 60, NumResolutions: 1, HighThroughput: true},
		"e29eda3e33e0598230414bdfe5a2a25d", "75dde5cc6e9c7c2977cd5f0ebb538a08"},
	{"rgb 16-bit, no wavelet, quality 100, HT", platformNoise16(11), Options{Quality: 100, NumResolutions: 1, HighThroughput: true},
		"2da97af466ec9f5ccf99d53e15f55fac", "8376ef9484fe194a1c4a596957639c4c"},
	{"gray, no wavelet, quality 80, HT", platformNoiseGray(11), Options{Quality: 80, NumResolutions: 1, HighThroughput: true},
		"d1c3d5e47eb0c7b606e08516f94767bd", "cee42d940942fb86e0e4bbff16da0c33"},
	{"rgb, 9/7 with 2 resolutions, quality 100, HT", platformNoise(11), Options{Quality: 100, NumResolutions: 2, HighThroughput: true},
		"9baaa56a36fd3eb17a829a48c3917916", "61d1a31ad7085aa9fd3568edcc2c4348"},
	{"gray, 9/7 with 2 resolutions, quality 100, HT", platformNoiseGray(11), Options{Quality: 100, NumResolutions: 2, HighThroughput: true},
		"4508925a40b242c7e214eb1dc2ba7991", "bf8c8857d42b8c870893e9cf3f94df2a"},
	{"rgb, 9/7 with 4 resolutions, quality 25, HT", platformNoise(11), Options{Quality: 25, NumResolutions: 4, HighThroughput: true},
		"c5747ae60de5262357801fe0ff533df5", "2a6996b5f4725b59f180557a89c796b3"},
	{"gray, 9/7 with 4 resolutions, quality 25, HT", platformNoiseGray(11), Options{Quality: 25, NumResolutions: 4, HighThroughput: true},
		"8941285f4431f0c827c3c7fff9121143", "7013ae0f67db79e8bfc3ffeb0678872b"},
	{"rgb, 9/7 with 6 resolutions, quality 5, HT", platformNoise(11), Options{Quality: 5, NumResolutions: 6, HighThroughput: true},
		"33c110209003b0cb3c749fc71abd534a", "6bde24e24454ef4494566f812ebf226f"},
	{"gray, 9/7 with 6 resolutions, quality 5, HT", platformNoiseGray(11), Options{Quality: 5, NumResolutions: 6, HighThroughput: true},
		"777637301e4812f2a32efc95dfa37f77", "2e08c2afb9017147cffc5ecc22c5b898"},
	{"rgb, 9/7 in 21x19 tiles, quality 10, HT", platformNoise(11), Options{Quality: 10, NumResolutions: 3, TileSize: image.Pt(21, 19), HighThroughput: true},
		"a51a6c246c555e4069c3bc1576ca9d15", "51cda6d0490bf5a640051b4aff6ff71f"},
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
// then in sYCC, YCbCr(2) and e-sYCC. Those of the H.273 rows, and of the two
// conversions as OpenJPEG computes them, are what arm64 and amd64 builds both
// returned when the conversion was written.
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
		{"sYCC as OpenJPEG", convertSYCCAsOpenJPEG, "6e4fc138484ce543ebd37219ec798103"},
		{"e-sYCC as OpenJPEG", convertEYCCAsOpenJPEG, "53faf3927e34a97be82e385a79da3736"},
		{"H.273 matrix 1, full range true", codePointsConversion(&box.CodePoints{Matrix: 1, FullRange: true}), "4002d61064292de5153b1b1e2d9ad5be"},
		{"H.273 matrix 1, full range false", codePointsConversion(&box.CodePoints{Matrix: 1, FullRange: false}), "ea25e867cb1f8547c18d61cc49675e60"},
		{"H.273 matrix 4, full range true", codePointsConversion(&box.CodePoints{Matrix: 4, FullRange: true}), "15daa14792d7e8ec8513fe606506a9bc"},
		{"H.273 matrix 4, full range false", codePointsConversion(&box.CodePoints{Matrix: 4, FullRange: false}), "8e619801631e13fb25ccecd275cd4a60"},
		{"H.273 matrix 6, full range true", codePointsConversion(&box.CodePoints{Matrix: 6, FullRange: true}), "aa2e6e924fff596bc279917c88a656f7"},
		{"H.273 matrix 6, full range false", codePointsConversion(&box.CodePoints{Matrix: 6, FullRange: false}), "23ab8a4c11d8780de6c84b80f386ce53"},
		{"H.273 matrix 7, full range true", codePointsConversion(&box.CodePoints{Matrix: 7, FullRange: true}), "6f2d6763a769519ed7585b2354f89ba2"},
		{"H.273 matrix 7, full range false", codePointsConversion(&box.CodePoints{Matrix: 7, FullRange: false}), "8b3b452fbfc76b3bb2676361bc047f5c"},
		{"H.273 matrix 9, full range true", codePointsConversion(&box.CodePoints{Matrix: 9, FullRange: true}), "fb694ceb3fc8d326539e4c393d53d08e"},
		{"H.273 matrix 9, full range false", codePointsConversion(&box.CodePoints{Matrix: 9, FullRange: false}), "916c0a33c049c0def6401257bb062932"},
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
