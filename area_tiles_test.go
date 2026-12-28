package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// A decode area costs the tiles it reaches and not the image (defect 155). The
// tests here hold the two halves of that: a tile left out changes no sample,
// and what is built is the tiles reached, held to the sample limit.

// areaGridFiles are files of the reference encoders, 60x52 at (14, 6) in tiles
// of 21x19 from (9, 5), so that no corner is a multiple of anything and twelve
// tiles cover the image (testdata/README). Four are Part 1,
// with a component subsampled 2x2 or a component transform in each wavelet,
// and two are HT. The subsampled component is the third and not the second
// because opj_decompress takes the latter for sYCC and converts it.
var areaGridFiles = []struct {
	file  string
	sub   int // XRsiz and YRsiz of the third component
	lossy bool
}{
	{"area-sub.j2k", 2, false},
	{"area-sub-97.j2k", 2, true},
	{"area-rct.j2k", 1, false},
	{"area-ict.j2k", 1, true},
	{"area-ht-rct.j2c", 1, false},
	{"area-ht-ict.j2c", 1, true},
}

const (
	areaGridW, areaGridH         = 60, 52
	areaGridX, areaGridY         = 14, 6
	areaGridTileX, areaGridTileY = 9, 5
	areaGridTileW, areaGridTileH = 21, 19
	areaGridLevels               = 2
)

// gridAreas returns the areas asked for: every column and every row by itself,
// which is each side of every tile edge, each tile, and the 2x2 and the 12x12
// samples about each point where four tiles meet.
func gridAreas() []image.Rectangle {
	var out []image.Rectangle
	full := image.Rect(0, 0, areaGridW, areaGridH)
	for x := 0; x < areaGridW; x++ {
		out = append(out, image.Rect(x, 0, x+1, areaGridH))
	}
	for y := 0; y < areaGridH; y++ {
		out = append(out, image.Rect(0, y, areaGridW, y+1))
	}
	for ty := areaGridTileY - areaGridY; ty < areaGridH; ty += areaGridTileH {
		for tx := areaGridTileX - areaGridX; tx < areaGridW; tx += areaGridTileW {
			out = append(out, image.Rect(tx, ty, tx+areaGridTileW, ty+areaGridTileH).Intersect(full))
			if tx > 0 && ty > 0 {
				out = append(out, image.Rect(tx-1, ty-1, tx+1, ty+1), image.Rect(tx-6, ty-6, tx+6, ty+6).Intersect(full))
			}
		}
	}
	return out
}

// reducedArea is where an area of an image at (ox, oy) is in the image r
// levels down (ISO/IEC 15444-1 Equation B-14).
func reducedArea(a image.Rectangle, ox, oy, r int) image.Rectangle {
	up := func(v int) int { return (v + 1<<uint(r) - 1) >> uint(r) }
	return image.Rect(up(ox+a.Min.X)-up(ox), up(oy+a.Min.Y)-up(oy), up(ox+a.Max.X)-up(ox), up(oy+a.Max.Y)-up(oy))
}

// cut returns a rectangle of the planes.
func (p areaPlanes) cut(r image.Rectangle) areaPlanes {
	out := areaPlanes{w: r.Dx(), h: r.Dy()}
	for _, plane := range p.planes {
		var c []float64
		for y := r.Min.Y; y < r.Max.Y; y++ {
			c = append(c, plane[y*p.w+r.Min.X:y*p.w+r.Max.X]...)
		}
		out.planes = append(out.planes, c)
	}
	return out
}

