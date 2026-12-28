// Command subsampcmp decodes a codestream whose components are subsampled and
// compares every component against the plane the fixture was built from,
// reporting the count per component.
//
// It exists because the obvious oracle does not work here. opj_decompress
// writes a subsampled image through its own upsampling and layout conventions,
// and comparing against that output made a correct decoder look wrong in 4075
// of 4096 samples — which is a measurement of the convention, not of the codec.
// The fixture's own planes are unambiguous: a component sample covers XRsiz by
// YRsiz samples of the reference grid (A.5.1), so replicating it across that
// footprint is what any decoder placing the component on the reference grid
// must produce.
//
//	subsampcmp <codestream> <planes.raw> <dx> <dy> [x0 y0 x1 y1]
//
// planes.raw holds component 0 at full resolution followed by components 1 and
// 2 subsampled by (dx, dy), and after them, if the file is long enough, a
// fourth component at full resolution. The exit status is non-zero when
// anything differs, and the counts are printed either way so a partial failure
// is legible.
//
// With a rectangle, only that part of the image is decoded
// (Config.DecodeArea) and it is compared with the same part of the planes.
//
// The components are read with DecodeFloatConfig, which returns each as the
// codestream stores it, on the reference grid, and converts nothing. They
// were read out of the colors of the image DecodeConfig returns, and a color
// is no component: three components subsampled like a luma and two color
// differences, in a codestream that says nothing of its color, come back as
// an image.YCbCr (defect 190), whose colors are the conversion of the three.
// 4075, 4086 and 4080 of 4096 samples then differed from planes the decoder
// had placed exactly.
//
// The image is still decoded, and held to the same components through the
// samples it holds and not through its colors (stored). An image whose samples
// this program does not know is reported by its type, and nothing is read
// from it.
package main

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"strconv"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

