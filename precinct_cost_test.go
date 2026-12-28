package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// A reader used to set up every precinct a tile's header describes before it
// read a packet, about 1.6 KB each, and a header may declare a precinct for
// every 2x2 samples (B.6). The sample limit does not bound that. A header of
// 210 bytes for a 4096x4096 image under the smallest precincts cost 10.5 GiB
// in every decode entry point when it was measured, where the same header
// with one precinct to a resolution cost 145 MiB.
//
// A precinct is now built when a packet that is not empty is read for it, and
// the tests here hold the readers to that from both sides: a header with no
// packets behind it sets up none, and a packet sets up its own precinct and
// not its neighbors.

// precinctCostEntries are the entry points that read packets, each run on a
// codestream written for it. signed says the entry point wants signed
// samples; packets, where it is set, feeds a progressive decoder in place of
// the codestream's own data.
var precinctCostEntries = []struct {
	name   string
	signed bool
	run    func(cs []byte, levels int, late *Packet) (image.Rectangle, []float32, error)
}{
	{"Decode", false, func(cs []byte, _ int, _ *Packet) (image.Rectangle, []float32, error) {
		img, err := Decode(bytes.NewReader(cs))
		if err != nil {
			return image.Rectangle{}, nil, err
		}
		return img.Bounds(), grays(img), nil
	}},
	{"DecodeConfig-reduced", false, func(cs []byte, _ int, _ *Packet) (image.Rectangle, []float32, error) {
		img, err := DecodeConfig(bytes.NewReader(cs), &Config{ReduceResolution: 2})
		if err != nil {
			return image.Rectangle{}, nil, err
		}
		return img.Bounds(), grays(img), nil
	}},
	{"DecodeConfig-area", false, func(cs []byte, _ int, _ *Packet) (image.Rectangle, []float32, error) {
		area := image.Rect(8, 8, 24, 24)
		img, err := DecodeConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
		if err != nil {
			return image.Rectangle{}, nil, err
		}
		return img.Bounds(), grays(img), nil
	}},
	{"DecodeFloat", false, func(cs []byte, _ int, _ *Packet) (image.Rectangle, []float32, error) {
		img, err := DecodeFloat(bytes.NewReader(cs))
		if err != nil {
			return image.Rectangle{}, nil, err
		}
		return image.Rect(0, 0, img.Width, img.Height), img.Components[0], nil
	}},
	{"DecodeInt16", true, func(cs []byte, _ int, _ *Packet) (image.Rectangle, []float32, error) {
		img, err := DecodeInt16(bytes.NewReader(cs))
		if err != nil {
			return image.Rectangle{}, nil, err
		}
		// A signed component has no level shift, so nothing decodes to 0;
		// reported as the 128 the others give, to keep one expectation.
		out := make([]float32, len(img.Components[0]))
		for i, v := range img.Components[0] {
			out[i] = float32(v) + 128
		}
		return image.Rect(0, 0, img.Width, img.Height), out, nil
	}},
	{"BuildPacketIndex", false, func(cs []byte, _ int, _ *Packet) (image.Rectangle, []float32, error) {
		_, err := BuildPacketIndex(cs)
		return image.Rectangle{}, nil, err
	}},
	{"ProgressiveDecoder", false, func(cs []byte, levels int, late *Packet) (image.Rectangle, []float32, error) {
		pd, err := NewProgressiveDecoderFromCodestream(cs)
		if err != nil {
			return image.Rectangle{}, nil, fmt.Errorf("NewProgressiveDecoderFromCodestream: %w", err)
		}
		// An empty packet, the single zero bit, for the first precinct of
		// each resolution, which is what the decoder wants before it
		// reconstructs at full size; and the late packet where there is one.
		for r := 0; r <= levels; r++ {
			if err := pd.FeedPacket(Packet{Address: PacketAddress{Resolution: uint8(r)}, Data: []byte{0}}); err != nil {
				return image.Rectangle{}, nil, fmt.Errorf("FeedPacket: %w", err)
			}
		}
		if late != nil {
			if err := pd.FeedPacket(*late); err != nil {
				return image.Rectangle{}, nil, fmt.Errorf("FeedPacket: %w", err)
			}
		}
		img, err := pd.Reconstruct()
		if err != nil {
			return image.Rectangle{}, nil, err
		}
		return image.Rect(0, 0, img.Width, img.Height), img.Components[0], nil
	}},
}

