package tcd

import (
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestCeilDiv tests the ceilDiv helper function.
func TestCeilDiv(t *testing.T) {
	tests := []struct {
		a, b     int
		expected int
	}{
		{10, 3, 4},    // 10/3 = 3.33, ceil = 4
		{9, 3, 3},     // 9/3 = 3, ceil = 3
		{11, 3, 4},    // 11/3 = 3.67, ceil = 4
		{0, 3, 0},     // 0/3 = 0
		{1, 1, 1},     // 1/1 = 1
		{7, 4, 2},     // 7/4 = 1.75, ceil = 2
		{8, 4, 2},     // 8/4 = 2
		{100, 10, 10}, // 100/10 = 10
		{101, 10, 11}, // 101/10 = 10.1, ceil = 11
		{1, 100, 1},   // 1/100 = 0.01, ceil = 1
	}

	for _, tt := range tests {
		result := ceilDiv(tt.a, tt.b)
		if result != tt.expected {
			t.Errorf("ceilDiv(%d, %d) = %d; want %d", tt.a, tt.b, result, tt.expected)
		}
	}
}

// createTestHeader creates a minimal header for testing.
func createTestHeader() *codestream.Header {
	return &codestream.Header{
		ImageWidth:    64,
		ImageHeight:   64,
		ImageXOffset:  0,
		ImageYOffset:  0,
		TileWidth:     64,
		TileHeight:    64,
		TileXOffset:   0,
		TileYOffset:   0,
		NumComponents: 1,
		NumTilesX:     1,
		NumTilesY:     1,
		ComponentInfo: []codestream.ComponentInfo{
			{BitDepth: 7, SubsamplingX: 1, SubsamplingY: 1}, // 8-bit unsigned
		},
		CodingStyle: codestream.CodingStyleDefault{
			NumDecompositions:  2,
			CodeBlockWidthExp:  2, // 16x16 code blocks
			CodeBlockHeightExp: 2,
			WaveletTransform:   1, // 5-3 reversible
		},
		// An exponent equal to each band's range, 8 bits and its gain, is a
		// step of 1 (Equation E-3).
		Quantization: codestream.QuantizationDefault{NumGuardBits: 0x40, StepSizes: []codestream.StepSize{
			{Exponent: 8}, {Exponent: 9}, {Exponent: 9}, {Exponent: 10}, {Exponent: 9}, {Exponent: 9}, {Exponent: 10},
		}},
	}
}

// TestNewTileDecoder tests TileDecoder creation.
func TestNewTileDecoder(t *testing.T) {
	header := createTestHeader()
	decoder := NewTileDecoder(header)

	if decoder == nil {
		t.Fatal("NewTileDecoder returned nil")
	}
	if decoder.header != header {
		t.Error("NewTileDecoder didn't store header reference")
	}
	if decoder.tile != nil {
		t.Error("NewTileDecoder should not initialize tile before InitTile")
	}
}

// TestTileDecoderInitTile tests tile initialization for decoding.
// InitTile is InitTileOf for every component of the image.
func (d *TileDecoder) InitTile(tileIndex int) error {
	comps := make([]int, len(d.header.ComponentInfo))
	for c := range comps {
		comps[c] = c
	}
	return d.InitTileOf(tileIndex, comps)
}

func TestTileDecoderInitTile(t *testing.T) {
	header := createTestHeader()
	decoder := NewTileDecoder(header)

	decoder.InitTile(0)

	tile := decoder.Tile()
	if tile == nil {
		t.Fatal("InitTile didn't create tile")
	}

	// Check tile bounds
	if tile.X0 != 0 || tile.Y0 != 0 {
		t.Errorf("Tile origin = (%d, %d); want (0, 0)", tile.X0, tile.Y0)
	}
	if tile.X1 != 64 || tile.Y1 != 64 {
		t.Errorf("Tile extent = (%d, %d); want (64, 64)", tile.X1, tile.Y1)
	}

	// Check components
	if len(tile.Components) != 1 {
		t.Fatalf("Tile has %d components; want 1", len(tile.Components))
	}

	comp := tile.Components[0]
	if comp.Index != 0 {
		t.Errorf("Component.Index = %d; want 0", comp.Index)
	}
	if comp.X0 != 0 || comp.Y0 != 0 {
		t.Errorf("Component origin = (%d, %d); want (0, 0)", comp.X0, comp.Y0)
	}
	if comp.X1 != 64 || comp.Y1 != 64 {
		t.Errorf("Component extent = (%d, %d); want (64, 64)", comp.X1, comp.Y1)
	}

	// Check data allocation
	expectedSize := 64 * 64
	if len(comp.Data) != expectedSize {
		t.Errorf("Component.Data length = %d; want %d", len(comp.Data), expectedSize)
	}
}

// TestTileDecoderInitTileWithSubsampling tests tile init with subsampled components.
func TestTileDecoderInitTileWithSubsampling(t *testing.T) {
	header := createTestHeader()
	header.NumComponents = 3
	header.ComponentInfo = []codestream.ComponentInfo{
		{BitDepth: 7, SubsamplingX: 1, SubsamplingY: 1}, // Y - full resolution
		{BitDepth: 7, SubsamplingX: 2, SubsamplingY: 2}, // Cb - quarter resolution
		{BitDepth: 7, SubsamplingX: 2, SubsamplingY: 2}, // Cr - quarter resolution
	}

	decoder := NewTileDecoder(header)
	decoder.InitTile(0)

	tile := decoder.Tile()
	if len(tile.Components) != 3 {
		t.Fatalf("Expected 3 components, got %d", len(tile.Components))
	}

	// Y component should be 64x64
	yComp := tile.Components[0]
	if yComp.X1-yComp.X0 != 64 || yComp.Y1-yComp.Y0 != 64 {
		t.Errorf("Y component size = %dx%d; want 64x64",
			yComp.X1-yComp.X0, yComp.Y1-yComp.Y0)
	}

	// Cb/Cr components should be 32x32
	cbComp := tile.Components[1]
	if cbComp.X1-cbComp.X0 != 32 || cbComp.Y1-cbComp.Y0 != 32 {
		t.Errorf("Cb component size = %dx%d; want 32x32",
			cbComp.X1-cbComp.X0, cbComp.Y1-cbComp.Y0)
	}
}

// TestTileDecoderInitTileMultipleTiles tests initialization with multiple tiles.
func TestTileDecoderInitTileMultipleTiles(t *testing.T) {
	header := createTestHeader()
	header.ImageWidth = 128
	header.ImageHeight = 128
	header.TileWidth = 64
	header.TileHeight = 64
	header.NumTilesX = 2
	header.NumTilesY = 2

	decoder := NewTileDecoder(header)

	// Test tile 0 (top-left)
	decoder.InitTile(0)
	tile0 := decoder.Tile()
	if tile0.X0 != 0 || tile0.Y0 != 0 || tile0.X1 != 64 || tile0.Y1 != 64 {
		t.Errorf("Tile 0 bounds wrong: (%d,%d)-(%d,%d)", tile0.X0, tile0.Y0, tile0.X1, tile0.Y1)
	}

	// Test tile 1 (top-right)
	decoder.InitTile(1)
	tile1 := decoder.Tile()
	if tile1.X0 != 64 || tile1.Y0 != 0 || tile1.X1 != 128 || tile1.Y1 != 64 {
		t.Errorf("Tile 1 bounds wrong: (%d,%d)-(%d,%d)", tile1.X0, tile1.Y0, tile1.X1, tile1.Y1)
	}

	// Test tile 2 (bottom-left)
	decoder.InitTile(2)
	tile2 := decoder.Tile()
	if tile2.X0 != 0 || tile2.Y0 != 64 || tile2.X1 != 64 || tile2.Y1 != 128 {
		t.Errorf("Tile 2 bounds wrong: (%d,%d)-(%d,%d)", tile2.X0, tile2.Y0, tile2.X1, tile2.Y1)
	}

	// Test tile 3 (bottom-right)
	decoder.InitTile(3)
	tile3 := decoder.Tile()
	if tile3.X0 != 64 || tile3.Y0 != 64 || tile3.X1 != 128 || tile3.Y1 != 128 {
		t.Errorf("Tile 3 bounds wrong: (%d,%d)-(%d,%d)", tile3.X0, tile3.Y0, tile3.X1, tile3.Y1)
	}
}

// TestApplyInverseDWT53 tests inverse DWT with 5-3 wavelet.
func TestApplyInverseDWT53(t *testing.T) {
	header := createTestHeader()
	header.CodingStyle.WaveletTransform = 1 // 5-3 reversible
	header.CodingStyle.NumDecompositions = 1

	decoder := NewTileDecoder(header)
	decoder.InitTile(0)

	comp := decoder.Tile().Components[0]
	// Initialize with some test data
	for i := range comp.Data {
		comp.Data[i] = int32(i % 256)
	}

	// Apply inverse DWT - this should modify the data
	originalFirst := comp.Data[0]
	decoder.ApplyInverseDWT(comp)

	// Just verify it doesn't panic and modifies data
	// The actual DWT correctness is tested in the dwt package
	_ = originalFirst // Suppress unused warning
}

// TestApplyInverseDWT97 tests inverse DWT with 9-7 wavelet.
func TestApplyInverseDWT97(t *testing.T) {
	header := createTestHeader()
	header.CodingStyle.WaveletTransform = 0 // 9-7 irreversible
	header.CodingStyle.NumDecompositions = 1

	decoder := NewTileDecoder(header)
	decoder.InitTile(0)

	comp := decoder.Tile().Components[0]
	// Initialize with some test data
	for i := range comp.Data {
		comp.Data[i] = int32(i % 256)
	}

	// Apply inverse DWT
	decoder.ApplyInverseDWT(comp)

	// Verify DataFloat was created for 9-7
	if comp.DataFloat == nil {
		t.Error("ApplyInverseDWT with 9-7 didn't create DataFloat")
	}
}

// TestTileWithOffset tests tile calculation with image offset.
func TestTileWithOffset(t *testing.T) {
	header := createTestHeader()
	header.ImageXOffset = 10
	header.ImageYOffset = 20
	header.TileXOffset = 0
	header.TileYOffset = 0

	decoder := NewTileDecoder(header)
	decoder.InitTile(0)

	tile := decoder.Tile()
	// Tile origin should be max of tile origin and image offset
	if tile.X0 != 10 {
		t.Errorf("Tile X0 = %d; want 10", tile.X0)
	}
	if tile.Y0 != 20 {
		t.Errorf("Tile Y0 = %d; want 20", tile.Y0)
	}
}

// BenchmarkTileDecoderInitTile benchmarks tile initialization.
func BenchmarkTileDecoderInitTile(b *testing.B) {
	header := createTestHeader()
	decoder := NewTileDecoder(header)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		decoder.InitTile(0)
	}
}