// TestAnAreaInTilesIsThatPartOfTheFullDecode holds every area of gridAreas, at
// every reduction, to the same rectangle of the decode of the whole image,
// sample for sample, in Decode and in the planar decodes.
//
// The columns by themselves are where a tile is easily left out wrongly. A
// subsampled sample covers two columns from an even one, so the last of a tile
// that ends at an odd column is written into the first column of the next
// tile, and an area of that column alone needs both.
//
// Under the race detector it is one area in twenty-one, another at each
// reduction. Each is decoded on one goroutine, in which the detector has
// nothing to find; what that build still holds is that pooled buffers
// overwritten at their return change no sample. Every area is decoded without
// it.
func TestAnAreaInTilesIsThatPartOfTheFullDecode(t *testing.T) {
	for _, f := range areaGridFiles {
		cs := readOracle(t, f.file)
		for _, entry := range []areaEntry{areaImage, areaFloat} {
			for r := 0; r <= areaGridLevels; r++ {
				full, err := entry.decode(cs, &Config{ReduceResolution: r})
				if err != nil {
					t.Fatalf("%s, %s, %d down: %v", f.file, entry.name, r, err)
				}
				none := 0
				for i, a := range gridAreas() {
					if underRaceDetector && i%21 != r {
						continue // one in twenty-one of them reach the same statements
					}
					name := fmt.Sprintf("%s, %s, %d down, area %v", f.file, entry.name, r, a)
					got, err := entry.decode(cs, &Config{ReduceResolution: r, DecodeArea: &a})
					want := reducedArea(a, areaGridX, areaGridY, r)
					if want.Empty() {
						none++
						if !refusesArea(err, a, r) {
							t.Errorf("%s: %v; no sample is there", name, err)
						}
						continue
					}
					if err != nil {
						t.Fatalf("%s: %v", name, err)
					}
					requireAreaPlanes(t, name, got, full.cut(want))
				}
				if (none > 0) != (r > 0) {
					t.Errorf("%s, %d down: %d areas hold no sample", f.file, r, none)
				}
				if t.Failed() {
					return
				}
			}
		}
	}
}

// TestOpenJPEGDecodesTheSameAreaInTiles holds areas of the same files to
// opj_decompress -d -r, which leaves out the tiles an area does not reach too.
// It takes the area on the reference grid and writes each component on its own
// grid.
//
// The HT files are held to the area cut from its decode of the whole image.
// With -d, OpenJPEG 2.5.4 returns other samples than its own decode of the
// whole for an area inside an HT tile: all 80 of each component of
// area-ht-rct.j2c from (20,20) to (28,30), where the decode of the whole is the
// source exactly.
func TestOpenJPEGDecodesTheSameAreaInTiles(t *testing.T) {
	tool := openJPEG(t)
	for _, f := range areaGridFiles {
		cs := readOracle(t, f.file)
		in := filepath.Join(t.TempDir(), "in"+filepath.Ext(f.file))
		if err := os.WriteFile(in, cs, 0o644); err != nil {
			t.Fatal(err)
		}
		tolerance, compared := 0.0, 0
		if f.lossy {
			tolerance = 1
		}
		for _, a := range []image.Rectangle{
			image.Rect(0, 0, 16, 18),   // the first tile, all of it
			image.Rect(20, 20, 28, 30), // inside one
			image.Rect(10, 12, 22, 24), // over four
			image.Rect(16, 0, 17, 52),  // the column after a tile's edge
			image.Rect(5, 40, 58, 52),  // the last row of tiles
		} {
			for r := 0; r <= areaGridLevels; r++ {
				want := reducedArea(a, areaGridX, areaGridY, r)
				if want.Empty() {
					continue
				}
				got, err := areaFloat.decode(cs, &Config{ReduceResolution: r, DecodeArea: &a})
				if err != nil {
					t.Fatalf("%s, %v, %d down: %v", f.file, a, r, err)
				}
				dir := t.TempDir()
				args := []string{"-i", in, "-o", filepath.Join(dir, "o.pgx"), "-r", fmt.Sprint(r)}
				ht := strings.HasPrefix(f.file, "area-ht")
				if !ht {
					args = append(args, "-d", fmt.Sprintf("%d,%d,%d,%d",
						a.Min.X+areaGridX, a.Min.Y+areaGridY, a.Max.X+areaGridX, a.Max.Y+areaGridY))
				}
				text, err := exec.Command(tool, args...).CombinedOutput()
				if err != nil {
					// OpenJPEG refuses an area where a component has no sample.
					if f.sub > 1 && a.Dx() == 1 {
						continue
					}
					t.Fatalf("opj_decompress, %s, %v, %d down: %v\n%s", f.file, a, r, err, text)
				}
				x0, y0 := codestream.CeilShift(areaGridX+a.Min.X, r), codestream.CeilShift(areaGridY+a.Min.Y, r)
				for c, plane := range got.planes {
					sub := 1
					if c == 2 {
						sub = f.sub
					}
					ref, w, h, err := readPGX(filepath.Join(dir, fmt.Sprintf("o_%d.pgx", c)))
					if err != nil {
						t.Fatal(err)
					}
					for i, v := range ref {
						// The sample's own place on the reference grid.
						x, y := (ceilDivInt(x0, sub)+i%w)*sub-x0, (ceilDivInt(y0, sub)+i/w)*sub-y0
						if ht {
							if x, y = i%w-want.Min.X, i/w-want.Min.Y; !image.Pt(x, y).In(image.Rect(0, 0, got.w, got.h)) {
								continue
							}
						}
						if x >= got.w || y >= got.h {
							t.Fatalf("%s, %v, %d down: component %d is %dx%d from OpenJPEG, and the area %dx%d", f.file, a, r, c, w, h, got.w, got.h)
						}
						if diff := plane[y*got.w+x] - float64(v); diff > tolerance || diff < -tolerance {
							t.Fatalf("%s, %v, %d down: component %d at (%d,%d) is %v, and %d from OpenJPEG", f.file, a, r, c, x, y, plane[y*got.w+x], v)
						}
						compared++
					}
				}
			}
		}
		t.Logf("%s: %d samples compared", f.file, compared)
		if compared < 3000 {
			t.Errorf("%s: %d samples compared", f.file, compared)
		}
	}
}