// grays returns an image's samples as its gray values.
func grays(img image.Image) []float32 {
	b := img.Bounds()
	out := make([]float32, 0, b.Dx()*b.Dy())
	if g, ok := img.(*image.Gray); ok {
		for _, v := range g.Pix {
			out = append(out, float32(v))
		}
		return out
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, _, _, _ := img.At(x, y).RGBA()
			out = append(out, float32(r>>8))
		}
	}
	return out
}

// The image of both tests: 512x512 in six resolutions of 512, 256, 128,
// 64, 32 and 16 samples a side, under the smallest precincts. That is
// 256^2, 128^2, 64^2, 32^2 and 16^2 precincts of 2x2 samples at the upper
// five and 16^2 of one sample at the lowest (B.6), 87,552. The highest has
// 65,536, the most a packet's address tells apart. Every reader used to set
// them all up, for about 136 MiB.
const (
	precinctCostSide   = 512
	precinctCostLevels = 5
	// The ceiling for each entry point. The planes of a 512x512 image
	// are 3 MiB in Decode and 5 in DecodeFloat, and the index of 22,017
	// packets in the second test is 4.
	precinctCostCeiling = (16 << 20) * allocBudgetScale
	// Where the heap guard ends the run: see heapguard_test.go.
	precinctCostGuard = 256 << 20
)

// TestAHeaderWithNoPacketsSetsUpNoPrecinct reads a header with nothing behind
// it through every entry point that reads packets. Each has to return what
// the header describes with no coefficients, which is an image of the level
// shift (G.1.2: 128 for an unsigned 8-bit component), and to have allocated
// no more than its planes account for.
func TestAHeaderWithNoPacketsSetsUpNoPrecinct(t *testing.T) {
	// A tile-part with nothing in it, two ways: a Psot of 0, which gives it
	// all the data until the EOC marker (A.4.2), here none, and a Psot that
	// counts one byte after SOD, which is one empty packet.
	forms := []struct {
		name string
		psot int64
		data []byte
	}{
		{"psot0", 0, nil},
		{"one-byte", psotExact, []byte{0}},
	}
	for _, e := range precinctCostEntries {
		for _, f := range forms {
			t.Run(e.name+"/"+f.name, func(t *testing.T) {
				spec := baseHeader(precinctCostSide, precinctCostSide)
				spec.levels, spec.precincts = precinctCostLevels, smallestPrecincts(precinctCostLevels)
				spec.signed, spec.psot, spec.data = e.signed, f.psot, f.data
				cs := spec.codestream()

				var err error
				var grew uint64
				var samples []float32
				underHeapGuard(t.Name(), precinctCostGuard, func() {
					grew = allocatedBy(func() { _, samples, err = e.run(cs, precinctCostLevels, nil) })
				})
				if err != nil {
					t.Fatalf("a %d-byte codestream with no packets: %v", len(cs), err)
				}
				for i, v := range samples {
					if v != 128 {
						t.Fatalf("sample %d is %v; with no coefficients every sample is the level shift, 128", i, v)
					}
				}
				if grew > precinctCostCeiling {
					t.Errorf("a %d-byte codestream with no packets cost %d MiB; its planes account for less than %d, "+
						"and the 87,552 precincts its header describes for 136", len(cs), grew>>20, uint64(precinctCostCeiling)>>20)
				}
			})
		}
	}
}

