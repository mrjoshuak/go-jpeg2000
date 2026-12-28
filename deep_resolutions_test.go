package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"strings"
	"testing"
)

// The tests in this file are about arithmetic and not about any one feature.
//
// A codestream may have 33 resolutions (Table A.15), precinct exponents of 15
// (Table A.21), components subsampled by up to 255 (Table A.9) and
// coordinates up to 2^31-1, which is where this package holds SIZ. The
// geometry multiplies and rounds all of them. A precinct of component i at
// resolution r is XRsiz(i)*2^(PPx+NL-r) reference grid samples wide
// (B.12.1.3), which at the lowest resolution of the first files here is 2^47
// and more; and rounding a coordinate up to a multiple of anything adds to a
// number that may already be the largest a 32-bit int holds.
//
// All of that fits a 64-bit int, and none of it was checked against a 32-bit
// one. On 386 and arm the position walk computed a precinct's spacing as 0
// and divided by it: any RPCL, PCRL or CPRL codestream with 18 resolutions and
// no precinct partition stopped the decoder with an integer divide by zero.
//
// So these tests pass on a 64-bit host with the fix or without it, which is
// why nothing saw the defect. What makes them a check is the CI job that runs
// the suite for linux/386.

// deepFixture is a set of files OpenJPH wrote from one image, one for each
// progression order listed: testdata/oracle/<stem>-<order>.j2c. Each is
// lossless, and OpenJPH returns the planes it was given from each.
// testdata/README has the commands.
type deepFixture struct {
	stem   string
	w, h   int
	sub    [][2]int // XRsiz and YRsiz of each component
	levels int      // decomposition levels
	orders []ProgressionOrder
	// mid says the image was held to 20..219. ojph_compress with no
	// decomposition levels does not return a sample of 0 (it comes back as
	// 128, from OpenJPEG as from OpenJPH), so the one fixture written that
	// way has none.
	mid bool
	// packets is how many packets a tile of the file has, where a test
	// counts them.
	packets int
}

// The files with 32 decomposition levels, which is more than these images
// have samples to halve: the resolutions below the first few are one sample.
var deepFixtures = []deepFixture{
	{stem: "deep32", w: 24, h: 16, sub: [][2]int{{1, 1}}, levels: 32, orders: []ProgressionOrder{RPCL, PCRL, CPRL}},
	// Components subsampled by 128 across and by 128 down, the largest powers
	// of two XRsiz and YRsiz hold. B.12.1.3 and B.12.1.4 allow RPCL and PCRL
	// only powers of two, and OpenJPH writes those orders for nothing else.
	{stem: "sub32", w: 130, h: 20, sub: [][2]int{{1, 1}, {128, 2}, {2, 128}}, levels: 32,
		orders: []ProgressionOrder{RPCL, PCRL, CPRL}},
	// And by 255, the largest value there is, which CPRL allows.
	{stem: "sub255", w: 130, h: 20, sub: [][2]int{{1, 1}, {255, 3}, {2, 255}}, levels: 32,
		orders: []ProgressionOrder{CPRL}},
}

// edgeFixtures are the files whose image ends at 2^31-1, the last column of
// the reference grid this package admits: 127 by 15 samples with 4:2:0
// chroma, 16x16 precincts and code-blocks, in a tile that begins with the
// image at 2^31-128 and is declared 2^31-1 across. OpenJPH wrote each at the
// origin and its SIZ was then moved; testdata/README says why that is the
// same image and which decoders agree.
var edgeFixtures = []deepFixture{
	// Three resolutions. A luma precinct of 16x16 at each, in a tile that
	// begins on the precinct grid of all of them: 8, 4 and 2 across and one
	// down. Chroma, half the size: 4, 2 and 1.
	{stem: "edge-top", w: 127, h: 15, sub: [][2]int{{1, 1}, {2, 2}, {2, 2}}, levels: 2,
		orders: []ProgressionOrder{RPCL, PCRL, CPRL}, packets: (8 + 4 + 2) + 2*(4+2+1)},
	// One resolution, so the subband is the component itself and its
	// code-blocks and precincts end within 16 of 2^31-1, where the three
	// resolutions above have halved their coordinates out of the way.
	{stem: "edge-top-nl0", w: 127, h: 15, sub: [][2]int{{1, 1}, {2, 2}, {2, 2}}, levels: 0,
		orders: []ProgressionOrder{PCRL}, mid: true, packets: 8 + 2*4},
}