// TestTheTilesAnAreaReachesAreTheOnesBuiltAndCounted works out which
// tile-components an area reaches sample by sample, by where each sample is
// written, and requires the tile decoder to build those and no other, and the
// count held to the limit to be theirs. The grids are random and small, with
// offsets, subsampling to 5 and reductions to 3.
func TestTheTilesAnAreaReachesAreTheOnesBuiltAndCounted(t *testing.T) {
	rng := rand.New(rand.NewSource(155))
	built, outside := 0, 0
	for n := 0; n < 400; n++ {
		s := baseHeader(1, 1)
		s.xtosiz, s.ytosiz = uint32(rng.Intn(9)), uint32(rng.Intn(9))
		s.xtsiz, s.ytsiz = uint32(3+rng.Intn(12)), uint32(3+rng.Intn(12))
		s.xosiz, s.yosiz = s.xtosiz+uint32(rng.Intn(int(s.xtsiz))), s.ytosiz+uint32(rng.Intn(int(s.ytsiz)))
		w, h := 8+rng.Intn(30), 8+rng.Intn(30)
		s.xsiz, s.ysiz, s.comps = s.xosiz+uint32(w), s.yosiz+uint32(h), 3
		sub := [3][2]uint8{{1, 1}, {uint8(1 + rng.Intn(5)), uint8(1 + rng.Intn(5))}, {2, uint8(1 + rng.Intn(2))}}
		s.sub = func(c int) (uint8, uint8) { return sub[c][0], sub[c][1] }
		x, y, reduce := rng.Intn(w), rng.Intn(h), rng.Intn(4)
		area := image.Rect(x, y, x+1+rng.Intn(8), y+1+rng.Intn(8))

		d := newDecoder(bytes.NewReader(s.codestream()))
		if err := d.readHeaders(); err != nil {
			t.Fatal(err)
		}
		cfg := &Config{DecodeArea: &area}
		if decodeRegion(cfg, d.header, reduce).Empty() {
			continue
		}
		if _, _, err := d.takeArea(cfg, reduce, 0, 0); err != nil {
			t.Fatal(err)
		}
		ox, oy := codestream.CeilShift(int(s.xosiz), reduce), codestream.CeilShift(int(s.yosiz), reduce)
		td := d.newTileDecoder(d.header, reduce)
		sum := uint64(0)
		for tile := 0; tile < int(d.header.NumTilesX*d.header.NumTilesY); tile++ {
			if err := td.InitTileOf(tile, []int{0, 1, 2}); err != nil {
				t.Fatal(err)
			}
			for c, tc := range td.Tile().Components {
				dx, dy := int(sub[c][0]), int(sub[c][1])
				// The component's first column and row are written on
				// what of the image is before them too.
				x0, y0 := tc.X0*dx, tc.Y0*dy
				if tc.X0 == codestream.CeilShift(ceilDivInt(int(s.xosiz), dx), reduce) {
					x0 = ox
				}
				if tc.Y0 == codestream.CeilShift(ceilDivInt(int(s.yosiz), dy), reduce) {
					y0 = oy
				}
				inside := false
				for y := y0; y < tc.Y1*dy && tc.X0 < tc.X1; y++ {
					for x := x0; x < tc.X1*dx && tc.Y0 < tc.Y1; x++ {
						inside = inside || image.Pt(x-ox, y-oy).In(*d.region)
					}
				}
				if inside != (tc.Data != nil) {
					t.Fatalf("case %d, tile %d component %d at [%d,%d)x[%d,%d) subsampled %dx%d: built %v, and it has a sample in %v of the image at (%d,%d): %v",
						n, tile, c, tc.X0, tc.X1, tc.Y0, tc.Y1, dx, dy, tc.Data != nil, *d.region, ox, oy, inside)
				}
				if inside {
					sum += uint64((tc.X1 - tc.X0) * (tc.Y1 - tc.Y0))
					built++
				} else {
					outside++
				}
			}
		}
		if got := d.reachedSamples(reduce); got != sum {
			t.Fatalf("case %d: %d samples are counted, and %d are built", n, got, sum)
		}
	}
	if built < 1000 || outside < 1000 {
		t.Errorf("%d tile-components built and %d left out; both have to be common for this to test the line between", built, outside)
	}
}

