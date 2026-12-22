package jpeg2000

import (
	"bytes"
	"testing"
	"time"
)

// TestTheTileWalkEndsWhereTheDataDoes decodes a header that declares 65,535
// layers over the 5,472 precincts of a 128x128 image under the smallest
// partition (64^2 + 32^2 + 16^2 + 8^2 + 4^2 of 2x2 samples and 4^2 of one,
// B.6), with one byte of data: a single empty packet (B.10.3). That is
// 358,607,520 packets by the header and one in the file.
//
// The decoder walked all of them. Reading a packet that is not there does
// nothing, but it did nothing 358 million times, which took six seconds; the
// precinct budget admits a hundred times as many precincts, and the layers
// are 16 bits of the file's choosing. The walk now stops where the data
// does, so this takes as long as a 128x128 image of nothing takes.
//
// The answer is what it was: no coefficient arrives, so every sample is the
// level shift of an unsigned 8-bit component, 128 (G.1.2).
func TestTheTileWalkEndsWhereTheDataDoes(t *testing.T) {
	spec := baseHeader(128, 128)
	spec.layers, spec.precincts, spec.data = 65535, smallestPrecincts(5), []byte{0}
	cs := spec.codestream()

	start := time.Now()
	got, err := DecodeFloat(bytes.NewReader(cs))
	took := time.Since(start)
	if err != nil {
		t.Fatalf("DecodeFloat: %v", err)
	}
	for i, v := range got.Components[0] {
		if v != 128 {
			t.Fatalf("sample %d is %v; with no coefficients every sample is 128", i, v)
		}
	}
	// It takes a few milliseconds. The limit is loose so that a loaded
	// machine does not fail it, and still a fraction of what the walk took.
	if limit := time.Second * allocBudgetScale; took > limit {
		t.Errorf("decoding a %d-byte codestream that holds one packet took %v, more than %v: the walk went on "+
			"past the end of the data", len(cs), took, limit)
	}
}
