package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"math"
	"reflect"
	"strings"
	"testing"
)

// What a tolerant decode makes of a tile-part whose header cannot be read, in a
// tile that has others (defect 220): the tile ends there, as a cut has it end.
// The rest of the file is as it was. It used to be refused whole, for the next
// tile-part of the tile was taken for one out of its order.

// lostBase is a whole file of several tiles, each of several tile-parts.
type lostBase struct {
	name  string
	main  []byte
	parts []tpPart
	// upTo is what to ask a decode for that the first k of a tile's n
	// tile-parts hold.
	upTo func(k, n int) Config
}

func lostBases(t *testing.T) []lostBase {
	t.Helper()
	resolutions := func(k, n int) Config { return Config{ReduceResolution: n - k} }
	base := func(name string, cs []byte, upTo func(k, n int) Config) lostBase {
		main, parts := tpSplit(t, cs)
		return lostBase{name, main, parts, upTo}
	}
	// A pair of components at half the size, tiles of unequal sizes, and an image
	// that begins inside the first of them. opj_compress wrote a tile-part a tile;
	// each is cut into one for each resolution, which its order (LRCP, one layer)
	// has one after another.
	whole := oracleFile(t, "region-offset-420-tiles.j2k")
	idx, err := BuildPacketIndex(whole)
	if err != nil {
		t.Fatal(err)
	}
	cut := base("offset 4:2:0", whole, resolutions)
	cut.parts = nil
	byTile := map[int][]int{} // where each tile-part of a tile is in cut.parts
	for _, e := range idx.entries {
		tile, res := int(e.addr.Tile), int(e.addr.Resolution)
		for len(byTile[tile]) <= res {
			byTile[tile] = append(byTile[tile], len(cut.parts))
			cut.parts = append(cut.parts, tpPart{tile: tile, index: len(byTile[tile]) - 1, count: 3})
		}
		p := &cut.parts[byTile[tile][res]]
		p.data = append(p.data, e.data...)
	}
	if len(byTile) != 4 || len(cut.parts) != 12 {
		t.Fatalf("%d tile-parts of %d tiles, want 12 of 4", len(cut.parts), len(byTile))
	}
	requireSame(t, "the file cut into tile-parts", planes(t, tpJoin(cut.main, cut.parts)), planes(t, whole))

	ints, halfs := &Int16Image{Width: 48, Height: 40, Components: [][]int16{make([]int16, 48*40)}}, &HalfImage{Width: 48, Height: 40, Components: [][]uint16{make([]uint16, 48*40)}}
	for i := range ints.Components[0] {
		x, y := i%48, i/48
		ints.Components[0][i] = int16((x*37+y*91)%4000 - 2000)
		halfs.Components[0][i] = uint16(0x3000 + (x*37+y*91)%0x0C00)
	}
	opts := &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 3, TilePartsPerResolution: true, ProgressionOrder: RPCL, TileSize: image.Pt(24, 24)}
	var int16File, halfFile bytes.Buffer
	if err := errors.Join(EncodeInt16(&int16File, ints, opts), EncodeHalf(&halfFile, halfs, opts)); err != nil {
		t.Fatal(err)
	}
	return []lostBase{
		cut,
		base("HT", oracleFile(t, "tpr-tiles.j2c"), resolutions),
		base("a layer each, PLT and SOP", oracleFile(t, "tpl-plt-sop-tiles.j2k"), func(k, _ int) Config { return Config{QualityLayers: k} }),
		base("signed", int16File.Bytes(), resolutions),
		base("half", halfFile.Bytes(), resolutions),
	}
}

// interleaved is the file with every tile's first tile-part, then every second.
func (b lostBase) interleaved() lostBase {
	out := b
	out.name, out.parts = b.name+", interleaved", nil
	for k := 0; len(out.parts) < len(b.parts); k++ {
		for _, p := range b.parts {
			if p.index == k {
				out.parts = append(out.parts, p)
			}
		}
	}
	return out
}

// file writes the tile-parts, each through edit, which has it from its SOT
// marker to its end.
func (b lostBase) file(edit func(p tpPart, raw []byte) []byte) []byte {
	out := append([]byte{}, b.main...)
	for _, p := range b.parts {
		raw := tpJoin(nil, []tpPart{p})
		out = append(out, edit(p, raw[:len(raw)-2])...)
	}
	return append(out, eocMarker...)
}