// TestAPacketSetsUpItsOwnPrecinctAndNoOther reads the same header with one
// packet behind it that is not empty, for the first precinct of the highest
// resolution, which has 65,536 precincts. In LRCP that packet is the
// 22,017th: every precinct of the five resolutions below comes first, 256
// + 256 + 1,024 + 4,096 + 16,384 of them, and each is given the one byte
// of an empty packet. The packet itself is a byte that says it is not empty
// and that nothing is included (B.10.3, B.10.4).
//
// One precinct is named, and a reader that built its resolution's precincts
// with it would allocate 104 MiB here. The answer is still an image of the
// level shift: the packet names no code-block.
func TestAPacketSetsUpItsOwnPrecinctAndNoOther(t *testing.T) {
	const before = 16*16 + 16*16 + 32*32 + 64*64 + 128*128
	data := append(make([]byte, before), 0x80)
	// The progressive decoder is fed its packets, and is given this one for
	// the eighth precinct of the highest resolution beside the empty ones it
	// is given for the first of each.
	late := &Packet{Address: PacketAddress{Resolution: precinctCostLevels, Precinct: 7}, Data: []byte{0x80}}
	for _, e := range precinctCostEntries {
		t.Run(e.name, func(t *testing.T) {
			spec := baseHeader(precinctCostSide, precinctCostSide)
			spec.levels, spec.precincts = precinctCostLevels, smallestPrecincts(precinctCostLevels)
			spec.signed, spec.psot, spec.data = e.signed, psotExact, data
			cs := spec.codestream()

			var err error
			var grew uint64
			var samples []float32
			underHeapGuard(t.Name(), precinctCostGuard, func() {
				grew = allocatedBy(func() { _, samples, err = e.run(cs, precinctCostLevels, late) })
			})
			if err != nil {
				t.Fatalf("a codestream of %d empty packets and one that names a precinct: %v", before, err)
			}
			for i, v := range samples {
				if v != 128 {
					t.Fatalf("sample %d is %v; no code-block is included, so every sample is the level shift, 128", i, v)
				}
			}
			if grew > precinctCostCeiling {
				t.Errorf("one packet for one precinct of 65,536 cost %d MiB; the planes and the packets read account for less than %d",
					grew>>20, uint64(precinctCostCeiling)>>20)
			}
		})
	}
	// The packet is where the test says it is: the index has it as the
	// first packet of the highest resolution, one byte long, after 22,016
	// others of one byte.
	t.Run("the packet is the one meant", func(t *testing.T) {
		spec := baseHeader(precinctCostSide, precinctCostSide)
		spec.levels, spec.precincts = precinctCostLevels, smallestPrecincts(precinctCostLevels)
		spec.psot, spec.data = psotExact, data
		idx, err := BuildPacketIndex(spec.codestream())
		if err != nil {
			t.Fatal(err)
		}
		if idx.Len() != 87552 {
			t.Errorf("the index counts %d packets; the header describes 87,552", idx.Len())
		}
		held := idx.PacketsForRegion(0, 0, precinctCostSide, precinctCostSide, -1)
		if len(held) != before+1 {
			t.Fatalf("the index holds %d packets; the codestream has %d", len(held), before+1)
		}
		if last := held[len(held)-1]; last != (PacketAddress{Resolution: precinctCostLevels}) {
			t.Errorf("the last packet held is %+v, not the first precinct of the highest resolution", last)
		}
	})
}

// What a reader still sets up from a header is the tile: every resolution of
// every component of each tile that has data, whether or not a packet comes
// for it. Those have a budget, maxDecodedResolutions, applied by the rule
// the precincts' budget was: a codestream with fewer bytes than its tiles
// have packets cannot be complete, since a packet is at least one byte
// (B.10.3), and is refused past the budget before anything is built; a
// complete codestream is read whatever it declares.

// manyResolutions is a header that gives 2,049 tiles of one sample 256
// components each, in one resolution: 524,544 resolutions of components, each
// with one precinct and so one packet. A packet's address tells no more
// components apart.
// perTile is the data each tile-part holds.
func manyResolutions(perTile []byte) headerSpec {
	s := baseHeader(2049, 1)
	s.xtsiz, s.ytsiz, s.tiles = 1, 1, 2049
	s.comps, s.levels = 256, 0
	s.psot, s.data = psotExact, perTile
	return s
}

const manyResolutionsCount = 2049 * 256

