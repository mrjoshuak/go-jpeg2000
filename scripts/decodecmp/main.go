// Command decodecmp decodes a JPEG 2000 codestream with this library and
// reports how many samples differ from a reference PGM, printing just the
// count so a shell gate can test it.
//
// This exists so validation can be driven by a codestream another
// implementation wrote. A round trip through this library cannot detect a
// convention our encoder and decoder both get wrong; a foreign codestream can.
//
//	decodecmp <codestream> <reference.pgm> [levels] [x0 y0 x1 y1]
//
// One number after the reference is how many resolution levels to reduce by
// (Config.ReduceResolution), four are a rectangle, and five are both, the
// reduction first.
//
// With a rectangle and no reduction, only that part of the image is decoded
// (Config.DecodeArea, counted from the image's corner) and it is compared
// with the same rectangle of the reference, which is still the whole image.
//
// With a reduction the reference is the oracle's own decode of the same
// request, opj_decompress -r with -d where there is a rectangle, and what is
// decoded is compared with the whole of it: the reference has to be the same
// size as well as hold the same samples. This program does not work out where
// a rectangle falls at a lower resolution, since that is what is under test.
//
// The samples are read through the colors of the image DecodeConfig returns,
// so the image has to be of a type whose colors are the samples it holds
// (colorsAreSamples). Any other is refused by its type: the components of an
// image.YCbCr are read by scripts/subsampcmp.
package main

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"strconv"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

// pnm is a binary PGM or PPM: its size, how many samples each pixel carries,
// whether each sample is two bytes, and the raster. A PPM holds three
// interleaved samples per pixel, so comparing only the first channel of one
// would pass a decoder that got the other two entirely wrong. A maxval above
// 255 means 16-bit big-endian samples, and those are compared at full width:
// comparing their top byte only would pass a decoder whose 16-bit samples are
// each off by one.
type pnm struct {
	w, h, chans int
	wide        bool
	raster      []byte
}

// readPNM reads a binary PGM or PPM, skipping comment lines in its header.
func readPNM(path string) (*pnm, error) {
	d, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p := &pnm{chans: 1}
	if len(d) >= 2 && d[1] == '6' {
		p.chans = 3
	}
	i, tok := 0, 0
	var maxval int
	for tok < 4 && i < len(d) {
		for i < len(d) && (d[i] == ' ' || d[i] == '\n' || d[i] == '\t' || d[i] == '\r') {
			i++
		}
		if i < len(d) && d[i] == '#' {
			for i < len(d) && d[i] != '\n' {
				i++
			}
			continue
		}
		start := i
		for i < len(d) && d[i] != ' ' && d[i] != '\n' && d[i] != '\t' && d[i] != '\r' {
			i++
		}
		switch tok {
		case 1:
			p.w, _ = strconv.Atoi(string(d[start:i]))
		case 2:
			p.h, _ = strconv.Atoi(string(d[start:i]))
		case 3:
			maxval, _ = strconv.Atoi(string(d[start:i]))
		}
		tok++
	}
	if i >= len(d) {
		return nil, fmt.Errorf("bad PGM header in %s", path)
	}
	p.wide = maxval > 255
	p.raster = d[i+1:]
	return p, nil
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: decodecmp <codestream> <reference.pgm> [levels to reduce by] [x0 y0 x1 y1]")
	os.Exit(2)
}