// edgeOrigin is where the edge fixtures' image and tile begin, on both axes.
const edgeOrigin = 1<<31 - 128

// plane is the sample of component c at the component's own (x, y) in the
// planes the fixtures were coded from: the expression of the command in
// testdata/README.
func (df deepFixture) plane(c, x, y int) int {
	v := x*(7+2*c) + y*(13-3*c) + (x*y)%(11+c)*17
	if df.mid {
		return 20 + v%200
	}
	return v % 256
}

func (df deepFixture) name(po ProgressionOrder) string {
	return df.stem + "-" + po.String() + ".j2c"
}

// read returns the fixture's bytes for one order, after checking that the
// file declares what the test is about.
func (df deepFixture) read(t *testing.T, po ProgressionOrder) []byte {
	t.Helper()
	cs := readOracle(t, df.name(po))
	h := parseHeader(t, cs)
	if int(h.CodingStyle.NumDecompositions) != df.levels || ProgressionOrder(h.CodingStyle.ProgressionOrder) != po ||
		len(h.ComponentInfo) != len(df.sub) {
		t.Fatalf("%s declares %d decomposition levels, progression %d and %d components; the test is "+
			"about %d levels in %v over %d", df.name(po), h.CodingStyle.NumDecompositions,
			h.CodingStyle.ProgressionOrder, len(h.ComponentInfo), df.levels, po, len(df.sub))
	}
	for c, s := range df.sub {
		ci := h.ComponentInfo[c]
		if int(ci.SubsamplingX) != s[0] || int(ci.SubsamplingY) != s[1] {
			t.Fatalf("%s: component %d is subsampled %dx%d, expected %dx%d", df.name(po), c,
				ci.SubsamplingX, ci.SubsamplingY, s[0], s[1])
		}
	}
	return cs
}

// compare holds a decode of the rectangle [x0, x1) x [y0, y1) of the image,
// in coordinates from the image's own corner, to the planes the fixture was
// coded from. A sample of a subsampled component covers XRsiz columns of
// YRsiz rows of the reference grid (A.5.1).
func (df deepFixture) compare(t *testing.T, got *FloatImage, x0, y0, x1, y1 int) {
	t.Helper()
	w, h := x1-x0, y1-y0
	if got.Width != w || got.Height != h || len(got.Components) != len(df.sub) {
		t.Fatalf("decoded as %dx%d with %d components, expected %dx%d with %d",
			got.Width, got.Height, len(got.Components), w, h, len(df.sub))
	}
	for c, s := range df.sub {
		differ := 0
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				if got.Components[c][(y-y0)*w+x-x0] != float32(df.plane(c, x/s[0], y/s[1])) {
					differ++
				}
			}
		}
		if differ != 0 {
			t.Errorf("component %d: %d of %d samples differ from the plane the file was losslessly coded from",
				c, differ, w*h)
		}
	}
}

// TestPositionOrdersDecodeAt33Resolutions decodes OpenJPH's files of 33
// resolutions in each positional order and compares every sample with the
// planes OpenJPH was given.
func TestPositionOrdersDecodeAt33Resolutions(t *testing.T) {
	for _, df := range deepFixtures {
		for _, po := range df.orders {
			t.Run(df.stem+"/"+po.String(), func(t *testing.T) {
				df.compare(t, planes(t, df.read(t, po)), 0, 0, df.w, df.h)
			})
		}
	}
}