// putLast puts bytes in front of the SOD of a tile-part, with its Psot made true.
func putLast(p tpPart, raw, ins []byte) []byte {
	out := splice(raw, 12+len(p.header), 0, ins)
	binary.BigEndian.PutUint32(out[6:], uint32(len(out)))
	return out
}

// headerFaults are ways to make a tile-part header one that cannot be read.
var headerFaults = []struct {
	name string
	edit func(p tpPart, raw []byte) []byte
	// nameless says that nothing in it says which tile it is of.
	nameless bool
}{
	{"an SOC", func(p tpPart, raw []byte) []byte { return putLast(p, raw, []byte{0xFF, 0x4F}) }, false},
	{"an EPH", func(p tpPart, raw []byte) []byte { return putLast(p, raw, []byte{0xFF, 0x92}) }, false},
	{"no SOD", func(p tpPart, raw []byte) []byte {
		out := append([]byte{}, raw...)
		out[12+len(p.header)] = 0x12
		return out
	}, false},
	{"a COM of a byte", func(p tpPart, raw []byte) []byte { return putLast(p, raw, []byte{0xFF, 0x64, 0, 1}) }, false},
	{"a COM past the end", func(p tpPart, raw []byte) []byte { return putLast(p, raw, []byte{0xFF, 0x64, 0xFF, 0xF0}) }, false},
	{"an SOC, Psot wrong", func(p tpPart, raw []byte) []byte {
		out := putLast(p, raw, []byte{0xFF, 0x4F})
		binary.BigEndian.PutUint32(out[6:], uint32(len(out)-1))
		return out
	}, false},
	{"an SOT segment of 12 bytes", func(p tpPart, raw []byte) []byte {
		out := append([]byte{}, raw...)
		out[3] = 12
		return out
	}, true},
}

// decodeEntries is every way to decode, by a Config or by the program's default.
// A file the samples of which one does not return is an error of it either way.
func decodeEntries(area image.Rectangle) map[string]func(cs []byte, tol Tolerance) (any, []error, error) {
	out := map[string]func([]byte, Tolerance) (any, []error, error){}
	add := func(name string, run func(cs []byte, cfg *Config) (any, error)) {
		for _, more := range []struct {
			name string
			cfg  Config
		}{{"", Config{}}, {", an area", Config{DecodeArea: &area}}, {", reduced", Config{ReduceResolution: 1}}} {
			cfg := more.cfg
			out[name+more.name] = func(cs []byte, tol Tolerance) (any, []error, error) {
				var rep Report
				c := cfg
				c.Tolerance, c.Report = tol, &rep
				img, err := run(cs, &c)
				return img, rep.Tolerated, err
			}
		}
	}
	byDefault := func(name string, run func(cs []byte) (any, error)) {
		out[name] = func(cs []byte, tol Tolerance) (any, []error, error) {
			SetDefaultTolerance(tol)
			defer SetDefaultTolerance(0)
			img, err := run(cs)
			return img, nil, err
		}
	}
	add("DecodeConfig", func(cs []byte, cfg *Config) (any, error) { return DecodeConfig(bytes.NewReader(cs), cfg) })
	add("DecodeConfigCost", func(cs []byte, cfg *Config) (any, error) {
		img, _, err := DecodeConfigCost(bytes.NewReader(cs), cfg)
		return img, err
	})
	add("DecodeFloatConfig", func(cs []byte, cfg *Config) (any, error) {
		f, err := DecodeFloatConfig(bytes.NewReader(cs), cfg)
		if err != nil {
			return nil, err
		}
		// A sample may be a NaN, which is not equal to itself.
		bits := make([][]uint32, len(f.Components))
		for c, plane := range f.Components {
			for _, v := range plane {
				bits[c] = append(bits[c], math.Float32bits(v))
			}
		}
		return bits, nil
	})
	add("DecodeInt16Config", func(cs []byte, cfg *Config) (any, error) {
		f, err := DecodeInt16Config(bytes.NewReader(cs), cfg)
		if err != nil {
			return nil, err
		}
		return f.Components, nil
	})
	add("DecodeHalfConfig", func(cs []byte, cfg *Config) (any, error) {
		f, err := DecodeHalfConfig(bytes.NewReader(cs), cfg)
		if err != nil {
			return nil, err
		}
		return f.Components, nil
	})
	byDefault("image.Decode", func(cs []byte) (any, error) {
		img, _, err := image.Decode(bytes.NewReader(cs))
		return img, err
	})
	byDefault("Decode", func(cs []byte) (any, error) { return Decode(bytes.NewReader(cs)) })
	byDefault("DecodeFloat", func(cs []byte) (any, error) {
		f, err := DecodeFloat(bytes.NewReader(cs))
		if err != nil {
			return nil, err
		}
		return f.Components, nil
	})
	byDefault("DecodeInt16", func(cs []byte) (any, error) {
		f, err := DecodeInt16(bytes.NewReader(cs))
		if err != nil {
			return nil, err
		}
		return f.Components, nil
	})
	byDefault("DecodeHalf", func(cs []byte) (any, error) {
		f, err := DecodeHalf(bytes.NewReader(cs))
		if err != nil {
			return nil, err
		}
		return f.Components, nil
	})
	return out
}

