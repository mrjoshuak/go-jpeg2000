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
// one rounding on some architectures and not on others. The arm64 build
// fuses 20 in the 9/7 lifting steps and the amd64 build none, and the 9/7
// coefficients of a 61x47 image differ in 94% of places by up to 2.7e-13.
// The nine cases here agree on darwin/arm64, darwin/amd64, linux/arm64,
// linux/amd64 (GOAMD64 v1 and v3) and linux/386. They are not all that is
// so: defect 80 is a lossy color encode with one resolution that writes a
// different file on arm64 than on amd64.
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

// TestResultsAreTheSameOnEveryPlatform encodes a fixed image nine ways,
// lossless and lossy, Part 1 and HT, gray and color, decodes each, and
// requires the hash of every codestream and every decoded image to be the
// one written above. CI runs it on linux/amd64, linux/arm64, linux/386,
// macOS and Windows, so a result that depends on the platform fails on the
// platform it differs on. On a failure it prints the table as this platform
// computes it.
func TestResultsAreTheSameOnEveryPlatform(t *testing.T) {
	var got bytes.Buffer
	bad := 0
	for _, c := range platformCases {
		opts := c.opts
		var cs bytes.Buffer
		if err := Encode(&cs, platformImage(c.rgb), &opts); err != nil {
			t.Fatalf("%s: encode: %v", c.name, err)
		}
		m, err := Decode(bytes.NewReader(cs.Bytes()))
		if err != nil {
			t.Fatalf("%s: decode: %v", c.name, err)
		}
		enc, dec := shortHash(cs.Bytes()), shortHash(samplesOf(m))
		fmt.Fprintf(&got, "\t%q: %q, %q,\n", c.name, enc, dec)
		if enc != c.encoded {
			bad++
			t.Errorf("%s: the codestream (%d bytes) hashes to %s on %s/%s, and to %s where the table was made",
				c.name, cs.Len(), enc, runtime.GOOS, runtime.GOARCH, c.encoded)
		}
		if dec != c.decoded {
			bad++
			t.Errorf("%s: the decoded image hashes to %s on %s/%s, and to %s where the table was made",
				c.name, dec, runtime.GOOS, runtime.GOARCH, c.decoded)
		}
	}
	if bad > 0 {
		t.Logf("the hashes on %s/%s:\n%s", runtime.GOOS, runtime.GOARCH, got.String())
	}
}
