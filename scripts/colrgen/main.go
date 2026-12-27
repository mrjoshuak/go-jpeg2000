// Command colrgen writes a JP2 file for each ColorSpace constant, so another
// implementation can be asked what it makes of the color specification box,
// and reports the colorspace this library reads from a JP2 file.
//
//	colrgen <outdir>
//	colrgen -read <file.jp2>
//
// The first form writes <outdir>/planes3.raw and planes4.raw, the 8-bit
// planes of a 32x24 image of three and of four components, one plane after
// another, and codes each losslessly once for every constant that is a label
// for it. Gray and bi-level have one component: planes1.raw holds the first
// plane, and planes1_1.raw its top bit, a byte a sample. It prints a
// tab-separated row for each file: the constant's name, the number of
// components and the path. The planes are written out so that the other
// implementation can be given the same samples to label for itself.
//
// PhotoYCC, YCCK, CIELab, CIEJab, ROMM-RGB and YCbCr(1) are not written:
// Encode refuses them at every shape, as Decode refuses to convert them. CMYK
// is written with four components only, from an image.CMYK.
//
// e-sRGB is the exception. PIMA 7667 defines it at 10, 12 and 16 bits only,
// and Encode refuses to label an image of three or four components e-sRGB at
// any other depth, so it is coded once, at 16 bits, from four planes written
// to <outdir>/planes4_16.raw as big-endian 16-bit samples, which is how
// opj_decompress writes them to PGX. Its file is ColorSpaceESRGB_16.jp2.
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
// Where the colorspace has three colors Encode labels the fourth a straight
// opacity in a channel definition box, which leaves the stored planes as
// they are. CMYK, which has four, is coded from inks.
func four() image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: sample(0, x, y), G: sample(1, x, y), B: sample(2, x, y), A: sample(3, x, y)})
		}
	}
	return img
}

// one is the first plane alone.
func one() image.Image {
	img := image.NewGray(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetGray(x, y, color.Gray{Y: sample(0, x, y)})
		}
	}
	return img
}

// oneBit writes the top bit of each sample of the first plane, which is what
// Options.Precision 1 stores.
func oneBit(path string) {
	bits := make([]byte, 0, width*height)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			bits = append(bits, sample(0, x, y)>>7)
		}
	}
	if err := os.WriteFile(path, bits, 0o644); err != nil {
		fail("%v", err)
	}
}

// inks is the four planes as an image.CMYK.
func inks() image.Image {
	img := image.NewCMYK(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetCMYK(x, y, color.CMYK{C: sample(0, x, y), M: sample(1, x, y), Y: sample(2, x, y), K: sample(3, x, y)})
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
	{"ColorSpaceYCbCr1", jp2.ColorSpaceYCbCr1},
}

// sample16 is component c of the 16-bit image: sample in the high byte and
// another component's pattern in the low, so that both bytes vary.
func sample16(c, x, y int) uint16 {
	return uint16(sample(c, x, y))<<8 | uint16(sample(3-c, y, x))
}

// esrgb16 writes the 16-bit planes and the e-sRGB file coded from them.
func esrgb16(out string) {
	img := image.NewNRGBA64(image.Rect(0, 0, width, height))
	planes := make([]byte, 0, 4*2*width*height)
	for c := 0; c < 4; c++ {
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				v := sample16(c, x, y)
				planes = append(planes, byte(v>>8), byte(v))
			}
		}
	}
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA64(x, y, color.NRGBA64{R: sample16(0, x, y), G: sample16(1, x, y),
				B: sample16(2, x, y), A: sample16(3, x, y)})
		}
	}
	if err := os.WriteFile(filepath.Join(out, "planes4_16.raw"), planes, 0o644); err != nil {
		fail("%v", err)
	}
	path := filepath.Join(out, "ColorSpaceESRGB_16.jp2")
	f, err := os.Create(path)
	if err != nil {
		fail("%v", err)
	}
	err = jp2.Encode(f, img, &jp2.Options{Format: jp2.FormatJP2, Lossless: true, ColorSpace: jp2.ColorSpaceESRGB})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		fail("ColorSpaceESRGB with 4 components at 16 bits: %v", err)
	}
	fmt.Printf("ColorSpaceESRGB\t4\t%s\n", path)
}

// refused are the constants Encode refuses to write at any shape, because
// Decode refuses to convert them: their definitions were not to be had, or
// leave the conversion open. They are listed so that -read can name them.
var refused = map[jp2.ColorSpace]bool{
	jp2.ColorSpaceYCbCr1:   true,
	jp2.ColorSpacePhotoYCC: true,
	jp2.ColorSpaceYCCK:     true,
	jp2.ColorSpaceCIELab:   true,
	jp2.ColorSpaceCIEJab:   true,
	jp2.ColorSpaceROMMRGB:  true,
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
	oneBit(filepath.Join(out, "planes1_1.raw"))
	for _, comps := range []int{1, 3, 4} {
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
		switch comps {
		case 1:
			img = one()
		case 4:
			img = four()
		}
		for _, s := range spaces {
			if s.cs == jp2.ColorSpaceESRGB {
				continue // written at 16 bits by esrgb16
			}
			if refused[s.cs] {
				continue
			}
			// Encode refuses a label the image does not fit.
			if (s.cs == jp2.ColorSpaceGray || s.cs == jp2.ColorSpaceBilevel) != (comps == 1) {
				continue
			}
			src, precision := img, 0
			switch s.cs {
			case jp2.ColorSpaceCMYK:
				if comps != 4 {
					continue
				}
				src = inks()
			case jp2.ColorSpaceBilevel:
				precision = 1
			}
			path := filepath.Join(out, fmt.Sprintf("%s_%d.jp2", s.name, comps))
			f, err := os.Create(path)
			if err != nil {
				fail("%v", err)
			}
			err = jp2.Encode(f, src, &jp2.Options{Format: jp2.FormatJP2, Lossless: true, ColorSpace: s.cs, Precision: precision})
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				fail("%s with %d components: %v", s.name, comps, err)
			}
			fmt.Printf("%s\t%d\t%s\n", s.name, comps, path)
		}
	}
	esrgb16(out)
}
