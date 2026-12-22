package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"testing"
)

// A region decode (Config.DecodeArea) leaves out the code-blocks that cannot
// reach the rectangle asked for. The rectangle is on the reference grid and
// counted from the image's corner; a code-block is on its component's own
// grid, in the codestream's coordinates. The two are the same numbers only
// for a component that is not subsampled, in an image that begins at the
// origin, and they used to be compared as if they always were. The tests here
// decode rectangles of files OpenJPEG wrote where they are not, and hold each
// to the planes OpenJPEG was given.

// regionRects returns rectangles of a w by h image that between them touch
// its four corners and its middle.
func regionRects(w, h int) []image.Rectangle {
	return []image.Rectangle{
		image.Rect(0, 0, w/3, h/3),
		image.Rect(w-w/3, 0, w, h/3),
		image.Rect(0, h-h/3, w/3, h),
		image.Rect(w-w/3, h-h/3, w, h),
		image.Rect(w/3, h/3, w-w/4, h-h/4),
	}
}

// TestRegionDecodeOverSubsampledComponents decodes rectangles of OpenJPEG's
// files with 4:2:0 chroma, untiled and in 30x30 tiles, in each of the three
// positional orders (testdata/README; the files of
// TestPositionOrdersDecodeOverSubsampledComponents).
//
// A chroma code-block that reaches reference column 2c is at column c of its
// own grid. Compared with the rectangle as it stood, it was taken to end at
// half of where it does, and a rectangle to the right of or below that lost
// it: the chroma of every rectangle away from the image's corner came back
// wrong, with no error, while the luma beside it was exact.
func TestRegionDecodeOverSubsampledComponents(t *testing.T) {
	for _, pf := range posFixtures {
		for _, po := range []ProgressionOrder{RPCL, PCRL, CPRL} {
			cs := readOracle(t, pf.name(po))
			for _, area := range regionRects(pf.w, pf.h) {
				t.Run(fmt.Sprintf("%s/%s/%v", pf.label, po, area), func(t *testing.T) {
					got, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
					if err != nil {
						t.Fatalf("DecodeFloatConfig: %v", err)
					}
					if got.Width != area.Dx() || got.Height != area.Dy() || len(got.Components) != 3 {
						t.Fatalf("decoded as %dx%d with %d components", got.Width, got.Height, len(got.Components))
					}
					for c := 0; c < 3; c++ {
						sub := 1
						if c > 0 {
							sub = 2
						}
						differ := 0
						for y := area.Min.Y; y < area.Max.Y; y++ {
							for x := area.Min.X; x < area.Max.X; x++ {
								if got.Components[c][(y-area.Min.Y)*got.Width+x-area.Min.X] != float32(pf.plane(c, x/sub, y/sub)) {
									differ++
								}
							}
						}
						if differ != 0 {
							t.Errorf("component %d: %d of %d samples differ from the plane the file was losslessly coded from",
								c, differ, area.Dx()*area.Dy())
						}
					}
				})
			}
		}
	}
}

// TestRegionDecodeOfAnImageWithAnOffset decodes rectangles of a file
// opj_compress wrote with -d 97,61: a 64x48 image whose corner is at (97, 61)
// on the reference grid (testdata/README). A rectangle is asked for from the
// image's corner, so (0, 0) is the sample at (97, 61), and every code-block
// is 97 and 61 further along than a comparison without the offset takes it
// to be.
func TestRegionDecodeOfAnImageWithAnOffset(t *testing.T) {
	const w, h = 64, 48
	cs := readOracle(t, "offset-97-61.j2k")
	hdr := parseHeader(t, cs)
	if hdr.ImageXOffset != 97 || hdr.ImageYOffset != 61 || hdr.ImageWidth != 97+w || hdr.ImageHeight != 61+h {
		t.Fatalf("the file's image is [%d,%d)x[%d,%d); the test is about one of %dx%d at (97,61)",
			hdr.ImageXOffset, hdr.ImageWidth, hdr.ImageYOffset, hdr.ImageHeight, w, h)
	}
	sample := func(x, y int) float32 { return float32((x*7 + y*13 + (x*y)%11*17) % 256) }

	full := planes(t, cs)
	if full.Width != w || full.Height != h || len(full.Components) != 1 {
		t.Fatalf("decoded as %dx%d with %d components", full.Width, full.Height, len(full.Components))
	}
	for i, v := range full.Components[0] {
		if v != sample(i%w, i/w) {
			t.Fatalf("the full decode differs from the source at sample %d; the region checks below need it right", i)
		}
	}

	for _, area := range regionRects(w, h) {
		t.Run(fmt.Sprint(area), func(t *testing.T) {
			got, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
			if err != nil {
				t.Fatalf("DecodeFloatConfig: %v", err)
			}
			if got.Width != area.Dx() || got.Height != area.Dy() || len(got.Components) != 1 {
				t.Fatalf("decoded as %dx%d with %d components", got.Width, got.Height, len(got.Components))
			}
			differ := 0
			for y := area.Min.Y; y < area.Max.Y; y++ {
				for x := area.Min.X; x < area.Max.X; x++ {
					if got.Components[0][(y-area.Min.Y)*got.Width+x-area.Min.X] != sample(x, y) {
						differ++
					}
				}
			}
			if differ != 0 {
				t.Errorf("%d of %d samples differ from the image the file was losslessly coded from", differ, area.Dx()*area.Dy())
			}
		})
	}
}
