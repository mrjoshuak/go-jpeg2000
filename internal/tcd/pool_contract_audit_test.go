package tcd

import (
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/entropy"
)

// TestAuditDecodeCodeBlockHTResultsAreIndependent decodes several HT
// code-blocks through one TileDecoder and only then looks at each block's
// coefficients.
//
// DecodeCodeBlock takes its block decoder from a pool and returns it before it
// returns. If a block's Coefficients were a view of that decoder's buffer, as
// they were before the decoder's output was copied, the next block decoded —
// by the same pooled decoder, in this one goroutine — would overwrite them.
// So this needs neither concurrency nor the race detector: it is the same
// defect as the one in the packet decoder, in the one place it is sequential.
func TestAuditDecodeCodeBlockHTResultsAreIndependent(t *testing.T) {
	header := &codestream.Header{
		ImageWidth: 64, ImageHeight: 64, NumComponents: 1,
		TileWidth: 64, TileHeight: 64, NumTilesX: 1, NumTilesY: 1,
		ComponentInfo: []codestream.ComponentInfo{{BitDepth: 8, SubsamplingX: 1, SubsamplingY: 1}},
		CodingStyle: codestream.CodingStyleDefault{
			NumDecompositions: 3, CodeBlockWidthExp: 2, CodeBlockHeightExp: 2,
			CodeBlockStyle: 0x40, WaveletTransform: 1,
		},
		Capabilities: &codestream.CapabilitiesMarker{Pcap: codestream.CapPcapHTJ2K},
	}
	dec := NewTileDecoder(header)
	if !dec.htj2k {
		t.Fatal("tile decoder is not in HT mode")
	}

	type block struct {
		w, h, band int
		data       []int32
		cb         *CodeBlock
	}
	shapes := []struct{ w, h, band int }{
		{16, 16, entropy.BandLL}, {16, 16, entropy.BandHH}, {8, 8, entropy.BandHL},
		{16, 4, entropy.BandLH}, {16, 16, entropy.BandHL}, {3, 5, entropy.BandLL},
	}
	// Several rounds: the race detector makes sync.Pool discard a quarter of
	// what is returned to it, so one pair of decodes may not share a decoder.
	for round := 0; round < 8; round++ {
		var blocks []block
		for i, s := range shapes {
			b := block{w: s.w, h: s.h, band: s.band, data: make([]int32, s.w*s.h)}
			for k := range b.data {
				b.data[k] = int32((k*(7+i)+round*13)%251) - 125 + int32(i)
			}
			b.data[0] = int32(100 + i)
			enc := entropy.NewHTEncoder(s.w, s.h)
			enc.SetData(b.data)
			seg := enc.Encode(s.band)
			if seg == nil {
				t.Fatalf("block %d: no segment", i)
			}
			b.cb = &CodeBlock{Index: i, X0: 0, Y0: 0, X1: s.w, Y1: s.h,
				Data: append([]byte(nil), seg...), TotalBitPlanes: 9}
			blocks = append(blocks, b)
		}
		for i, b := range blocks {
			if err := dec.DecodeCodeBlock(b.cb, b.band); err != nil {
				t.Fatalf("block %d: %v", i, err)
			}
		}
		for i, b := range blocks {
			if len(b.cb.Coefficients) != len(b.data) {
				t.Fatalf("round %d block %d: %d coefficients, want %d", round, i, len(b.cb.Coefficients), len(b.data))
			}
			for k := range b.data {
				if b.cb.Coefficients[k] != b.data[k] {
					t.Fatalf("round %d block %d (%dx%d): coefficient %d is %d after later blocks were decoded, want %d",
						round, i, b.w, b.h, k, b.cb.Coefficients[k], b.data[k])
				}
			}
		}
	}
}
