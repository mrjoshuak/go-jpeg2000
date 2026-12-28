package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/testfuse"
)

// A header is a few dozen bytes of the file's choosing, and every field in it
// sizes something a reader builds. Two of the products went unbounded for
// months because each was found by thinking of that one product: the packets
// an index records (defect 56) and the precincts a decode sets up (defect
// 57). This file is the same question asked of every field: a header with
// nothing behind it, each field pushed to the largest value the header checks
// admit, alone and in the pairs that multiply, through every entry point.
//
// What is held is the cost, not the answer. An entry point may refuse a
// header or decode it to an image of nothing; it may not panic, and it may
// not allocate or take more than what the header declares accounts for. The
// allowance is what a decode needs by right: a fixed amount, so many bytes
// for each sample of the planes it returns where those are within the sample
// limit, and so many for each resolution of a component of a tile it opens,
// which a reader sets up with the tile. The limits that make it finite are
// maxDecodedSamples and maxDecodedResolutions, and a header that costs more
// than it has found another thing that needs one. ExtractPackets returns a
// Packet for every packet the headers describe, so it is allowed one more
// thing, 32 bytes for each of those, up to the 2^22 past which it refuses a
// codestream that cannot be complete.
//
// The allowance used to have a term for each precinct a header describes,
// because every reader built them all, and a budget of precincts to make
// that term finite. A reader builds a precinct when a packet names it, and a
// header with nothing behind it is allowed its samples and its tiles'
// resolutions and no more. The precinct term had been covering the
// resolutions without saying so: with it gone and nothing in its place, the
// 16,384 components below passed in an ordinary build, inside the fixed
// amount, and failed under the race detector.

// An extreme is one header.
type extreme struct {
	name string
	spec headerSpec
	// heavy marks a header that costs gigabytes by right, because it
	// declares as much as the limits allow. It runs only when
	// J2K_HEADER_EXTREMES is "all".
	heavy bool
	// only, where it is set, names the entry points the header is run
	// through.
	only []string
	// reduce, where it is not 0, is the reduction the reduced decode of this
	// header is made at, in place of the entry point's own.
	reduce int
}

// The allowance. A plain header costs Decode about 10 bytes a sample,
// DecodeFloat 20 and the progressive decoder 12; 64 leaves room for the
// 64-bit planes of a deep component. A resolution of a tile's component
// costs from 74 to 320 bytes to set up, as measured for defect 65, and that
// term goes when 65 is closed: a tile's components set up as their packets
// arrive cost a header with nothing behind it nothing.
const (
	extremeFixed         = 16 << 20
	extremePerSample     = 64
	extremePerResolution = 320
	// A Packet is an address and a slice, 32 bytes where a pointer is 64
	// bits.
	extremePerPacket = 40
	extremeTime      = 20 * time.Second
	// extremeGuard is where the heap guard stops a header that is not
	// marked heavy. The most any of them allocates by right is 145 MiB in
	// all, the reduced decode of an image one column past the sample limit,
	// and a few times that under the race detector, where what the heap
	// holds at one time still stays under the guard. It is a flat figure and
	// not a multiple of the allowance, because several of these headers
	// declare the whole sample limit and are here to be refused; their
	// allowance is what a decode of that many samples would be let have,
	// sixteen gigabytes.
	extremeGuard = 1 << 30
)

