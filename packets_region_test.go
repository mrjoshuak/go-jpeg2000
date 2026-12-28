package jpeg2000

import (
	"bytes"
	"image"
	"image/color"
	"testing"
)

// encodeRegionFixture writes a lossless codestream of size x size with the
// given precinct exponent, and returns the bytes.
func encodeRegionFixture(t *testing.T, size, precExp, nres int) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.SetGray(x, y, color.Gray{Y: uint8(20 + (x*13+y*3)%200)})
		}
	}
	var ps []PrecinctSize
	if precExp > 0 {
		for i := 0; i < nres; i++ {
			ps = append(ps, PrecinctSize{WidthExp: uint8(precExp), HeightExp: uint8(precExp)})
		}
	}
	var buf bytes.Buffer
	if err := Encode(&buf, img, &Options{
		Lossless: true, Format: FormatJ2K, NumResolutions: nres, PrecinctSizes: ps,
	}); err != nil {
		t.Fatalf("Encode(precExp=%d): %v", precExp, err)
	}
	return buf.Bytes()
}

// TestPacketsForRegionIsASubset is the property a precinct partition exists to
// provide: a viewport resolves to a small set of byte ranges rather than to the
// whole file.
//
// It is stated as a comparison against the same image written without a
// partition, because the absolute numbers are not the point — the point is that
// without precincts a region query cannot narrow anything, since one packet per
// resolution covers everything. A partition that this library wrote but
// mislocated would still return "everything" and pass a test that only asked
// whether the region was covered.
func TestPacketsForRegionIsASubset(t *testing.T) {
	const size, nres = 256, 4

	whole := encodeRegionFixture(t, size, 0, nres) // maximal precinct
	parts := encodeRegionFixture(t, size, 5, nres) // 32x32 precincts

	idxWhole, err := BuildPacketIndex(whole)
	if err != nil {
		t.Fatalf("BuildPacketIndex(no precincts): %v", err)
	}
	idxParts, err := BuildPacketIndex(parts)
	if err != nil {
		t.Fatalf("BuildPacketIndex(precincts): %v", err)
	}

	// A 64x64 viewport in the top-left corner: a sixteenth of the image.
	const vx0, vy0, vx1, vy1 = 0, 0, 64, 64

	bytesFor := func(idx *PacketIndex, addrs []PacketAddress) int {
		total := 0
		for _, a := range addrs {
			if r, ok := idx.Range(a); ok {
				total += r.Length
			}
		}
		return total
	}

	allWhole := idxWhole.AllAddresses()
	regWhole := idxWhole.PacketsForRegion(vx0, vy0, vx1, vy1, -1)
	allParts := idxParts.AllAddresses()
	regParts := idxParts.PacketsForRegion(vx0, vy0, vx1, vy1, -1)

	if len(regWhole) != len(allWhole) {
		t.Errorf("without precincts a region query returned %d of %d packets; "+
			"one packet per resolution covers the whole image, so it must return all of them",
			len(regWhole), len(allWhole))
	}
	if len(regParts) >= len(allParts) {
		t.Fatalf("with 32x32 precincts a 64x64 viewport selected %d of %d packets; "+
			"it must select fewer, or the partition is not being located",
			len(regParts), len(allParts))
	}

	regionBytes := bytesFor(idxParts, regParts)
	allBytes := bytesFor(idxParts, allParts)
	if regionBytes >= allBytes {
		t.Errorf("region resolves to %d bytes of %d; a viewport must cost less than the file",
			regionBytes, allBytes)
	}
	t.Logf("viewport %dx%d of %dx%d: %d/%d packets, %d/%d bytes",
		vx1-vx0, vy1-vy0, size, size, len(regParts), len(allParts), regionBytes, allBytes)
}

// regionFixtures are files with precincts smaller than the image, by the filter,
// the image's offset on the reference grid, tiles and subsampling. All but the
// last are OpenJPEG's (testdata/README).
var regionFixtures = []string{
	"layers-prec16.j2k",           // 5/3, 64x64 at (0,0), 16x16 precincts, three resolutions
	"region-offset-97.j2k",        // 9/7, 48x40 at (13,7), 8x8 precincts, four resolutions
	"region-offset-64.j2k",        // 5/3, 48x40 at (64,64), 16x16 precincts, three resolutions
	"region-offset-420-tiles.j2k", // 5/3, 60x60 at (14,6), 4:2:0, tiles of 44x50, 8x8 precincts
	"lead-tiles.j2k",              // 5/3, 30x20 at (7,3), subsampled 3x2, 2x5 and 1x1, tiles of 9x7, 4x4 precincts
	"tpl-plt-sop-tiles.j2k",       // 5/3, two tiles, a tile-part to a layer
	"c420-tiles30-RPCL-plt.j2k",   // 4:2:0 in 30x30 tiles
	"edge-top-RPCL.j2c",           // OpenJPH's: 4:2:0, ending at 2^31-1, the last coordinate there is
}