// repeatedTile encodes one tile of side by side samples and repeats its
// tile-part over an image of n by n such tiles. The side is a multiple of every
// partition the file has, so the tiles are all the first one's.
func repeatedTile(t *testing.T, side, n int, o Options) (cs []byte, tile *image.Gray) {
	t.Helper()
	tile = image.NewGray(image.Rect(0, 0, side, side))
	for i := range tile.Pix {
		x, y := i%side, i/side
		tile.Pix[i] = uint8(x/3 + y/5 ^ (x*y)>>9)
	}
	o.Format, o.NumResolutions = FormatJ2K, 4
	var buf bytes.Buffer
	if err := Encode(&buf, tile, &o); err != nil {
		t.Fatal(err)
	}
	one := buf.Bytes()
	siz, sot := bytes.Index(one, []byte{0xFF, 0x51}), firstSOT(one)
	part := one[sot : len(one)-2]
	binary.BigEndian.PutUint32(part[6:], uint32(len(part)))
	cs = append(cs, one[:sot]...)
	binary.BigEndian.PutUint32(cs[siz+6:], uint32(side*n))
	binary.BigEndian.PutUint32(cs[siz+10:], uint32(side*n))
	for i := 0; i < n*n; i++ {
		at := len(cs)
		cs = append(cs, part...)
		binary.BigEndian.PutUint16(cs[at+4:], uint16(i))
	}
	return append(cs, 0xFF, 0xD9), tile
}

