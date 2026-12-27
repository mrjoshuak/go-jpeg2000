package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"testing"
)

// studioOptions meets the broadcast and IMF profiles of ISO/IEC 15444-1
// Tables A.48, A.51 and A.52 with a gray image of 8 bits.
func studioOptions(p Profile, lossless bool) Options {
	return Options{Profile: p, Lossless: lossless, Quality: 100, NumResolutions: 3, ProgressionOrder: CPRL,
		CodeBlockSize: image.Pt(5, 5), PrecinctSizes: []PrecinctSize{{7, 7}, {8, 8}}, WriteTilePartLengths: true}
}

// profileBases is one set of options that meets each profile an image of one
// component can meet.
func profileBases() map[string]Options {
	storage := studioOptions(ProfileCinemaSLTE, true)
	storage.EnableSOP, storage.EnableEPH, storage.WritePacketLengths, storage.NumLayers = true, true, true, 5
	return map[string]Options{
		"Profile-0":            {Profile: 1, Lossless: true, NumResolutions: 3},
		"Profile-1":            {Profile: 2, Lossless: true, NumResolutions: 3},
		"storage":              storage,
		"broadcast":            studioOptions(ProfileBroadcastSingle|11, false),
		"broadcast multi-tile": studioOptions(ProfileBroadcastMulti, false),
		"broadcast reversible": studioOptions(0x0306, true),
		"IMF 2K":               studioOptions(ProfileIMF2K, false),
		"IMF 4K":               studioOptions(ProfileIMF4K|0x11, false),
		"IMF 8K":               studioOptions(ProfileIMF8K|0x9B, false),
		"IMF 2K reversible":    studioOptions(0x0700, true),
		"IMF 4K reversible":    studioOptions(0x0800, true),
		"IMF 8K reversible":    studioOptions(0x0900, true),
	}
}

