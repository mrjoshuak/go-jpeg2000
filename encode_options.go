package jpeg2000

// What Encode accepts in Options.
//
// A value the encoder cannot honor is an error that names the field, returned
// before the image is read. Nothing after this point clamps an option or cuts
// it to the width of its marker field, so the header says what was asked for.

import (
	"fmt"
	"image"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

const (
	defaultResolutions  = 6
	defaultCodeBlockExp = 6 // 64 samples

	minCodeBlockExp    = 2
	maxCodeBlockExp    = codestream.MaxCodeBlockExp + 2
	maxCodeBlockExpSum = codestream.MaxCodeBlockExpSum + 4

	maxLayers = 65535 // SGcod has 16 bits for it, and 0 is not a count

	// maxCommentBytes is what Lcom, 16 bits that count themselves and Rcom,
	// leaves for the text (T.800 Table A.43).
	maxCommentBytes = 65535 - 4
)

// checkOptions refuses an option value the encoder cannot honor. ht says
// that the code-blocks will be HT-coded, whoever asked for it.
func checkOptions(o *Options, ht bool) error {
	if err := checkUnimplementedOptions(o); err != nil {
		return err
	}
	if o.Format != FormatJ2K && o.Format != FormatJP2 {
		return fmt.Errorf("jpeg2000: writing Options.Format %d (%s) is not supported (FormatJ2K and FormatJP2 are)",
			int(o.Format), o.Format)
	}
	if err := checkProfile(o.Profile, ht); err != nil {
		return err
	}
	if o.ColorSpace < ColorSpaceUnknown || o.ColorSpace > ColorSpaceYCbCr1 {
		return fmt.Errorf("jpeg2000: Options.ColorSpace is %d, which is none of the ColorSpace constants", int(o.ColorSpace))
	}
	if o.ProgressionOrder < LRCP || o.ProgressionOrder > CPRL {
		return fmt.Errorf("jpeg2000: Options.ProgressionOrder is %d, want LRCP, RLCP, RPCL, PCRL or CPRL "+
			"(ISO/IEC 15444-1 Table A.16)", int(o.ProgressionOrder))
	}
	for _, f := range []struct {
		name  string
		value int
		max   int
		why   string
	}{
		{"Quality", o.Quality, 100, "1 to 100, or 0 for 100"},
		{"NumResolutions", o.NumResolutions, codestream.MaxDecompositionLevels + 1,
			"1 to 33, or 0 for 6 (ISO/IEC 15444-1 Table A.15: at most 32 decomposition levels)"},
		{"NumLayers", o.NumLayers, maxLayers, "1 to 65535, or 0 for 1 (ISO/IEC 15444-1 Table A.14)"},
		{"Precision", o.Precision, 16, "1 to 16, or 0 for the image's own"},
	} {
		if f.value < 0 || f.value > f.max {
			return fmt.Errorf("jpeg2000: Options.%s is %d, want %s", f.name, f.value, f.why)
		}
	}
	if err := checkTileSize(o.TileSize); err != nil {
		return err
	}
	if err := checkCodeBlockSizes(o); err != nil {
		return err
	}
	if err := checkPrecinctSizes(o); err != nil {
		return err
	}
	_, err := commentBytes(o.Comment)
	return err
}

// checkUnimplementedOptions refuses the fields nothing is built for. A caller
// who asks for a compression ratio is not handed a file as if it had one.
func checkUnimplementedOptions(o *Options) error {
	for _, f := range []struct {
		name string
		set  bool
		hint string
	}{
		{"CompressionRatio", o.CompressionRatio != 0, "set Quality"},
		{"PrecinctSize", len(o.PrecinctSize) != 0, "set PrecinctSizes, in base-2 exponents"},
		{"TileOffset", o.TileOffset != image.Point{}, "the tile grid starts at 0,0"},
		{"ImageOffset", o.ImageOffset != image.Point{}, "the image starts at 0,0"},
		{"ICCProfile", len(o.ICCProfile) != 0, "set ColorSpace"},
	} {
		if f.set {
			return fmt.Errorf("jpeg2000: Options.%s is not implemented (%s)", f.name, f.hint)
		}
	}
	return nil
}

// profileCAP is bit 14 of Rsiz: a CAP marker segment is present. The encoder
// sets it itself for HT, so the Profile DecodeMetadata reports for an HT file
// carries it.
const profileCAP Profile = 0x4000

// checkProfile refuses a number that ISO/IEC 15444-1 Table A.10 does not
// define, and one that announces a marker segment the file does not have.
func checkProfile(p Profile, ht bool) error {
	if p&profileCAP != 0 && !ht {
		return fmt.Errorf("jpeg2000: Options.Profile 0x%04X announces a CAP marker segment, which only an HT file has", uint16(p))
	}
	if v := p &^ profileCAP; v == ProfilePart2 || profileDefined(v) {
		return nil
	}
	return fmt.Errorf("jpeg2000: Options.Profile 0x%04X is not a profile that can be written "+
		"(ISO/IEC 15444-1 Table A.10)", uint16(p))
}

// profileDefined reports whether Table A.10 defines the number. 0x0FFF, a
// profile named in a PRF marker segment, is left out, since none is written.
func profileDefined(p Profile) bool {
	mainLevel, subLevel := int(p&0xF), int(p>>4&0xF)
	switch family := p >> 8; family {
	case 0:
		return p <= ProfileCinemaSLTE
	case 1, 2: // broadcast; Table A.49
		return subLevel == 0 && mainLevel <= 11
	case 3: // broadcast, reversible; Table A.50
		return subLevel == 0 && (mainLevel == 6 || mainLevel == 7)
	case 4, 5, 6, 7, 8, 9: // IMF; Table A.53
		if mainLevel == 0 {
			return subLevel <= 9
		}
		return mainLevel <= 11 && subLevel <= max(1, mainLevel-2)
	}
	return false
}

// checkTileSize holds the tile size to what this package reads. XTsiz and
// YTsiz go to 2^32-1 (ISO/IEC 15444-1 Table A.9); Decode stops at 2^31-1.
func checkTileSize(size image.Point) error {
	for _, v := range []int{size.X, size.Y} {
		if v < 0 || int64(v) > codestream.MaxDimension {
			return fmt.Errorf("jpeg2000: Options.TileSize is %dx%d, want 1 to %d each way, or 0 for the image's own size "+
				"(the largest this package reads)", size.X, size.Y, codestream.MaxDimension)
		}
	}
	return nil
}

// checkCodeBlockSizes holds both ways of giving a code-block size to
// ISO/IEC 15444-1 Table A.18: 4 to 1024 samples each way, a power of two, and
// at most 4096 samples in all.
func checkCodeBlockSizes(o *Options) error {
	for _, v := range []int{o.CodeBlockSize.X, o.CodeBlockSize.Y} {
		if v != 0 && (v < minCodeBlockExp || v > maxCodeBlockExp) {
			return fmt.Errorf("jpeg2000: Options.CodeBlockSize is %d,%d, want base-2 exponents from 2 to 10, or 0 for 6 "+
				"(ISO/IEC 15444-1 Table A.18)", o.CodeBlockSize.X, o.CodeBlockSize.Y)
		}
	}
	if x, y := blockExponents(o); x+y > maxCodeBlockExpSum {
		return fmt.Errorf("jpeg2000: Options.CodeBlockSize asks for %dx%d code-blocks, and a code-block holds "+
			"at most 4096 samples (ISO/IEC 15444-1 Table A.18)", 1<<x, 1<<y)
	}
	for _, v := range []int{o.HTBlockWidth, o.HTBlockHeight} {
		if v != 0 && log2BlockSize(v) == 0 {
			return fmt.Errorf("jpeg2000: Options.HTBlockWidth and HTBlockHeight are %d and %d, want powers of two "+
				"from 4 to 1024, or 0 for 64 (ISO/IEC 15444-1 Table A.18)", o.HTBlockWidth, o.HTBlockHeight)
		}
	}
	if x, y := htBlockExponents(o); x+y > maxCodeBlockExpSum {
		return fmt.Errorf("jpeg2000: Options.HTBlockWidth and HTBlockHeight ask for %dx%d code-blocks, and a code-block "+
			"holds at most 4096 samples (ISO/IEC 15444-1 Table A.18)", 1<<x, 1<<y)
	}
	return nil
}

// orDefault returns what a field left at zero stands for, or its value.
func orDefault(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

// checkPrecinctSizes holds PrecinctSizes to ISO/IEC 15444-1 Table A.21:
// exponents of four bits, and zero at the lowest resolution only.
func checkPrecinctSizes(o *Options) error {
	numRes := orDefault(o.NumResolutions, defaultResolutions)
	if len(o.PrecinctSizes) > numRes {
		return fmt.Errorf("jpeg2000: Options.PrecinctSizes has %d entries for %d resolutions", len(o.PrecinctSizes), numRes)
	}
	for r, p := range o.PrecinctSizes {
		if p.WidthExp > codestream.MaxPrecinctExp || p.HeightExp > codestream.MaxPrecinctExp {
			return fmt.Errorf("jpeg2000: Options.PrecinctSizes[%d] is %d,%d, want base-2 exponents of at most 15 "+
				"(ISO/IEC 15444-1 Table A.21)", r, p.WidthExp, p.HeightExp)
		}
		// The last entry stands for every resolution above it.
		reachesAbove := r > 0 || (len(o.PrecinctSizes) == 1 && numRes > 1)
		if reachesAbove && (p.WidthExp == 0 || p.HeightExp == 0) {
			return fmt.Errorf("jpeg2000: Options.PrecinctSizes[%d] is %d,%d, and an exponent of 0 is for the lowest "+
				"resolution only (ISO/IEC 15444-1 Table A.21)", r, p.WidthExp, p.HeightExp)
		}
	}
	return nil
}

// commentBytes returns the comment as the COM marker segment stores it.
func commentBytes(s string) ([]byte, error) {
	if len(s) > maxCommentBytes {
		return nil, fmt.Errorf("jpeg2000: Options.Comment is %d bytes, and a COM marker segment holds at most %d "+
			"(ISO/IEC 15444-1 Table A.43)", len(s), maxCommentBytes)
	}
	return []byte(s), nil
}

// checkFloatOptions refuses the options that change samples, for EncodeFloat
// and EncodeHalf, which store them as they are.
func checkFloatOptions(o *Options, components int, entry string) error {
	if err := checkSubsamplingCount(o, components); err != nil {
		return err
	}
	if o.Precision != 0 {
		return fmt.Errorf("jpeg2000: Options.Precision is %d, and %s stores samples at their own width: leave it 0",
			o.Precision, entry)
	}
	for c, p := range o.ComponentSubsampling {
		if (p.X != 0 && p.X != 1) || (p.Y != 0 && p.Y != 1) {
			return fmt.Errorf("jpeg2000: Options.ComponentSubsampling asks for %dx%d for component %d, and %s does not subsample",
				p.X, p.Y, c, entry)
		}
	}
	return nil
}

// checkSubsamplingCount refuses a list that is not one entry a component.
func checkSubsamplingCount(o *Options, components int) error {
	if n := len(o.ComponentSubsampling); n != 0 && n != components {
		return fmt.Errorf("jpeg2000: Options.ComponentSubsampling has %d entries for %d components", n, components)
	}
	return nil
}

// checkGrid refuses an image that SIZ cannot describe or this package does
// not read (ISO/IEC 15444-1 Table A.9), and a tile grid of more tiles than
// Isot can number (A.4.2).
func checkGrid(width, height, components int, o *Options) error {
	if width <= 0 || height <= 0 {
		return fmt.Errorf("jpeg2000: the image is %dx%d, and a file holds at least one sample", width, height)
	}
	if int64(width) > codestream.MaxDimension || int64(height) > codestream.MaxDimension {
		return fmt.Errorf("jpeg2000: the image is %dx%d, and the largest this package reads is %d each way",
			width, height, codestream.MaxDimension)
	}
	if components > codestream.MaxComponents {
		return fmt.Errorf("jpeg2000: the image has %d components, and a file holds at most %d (ISO/IEC 15444-1 Table A.9)",
			components, codestream.MaxComponents)
	}
	nx := ceilDivInt(width, orDefault(o.TileSize.X, width))
	ny := ceilDivInt(height, orDefault(o.TileSize.Y, height))
	if int64(nx)*int64(ny) > codestream.MaxTiles {
		return fmt.Errorf("jpeg2000: Options.TileSize %dx%d cuts the %dx%d image into %dx%d tiles, and a file holds at most %d "+
			"(ISO/IEC 15444-1 A.4.2)", o.TileSize.X, o.TileSize.Y, width, height, nx, ny, codestream.MaxTiles)
	}
	return nil
}