// TestAnAreaOfAnImagePastTheLimitIsDecoded decodes areas of complete files of
// 16,640 by 16,640 samples, 2^28 and 8 million more, in tiles of 256: inside
// one tile and over four, in the far corner, at full size and reduced.
//
// Under the race detector it is one decode in three, of both coders, both areas
// and every reduction between them. Each is one goroutine, in which the detector
// has nothing to find; what that build still holds is that pooled buffers
// overwritten at their return change no sample. All are made without it.
func TestAnAreaOfAnImagePastTheLimitIsDecoded(t *testing.T) {
	const side, n = 256, 65
	tried := 0
	for _, o := range []Options{{Lossless: true}, {Lossless: true, HighThroughput: true}} {
		cs, tile := repeatedTile(t, side, n, o)
		one, _ := repeatedTile(t, side, 1, o)
		if _, err := Decode(bytes.NewReader(cs)); err == nil || !strings.Contains(err.Error(), "more than the 268435456 samples a codestream of any length can justify") {
			t.Fatalf("HT %v: a decode of the whole image: %v", o.HighThroughput, err)
		}
		for _, a := range []image.Rectangle{
			image.Rect(16600, 16600, 16632, 16632),
			image.Rect(33*side-16, 40*side-16, 33*side+16, 40*side+16),
		} {
			for r := 0; r <= 3; r++ {
				if tried++; underRaceDetector && tried%3 != 1 {
					continue
				}
				got, err := DecodeConfig(bytes.NewReader(cs), &Config{DecodeArea: &a, ReduceResolution: r})
				if err != nil {
					t.Fatalf("HT %v, %v, %d down: %v", o.HighThroughput, a, r, err)
				}
				ref, err := DecodeConfig(bytes.NewReader(one), &Config{ReduceResolution: r})
				if err != nil {
					t.Fatal(err)
				}
				g, want := got.(*image.Gray), ref.(*image.Gray)
				if r == 0 && !bytes.Equal(want.Pix, tile.Pix) {
					t.Fatal("the tile by itself does not decode to its source")
				}
				if g.Rect.Dx() != 32>>r || g.Rect.Dy() != 32>>r {
					t.Fatalf("HT %v, %v, %d down: %v", o.HighThroughput, a, r, g.Rect)
				}
				for y := 0; y < 32>>r; y++ {
					for x := 0; x < 32>>r; x++ {
						if v := want.GrayAt((a.Min.X>>r+x)%(side>>r), (a.Min.Y>>r+y)%(side>>r)); g.GrayAt(x, y) != v {
							t.Fatalf("HT %v, %v, %d down: (%d,%d) is %v, want %v", o.HighThroughput, a, r, x, y, g.GrayAt(x, y), v)
						}
					}
				}
			}
		}
	}
}

// TestAnAreaOfALargeHeaderCostsTheTilesItReaches is the ceiling on what a
// header can make an area decode build. The first headers are of 65,536 by
// 65,536 samples in 4,096 tiles, each with an empty packet: 61 KB that took 82
// seconds and allocated 17 GiB when every tile was built. With the tiles
// reached and no other they allocate 6 to 46 MiB. The others are refused, and
// before anything is built.
func TestAnAreaOfALargeHeaderCostsTheTilesItReaches(t *testing.T) {
	tiled := func(side, tile uint32, change func(s *headerSpec)) headerSpec {
		s := baseHeader(side, side)
		s.xtsiz, s.ytsiz, s.data = tile, tile, []byte{0}
		s.tiles = int((side + tile - 1) / tile * ((side + tile - 1) / tile))
		if change != nil {
			change(&s)
		}
		return s
	}
	const mib = 1 << 20
	at := func(x, y, n int) image.Rectangle { return image.Rect(x, y, x+n, y+n) }
	for _, c := range []struct {
		name    string
		spec    headerSpec
		area    image.Rectangle
		reduce  int
		most    uint64 // bytes allocated in all, before the race detector's scale
		refused string
	}{
		{"one tile of 4,096", tiled(65536, 1024, nil), at(0, 0, 32), 0, 16 * mib, ""},
		{"the area a tile", tiled(65536, 1024, nil), at(1024, 1024, 1024), 0, 40 * mib, ""},
		{"three levels down", tiled(65536, 1024, nil), at(33000, 33000, 32), 3, 12 * mib, ""},
		{"33 resolutions in the smallest precincts", tiled(65536, 1024, func(s *headerSpec) {
			s.levels, s.precincts = 32, smallestPrecincts(32)
		}), at(33000, 33000, 32), 0, 48 * mib, ""},
		{"three components and the 9-7", tiled(65536, 1024, func(s *headerSpec) { s.comps, s.lossy = 3, true }), at(33000, 33000, 32), 0, 96 * mib, ""},
		{"one tile of the whole image", tiled(16385, 16385, nil), at(0, 0, 32), 0, mib,
			"the tiles Config.DecodeArea reaches have 268468225 samples between them with Config.ReduceResolution 0, more than the 268435456 a decode may hold: a tile is decoded whole, and this image's are up to 16385x16385"},
		{"the largest tile", tiled(1<<31-1, 1<<31-1, nil), at(0, 0, 32), 3, mib,
			"the tiles Config.DecodeArea reaches have 72057594037927936 samples"},
		{"four tiles, each the limit", tiled(32768, 16384, nil), at(16383, 16383, 2), 0, mib,
			"the tiles Config.DecodeArea reaches have 1073741824 samples"},
		{"16,384 components of 1,024x1,024", tiled(1024, 1024, func(s *headerSpec) { s.comps = 16384 }), at(0, 0, 32), 0, 8 * mib,
			"the tiles Config.DecodeArea reaches have 17179869184 samples"},
		{"an area past the limit itself", tiled(65536, 1024, nil), at(0, 0, 16385), 0, 4 * mib,
			"1 component planes of 16385x16385, the size of Config.DecodeArea with Config.ReduceResolution 0, are more than the 268435456 samples"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cs := c.spec.codestream()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			var err error
			underHeapGuard(c.name, 512*mib, func() {
				_, err = DecodeFloatConfig(bytes.NewReader(cs), &Config{DecodeArea: &c.area, ReduceResolution: c.reduce, Tolerance: Tolerant})
			})
			runtime.ReadMemStats(&after)
			grew := after.TotalAlloc - before.TotalAlloc
			t.Logf("%s: %d bytes of codestream, %.1f MiB allocated in all", c.name, len(cs), float64(grew)/mib)
			if c.refused == "" && err != nil || c.refused != "" && (err == nil || !strings.Contains(err.Error(), c.refused)) {
				t.Errorf("%s: %v; want %q", c.name, err, c.refused)
			}
			if grew > c.most*allocBudgetScale {
				t.Errorf("%s: %d MiB allocated, and it is allowed %d", c.name, grew/mib, c.most*allocBudgetScale/mib)
			}
		})
	}
}