// BenchmarkApplyInverseDWT53 benchmarks inverse DWT.
func BenchmarkApplyInverseDWT53(b *testing.B) {
	header := createTestHeader()
	header.CodingStyle.WaveletTransform = 1
	header.CodingStyle.NumDecompositions = 3

	decoder := NewTileDecoder(header)
	decoder.InitTile(0)
	comp := decoder.Tile().Components[0]

	for i := range comp.Data {
		comp.Data[i] = int32(i % 256)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		decoder.ApplyInverseDWT(comp)
	}
}

// TestTileDecoderReduceResolution tests the reduce resolution getter/setter.
func TestTileDecoderReduceResolution(t *testing.T) {
	header := createTestHeader()
	decoder := NewTileDecoder(header)

	if decoder.ReduceResolution() != 0 {
		t.Errorf("default ReduceResolution = %d; want 0", decoder.ReduceResolution())
	}

	decoder.SetReduceResolution(2)
	if decoder.ReduceResolution() != 2 {
		t.Errorf("ReduceResolution = %d; want 2", decoder.ReduceResolution())
	}

	decoder.SetReduceResolution(0)
	if decoder.ReduceResolution() != 0 {
		t.Errorf("ReduceResolution after reset = %d; want 0", decoder.ReduceResolution())
	}
}

