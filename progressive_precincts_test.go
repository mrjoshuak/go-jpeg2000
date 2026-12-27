package jpeg2000

import (
	"runtime"
	"runtime/debug"
	"testing"
)

// The files here are the oracles' own, written under the smallest precincts
// each will write. A precinct that small is where the cost of a precinct
// shows: an image of 64x64 has 1,408 of them.

// allocatedBy returns how many bytes f allocates.
func allocatedBy(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// allocatedSteadily returns how many bytes f allocates, as a figure that is the
// same on every run: what the call needs, starting from empty pools.
//
// allocatedBy counts what the runtime handed out, and for code that keeps
// scratch in a sync.Pool that depends on more than the code. A collection in the
// middle empties the pools and the buffers are made again, and a pool keeps its
// buffers for each processor, so how the goroutines were spread decides how many
// there are. So the collector is held off and there is one processor. A runaway
// is not collected either: run it under underHeapGuard.
func allocatedSteadily(f func()) uint64 {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	// A pool keeps what it holds through one collection and not two.
	runtime.GC()
	runtime.GC()
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	return allocatedBy(f)
}

// smallestPrecinctFixture is a file an oracle wrote under the smallest
// precincts it will write, with the image it was coded from. testdata/README
// has the commands.
type smallestPrecinctFixture struct {
	name      string
	w, h      int
	precincts int // by B.6
	sample    func(x, y int) int
}

var smallestPrecinctFixtures = []smallestPrecinctFixture{
	// OpenJPEG, 64x64 in four resolutions of 64, 32, 16 and 8 samples a side:
	// 2x2 precincts at the upper three and one sample at the lowest, so
	// 32^2 + 16^2 + 8^2 + 8^2.
	{"smallest-precincts.j2k", 64, 64, 1024 + 256 + 64 + 64, func(x, y int) int { return (x*2 + y) % 256 }},
	// OpenJPH, 32x32 in four resolutions with 2x2 precincts at each, which
	// is the smallest it writes: 16^2 + 8^2 + 4^2 + 2^2. HT, 4x4 code-blocks.
	{"smallest-precincts.j2c", 32, 32, 256 + 64 + 16 + 4, func(x, y int) int { return (x*7 + y*13 + (x*y)%11*17) % 256 }},
}

// holds compares a decode with the image the fixture was coded from.
func (f smallestPrecinctFixture) holds(t *testing.T, got *FloatImage) {
	t.Helper()
	if got.Width != f.w || got.Height != f.h || len(got.Components) != 1 {
		t.Fatalf("%s: decoded %dx%d in %d components; the source is %dx%d in one",
			f.name, got.Width, got.Height, len(got.Components), f.w, f.h)
	}
	bad := 0
	for y := 0; y < f.h; y++ {
		for x := 0; x < f.w; x++ {
			if int(got.Components[0][y*f.w+x]) != f.sample(x, y) {
				bad++
			}
		}
	}
	if bad != 0 {
		t.Errorf("%s: %d of %d samples differ from the image the file was losslessly coded from", f.name, bad, f.w*f.h)
	}
}

// fedEveryPacket returns a progressive decoder that has been given every
// packet of a codestream, after checking that there are as many as B.6 says
// the file has precincts (each fixture has one layer and one component).
func fedEveryPacket(t *testing.T, cs []byte, precincts int) *ProgressiveDecoder {
	t.Helper()
	packets, err := ExtractPackets(cs)
	if err != nil {
		t.Fatalf("ExtractPackets: %v", err)
	}
	if len(packets) != precincts {
		t.Fatalf("the codestream has %d packets; its precincts number %d (B.6)", len(packets), precincts)
	}
	pd, err := NewProgressiveDecoderFromCodestream(cs)
	if err != nil {
		t.Fatalf("NewProgressiveDecoderFromCodestream: %v", err)
	}
	for _, p := range packets {
		if err := pd.FeedPacket(p); err != nil {
			t.Fatalf("FeedPacket: %v", err)
		}
	}
	return pd
}

// TestProgressiveDecoderSetsUpAResolutionsPrecinctsOnce reconstructs the
// oracles' files with every packet fed, and holds the result to the source
// and the allocation to a ceiling.
//
// The decoder used to build the table of a whole resolution's precincts for
// each precinct it decoded. OpenJPEG's 64x64 file here has 1,024 precincts at
// its highest resolution, so that was 1,024 tables of 1,024: 2,079 MiB to
// reconstruct a 2,136-byte file, and 21 seconds for a 128x128 image. Built
// once for a resolution it is 3 MiB.
func TestProgressiveDecoderSetsUpAResolutionsPrecinctsOnce(t *testing.T) {
	const ceiling = (32 << 20) * allocBudgetScale
	for _, f := range smallestPrecinctFixtures {
		cs := readOracle(t, f.name)
		pd := fedEveryPacket(t, cs, f.precincts)
		var got *FloatImage
		var err error
		grew := allocatedBy(func() { got, err = pd.Reconstruct() })
		if err != nil {
			t.Errorf("%s: Reconstruct: %v", f.name, err)
			continue
		}
		f.holds(t, got)
		if grew > ceiling {
			t.Errorf("%s: reconstructing %d precincts allocated %d MiB, more than %d; a resolution's "+
				"precincts are to be set up once", f.name, f.precincts, grew>>20, uint64(ceiling)>>20)
		}
	}
}
