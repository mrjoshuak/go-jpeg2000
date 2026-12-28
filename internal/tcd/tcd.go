// Package tcd holds a tile while it is decoded: the geometry of the tile and
// of each of its components, the arrays the block decoder fills, and the
// dequantization and inverse wavelet transform that turn those coefficients
// into samples.
//
// It does not code blocks or read packets. The root package does both, for
// decoding and for encoding; the tile encoder, packet layer and tag tree this
// package once held were never called and were deleted in December 2026.
package tcd

import (
	"fmt"
	"math"
	"math/bits"
	"sort"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/dwt"
	"github.com/mrjoshuak/go-jpeg2000/internal/mct"
)

// Tile represents a single tile in the image.
type Tile struct {
	// Tile bounds in image coordinates
	X0, Y0, X1, Y1 int

	// Components
	Components []*TileComponent
}

// TileComponent represents a single component within a tile.
type TileComponent struct {
	// Component index
	Index int

	// Component bounds (may differ due to subsampling). With a resolution
	// reduction in force these are the bounds of the reduced grid, which is
	// what Data is sized for.
	X0, Y0, X1, Y1 int

	// Component bounds at full resolution, before any reduction. Every
	// subband coordinate in the codestream is derived from these
	// (ISO/IEC 15444-1 B.5), so a decoder that has discarded resolutions
	// still has to partition with them.
	FullX0, FullY0, FullX1, FullY1 int

	// Outside says that the caller has no use for the samples (SetReach). The
	// bounds are all there is of such a component: it has no Data, and no
	// transform is run for it.
	Outside bool

	// Coefficient data
	Data []int32

	// Wide coefficient data. A binary32 component's reversible 5/3
	// coefficients need 33 to 35 magnitude bit-planes, which int32 cannot
	// hold; when the codestream's own magnitude budget says so, the block
	// decoder writes here and Data is left unused. Otherwise it is set by
	// ApplyInverseDWT, beside Data, where a sample did not fit int32.
	Data64 []int64

	// Floating point data for 9-7 transform
	DataFloat []float64

	// Truncated marks the entries of Data that were not decoded down to their
	// last bit-plane, because the codestream holds fewer coding passes for
	// their code-block than its bit-planes allow. Such an entry already sits
	// at the midpoint of the interval its missing planes leave open, so
	// dequantization must not add the half step it adds to a fully decoded
	// one. It is nil until MarkTruncated is called, which for a codestream
	// nothing was discarded from is never.
	Truncated []bool
}

// MarkTruncated records that entry i of Data was not decoded down to its last
// bit-plane. See TileComponent.Truncated.
func (tc *TileComponent) MarkTruncated(i int) {
	if i < 0 || i >= len(tc.Data) {
		return
	}
	if tc.Truncated == nil {
		tc.Truncated = make([]bool, len(tc.Data))
	}
	tc.Truncated[i] = true
}

// DefaultSampleLimit is the ceiling on the number of coefficient samples a
// single tile-component may occupy when the caller has not set an explicit
// limit. Callers that know how many bytes the input actually contains should
// call SetSampleLimit with a bound derived from that length.
const DefaultSampleLimit = 1 << 28 // 256M samples = 1 GiB of int32

// TileDecoder decodes a single tile.
type TileDecoder struct {
	header           *codestream.Header
	tile             *Tile
	reduceResolution int // number of finest resolution levels to skip
	sampleLimit      int // ceiling on samples allocated for one tile
	reach            func(tc *TileComponent) bool
	wide             bool // coefficients need 64-bit words; see Header.WideSamples
}

// NewTileDecoder creates a new tile decoder.
func NewTileDecoder(header *codestream.Header) *TileDecoder {
	return &TileDecoder{
		header:      header,
		sampleLimit: DefaultSampleLimit,
		wide:        header.WideSamples(),
	}
}

// SetSampleLimit bounds the total number of coefficient samples InitTile will
// allocate for one tile across all components. A non-positive limit restores
// the default. This is the guard that keeps a corrupt SIZ marker in a small
// file from driving a multi-gigabyte allocation.
func (d *TileDecoder) SetSampleLimit(n int) {
	if n <= 0 {
		n = DefaultSampleLimit
	}
	d.sampleLimit = n
}

// SampleLimit returns the current per-tile sample allocation limit.
func (d *TileDecoder) SampleLimit() int {
	if d.sampleLimit <= 0 {
		return DefaultSampleLimit
	}
	return d.sampleLimit
}

