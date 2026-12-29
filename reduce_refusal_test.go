package jpeg2000

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"math"
	"reflect"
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
//
// Of the files named lowest-empty the most is fewer than the levels, since their
// offset leaves the lowest resolutions no sample. The error says so, and
// TestMetadataGivesTheResolutionsADecodeHas has what the references make of them.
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
	const byLevels, byOffset = "its number of decomposition levels", "past which its offset leaves a component no sample"
	for _, f := range []struct {
		file    string
		levels  int // the most that can be left out
		entries []entry
		why     string // byLevels where it is empty
	}{
		{"oracle/blocks16.j2k", 2, images, ""},
		{"oracle/blocks16-ht.j2c", 2, images, ""},
		{"oracle/reduce-empty-tile.j2k", 2, images, ""},
		{"oracle/tpl-plt-sop-tiles.j2k", 2, images, ""},
		{"oracle/depth5-rgb.j2k", 1, images, ""},
		{"oracle/edge-top-nl0-PCRL.j2c", 0, images, ""},
		{"oracle/alpha-straight.jp2", 2, images, ""},
		{"oracle/float24x16.j2c", 5, []entry{{"DecodeFloatConfig", float}}, ""},
		{"oracle/float24x16-depth16.j2c", 5, []entry{{"DecodeHalfConfig", half}, {"DecodeFloatConfig", float}}, ""},
		{"int16/opj_s12.j2k", 2, []entry{{"DecodeInt16Config", int16s}, {"DecodeFloatConfig", float}}, ""},
		{"int16/ojph_s16.j2c", 2, []entry{{"DecodeInt16Config", int16s}, {"DecodeFloatConfig", float}}, ""},
		{"oracle/lowest-empty.j2k", 4, images, byOffset},
		{"oracle/lowest-empty-ht.j2c", 4, images, byOffset},
		{"oracle/lowest-empty-one.j2k", 0, images, byOffset},
		{"oracle/few-packets.j2k", 0, images, byOffset},
		{"oracle/lowest-empty-tiles.j2k", 2, images, byOffset},
		{"oracle/lowest-empty-sub.j2k", 1, images, byOffset},
		{"oracle/lowest-empty-sub-all.j2k", 1, images, byOffset},
		{"oracle/nolabel-420-none.j2k", 0, images, byOffset},
		{"oracle/lowest-empty-s12.j2k", 4, []entry{{"DecodeInt16Config", int16s}, {"DecodeFloatConfig", float}}, byOffset},
		{"oracle/lowest-empty-half.j2c", 4, []entry{{"DecodeHalfConfig", half}, {"DecodeFloatConfig", float}}, byOffset},
	} {
		if f.why == "" {
			f.why = byLevels
		}
		dir, name, _ := strings.Cut(f.file, "/")
		cs := readFixture(t, dir, name)
		area := image.Rect(0, 0, 8, 8)
		for _, e := range f.entries {
			if err := e.run(cs, &Config{ReduceResolution: f.levels}); err != nil {
				t.Errorf("%s, %s at its %d levels: %v", f.file, e.name, f.levels, err)
			}
			for _, reduce := range []int{f.levels + 1, f.levels + 3, 9, 1000} {
				want := fmt.Sprintf("ReduceResolution is %d, and the most this file allows is %d, %s",
					reduce, f.levels, f.why)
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
		h := &codestream.Header{NumComponents: 3, ImageWidth: 64, ImageHeight: 64}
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
//
// It holds defect 222 as well: of an image at an offset the lowest resolutions
// can hold no sample, and the number counted them; see offsetReductions.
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

	for _, f := range offsetReductions {
		t.Run(f.file, f.check)
	}
}

// offsetReduction is a file whose offset leaves its lowest resolutions no sample
// (ISO/IEC 15444-1 Equation B-14), and what a decode of the most levels it can
// leave out returns.
type offsetReduction struct {
	file         string
	levels, most int
	// want is the samples opj_decompress 2.5.4 -r writes at most, a component at
	// a time, and for the half file the word of each sample.
	want [][]float32
}

// offsetReductions are OpenJPEG's and OpenJPH's files; testdata/README has the
// commands. At one level more than most opj_decompress -r refuses each ("Failed to
// decode component 0"), and ojph_expand -skip_res 5 of the two HT files writes
// a picture of 0x0 and exits with 0.
//
// The two named lowest-empty-sub hold defect 226. In lowest-empty-sub.j2k two of three components
// are subsampled, and have no sample two levels down where the first has
// ("Failed to decode component 1"). In lowest-empty-sub-all.j2k all three are,
// and none has, though the image's area there is one point of the reference
// grid. Both came back with the middle of the range for what is not there. What a
// component does have is on every pixel it covers, where opj_decompress writes
// it once: 97, and 165, 134 and 20, for the second and third of the first file.
//
// nolabel-420-none.j2k is one more of defect 226, 4:2:0 of one level. opj_decompress
// converts what it reads of it, so want is the samples it was coded from.
var offsetReductions = []offsetReduction{
	{"lowest-empty.j2k", 5, 4, [][]float32{{134}}},
	{"lowest-empty-ht.j2c", 5, 4, [][]float32{{134}}},
	{"lowest-empty-one.j2k", 5, 0, [][]float32{{169}}},
	{"few-packets.j2k", 5, 0, [][]float32{{10}, {90}, {170}, {250}}},
	{"lowest-empty-tiles.j2k", 3, 2, [][]float32{{148}, {128}, {121}}},
	{"lowest-empty-sub.j2k", 3, 1, [][]float32{
		{19, 54, 84, 79, 180, 159, 163, 167, 210},
		{97, 97, 97, 97, 97, 97, 97, 97, 97},
		{165, 165, 165, 134, 134, 134, 20, 20, 20}}},
	{"lowest-empty-sub-all.j2k", 3, 1, [][]float32{
		{36, 36, 36, 36, 36, 36, 36, 36, 36}, {97, 97, 97, 97, 97, 97, 97, 97, 97}, {158, 158, 158, 158, 158, 158, 158, 158, 158}}},
	{"nolabel-420-none.j2k", 1, 0, [][]float32{
		{3, 10, 17, 24, 31, 38, 45, 52, 59, 66, 73, 80},
		{64, 64, 75, 75, 64, 64, 75, 75, 64, 64, 75, 75},
		{125, 125, 140, 140, 125, 125, 140, 140, 125, 125, 140, 140}}},
	{"lowest-empty-s12.j2k", 5, 4, [][]float32{{64}}},
	{"lowest-empty-half.j2c", 5, 4, [][]float32{{0x038b}}},
}

func (f offsetReduction) check(t *testing.T) {
	t.Cleanup(func() { SetDefaultTolerance(0) })
	cs := oracleFile(t, f.file)
	h, err := parseMainHeader(cs)
	if err != nil {
		t.Fatal(err)
	}
	if int(h.CodingStyle.NumDecompositions) != f.levels {
		t.Fatalf("%d levels, want %d", h.CodingStyle.NumDecompositions, f.levels)
	}
	pos, _ := mainSegment(t, cs, codestream.COD)
	coc := func(c int, levels int) extEdit {
		body := append([]byte{byte(c), 0}, cs[pos+9:pos+14]...)
		body[2] = byte(levels)
		return addMain(codestream.COC, body...)
	}
	// The same image with the levels in the COCs, and another number in the COD.
	overridden := cs
	for c := 0; c < int(h.NumComponents); c++ {
		overridden = coc(c, f.levels)(t, overridden)
	}
	overridden = patched(codestream.COD, 5, 0)(t, overridden)

	for _, tol := range []Tolerance{Strict, Tolerant} {
		// The tolerance by the program's default, and by Config over the other.
		SetDefaultTolerance(Strict + Tolerant - tol)
		f.reduce(t, h, cs, tol)
		SetDefaultTolerance(tol)
		for _, data := range [][]byte{cs, overridden} {
			f.reduce(t, h, data, 0)
		}
		f.progressive(t, cs)
		if h.NumComponents < 2 {
			continue
		}
		// The least of the components' levels, where that is less than the offset
		// allows. A decode refuses unlike components by name.
		for levels := 0; levels <= f.levels; levels++ {
			edited := coc(1, levels)(t, cs)
			m, err := DecodeMetadata(bytes.NewReader(edited))
			if err != nil || m.NumResolutions != min(levels, f.most)+1 {
				t.Errorf("component 1 of %d levels: %+v, %v", levels, m, err)
			}
		}
	}
}

// reduce holds what the headers say of data to what each decode does with it.
func (f offsetReduction) reduce(t *testing.T, h *codestream.Header, data []byte, tol Tolerance) {
	t.Helper()
	m, err := DecodeMetadata(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if m.NumResolutions != f.most+1 {
		t.Errorf("%d resolutions, want %d", m.NumResolutions, f.most+1)
	}
	signed, float := h.ComponentInfo[0].IsSigned(), h.HasNLT(0)
	if !signed {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != m.Width || cfg.Height != m.Height {
			t.Errorf("image.DecodeConfig: %+v, %v", cfg, err)
		}
	}
	whole := image.Rect(0, 0, m.Width, m.Height)
	for _, area := range []*image.Rectangle{nil, &whole} {
		for reduce := 0; reduce <= f.levels+1; reduce++ {
			cfg := &Config{ReduceResolution: reduce, DecodeArea: area, Tolerance: tol}
			runs := map[string]func() ([][]float32, error){
				"DecodeFloatConfig": func() ([][]float32, error) {
					g, err := DecodeFloatConfig(bytes.NewReader(data), cfg)
					if err != nil || !float {
						return floatPlanes(g), err
					}
					words := [][]float32{nil}
					for _, v := range g.Components[0] {
						words[0] = append(words[0], float32(float32ToHalf(v)))
					}
					return words, nil
				},
			}
			switch {
			case float:
				runs["DecodeHalfConfig"] = func() ([][]float32, error) {
					g, err := DecodeHalfConfig(bytes.NewReader(data), cfg)
					if err != nil {
						return nil, err
					}
					return widened(g.Components), nil
				}
			case signed:
				runs["DecodeInt16Config"] = func() ([][]float32, error) {
					g, err := DecodeInt16Config(bytes.NewReader(data), cfg)
					if err != nil {
						return nil, err
					}
					return widened(g.Components), nil
				}
			default:
				runs["DecodeConfig"] = func() ([][]float32, error) {
					img, err := DecodeConfig(bytes.NewReader(data), cfg)
					return storedChannels(img, int(h.NumComponents)), err
				}
				runs["DecodeConfigCost"] = func() ([][]float32, error) {
					img, _, err := DecodeConfigCost(bytes.NewReader(data), cfg)
					return storedChannels(img, int(h.NumComponents)), err
				}
			}
			for name, run := range runs {
				got, err := run()
				if (err == nil) != (reduce < m.NumResolutions) {
					t.Errorf("%s, area %v, of %d resolutions reduced by %d: %v", name, area, m.NumResolutions, reduce, err)
				}
				if reduce == f.most && !reflect.DeepEqual(got, f.want) {
					t.Errorf("%s, area %v, reduced by %d: %v, opj_decompress has %v", name, area, reduce, got, f.want)
				}
			}
		}
	}
}

// progressive holds the progressive decoder, which leaves out the resolutions no
// packet has come of, to the same. With no packet its image is all zeros and as
// large as the decode reduced by the most, where it was refused for one of the
// resolutions the offset empties. Then, with the packets of each resolution fed in
// turn, it is DecodeFloatConfig's image without the resolutions above it.
func (f offsetReduction) progressive(t *testing.T, cs []byte) {
	t.Helper()
	pd, err := NewProgressiveDecoderFromCodestream(cs)
	if errors.Is(err, ErrUnsupportedFeature) && strings.Contains(err.Error(), "subsampled") {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	packets, err := ExtractPackets(cs)
	if err != nil {
		t.Fatal(err)
	}
	fed := 0
	for res := -1; res <= f.levels; res++ {
		for _, p := range packets {
			if int(p.Address.Resolution) != res {
				continue
			}
			if err := pd.FeedPacket(p); err != nil {
				t.Fatal(err)
			}
			fed++
		}
		if res >= 0 && (fed > 0) != (f.levels-res <= f.most) {
			t.Fatalf("%d packets to resolution %d, of %d levels of which %d can be left out", fed, res, f.levels, f.most)
		}
		reduce := min(f.levels-max(res, 0), f.most)
		want, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{ReduceResolution: reduce})
		if err != nil {
			t.Fatal(err)
		}
		half := pd.header.HasNLT(0)
		for _, plane := range want.Components {
			for i, v := range plane {
				switch {
				case fed == 0:
					plane[i] = 0
				case half:
					// The progressive decoder returns the integer coded and not the
					// half: of a word with its sign set, the other bits inverted
					// (ISO/IEC 15444-2 K.2.3).
					w := int16(float32ToHalf(v))
					if w < 0 {
						w ^= math.MaxInt16
					}
					plane[i] = float32(w)
				}
			}
		}
		got, err := pd.Reconstruct()
		if err != nil {
			t.Fatalf("ProgressiveDecoder, resolutions to %d: %v", res, err)
		}
		if got.Width != want.Width || got.Height != want.Height || !reflect.DeepEqual(got.Components, want.Components) {
			t.Errorf("ProgressiveDecoder, resolutions to %d: %dx%d %v, DecodeFloatConfig %d down has %dx%d %v",
				res, got.Width, got.Height, got.Components, reduce, want.Width, want.Height, want.Components)
		}
		if res == f.levels-f.most && !reflect.DeepEqual(got.Components, f.want) {
			t.Errorf("ProgressiveDecoder reduced by %d: %v, opj_decompress has %v", f.most, got.Components, f.want)
		}
	}
	if !pd.Complete() {
		t.Error("not every packet was fed")
	}
}

func floatPlanes(g *FloatImage) [][]float32 {
	if g == nil {
		return nil
	}
	return g.Components
}

func widened[T int16 | uint16](planes [][]T) [][]float32 {
	out := make([][]float32, len(planes))
	for c := range planes {
		for _, v := range planes[c] {
			out[c] = append(out[c], float32(v))
		}
	}
	return out
}

// storedChannels returns the first n channels of an 8-bit image, as stored.
func storedChannels(img image.Image, n int) [][]float32 {
	var pix []uint8
	step := 4
	switch m := img.(type) {
	case nil:
		return nil
	case *image.Gray:
		pix, step = m.Pix, 1
	case *image.RGBA:
		pix = m.Pix
	case *image.YCbCr: // three components with the last two subsampled
		out := make([][]float32, 3)
		for y := m.Rect.Min.Y; y < m.Rect.Max.Y; y++ {
			for x := m.Rect.Min.X; x < m.Rect.Max.X; x++ {
				at := m.YCbCrAt(x, y)
				out[0], out[1], out[2] = append(out[0], float32(at.Y)), append(out[1], float32(at.Cb)), append(out[2], float32(at.Cr))
			}
		}
		return out
	default:
		panic(fmt.Sprintf("storedChannels of a %T", img))
	}
	out := make([][]float32, n)
	for i := 0; i < len(pix); i += step {
		for c := range out {
			out[c] = append(out[c], float32(pix[i+c]))
		}
	}
	return out
}

// TestMostReductionKeepsASampleInEachDirection holds the bound to the rule, worked
// out sample by sample: a component has a sample n levels down at each multiple of
// its subsampling times 2^n in the image's area (ISO/IEC 15444-1 Equations B-2
// and B-14), and every component has to keep one in the columns and in the rows.
func TestMostReductionKeepsASampleInEachDirection(t *testing.T) {
	keeps := func(from, to, step int) bool {
		for x := from; x < to; x++ {
			if x%step == 0 {
				return true
			}
		}
		return false
	}
	for _, r := range []image.Rectangle{
		image.Rect(0, 0, 1, 1), image.Rect(1, 1, 32, 32), image.Rect(1, 1, 33, 33), image.Rect(0, 1, 63, 2),
		image.Rect(1, 0, 2, 64), image.Rect(3, 32, 9, 33), image.Rect(33, 33, 38, 38), image.Rect(8, 5, 9, 6),
		image.Rect(9, 9, 16, 15), image.Rect(9, 0, 15, 40),
	} {
		for _, subs := range [][]image.Point{{{X: 1, Y: 1}}, {{X: 2, Y: 2}}, {{X: 1, Y: 1}, {X: 2, Y: 1}}, {{X: 1, Y: 3}, {X: 1, Y: 1}}, {{X: 5, Y: 2}, {X: 3, Y: 4}}} {
			h := &codestream.Header{ImageXOffset: uint32(r.Min.X), ImageYOffset: uint32(r.Min.Y),
				ImageWidth: uint32(r.Max.X), ImageHeight: uint32(r.Max.Y)}
			for _, s := range subs {
				h.ComponentInfo = append(h.ComponentInfo, codestream.ComponentInfo{SubsamplingX: uint8(s.X), SubsamplingY: uint8(s.Y)})
			}
			for levels := 0; levels <= 7; levels++ {
				want := 0
				for n := 1; n <= levels; n++ {
					all := true
					for _, s := range subs {
						all = all && keeps(r.Min.X, r.Max.X, s.X<<n) && keeps(r.Min.Y, r.Max.Y, s.Y<<n)
					}
					if all {
						want = n
					}
				}
				if got := mostReduction(h, levels); got != want {
					t.Errorf("%v, subsampled %v, of %d levels: %d, want %d", r, subs, levels, got, want)
				}
			}
		}
	}
}
