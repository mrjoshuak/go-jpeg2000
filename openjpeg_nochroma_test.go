package jpeg2000

// What Config.MatchOpenJPEG returns of a decode in which the color
// differences of a file opj_decompress converts as 4:2:0 or 4:2:2 have no row
// or no column: a decode area between two of their samples (record 193). A
// resolution at which they have none in the whole image is refused (defect 226).
//
// The option has no pairing for such a decode and returns the image a decode
// without it has, converted. opj_decompress 2.5.4 writes nothing of most of
// them. Of some areas of 4:2:0 with columns and no row, a resolution or more
// down, it writes one row, and of some of those the row or nothing by the
// order of the tile-parts in the codestream. That row is no picture of the
// file and the option is not held to it: it returns the same image of every
// such decode. Where the tools are on PATH they are held to writing only in
// that class, and to changing what they do with the order of the tiles.

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// nochromaFiles are the codestreams every decode with no sample of the color
// differences is asked of: three of opj_compress made for it, 4:2:0 of 8
// bits, and nolabel-422-off.j2k, 4:2:2 (testdata/README). The first is 5x7
// at (4,2) in tiles of 5x5 from (1,1), with two resolutions under it; the
// second 3x4 at (3,1) in one tile, with one; the third 6x11 at (0,6) in
// tiles of 10x8 from (0,5), with three.
var nochromaFiles = []unlabeledFile{
	{syccFile{"norow-420-tiles.j2k", 5, 7, image.Pt(4, 2), 2, 2, 8, 2, image.YCbCrSubsampleRatio420}, 8,
		"", opjImage, opjArgs("-F 5,7,3,8,u@1x1:2x2:2x2 -n 3 -d 4,2 -T 1,1 -t 5,5")},
	{syccFile{"norow-420-one.j2k", 3, 4, image.Pt(3, 1), 2, 2, 3, 1, image.YCbCrSubsampleRatio420}, 8,
		"", opjImage, opjArgs("-F 3,4,3,8,u@1x1:2x2:2x2 -n 2 -d 3,1")},
	{syccFile{"norow-420-deep.j2k", 6, 11, image.Pt(0, 6), 2, 2, 16, 3, image.YCbCrSubsampleRatio420}, 8,
		"", opjImage, opjArgs("-F 6,11,3,8,u@1x1:2x2:2x2 -n 4 -d 0,6 -T 0,5 -t 10,8")},
	{syccFile{"nolabel-422-off.j2k", 13, 7, image.Pt(1, 0), 2, 1, 45, 1, image.YCbCrSubsampleRatio444}, 8,
		"nolabel-422-off.ppm", opjImage, opjArgs("-F 13,7,3,8,u@1x1:2x1:2x1 -n 2 -d 1,0")},
}

// nochromaOrdered is a codestream of six tiles, 4:2:0 of 12x12 at (6,5) in
// tiles of 5x11 from (3,3) with two resolutions under it, and
// nochromaSwapped the same tile-parts with those of the last two tiles in
// each other's place, no byte of either changed. nochromaFlips are two
// decodes with a column and no row of the color differences of which
// opj_decompress 2.5.4 writes a row from the one file and nothing from the
// other; writes is what it does with the first.
var nochromaOrdered = unlabeledFile{syccFile{"nochroma-g80.j2k", 12, 12, image.Pt(6, 5), 2, 2, 36, 2, image.YCbCrSubsampleRatio420}, 8,
	"", opjImage, opjArgs("-F 12,12,3,8,u@1x1:2x2:2x2 -n 3 -d 6,5 -T 3,3 -t 5,11")}

const nochromaSwapped = "nochroma-g80-swapped.j2k"

var nochromaFlips = []struct {
	area   image.Rectangle // as Config.DecodeArea has it: -d has the image's offset added
	reduce int
	writes bool
}{
	{image.Rect(2, 4, 10, 10), 2, true},  // -r 2 -d 8,9,16,15
	{image.Rect(3, 4, 11, 11), 2, false}, // -r 2 -d 9,9,17,16
}

// nochromaRequest is a decode of a file in which the luma has a sample and
// the color differences have no row or no column.
type nochromaRequest struct {
	area   image.Rectangle // as Config.DecodeArea has it
	reduce int
	width  int  // of the image decoded
	column bool // the color differences have a column there, and so no row
}

