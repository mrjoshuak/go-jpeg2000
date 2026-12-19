package tcd

import (
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestDequantizeLeavesATruncatedIndexAtItsMidpoint checks the two
// reconstruction rules of ISO/IEC 15444-1 E.1.1.2 against each other on one
// band with a step size of exactly two.
//
// A quantization index q decoded down to its last bit-plane stands for the
// interval [q, q+1) steps and is reconstructed at its centre, (q + 1/2)Δ. One
// whose n lowest bit-planes were never decoded stands for 2^n steps starting
// at its decoded bits, and the block decoder hands it over already at the
// centre of that, a whole number of steps: it is reconstructed at qΔ, and
// adding the half step again would put every such coefficient half a step off
// centre, always away from zero.
func TestDequantizeLeavesATruncatedIndexAtItsMidpoint(t *testing.T) {
	h := &codestream.Header{
		ImageWidth: 4, ImageHeight: 2,
		TileWidth: 4, TileHeight: 2,
		NumComponents: 1, NumTilesX: 1, NumTilesY: 1,
		ComponentInfo: []codestream.ComponentInfo{
			{BitDepth: 7, SubsamplingX: 1, SubsamplingY: 1}, // 8-bit unsigned
		},
		CodingStyle: codestream.CodingStyleDefault{
			NumDecompositions: 0,
			WaveletTransform:  0, // 9/7 irreversible
		},
		Quantization: codestream.QuantizationDefault{
			QuantizationStyle: 2, // scalar expounded
			// E-3: Δ = 2^(R_b - ε_b)(1 + μ_b/2^11). The one band is LL of an
			// 8-bit component, so R_b = 8, and ε_b = 7 with μ_b = 0 is Δ = 2.
			StepSizes: []codestream.StepSize{{Mantissa: 0, Exponent: 7}},
		},
	}
	d := NewTileDecoder(h)
	if err := d.InitTile(0); err != nil {
		t.Fatal(err)
	}
	tc := d.Tile().Components[0]
	copy(tc.Data, []int32{3, -3, 3, -3, 0, 0, 1, -1})
	if tc.Truncated != nil {
		t.Fatal("a new tile-component already has truncation marks")
	}
	// Entries 2, 3 and 5 were cut short; 5 is zero and stays zero either way.
	for _, i := range []int{2, 3, 5} {
		tc.MarkTruncated(i)
	}
	// Marks outside the component are ignored, not a fault.
	tc.MarkTruncated(-1)
	tc.MarkTruncated(len(tc.Data))

	tc.DataFloat = make([]float64, len(tc.Data))
	d.dequantize(tc, 4, 2, 0)

	want := []float64{7, -7, 6, -6, 0, 0, 3, -3}
	for i, w := range want {
		if tc.DataFloat[i] != w {
			t.Errorf("entry %d: index %d (truncated %v) dequantized to %v, want %v",
				i, tc.Data[i], tc.Truncated[i], tc.DataFloat[i], w)
		}
	}
}
