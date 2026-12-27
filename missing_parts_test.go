package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// withoutParts returns a codestream without the tile-parts drop says, with its
// EOC marker or without.
func withoutParts(cs []byte, parts []wireTilePart, eoc bool, drop func(p wireTilePart) bool) []byte {
	out := append([]byte(nil), cs[:parts[0].start]...)
	for _, p := range parts {
		if !drop(p) {
			out = append(out, cs[p.start:p.start+p.length]...)
		}
	}
	if eoc {
		out = append(out, 0xFF, 0xD9)
	}
	return out
}

// partFiles are files the oracles wrote in several tile-parts (testdata/README),
// and what a decode asks for that the tile-parts up to number k of a tile hold:
// a layer each in the first two, a resolution each in the others.
var partFiles = []struct {
	name string
	upTo func(k, parts int) *Config
}{
	{"tpl-plt-sop-tiles.j2k", func(k, _ int) *Config { return &Config{QualityLayers: k + 1} }},
	{"layers-tpl.j2k", func(k, _ int) *Config { return &Config{QualityLayers: k + 1} }},
	{"layers-tpr-RPCL.j2k", func(k, n int) *Config { return &Config{ReduceResolution: n - 1 - k} }},
	{"tpr-tiles.j2c", func(k, n int) *Config { return &Config{ReduceResolution: n - 1 - k} }},
}

// requireReport holds a report to one entry that wraps ErrTruncated and says
// what is not there, or to none.
func requireReport(t *testing.T, name string, r Report, says string) {
	t.Helper()
	if says == "" && len(r.Tolerated) == 0 {
		return
	}
	if says == "" || len(r.Tolerated) != 1 || !errors.Is(r.Tolerated[0], ErrTruncated) || !strings.Contains(r.Tolerated[0].Error(), says) {
		t.Errorf("%s: the report holds %v; want one that says %q", name, r.Tolerated, says)
	}
}

// TestAMissingTileIsAnError takes every tile-part of a tile out of a file, with
// its EOC marker there and not. Each decode refuses it, and a tolerant one
// returns the other tiles as they are and names the tile in its Report.
func TestAMissingTileIsAnError(t *testing.T) {
	for _, name := range []string{"tpl-plt-sop-tiles.j2k", "tpr-tiles.j2c"} {
		cs := readOracle(t, name)
		parts, _ := walkCodestream(t, cs)
		whole := planes(t, cs)
		for tile := 0; tile < 2; tile++ {
			for _, eoc := range []bool{true, false} {
				at := fmt.Sprintf("%s without tile %d, EOC %v", name, tile, eoc)
				lost := withoutParts(cs, parts, eoc, func(p wireTilePart) bool { return p.tile == tile })
				for _, e := range []areaEntry{areaImage, areaCost, areaFloat} {
					for _, cfg := range []*Config{nil, {ReduceResolution: 2}, {QualityLayers: 1}} {
						if _, err := e.decode(lost, cfg); !errors.Is(err, ErrTruncated) {
							t.Errorf("%s: %s with %+v: %v, want ErrTruncated", at, e.name, cfg, err)
						}
					}
				}
				var r Report
				got, err := DecodeFloatConfig(bytes.NewReader(lost), &Config{Tolerance: Tolerant, Report: &r})
				if err != nil {
					t.Errorf("%s, tolerant: %v", at, err)
					continue
				}
				requireReport(t, at, r, fmt.Sprintf("1 of the 2 tiles are not in the codestream (tile %d)", tile))
				// The tiles are 24 columns each, side by side.
				for i, v := range got.Components[0] {
					if x := i % got.Width; x/24 != tile && v != whole.Components[0][i] {
						t.Errorf("%s, tolerant: sample %d is %v, and %v in the whole file", at, i, v, whole.Components[0][i])
						break
					}
				}
			}
		}
	}
}

