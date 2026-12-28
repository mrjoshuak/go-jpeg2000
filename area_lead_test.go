package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// A component subsampled by n in an image whose offset is no multiple of n has
// its first sample up to n-1 columns or rows inside the image. Decode returned
// the places before it at the middle of the component's range, with no error
// (defect 180).

// leadFiles are OpenJPEG's (testdata/README), of tiles of a few samples.
var leadFiles = []struct {
	file       string
	sub        [3][2]int
	reductions int
	lossless   bool
	alike      bool // the components are, as their transform needs
}{
	{"lead-tiles.j2k", [3][2]int{{3, 2}, {2, 5}, {1, 1}}, 3, true, false},
	{"lead-empty.j2k", [3][2]int{{3, 2}, {2, 5}, {1, 1}}, 1, true, false},
	{"lead-rct.j2k", [3][2]int{{2, 3}, {2, 3}, {2, 3}}, 3, true, true},
	{"lead-ict.j2k", [3][2]int{{2, 3}, {2, 3}, {2, 3}}, 3, false, true},
}

// leadSource is the sample of component c at (x, y) of the component's own
// grid, which the files were made from.
func leadSource(c, x, y int) int {
	return (x*(37+c*22) + y*(91-c*30) + x*y*(c+3) + c*40 + 11) % 256
}

// leadAt is the coordinate, of a component subsampled by sub and reduced r
// levels, of the sample nearest before column or row i of the image, or of the
// first where there is none before it.
func leadAt(offset uint32, sub, r, i int) int {
	first := codestream.CeilShift(ceilDivInt(int(offset), sub), r)
	return max((codestream.CeilShift(int(offset), r)+i)/sub, first)
}

// withDepths returns the codestream with the depths of its components changed in
// SIZ alone. The coefficients stay as they are, and a component of 8 bits made
// one of d is the same samples moved by the difference of the two level shifts
// (T.800 G.1).
func withDepths(cs []byte, depths ...int) []byte {
	out := bytes.Clone(cs)
	siz := bytes.Index(out, []byte{0xFF, 0x51})
	for c, d := range depths {
		out[siz+40+3*c] = byte(d - 1)
	}
	return out
}

// TestASubsampledComponentReachesTheImagesCorner holds every sample of the
// lossless files to its source, with the first of each component on what is
// before it, and with components of 8, 10 and 9 bits too. In a reduced decode
// and in the lossy file those places are held to the sample they are nearest.
func TestASubsampledComponentReachesTheImagesCorner(t *testing.T) {
	for _, f := range leadFiles {
		cs := readOracle(t, f.file)
		h := parseHeader(t, cs)
		all := [][]int{{8, 8, 8}}
		if !f.alike {
			all = append(all, []int{8, 10, 9})
		}
		for _, depths := range all {
			data := withDepths(cs, depths...)
			for r := 0; r < f.reductions; r++ {
				got, err := areaFloat.decode(data, &Config{ReduceResolution: r})
				if err != nil {
					t.Fatalf("%s, %v bits, %d down: %v", f.file, depths, r, err)
				}
				early := 0
				for c, plane := range got.planes {
					dx, dy := f.sub[c][0], f.sub[c][1]
					ox, oy := codestream.CeilShift(int(h.ImageXOffset), r), codestream.CeilShift(int(h.ImageYOffset), r)
					for i, v := range plane {
						x, y := i%got.w, i/got.w
						sx, sy := leadAt(h.ImageXOffset, dx, r, x), leadAt(h.ImageYOffset, dy, r, y)
						nx, ny := max(sx*dx-ox, 0), max(sy*dy-oy, 0) // where that sample is
						if sx*dx > ox+x || sy*dy > oy+y {
							early++
						}
						if nx >= got.w || ny >= got.h {
							continue // the image ends before the sample's own place
						}
						want := plane[ny*got.w+nx]
						if r == 0 && f.lossless {
							want = float64(leadSource(c, sx, sy) + 1<<(depths[c]-1) - 128)
						}
						if v != want {
							t.Fatalf("%s, %v bits, %d down: component %d at (%d,%d) is %v, want %v", f.file, depths, r, c, x, y, v, want)
						}
					}
				}
				if early == 0 && r == 0 {
					t.Errorf("%s: no place is before a component's first sample", f.file)
				}
			}
		}
	}
}