// TestAnIncompleteCodestreamIsHeldToTheResolutionBudget gives each of the
// 2,049 tiles one byte, which is one packet of the 256 the tile has. The
// codestream is 32 KB and its header describes 524,544 packets, so it cannot
// be complete, and it is over the budget of 2^19. Each entry point has to
// refuse it, saying what did it and by how much, and to have allocated next
// to nothing by then. Without the budget DecodeFloat allocates 166 MiB here,
// DecodeInt16 161, the progressive decoder 102 and the packet index 59;
// Decode and DecodeConfig refuse the component count, which an image.Image
// cannot hold, and here the budget's refusal comes before that one.
func TestAnIncompleteCodestreamIsHeldToTheResolutionBudget(t *testing.T) {
	if manyResolutionsCount <= maxDecodedResolutions {
		t.Fatalf("the header has %d resolutions of components, which is within the budget of %d", manyResolutionsCount, maxDecodedResolutions)
	}
	// The index counts tiles as it opens them, so it has opened the 2,048 that
	// are within the budget by the time the last passes it: 59 MiB of partitions, which
	// is what the budget comes to there.
	const ceiling, indexCeiling = (4 << 20) * allocBudgetScale, (72 << 20) * allocBudgetScale
	entries := []struct {
		name   string
		signed bool
		run    func(cs []byte) error
	}{
		{"Decode", false, func(cs []byte) error { _, err := Decode(bytes.NewReader(cs)); return err }},
		{"DecodeConfig-reduced", false, func(cs []byte) error {
			_, err := DecodeConfig(bytes.NewReader(cs), &Config{ReduceResolution: 0, QualityLayers: 1})
			return err
		}},
		{"DecodeFloat", false, func(cs []byte) error { _, err := DecodeFloat(bytes.NewReader(cs)); return err }},
		{"DecodeInt16", true, func(cs []byte) error { _, err := DecodeInt16(bytes.NewReader(cs)); return err }},
		{"BuildPacketIndex", false, func(cs []byte) error { _, err := BuildPacketIndex(cs); return err }},
		{"ProgressiveDecoder", false, func(cs []byte) error {
			// Fed its packets and holding no codestream: one empty packet
			// for each tile.
			h, err := parseMainHeader(cs)
			if err != nil {
				return fmt.Errorf("parseMainHeader: %w", err)
			}
			pd, err := NewProgressiveDecoder(h)
			if err != nil {
				return fmt.Errorf("NewProgressiveDecoder: %w", err)
			}
			for tile := 0; tile < 2049; tile++ {
				if err := pd.FeedPacket(Packet{Address: PacketAddress{Tile: uint16(tile)}, Data: []byte{0}}); err != nil {
					return fmt.Errorf("FeedPacket: %w", err)
				}
			}
			_, err = pd.Reconstruct()
			return err
		}},
	}
	for _, e := range entries {
		t.Run(e.name, func(t *testing.T) {
			spec := manyResolutions([]byte{0})
			spec.signed = e.signed
			cs := spec.codestream()
			var err error
			var grew uint64
			underHeapGuard(t.Name(), precinctCostGuard, func() { grew = allocatedBy(func() { err = e.run(cs) }) })
			if err == nil {
				t.Fatalf("a %d-byte codestream whose tiles have %d resolutions of components was read, allocating %d MiB; "+
					"it holds 2,049 packets and the budget is %d", len(cs), manyResolutionsCount, grew>>20, maxDecodedResolutions)
			}
			for _, want := range []string{"resolutions of components", fmt.Sprint(manyResolutionsCount), fmt.Sprint(maxDecodedResolutions)} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not say %q: %v", want, err)
				}
			}
			limit := uint64(ceiling)
			if e.name == "BuildPacketIndex" {
				limit = indexCeiling
			}
			if grew > limit {
				t.Errorf("refusing a %d-byte codestream allocated %d KiB, more than the %d KiB it may take", len(cs), grew>>10, limit>>10)
			}
		})
	}
}

