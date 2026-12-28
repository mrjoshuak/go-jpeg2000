package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestReductionPastTheLevelsIsRefused holds every decode that takes
// Config.ReduceResolution to refusing more levels than the file has, with an
// error that says how many those are.
//
// The files are OpenJPEG's and OpenJPH's, and testdata/README has the commands.
// The levels are what each command asked for, which is one less than the
// numresolutions opj_dump prints. For blocks16.j2k and blocks16-ht.j2c, at two
// levels, opj_decompress -r 2 and ojph_expand -skip_res 2 return an image, and
// at 3 and 5 both refuse ("skipped_resolution for data 3 must be smaller than
// the number of decomposition levels 2").
func TestReductionPastTheLevelsIsRefused(t *testing.T) {
	image1 := func(cs []byte, cfg *Config) error {
		_, err := DecodeConfig(bytes.NewReader(cs), cfg)
		return err
	}
	cost := func(cs []byte, cfg *Config) error {
		_, _, err := DecodeConfigCost(bytes.NewReader(cs), cfg)
		return err
	}
	float := func(cs []byte, cfg *Config) error {
		_, err := DecodeFloatConfig(bytes.NewReader(cs), cfg)
		return err
	}
	half := func(cs []byte, cfg *Config) error {
		_, err := DecodeHalfConfig(bytes.NewReader(cs), cfg)
		return err
	}
	int16s := func(cs []byte, cfg *Config) error {
		_, err := DecodeInt16Config(bytes.NewReader(cs), cfg)
		return err
	}
	type entry struct {
		name string
		run  func([]byte, *Config) error
	}
	images := []entry{{"DecodeConfig", image1}, {"DecodeConfigCost", cost}, {"DecodeFloatConfig", float}}
	for _, f := range []struct {
		file    string
		levels  int
		entries []entry
	}{
		{"oracle/blocks16.j2k", 2, images},
		{"oracle/blocks16-ht.j2c", 2, images},
		{"oracle/reduce-empty-tile.j2k", 2, images},
		{"oracle/tpl-plt-sop-tiles.j2k", 2, images},
		{"oracle/depth5-rgb.j2k", 1, images},
		{"oracle/edge-top-nl0-PCRL.j2c", 0, images},
		{"oracle/alpha-straight.jp2", 2, images},
		{"oracle/float24x16.j2c", 5, []entry{{"DecodeFloatConfig", float}}},
		{"oracle/float24x16-depth16.j2c", 5, []entry{{"DecodeHalfConfig", half}, {"DecodeFloatConfig", float}}},
		{"int16/opj_s12.j2k", 2, []entry{{"DecodeInt16Config", int16s}, {"DecodeFloatConfig", float}}},
		{"int16/ojph_s16.j2c", 2, []entry{{"DecodeInt16Config", int16s}, {"DecodeFloatConfig", float}}},
	} {
		dir, name, _ := strings.Cut(f.file, "/")
		cs := readFixture(t, dir, name)
		area := image.Rect(0, 0, 8, 8)
		for _, e := range f.entries {
			if err := e.run(cs, &Config{ReduceResolution: f.levels}); err != nil {
				t.Errorf("%s, %s at its %d levels: %v", f.file, e.name, f.levels, err)
			}
			for _, reduce := range []int{f.levels + 1, f.levels + 3, 9, 1000} {
				want := fmt.Sprintf("ReduceResolution is %d, and the most this file allows is %d, its number of decomposition levels",
					reduce, f.levels)
				for _, cfg := range []*Config{
					{ReduceResolution: reduce},
					{ReduceResolution: reduce, DecodeArea: &area},
					{ReduceResolution: reduce, QualityLayers: 1, Tolerance: Tolerant},
				} {
					err := e.run(cs, cfg)
					if err == nil {
						t.Errorf("%s, %s at %d of %d levels: no error", f.file, e.name, reduce, f.levels)
						continue
					}
					if !strings.Contains(err.Error(), want) {
						t.Errorf("%s, %s at %d of %d levels: %q does not say %q", f.file, e.name, reduce, f.levels, err, want)
					}
				}
			}
		}
	}
}

