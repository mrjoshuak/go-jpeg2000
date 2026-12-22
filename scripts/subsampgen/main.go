// Command subsampgen writes a codestream whose components are subsampled, so
// an external decoder can be asked whether the components land where SIZ says
// they do.
//
//	subsampgen <out.j2k> <size> <dx> <dy> [tile] [lossy] [key=value ...]
//
//	order=RPCL       the progression order: LRCP, RLCP, RPCL, PCRL or CPRL
//	precincts=3,4,5  precinct exponents, lowest resolution first; an entry
//	                 is one exponent, or WIDTHxHEIGHT as in 5x4, and the last
//	                 entry holds for the resolutions above it
//	ht=1             the HT block coder (ISO/IEC 15444-15)
//	comps=3          three components and no alpha, where the default is four
//
// The image is generated rather than read so the expected sample at every
// reference-grid position is a closed form the checker recomputes, which keeps
// the comparison independent of any file this library also wrote.
package main

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"strconv"
	"strings"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

// Sample is the value of component c at reference-grid position (x, y), before
// subsampling. scripts/validate.sh recomputes the same expression.
func Sample(c, x, y int) uint8 {
	switch c {
	case 0:
		return uint8((x*3 + y) % 256)
	case 1:
		return uint8((x + y*5) % 256)
	case 2:
		return uint8((x*x + y*y) / 32 % 256)
	}
	return 255
}

// opaque is the image with no alpha channel. Encode takes an image whose color
// model cannot represent transparency as three components, which is the only
// way to hand it three: every concrete RGB type in the image package carries
// alpha. Three components are what ojph_expand writes a raster of when their
// grids differ; it writes none of four.
type opaque struct{ size int }

func (opaque) ColorModel() color.Model {
	return color.ModelFunc(func(c color.Color) color.Color {
		r, g, b, _ := c.RGBA()
		return color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 255}
	})
}

func (o opaque) Bounds() image.Rectangle { return image.Rect(0, 0, o.size, o.size) }

func (opaque) At(x, y int) color.Color {
	return color.RGBA{R: Sample(0, x, y), G: Sample(1, x, y), B: Sample(2, x, y), A: 255}
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(2)
}

// precincts parses "3,4,5x4" into one entry per resolution, lowest first.
func precincts(spec string) []jp2.PrecinctSize {
	var out []jp2.PrecinctSize
	for _, entry := range strings.Split(spec, ",") {
		w, h, both := strings.Cut(entry, "x")
		if !both {
			h = w
		}
		we, err1 := strconv.Atoi(w)
		he, err2 := strconv.Atoi(h)
		if err1 != nil || err2 != nil || we < 0 || we > 15 || he < 0 || he > 15 {
			fail("bad precinct exponents %q", entry)
		}
		out = append(out, jp2.PrecinctSize{WidthExp: uint8(we), HeightExp: uint8(he)})
	}
	return out
}

func main() {
	if len(os.Args) < 5 {
		fail("usage: subsampgen <out.j2k> <size> <dx> <dy> [tile] [lossy] [key=value ...]")
	}
	out := os.Args[1]
	size, _ := strconv.Atoi(os.Args[2])
	dx, _ := strconv.Atoi(os.Args[3])
	dy, _ := strconv.Atoi(os.Args[4])

	opts := &jp2.Options{
		Lossless:       true,
		Format:         jp2.FormatJ2K,
		NumResolutions: 3,
	}
	comps := 4
	var positional []string
	for _, arg := range os.Args[5:] {
		key, value, isOption := strings.Cut(arg, "=")
		if !isOption {
			positional = append(positional, arg)
			continue
		}
		switch key {
		case "order":
			orders := map[string]jp2.ProgressionOrder{
				"LRCP": jp2.LRCP, "RLCP": jp2.RLCP, "RPCL": jp2.RPCL, "PCRL": jp2.PCRL, "CPRL": jp2.CPRL,
			}
			order, ok := orders[value]
			if !ok {
				fail("unknown progression order %q", value)
			}
			opts.ProgressionOrder = order
		case "precincts":
			opts.PrecinctSizes = precincts(value)
		case "ht":
			opts.HighThroughput = value != "0"
		case "comps":
			if value != "3" && value != "4" {
				fail("comps is 3 or 4, not %q", value)
			}
			comps, _ = strconv.Atoi(value)
		default:
			fail("unknown option %q", key)
		}
	}
	if len(positional) > 0 {
		if tile, _ := strconv.Atoi(positional[0]); tile > 0 {
			opts.TileSize = image.Point{X: tile, Y: tile}
		}
	}
	if len(positional) > 1 && positional[1] != "0" {
		opts.Lossless = false
	}

	var img image.Image = opaque{size}
	opts.ComponentSubsampling = []image.Point{{X: 1, Y: 1}, {X: dx, Y: dy}, {X: dx, Y: dy}}
	if comps == 4 {
		rgba := image.NewRGBA(image.Rect(0, 0, size, size))
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				rgba.Set(x, y, color.RGBA{
					R: Sample(0, x, y), G: Sample(1, x, y), B: Sample(2, x, y), A: 255,
				})
			}
		}
		img = rgba
		opts.ComponentSubsampling = append(opts.ComponentSubsampling, image.Point{X: 1, Y: 1})
	}

	f, err := os.Create(out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer f.Close()
	if err := jp2.Encode(f, img, opts); err != nil {
		fmt.Fprintln(os.Stderr, "encode:", err)
		os.Exit(1)
	}
}
