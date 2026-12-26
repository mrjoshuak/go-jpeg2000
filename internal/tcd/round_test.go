package tcd

import (
	"math"
	"testing"
)

// TestRoundSampleOutsideInt32 checks that a sample int32 cannot hold becomes
// the nearest one it can. The Go specification leaves int32(v) to the
// platform there: amd64 returned -2^31 for every one of them and arm64 the
// nearest.
func TestRoundSampleOutsideInt32(t *testing.T) {
	for _, c := range []struct {
		v    float64
		want int32
	}{
		{math.MaxInt32, math.MaxInt32},
		{math.MaxInt32 - 0.6, math.MaxInt32 - 1},
		{math.MaxInt32 + 0.4, math.MaxInt32},
		{math.MaxInt32 + 0.6, math.MaxInt32},
		{5e9, math.MaxInt32},
		{1e19, math.MaxInt32},
		{math.Inf(1), math.MaxInt32},
		{math.MinInt32, math.MinInt32},
		{math.MinInt32 + 0.6, math.MinInt32 + 1},
		{math.MinInt32 - 0.6, math.MinInt32},
		{-5e9, math.MinInt32},
		{-1e19, math.MinInt32},
		{math.Inf(-1), math.MinInt32},
		{2.5, 2},
		{-3.5, -4},
	} {
		if got := RoundSample(c.v); got != c.want {
			t.Errorf("RoundSample(%v) = %d, want %d", c.v, got, c.want)
		}
	}
}