// TestATileWithNoSampleIsNotMissing decodes a made file of four tiles a column
// wide, of one component subsampled by two across. Its samples are in columns 0
// and 2 (ISO/IEC 15444-1 Equation B-12), so the tiles at 1 and 3 hold none, and
// it leaves them out. Without the one at 2 it is cut short.
func TestATileWithNoSampleIsNotMissing(t *testing.T) {
	s := baseHeader(4, 4)
	s.levels, s.data = 0, []byte{0} // one empty packet (B.10.3)
	cs := s.codestream()
	siz, _ := mainSegment(t, cs, codestream.SIZ)
	binary.BigEndian.PutUint32(cs[siz+4+18:], 1) // XTsiz
	binary.BigEndian.PutUint32(cs[siz+4+22:], 4) // YTsiz
	cs[siz+4+37] = 2                             // XRsiz
	parts, _ := walkCodestream(t, cs)
	part := cs[parts[0].start : parts[0].start+parts[0].length]
	file := func(tiles ...byte) []byte {
		out := append([]byte(nil), cs[:parts[0].start]...)
		for _, tile := range tiles {
			at := len(out)
			out = append(out, part...)
			out[at+5] = tile // the low byte of Isot
		}
		return append(out, 0xFF, 0xD9)
	}
	var r Report
	if _, err := DecodeFloatConfig(bytes.NewReader(file(0, 2)), &Config{Report: &r}); err != nil || len(r.Tolerated) != 0 {
		t.Errorf("with every tile that holds a sample: %v, and a report of %v", err, r.Tolerated)
	}
	if _, err := DecodeFloat(bytes.NewReader(file(0))); !errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "(tile 2)") {
		t.Errorf("without the tile at 2: %v, want ErrTruncated for tile 2 alone", err)
	}
}

// TestMissingTilePartsAreAnErrorWhereTheyAreNeeded takes the tile-parts after
// each one of a tile out of a file. With the EOC marker there a decode that
// needs one is refused, and one that does not returns what it returns of the
// whole file. Without the marker the file is one that stops early, and every
// decode of it returns an image. The Report lists what is not there each time.
func TestMissingTilePartsAreAnErrorWhereTheyAreNeeded(t *testing.T) {
	for _, f := range partFiles {
		cs := readOracle(t, f.name)
		parts, _ := walkCodestream(t, cs)
		n := parts[0].count
		for tile := 0; tile <= parts[len(parts)-1].tile; tile++ {
			for k := 0; k < n-1; k++ {
				says := fmt.Sprintf("(it has %d of %d of tile %d)", k+1, n, tile)
				drop := func(p wireTilePart) bool { return p.tile == tile && p.part > k }
				decode := func(file []byte, cfg Config) (*FloatImage, Report, error) {
					var r Report
					cfg.Report = &r
					img, err := DecodeFloatConfig(bytes.NewReader(file), &cfg)
					return img, r, err
				}
				held := *f.upTo(k, n)
				want, _, err := decode(cs, held)
				if err != nil {
					t.Fatal(err)
				}
				for _, eoc := range []bool{true, false} {
					at := fmt.Sprintf("%s, tile %d up to tile-part %d of %d, EOC %v", f.name, tile, k, n, eoc)
					lost := withoutParts(cs, parts, eoc, drop)

					got, r, err := decode(lost, held)
					if err != nil {
						t.Errorf("%s, asked for what is there: %v", at, err)
						continue
					}
					requireSame(t, at+", asked for what is there", got, want)
					requireReport(t, at+", asked for what is there", r, says)

					area := image.Rect(0, 0, 16, 16)
					for _, more := range []Config{{}, *f.upTo(k+1, n), {DecodeArea: &area}} {
						_, r, err := decode(lost, more)
						if eoc != errors.Is(err, ErrTruncated) || !eoc && err != nil {
							t.Errorf("%s, asked for more: %v; it is to be refused only with the EOC marker", at, err)
						}
						if !eoc {
							requireReport(t, at+", asked for more", r, says)
						}
					}
					if _, r, err = decode(lost, Config{Tolerance: Tolerant}); err != nil {
						t.Errorf("%s, tolerant: %v", at, err)
					}
					requireReport(t, at+", tolerant", r, says)

					// With no Report to list it in.
					if _, err := DecodeConfig(bytes.NewReader(lost), &held); err != nil {
						t.Errorf("%s: DecodeConfig asked for what is there: %v", at, err)
					}
				}
			}
		}
		if _, r, err := func() (*FloatImage, Report, error) {
			var r Report
			img, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Report: &r})
			return img, r, err
		}(); err != nil || len(r.Tolerated) != 0 {
			t.Errorf("%s whole: %v, and a report of %v", f.name, err, r.Tolerated)
		}
	}
}