// declares returns what a header declares, by its own arithmetic and not this
// package's: the samples of the planes a decode at the given reduction
// returns, and the precincts of the tiles it opens. A decode returns every
// component on the reference grid, so a plane is the image's size whatever
// the component's subsampling (A.5.1), and it is those planes the sample
// limit counts. Samples are 0 where they pass the limit, since such a header
// is refused. The precincts are those of a tile at the origin (B.6), and an
// upper bound for one that is not: a grid that does not begin on a precinct
// boundary has at most one more precinct each way.
func (s headerSpec) declares(reduce int) (samples, precincts uint64) {
	cdiv := func(a, b uint64) uint64 { return (a + b - 1) / b }
	if s.xosiz >= s.xsiz || s.yosiz >= s.ysiz || s.xsiz >= 1<<31 || s.ysiz >= 1<<31 {
		return 0, 0
	}
	w, h := uint64(s.xsiz-s.xosiz), uint64(s.ysiz-s.yosiz)
	if n := cdiv(w, 1<<reduce) * cdiv(h, 1<<reduce) * uint64(s.comps); n <= maxDecodedSamples {
		samples = n
	}
	tw, th := min(uint64(s.xtsiz), w), min(uint64(s.ytsiz), h)
	more := uint64(0)
	if s.xosiz != 0 || s.yosiz != 0 || s.tiles > 1 {
		more = 1
	}
	for c := 0; c < s.comps; c++ {
		rx, ry := uint64(1), uint64(1)
		if s.sub != nil {
			x, y := s.sub(c)
			rx, ry = uint64(x), uint64(y)
		}
		for r := 0; r <= s.levels; r++ {
			px, py := uint64(15), uint64(15)
			if r < len(s.precincts) {
				px, py = uint64(s.precincts[r]&15), uint64(s.precincts[r]>>4)
			}
			down := uint64(1) << (s.levels - r)
			rw, rh := cdiv(cdiv(tw, rx), down), cdiv(cdiv(th, ry), down)
			precincts += (cdiv(rw, 1<<px) + more) * (cdiv(rh, 1<<py) + more) * uint64(s.tiles)
		}
	}
	return samples, precincts
}

// wholeGrid returns the header with a tile-part for every tile it declares, or
// as it is where its grid is not one that SIZ allows.
func (s headerSpec) wholeGrid() headerSpec {
	if s.xtosiz > s.xosiz || s.ytosiz > s.yosiz || s.xosiz >= s.xsiz || s.yosiz >= s.ysiz {
		return s
	}
	across := (uint64(s.xsiz-s.xtosiz) + uint64(s.xtsiz) - 1) / uint64(s.xtsiz)
	down := (uint64(s.ysiz-s.ytosiz) + uint64(s.ytsiz) - 1) / uint64(s.ytsiz)
	if n := across * down; n <= codestream.MaxTiles {
		s.tiles = int(n)
	}
	return s
}

// resolutions returns how many resolutions of tile-components a header
// declares for the tiles its codestream opens: each component of each has
// one more than its decomposition levels (B.5). It is 0 where they pass
// maxDecodedResolutions, as the samples are 0 past the sample limit: the
// codestreams here hold a few bytes, fewer than their packets, so such a
// header is refused and is allowed nothing for what it is not let set up.
func (s headerSpec) resolutions() uint64 {
	n := uint64(max(s.tiles, 1)) * uint64(s.comps) * uint64(s.levels+1)
	if n > maxDecodedResolutions {
		return 0
	}
	return n
}