// SetReach has InitTile ask of each tile-component that holds samples, its
// bounds set, whether the caller wants them. One it does not want gets no
// planes and is not counted against the sample limit. Nil wants them all.
func (d *TileDecoder) SetReach(reach func(tc *TileComponent) bool) {
	d.reach = reach
}

// SetReduceResolution sets the number of finest resolution levels to skip.
// 0 means full resolution. N means skip the N finest levels.
func (d *TileDecoder) SetReduceResolution(n int) {
	d.reduceResolution = n
}

// ReduceResolution returns the current resolution reduction level.
func (d *TileDecoder) ReduceResolution() int {
	return d.reduceResolution
}

// Tile returns the current tile being decoded.
func (d *TileDecoder) Tile() *Tile {
	return d.tile
}

// InitTileOf initializes a tile for decoding, with the components given, in
// order, and no others: the ones the tile holds samples of, where the caller
// knows them.
//
// Every quantity used here comes from the file: the tile grid, the tile and
// image origins, the per-component subsampling factors and the number of
// wavelet decomposition levels. Each is checked before it is used to divide,
// to shift, or to size the coefficient slice, and the total allocation is held
// under the decoder's sample limit. A header that cannot describe a decodable
// tile produces an error instead of a panic, a negative-length make, or an
// allocation the input could not justify.
func (d *TileDecoder) InitTileOf(tileIndex int, comps []int) error {
	h := d.header

	numTilesX := int(h.NumTilesX)
	numTilesY := int(h.NumTilesY)
	if numTilesX <= 0 || numTilesY <= 0 {
		return fmt.Errorf("tcd: tile grid is %dx%d, must be at least 1x1", h.NumTilesX, h.NumTilesY)
	}
	if numTilesX > codestream.MaxTiles || numTilesY > codestream.MaxTiles ||
		numTilesX > codestream.MaxTiles/numTilesY {
		return fmt.Errorf("tcd: tile grid %dx%d exceeds the %d tile limit",
			numTilesX, numTilesY, codestream.MaxTiles)
	}
	if tileIndex < 0 || tileIndex >= numTilesX*numTilesY {
		return fmt.Errorf("tcd: tile index %d is out of range (%d tiles)",
			tileIndex, numTilesX*numTilesY)
	}
	if len(h.ComponentInfo) != int(h.NumComponents) {
		return fmt.Errorf("tcd: SIZ declares %d components but carries %d component records",
			h.NumComponents, len(h.ComponentInfo))
	}
	if h.NumComponents == 0 {
		return fmt.Errorf("tcd: SIZ declares no components")
	}

	numDecomp := int(h.CodingStyle.NumDecompositions)
	if numDecomp > codestream.MaxDecompositionLevels {
		return fmt.Errorf("tcd: COD declares %d decomposition levels, above the %d limit",
			numDecomp, codestream.MaxDecompositionLevels)
	}

	// Calculate tile bounds
	tileX := tileIndex % numTilesX
	tileY := tileIndex / numTilesX

	x0, y0, x1, y1 := h.TileBounds(tileX, tileY)
	if x1 <= x0 || y1 <= y0 {
		return fmt.Errorf("tcd: tile %d has empty bounds [%d,%d)x[%d,%d)",
			tileIndex, x0, x1, y0, y1)
	}

	// Clamp reduceResolution to valid range
	reduce := d.reduceResolution
	if reduce < 0 {
		reduce = 0
	}
	if reduce > numDecomp {
		reduce = numDecomp
	}

	// The tile is built into a local and only published on success, so that a
	// caller which ignores the error can never observe a half-initialised tile
	// with nil components.
	d.tile = nil
	tile := &Tile{
		X0:         x0,
		Y0:         y0,
		X1:         x1,
		Y1:         y1,
		Components: make([]*TileComponent, 0, len(comps)),
	}

	limit := d.SampleLimit()
	total := 0

	// Initialize components
	for _, c := range comps {
		comp := h.ComponentInfo[c]
		if comp.SubsamplingX == 0 || comp.SubsamplingY == 0 {
			return fmt.Errorf("tcd: component %d has zero subsampling %dx%d",
				c, comp.SubsamplingX, comp.SubsamplingY)
		}

		// Apply subsampling
		cx0 := ceilDiv(x0, int(comp.SubsamplingX))
		cy0 := ceilDiv(y0, int(comp.SubsamplingY))
		cx1 := ceilDiv(x1, int(comp.SubsamplingX))
		cy1 := ceilDiv(y1, int(comp.SubsamplingY))
		fx0, fy0, fx1, fy1 := cx0, cy0, cx1, cy1

		// Apply resolution reduction to component bounds
		for i := 0; i < reduce; i++ {
			cx0 = ceilDiv(cx0, 2)
			cy0 = ceilDiv(cy0, 2)
			cx1 = ceilDiv(cx1, 2)
			cy1 = ceilDiv(cy1, 2)
		}

		tc := &TileComponent{
			Index:  c,
			X0:     cx0,
			Y0:     cy0,
			X1:     cx1,
			Y1:     cy1,
			FullX0: fx0,
			FullY0: fy0,
			FullX1: fx1,
			FullY1: fy1,
		}

		tile.Components = append(tile.Components, tc)

		// A tile-component may hold no samples, and that is not an error. Its
		// corners are ceilings (Equations B-12 and B-14), and two ceilings can
		// meet: a tile one sample wide at an odd position has nothing of a
		// component subsampled by two, and a tile a few rows high has nothing
		// left a few resolutions down. Such a tile-component is initialized
		// with no planes, its packets are read like any other's, and nothing
		// of it is copied out. Refusing it made a reduced decode fail on files
		// OpenJPEG reads, whenever a tile at the edge reduced to nothing.
		width := cx1 - cx0
		height := cy1 - cy0
		if width <= 0 || height <= 0 {
			continue
		}
		if d.reach != nil && !d.reach(tc) {
			tc.Outside = true
			continue
		}
		if height > limit/width {
			return fmt.Errorf("tcd: tile %d component %d needs %dx%d samples, above the %d sample limit for this input",
				tileIndex, c, width, height, limit)
		}
		samples := width * height
		if total > limit-samples {
			return fmt.Errorf("tcd: tile %d needs more than the %d sample limit for this input",
				tileIndex, limit)
		}
		total += samples
	}

	// Nothing is allocated until the whole tile is known to be within the
	// limit. Allocated as they were counted, 16,384 components of 1024x1024
	// came to 1 GiB before the one that passed it.
	for _, tc := range tile.Components {
		samples := (tc.X1 - tc.X0) * (tc.Y1 - tc.Y0)
		if tc.Outside || samples == 0 {
			continue
		}
		tc.Data = make([]int32, samples)
		if d.wide {
			tc.Data64 = make([]int64, samples)
		}
	}

	d.tile = tile
	return nil
}

