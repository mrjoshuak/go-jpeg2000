package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"strings"
	"testing"
)

// A decode sets up every precinct a tile's header describes before it reads a
// packet, about 1.6 KB each, and the header may declare a precinct for every
// 2x2 samples (B.6). The sample limit does not bound that. A header of 210
// bytes for a 4096x4096 image under the smallest precincts cost 10.5 GiB in
// every decode entry point when it was measured, where the same header with
// one precinct to a resolution cost 145 MiB.
//
// The precincts have a budget, maxDecodedPrecincts, and the tests here hold
// both halves of the rule it is applied by. A codestream with fewer bytes
// than its tiles have packets cannot be complete, since a packet is at least
// one byte (B.10.3), and is refused past the budget before anything is built.
// A complete codestream is decoded whatever its partition.

// TestAnIncompleteCodestreamIsHeldToThePrecinctBudget decodes a header with
// no packets behind it through every entry point. The image is 1280x1280 in
// six resolutions of 1280, 640, 320, 160, 80 and 40 samples a side, under the
// smallest precincts: 640^2, 320^2, 160^2, 80^2 and 40^2 of 2x2 samples at
// the upper five, and 40^2 of one sample at the lowest. That is 547,200
// (B.6), which is over the budget, in a codestream of about a hundred bytes.
//
// Each has to refuse it, saying what did it and by how much, and to have
// allocated next to nothing by then. Without the budget each allocates about
// 850 MiB here.
func TestAnIncompleteCodestreamIsHeldToThePrecinctBudget(t *testing.T) {
	const side, levels = 1280, 5
	const precincts = 640*640 + 320*320 + 160*160 + 80*80 + 40*40 + 40*40
	if precincts <= maxDecodedPrecincts {
		t.Fatalf("the image has %d precincts, which is within the budget of %d", precincts, maxDecodedPrecincts)
	}
	// Refusing is reading the headers and counting. The planes alone are
	// 6 MiB, so a ceiling below that shows nothing was allocated for them.
	const ceiling = (1 << 20) * allocBudgetScale

	area := image.Rect(8, 8, 24, 24)
	entries := []struct {
		name   string
		signed bool
		run    func(cs []byte) error
	}{
		{"Decode", false, func(cs []byte) error { _, err := Decode(bytes.NewReader(cs)); return err }},
		{"DecodeConfig-reduced", false, func(cs []byte) error {
			_, err := DecodeConfig(bytes.NewReader(cs), &Config{ReduceResolution: 2})
			return err
		}},
		{"DecodeConfig-area", false, func(cs []byte) error {
			_, err := DecodeConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
			return err
		}},
		{"DecodeFloat", false, func(cs []byte) error { _, err := DecodeFloat(bytes.NewReader(cs)); return err }},
		{"DecodeInt16", true, func(cs []byte) error { _, err := DecodeInt16(bytes.NewReader(cs)); return err }},
		{"ProgressiveDecoder", false, func(cs []byte) error {
			pd, err := NewProgressiveDecoderFromCodestream(cs)
			if err != nil {
				return fmt.Errorf("NewProgressiveDecoderFromCodestream: %w", err)
			}
			// An empty packet, the single zero bit, for the first precinct
			// of each resolution, which is what the decoder wants before it
			// reconstructs at full size.
			for r := 0; r <= levels; r++ {
				if err := pd.FeedPacket(Packet{Address: PacketAddress{Resolution: uint8(r)}, Data: []byte{0}}); err != nil {
					return fmt.Errorf("FeedPacket: %w", err)
				}
			}
			_, err = pd.Reconstruct()
			return err
		}},
	}
	// The two ways a tile-part with nothing in it still has data: Psot of 0,
	// which gives it the rest of the codestream, here the EOC marker, and a
	// Psot that counts one byte after SOD.
	forms := []struct {
		name string
		psot int64
		data []byte
	}{
		{"psot0", 0, nil},
		{"one-byte", psotExact, []byte{0}},
	}
	for _, e := range entries {
		for _, f := range forms {
			t.Run(e.name+"/"+f.name, func(t *testing.T) {
				spec := baseHeader(side, side)
				spec.levels, spec.precincts = levels, smallestPrecincts(levels)
				spec.signed, spec.psot, spec.data = e.signed, f.psot, f.data
				cs := spec.codestream()

				// Under a cap of its own: without the budget this is 850
				// MiB, and the guard ends the run at under a third of that.
				var err error
				var grew uint64
				underHeapGuard(t.Name(), 256<<20, func() { grew = allocatedBy(func() { err = e.run(cs) }) })
				if err == nil {
					t.Fatalf("a %d-byte codestream that declares %d precincts was decoded, allocating %d MiB; "+
						"it holds no packet and the budget is %d precincts", len(cs), precincts, grew>>20, maxDecodedPrecincts)
				}
				for _, want := range []string{"precinct partition", fmt.Sprint(precincts), fmt.Sprint(maxDecodedPrecincts)} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not say %q: %v", want, err)
					}
				}
				if grew > ceiling {
					t.Errorf("refusing a %d-byte codestream allocated %d KiB, more than the %d KiB that reading its headers may take",
						len(cs), grew>>10, uint64(ceiling)>>10)
				}
			})
		}
	}

	// What the refusal is not about. The same image with one precinct to a
	// resolution is decoded: it is the partition that is refused, and the
	// samples are within their own limit.
	t.Run("without-the-partition", func(t *testing.T) {
		spec := baseHeader(side, side)
		spec.psot = 0
		if _, err := Decode(bytes.NewReader(spec.codestream())); err != nil {
			t.Errorf("the same header with no precinct partition: %v", err)
		}
	})
	// A tile-part with no data at all sets up no precinct, so there is
	// nothing to hold to a budget: the tile is left as it was initialized.
	t.Run("no-data", func(t *testing.T) {
		spec := baseHeader(side, side)
		spec.precincts = smallestPrecincts(levels)
		var err error
		grew := allocatedBy(func() { _, err = Decode(bytes.NewReader(spec.codestream())) })
		if err != nil {
			t.Errorf("a tile-part that holds nothing: %v", err)
		}
		// 1280x1280 samples in the planes, the tile and the image.
		if grew > (64<<20)*allocBudgetScale {
			t.Errorf("a tile-part that holds nothing cost %d MiB; no precinct should have been set up for it", grew>>20)
		}
	})
	// A codestream cut short that stays within the budget is decoded as far
	// as it goes, which here is nowhere: 256x256 under the same partition is
	// 128^2 + 64^2 + 32^2 + 16^2 + 8^2 + 8^2 precincts, 21,888.
	t.Run("within-the-budget", func(t *testing.T) {
		spec := baseHeader(256, 256)
		spec.precincts, spec.psot = smallestPrecincts(levels), 0
		got, err := DecodeFloat(bytes.NewReader(spec.codestream()))
		if err != nil {
			t.Fatalf("256x256 under the smallest precincts, with no packets: %v", err)
		}
		// No coefficient arrived, so every sample is the level shift (G.1.2).
		for i, v := range got.Components[0] {
			if v != 128 {
				t.Fatalf("sample %d is %v; with no coefficients every sample is 128", i, v)
			}
		}
	})
}