// checkLost holds every reader to one file with a header that cannot be read in
// tile-part k of a tile. front is the file without that tile-part and those of the
// tile behind it, and whole the one with nothing wrong.
func checkLost(t *testing.T, name string, b lostBase, file []byte, tile, k int, nameless bool) {
	t.Helper()
	whole := b.file(func(_ tpPart, raw []byte) []byte { return raw })
	front := b.file(func(p tpPart, raw []byte) []byte {
		if p.tile == tile && p.index >= k {
			return nil
		}
		return raw
	})
	says := fmt.Sprintf("tile %d: the header of tile-part %d", tile, k)
	if nameless {
		says = "the SOT segment at offset"
	}
	malformed := func(reader string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "malformed") || !strings.Contains(err.Error(), says) || errors.Is(err, ErrTruncated) {
			t.Errorf("%s: %s: %v; want one that says malformed and %q, and not cut short", name, reader, err, says)
		}
	}
	tiles, parts := 0, 0
	for _, p := range b.parts {
		tiles = max(tiles, p.tile+1)
		if p.tile == tile {
			parts++
		}
	}

	decoded := 0
	for reader, run := range decodeEntries(image.Rect(3, 3, 41, 37)) {
		if _, _, err := run(whole, Strict); err != nil {
			continue // it does not return samples of this kind
		}
		decoded++
		_, _, err := run(file, Strict)
		malformed(reader+", strict", err)
		got, report, err := run(file, Tolerant)
		want, _, frontErr := run(front, Tolerant)
		if err != nil || frontErr != nil {
			t.Errorf("%s: %s, tolerant: %v, and %v without the tile-parts", name, reader, err, frontErr)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %s, tolerant: not the samples of the file without the tile-parts from that one on", name, reader)
		}
		if report == nil {
			continue
		}
		// The header, the ones behind it, and the tile if there is nothing of it.
		malformed(reader+", the report", report[0])
		wants := []string{says}
		if behind := parts - 1 - k; behind > 0 {
			wants = append(wants, fmt.Sprintf("tile %d: %d tile-part(s), from tile-part %d on, are not used", tile, behind, k+1))
		}
		if k == 0 {
			wants = append(wants, fmt.Sprintf("1 of the %d tiles have no tile-part that can be used", tiles))
		}
		if len(report) != len(wants) {
			t.Errorf("%s: %s, tolerant: the report is %v, want %d entries", name, reader, report, len(wants))
			continue
		}
		for i, want := range wants {
			if !strings.Contains(report[i].Error(), want) {
				t.Errorf("%s: %s, tolerant: entry %d is %q, want %q", name, reader, i, report[i], want)
			}
		}
	}
	if decoded < 6 {
		t.Fatalf("%s: %d readers decode the whole file", name, decoded)
	}

	// Every sample of the other tiles is the whole file's, and so is every one at
	// the resolution or the layer that the tile-parts in front of the lost one hold.
	got, err := DecodeFloatConfig(bytes.NewReader(file), &Config{Tolerance: Tolerant})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	h, all := parseHeader(t, whole), planes(t, whole)
	outside, inside := 0, 0
	for c := range all.Components {
		for i, v := range all.Components[c] {
			x, y := i%all.Width+int(h.ImageXOffset), i/all.Width+int(h.ImageYOffset)
			at := (y-int(h.TileYOffset))/int(h.TileHeight)*int(h.NumTilesX) + (x-int(h.TileXOffset))/int(h.TileWidth)
			if v == got.Components[c][i] {
				continue
			}
			if at == tile {
				inside++
			} else {
				outside++
			}
		}
	}
	if outside > 0 || inside == 0 {
		t.Errorf("%s: %d samples of other tiles are not the whole file's, and %d of the tile", name, outside, inside)
	}
	if k > 0 {
		cfg := b.upTo(k, parts)
		want, err := DecodeFloatConfig(bytes.NewReader(whole), &cfg)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Tolerance = Tolerant
		got, err := DecodeFloatConfig(bytes.NewReader(file), &cfg)
		if err != nil {
			t.Fatal(err)
		}
		requireSame(t, name+", what the tile-parts in front hold", got, want)
	}

	// The packet functions have no Report, and refuse the file under both, as does
	// what is fed from them. A progressive decoder on its own reads the headers.
	for _, tol := range []Tolerance{Strict, Tolerant} {
		func() {
			SetDefaultTolerance(tol)
			defer SetDefaultTolerance(0)
			for _, e := range layoutEntryPoints {
				malformed(fmt.Sprintf("%s, default %d", e.name, tol), e.run(file))
			}
			_, err := NewProgressiveDecoderFromCodestream(file)
			if _, refused := NewProgressiveDecoderFromCodestream(whole); refused != nil && tol == Tolerant {
				// It does not take subsampled components.
				if err == nil || err.Error() != refused.Error() {
					t.Errorf("%s: NewProgressiveDecoderFromCodestream, tolerant: %v, want %v", name, err, refused)
				}
			} else if malformed("a progressive decoder fed every packet", progressiveAll(file)); tol == Strict {
				malformed("NewProgressiveDecoderFromCodestream", err)
			} else if err != nil {
				t.Errorf("%s: NewProgressiveDecoderFromCodestream, tolerant: %v", name, err)
			}
			// These describe the image that a tolerant decode returns.
			m, metaErr := DecodeMetadata(bytes.NewReader(file))
			c, _, configErr := image.DecodeConfig(bytes.NewReader(file))
			if metaErr != nil || m.Width != all.Width || m.Height != all.Height || m.NumComponents != len(all.Components) {
				t.Errorf("%s, default %d: DecodeMetadata: %+v, %v", name, tol, m, metaErr)
			}
			if img, _, err := image.Decode(bytes.NewReader(whole)); err == nil &&
				(configErr != nil || c.Width != all.Width || c.Height != all.Height || c.ColorModel != img.ColorModel()) {
				t.Errorf("%s, default %d: image.DecodeConfig: %+v, %v", name, tol, c, configErr)
			}
		}()
	}
}