// TestEncodeLabelsAFileThatMeetsItsProfile reads Rsiz out of each.
func TestEncodeLabelsAFileThatMeetsItsProfile(t *testing.T) {
	img := optionNoise(200, 120)
	for name, o := range profileBases() {
		var w bytes.Buffer
		if err := Encode(&w, img, &o); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		siz := mainHeaderSegment(t, w.Bytes(), 0xFF51)
		if got := Profile(siz[0])<<8 | Profile(siz[1]); got != o.Profile {
			t.Errorf("%s: Rsiz is 0x%04X, want 0x%04X", name, uint16(got), uint16(o.Profile))
		}
	}

	// Profile-0 and Profile-1 are the two that color can meet, tiled too.
	tiled := Options{Profile: 1, TileSize: image.Pt(128, 128), CodeBlockSize: image.Pt(5, 5), PrecinctSizes: []PrecinctSize{{7, 7}}}
	big := Options{Profile: 2, TileSize: image.Pt(256, 256), CodeBlockSize: image.Pt(4, 6), NumResolutions: 2}
	four := studioOptions(ProfileBroadcastMulti, false)
	four.TileSize = image.Pt(100, 60)
	column := studioOptions(ProfileBroadcastMulti, false)
	column.TileSize = image.Pt(200, 30)
	for _, c := range []struct {
		name string
		img  image.Image
		o    Options
	}{
		{"Profile-0, color, tiled", transformImage(200, 150), tiled},
		{"Profile-1, color, tiled", transformImage(300, 150), big},
		{"broadcast, two by two", img, four},
		{"broadcast, one by four", img, column},
	} {
		if err := Encode(&bytes.Buffer{}, c.img, &c.o); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// TestEncodeRefusesAProfileTheFileDoesNotMeet breaks one requirement at a
// time of ISO/IEC 15444-1 Tables A.45, A.46, A.48, A.51 and A.52.
func TestEncodeRefusesAProfileTheFileDoesNotMeet(t *testing.T) {
	gray := optionNoise(200, 120)
	bases := profileBases()
	studio := []string{"broadcast", "broadcast multi-tile", "broadcast reversible", "IMF 2K", "IMF 4K", "IMF 8K",
		"IMF 2K reversible", "IMF 4K reversible", "IMF 8K reversible"}
	storage := append([]string{"storage"}, studio...)
	type breakage struct {
		bases []string
		name  string
		img   image.Image
		set   func(o *Options)
		want  string
	}
	cases := []breakage{
		{storage, "color", transformImage(200, 120), nil, "one tile-part for each component"},
		{storage, "order", gray, func(o *Options) { o.ProgressionOrder = RPCL }, "CPRL order"},
		{storage, "no TLM", gray, func(o *Options) { o.WriteTilePartLengths, o.WritePacketLengths = false, false }, "set Write"},
		{studio, "other transform", gray, func(o *Options) { o.Lossless = !o.Lossless }, "reversible transform"},
		{studio, "precincts", gray, func(o *Options) { o.PrecinctSizes = []PrecinctSize{{8, 8}} }, "precincts of 128x128"},
		{studio, "default precincts", gray, func(o *Options) { o.PrecinctSizes = nil }, "precincts of 128x128"},
		{studio, "7 bits", gray, func(o *Options) { o.Precision = 7 }, "unsigned samples of 8 to"},
		{studio, "no levels", gray, func(o *Options) { o.NumResolutions, o.PrecinctSizes = 1, []PrecinctSize{{7, 7}} }, "decomposition levels"},
		{studio, "9 levels", gray, func(o *Options) { o.NumResolutions = 10 }, "decomposition levels"},
		{studio, "two layers", gray, func(o *Options) { o.NumLayers = 2 }, "one layer"},
		{studio, "code-blocks", gray, func(o *Options) { o.CodeBlockSize = image.Pt(4, 5) }, "code-blocks of 32"},
		{studio, "coarser grid", gray, func(o *Options) { o.ComponentSubsampling = []image.Point{{X: 2, Y: 1}} }, "full resolution"},
		{studio, "six tiles", gray, func(o *Options) { o.TileSize = image.Pt(70, 60) }, "one tile"},
		{[]string{"broadcast multi-tile"}, "four unequal tiles", gray, func(o *Options) { o.TileSize = image.Pt(110, 60) }, "four of one size"},
		{[]string{"broadcast multi-tile"}, "four across", gray, func(o *Options) { o.TileSize = image.Pt(50, 120) }, "four of one size"},
		{[]string{"broadcast"}, "level 12", gray, func(o *Options) { o.Profile = ProfileBroadcastSingle | 12 }, "does not define it"},
		{[]string{"IMF 4K"}, "sublevel past its level's", gray, func(o *Options) { o.Profile = ProfileIMF4K | 0x56 }, "does not define it"},
		{[]string{"broadcast"}, "13 bits", gray, func(o *Options) { o.Precision = 13 }, "8 to 12 bits"},
		{[]string{"IMF 2K"}, "too wide", optionNoise(2049, 4), nil, "2048x1556"},
		{[]string{"IMF 2K"}, "too high", optionNoise(4, 1557), nil, "2048x1556"},
		{[]string{"IMF 4K"}, "too wide", optionNoise(4097, 4), nil, "4096x3112"},
		{[]string{"IMF 2K reversible"}, "5 levels under 2048", gray, func(o *Options) { o.NumResolutions = 6 }, "1 to 4 decomposition"},
		{[]string{"storage"}, "6 layers", gray, func(o *Options) { o.NumLayers = 6 }, "at most 5 layers"},
		{[]string{"storage"}, "no SOP", gray, func(o *Options) { o.EnableSOP = false }, "EnableSOP and EnableEPH"},
		{[]string{"storage"}, "no EPH", gray, func(o *Options) { o.EnableEPH = false }, "EnableSOP and EnableEPH"},
		{[]string{"storage"}, "no PLT", gray, func(o *Options) { o.WritePacketLengths = false }, "PLT"},
		{[]string{"storage"}, "lowest resolution", gray, func(o *Options) { o.NumResolutions = 2 }, "64x64"},
		{[]string{"storage"}, "small tiles", gray, func(o *Options) { o.TileSize = image.Pt(100, 60) }, "1024x512"},
		{[]string{"storage"}, "code-blocks", gray, func(o *Options) { o.CodeBlockSize = image.Pt(7, 5) }, "at most 64 samples each way"},
		{[]string{"storage"}, "small precincts", gray, func(o *Options) { o.PrecinctSizes = []PrecinctSize{{4, 7}} }, "no smaller than the code-blocks"},
		{[]string{"Profile-0"}, "tiles", gray, func(o *Options) { o.TileSize = image.Pt(64, 64) }, "tiles of 128x128"},
		{[]string{"Profile-0"}, "factor 3", gray, func(o *Options) { o.ComponentSubsampling = []image.Point{{X: 3, Y: 1}} }, "1, 2 or 4"},
		{[]string{"Profile-0"}, "code-blocks", gray, func(o *Options) { o.CodeBlockSize = image.Pt(5, 6) }, "32x32 or 64x64"},
		{[]string{"Profile-0", "Profile-1"}, "lowest resolution", gray, func(o *Options) { o.NumResolutions = 1 }, "128x128"},
		{[]string{"Profile-0"}, "precincts", gray, func(o *Options) { o.PrecinctSizes = []PrecinctSize{{6, 6}, {5, 5}} }, "one precinct"},
		{[]string{"Profile-0"}, "tile-parts", gray, func(o *Options) { o.TileSize, o.TilePartsPerResolution = image.Pt(128, 128), true }, "first tile-part"},
		{[]string{"Profile-1"}, "tiles", gray, func(o *Options) { o.TileSize = image.Pt(100, 60) }, "square tiles"},
		{[]string{"Profile-1"}, "code-blocks", gray, func(o *Options) { o.CodeBlockSize = image.Pt(7, 5) }, "at most 64 samples each way"},
	}
	for _, c := range cases {
		for _, base := range c.bases {
			t.Run(base+"/"+c.name, func(t *testing.T) {
				o := bases[base]
				if c.set != nil {
					c.set(&o)
				}
				var w bytes.Buffer
				err := Encode(&w, c.img, &o)
				requireRefused(t, err, &w, "Options.Profile 0x", c.want)
			})
		}
	}

	// Every profile on an HT file, and on one with an NLT marker segment.
	var w bytes.Buffer
	for name, o := range bases {
		half := &HalfImage{Width: 200, Height: 120, Components: [][]uint16{make([]uint16, 200*120)}}
		o.Lossless = true
		err := EncodeHalf(&w, half, &o)
		requireRefused(t, err, &w, "Options.Profile 0x")
		o.HighThroughput = true
		t.Run(name+"/HT", func(t *testing.T) { requireRefused(t, Encode(&w, gray, &o), &w, "CPF") })
	}
}

// TestCinemaProfilesAreRefusedForWhatTheyRequire is the four profiles no file
// of this encoder can meet (ISO/IEC 15444-1 Table A.46), and the Part 2
// number, for an image of one component and of four.
func TestCinemaProfilesAreRefusedForWhatTheyRequire(t *testing.T) {
	for p, want := range map[Profile]string{
		ProfileCinema2K: "Table A.46 requires three components", ProfileCinema4K: "Table A.46 requires three components",
		ProfileCinemaS2K: "Table A.46 requires three components", ProfileCinemaS4K: "Table A.46 requires three components",
		ProfilePart2: "ISO/IEC 15444-2",
	} {
		for _, img := range []image.Image{optionNoise(16, 16), transformImage(16, 16)} {
			var w bytes.Buffer
			err := Encode(&w, img, &Options{Profile: p})
			requireRefused(t, err, &w, fmt.Sprintf("Options.Profile 0x%04X", uint16(p)), want)
		}
	}
}