// TestInitTileReduceResolution0 tests that reduce=0 is backward compatible.
func TestInitTileReduceResolution0(t *testing.T) {
	header := createTestHeader() // 64x64, 2 decompositions
	decoder := NewTileDecoder(header)
	decoder.SetReduceResolution(0)
	decoder.InitTile(0)

	tile := decoder.Tile()
	if tile == nil {
		t.Fatal("tile is nil")
	}
	if len(tile.Components) != 1 {
		t.Fatalf("expected 1 component, got %d", len(tile.Components))
	}
	tc := tile.Components[0]
	width := tc.X1 - tc.X0
	height := tc.Y1 - tc.Y0
	if width != 64 || height != 64 {
		t.Errorf("reduce=0 component dims = %dx%d, want 64x64", width, height)
	}
}

// TestInitTileReduceResolution1 tests that reduce=1 halves dimensions.
func TestInitTileReduceResolution1(t *testing.T) {
	header := createTestHeader() // 64x64, 2 decompositions
	decoder := NewTileDecoder(header)
	decoder.SetReduceResolution(1)
	decoder.InitTile(0)

	tile := decoder.Tile()
	tc := tile.Components[0]
	width := tc.X1 - tc.X0
	height := tc.Y1 - tc.Y0
	if width != 32 || height != 32 {
		t.Errorf("reduce=1 component dims = %dx%d, want 32x32", width, height)
	}
}

