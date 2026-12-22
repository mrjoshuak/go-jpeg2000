// Command colrgen writes a JP2 file for each ColorSpace constant, so another
// implementation can be asked what it makes of the color specification box,
// and reports the colorspace this library reads from a JP2 file.
//
//	colrgen <outdir>
//	colrgen -read <file.jp2>
//
// The first form writes <outdir>/planes3.raw and planes4.raw, the 8-bit
// planes of a 32x24 image of three and of four components, one plane after
// another, and codes each losslessly once for every constant. It prints a
// tab-separated row for each file: the constant's name, the number of
// components and the path. The planes are written out so that the other
// implementation can be given the same samples to label for itself.
//
// The second form prints the name of the ColorSpace DecodeMetadata reports.
//
// Nothing here says what number a file should hold. The gate reads that from
// the file's bytes and from what the reference does with it.
package main

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

const width, height = 32, 24

// sample is component c of the image at (x, y). The components differ, and
// none is flat or monotonic, so a conversion applied to them, or one left
// out, changes most samples.
func sample(c, x, y int) uint8 {
	return uint8((x*(7+2*c) + y*(13-3*c) + (x*y)%(11+c)*17) % 256)
}

// three is the image without an alpha channel. Encode writes three components
// for an image whose color model cannot represent transparency, and every
// concrete RGB type of the image package can.
type three struct{}

func (three) ColorModel() color.Model {
	return color.ModelFunc(func(c color.Color) color.Color {
		r, g, b, _ := c.RGBA()
		return color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 255}
	})
}

func (three) Bounds() image.Rectangle { return image.Rect(0, 0, width, height) }

func (three) At(x, y int) color.Color {
	return color.RGBA{R: sample(0, x, y), G: sample(1, x, y), B: sample(2, x, y), A: 255}
}

// four is the image with a fourth component, which is not opacity in every
// colorspace here: NRGBA so that Encode stores the samples as they are given.
func four() image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: sample(0, x, y), G: sample(1, x, y), B: sample(2, x, y), A: sample(3, x, y)})
		}
	}
	return img
}

var spaces = []struct {
	name string
	cs   jp2.ColorSpace
}{
	{"ColorSpaceUnknown", jp2.ColorSpaceUnknown},
	{"ColorSpaceUnspecified", jp2.ColorSpaceUnspecified},
	{"ColorSpaceSRGB", jp2.ColorSpaceSRGB},
	{"ColorSpaceGray", jp2.ColorSpaceGray},
	{"ColorSpaceSYCC", jp2.ColorSpaceSYCC},
	{"ColorSpaceEYCC", jp2.ColorSpaceEYCC},
	{"ColorSpaceCMYK", jp2.ColorSpaceCMYK},
	{"ColorSpaceBilevel", jp2.ColorSpaceBilevel},
	{"ColorSpaceYCbCr2", jp2.ColorSpaceYCbCr2},
	{"ColorSpaceYCbCr3", jp2.ColorSpaceYCbCr3},
	{"ColorSpacePhotoYCC", jp2.ColorSpacePhotoYCC},
	{"ColorSpaceCMY", jp2.ColorSpaceCMY},
	{"ColorSpaceYCCK", jp2.ColorSpaceYCCK},
	{"ColorSpaceCIELab", jp2.ColorSpaceCIELab},
	{"ColorSpaceCIEJab", jp2.ColorSpaceCIEJab},
	{"ColorSpaceESRGB", jp2.ColorSpaceESRGB},
	{"ColorSpaceROMMRGB", jp2.ColorSpaceROMMRGB},
	{"ColorSpaceYPbPr60", jp2.ColorSpaceYPbPr60},
	{"ColorSpaceYPbPr50", jp2.ColorSpaceYPbPr50},
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

func read(path string) {
	f, err := os.Open(path)
	if err != nil {
		fail("%v", err)
	}
	defer f.Close()
	m, err := jp2.DecodeMetadata(f)
	if err != nil {
		fail("DecodeMetadata: %v", err)
	}
	for _, s := range spaces {
		if s.cs == m.ColorSpace {
			fmt.Println(s.name)
			return
		}
	}
	fmt.Printf("ColorSpace(%d)\n", m.ColorSpace)
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "-read" {
		read(os.Args[2])
		return
	}
	if len(os.Args) != 2 {
		fail("usage: colrgen <outdir> | colrgen -read <file.jp2>")
	}
	out := os.Args[1]
	for _, comps := range []int{3, 4} {
		planes := make([]byte, 0, comps*width*height)
		for c := 0; c < comps; c++ {
			for y := 0; y < height; y++ {
				for x := 0; x < width; x++ {
					planes = append(planes, sample(c, x, y))
				}
			}
		}
		if err := os.WriteFile(filepath.Join(out, fmt.Sprintf("planes%d.raw", comps)), planes, 0o644); err != nil {
			fail("%v", err)
		}
		var img image.Image = three{}
		if comps == 4 {
			img = four()
		}
		for _, s := range spaces {
			path := filepath.Join(out, fmt.Sprintf("%s_%d.jp2", s.name, comps))
			f, err := os.Create(path)
			if err != nil {
				fail("%v", err)
			}
			err = jp2.Encode(f, img, &jp2.Options{Format: jp2.FormatJP2, Lossless: true, ColorSpace: s.cs})
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				fail("%s with %d components: %v", s.name, comps, err)
			}
			fmt.Printf("%s\t%d\t%s\n", s.name, comps, path)
		}
	}
}
