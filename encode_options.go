package jpeg2000

// What Encode accepts in Options.
//
// A value the encoder cannot honor is an error that names the field, returned
// before the image is read. Nothing after this point clamps an option or cuts
// it to the width of its marker field, so the header says what was asked for.

import (
	"errors"
	"fmt"
	"image"
	"unicode/utf8"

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
// that the code-blocks will be HT-coded, whoever asked for it, and nlt that the
// samples are float or half ones.
func checkOptions(o *Options, ht, nlt bool) error {
	if err := checkUnimplementedOptions(o); err != nil {
		return err
	}
	if o.Format != FormatJ2K && o.Format != FormatJP2 {
		return fmt.Errorf("jpeg2000: writing Options.Format %d (%s) is not supported (FormatJ2K and FormatJP2 are)",
			int(o.Format), o.Format)
	}
	if err := checkProfile(o.Profile, ht, nlt); err != nil {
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
	if err := checkPositionFactors(o); err != nil {
		return err
	}
	_, _, err := comment(o.Comment)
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

// checkTileSize holds the tile size to the largest image this package reads,
// 2^31-1 each way, which no tile need pass. XTsiz and YTsiz go to 2^32-1
// (ISO/IEC 15444-1 Table A.9), and Decode reads them all.
func checkTileSize(size image.Point) error {
	for _, v := range []int{size.X, size.Y} {
		if v < 0 || int64(v) > codestream.MaxDimension {
			return fmt.Errorf("jpeg2000: Options.TileSize is %dx%d, want 1 to %d each way, or 0 for the image's own size "+
				"(the largest image this package reads)", size.X, size.Y, codestream.MaxDimension)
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

// checkPositionFactors refuses a subsampling factor that is not a power of two
// in the two orders that step through positions common to every component.
// ISO/IEC 15444-1 B.12.1.3, for RPCL: "To use this progression, XRsiz and
// YRsiz values must be powers of two for each component." B.12.1.4 has the
// same for PCRL. A factor of 0 stands for 1. A negative one is not a power of two,
// and the least that an int of 32 bits holds has one bit set as a power has.
func checkPositionFactors(o *Options) error {
	if o.ProgressionOrder != RPCL && o.ProgressionOrder != PCRL {
		return nil
	}
	powerOfTwo := func(v int) bool { return v >= 0 && v&(v-1) == 0 }
	for c, p := range o.ComponentSubsampling {
		if powerOfTwo(p.X) && powerOfTwo(p.Y) {
			continue
		}
		return fmt.Errorf("jpeg2000: Options.ComponentSubsampling[%d] is %dx%d, and the factors must be powers of two in %s order "+
			"(ISO/IEC 15444-1 B.12.1.3 and B.12.1.4)", c, p.X, p.Y, o.ProgressionOrder)
	}
	return nil
}

// comment returns the comment as a COM marker segment stores it, and the
// Rcom value that says what it is (ISO/IEC 15444-1 Table A.44): ISO/IEC
// 8859-15 where that has every character of it, and otherwise UTF-8 under the
// value for binary data, since the table has none for UTF-8.
func comment(s string) ([]byte, uint16, error) {
	if !utf8.ValidString(s) {
		return nil, 0, errors.New("jpeg2000: Options.Comment is not valid UTF-8")
	}
	text, rcom := []byte(s), codestream.CommentBinary
	if latin, ok := codestream.EncodeLatin9(s); ok {
		text, rcom = latin, codestream.CommentLatin9
	}
	if len(text) > maxCommentBytes {
		return nil, 0, fmt.Errorf("jpeg2000: Options.Comment takes %d bytes, and a COM marker segment holds at most %d "+
			"(ISO/IEC 15444-1 Table A.43)", len(text), maxCommentBytes)
	}
	return text, rcom, nil
}

// checkInt16Options refuses Precision for EncodeInt16, whose samples have the
// depth the image gives.
func checkInt16Options(o *Options) error {
	if o.Precision == 0 {
		return nil
	}
	return fmt.Errorf("jpeg2000: Options.Precision is %d, and EncodeInt16 takes the depth from Int16Image.BitDepth: "+
		"set that and leave Precision 0", o.Precision)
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

// maxEncodeSamples bounds the samples of one component, whose plane of 32-bit
// values is 1 TiB at the bound on a 64-bit platform and 1 GiB on a 32-bit one.
// image.Uniform, whose bounds are 2e9 on a side, is far past it.
const maxEncodeSamples = 1 << (28 + 10*(^uint(0)>>63))

// checkGrid refuses an image that SIZ cannot describe or this package does
// not read (ISO/IEC 15444-1 Table A.9), and a tile grid of more tiles than
// Isot can number (A.4.2).
//
// Every entry point asks it before it multiplies the width by the height and
// before anything is allocated by either. It divides instead of multiplying,
// since the product may wrap an int, and a plane of the length it wraps to
// would then pass for the image's.
func checkGrid(width, height, components int, o *Options) error {
	if width <= 0 || height <= 0 {
		return fmt.Errorf("jpeg2000: the image is %dx%d, and a file holds at least one sample", width, height)
	}
	if int64(width) > codestream.MaxDimension || int64(height) > codestream.MaxDimension {
		return fmt.Errorf("jpeg2000: the image is %dx%d, and the largest this package reads is %d each way",
			width, height, codestream.MaxDimension)
	}
	if uint64(width) > maxEncodeSamples/uint64(height) {
		return fmt.Errorf("jpeg2000: the image is %dx%d, more samples than an encode can hold", width, height)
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