// extremes returns the headers. Each starts from baseHeader at 512x512, with
// a tile-part that holds one byte, an empty packet, so that a reader sets
// the tile up and begins its walk, and says what it pushes. A tile-part with
// no byte at all is not opened by a decode.
func extremes() []extreme {
	const top = 1<<31 - 1 // the largest coordinate SIZ is allowed here
	var out []extreme
	add := func(name string, heavy bool, change func(s *headerSpec)) {
		s := baseHeader(512, 512)
		s.psot, s.data = psotExact, []byte{0}
		change(&s)
		out = append(out, extreme{name: name, spec: s, heavy: heavy})
	}
	size := func(s *headerSpec, w, h uint32) { s.xsiz, s.ysiz, s.xtsiz, s.ytsiz = w, h, w, h }

	// ---- one field at a time ----------------------------------------------
	add("plain", false, func(s *headerSpec) {})
	add("the largest image", false, func(s *headerSpec) { size(s, top, top) })
	// The same with one byte that says its packet is not empty and holds
	// nothing. Every decode refuses it for its samples. The index has no
	// sample limit and builds the precinct the byte names, the one precinct
	// of the lowest resolution, 512x512 code-blocks of it. While a precinct
	// was built with a state for every code-block that was 24 MiB for a
	// byte, which was defect 59; a code-block has a state when a packet
	// header includes it now, and this one includes none.
	add("the largest image, one byte that names a precinct", false, func(s *headerSpec) {
		size(s, top, top)
		s.data = []byte{0x80}
	})
	add("the sample limit exactly", true, func(s *headerSpec) { size(s, 16384, 16384) })
	add("one column past the sample limit", false, func(s *headerSpec) { size(s, 16385, 16384) })
	add("one row", false, func(s *headerSpec) { size(s, 1<<20, 1) })
	add("one column", false, func(s *headerSpec) { size(s, 1, 1<<20) })
	add("an image at the top of the grid", false, func(s *headerSpec) {
		s.xsiz, s.ysiz, s.xtsiz, s.ytsiz = top, top, top, top
		s.xosiz, s.yosiz, s.xtosiz, s.ytosiz = top-512, top-512, top-512, top-512
	})
	add("an image offset past the image", false, func(s *headerSpec) { s.xosiz, s.yosiz = 1<<32-1, 1<<32-1 })
	add("a size of 2^32-1", false, func(s *headerSpec) { size(s, 1<<32-1, 1<<32-1) })
	add("a tile size of 2^32-1", false, func(s *headerSpec) { s.xtsiz, s.ytsiz = 1<<32-1, 1<<32-1 })
	add("a tile offset of 2^32-1", false, func(s *headerSpec) { s.xtosiz, s.ytosiz = 1<<32-1, 1<<32-1 })
	add("tiles of one sample", false, func(s *headerSpec) { s.xtsiz, s.ytsiz = 1, 1 })
	add("65,025 tiles declared and one present", false, func(s *headerSpec) { size(s, 255, 255); s.xtsiz, s.ytsiz = 1, 1 })
	// Each component costs about 700 bytes whatever it holds, 11 MiB a
	// decode. Under the race detector it is 20 KB and 335 MiB: sync.Pool
	// drops at random what is put back there, and the wavelet's pool makes a
	// scratch buffer of 16 KB anew about once a component. These two are run
	// through the entry points that differ.
	add("16,384 components", false, func(s *headerSpec) { size(s, 1, 1); s.comps = 16384 })
	out[len(out)-1].only = []string{"Decode", "DecodeFloat", "DecodeMetadata", "BuildPacketIndex", "ExtractPackets", "ProgressiveDecoder"}
	add("38 bits", false, func(s *headerSpec) { s.depth = 38 })
	add("signed 16 bits", false, func(s *headerSpec) { s.depth, s.signed = 16, true })
	add("two of three components subsampled by 255", false, func(s *headerSpec) {
		s.comps = 3
		s.sub = func(c int) (uint8, uint8) {
			if c == 0 {
				return 1, 1
			}
			return 255, 255
		}
	})
	add("33 resolutions", false, func(s *headerSpec) { s.levels = 32 })
	add("65,535 layers", false, func(s *headerSpec) { s.layers = 65535 })
	add("4x4 code-blocks", false, func(s *headerSpec) { s.xcb, s.ycb = 2, 2 })
	add("1024x4 code-blocks", false, func(s *headerSpec) { s.xcb, s.ycb = 10, 2 })
	add("every code-block style", false, func(s *headerSpec) { s.style = 0x3F })
	add("the HT block coder", false, func(s *headerSpec) { s.style = 0x40 })
	add("7 guard bits and exponents of 31", false, func(s *headerSpec) { s.guard, s.exponent = 7, 31 })
	add("the 9-7 with exponents of 31", false, func(s *headerSpec) { s.lossy, s.guard, s.exponent = true, 7, 31 })
	add("the component transform on one component", false, func(s *headerSpec) { s.mct = 1 })
	add("CPRL", false, func(s *headerSpec) { s.order = 4 })
	add("the smallest precincts", false, func(s *headerSpec) {
		size(s, 256, 256)
		s.precincts = smallestPrecincts(5)
	})

	// ---- the pairs that multiply ------------------------------------------
	// Dimensions with each.
	add("1280x1280 under the smallest precincts", false, func(s *headerSpec) {
		size(s, 1280, 1280)
		s.precincts = smallestPrecincts(5)
	})
	// 2^28 samples in 89 million precincts. It is decoded, to an image of
	// nothing, and costs what the same image costs with no partition.
	add("the sample limit under the smallest precincts", true, func(s *headerSpec) {
		size(s, 16384, 16384)
		s.precincts = smallestPrecincts(5)
	})
	add("1024x1024 under the smallest precincts", false, func(s *headerSpec) { size(s, 1024, 1024); s.precincts = smallestPrecincts(5) })
	add("the sample limit in 4x4 code-blocks", true, func(s *headerSpec) {
		size(s, 16384, 16384)
		s.xcb, s.ycb = 2, 2
	})
	// Through the entry points whose planes the sample limit counts in full.
	// The others are below.
	out[len(out)-1].only = []string{"Decode", "DecodeConfig-area", "DecodeFloat", "DecodeInt16", "DecodeMetadata", "ProgressiveDecoder"}
	// Defect 59, as it was. A code-block had its state set up with its
	// precinct, 96 bytes each with its share of the two tag trees where a
	// pointer is 64 bits, and 4x4 samples is the smallest there is. At full
	// resolution the sample limit bounded them with the samples. It did not
	// where the decode is of a reduced resolution, whose planes at a
	// reduction of four are a 256th of the image while the code-blocks set
	// up were the whole image's; nor in the packet index, which has no
	// sample limit, because a large image is what an index is for.
	//
	// A precinct is built when a packet names it, so these three, which have
	// no packet, set up nothing.
	small4x4 := func(name string, side uint32) {
		add(name, false, func(s *headerSpec) { size(s, side, side); s.xcb, s.ycb = 2, 2 })
		out[len(out)-1].only = []string{"DecodeConfig-reduced", "BuildPacketIndex"}
		out[len(out)-1].reduce = 4
	}
	small4x4("4096x4096 in 4x4 code-blocks, reduced and indexed", 4096)
	small4x4("the sample limit in 4x4 code-blocks, reduced and indexed", 16384)
	small4x4("four times the sample limit in 4x4 code-blocks, reduced and indexed", 32768)
	// Six bytes were enough for it once a precinct waited for its packet:
	// five empty packets, which are the one precinct of each resolution
	// below the highest, and then a packet that is not empty and holds
	// nothing. That packet names the whole of the highest resolution, and
	// while a precinct was built with a state for every code-block it cost
	// the index 72 MiB at 4096x4096 and 1,152 at the sample limit, and a
	// decode at a reduction of four as much. The packet includes no
	// code-block, so it costs what a header costs.
	sixBytes := func(name string, side uint32) {
		add(name, false, func(s *headerSpec) {
			size(s, side, side)
			s.xcb, s.ycb = 2, 2
			s.data, s.psot = []byte{0, 0, 0, 0, 0, 0x80}, psotExact
		})
		out[len(out)-1].only = []string{"DecodeConfig-reduced", "BuildPacketIndex", "ExtractPackets"}
		out[len(out)-1].reduce = 4
	}
	sixBytes("4096x4096 in 4x4 code-blocks, six bytes that reach the highest resolution", 4096)
	sixBytes("the sample limit in 4x4 code-blocks, six bytes that reach the highest resolution", 16384)
	// The most one precinct can hold. A precinct is at most 32768x32768
	// samples (Table A.21) and a code-block at least 4x4, so a band of it has
	// at most 2^26 code-blocks, and the lowest resolution is one band. Here
	// that is the whole image, in one resolution, and one byte names it:
	// 6,144 MiB in the index while a state was built for each.
	add("32768x32768 in one resolution of 4x4 code-blocks, one byte that names its precinct", false, func(s *headerSpec) {
		size(s, 32768, 32768)
		s.levels, s.xcb, s.ycb = 0, 2, 2
		s.data = []byte{0x80}
	})
	out[len(out)-1].only = []string{"BuildPacketIndex", "ExtractPackets"}
	// And its time. A packet that is not empty was read by looking at every
	// code-block of its precinct, whatever it included, so a thousand
	// packets of a byte each that include nothing, on a precinct of
	// 2048x2048 code-blocks, kept the index 26.6 s and ExtractPackets 30.4,
	// with 393 MiB of states and nodes. The first byte says the inclusion
	// tree's root is known and its four children are not in this layer, and
	// each byte after it that they are not in the next either.
	add("8192x8192 in one resolution of 4x4 code-blocks, a thousand packets that include nothing", false, func(s *headerSpec) {
		size(s, 8192, 8192)
		s.levels, s.xcb, s.ycb, s.layers = 0, 2, 2, 1000
		s.data = bytes.Repeat([]byte{0x80}, 1000)
		s.data[0] = 0xC0
	})
	out[len(out)-1].only = []string{"BuildPacketIndex", "ExtractPackets"}
	add("one row in 33 resolutions", false, func(s *headerSpec) { size(s, 1<<20, 1); s.levels = 32 })
	add("65,535 layers under the smallest precincts", false, func(s *headerSpec) {
		size(s, 256, 256)
		s.layers, s.precincts = 65535, smallestPrecincts(5)
	})
	add("65,535 layers in 33 resolutions of 4x4 code-blocks", false, func(s *headerSpec) {
		s.layers, s.levels, s.xcb, s.ycb = 65535, 32, 2, 2
	})
	// The same two with a tile-part that holds one empty packet and ends
	// there, so that a reader is at a packet boundary with nothing left and
	// 1.4 thousand million packets still described (defect 60).
	add("65,535 layers under the smallest precincts, after one empty packet", false, func(s *headerSpec) {
		size(s, 256, 256)
		s.layers, s.precincts = 65535, smallestPrecincts(5)
		s.psot, s.data = psotExact, []byte{0}
	})
	add("65,535 layers in 33 resolutions of 4x4 code-blocks, after one empty packet", false, func(s *headerSpec) {
		s.layers, s.levels, s.xcb, s.ycb = 65535, 32, 2, 2
		s.psot, s.data = psotExact, []byte{0}
	})
	// Component count with each.
	add("16,384 components in 33 resolutions", false, func(s *headerSpec) {
		size(s, 1, 1)
		s.comps, s.levels = 16384, 32
	})
	add("16,384 components and 65,535 layers", false, func(s *headerSpec) {
		size(s, 1, 1)
		s.comps, s.layers = 16384, 65535
	})
	out[len(out)-1].only = []string{"DecodeFloat", "BuildPacketIndex", "ProgressiveDecoder"}
	add("16 components under the smallest precincts", false, func(s *headerSpec) {
		size(s, 64, 64)
		s.comps, s.precincts = 16, smallestPrecincts(5)
	})
	add("256 components in 4x4 code-blocks", false, func(s *headerSpec) {
		size(s, 32, 32)
		s.comps, s.xcb, s.ycb = 256, 2, 2
	})
	add("4,096 components of 256x256, the sample limit", true, func(s *headerSpec) {
		size(s, 256, 256)
		s.comps = 4096
	})
	// Tile count with each. A tile-part is 14 bytes, so sixteen tiles is what
	// a header of a few hundred bytes can open.
	sixteen := func(s *headerSpec) {
		size(s, 256, 256)
		s.xtsiz, s.ytsiz, s.tiles = 64, 64, 16
		s.psot, s.data = psotExact, []byte{0}
	}
	add("16 tiles", false, sixteen)
	add("16 tiles under the smallest precincts", false, func(s *headerSpec) {
		sixteen(s)
		s.precincts = smallestPrecincts(5)
	})
	add("16 tiles in 33 resolutions and 65,535 layers", false, func(s *headerSpec) {
		sixteen(s)
		s.levels, s.layers = 32, 65535
	})
	add("16 tiles of 4 components in 4x4 code-blocks", false, func(s *headerSpec) {
		sixteen(s)
		s.comps, s.xcb, s.ycb = 4, 2, 2
	})
	// Subsampling with each: a reference grid 255 times the component.
	sub255 := func(s *headerSpec) { s.sub = func(int) (uint8, uint8) { return 255, 255 } }
	add("a grid 255 times its component", false, func(s *headerSpec) { size(s, 255*4, 255*4); sub255(s) })
	add("a grid 255 times its component under the smallest precincts", false, func(s *headerSpec) {
		size(s, 255*4, 255*4)
		sub255(s)
		s.precincts = smallestPrecincts(5)
	})
	add("a grid 255 times a 256x256 component", true, func(s *headerSpec) { size(s, 255*256, 255*256); sub255(s) })
	add("a grid of 2^31-1 under a component subsampled by 255", false, func(s *headerSpec) { size(s, top, top); sub255(s) })
	// The component is 8,421,505 samples a side, which every decode refuses
	// for its samples, in 88,889 precincts of 32768x32768 that hold 17
	// thousand million code-blocks between them. The index has no sample
	// limit, and set all of them up: it was this header that took about 515
	// GiB of the machine, of which 36 GB showed as resident. It sets up none
	// now.
	// The top of the grid with each.
	atTop := func(s *headerSpec, n uint32) {
		s.xsiz, s.ysiz, s.xtsiz, s.ytsiz = top, top, top, top
		s.xosiz, s.yosiz, s.xtosiz, s.ytosiz = top-n, top-n, top-n, top-n
	}
	add("the top of the grid in 33 resolutions under the smallest precincts", false, func(s *headerSpec) {
		atTop(s, 256)
		s.levels, s.precincts = 32, smallestPrecincts(32)
	})
	add("the top of the grid in 4x4 code-blocks and 65,535 layers", false, func(s *headerSpec) {
		atTop(s, 256)
		s.xcb, s.ycb, s.layers = 2, 2, 65535
	})

	// ---- marker segments in the main header -------------------------------
	// A segment's length is 16 bits, so one costs at most 64 KiB; what is
	// held here is a length that does not cover the segment's own fields,
	// a length past the bytes there are, and a segment repeated as often as
	// its index allows. The first was a panic in every entry point (defect
	// 85) and the last 128 times its bytes (defect 86).
	add("a TLM segment shorter than its fixed fields", false, func(s *headerSpec) {
		s.segments = []byte{0xFF, 0x55, 0, 2, 0, 0}
	})
	add("256 TLM segments of four entries", false, func(s *headerSpec) {
		for z := 0; z < 256; z++ {
			s.segments = append(s.segments, 0xFF, 0x55, 0, 12, byte(z), 0, 0, 1, 0, 2, 0, 3, 0, 4)
		}
	})
	add("a COM segment of 65,535 bytes that holds four", false, func(s *headerSpec) {
		s.segments = []byte{0xFF, 0x64, 0xFF, 0xFF, 0, 1, 'a', 'b', 'c', 'd'}
	})

	// ---- time ------------------------------------------------------------
	// Defect 67. In PCRL and CPRL the position is outside the resolution, and
	// the walk used to step a lattice fine enough for every resolution of
	// every component at once. Here the precincts of one are two samples
	// across and as tall as the tile, and those of another as wide as the
	// tile and two samples down, with the subsampling of two components
	// stretching each the other way: 99,078 precincts on a lattice of 2^31
	// points. Nothing is slow about indexing it. Listing the packets it
	// describes, which ExtractPackets does, walked every point of the
	// lattice: 37 seconds for these 90 bytes in PCRL and 36 in CPRL, where a
	// header is allowed 20 here, and 3 ms once the walk goes from one
	// precinct to the next.
	for _, o := range []struct {
		name  string
		order byte
	}{{"PCRL", 3}, {"CPRL", 4}} {
		add("131072x65536 in "+o.name+", precincts two across in one resolution and two down in the other, of two components subsampled 1x255 and 255x1",
			false, func(s *headerSpec) {
				size(s, 131072, 65536)
				s.order, s.levels, s.comps = o.order, 1, 2
				s.sub = func(c int) (uint8, uint8) {
					if c == 0 {
						return 1, 255
					}
					return 255, 1
				}
				// PPx 15 and PPy 0 at the lower resolution, PPx 1 and PPy
				// 15 at the higher: a byte each, PPy in the high four bits.
				s.precincts = []byte{0x0f, 0xf1}
			})
	}
	return out
}