// Component returns the tile's component with the given number, or nil for one
// it was not initialized with.
func (t *Tile) Component(index int) *TileComponent {
	i := sort.Search(len(t.Components), func(i int) bool { return t.Components[i].Index >= index })
	if i == len(t.Components) || t.Components[i].Index != index {
		return nil
	}
	return t.Components[i]
}

// ApplyInverseDWT applies the inverse wavelet transform.
func (d *TileDecoder) ApplyInverseDWT(tc *TileComponent) {
	h := d.header.CodingStyle
	numLevels := int(h.NumDecompositions) - d.reduceResolution
	if numLevels < 0 {
		numLevels = 0
	}
	// The decomposition count comes from COD; a file may declare up to 255 of
	// them, and each level allocates a dimension record.
	if numLevels > codestream.MaxDecompositionLevels {
		numLevels = codestream.MaxDecompositionLevels
	}

	width := tc.X1 - tc.X0
	height := tc.Y1 - tc.Y0

	if tc.Outside || width <= 0 || height <= 0 || width*height > len(tc.Data) {
		return
	}
	if d.wide {
		// The wide path is reversible by construction: WideSamples only
		// reports a magnitude budget above 32 bits for the 5/3 transform.
		if numLevels > 0 && width*height <= len(tc.Data64) {
			dwt.ReconstructMultiLevel53Tile64(tc.Data64, width, height, tc.X0, tc.Y0, numLevels)
		}
		return
	}
	// Zero decomposition levels still leaves the LL band quantized, so the
	// irreversible path has work to do even when the transform does not. Only
	// the reversible path can return here.
	if numLevels == 0 && h.WaveletTransform == 1 {
		return
	}

	// The synthesis runs at the tile-component's own origin: which
	// coefficients are lowpass depends on whether the coordinate they sit at
	// is even, and only a tile at the image origin can assume they all are.
	// At the origin the two forms agree sample for sample, which
	// TestTileMatchesOriginZero in the dwt package checks.
	if h.WaveletTransform == 1 {
		if synthesis53Overflows(tc.Data[:width*height], numLevels) {
			tc.reconstruct53In64(width, height, numLevels)
			return
		}
		// 5-3 reversible. The tiled form carries 64-bit intermediates
		// throughout, so it covers what ReconstructMultiLevel53_32bit exists
		// for: full-range int32 samples, as the float pipeline produces.
		if tc.X0 == 0 && tc.Y0 == 0 {
			if d.needs32BitDWT() {
				dwt.ReconstructMultiLevel53_32bit(tc.Data, width, height, numLevels)
			} else {
				dwt.ReconstructMultiLevel53(tc.Data, width, height, numLevels)
			}
		} else {
			dwt.ReconstructMultiLevel53Tile(tc.Data, width, height, tc.X0, tc.Y0, numLevels)
		}
	} else {
		// 9-7 irreversible. What the block coder carries is not a coefficient
		// but a quantization index, so it has to be scaled by the subband's
		// step size before the transform can undo anything. This step used to
		// be missing entirely: the indices went straight into the inverse
		// transform, which is only correct when every step size is one.
		tc.DataFloat = make([]float64, len(tc.Data))
		// Dequantise first — the irreversible path carries explicit step
		// sizes — then reconstruct with the tile-aware transform, since a tile
		// away from the image origin has a different subband parity.
		d.dequantize(tc, width, height, numLevels)
		if tc.X0 == 0 && tc.Y0 == 0 {
			dwt.ReconstructMultiLevel97(tc.DataFloat, width, height, numLevels)
		} else {
			dwt.ReconstructMultiLevel97Tile(tc.DataFloat, width, height, tc.X0, tc.Y0, numLevels)
		}
		for i, v := range tc.DataFloat {
			tc.Data[i] = RoundSample(v)
		}
	}
}

