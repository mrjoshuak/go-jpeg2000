package jpeg2000

// What a profile number in Rsiz promises.
//
// The profiles are the tables of ISO/IEC 15444-1 (ITU-T T.800, 06/2019) A.10.
// A file is labeled with one only when it meets every requirement that can be
// told from the image and the options. The limits on bit rate, sampling rate
// and frame rate cannot: they depend on the frame rate, which Encode is not
// given.
//
// This encoder writes the packets of all of a tile's components into one
// tile-part, or into one for each resolution. The cinema, broadcast and IMF
// profiles want one for each component, so of these an image of one component
// can meet the broadcast, IMF and long-term storage ones, and none can meet a
// cinema profile for distribution or its scalable form, which have three.

import (
	"fmt"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

const (
	// profileCAP is bit 14 of Rsiz: a CAP marker segment is present. Without it
	// a conforming decoder reads the file as Part 1 and rejects the HT block
	// data; OpenJPH reports the file as "not a JPH file".
	profileCAP Profile = 0x4000

	// profileNLT is the two bits of an NLT marker segment, which is "Present
	// only if the non-linearity point transformation capability bit in the Rsiz
	// parameter ... is a one value" (ISO/IEC 15444-2 A.3.10): 0x0200, under the
	// bit that says the file uses Part 2 (Table A.2). OpenJPH writes both.
	profileNLT = ProfilePart2 | 0x0200
)

// declaredCapabilities is what Rsiz says of a file whatever Options.Profile is:
// ht, that its code-blocks are HT-coded, and nlt, that it holds float or half
// samples. The Profile DecodeMetadata reports for the file carries it.
func declaredCapabilities(ht, nlt bool) (p Profile) {
	if ht {
		p |= profileCAP
	}
	if nlt {
		p |= profileNLT
	}
	return p
}

const (
	profile0 Profile = 1 // Table A.45; the package has no constant for either
	profile1 Profile = 2
)

// checkProfile refuses a number no file of this encoder can carry, whatever
// the image: one ISO/IEC 15444-1 Table A.10 does not define, one that
// announces something the file does not have, and one whose requirements no
// setting meets. The number the file will carry anyway is taken, so that the
// Metadata.Profile of a file can be given to its re-encode.
func checkProfile(p Profile, ht, nlt bool) error {
	if p == declaredCapabilities(ht, nlt) {
		return nil
	}
	refuse := func(why string) error {
		return fmt.Errorf("jpeg2000: writing Options.Profile 0x%04X is not supported (%s)", uint16(p), why)
	}
	v := p &^ profileCAP
	switch {
	case p&profileCAP != 0 && !ht:
		return refuse("it announces a CAP marker segment, which only an HT file has")
	case v == ProfileNone:
		return nil
	case v == ProfilePart2:
		return refuse("it says that the file uses a capability of ISO/IEC 15444-2 and names none")
	case !profileDefined(v):
		return refuse("ISO/IEC 15444-1 Table A.10 does not define it, or it names a PRF marker segment")
	case ht:
		return refuse("an HT file gives its profile in a CPF marker segment, ISO/IEC 15444-15 A.6, which is not written")
	case v >= ProfileCinema2K && v <= ProfileCinemaS4K:
		return refuse("ISO/IEC 15444-1 Table A.46 requires three components, each in tile-parts of its own, " +
			"and tile-parts are not divided by component")
	}
	return nil
}

// profileDefined reports whether Table A.10 defines the number. 0x0FFF, a
// profile named in a PRF marker segment, is left out, since none is written.
func profileDefined(p Profile) bool {
	mainLevel, subLevel := int(p&0xF), int(p>>4&0xF)
	switch p >> 8 {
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

// profileRule is one requirement of a profile, and whether this file meets it.
type profileRule struct {
	met  bool
	want string
}

// checkProfileMet refuses to label the file with a profile it does not meet,
// naming the first requirement that fails.
func (e *encoder) checkProfileMet() error {
	p := e.options.Profile &^ profileCAP
	if p == ProfileNone || e.options.Profile == declaredCapabilities(e.htCoder(), e.isFloat) {
		return nil
	}
	table, rules := "A.45", []profileRule(nil)
	switch family := int(p >> 8); {
	case p == profile0:
		rules = e.profile0Rules()
	case p == profile1:
		rules = e.profile1Rules()
	case p == ProfileCinemaSLTE:
		table, rules = "A.46", e.storageRules()
	case family <= 3:
		table, rules = "A.48", e.broadcastRules(family)
	case family <= 6:
		table, rules = "A.51", e.imfRules(family-4, false)
	default:
		table, rules = "A.52", e.imfRules(family-7, true)
	}
	if e.isFloat {
		rules = append(rules, profileRule{false, "no NLT marker segment, which is not of ISO/IEC 15444-1"})
	}
	for _, r := range rules {
		if !r.met {
			return fmt.Errorf("jpeg2000: the file would not meet Options.Profile 0x%04X, which requires %s "+
				"(ISO/IEC 15444-1 Table %s)", uint16(p), r.want, table)
		}
	}
	return nil
}

// tilesAcross returns the tile grid, and whether every tile is of one size.
func (e *encoder) tilesAcross() (nx, ny int, equal bool) {
	tw, th := e.tileDims()
	nx, ny = e.tileGrid()
	return nx, ny, nx*ny == 1 || (e.width%tw == 0 && e.height%th == 0)
}

// lowestWithin reports whether the lowest resolution of a w by h tile is at
// most limit each way, in every component.
func (e *encoder) lowestWithin(w, h, limit int) bool {
	n := e.numResolutions() - 1
	return codestream.CeilShift(w, n) <= limit && codestream.CeilShift(h, n) <= limit
}

// depthWithin reports whether every component is unsigned and of lo to hi
// bits.
func (e *encoder) depthWithin(lo, hi int) bool {
	for c, p := range e.componentPrecision {
		if e.componentSigned[c] || p < lo || p > hi {
			return false
		}
	}
	return true
}

// profile0Rules and profile1Rules are the two columns of Table A.45, less the
// marker segments this encoder never writes (RGN, PPM, PPT, POC, and COD or
// QCD in a tile-part header).
func (e *encoder) profile0Rules() []profileRule {
	tw, th := e.tileDims()
	xcb, ycb := e.codeBlockExponents()
	ew, eh := e.tileExtent()
	sub := true
	for c := range e.compDX {
		for _, f := range []int{e.compDX[c], e.compDY[c]} {
			sub = sub && (f == 1 || f == 2 || f == 4)
		}
	}
	one := true
	for r, n := 0, e.numResolutions(); r < n; r++ {
		w, h := codestream.CeilShift(ew, n-1-r), codestream.CeilShift(eh, n-1-r)
		px, py, _ := e.precinctExpsFor(r)
		one = one && (w > 128 || h > 128 || (w <= 1<<px && h <= 1<<py))
	}
	return []profileRule{
		{e.numTiles() == 1 || (tw == 128 && th == 128), "one tile, or tiles of 128x128"},
		{sub, "subsampling factors of 1, 2 or 4"},
		{xcb == ycb && (xcb == 5 || xcb == 6), "code-blocks of 32x32 or 64x64"},
		{e.numTiles() > 1 || e.lowestWithin(e.width, e.height, 128), "a lowest resolution of at most 128x128"},
		{one, "one precinct in every resolution of at most 128x128"},
		{e.numTiles() == 1 || !e.options.TilePartsPerResolution, "the first tile-part of every tile before any other"},
	}
}

func (e *encoder) profile1Rules() []profileRule {
	tw, th := e.tileDims()
	xcb, ycb := e.codeBlockExponents()
	ew, eh := e.tileExtent()
	least := 1
	for c := range e.compDX {
		if f := min(e.compDX[c], e.compDY[c]); c == 0 || f < least {
			least = f
		}
	}
	return []profileRule{
		{e.numTiles() == 1 || (tw == th && tw/least <= 1024), "one tile, or square tiles of at most 1024 samples"},
		{xcb <= 6 && ycb <= 6, "code-blocks of at most 64 samples each way"},
		{e.lowestWithin(ew, eh, 128), "a lowest resolution of at most 128x128 in every tile"},
	}
}

// componentRules are what the storage, broadcast and IMF profiles share.
func (e *encoder) componentRules() []profileRule {
	return []profileRule{
		{e.options.ProgressionOrder == CPRL, "CPRL order"},
		{e.options.WriteTilePartLengths || e.options.WritePacketLengths, "TLM marker segments: set WriteTilePartLengths"},
		{e.numComponents == 1, "one tile-part for each component, and tile-parts are not divided by component: " +
			"an image of one component"},
	}
}

// storageRules is the last column of Table A.46, long-term storage.
func (e *encoder) storageRules() []profileRule {
	tw, th := e.tileDims()
	xcb, ycb := e.codeBlockExponents()
	fits := true
	for r := 0; r < e.numResolutions(); r++ {
		px, py, _ := e.precinctExpsFor(r)
		fits = fits && px >= xcb && py >= ycb
	}
	return append([]profileRule{
		{e.width <= 16384 && e.height <= 8640, "at most 16384x8640 samples"},
		{e.numTiles() == 1 || (tw >= 1024 && th >= 512), "one tile, or tiles of at least 1024x512"},
		{e.options.NumLayers <= 5, "at most 5 layers"},
		{e.lowestWithin(e.width, e.height, 64), "a lowest resolution of at most 64x64"},
		{xcb <= 6 && ycb <= 6, "code-blocks of at most 64 samples each way"},
		{fits, "precincts no smaller than the code-blocks"},
		{e.options.EnableSOP && e.options.EnableEPH, "EnableSOP and EnableEPH"},
		{e.options.WritePacketLengths, "PLT marker segments: set WritePacketLengths"},
	}, e.componentRules()...)
}

// precinctRule is the partition the broadcast and IMF profiles share.
func (e *encoder) precinctRule() profileRule {
	met := true
	for r := 0; r < e.numResolutions(); r++ {
		want := 8
		if r == 0 {
			want = 7
		}
		px, py, _ := e.precinctExpsFor(r)
		met = met && px == want && py == want
	}
	return profileRule{met, "precincts of 128x128 at the lowest resolution and 256x256 above it: PrecinctSizes {{7, 7}, {8, 8}}"}
}

// fullGridRule is the subsampling row for an image of one component, which
// is all that componentRules lets through.
func (e *encoder) fullGridRule() profileRule {
	met := true
	for c := range e.compDX {
		met = met && e.compDX[c] == 1 && e.compDY[c] == 1
	}
	return profileRule{met, "a component at full resolution"}
}

// broadcastRules is Table A.48. Family 1 is the single tile profile, 2 the
// multi-tile one and 3 the reversible multi-tile one.
func (e *encoder) broadcastRules(family int) []profileRule {
	tw, th := e.tileDims()
	nx, ny, equal := e.tilesAcross()
	xcb, ycb := e.codeBlockExponents()
	levels := e.numResolutions() - 1

	// Four tiles are two by two or one by four: a tile is at least half the
	// image wide and a quarter of it high.
	tiles := profileRule{nx*ny == 1, "one tile"}
	if family > 1 {
		four := nx*ny == 4 && equal && tw >= ceilDivInt(e.width, 2) && th >= ceilDivInt(e.height, 4)
		tiles = profileRule{nx*ny == 1 || four, "one tile, or four of one size, two by two or one above another"}
	}
	filter := profileRule{!e.options.Lossless, "the irreversible transform: Lossless false"}
	if family == 3 {
		filter = profileRule{e.options.Lossless, "the reversible transform: Lossless true"}
	}
	return append([]profileRule{
		tiles, filter, e.fullGridRule(), e.precinctRule(),
		{e.depthWithin(8, 12), "unsigned samples of 8 to 12 bits"},
		{levels >= 1 && levels <= 5, "1 to 5 decomposition levels"},
		{e.options.NumLayers <= 1, "one layer"},
		{xcb >= 5 && xcb <= 7 && ycb >= 5 && ycb <= 6, "code-blocks of 32 to 128 samples by 32 or 64"},
	}, e.componentRules()...)
}

// imfRules is Tables A.51 and A.52. Size is 0 for 2K, 1 for 4K and 2 for 8K.
func (e *encoder) imfRules(size int, reversible bool) []profileRule {
	tw, th := e.tileDims()
	xcb, ycb := e.codeBlockExponents()
	levels := e.numResolutions() - 1
	maxW, maxH := 2048<<size, 1556<<size

	filter := profileRule{!e.options.Lossless, "the irreversible transform: Lossless false"}
	tiles := profileRule{e.numTiles() == 1, "one tile"}
	maxLevels := 5 + size
	if reversible {
		filter = profileRule{e.options.Lossless, "the reversible transform: Lossless true"}
		square := tw == th && (tw == 1024 || (tw == 2048 && size >= 1) || (tw == 4096 && size >= 2))
		tiles = profileRule{e.numTiles() == 1 || square, "one tile, or square tiles of 1024, 2048 for 4K and 8K, or 4096 for 8K"}
		// The levels go with the tile width: 4, and one more each time it
		// doubles from 1024, up to what the size allows.
		maxLevels = 4
		for w := 2048; w <= maxW && tw >= w; w *= 2 {
			maxLevels++
		}
	}
	return append([]profileRule{
		{e.width <= maxW && e.height <= maxH, fmt.Sprintf("at most %dx%d samples", maxW, maxH)},
		tiles, filter, e.fullGridRule(), e.precinctRule(),
		{e.depthWithin(8, 16), "unsigned samples of 8 to 16 bits"},
		{levels >= 1 && levels <= maxLevels, fmt.Sprintf("1 to %d decomposition levels", maxLevels)},
		{e.options.NumLayers <= 1, "one layer"},
		{xcb == 5 && ycb == 5, "code-blocks of 32x32"},
	}, e.componentRules()...)
}