// extremeEntries are the entry points, each as a function of the codestream
// and the header it was written from, with the reduction it decodes at.
var extremeEntries = []struct {
	name string
	// reduce is the reduction the entry point decodes at, and -1 for one
	// that returns no planes and so is allowed nothing for samples.
	reduce int
	run    func(cs []byte, s headerSpec, reduce int) error
}{
	{"Decode", 0, func(cs []byte, _ headerSpec, _ int) error { _, err := Decode(bytes.NewReader(cs)); return err }},
	{"DecodeConfig-reduced", 2, func(cs []byte, _ headerSpec, reduce int) error {
		_, err := DecodeConfig(bytes.NewReader(cs), &Config{ReduceResolution: reduce})
		return err
	}},
	{"DecodeConfig-area", 0, func(cs []byte, _ headerSpec, _ int) error {
		area := image.Rect(8, 8, 24, 24)
		_, err := DecodeConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
		return err
	}},
	{"DecodeFloat", 0, func(cs []byte, _ headerSpec, _ int) error { _, err := DecodeFloat(bytes.NewReader(cs)); return err }},
	{"DecodeInt16", 0, func(cs []byte, _ headerSpec, _ int) error { _, err := DecodeInt16(bytes.NewReader(cs)); return err }},
	{"DecodeMetadata", -1, func(cs []byte, _ headerSpec, _ int) error {
		_, err := DecodeMetadata(bytes.NewReader(cs))
		return err
	}},
	{"BuildPacketIndex", -1, func(cs []byte, _ headerSpec, _ int) error { _, err := BuildPacketIndex(cs); return err }},
	{"ExtractPackets", -1, func(cs []byte, _ headerSpec, _ int) error { _, err := ExtractPackets(cs); return err }},
	{"ProgressiveDecoder", 0, func(cs []byte, s headerSpec, _ int) error {
		pd, err := NewProgressiveDecoderFromCodestream(cs)
		if err != nil {
			return err
		}
		// An empty packet for the first precinct of every resolution of
		// every component of every tile that was opened: what the decoder
		// wants before it reconstructs at full size. Not for a header with
		// thousands of components, where that is half a million packets.
		if s.comps*(s.levels+1)*s.tiles <= 4096 {
			for t := 0; t < s.tiles; t++ {
				for c := 0; c < s.comps; c++ {
					for r := 0; r <= s.levels; r++ {
						addr := PacketAddress{Tile: uint16(t), Component: uint8(c), Resolution: uint8(r)}
						if err := pd.FeedPacket(Packet{Address: addr, Data: []byte{0}}); err != nil {
							return err
						}
					}
				}
			}
		}
		_, err = pd.Reconstruct()
		return err
	}},
}