// TestRegionDecodeAt33Resolutions decodes a rectangle away from the origin
// out of the same files. A region decode leaves out the code-blocks that
// cannot reach the rectangle, and decides that by scaling each block's
// position up by 2^(levels to go), which is 2^32 at the lowest resolution
// here. In a 32-bit int that put every such block at the origin, so it was
// left out and the rectangle came back without its lowest resolutions.
func TestRegionDecodeAt33Resolutions(t *testing.T) {
	for _, df := range deepFixtures {
		for _, po := range df.orders {
			t.Run(df.stem+"/"+po.String(), func(t *testing.T) {
				area := image.Rect(df.w/2+1, df.h/3, df.w-2, df.h-1)
				got, err := DecodeFloatConfig(bytes.NewReader(df.read(t, po)), &Config{DecodeArea: &area})
				if err != nil {
					t.Fatalf("DecodeFloatConfig: %v", err)
				}
				df.compare(t, got, area.Min.X, area.Min.Y, area.Max.X, area.Max.Y)
			})
		}
	}
}

// indexed returns the packets of a fixture as the index finds them, after
// checking that they are the tile's data and nothing else: no address twice,
// and lengths that add up to what the tile-parts hold (Psot, A.4.2). The
// files carry no PLT, so each packet is found by parsing its header against
// the precinct the walk says it belongs to.
func (df deepFixture) indexed(t *testing.T, cs []byte) []Packet {
	t.Helper()
	_, parts := tpSplit(t, cs)
	held := 0
	for _, p := range parts {
		held += len(p.data)
	}
	packets, err := ExtractPackets(cs)
	if err != nil {
		t.Fatalf("ExtractPackets: %v", err)
	}
	total := 0
	seen := map[PacketAddress]bool{}
	for _, p := range packets {
		total += len(p.Data)
		if seen[p.Address] {
			t.Fatalf("the index lists %+v twice", p.Address)
		}
		seen[p.Address] = true
	}
	if total != held {
		t.Errorf("the index's %d packets hold %d bytes; the tile-parts hold %d", len(packets), total, held)
	}
	return packets
}

// TestPacketIndexAt33Resolutions indexes the 33-resolution files. None has a
// precinct partition, so every resolution of every component is one precinct
// and one packet, each resolution has at least one sample, and every packet
// covers the whole image: 33 packets a component, and a query for the last
// sample of the image has to return every packet that holds data, as a query
// for the whole image does. A packet's rectangle is its precinct scaled up by
// 2^(levels to go) and by the subsampling, which a 32-bit int does not hold
// for the low resolutions.
func TestPacketIndexAt33Resolutions(t *testing.T) {
	for _, df := range deepFixtures {
		for _, po := range df.orders {
			t.Run(df.stem+"/"+po.String(), func(t *testing.T) {
				cs := df.read(t, po)
				packets := df.indexed(t, cs)
				if want := 33 * len(df.sub); len(packets) != want {
					t.Fatalf("the index lists %d packets; %d components of 33 one-precinct resolutions have %d",
						len(packets), len(df.sub), want)
				}
				withData := 0
				for _, p := range packets {
					if len(p.Data) > 0 {
						withData++
					}
				}
				idx, err := BuildPacketIndex(cs)
				if err != nil {
					t.Fatalf("BuildPacketIndex: %v", err)
				}
				whole := idx.PacketsForRegion(0, 0, df.w, df.h, -1)
				corner := idx.PacketsForRegion(df.w-1, df.h-1, df.w, df.h, -1)
				if len(whole) != withData || len(corner) != withData {
					t.Errorf("%d packets hold data; a query for the whole image returns %d and one for its last "+
						"sample %d, and every packet covers both", withData, len(whole), len(corner))
				}
			})
		}
	}
}