// TestAnAreaBeforeTheFirstSampleIsThatPartOfTheFullDecode decodes every single
// place, column and row of the same files, and each 4x4 from an even corner.
// Those at the leading edge hold no sample's own place and are made from the
// tile that has the first, which for lead-empty.j2k is not the first tile.
//
// Under the race detector it is one area in twenty-one, another at each
// reduction. Each is decoded on one goroutine, in which the detector has
// nothing to find; what that build still holds is that pooled buffers
// overwritten at their return change no sample. Every area is decoded without
// it.
func TestAnAreaBeforeTheFirstSampleIsThatPartOfTheFullDecode(t *testing.T) {
	for _, f := range leadFiles {
		cs := readOracle(t, f.file)
		h := parseHeader(t, cs)
		for _, entry := range []areaEntry{areaImage, areaFloat} {
			data := cs
			if entry.name == areaFloat.name && !f.alike {
				data = withDepths(cs, 8, 10, 9)
			}
			for r := 0; r < f.reductions; r++ {
				full, err := entry.decode(data, &Config{ReduceResolution: r})
				if err != nil {
					t.Fatal(err)
				}
				w, high := int(h.ImageWidth-h.ImageXOffset), int(h.ImageHeight-h.ImageYOffset)
				var areas []image.Rectangle
				for y := 0; y < high; y++ {
					areas = append(areas, image.Rect(0, y, w, y+1))
					for x := 0; x < w; x++ {
						areas = append(areas, image.Rect(x, y, x+1, y+1))
						if x%2+y%2 == 0 {
							areas = append(areas, image.Rect(x, y, min(x+4, w), min(y+4, high)))
						}
					}
				}
				for x := 0; x < w; x++ {
					areas = append(areas, image.Rect(x, 0, x+1, high))
				}
				for i, a := range areas {
					want := reducedArea(a, int(h.ImageXOffset), int(h.ImageYOffset), r)
					if want.Empty() || underRaceDetector && i%21 != r {
						continue
					}
					name := fmt.Sprintf("%s, %s, %d down, area %v", f.file, entry.name, r, a)
					got, err := entry.decode(data, &Config{ReduceResolution: r, DecodeArea: &a})
					if err != nil {
						t.Fatalf("%s: %v", name, err)
					}
					requireAreaPlanes(t, name, got, full.cut(want))
					if t.Failed() {
						return
					}
				}
			}
		}
	}
}