// extremesAllCeilingMiB is what the test binary's fuse has to be set to for
// J2K_HEADER_EXTREMES=all, in MiB. The headers marked heavy cost gigabytes by
// right: with them the binary reached 6,423 MiB by the fuse's own report, in
// each of three runs on the day this was set, and the figure is about twice
// that. The mode takes this ceiling and no other. Under the default the fuse
// would end it at a header that is within its rights, and a ceiling raised
// out of the way is no fuse.
const extremesAllCeilingMiB = 12800

// TestHeaderExtremesCostNoMoreThanTheyDeclare runs every extreme through
// every entry point and holds each to its allowance and to a time.
//
// J2K_HEADER_EXTREMES=all runs the headers marked heavy as well, and runs
// them only where J2K_TEST_FUSE_MIB is extremesAllCeilingMiB: the mode says
// what it needs and is given exactly that. J2K_HEADER_EXTREMES_TABLE names a
// file to write every measurement to.
//
// Under the race detector it is every eighth header, through every entry
// point. A decode is one goroutine and has nothing for the detector to find;
// what that build still holds here is that pooled buffers overwritten at
// their return change no outcome. Every header is run without it.
func TestHeaderExtremesCostNoMoreThanTheyDeclare(t *testing.T) {
	all := os.Getenv("J2K_HEADER_EXTREMES") == "all"
	if got := testfuse.Ceiling() >> 20; all && got != extremesAllCeilingMiB {
		t.Fatalf("J2K_HEADER_EXTREMES=all runs the headers that cost gigabytes by right, under a fuse of %d MiB "+
			"and no other. This binary's is at %d MiB: run it with %s=%d",
			extremesAllCeilingMiB, got, testfuse.EnvCeiling, extremesAllCeilingMiB)
	}
	var table []string
	for i, e := range extremes() {
		if e.heavy && !all || underRaceDetector && !all && i%8 != 2 {
			continue
		}
		// DecodeInt16 reads signed components of 16 bits or fewer and
		// refuses the rest at the door, so it is given the header as such
		// where the header's depth allows.
		signed := e.spec
		if signed.depth <= 16 {
			signed.signed = true
		}
		plain, asSigned := e.spec.codestream(), signed.codestream()
		for _, entry := range extremeEntries {
			if e.only != nil && !strings.Contains(" "+strings.Join(e.only, " ")+" ", " "+entry.name+" ") {
				continue
			}
			cs, spec := plain, e.spec
			if entry.name == "DecodeInt16" {
				cs, spec = asSigned, signed
			}
			reduce := entry.reduce
			if reduce > 0 && e.reduce != 0 {
				reduce = e.reduce
			}
			// More than the header has levels is refused before any of the work.
			reduce = min(reduce, spec.levels)
			samples, _ := spec.declares(max(reduce, 0))
			if reduce < 0 {
				samples = 0
			}
			resolutions := spec.resolutions()
			// The packets ExtractPackets returns: a precinct's in every
			// layer, of every tile of the grid whether the codestream has
			// it or not (defect 150), and none where they pass what it
			// refuses at, since the codestreams here hold a few bytes.
			packets := uint64(0)
			if entry.name == "ExtractPackets" {
				_, precincts := spec.wholeGrid().declares(0)
				if n := precincts * uint64(spec.layers); n <= maxPackets {
					packets = n
				}
			}
			// The race detector makes a decode allocate several times as
			// much, so the ceiling is scaled for it as the other allocation
			// tests are.
			unscaled := uint64(extremeFixed + extremePerSample*samples + extremePerResolution*resolutions + extremePerPacket*packets)
			allowed := unscaled * allocBudgetScale
			if testing.Verbose() {
				// Said before the call, so that a run killed for its memory
				// has named the header that did it.
				t.Logf("%s, %s", e.name, entry.name)
			}
			var err error
			var panicked any
			// From empty pools. The wavelet transforms keep their scratch
			// in a pool, at the size of the widest line they have been
			// given, and a build that poisons what goes back to a pool
			// overwrites the whole of it at every return. The 16,384
			// components that come after the image of one row paid for that
			// row's megabytes once each, 24 seconds where they take 0.2
			// alone, in the runs where no collection had emptied the pool in
			// between. A pool keeps what it holds through one collection and
			// not through two, so a header is timed and charged for itself
			// and not for the one before it.
			runtime.GC()
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			// Under a cap of its own. The allowance is checked afterwards,
			// which is no use for a call that does not come back: a bound
			// that has stopped holding is stopped here, by ending the test
			// binary. A heavy header is let have four times its allowance
			// more, and is run under a cap on the whole process besides.
			guard := uint64(extremeGuard)
			if e.heavy {
				guard += 4 * unscaled
			}
			underHeapGuard(e.name+", "+entry.name, guard, func() {
				defer func() { panicked = recover() }()
				err = entry.run(cs, spec, reduce)
			})
			took := time.Since(start)
			runtime.ReadMemStats(&after)
			grew := after.TotalAlloc - before.TotalAlloc

			outcome, why := "decoded", ""
			if err != nil {
				outcome, why = "refused", err.Error()
			}
			if panicked != nil {
				outcome, why = "PANIC", fmt.Sprint(panicked)
				t.Errorf("%s, %s: panic: %v", e.name, entry.name, panicked)
			}
			if grew > allowed {
				t.Errorf("%s, %s: a %d-byte codestream cost %d MiB; the %d samples and %d resolutions of tile-components it declares allow %d (%s %s)",
					e.name, entry.name, len(cs), grew>>20, samples, resolutions, allowed>>20, outcome, why)
			}
			if took > extremeTime*allocBudgetScale {
				t.Errorf("%s, %s: a %d-byte codestream took %v (%s %s)", e.name, entry.name, len(cs), took, outcome, why)
			}
			table = append(table, fmt.Sprintf("%s\t%s\t%d\t%s\t%d\t%.3f\t%d\t%d\t%d\t%s",
				e.name, entry.name, len(cs), outcome, grew, took.Seconds(), samples, resolutions, allowed, why))
		}
	}
	if path := os.Getenv("J2K_HEADER_EXTREMES_TABLE"); path != "" {
		if err := os.WriteFile(path, []byte(strings.Join(table, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestTheHeavyHeadersRunUnderTheirOwnCeilingOnly: the sweep's on-request
// mode says what it needs and stops before its first header under anything
// else. The child is this binary in that mode under the default ceiling; it
// has to fail, to name the ceiling to run it with, and to have run no header.
func TestTheHeavyHeadersRunUnderTheirOwnCeilingOnly(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("no path to the test binary, to run the child from: %v", err)
	}
	cmd := exec.Command(exe, "-test.run=^TestHeaderExtremesCostNoMoreThanTheyDeclare$", "-test.count=1", "-test.v")
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, testfuse.EnvCeiling+"=") && !strings.HasPrefix(kv, testfuse.EnvReport+"=") && !strings.HasPrefix(kv, "J2K_HEADER_EXTREMES") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "J2K_HEADER_EXTREMES=all")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("the heavy headers ran under the default ceiling of %d MiB:\n%s", testfuse.DefaultCeiling>>20, out)
	}
	if want := fmt.Sprintf("run it with %s=%d", testfuse.EnvCeiling, extremesAllCeilingMiB); !strings.Contains(string(out), want) {
		t.Errorf("the child does not say %q:\n%s", want, out)
	}
	// Under -test.v a header is named before it is run, and the refusal is
	// the one line this file may have written.
	if n := strings.Count(string(out), "header_extremes_test.go:"); n != 1 {
		t.Errorf("the child wrote %d lines from the sweep, want the refusal alone:\n%s", n, out)
	}
}