// synthesis53Overflows reports whether the inverse 5/3 of these coefficients
// could pass what the 32-bit transforms compute in. One line of synthesis
// makes an even sample of at most L + H/2 + 1 and an odd one of at most
// L + 3H/2 + 1 from lowpass values up to L and highpass ones up to H, by the
// two lifting steps, so a level of rows and columns adds at most
// 21H/4 + 7/2 to its lowpass band. The bound rounds that up to 6H + 4, and
// leaves the factor of two that a sum of two samples needs. Magnitudes are
// taken up to the next power of two, which one pass without a branch finds.
func synthesis53Overflows(coeffs []int32, levels int) bool {
	set := int32(0)
	for _, v := range coeffs {
		set |= v ^ v>>31
	}
	peak := int64(1) << bits.Len32(uint32(set))
	return peak+int64(levels)*(6*peak+4) >= 1<<30-1
}

// reconstruct53In64 is the inverse 5/3 of tc.Data in 64 bits, for coefficients
// whose synthesis may not fit 32. The samples go back to tc.Data, each as the
// nearest int32, and where one did not fit tc.Data64 keeps them all for the
// color transform, which can bring them back into range.
func (tc *TileComponent) reconstruct53In64(width, height, numLevels int) {
	wide := make([]int64, width*height)
	for i := range wide {
		wide[i] = int64(tc.Data[i])
	}
	dwt.ReconstructMultiLevel53Tile64(wide, width, height, tc.X0, tc.Y0, numLevels)
	for i, v := range wide {
		tc.Data[i] = mct.SaturateInt32(v)
		if int64(tc.Data[i]) != v {
			tc.Data64 = wide
		}
	}
}

// Samples64 is the component's samples in 64 bits: those of a synthesis that
// needed them, or Data's.
func (tc *TileComponent) Samples64() []int64 {
	if tc.Data64 != nil {
		return tc.Data64
	}
	wide := make([]int64, len(tc.Data))
	for i, v := range tc.Data {
		wide[i] = int64(v)
	}
	return wide
}

