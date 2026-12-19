// Command pgxcmp decodes a JPEG 2000 codestream with this library, whole or
// limited to its first quality layers, and compares every component at its own
// precision and sign with the PGX files another decoder wrote for it.
//
//	pgxcmp <codestream> <reference stem> <layers> <tolerance>
//
// The references are <stem>_0.pgx, <stem>_1.pgx and so on, one per component,
// which is how opj_decompress names them when asked for <stem>.pgx. layers is
// Config.QualityLayers, 0 for all of them. It prints four numbers: how many
// samples are further than the tolerance from the reference, the largest
// difference, how many samples differ at all, and how many were compared.
//
// decodecmp cannot make this comparison. It counts samples that are not equal,
// and a lossy decode is held to within a count of the reference, not to
// equality; and it reads the decode through image.Image, which scales a 12-bit
// sample to 16 bits and has no signed sample at all. This reads the decode
// through DecodeFloatConfig, which returns each sample at the value and sign
// the codestream gives it, and clips it to the component's range, as the
// reference decoder did before writing a file that can hold nothing else.
package main

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

// readPGX reads one component: a text line "PG <ML|LM> [+|-] <depth> <width>
// <height>" and then one sample per pixel in 1, 2 or 4 bytes, ML meaning most
// significant byte first.
func readPGX(path string) (samples []int, w, h int, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, 0, err
	}
	nl := bytes.IndexByte(raw, '\n')
	if nl < 0 {
		return nil, 0, 0, fmt.Errorf("%s: no header line", path)
	}
	f := strings.Fields(string(raw[:nl]))
	// The sign may be attached to the depth or stand alone before it.
	if len(f) == 6 && (f[2] == "+" || f[2] == "-") {
		f = append(f[:2], append([]string{f[2] + f[3]}, f[4:]...)...)
	}
	if len(f) != 5 || f[0] != "PG" || (f[1] != "ML" && f[1] != "LM") {
		return nil, 0, 0, fmt.Errorf("%s: unrecognized header %q", path, raw[:nl])
	}
	signed := strings.HasPrefix(f[2], "-")
	depth, err1 := strconv.Atoi(strings.TrimLeft(f[2], "+-"))
	w, err2 := strconv.Atoi(f[3])
	h, err3 := strconv.Atoi(f[4])
	if err1 != nil || err2 != nil || err3 != nil || depth < 1 || depth > 32 {
		return nil, 0, 0, fmt.Errorf("%s: unrecognized header %q", path, raw[:nl])
	}
	size := (depth + 7) / 8
	if size == 3 {
		size = 4
	}
	body := raw[nl+1:]
	if len(body) != w*h*size {
		return nil, 0, 0, fmt.Errorf("%s: %d bytes of samples, want %d", path, len(body), w*h*size)
	}
	samples = make([]int, w*h)
	for i := range samples {
		var v uint32
		for k := 0; k < size; k++ {
			b := body[i*size+k]
			if f[1] == "ML" {
				v = v<<8 | uint32(b)
			} else {
				v |= uint32(b) << (8 * k)
			}
		}
		if signed {
			shift := uint(32 - 8*size)
			samples[i] = int(int32(v<<shift) >> shift)
		} else {
			samples[i] = int(v)
		}
	}
	return samples, w, h, nil
}

func main() {
	if len(os.Args) != 5 {
		fmt.Fprintln(os.Stderr, "usage: pgxcmp <codestream> <reference stem> <layers> <tolerance>")
		os.Exit(2)
	}
	layers, err1 := strconv.Atoi(os.Args[3])
	tolerance, err2 := strconv.Atoi(os.Args[4])
	if err1 != nil || err2 != nil || layers < 0 || tolerance < 0 {
		fmt.Println("layers and tolerance must be non-negative integers")
		os.Exit(2)
	}

	data, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Println("open:", err)
		os.Exit(1)
	}
	var cfg *jp2.Config
	if layers > 0 {
		cfg = &jp2.Config{QualityLayers: layers}
	}
	img, err := jp2.DecodeFloatConfig(bytes.NewReader(data), cfg)
	if err != nil {
		fmt.Println("decode:", err)
		os.Exit(1)
	}

	lo, hi := 0, 1<<uint(img.BitDepth)-1
	if img.Signed {
		lo, hi = -(1 << uint(img.BitDepth-1)), 1<<uint(img.BitDepth-1)-1
	}

	beyond, peak, differ, total := 0, 0, 0, 0
	for c, comp := range img.Components {
		want, w, h, err := readPGX(fmt.Sprintf("%s_%d.pgx", os.Args[2], c))
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		if w != img.Width || h != img.Height || len(comp) != len(want) {
			fmt.Printf("size mismatch: component %d decoded %dx%d, reference %dx%d\n",
				c, img.Width, img.Height, w, h)
			os.Exit(1)
		}
		for i, v := range comp {
			got := min(max(int(v), lo), hi)
			e := got - want[i]
			if e < 0 {
				e = -e
			}
			total++
			if e > 0 {
				differ++
			}
			if e > tolerance {
				beyond++
			}
			peak = max(peak, e)
		}
	}
	fmt.Println(beyond, peak, differ, total)
}