// TestOpenJPEGUpsamplesTheSameInside holds the same decodes to opj_decompress:
// at every reduction to the samples it returns of each component, placed as
// above, and at full size to what it makes of them with -upsample, from each
// component's first sample on. Before that OpenJPEG 2.5.4 writes 0, which is
// no more the image than the middle of the range was.
func TestOpenJPEGUpsamplesTheSameInside(t *testing.T) {
	tool := openJPEG(t)
	for _, f := range leadFiles {
		cs := readOracle(t, f.file)
		h := parseHeader(t, cs)
		depths, tolerance := []int{8, 8, 8}, 0.0
		if !f.alike {
			depths = []int{8, 10, 9}
		}
		if !f.lossless {
			tolerance = 1
		}
		data := withDepths(cs, depths...)
		dir := t.TempDir()
		in := filepath.Join(dir, "in.j2k")
		if err := os.WriteFile(in, data, 0o644); err != nil {
			t.Fatal(err)
		}
		run := func(name string, args ...string) (planes [3][]int32, w [3]int) {
			args = append([]string{"-i", in, "-o", filepath.Join(dir, name+".pgx")}, args...)
			if text, err := exec.Command(tool, args...).CombinedOutput(); err != nil {
				t.Fatalf("opj_decompress %v: %v\n%s", args, err, text)
			}
			for c := range planes {
				var err error
				if planes[c], w[c], _, err = readPGX(filepath.Join(dir, fmt.Sprintf("%s_%d.pgx", name, c))); err != nil {
					t.Fatal(err)
				}
			}
			return planes, w
		}
		inside := 0
		for r := 0; r < f.reductions; r++ {
			got, err := areaFloat.decode(data, &Config{ReduceResolution: r})
			if err != nil {
				t.Fatal(err)
			}
			own, wide := run(fmt.Sprintf("own%d", r), "-r", fmt.Sprint(r))
			up, _ := run("up", "-upsample")
			for c, plane := range got.planes {
				dx, dy := f.sub[c][0], f.sub[c][1]
				x0, y0 := leadAt(h.ImageXOffset, dx, r, 0), leadAt(h.ImageYOffset, dy, r, 0)
				for i, v := range plane {
					x, y := i%got.w, i/got.w
					sx, sy := leadAt(h.ImageXOffset, dx, r, x), leadAt(h.ImageYOffset, dy, r, y)
					want := float64(own[c][(sy-y0)*wide[c]+sx-x0])
					if v-want > tolerance || want-v > tolerance {
						t.Fatalf("%s, %d down: component %d at (%d,%d) is %v, and its nearest sample %v from OpenJPEG", f.file, r, c, x, y, v, want)
					}
					if r > 0 || sx*dx > int(h.ImageXOffset)+x || sy*dy > int(h.ImageYOffset)+y {
						continue
					}
					inside++
					if want := float64(up[c][i]); v-want > tolerance || want-v > tolerance {
						t.Fatalf("%s: component %d at (%d,%d) is %v, and %v from opj_decompress -upsample", f.file, c, x, y, v, want)
					}
				}
			}
		}
		t.Logf("%s: %d places inside", f.file, inside)
		if inside < 1000 {
			t.Errorf("%s: %d places compared with -upsample", f.file, inside)
		}
	}
}

// TestASubsampledComponentReachesTheCornerInWideWords is the same of the planes
// of 64-bit words a decode of deep samples goes through. The files are the
// lossless ones with every exponent of QCD raised by 22, which is each
// coefficient times 2^22, and samples of 30 bits in SIZ. The samples are then
// not the source's, so each early place is held to the one it is nearest.
func TestASubsampledComponentReachesTheCornerInWideWords(t *testing.T) {
	for _, f := range leadFiles {
		if !f.lossless || f.reductions == 1 {
			continue // with no wavelet the bit-planes stay within 32
		}
		cs := withDepths(readOracle(t, f.file), 30, 30, 30)
		qcd := bytes.Index(cs, []byte{0xFF, 0x5C})
		for i := qcd + 5; i < qcd+2+int(cs[qcd+3]); i++ {
			cs[i] += 22 << 3
		}
		h := parseHeader(t, cs)
		if !h.WideSamples() {
			t.Fatalf("%s: the decode is not in 64-bit words", f.file)
		}
		got, err := areaImage.decode(cs, &Config{})
		if err != nil {
			t.Fatal(err)
		}
		values := map[float64]bool{}
		for c, sub := range f.sub {
			ox, oy := int(h.ImageXOffset), int(h.ImageYOffset)
			for i, v := range got.planes[c] {
				values[v] = true
				nx := max(leadAt(h.ImageXOffset, sub[0], 0, i%got.w)*sub[0]-ox, 0)
				ny := max(leadAt(h.ImageYOffset, sub[1], 0, i/got.w)*sub[1]-oy, 0)
				if want := got.planes[c][ny*got.w+nx]; v != want {
					t.Fatalf("%s: component %d at (%d,%d) is %v, and its nearest sample %v", f.file, c, i%got.w, i/got.w, v, want)
				}
			}
		}
		if len(values) < 50 {
			t.Errorf("%s: %d values; the image has to be other than flat", f.file, len(values))
		}
	}
}