// nochromaRequests returns every such decode of the file, at each resolution
// it has.
func nochromaRequests(f unlabeledFile) []nochromaRequest {
	var out []nochromaRequest
	for reduce := 0; reduce <= f.levels; reduce++ {
		for x0 := 0; x0 < f.w; x0++ {
			for x1 := x0 + 1; x1 <= f.w; x1++ {
				for y0 := 0; y0 < f.h; y0++ {
					for y1 := y0 + 1; y1 <= f.h; y1++ {
						part := image.Rect(x0, y0, x1, y1)
						maxw, maxh, cw, ch, _ := opjSizes(part.Add(f.off), f.dx, f.dy, reduce)
						if maxw == 0 || maxh == 0 || cw > 0 && ch > 0 {
							continue
						}
						out = append(out, nochromaRequest{area: part, reduce: reduce, width: maxw, column: cw > 0})
					}
				}
			}
		}
	}
	return out
}

// tilesInOrder returns a codestream with its tile-parts in the order of the
// tile numbers given, each moved whole. Every tile has one tile-part, as
// opj_compress writes them.
func tilesInOrder(t *testing.T, cs []byte, order []int) []byte {
	t.Helper()
	at, _ := mainSegment(t, cs, codestream.SOT)
	out, parts := append([]byte(nil), cs[:at]...), map[int][]byte{}
	for at+12 <= len(cs) && cs[at] == 0xFF && cs[at+1] == 0x90 {
		tile, psot := int(binary.BigEndian.Uint16(cs[at+4:])), int(binary.BigEndian.Uint32(cs[at+6:]))
		if parts[tile] != nil || psot < 12 || at+psot > len(cs) {
			t.Fatalf("tile %d: a second tile-part, or a Psot of %d", tile, psot)
		}
		parts[tile] = cs[at : at+psot]
		at += psot
	}
	if !bytes.Equal(cs[at:], []byte{0xFF, 0xD9}) || len(order) != len(parts) {
		t.Fatalf("%d tile-parts for %d tiles, and %d bytes after them", len(parts), len(order), len(cs)-at)
	}
	for _, n := range order {
		out = append(out, parts[n]...)
	}
	return append(out, 0xFF, 0xD9)
}