// TestDamageOutsideTheAreaIsStillFound: the packets of a tile the area does not
// reach are read, so a decode of an area refuses what a decode of the image
// does, and a tolerant one reports it. The damage is in the last of four tiles
// and the area in the first.
func TestDamageOutsideTheAreaIsStillFound(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 64, 64))
	for i := range img.Pix {
		img.Pix[i] = uint8(i*i>>5 ^ i*31)
	}
	var buf bytes.Buffer
	if err := Encode(&buf, img, &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 3, TileSize: image.Pt(32, 32), EnableSOP: true}); err != nil {
		t.Fatal(err)
	}
	whole := buf.Bytes()
	area := image.Rect(4, 4, 20, 20)

	damaged := append([]byte(nil), whole...)
	last := bytes.LastIndex(damaged, []byte{0xFF, 0x91, 0, 4})
	for i := last + 6; i < last+12; i++ {
		damaged[i] ^= 0x55
	}
	for _, c := range []struct {
		name string
		cs   []byte
		is   error
	}{
		{"a damaged packet", damaged, nil},
		{"a file cut short", whole[:len(whole)-40], ErrTruncated},
	} {
		if _, err := Decode(bytes.NewReader(c.cs)); err == nil {
			t.Fatalf("%s: a decode of the image does not refuse it, so it tests nothing", c.name)
		}
		_, err := DecodeConfig(bytes.NewReader(c.cs), &Config{DecodeArea: &area})
		if err == nil || c.is != nil && !errors.Is(err, c.is) {
			t.Errorf("%s: a decode of an area of another tile: %v", c.name, err)
		}
		var report Report
		got, err := DecodeConfig(bytes.NewReader(c.cs), &Config{DecodeArea: &area, Tolerance: Tolerant, Report: &report})
		if err != nil || len(report.Tolerated) == 0 {
			t.Fatalf("%s: a tolerant decode of the area: %v, %d reported", c.name, err, len(report.Tolerated))
		}
		for y := 0; y < area.Dy(); y++ {
			for x := 0; x < area.Dx(); x++ {
				if v := img.GrayAt(area.Min.X+x, area.Min.Y+y); got.(*image.Gray).GrayAt(x, y) != v {
					t.Fatalf("%s: (%d,%d) is not the source's", c.name, x, y)
				}
			}
		}
	}
}