// TestTheResolutionBudgetIsPassedAtTheSameTile gives the first 1,024 tiles a
// second resolution. The count stops at the tile that passes the budget, and with the tiles
// in the order of a map it said another number of them, resolutions and packets
// from one run to the next.
func TestTheResolutionBudgetIsPassedAtTheSameTile(t *testing.T) {
	// Tiles of 2x2, since one of a single sample has nothing at a second resolution.
	s := baseHeader(2*2049, 2)
	s.xtsiz, s.ytsiz, s.tiles = 2, 2, 2049
	s.comps, s.levels = 256, 0
	s.psot, s.data = psotExact, []byte{0}
	cs := s.codestream()
	main := parseHeader(t, cs)
	more := *main
	more.CodingStyle.NumDecompositions = 1
	first := ""
	for i := 0; i < 10; i++ {
		d := &decoder{codestream: cs, header: main, tileParts: map[int][][2]int{}, tileHeaders: map[int]*codestream.Header{}}
		for tile := 0; tile < 2049; tile++ {
			d.tileParts[tile] = [][2]int{{0, 1}}
			if tile < 1024 {
				d.tileHeaders[tile] = &more
			}
		}
		err := d.checkResolutions()
		if err == nil {
			t.Fatal("not refused")
		}
		if first == "" {
			first = err.Error()
		}
		if err.Error() != first {
			t.Fatalf("run %d: %v\n  the first: %s", i, err, first)
		}
	}
	// 256 components of two resolutions in 1,024 tiles are 2^19, and the next tile passes it.
	if want := "the 1025 tile(s) counted"; !strings.Contains(first, want) {
		t.Errorf("%s: want %q", first, want)
	}
}

// TestACompleteCodestreamIsNotHeldToTheResolutionBudget gives each tile all
// its packets, 256 of one empty byte: a byte for each packet the header
// describes, so the codestream may be complete, and is read though it has
// the same 524,544 resolutions of components. With no coefficients every
// sample is the level shift (G.1.2).
//
// The progressive decoder is the exception the rule states: it is fed
// packets and holds no codestream to measure, so the budget alone applies to
// it; the test above has it refuse.
func TestACompleteCodestreamIsNotHeldToTheResolutionBudget(t *testing.T) {
	cs := manyResolutions(make([]byte, 256)).codestream()
	if len(cs) < manyResolutionsCount {
		t.Fatalf("the codestream is %d bytes and describes %d packets; it was built to hold a byte for each", len(cs), manyResolutionsCount)
	}
	img, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		t.Fatalf("DecodeFloat of a codestream with a byte for each of its %d packets: %v", manyResolutionsCount, err)
	}
	if img.Width != 2049 || img.Height != 1 || len(img.Components) != 256 {
		t.Fatalf("decoded to %dx%d in %d components", img.Width, img.Height, len(img.Components))
	}
	for c, plane := range img.Components {
		for i, v := range plane {
			if v != 128 {
				t.Fatalf("component %d sample %d is %v; with no coefficients every sample is 128", c, i, v)
			}
		}
	}
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatalf("BuildPacketIndex of the same codestream: %v", err)
	}
	if idx.Len() != manyResolutionsCount {
		t.Errorf("the index counts %d packets; the header describes %d", idx.Len(), manyResolutionsCount)
	}
}

// TestTheSmallestPrecinctsDecodeToTheirSource decodes the files the oracles
// wrote under the smallest precincts they will write, and holds each to the
// image it was coded from (testdata/README has the commands and the
// controls). In these every band above the lowest resolution is one
// code-block to a precinct, 1,344 precincts of OpenJPEG's file and 336 of
// OpenJPH's, which is the band whose tag trees are a node each and are kept
// in the band.
func TestTheSmallestPrecinctsDecodeToTheirSource(t *testing.T) {
	for _, f := range smallestPrecinctFixtures {
		cs := readOracle(t, f.name)
		got, err := DecodeFloat(bytes.NewReader(cs))
		if err != nil {
			t.Errorf("%s: %v", f.name, err)
			continue
		}
		f.holds(t, got)
		if _, err := Decode(bytes.NewReader(cs)); err != nil {
			t.Errorf("Decode of %s: %v", f.name, err)
		}
	}
}