// TestMatchOpenJPEGWithNoChromaSampleReturnsItsImageWhateverOpenJPEGWrites
// asks every decode area and resolution of four codestreams at which the
// luma has a sample and the color differences have no row or no column,
// 2,245 decodes: 1,598 with no column and 647 with columns and no row.
//
// Config.MatchOpenJPEG returns an image of each, from DecodeConfig and from
// DecodeConfigCost, of the codestream alone and in a file that calls it
// sRGB: the image of a decode without the option, converted with OpenJPEG's
// arithmetic, each pixel with the sample over it. That is the conversion of
// the planes DecodeFloatConfig returns of the same request, which are the
// area's part of those it returns of the whole image at that resolution.
// And of a fifth codestream, at its deepest resolution, 1,696 decodes, it is
// the same image with two of the tile-parts in each other's place.
//
// It is not what opj_decompress 2.5.4 writes of every one, and is not held
// to that. Where the tools are on PATH, opj_compress writes each codestream
// again and opj_decompress is asked each decode of three of the files and
// those of the deepest resolution of the fourth, 1,069. It writes nothing of
// the 748 with no column, of either subsampling, and nothing of 217 with no
// row. Of 104 with no row, all of 4:2:0 and a resolution or more down, it
// writes one row. And of the two decodes of nochromaFlips it writes a row
// from one order of the tile-parts and nothing from the other: the day a
// build of OpenJPEG stops doing that, this fails and says so.
//
// Under the race detector the option is asked one decode in nine. Each is on
// one goroutine, in which the detector has nothing to find; what that build
// still holds is that pooled buffers overwritten at their return change no
// sample of an area with no color difference. Every decode is asked without
// it, and opj_decompress is asked every one of its own with it and without.
func TestMatchOpenJPEGWithNoChromaSampleReturnsItsImageWhateverOpenJPEGWrites(t *testing.T) {
	// converted is the conversion of the planes of a request, which it holds to
	// the area's part of whole, the image at each resolution.
	converted := func(f unlabeledFile, whole []*FloatImage, file []byte, r nochromaRequest) []int {
		planes, err := DecodeFloatConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true, ReduceResolution: r.reduce, DecodeArea: &r.area})
		if err != nil || len(planes.Components) != 3 {
			t.Fatalf("DecodeFloatConfig of %v, %d down: %v", r.area, r.reduce, err)
		}
		corner := func(p image.Point) image.Point {
			return image.Pt(codestream.CeilShift(p.X, r.reduce), codestream.CeilShift(p.Y, r.reduce))
		}
		at, all := corner(f.off.Add(r.area.Min)).Sub(corner(f.off)), whole[r.reduce]
		for c, plane := range planes.Components {
			for i, v := range plane {
				if want := all.Components[c][(at.Y+i/planes.Width)*all.Width+at.X+i%planes.Width]; v != want {
					t.Fatalf("%s, area %v, %d down, component %d: sample %d is %v, and %v in the whole image", f.name, r.area, r.reduce, c, i, v, want)
				}
			}
		}
		ycc := make([][]int32, 3)
		for c := range ycc {
			for _, v := range planes.Components[c] {
				ycc[c] = append(ycc[c], int32(v))
			}
		}
		convertSYCCAsOpenJPEG(ycc, 8)
		return interleaved(ycc)
	}
	// wholes is the image of a file at each resolution.
	wholes := func(f unlabeledFile, file []byte) (out []*FloatImage) {
		for reduce := 0; reduce <= f.levels; reduce++ {
			g, err := DecodeFloatConfig(bytes.NewReader(file), &Config{ReduceResolution: reduce})
			if err != nil {
				t.Fatalf("%s, %d down: %v", f.name, reduce, err)
			}
			out = append(out, g)
		}
		return out
	}
	// returned holds the option's image of a request, of each file, to want.
	returned := func(what string, files map[string][]byte, r nochromaRequest, want []int) {
		for name, file := range files {
			cfg := &Config{MatchOpenJPEG: true, DecodeArea: &r.area, ReduceResolution: r.reduce}
			got, err := DecodeConfig(bytes.NewReader(file), cfg)
			cost, _, cerr := DecodeConfigCost(bytes.NewReader(file), cfg)
			if err != nil || cerr != nil {
				t.Fatalf("%s, %s, area %v, %d down: DecodeConfig says %v and DecodeConfigCost %v", what, name, r.area, r.reduce, err, cerr)
			}
			for _, m := range []image.Image{got, cost} {
				if n, _, _ := differing(imageColors(t, m, 8), want); n != 0 {
					t.Fatalf("%s, %s, area %v, %d down: the image is %v, and want %v", what, name, r.area, r.reduce, imageColors(t, m, 8), want)
				}
			}
		}
	}
	noColumn, noRow, asked := 0, 0, 0
	for _, f := range nochromaFiles {
		cs := f.codestream(t)
		files := map[string][]byte{"the codestream": cs, "sRGB": colorFile(t, "jp2 ", cs, enumColr(16))}
		whole := wholes(f, cs)
		for _, r := range nochromaRequests(f) {
			if r.column {
				noRow++
			} else {
				noColumn++
			}
			if asked++; underRaceDetector && asked%9 != 0 {
				continue
			}
			returned(f.name, files, r, converted(f, whole, cs, r))
		}
	}
	// The pair: one image whichever of two tile-parts comes first, and the
	// second file is the first with those two moved.
	ordered, swapped := nochromaOrdered.codestream(t), readOracle(t, nochromaSwapped)
	if again := tilesInOrder(t, ordered, []int{0, 1, 2, 3, 5, 4}); !bytes.Equal(again, swapped) || bytes.Equal(ordered, swapped) {
		t.Fatalf("%s is not %s with the tile-parts of its last two tiles in each other's place", nochromaSwapped, nochromaOrdered.name)
	}
	pair, flips, whole := 0, 0, wholes(nochromaOrdered, ordered)
	for _, r := range nochromaRequests(nochromaOrdered) {
		if r.reduce < nochromaOrdered.levels {
			continue
		}
		pair++
		for _, flip := range nochromaFlips {
			if flip.area == r.area && flip.reduce == r.reduce && r.column {
				flips++
			}
		}
		if asked++; underRaceDetector && asked%9 != 0 {
			continue
		}
		returned(nochromaOrdered.name, map[string][]byte{"the codestream": ordered, "its tile-parts in another order": swapped}, r, converted(nochromaOrdered, whole, ordered, r))
	}
	// The counts the comment and testdata/README give.
	if noColumn != 1598 || noRow != 647 || pair != 1696 || flips != len(nochromaFlips) {
		t.Errorf("%d decodes with no column of the color differences and %d with columns and no row, %d of the pair, %d of them the "+
			"ones the order decides; want 1598, 647, 1696 and %d", noColumn, noRow, pair, flips, len(nochromaFlips))
	}

	t.Run("opj_decompress", func(t *testing.T) {
		tool := openJPEG(t)
		compress, err := exec.LookPath("opj_compress")
		if err != nil {
			t.Skip("opj_compress is not on PATH")
		}
		dir := t.TempDir()
		// picture returns what opj_decompress writes of a request, nil
		// where it writes nothing, and what it prints.
		picture := func(cs []byte, off image.Point, area image.Rectangle, reduce int) ([]int, string) {
			in, out := filepath.Join(dir, "in.j2k"), filepath.Join(dir, "out.ppm")
			_ = os.Remove(out)
			if err := os.WriteFile(in, cs, 0o644); err != nil {
				t.Fatal(err)
			}
			on := area.Add(off)
			text, err := exec.Command(tool, "-i", in, "-o", out, "-r", fmt.Sprint(reduce),
				"-d", fmt.Sprintf("%d,%d,%d,%d", on.Min.X, on.Min.Y, on.Max.X, on.Max.Y)).CombinedOutput()
			if _, missing := os.Stat(out); err != nil || missing != nil {
				return nil, string(text)
			}
			_, _, _, _, rgb := readOracleRaster(t, out)
			return rgb, string(text)
		}
		for _, f := range append([]unlabeledFile{nochromaOrdered}, nochromaFiles...) {
			in, out := filepath.Join(dir, "in.raw"), filepath.Join(dir, "again.j2k")
			if err := os.WriteFile(in, f.raw(), 0o644); err != nil {
				t.Fatal(err)
			}
			if text, err := exec.Command(compress, append([]string{"-i", in, "-o", out}, f.args...)...).CombinedOutput(); err != nil {
				t.Fatalf("opj_compress %s: %v\n%s", strings.Join(f.args, " "), err, text[max(0, len(text)-600):])
			}
			if again, err := os.ReadFile(out); err != nil || !bytes.Equal(again, f.codestream(t)) {
				t.Errorf("opj_compress %s writes %d bytes that are not %s (%v)", strings.Join(f.args, " "), len(again), f.name, err)
			}
		}
		// What it does of each decode: nothing where the color differences
		// have no column, and nothing or one row where they have no row.
		noColumn, nothing, row := 0, 0, 0
		for _, f := range nochromaFiles {
			cs := f.codestream(t)
			for _, r := range nochromaRequests(f) {
				if f.name == "norow-420-deep.j2k" && r.reduce < f.levels {
					continue
				}
				rgb, text := picture(cs, f.off, r.area, r.reduce)
				switch {
				case rgb == nil && !r.column:
					noColumn++
				case rgb == nil:
					nothing++
				case !r.column || f.dy != 2 || r.reduce == 0 || len(rgb) != 3*r.width:
					t.Fatalf("%s, area %v, %d down: opj_decompress writes %d samples, where it writes only one row, of 4:2:0 a resolution "+
						"or more down with a column of the color differences\n%s", f.name, r.area, r.reduce, len(rgb), text[max(0, len(text)-400):])
				default:
					row++
				}
			}
		}
		if noColumn != 748 || nothing != 217 || row != 104 {
			t.Errorf("opj_decompress writes nothing of %d decodes with no column of the color differences and of %d with no row, and one row "+
				"of %d with no row; want 748, 217 and 104", noColumn, nothing, row)
		}
		// The order of the tile-parts decides.
		for _, flip := range nochromaFlips {
			first, text := picture(ordered, nochromaOrdered.off, flip.area, flip.reduce)
			second, _ := picture(swapped, nochromaOrdered.off, flip.area, flip.reduce)
			if (first != nil) != flip.writes || (second != nil) == flip.writes {
				t.Errorf("area %v, %d down: opj_decompress writes %d samples of %s and %d of %s, where it wrote a row of one and nothing of "+
					"the other: its picture no longer goes by the order of the tile-parts\n%s",
					flip.area, flip.reduce, len(first), nochromaOrdered.name, len(second), nochromaSwapped, text[max(0, len(text)-400):])
			}
		}
		t.Logf("%d decodes with no row or no column of the color differences: opj_decompress writes nothing of %d with no column and of %d "+
			"with no row, and one row of %d with no row", noColumn+nothing+row, noColumn, nothing, row)
	})
}