// TestAnAreaBesideATileThatPasses32BitsIsStillThatPartOfTheDecode is a file of
// two tiles under the reversible color transform. The wavelet synthesis of one
// passes 32 bits, which no encoder's file does, and has a decode of the image
// carry its samples in 64 bits from there on (rctDecode). An area of the other
// tile, whose own samples come up to the ends of 32 bits, does not build the
// first and stays in 32. The samples have to be the same, those of the decode
// of the image and those worked out in 64 bits: mct.InverseRCT computes in 64
// and holds each result to int32, which is what the other path does.
func TestAnAreaBesideATileThatPasses32BitsIsStillThatPartOfTheDecode(t *testing.T) {
	const most = 1<<31 - 1
	fits := func(planes [][]int64) bool {
		for _, p := range planes {
			for _, v := range p {
				if v != int64(int32(v)) {
					return false
				}
			}
		}
		return true
	}
	r := rand.New(rand.NewSource(31))
	held := 0
	for _, prec := range []int{8, 16, 31} {
		for _, signed := range []bool{false, true} {
			for trial := 0; trial < 24; trial++ {
				// The reached tile's lowpass is near the ends and its
				// highpass nothing. The other's are both near the ends.
				tile := func(detail int) rangeSpec {
					s := rangeSpec{prec: prec, signed: signed, levels: 1, rct: true, guard: 2}
					for c := 0; c < 3; c++ {
						bands := make([][]int32, 4)
						for b := range bands {
							for i := 0; i < 4; i++ {
								v := int32(most - r.Intn(1<<uint(4+trial)))
								if b > 0 {
									v *= int32(detail)
								}
								if r.Intn(2) == 0 {
									v = -v
								}
								bands[b] = append(bands[b], v)
							}
						}
						s.bands = append(s.bands, bands)
					}
					return s
				}
				near, past := tile(0), tile(1)
				before := func(s rangeSpec) [][]int64 { s.rct = false; return s.want() }
				if !fits(before(near)) || fits(before(past)) {
					t.Fatalf("%d bits, trial %d: the tiles are not one within 32 bits and one past them", prec, trial)
				}
				want := near.want()
				if !fits(want) {
					held++
				}
				for at := 0; at < 2; at++ { // where the reached tile is
					two := [2][]byte{near.codestream(nil), past.codestream(nil)}
					if at == 1 {
						two[0], two[1] = two[1], two[0]
					}
					sot := firstSOT(two[0])
					cs := append([]byte(nil), two[0][:len(two[0])-2]...)
					binary.BigEndian.PutUint32(cs[8:], 8) // Xsiz: SOC, SIZ, Lsiz and Rsiz are before it
					second := append([]byte(nil), two[1][sot:]...)
					second[5] = 1 // Isot
					cs = append(cs, second...)

					name := fmt.Sprintf("%d bits, signed %v, trial %d, tile %d", prec, signed, trial, at)
					decode := func(cfg *Config) areaPlanes {
						d := truncDecoder(t, cs)
						comps, w, h, err := d.decodePlanes(cfg)
						if err != nil {
							t.Fatalf("%s: %v", name, err)
						}
						p := areaPlanes{w: w, h: h}
						for _, comp := range comps {
							plane := make([]float64, len(comp))
							for i, v := range comp {
								plane[i] = float64(v)
							}
							p.planes = append(p.planes, plane)
						}
						return p
					}
					area := image.Rect(4*at, 0, 4*at+4, 4)
					got := decode(&Config{DecodeArea: &area})
					requireAreaPlanes(t, name+", against the decode of the image", got, decode(nil).cut(area))
					worked := areaPlanes{w: 4, h: 4}
					for _, p := range want {
						plane := make([]float64, len(p))
						for i, v := range p {
							plane[i] = float64(near.inRange(v))
						}
						worked.planes = append(worked.planes, plane)
					}
					requireAreaPlanes(t, name+", against the samples worked out", got, worked)
					if t.Failed() {
						return
					}
				}
			}
		}
	}
	if held == 0 {
		t.Error("no sample of a reached tile passes 32 bits in the color transform, so nothing was tested")
	}
}
