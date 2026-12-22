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
// fourth component at full resolution, which is compared with the decoded
// alpha. The exit status is non-zero when anything differs, and the counts are
// printed either way so a partial failure is legible.
//
// With a rectangle, only that part of the image is decoded
// (Config.DecodeArea) and it is compared with the same part of the planes.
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

	img, err := jp2.DecodeConfig(bytes.NewReader(data), cfg)
	if err != nil {
		fmt.Println("decode:", err)
		os.Exit(1)
	}
	b := img.Bounds()
	if b.Dx() != area.Dx() || b.Dy() != area.Dy() {
		fmt.Printf("decoded %dx%d for a rectangle of %dx%d\n", b.Dx(), b.Dy(), area.Dx(), area.Dy())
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

	// A fourth plane is opaque in every fixture, so the alpha it decodes to
	// leaves the other three channels as they were stored.
	fourth := need
	hasFourth := len(raw) >= need+w*h

	diff := [4]int{}
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			r, g, bl, a := img.At(b.Min.X+x-area.Min.X, b.Min.Y+y-area.Min.Y).RGBA()
			got := [3]int{int(byte(r >> 8)), int(byte(g >> 8)), int(byte(bl >> 8))}
			for p := 0; p < 3; p++ {
				if got[p] != int(raw[off[p]+(y/sy[p])*pw[p]+x/sx[p]]) {
					diff[p]++
				}
			}
			if hasFourth && byte(a>>8) != raw[fourth+y*w+x] {
				diff[3]++
			}
		}
	}

	if hasFourth {
		fmt.Printf("%d %d %d %d of %d\n", diff[0], diff[1], diff[2], diff[3], area.Dx()*area.Dy())
	} else {
		fmt.Printf("%d %d %d of %d\n", diff[0], diff[1], diff[2], area.Dx()*area.Dy())
	}
	if diff[0]+diff[1]+diff[2]+diff[3] != 0 {
		os.Exit(1)
	}
}