// TestATileEndsAtAHeaderThatCannotBeRead puts each fault in the first, a middle
// and the last tile-part of a tile: of the first one where the tile-parts of a
// tile are together, and of the second where those of the tiles are interleaved.
func TestATileEndsAtAHeaderThatCannotBeRead(t *testing.T) {
	tried := 0
	for _, b := range lostBases(t) {
		for tile, b := range []lostBase{b, b.interleaved()} {
			t.Run(b.name, func(t *testing.T) {
				for _, f := range headerFaults {
					for k := 0; k < b.parts[0].count; k++ {
						// Every reader of every file took three minutes under the race detector,
						// which is given one case in thirteen: six of the seven faults, over
						// the bases and the places.
						if tried++; underRaceDetector && tried%13 != 1 {
							continue
						}
						name := fmt.Sprintf("%s in tile-part %d of tile %d", f.name, k, tile)
						checkLost(t, name, b, b.file(func(p tpPart, raw []byte) []byte {
							if p.tile == tile && p.index == k {
								return f.edit(p, raw)
							}
							return raw
						}), tile, k, f.nameless)
					}
				}
			})
		}
	}
}

// TestEveryLostHeaderIsListed has the tile-parts of two tiles that cannot be read
// one behind the other, and one behind a tile-part of another tile whose Psot is
// wrong. A search for the next tile-part whose header can be read went over the
// second, and the tile it is of was refused for the one behind it.
func TestEveryLostHeaderIsListed(t *testing.T) {
	b := lostBases(t)[0].interleaved()
	soc := headerFaults[0].edit
	decode := func(edit func(p tpPart, raw []byte) []byte) (*FloatImage, []error) {
		t.Helper()
		var rep Report
		img, err := DecodeFloatConfig(bytes.NewReader(b.file(edit)), &Config{Tolerance: Tolerant, Report: &rep})
		if err != nil {
			t.Fatal(err)
		}
		return img, rep.Tolerated
	}
	listed := func(name string, report []error, wants ...string) {
		t.Helper()
		if len(report) != len(wants) {
			t.Fatalf("%s: the report is %v, want %d entries", name, report, len(wants))
		}
		for i, want := range wants {
			if !strings.Contains(report[i].Error(), want) {
				t.Errorf("%s: entry %d is %q, want %q", name, i, report[i], want)
			}
		}
	}
	without := func(lost func(p tpPart) bool) *FloatImage {
		img, _ := decode(func(p tpPart, raw []byte) []byte {
			if lost(p) {
				return nil
			}
			return raw
		})
		return img
	}

	got, report := decode(func(p tpPart, raw []byte) []byte {
		if p.index == 1 && (p.tile == 1 || p.tile == 2) {
			return soc(p, raw)
		}
		return raw
	})
	listed("two in a row", report, "tile 1: the header of tile-part 1", "tile 2: the header of tile-part 1",
		"tile 1: 1 tile-part(s), from tile-part 2 on", "tile 2: 1 tile-part(s), from tile-part 2 on")
	requireSame(t, "two in a row", got, without(func(p tpPart) bool { return p.index >= 1 && (p.tile == 1 || p.tile == 2) }))

	// Tile 0 has all its packets, and keeps them.
	got, report = decode(func(p tpPart, raw []byte) []byte {
		if p.index == 1 && p.tile == 1 {
			return soc(p, raw)
		}
		if p.index == 1 && p.tile == 0 {
			raw = append([]byte{}, raw...)
			binary.BigEndian.PutUint32(raw[6:], uint32(len(raw)-1))
		}
		return raw
	})
	listed("behind a wrong Psot", report, "tile 0: tile-part 1 declares", "tile 1: the header of tile-part 1", "tile 1: 1 tile-part(s), from tile-part 2 on")
	requireSame(t, "behind a wrong Psot", got, without(func(p tpPart) bool { return p.index >= 1 && p.tile == 1 }))

	// Out of order in front of the header is a file out of order still.
	for _, tol := range []Tolerance{Strict, Tolerant} {
		swapped := b
		swapped.parts = append([]tpPart{}, b.parts...)
		swapped.parts[4], swapped.parts[8] = b.parts[8], b.parts[4] // the second and third of tile 0
		for name, edit := range map[string]func(p tpPart, raw []byte) []byte{
			"every header read": func(_ tpPart, raw []byte) []byte { return raw },
			"a header lost behind": func(p tpPart, raw []byte) []byte {
				if p.tile == 3 && p.index == 2 {
					return soc(p, raw)
				}
				return raw
			},
		} {
			_, err := DecodeConfig(bytes.NewReader(swapped.file(edit)), &Config{Tolerance: tol})
			want := "must appear in order"
			if tol == Strict && name != "every header read" {
				want = "the header of tile-part 2" // which is looked at before any tile is decoded
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("out of order, %s, tolerance %d: %v, want %q", name, tol, err, want)
			}
		}
	}

	// A tile that declares more than the file has is said to have what is there.
	short := b
	short.parts = nil
	for _, p := range b.parts {
		if p.count = 5; p.tile == 0 {
			short.parts = append(short.parts, p)
		}
	}
	var rep Report
	_, err := DecodeConfig(bytes.NewReader(short.file(func(p tpPart, raw []byte) []byte {
		if p.index == 1 {
			return soc(p, raw)
		}
		return raw
	})), &Config{Tolerance: Tolerant, Report: &rep})
	if err != nil {
		t.Fatal(err)
	}
	listed("5 declared", rep.Tolerated, "tile 0: the header of tile-part 1", "tile 0: 1 tile-part(s), from tile-part 2 on",
		"3 of the 4 tiles are not in the codestream (tile 1, 2, 3)", "it has 3 of 5 of tile 0")
}

