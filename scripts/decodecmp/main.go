// Command decodecmp decodes a JPEG 2000 codestream with this library and
// reports how many samples differ from a reference PGM, printing just the
// count so a shell gate can test it.
//
// This exists so validation can be driven by a codestream another
// implementation wrote. A round trip through this library cannot detect a
// convention our encoder and decoder both get wrong; a foreign codestream can.
//
//	decodecmp <codestream> <reference.pgm> [x0 y0 x1 y1]
//
// With a rectangle, only that part of the image is decoded
// (Config.DecodeArea, counted from the image's corner) and it is compared
// with the same rectangle of the reference, which is still the whole image.
package main

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"strconv"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

// readPNM returns the raster of a binary PGM or PPM, how many samples each
// pixel carries, and whether each sample is two bytes. A PPM holds three
// interleaved samples per pixel, so comparing only the first channel of one
// would pass a decoder that got the other two entirely wrong. A maxval above
// 255 means 16-bit big-endian samples, and those are compared at full width:
// comparing their top byte only would pass a decoder whose 16-bit samples are
// each off by one.
func readPNM(path string) ([]byte, int, bool, error) {
	d, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, false, err
	}
	n := 1
	if len(d) >= 2 && d[1] == '6' {
		n = 3
	}
	raster, maxval, err := readPGM(path)
	return raster, n, maxval > 255, err
}

// readPGM returns the raster of a binary PGM and its maxval, skipping the four
// header tokens.
func readPGM(path string) ([]byte, int, error) {
	d, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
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
		if tok == 3 {
			maxval, _ = strconv.Atoi(string(d[start:i]))
		}
		tok++
	}
	if i >= len(d) {
		return nil, 0, fmt.Errorf("bad PGM header in %s", path)
	}
	return d[i+1:], maxval, nil
}

func main() {
	if len(os.Args) != 3 && len(os.Args) != 7 {
		fmt.Fprintln(os.Stderr, "usage: decodecmp <codestream> <reference.pgm> [x0 y0 x1 y1]")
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
	// The part of the image the reference is compared over: all of it, or
	// the rectangle asked for.
	area := image.Rect(0, 0, meta.Width, meta.Height)
	var cfg *jp2.Config
	if len(os.Args) == 7 {
		var v [4]int
		for k := range v {
			if v[k], err = strconv.Atoi(os.Args[3+k]); err != nil {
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
		cfg = &jp2.Config{DecodeArea: &asked}
	}

	img, err := jp2.DecodeConfig(bytes.NewReader(data), cfg)
	if err != nil {
		fmt.Println("decode:", err)
		os.Exit(1)
	}

	want, chans, wide, err := readPNM(os.Args[2])
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	bytesPer := 1
	if wide {
		bytesPer = 2
	}

	b := img.Bounds()
	if meta.Width*meta.Height*chans*bytesPer != len(want) || b.Dx() != area.Dx() || b.Dy() != area.Dy() {
		fmt.Printf("size mismatch: decoded %dx%d of a %dx%d image, reference %d samples over %d channels\n",
			b.Dx(), b.Dy(), meta.Width, meta.Height, len(want), chans)
		os.Exit(1)
	}

	diff := 0
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := ((area.Min.Y+y)*meta.Width + area.Min.X + x) * chans
			if wide {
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