// TestWhatFollowsAPacketSettlesWhatADecodeNeeds holds mayNeed to a walk of the
// packets in each order (ISO/IEC 15444-1 B.12.1): it may say no only where none
// from the first missing on is of a layer and a resolution the decode uses.
func TestWhatFollowsAPacketSettlesWhatADecodeNeeds(t *testing.T) {
	const layers, levels, precincts = 3, 2, 2
	type packet struct{ l, r, p int }
	orders := map[codestream.ProgressionOrder][]packet{}
	for i := 0; i < layers*(levels+1)*precincts; i++ {
		a, b, c := layers, levels+1, precincts
		orders[codestream.LRCP] = append(orders[codestream.LRCP], packet{i / (b * c), i / c % b, i % c})
		orders[codestream.RLCP] = append(orders[codestream.RLCP], packet{i / c % a, i / (a * c), i % c})
		orders[codestream.RPCL] = append(orders[codestream.RPCL], packet{i % a, i / (a * c), i / a % c})
		orders[codestream.PCRL] = append(orders[codestream.PCRL], packet{i % a, i / a % b, i / (a * b)})
		orders[codestream.CPRL] = append(orders[codestream.CPRL], packet{i % a, i / a % b, i / (a * b)})
	}
	no := map[codestream.ProgressionOrder]int{}
	for order, packets := range orders {
		h := &codestream.Header{}
		h.CodingStyle.ProgressionOrder = uint8(order)
		h.CodingStyle.NumLayers, h.CodingStyle.NumDecompositions = layers, levels
		for from := range packets {
			for reduce := 0; reduce <= levels; reduce++ {
				for limit := 0; limit <= layers; limit++ {
					needed := false
					for _, p := range packets[from:] {
						needed = needed || p.r <= levels-reduce && (limit == 0 || p.l < limit)
					}
					next := packetAt{packets[from].l, packets[from].r}
					may := mayNeed(h, next, reduce, limit)
					if needed && !may {
						t.Errorf("order %d from %+v, %d down, %d layers: a packet is needed, and mayNeed says none is", order, packets[from], reduce, limit)
					}
					if !may {
						no[order]++
					}
					h.ProgressionOrderChanges = []codestream.ProgressionOrderChange{{}}
					if !mayNeed(h, next, reduce, limit) {
						t.Errorf("order %d under a POC: mayNeed says no packet is needed", order)
					}
					h.ProgressionOrderChanges = nil
				}
			}
		}
	}
	for _, order := range []codestream.ProgressionOrder{codestream.LRCP, codestream.RLCP, codestream.RPCL} {
		if no[order] == 0 {
			t.Errorf("order %d: mayNeed never says that no packet is needed", order)
		}
	}
}

// TestATilePartsPrefixAskedForMoreThanItHoldsIsRefused cuts a file of a tile-part
// a resolution after each one but the last, closes it with an EOC marker, and asks
// for more than is there: a resolution up, the whole image, and an area of it. Each
// is refused by default. TestTilePartsPrefixIsLowResolution asks for what is there.
func TestATilePartsPrefixAskedForMoreThanItHoldsIsRefused(t *testing.T) {
	const numRes = 5
	opts := DefaultOptions()
	opts.Format, opts.Lossless, opts.HighThroughput = FormatJ2K, true, true
	opts.ProgressionOrder, opts.NumResolutions, opts.TilePartsPerResolution = RPCL, numRes, true
	var buf bytes.Buffer
	if err := Encode(&buf, tilePartTestImage(128, 128), opts); err != nil {
		t.Fatal(err)
	}
	cs := buf.Bytes()
	parts, _ := walkCodestream(t, cs)
	if len(parts) != numRes {
		t.Fatalf("%d tile-parts, want %d", len(parts), numRes)
	}
	area := image.Rect(0, 0, 32, 32)
	for k := 0; k < numRes-1; k++ {
		prefix := withoutParts(cs, parts, true, func(p wireTilePart) bool { return p.part > k })
		for _, cfg := range []*Config{{ReduceResolution: numRes - 2 - k}, nil, {DecodeArea: &area}} {
			if _, err := DecodeConfig(bytes.NewReader(prefix), cfg); !errors.Is(err, ErrTruncated) {
				t.Errorf("up to resolution %d, asked for more with %+v: %v, want ErrTruncated", k, cfg, err)
			}
		}
	}
}