// TestPositionOrdersRoundTripAt33Resolutions writes 33 resolutions in each
// positional order, with a component subsampled by 128 each way, and reads
// the result back. It is a round trip through this library and says nothing
// about another decoder; it is here because the writer walks the same
// positions with the same arithmetic, and a 32-bit target has to get through
// it. The Part 1 block coder only: with Options.HighThroughput the encoder
// writes no more resolutions than the tile has samples to halve.
func TestPositionOrdersRoundTripAt33Resolutions(t *testing.T) {
	const w, h = 130, 20
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = uint8((i*7 + i/5*3 + (i>>3)*13) % 256)
	}
	subs := []image.Point{{X: 1, Y: 1}, {X: 128, Y: 2}, {X: 2, Y: 128}, {X: 1, Y: 1}}
	for _, po := range []ProgressionOrder{RPCL, PCRL, CPRL} {
		t.Run(po.String(), func(t *testing.T) {
			var buf bytes.Buffer
			err := Encode(&buf, img, &Options{
				Format: FormatJ2K, Lossless: true,
				NumResolutions: 33, ProgressionOrder: po, ComponentSubsampling: subs,
			})
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			hdr := parseHeader(t, buf.Bytes())
			if int(hdr.CodingStyle.NumDecompositions) != 32 {
				t.Fatalf("wrote %d decomposition levels, asked for 32", hdr.CodingStyle.NumDecompositions)
			}
			got := planes(t, buf.Bytes())
			differ := 0
			for c, s := range subs {
				for y := 0; y < h; y++ {
					for x := 0; x < w; x++ {
						want := img.Pix[img.PixOffset(x/s.X*s.X, y/s.Y*s.Y)+c]
						if got.Components[c][y*w+x] != float32(want) {
							differ++
						}
					}
				}
			}
			if differ != 0 {
				t.Errorf("%d of %d samples differ after a round trip", differ, 4*w*h)
			}
		})
	}
}

// TestDecodeAtTheTopOfTheReferenceGrid decodes and indexes the files whose
// image ends at 2^31-1. Every coordinate in them is within 128 of the largest
// a 32-bit int holds, so anything that rounds one up by adding to it first,
// or adds a tile, a precinct or a code-block to one before clipping, wraps
// there: the tile's far corner (XTOsiz + XTsiz is 2^32-129), a component's
// rectangle (ceil(x/2) written (x+1)/2), a precinct's and a code-block's far
// edge.
func TestDecodeAtTheTopOfTheReferenceGrid(t *testing.T) {
	for _, df := range edgeFixtures {
		for _, po := range df.orders {
			t.Run(df.stem+"/"+po.String(), func(t *testing.T) {
				cs := df.read(t, po)
				h := parseHeader(t, cs)
				if h.ImageXOffset != edgeOrigin || h.ImageYOffset != edgeOrigin || h.TileXOffset != edgeOrigin ||
					h.ImageWidth != 1<<31-1 || h.ImageHeight != edgeOrigin+uint32(df.h) || h.TileWidth != 1<<31-1 {
					t.Fatalf("%s: image [%d,%d)x[%d,%d), tiles of %d from %d; expected the image to begin at %d "+
						"and end at 2^31-1", df.name(po), h.ImageXOffset, h.ImageWidth, h.ImageYOffset, h.ImageHeight,
						h.TileWidth, h.TileXOffset, uint32(edgeOrigin))
				}
				df.compare(t, planes(t, cs), 0, 0, df.w, df.h)

				packets := df.indexed(t, cs)
				if len(packets) != df.packets {
					t.Errorf("the index lists %d packets; the tile's precincts number %d (B.6)", len(packets), df.packets)
				}

				// The same samples from a rectangle that ends at the image's
				// last column, which is the last there is.
				area := image.Rect(df.w-40, 2, df.w, df.h)
				got, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
				if err != nil {
					t.Fatalf("DecodeFloatConfig: %v", err)
				}
				df.compare(t, got, area.Min.X, area.Min.Y, area.Max.X, area.Max.Y)
			})
		}
	}
}