// RoundSample converts a reconstructed sample to an integer: the nearest one,
// and for an exact half the even one.
//
// The rule for halves matters more than it looks. Reconstruction puts every
// nonzero coefficient at the center of its quantization bin, (|q| + 1/2)·Δ_b,
// so a codestream with a step size of one and no wavelet levels — which is
// what `opj_compress -I -n 1` writes — reconstructs every nonzero sample at
// exactly a half. Rounding those with floor(v + 1/2) sends every positive one
// up and leaves every negative one where it is: measured against OpenJPEG's
// own decode of such a file, 599 of 1200 samples differed and the mean signed
// difference was +0.50. OpenJPEG rounds with lrintf, which is this rule, and
// the difference is then zero. OpenJPH 0.33.0 rounds a half away from zero in
// the code an arm64 build runs, and to even in its SSE2 and AVX2 code, so the
// two references can differ from each other on such a file; neither rule has a
// signed bias, and with this one neither does this decoder.
//
// With one or more wavelet levels the synthesis filters are irrational and an
// exact half all but never occurs; the three rules then give the same answer.
//
// A sample outside int32, which only a damaged or hostile file reconstructs,
// becomes the nearest int32. Go leaves the conversion of such a value to the
// platform: amd64 gave -2^31 for one too large and arm64 2^31-1.
func RoundSample(v float64) int32 {
	r := math.RoundToEven(v)
	if !(r < math.MaxInt32) {
		return math.MaxInt32
	}
	if r < math.MinInt32 {
		return math.MinInt32
	}
	return int32(r)
}

// dequantize expands the quantization indices in tc.Data into coefficients in
// tc.DataFloat, using the step sizes in force for the component: its QCC's, or
// the QCD's.
//
// ISO/IEC 15444-1 E.1.1 reconstructs the center of the quantization bin: a
// nonzero index q becomes sign(q)·(|q| + 1/2)·Δ_b, and a zero index becomes
// zero. OpenJPH does the same, by construction — its block decoder sets bit 0
// of every decoded magnitude, which is the half, and scales by Δ_b/2^(31−K_max)
// to cancel the shift the block coder applied.
//
// An index whose low bit-planes were never decoded is the exception
// (E.1.1.2): its bin is 2^n steps wide for n missing planes, the block decoder
// has already placed it at the center of that, and the center is a whole
// number of steps. Adding the half step again would bias every such
// coefficient away from zero.
//
// The subbands are walked at the tile-component's own coordinates. Their sizes
// depend on where the tile-component starts (ISO/IEC 15444-1 Equation B-15),
// and the block decoder has already placed the indices by those coordinates;
// walking them as if the tile-component began at zero applied the neighboring
// band's step size along the band edges of every tile that does not. Measured
// against OpenJPEG on its own 96x64 codestream cut into 40x40 tiles, 3222 of
// 6144 samples came back different, where the untiled file differed on 9.
func (d *TileDecoder) dequantize(tc *TileComponent, width, height, numLevels int) {
	h := d.header
	// R_b, the nominal dynamic range a step size is relative to, starts from
	// the bit depth of the component the subband belongs to (E.1.1.1,
	// Equation E-3). This used to take the widest component's for all of
	// them, which is the same number until components differ in depth and
	// then scales the narrower ones' coefficients by a power of two.
	prec := h.MaxPrecision()
	if tc.Index >= 0 && tc.Index < len(h.ComponentInfo) {
		prec = h.ComponentInfo[tc.Index].Precision()
	}
	q := h.QuantizationFor(tc.Index)
	codestream.ForEachSubbandAt(tc.X0, tc.Y0, tc.X0+width, tc.Y0+height, numLevels+1, func(sb codestream.SubbandRect) {
		delta := q.Step(sb.Index).Delta(prec + codestream.BandGainLog2(sb.Res, sb.Detail))
		for y := 0; y < sb.H; y++ {
			row := (sb.Y0 + y) * width
			for x := 0; x < sb.W; x++ {
				i := row + sb.X0 + x
				if i < 0 || i >= len(tc.Data) {
					continue
				}
				v := tc.Data[i]
				half := 0.5
				if tc.Truncated != nil && tc.Truncated[i] {
					half = 0
				}
				switch {
				case v > 0:
					tc.DataFloat[i] = float64((float64(v) + half) * delta)
				case v < 0:
					tc.DataFloat[i] = float64(-(float64(-v) + half) * delta)
				default:
					tc.DataFloat[i] = 0
				}
			}
		}
	})
}

// needs32BitDWT returns true if 32-bit-safe DWT arithmetic is required.
func (d *TileDecoder) needs32BitDWT() bool {
	for _, ci := range d.header.ComponentInfo {
		if ci.Precision() > 16 {
			return true
		}
	}
	return false
}

// Helper functions

// ceilDiv returns ceil(a/b). A non-positive divisor can only come from a
// header value that was not validated; returning 0 keeps the caller from
// faulting, and the caller's own bounds checks reject the resulting geometry.
//
// It does not form a+b-1, which wraps on a 32-bit target when a is a
// coordinate near 2^31-1: see codestream.CeilShift.
func ceilDiv(a, b int) int {
	if b <= 0 {
		return 0
	}
	return codestream.CeilDiv(a, b)
}