// TestPacketsForRegionAreWhatADecodeOfTheAreaNeeds empties every packet
// PacketsForRegion leaves out and decodes the area: the samples are those of a
// decode of the whole file, at every resolution, and the decode takes the same
// rectangle. The query used to leave out the precincts the wavelet filter
// reaches into, and to count from the reference grid's corner, so that for an
// image at (64,64) the packets of its first corner were none.
//
// That it returns no more than it has to is shown by the filter's reach: a sample
// less on either side, for either filter, and this fails. For one area in
// several each precinct returned is left out in turn, and those the area comes
// out the same without are counted: a coefficient can be too small to show.
func TestPacketsForRegionAreWhatADecodeOfTheAreaNeeds(t *testing.T) {
	for _, name := range regionFixtures {
		cs := readOracle(t, name)
		idx, err := BuildPacketIndex(cs)
		if err != nil {
			t.Fatal(err)
		}
		m, err := DecodeMetadata(bytes.NewReader(cs))
		if err != nil {
			t.Fatal(err)
		}
		all := len(idx.AllAddresses())
		areas, fewest, needless := 0, all, 0
		for down := 0; down < 3; down++ {
			maxRes := idx.header.CodingStyle.NumResolutions() - 1 - down
			for _, size := range []int{1, 7, 16} {
				for y := 0; y < m.Height; y += 11 {
					for x := 0; x < m.Width; x += 13 {
						if underRaceDetector && (x/13+y/11)%5 != 0 {
							continue
						}
						area := image.Rect(x, y, x+size, y+size)
						cfg := &Config{DecodeArea: &area, ReduceResolution: down}
						want, err := DecodeFloatConfig(bytes.NewReader(cs), cfg)
						if err != nil {
							continue // no sample of the reduced image is in it
						}
						areas++
						asked := maxRes
						if down == 0 && size == 7 {
							asked = -1
						}
						got := map[PacketAddress]bool{}
						for _, a := range idx.PacketsForRegion(x, y, x+size, y+size, asked) {
							got[a] = true
						}
						fewest = min(fewest, len(got))
						kept := func(drop PacketAddress) *FloatImage {
							img, err := DecodeFloatConfig(bytes.NewReader(packetsEmptied(t, cs, idx, func(a PacketAddress) bool {
								return !got[a] || samePrecinct(a, drop)
							})), cfg)
							if err != nil {
								t.Fatalf("%s, %v, %d down: %v", name, area, down, err)
							}
							return img
						}
						if !sameImage(kept(PacketAddress{Tile: 1<<16 - 1}), want) {
							t.Fatalf("%s, %v, %d down: with the %d of %d packets PacketsForRegion returns, the area is not the file's",
								name, area, down, len(got), all)
						}
						if size == 1 && areas%5 == 0 {
							for a := range got {
								if a.Layer == 0 && sameImage(kept(a), want) {
									needless++
								}
							}
						}
					}
				}
			}
		}
		t.Logf("%s: %d areas, from as few as %d of its %d packets; %d precincts returned changed nothing", name, areas, fewest, all, needless)
		if areas == 0 || fewest >= all {
			t.Errorf("%s: %d areas, and none was made from fewer than all %d packets", name, areas, all)
		}
	}
}

// TestPacketsForRegionOutsideTheImage: an empty area and one outside the image
// need nothing, and one partly outside what the part inside does.
func TestPacketsForRegionOutsideTheImage(t *testing.T) {
	idx, err := BuildPacketIndex(readOracle(t, "region-offset-97.j2k")) // 48x40
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range [][4]int{{3, 3, 3, 9}, {9, 9, 3, 3}, {48, 0, 60, 40}, {-9, 0, 0, 40}, {0, 40, 48, 1 << 30}, {-1 << 31, -1 << 31, -1, -1}} {
		if got := idx.PacketsForRegion(r[0], r[1], r[2], r[3], -1); len(got) != 0 {
			t.Errorf("%v needs %d packets; there is nothing of the image in it", r, len(got))
		}
	}
	whole := idx.PacketsForRegion(-1<<31, -1<<31, 1<<31-1, 1<<31-1, -1)
	if len(whole) != len(idx.AllAddresses()) {
		t.Errorf("the whole image and more needs %d packets of %d", len(whole), len(idx.AllAddresses()))
	}
	in, over := idx.PacketsForRegion(40, 30, 48, 40, -1), idx.PacketsForRegion(40, 30, 90, 90, -1)
	if len(in) == 0 || len(in) != len(over) {
		t.Errorf("the corner needs %d packets, and an area past it %d", len(in), len(over))
	}
}

// TestPacketRangesAreTheRealBytes pins Range against the codestream itself: the
// offset and length must name exactly the bytes GetPacket returns. An index
// whose ranges are plausible but off by a header is worse than no index, since
// a ranged read would silently fetch the wrong packet.
func TestPacketRangesAreTheRealBytes(t *testing.T) {
	cs := encodeRegionFixture(t, 128, 5, 3)
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatalf("BuildPacketIndex: %v", err)
	}
	checked := 0
	for _, a := range idx.AllAddresses() {
		r, ok := idx.Range(a)
		if !ok {
			continue
		}
		want, err := idx.GetPacket(a)
		if err != nil {
			t.Fatalf("GetPacket(%v): %v", a, err)
		}
		if r.Offset < 0 || r.Offset+r.Length > len(cs) {
			t.Fatalf("packet %v range %d+%d falls outside the %d-byte codestream",
				a, r.Offset, r.Length, len(cs))
		}
		if got := cs[r.Offset : r.Offset+r.Length]; !bytes.Equal(got, want) {
			t.Fatalf("packet %v: the bytes at offset %d differ from the packet's own data",
				a, r.Offset)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no packet had a range; the index recorded nothing to check")
	}
	t.Logf("%d packet ranges match the codestream byte for byte", checked)
}