// TestAnEOCInATilePartHeaderEndsNothing puts an EOC marker in the header of a
// tile-part (defect 221). It was taken for the end of the codestream, and every
// tile behind it for one that the file does not have. An EOC marker where a
// tile-part may begin is the end still, whatever follows it, and behind a header
// that cannot be read too.
func TestAnEOCInATilePartHeaderEndsNothing(t *testing.T) {
	com := []byte{0xFF, 0x64, 0, 5, 0, 1, 'x'}
	tried := 0
	for _, b := range lostBases(t) {
		for tile, b := range []lostBase{b, b.interleaved()} {
			t.Run(b.name, func(t *testing.T) {
				for name, ins := range map[string][]byte{"last": eocMarker, "in front of a COM": joined(eocMarker, com), "behind a COM": joined(com, eocMarker)} {
					for _, wrong := range []uint32{0, 1} { // what its Psot is short by
						for k := 0; k < b.parts[0].count; k++ {
							// One case in thirteen under the race detector, as above.
							if tried++; underRaceDetector && tried%13 != 1 {
								continue
							}
							at := fmt.Sprintf("an EOC %s in tile-part %d of tile %d, Psot short by %d", name, k, tile, wrong)
							checkLost(t, at, b, b.file(func(p tpPart, raw []byte) []byte {
								if p.tile != tile || p.index != k {
									return raw
								}
								out := putLast(p, raw, ins)
								binary.BigEndian.PutUint32(out[6:], uint32(len(out))-wrong)
								return out
							}), tile, k, false)
						}
					}
				}
			})
		}
	}

	// A second codestream behind the EOC marker of the first is no part of it. The
	// last tile-part of the first cannot be read: it has no SOD, and its Psot leads
	// to the marker, or to none, or over it.
	b := lostBases(t)[0]
	last := len(b.parts) - 1
	whole := b.file(func(_ tpPart, raw []byte) []byte { return raw })
	for name, psot := range map[string]func(n uint32) uint32{
		"right":    func(n uint32) uint32 { return n },
		"short":    func(n uint32) uint32 { return n - 1 },
		"over EOC": func(n uint32) uint32 { return n + 2 },
		"0":        func(uint32) uint32 { return 0 },
	} {
		ends := b.file(func(p tpPart, raw []byte) []byte {
			if p.tile != b.parts[last].tile || p.index != b.parts[last].index {
				return raw
			}
			out := append(append([]byte{}, raw[:12]...), com...)
			binary.BigEndian.PutUint32(out[6:], psot(uint32(len(out))))
			return out
		})
		var with, without Report
		got, err := DecodeFloatConfig(bytes.NewReader(joined(ends, whole)), &Config{Tolerance: Tolerant, Report: &with})
		want, wantErr := DecodeFloatConfig(bytes.NewReader(ends), &Config{Tolerance: Tolerant, Report: &without})
		if err != nil || wantErr != nil {
			t.Errorf("a Psot %s: %v, and %v without what follows EOC", name, err, wantErr)
			continue
		}
		requireSame(t, "a Psot "+name+", with a codestream behind EOC", got, want)
		if len(with.Tolerated) == 0 || len(with.Tolerated) != len(without.Tolerated) {
			t.Errorf("a Psot %s: the report is %v, and %v without what follows EOC", name, with.Tolerated, without.Tolerated)
		}
	}

	// Text in a COM segment of the lost header that reads as a tile-part of another
	// tile is none: its Psot leads nowhere. Text that reads as an EOC marker is none.
	b = b.interleaved()
	text := func(body ...byte) []byte { return append([]byte{0xFF, 0x64, 0, byte(4 + len(body)), 0, 0}, body...) }
	for name, seg := range map[string][]byte{
		"an SOT segment and SOD": text(0xFF, 0x90, 0, 10, 0, 1, 0, 0, 0, 32, 1, 3, 0xFF, 0x93, 1, 2, 3),
		"an EOC marker":          text(0xFF, 0xD9, 1, 2),
	} {
		checkLost(t, "a COM that holds "+name, b, b.file(func(p tpPart, raw []byte) []byte {
			if p.tile == 0 && p.index == 1 {
				return putLast(p, raw, joined(seg, []byte{0xFF, 0x4F}))
			}
			return raw
		}), 0, 1, false)
	}
}