// TestReductionIsHeldToTheFewestLevels gives reduction headers that a decode
// refuses today, whose components or tiles have different numbers of levels:
// the least of them is the most that can be left out.
func TestReductionIsHeldToTheFewestLevels(t *testing.T) {
	header := func(levels uint8, comps map[uint16]uint8) *codestream.Header {
		h := &codestream.Header{NumComponents: 3}
		h.CodingStyle.NumDecompositions = levels
		h.ComponentCodingStyles = map[uint16]codestream.CodingStyleComponent{}
		for c, n := range comps {
			h.ComponentCodingStyles[c] = codestream.CodingStyleComponent{NumDecompositions: n}
		}
		return h
	}
	for _, c := range []struct {
		name  string
		main  *codestream.Header
		tiles map[int]*codestream.Header
		want  int
	}{
		{"all alike", header(5, nil), nil, 5},
		{"a component with fewer", header(5, map[uint16]uint8{2: 3}), nil, 3},
		{"a component with more", header(2, map[uint16]uint8{1: 4}), nil, 2},
		{"every component with more", header(2, map[uint16]uint8{0: 4, 1: 5, 2: 6}), nil, 4},
		{"a tile with fewer", header(5, nil), map[int]*codestream.Header{3: header(1, nil)}, 1},
		{"a component of a tile with fewer", header(5, nil), map[int]*codestream.Header{3: header(5, map[uint16]uint8{0: 2})}, 2},
	} {
		d := &decoder{header: c.main, tileHeaders: c.tiles}
		if got, err := d.reduction(&Config{ReduceResolution: c.want}); err != nil || got != c.want {
			t.Errorf("%s: %d levels down: %d, %v", c.name, c.want, got, err)
		}
		if _, err := d.reduction(&Config{ReduceResolution: c.want + 1}); err == nil {
			t.Errorf("%s: %d levels down is not refused", c.name, c.want+1)
		}
	}
}

// TestMetadataGivesTheResolutionsADecodeHas holds defect 179. A COC overrides the COD
// for its component (ISO/IEC 15444-1 A.6.2), and Metadata.NumResolutions was the
// COD's whatever the COCs said. It is one more than the levels a decode can leave
// out, so each file is reduced by that many, and refused one more.
func TestMetadataGivesTheResolutionsADecodeHas(t *testing.T) {
	for _, base := range []string{"blocks16.j2k", "area-rct.j2k"} {
		cs := oracleFile(t, base)
		h, err := parseMainHeader(cs)
		if err != nil {
			t.Fatal(err)
		}
		levels := int(h.CodingStyle.NumDecompositions)
		if levels == 0 || h.CodingStyle.CodingStyle&codestream.CodingStylePrecincts != 0 {
			t.Fatalf("%s: %d levels, Scod %#x; want some and no precinct list", base, levels, h.CodingStyle.CodingStyle)
		}
		pos, _ := mainSegment(t, cs, codestream.COD)
		overridden := cs
		for c := 0; c < int(h.NumComponents); c++ {
			coc := append([]byte{byte(c), 0}, cs[pos+9:pos+14]...)
			overridden = addMain(codestream.COC, coc...)(t, overridden)
		}
		for cod := 0; cod <= levels+1; cod++ {
			edited := overridden
			if cod != levels {
				edited = patched(codestream.COD, 5, byte(cod))(t, overridden)
			}
			m, err := DecodeMetadata(bytes.NewReader(edited))
			if err != nil {
				t.Fatalf("%s, a COD of %d levels: %v", base, cod, err)
			}
			if m.NumResolutions != levels+1 {
				t.Errorf("%s, a COD of %d levels under COCs of %d: %d resolutions", base, cod, levels, m.NumResolutions)
			}
			requireSame(t, base, planes(t, edited), planes(t, cs))
			for _, reduce := range []int{levels, levels + 1} {
				_, err := DecodeFloatConfig(bytes.NewReader(edited), &Config{ReduceResolution: reduce})
				if (err == nil) != (reduce == levels) {
					t.Errorf("%s, a COD of %d levels, reduced by %d: %v", base, cod, reduce, err)
				}
			}
		}
	}

	// Components that differ: the least counts, as in a decode.
	cs := oracleFile(t, "area-rct.j2k")
	h, err := parseMainHeader(cs)
	if err != nil {
		t.Fatal(err)
	}
	pos, _ := mainSegment(t, cs, codestream.COD)
	coc := append([]byte{1, 0}, cs[pos+9:pos+14]...)
	coc[2]--
	m, err := DecodeMetadata(bytes.NewReader(addMain(codestream.COC, coc...)(t, cs)))
	if err != nil || m.NumResolutions != int(h.CodingStyle.NumDecompositions) {
		t.Errorf("a component with a level fewer than %d: %+v, %v", h.CodingStyle.NumDecompositions, m, err)
	}
}