// TestACompleteCodestreamIsNotHeldToThePrecinctBudget lowers the budget to
// eight precincts and decodes files an oracle wrote under the smallest
// precincts it will write. Each has hundreds of times the lowered budget and
// each is complete, a byte or more to a packet, so each is decoded, and to
// the image it was coded from.
//
// The progressive decoder is the exception the rule states: it is fed
// packets and holds no codestream to measure, so the budget alone applies to
// it, and under the lowered one it refuses the same file.
func TestACompleteCodestreamIsNotHeldToThePrecinctBudget(t *testing.T) {
	defer func(was uint64) { precinctBudget = was }(precinctBudget)
	precinctBudget = 8

	for _, f := range smallestPrecinctFixtures {
		cs := readOracle(t, f.name)
		if f.precincts <= int(precinctBudget) || len(cs) < f.precincts {
			t.Fatalf("%s: %d precincts in %d bytes; the test needs more precincts than the lowered budget "+
				"and a byte or more for each", f.name, f.precincts, len(cs))
		}
		got, err := DecodeFloat(bytes.NewReader(cs))
		if err != nil {
			t.Errorf("%s, complete, %d precincts in %d bytes, under a budget of %d: %v",
				f.name, f.precincts, len(cs), precinctBudget, err)
			continue
		}
		f.holds(t, got)
		if _, err := Decode(bytes.NewReader(cs)); err != nil {
			t.Errorf("Decode of %s under a budget of %d: %v", f.name, precinctBudget, err)
		}

		pd := fedEveryPacket(t, cs, f.precincts)
		_, err = pd.Reconstruct()
		if err == nil || !strings.Contains(err.Error(), fmt.Sprint(f.precincts)) {
			t.Errorf("%s through the progressive decoder under a budget of %d: %v; it has no codestream to "+
				"measure and should refuse the %d precincts", f.name, precinctBudget, err, f.precincts)
		}
	}
}