// A tile-part's length, Psot, is 32 bits of the file's choosing (A.4.2), and
// the reader adds it to the tile-part's offset to find where it ends. A Psot
// that runs past the end of the codestream is a file that ends early, which
// a decode refuses by default (ErrTruncated). A tolerant decode takes the
// tile-part for what there is of it, which here is all of it, because only
// the length was changed.
//
// In a 32-bit int the sum wrapped once Psot was within the offset of 2^31.
// The end came out before the beginning, the tile-part was taken for a false
// SOT in compressed data, and the image decoded to nothing with no error.
// Like the rest of this file, that is seen only where an int has 32 bits.
//
// OpenJPH reads these files as the tolerant decode does: ojph_expand says
// "File terminated early" and returns the source from each. opj_decompress
// refuses them ("Tile part length size inconsistent with stream length"), as
// the default does.
func TestTilePartLengthPastTheEndIsTheRestOfTheCodestream(t *testing.T) {
	df := deepFixtures[0]
	for _, psot := range []uint32{1<<31 - 1, 1 << 31, 1<<32 - 1} {
		cs := df.read(t, RPCL)
		sot := bytes.Index(cs, []byte{0xFF, 0x90, 0x00, 0x0A})
		if sot < 0 || int(binary.BigEndian.Uint32(cs[sot+6:])) != len(cs)-2-sot {
			t.Fatalf("%s: expected one tile-part that ends at EOC", df.name(RPCL))
		}
		binary.BigEndian.PutUint32(cs[sot+6:], psot)
		// By what the codestream holds: a sum that wrapped is a tile-part that
		// ends too early, and says so in other words.
		if _, err := DecodeFloat(bytes.NewReader(cs)); !errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "the codestream holds") {
			t.Errorf("Psot %d: DecodeFloat returned %v; want ErrTruncated for what the codestream holds", psot, err)
		}
		var report Report
		got, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: &report})
		if err != nil {
			t.Errorf("Psot %d: tolerant DecodeFloatConfig: %v", psot, err)
			continue
		}
		if len(report.Tolerated) != 1 || !errors.Is(report.Tolerated[0], ErrTruncated) {
			t.Errorf("Psot %d: the report holds %v; want the one tile-part cut short", psot, report.Tolerated)
		}
		df.compare(t, got, 0, 0, df.w, df.h)
	}
}

// A packet header gives the length of each code-block's contribution in up
// to 32 bits (B.10.7), and a PLT segment a packet's length in as many as its
// bytes spell (A.7.3). The readers checked each against the data by adding it
// to their position, and in a 32-bit int a length near 2^31 wrapped that sum,
// passed the check, and stopped the program at the slice that followed.
//
// A length that runs past the data is how a codestream that ends early looks,
// and a tolerant decode reads such a codestream as far as it goes. These hold
// the 32-bit build to the same reading. Neither oracle reads the first file at
// all: opj_decompress and ojph_expand both refuse a contribution longer than
// the codestream. The block of the first is an HT one, and no codestream cut
// short has an HT segment so long, so it is refused for the length itself
// (TestTheLongestLengthAPacketCanGive has Part 1 blocks).