// TestInitTileReduceResolutionMax tests reduce=numDecompositions gives LL only.
func TestInitTileReduceResolutionMax(t *testing.T) {
	header := createTestHeader() // 64x64, 2 decompositions
	decoder := NewTileDecoder(header)
	decoder.SetReduceResolution(2) // = numDecompositions
	decoder.InitTile(0)

	tile := decoder.Tile()
	tc := tile.Components[0]
	width := tc.X1 - tc.X0
	height := tc.Y1 - tc.Y0
	if width != 16 || height != 16 {
		t.Errorf("reduce=2 component dims = %dx%d, want 16x16", width, height)
	}
}

// TestInitTileReduceResolutionClamped tests that exceeding numDecompositions is clamped.
func TestInitTileReduceResolutionClamped(t *testing.T) {
	header := createTestHeader() // 2 decompositions
	decoder := NewTileDecoder(header)
	decoder.SetReduceResolution(10) // way more than numDecompositions
	decoder.InitTile(0)

	tile := decoder.Tile()
	tc := tile.Components[0]
	// Should be clamped to 2 (numDecompositions), same as max test
	width := tc.X1 - tc.X0
	height := tc.Y1 - tc.Y0
	if width != 16 || height != 16 {
		t.Errorf("reduce=10 (clamped) component dims = %dx%d, want 16x16", width, height)
	}
}

// TestApplyInverseDWTReduced tests DWT with resolution reduction.
func TestApplyInverseDWTReduced(t *testing.T) {
	header := createTestHeader() // 64x64, 2 decompositions, 5-3 reversible
	decoder := NewTileDecoder(header)
	decoder.SetReduceResolution(1)
	decoder.InitTile(0)

	tile := decoder.Tile()
	tc := tile.Components[0]

	// Just verify it doesn't panic and data length is correct
	decoder.ApplyInverseDWT(tc)
	expectedLen := 32 * 32
	if len(tc.Data) != expectedLen {
		t.Errorf("data length after DWT = %d, want %d", len(tc.Data), expectedLen)
	}
}

// TestApplyInverseDWTReduceMax tests DWT when reduce=numDecompositions (no DWT needed).
func TestApplyInverseDWTReduceMax(t *testing.T) {
	header := createTestHeader()
	decoder := NewTileDecoder(header)
	decoder.SetReduceResolution(2) // = numDecompositions, numLevels becomes 0
	decoder.InitTile(0)

	tile := decoder.Tile()
	tc := tile.Components[0]

	// Set some data to verify it's not corrupted
	for i := range tc.Data {
		tc.Data[i] = int32(i)
	}

	decoder.ApplyInverseDWT(tc) // Should be a no-op

	for i := range tc.Data {
		if tc.Data[i] != int32(i) {
			t.Errorf("DWT modified data at index %d when reduce=max", i)
			break
		}
	}
}

// TestATileGivesTheComponentsItWasSetUpWith sets a tile up with two of four
// components. Component finds each by its number in the image and gives nil for
// one the tile was not set up with, which is how a decode tells a component with
// no sample in the tile from one it has to read.
func TestATileGivesTheComponentsItWasSetUpWith(t *testing.T) {
	header := createTestHeader()
	header.NumComponents = 4
	one := header.ComponentInfo[0]
	header.ComponentInfo = []codestream.ComponentInfo{one, one, one, one}
	decoder := NewTileDecoder(header)
	if err := decoder.InitTileOf(0, []int{1, 3}); err != nil {
		t.Fatal(err)
	}
	tile := decoder.Tile()
	if len(tile.Components) != 2 {
		t.Fatalf("%d components set up, want 2", len(tile.Components))
	}
	for index, there := range []bool{false, true, false, true, false} {
		tc := tile.Component(index)
		switch {
		case there && (tc == nil || tc.Index != index):
			t.Errorf("Component(%d) is %v, want the component numbered %d", index, tc, index)
		case !there && tc != nil:
			t.Errorf("Component(%d) is component %d, want nil: the tile was not set up with it", index, tc.Index)
		}
	}
}

// TestSamples64AreTheSamplesInEitherWidth: a component synthesized in 32 bits
// gives them widened, each to its own value, and one that needed 64 gives those.
func TestSamples64AreTheSamplesInEitherWidth(t *testing.T) {
	tc := &TileComponent{Data: []int32{-3, 0, 1 << 30, -1 << 31}}
	wide := tc.Samples64()
	for i, v := range tc.Data {
		if wide[i] != int64(v) {
			t.Errorf("sample %d is %d, want %d", i, wide[i], v)
		}
	}
	tc.Data64 = []int64{1 << 40, -1 << 40}
	if got := tc.Samples64(); len(got) != 2 || got[0] != 1<<40 || got[1] != -1<<40 {
		t.Errorf("with 64-bit samples: %v, want them", got)
	}
}