func main() {
	if len(os.Args) < 3 {
		usage()
	}
	extra := os.Args[3:]
	reduce := 0
	if len(extra) == 1 || len(extra) == 5 {
		n, err := strconv.Atoi(extra[0])
		if err != nil || n < 0 {
			fmt.Fprintln(os.Stderr, "decodecmp: the number of resolution levels to reduce by is a whole number")
			os.Exit(2)
		}
		reduce, extra = n, extra[1:]
	}
	if len(extra) != 0 && len(extra) != 4 {
		usage()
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
	// The part of the image that is decoded: all of it, or the rectangle
	// asked for.
	area := image.Rect(0, 0, meta.Width, meta.Height)
	cfg := &jp2.Config{ReduceResolution: reduce}
	if len(extra) == 4 {
		var v [4]int
		for k := range v {
			if v[k], err = strconv.Atoi(extra[k]); err != nil {
				fmt.Fprintln(os.Stderr, "the rectangle is four integers: x0 y0 x1 y1")
				os.Exit(2)
			}
		}
		asked := image.Rect(v[0], v[1], v[2], v[3])
		if asked.Empty() || !asked.In(area) {
			fmt.Printf("the rectangle %v is not inside the %dx%d image\n", asked, meta.Width, meta.Height)
			os.Exit(1)
		}
		area = asked
		cfg.DecodeArea = &asked
	}

	img, err := jp2.DecodeConfig(bytes.NewReader(data), cfg)
	if err != nil {
		fmt.Println("decode:", err)
		os.Exit(1)
	}

	ref, err := readPNM(os.Args[2])
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	want, chans := ref.raster, ref.chans
	bytesPer := 1
	if ref.wide {
		bytesPer = 2
	}
	if ref.w*ref.h*chans*bytesPer != len(want) {
		fmt.Printf("the reference says %dx%d and holds %d samples over %d channels\n", ref.w, ref.h, len(want)/bytesPer, chans)
		os.Exit(1)
	}

	// Where the decoded samples lie in the reference: at the rectangle's own
	// place in a reference that is the whole image, or from its corner in one
	// that is the oracle's decode of the same request.
	b := img.Bounds()
	origin := area.Min
	if reduce > 0 {
		origin = image.Point{}
		if b.Dx() != ref.w || b.Dy() != ref.h {
			fmt.Printf("size mismatch: decoded %dx%d, the reference is %dx%d\n", b.Dx(), b.Dy(), ref.w, ref.h)
			os.Exit(1)
		}
	} else if ref.w != meta.Width || ref.h != meta.Height || b.Dx() != area.Dx() || b.Dy() != area.Dy() {
		fmt.Printf("size mismatch: decoded %dx%d of a %dx%d image, the reference is %dx%d\n",
			b.Dx(), b.Dy(), meta.Width, meta.Height, ref.w, ref.h)
		os.Exit(1)
	}

	if !colorsAreSamples(img) {
		fmt.Printf("the image is a %T, whose colors are not the samples it holds, and this program compares samples\n", img)
		os.Exit(1)
	}
	diff := 0
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := ((origin.Y+y)*ref.w + origin.X + x) * chans
			if ref.wide {
				// RGBA returns the full 16 bits of a Gray16 or RGBA64 sample.
				px := [3]uint32{r, g, bl}
				for k, v := range px[:chans] {
					j := 2 * (i + k)
					if uint16(v) != uint16(want[j])<<8|uint16(want[j+1]) {
						diff++
					}
				}
				continue
			}
			if chans == 1 {
				if byte(r>>8) != want[i] {
					diff++
				}
				continue
			}
			for k, v := range [3]uint32{r, g, bl} {
				if byte(v>>8) != want[i+k] {
					diff++
				}
			}
		}
	}
	fmt.Println(diff)
}

// colorsAreSamples reports whether the first three values At returns of an
// image are the samples it holds: the one of a gray image, and the first three
// of an image.RGBA or image.RGBA64, which is what a codestream of three
// components on one grid that says nothing of its color decodes to. It is
// false of an image.YCbCr, whose colors are the conversion of a luma and two
// color differences (three components subsampled as those are decode to one,
// defect 190), of an image.CMYK, and of an image.NRGBA, whose colors are its
// samples multiplied by the fourth.
func colorsAreSamples(img image.Image) bool {
	switch img.(type) {
	case *image.Gray, *image.Gray16, *image.RGBA, *image.RGBA64:
		return true
	}
	return false
}