// TestPacketLengthPastTheDataEndsTheWalk replaces the tile data of OpenJPH's
// file of 33 resolutions with one packet header and nothing after it: the
// packet is not empty, its one code-block is included with no zero bit-planes
// and one coding pass, Lblock is raised from 3 to 31 by 28 one bits, and the
// length is 31 one bits, 2^31-1. With the bit after each 0xFF byte stuffed
// (B.10.1), that is the nine bytes below.
//
// An HT cleanup segment has fewer than 65,535 bytes (ISO/IEC 15444-15 7.1.1),
// so a decode refuses the length by default. A tolerant one gets no coefficient, so every one is zero, the
// inverse transform of zeros is zeros, and the level shift of an unsigned
// 8-bit component makes each sample 2^7 (G.1.2). The index refuses the file
// too, and a tolerant one lists the tile's 33 packets, one a resolution (B.6),
// and holds none of them.
func TestPacketLengthPastTheDataEndsTheWalk(t *testing.T) {
	df := deepFixtures[0]
	cs := df.read(t, RPCL)
	sot := bytes.Index(cs, []byte{0xFF, 0x90, 0x00, 0x0A})
	sod := sot + bytes.Index(cs[sot:], []byte{0xFF, 0x93})
	if sot < 0 || sod != sot+12 {
		t.Fatalf("%s: expected SOD straight after SOT", df.name(RPCL))
	}
	cs = append(cs[:sod+2:sod+2], 0xEF, 0xFF, 0x7F, 0xFF, 0x5F, 0xFF, 0x7F, 0xFF, 0x70)
	binary.BigEndian.PutUint32(cs[sot+6:], 0) // Psot of 0: to the end of the codestream

	if _, err := DecodeFloat(bytes.NewReader(cs)); !isPacketValue(err) {
		t.Errorf("DecodeFloat returned %v; want the length refused", err)
	}
	got, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant})
	if err != nil {
		t.Fatalf("tolerant DecodeFloatConfig: %v", err)
	}
	for i, v := range got.Components[0] {
		if v != 128 {
			t.Fatalf("sample %d is %v; with no coefficients every sample is the level shift, 128", i, v)
		}
	}
	if _, err := BuildPacketIndex(cs); !isPacketValue(err) {
		t.Errorf("BuildPacketIndex returned %v; want the length refused", err)
	}
	var idx *PacketIndex
	underTolerantDefault(func() { idx, err = BuildPacketIndex(cs) })
	if err != nil {
		t.Fatalf("tolerant BuildPacketIndex: %v", err)
	}
	if idx.Len() != df.levels+1 {
		t.Errorf("the index lists %d packets; the tile has %d, one a resolution (B.6)", idx.Len(), df.levels+1)
	}
	for _, a := range idx.AllAddresses() {
		if r, ok := idx.Range(a); ok {
			t.Errorf("the index has packet %+v at %+v; the data ends inside the first", a, r)
		}
	}
}

// TestPLTLengthPastTheDataEndsTheWalk rewrites the first two packet lengths
// in the PLT segment of OpenJPEG's file to 1 and 2^31-1, in the same six
// bytes of the segment, so the first packet is one byte and the second runs
// past the end. The index has the first and none after it, and still lists
// as many packets as the file's PLT segments did before, which is OpenJPEG's
// own count of them.
func TestPLTLengthPastTheDataEndsTheWalk(t *testing.T) {
	cs := readOracle(t, "c420-RPCL-plt.j2k")
	whole, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatalf("BuildPacketIndex of the file as written: %v", err)
	}
	if _, _, fromPLT := whole.IndexCost(); !fromPLT {
		t.Fatalf("the file as written was not indexed from its PLT segments")
	}
	plt := bytes.Index(cs, []byte{0xFF, 0x58})
	if plt < 0 {
		t.Fatalf("no PLT segment")
	}
	// Marker, Lplt, Zplt, then the lengths, seven bits to a byte with the top
	// bit set on all but the last byte of each (A.7.3).
	copy(cs[plt+5:], []byte{0x01, 0x87, 0xFF, 0xFF, 0xFF, 0x7F})

	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatalf("BuildPacketIndex: %v", err)
	}
	if idx.Len() != whole.Len() {
		t.Errorf("the index lists %d packets; OpenJPEG's PLT segments listed %d", idx.Len(), whole.Len())
	}
	held := 0
	for _, addr := range idx.AllAddresses() {
		r, ok := idx.Range(addr)
		if !ok {
			continue
		}
		held++
		if r.Length != 1 {
			t.Errorf("packet %+v is %d bytes; PLT gives the only packet inside the data as 1", addr, r.Length)
		}
	}
	if held != 1 {
		t.Errorf("%d packets have bytes; one lies inside the data and the next runs past its end", held)
	}
}
