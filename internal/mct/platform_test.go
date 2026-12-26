package mct

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"runtime"
	"testing"
)

// TestIrreversibleTransformIsTheSameOnEveryPlatform holds every bit of what
// the irreversible color transform returns to hashes. Its last bits decide an
// encoded file wherever a result lies on the edge of a quantization step,
// which with a step of a half is every result that is a multiple of it.
//
// The hashes are this library's own: they are what its amd64 build, which
// does not fuse x*y+z, computed at commit 527f4b3, before the products were
// made explicit. They hold platforms to each other and say nothing about
// whether the transform is right.
func TestIrreversibleTransformIsTheSameOnEveryPlatform(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(a, b, c []float64)
		want [3]string
	}{
		{"forward", ForwardICT, [3]string{
			"f12be99863a1a8ed8329f88f39477106", "baa0ce007dcb7607b747b31cc2b4bf80", "f00ebf7f11ec41be2342d25b70ec7263"}},
		{"inverse", InverseICT, [3]string{
			"327c23240236c78999d31690c297d8cf", "4d2f3cb618bbf0fd0be413e630dd73d6", "001d52acc9b5f2c244d077f85db47d5e"}},
	} {
		seed := uint32(20061)
		var v [3][]float64
		for i := range v {
			v[i] = make([]float64, 5000)
			for j := range v[i] {
				seed = seed*1664525 + 1013904223
				v[i][j] = float64(int32(seed) >> 24)
			}
		}
		c.run(v[0], v[1], v[2])
		for i := range v {
			h := sha256.New()
			_ = binary.Write(h, binary.BigEndian, v[i])
			if got := hex.EncodeToString(h.Sum(nil)[:16]); got != c.want[i] {
				t.Errorf("%s: component %d hashes to %s on %s/%s, want %s",
					c.name, i, got, runtime.GOOS, runtime.GOARCH, c.want[i])
			}
		}
	}
}
