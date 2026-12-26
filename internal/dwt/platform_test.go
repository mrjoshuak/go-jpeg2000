package dwt

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"runtime"
	"testing"
)

// platformSamples is n integers of up to 16 bits from a fixed generator.
func platformSamples(n int) []float64 {
	seed := uint32(20061)
	v := make([]float64, n)
	for i := range v {
		seed = seed*1664525 + 1013904223
		v[i] = float64(int32(seed) >> 16)
	}
	return v
}

// floatHash is the first 16 bytes of the SHA-256 of the bits of v, in hex.
func floatHash(v []float64) string {
	h := sha256.New()
	_ = binary.Write(h, binary.BigEndian, v)
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// TestIrreversibleTransformsAreTheSameOnEveryPlatform holds every bit of what
// the 9/7 transforms return to hashes, since a difference between platforms
// is in the last bits and reaches an encoded file only where a coefficient
// lies on the edge of a quantization step. The sizes are odd and even, so
// that both forms of each end of a line run.
//
// The hashes are this library's own: they are what its amd64 build, which
// does not fuse x*y+z, computed at commit 527f4b3, before the products were
// made explicit. They hold platforms to each other and say nothing about
// whether the transform is right.
func TestIrreversibleTransformsAreTheSameOnEveryPlatform(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(v []float64, w, h int)
		w, h int
		want string
	}{
		{"forward 61x47", func(v []float64, w, h int) { DecomposeMultiLevel97(v, w, h, 1) }, 61, 47, "1de6cbd0bade481c6b9c85a1e87bdf2a"},
		{"forward 64x48", func(v []float64, w, h int) { DecomposeMultiLevel97(v, w, h, 1) }, 64, 48, "6d80c352d30c456ade80721a1906d982"},
		{"forward 61x47, 5 levels", func(v []float64, w, h int) { DecomposeMultiLevel97(v, w, h, 5) }, 61, 47, "ef200fb7c52a672cedca0ba2d3e0b26d"},
		{"inverse 61x47", func(v []float64, w, h int) { ReconstructMultiLevel97(v, w, h, 1) }, 61, 47, "772b6967b4ffd7eaa44c9368004b1022"},
		{"inverse 64x48", func(v []float64, w, h int) { ReconstructMultiLevel97(v, w, h, 1) }, 64, 48, "72f77d040ff4b4aaece25ec7eb93daed"},
		{"inverse 61x47, 5 levels", func(v []float64, w, h int) { ReconstructMultiLevel97(v, w, h, 5) }, 61, 47, "f7cc8bdc70cbfa5bc491285467102038"},
		{"forward 61x47 at (3, 5), 5 levels", func(v []float64, w, h int) { DecomposeMultiLevel97Tile(v, w, h, 3, 5, 5) }, 61, 47, "aba81a5c9d531f3ba1c85f2fa9acbd1f"},
		{"inverse 61x47 at (3, 5), 5 levels", func(v []float64, w, h int) { ReconstructMultiLevel97Tile(v, w, h, 3, 5, 5) }, 61, 47, "ff51c251822e192d1dfa74186e61489c"},
	} {
		v := platformSamples(c.w * c.h)
		c.run(v, c.w, c.h)
		for i := range v {
			if math.IsNaN(v[i]) || math.IsInf(v[i], 0) {
				t.Fatalf("%s: coefficient %d is %v", c.name, i, v[i])
			}
		}
		if got := floatHash(v); got != c.want {
			t.Errorf("%s: hashes to %s on %s/%s, want %s", c.name, got, runtime.GOOS, runtime.GOARCH, c.want)
		}
	}
}