func main() {
	if len(os.Args) != 5 && len(os.Args) != 9 {
		fmt.Fprintln(os.Stderr, "usage: subsampcmp <codestream> <planes.raw> <dx> <dy> [x0 y0 x1 y1]")
		os.Exit(2)
	}
	dx, err := strconv.Atoi(os.Args[3])
	if err != nil || dx < 1 {
		fmt.Println("bad dx:", os.Args[3])
		os.Exit(2)
	}
	dy, err := strconv.Atoi(os.Args[4])
	if err != nil || dy < 1 {
		fmt.Println("bad dy:", os.Args[4])
		os.Exit(2)
	}

	data, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Println("open:", err)
		os.Exit(1)
	}
	meta, err := jp2.DecodeMetadata(bytes.NewReader(data))
	if err != nil {
		fmt.Println("decode:", err)
		os.Exit(1)
	}
	w, h := meta.Width, meta.Height

	// The part of the image compared: all of it, or the rectangle asked for.
	area := image.Rect(0, 0, w, h)
	var cfg *jp2.Config
	if len(os.Args) == 9 {
		var v [4]int
		for k := range v {
			if v[k], err = strconv.Atoi(os.Args[5+k]); err != nil {
				fmt.Fprintln(os.Stderr, "the rectangle is four integers: x0 y0 x1 y1")
				os.Exit(2)
			}
		}
		asked := image.Rect(v[0], v[1], v[2], v[3])
		if asked.Empty() || !asked.In(area) {
			fmt.Printf("the rectangle %v is not inside the %dx%d image\n", asked, w, h)
			os.Exit(1)
		}
		area = asked
		cfg = &jp2.Config{DecodeArea: &asked}
	}

	planes, err := jp2.DecodeFloatConfig(bytes.NewReader(data), cfg)
	if err != nil {
		fmt.Println("decode:", err)
		os.Exit(1)
	}
	if planes.Width != area.Dx() || planes.Height != area.Dy() {
		fmt.Printf("decoded %dx%d for a rectangle of %dx%d\n", planes.Width, planes.Height, area.Dx(), area.Dy())
		os.Exit(1)
	}
	img, err := jp2.DecodeConfig(bytes.NewReader(data), cfg)
	if err != nil {
		fmt.Println("decode to an image:", err)
		os.Exit(1)
	}
	b := img.Bounds()
	if b.Dx() != area.Dx() || b.Dy() != area.Dy() {
		fmt.Printf("decoded an image of %dx%d for a rectangle of %dx%d\n", b.Dx(), b.Dy(), area.Dx(), area.Dy())
		os.Exit(1)
	}

	raw, err := os.ReadFile(os.Args[2])
	if err != nil {
		fmt.Println("planes:", err)
		os.Exit(1)
	}

	cw, ch := (w+dx-1)/dx, (h+dy-1)/dy
	off := [3]int{0, w * h, w*h + cw*ch}
	pw := [3]int{w, cw, cw}
	sx := [3]int{1, dx, dx}
	sy := [3]int{1, dy, dy}

	need := w*h + 2*cw*ch
	if len(raw) < need {
		fmt.Printf("planes file is %d bytes, need %d for %dx%d at %dx%d subsampling\n",
			len(raw), need, w, h, dx, dy)
		os.Exit(1)
	}

	fourth := need
	hasFourth := len(raw) >= need+w*h
	comps := 3
	if hasFourth {
		comps = 4
	}
	if len(planes.Components) < comps {
		fmt.Printf("decoded %d components, and the planes file has %d\n", len(planes.Components), comps)
		os.Exit(1)
	}

	diff := [4]int{}
	inImage := 0 // samples the image does not hold as the components have them
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			px, py := x-area.Min.X, y-area.Min.Y
			held, n, ok := stored(img, b.Min.X+px, b.Min.Y+py)
			if !ok || n < comps {
				fmt.Printf("the image is a %T, of which this program knows %d samples a pixel, and the planes file has %d\n", img, n, comps)
				os.Exit(1)
			}
			for p := 0; p < comps; p++ {
				want := fourth + y*w + x
				if p < 3 {
					want = off[p] + (y/sy[p])*pw[p] + x/sx[p]
				}
				got := planes.Components[p][py*planes.Width+px]
				if got != float32(raw[want]) {
					diff[p]++
				}
				if float32(held[p]) != got {
					inImage++
				}
			}
		}
	}

	if inImage != 0 {
		fmt.Printf("the image, a %T, does not hold %d of %d samples as DecodeFloatConfig returns them\n",
			img, inImage, comps*area.Dx()*area.Dy())
	}
	if hasFourth {
		fmt.Printf("%d %d %d %d of %d\n", diff[0], diff[1], diff[2], diff[3], area.Dx()*area.Dy())
	} else {
		fmt.Printf("%d %d %d of %d\n", diff[0], diff[1], diff[2], area.Dx()*area.Dy())
	}
	if diff[0]+diff[1]+diff[2]+diff[3]+inImage != 0 {
		os.Exit(1)
	}
}

// stored returns the samples an image holds at a pixel as the codestream
// stores them, and how many: the planes of an image.YCbCr or image.NYCbCrA,
// each on its own grid, and the bytes of an image.RGBA or image.NRGBA, which
// for a codestream that says nothing of its color are its first components
// (an image.RGBA of three has 255 for a fourth). It reads no color: At of an
// image.YCbCr is the conversion of its three samples, and of an image.NRGBA
// the first three multiplied by the fourth. ok is false for an image of any
// other type.
func stored(img image.Image, x, y int) (s [4]int, n int, ok bool) {
	switch m := img.(type) {
	case *image.YCbCr:
		c := m.COffset(x, y)
		return [4]int{int(m.Y[m.YOffset(x, y)]), int(m.Cb[c]), int(m.Cr[c])}, 3, true
	case *image.NYCbCrA:
		c := m.COffset(x, y)
		return [4]int{int(m.Y[m.YOffset(x, y)]), int(m.Cb[c]), int(m.Cr[c]), int(m.A[m.AOffset(x, y)])}, 4, true
	case *image.RGBA:
		p := m.Pix[m.PixOffset(x, y):]
		return [4]int{int(p[0]), int(p[1]), int(p[2]), int(p[3])}, 4, true
	case *image.NRGBA:
		p := m.Pix[m.PixOffset(x, y):]
		return [4]int{int(p[0]), int(p[1]), int(p[2]), int(p[3])}, 4, true
	}
	return s, 0, false
}
