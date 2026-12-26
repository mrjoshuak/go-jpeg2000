// ratecmp compares the size of this library's lossy files with a reference
// encoder's at the same error.
//
//	ratecmp <dir> <gray|rgb> <p1|ht> <quality>
//
// It makes a picture, encodes it at the quality given, and has OpenJPEG decode
// the file. Then it finds the setting at which the reference encoder of the
// same block coder comes to the same PSNR through the same decoder: opj_compress
// -I -q for Part 1, ojph_compress -qstep for HT. OpenJPEG has no setting for
// every PSNR, so the bytes are read off between the nearest one on each side.
// It prints our bytes, the reference's, the ratio and the PSNR, and exits
// non-zero if the reference comes no closer than a decibel from one side to the
// other, since bytes at different errors compare nothing. Its files go in dir.
//
// The picture is octaves of value noise under a few hard edges. Its spectrum
// falls with frequency as a photograph's does, which white noise's does not, and
// it is that which tells a good division of the error between subbands from a
// poor one.
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

const size = 384

// picture is an image without alpha, so that it is written as three components.
type picture struct {
	pix []uint8 // the components of each pixel in turn
}

func (p *picture) ColorModel() color.Model {
	return color.ModelFunc(func(c color.Color) color.Color {
		r, g, b, _ := c.RGBA()
		return opaque{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)}
	})
}
func (p *picture) Bounds() image.Rectangle { return image.Rect(0, 0, size, size) }
func (p *picture) At(x, y int) color.Color {
	i := 3 * (y*size + x)
	return opaque{p.pix[i], p.pix[i+1], p.pix[i+2]}
}

type opaque struct{ r, g, b uint8 }

func (c opaque) RGBA() (r, g, b, a uint32) {
	return uint32(c.r) * 0x101, uint32(c.g) * 0x101, uint32(c.b) * 0x101, 0xFFFF
}

// lattice is a fixed pseudo-random value from -1 to 1 for a lattice point.
func lattice(x, y, k int) float64 {
	v := uint32(x)*0x9E3779B1 + uint32(y)*0x85EBCA77 + uint32(k)*0xC2B2AE3D
	v ^= v >> 15
	v *= 0x2C1B3C6D
	v ^= v >> 12
	return float64(v%2001)/1000 - 1
}

func makePicture(comps int) *picture {
	p := &picture{pix: make([]uint8, size*size*comps)}
	octaves := func(x, y, k int) float64 {
		sum, weight := 0.0, 40.0
		for step := 64; step >= 1; step /= 2 {
			fx, fy := float64(x%step)/float64(step), float64(y%step)/float64(step)
			a, b := lattice(x/step, y/step, k+step), lattice(x/step+1, y/step, k+step)
			c, d := lattice(x/step, y/step+1, k+step), lattice(x/step+1, y/step+1, k+step)
			sum += weight * ((a*(1-fx)+b*fx)*(1-fy) + (c*(1-fx)+d*fx)*fy)
			weight *= 0.62
		}
		return sum
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			luma := 128 + octaves(x, y, 0)
			if (x-y/3)/70%2 == 1 {
				luma += 40
			}
			for c := 0; c < comps; c++ {
				v := luma
				if comps == 3 {
					v += octaves(x, y, 1000*(c+1)) / 4
				}
				p.pix[comps*(y*size+x)+c] = uint8(math.Min(math.Max(v, 0), 255))
			}
		}
	}
	return p
}

func fail(args ...any) {
	fmt.Println(args...)
	os.Exit(1)
}

func run(name string, args ...string) {
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		fail(name, args, err, string(out))
	}
}

// psnr has OpenJPEG decode a file and compares the result with p.
func (p *picture) psnr(file, out string) float64 {
	run("opj_decompress", "-i", file, "-o", out)
	d, err := os.ReadFile(out)
	if err != nil || len(d) < len(p.pix) {
		fail("OpenJPEG's decode of", file, "is short:", len(d), err)
	}
	d = d[len(d)-len(p.pix):]
	sum := 0.0
	for i, v := range p.pix {
		e := float64(int(d[i]) - int(v))
		sum += e * e
	}
	if sum == 0 {
		return math.Inf(1)
	}
	return 10 * math.Log10(255*255*float64(len(d))/sum)
}

func bytesOf(file string) int64 {
	st, err := os.Stat(file)
	if err != nil {
		fail(err)
	}
	return st.Size()
}

func main() {
	if len(os.Args) != 5 {
		fmt.Fprintln(os.Stderr, "usage: ratecmp <dir> <gray|rgb> <p1|ht> <quality>")
		os.Exit(2)
	}
	comps, magic, ext := 1, "P5", ".pgm"
	if os.Args[2] == "rgb" {
		comps, magic, ext = 3, "P6", ".ppm"
	}
	ht := os.Args[3] == "ht"
	quality, err := strconv.Atoi(os.Args[4])
	if err != nil {
		fail(err)
	}
	base := filepath.Join(os.Args[1], "rate_"+os.Args[2]+"_"+os.Args[3]+"_"+os.Args[4])
	src, mine, ref, dec := base+ext, base+".ours.j2k", base+".ref.j2k", base+".dec"+ext

	p := makePicture(comps)
	var raw bytes.Buffer
	w := bufio.NewWriter(&raw)
	fmt.Fprintf(w, "%s\n%d %d\n255\n", magic, size, size)
	w.Write(p.pix)
	w.Flush()
	if err := os.WriteFile(src, raw.Bytes(), 0o644); err != nil {
		fail(err)
	}

	var img image.Image = p
	if comps == 1 {
		img = &image.Gray{Pix: p.pix, Stride: size, Rect: p.Bounds()}
	}
	var cs bytes.Buffer
	if err := jp2.Encode(&cs, img, &jp2.Options{
		Format: jp2.FormatJ2K, HighThroughput: ht, Quality: quality, NumResolutions: 6,
	}); err != nil {
		fail("encode:", err)
	}
	if err := os.WriteFile(mine, cs.Bytes(), 0o644); err != nil {
		fail(err)
	}
	want := p.psnr(mine, dec)
	if math.IsInf(want, 1) {
		fail("our file is exact, so there is no error to match")
	}

	// The reference's setting, by bisection. OpenJPEG's rises with the PSNR and
	// OpenJPH's falls.
	lo, hi := 15.0, 80.0
	encode := func(v float64) {
		run("opj_compress", "-i", src, "-o", ref, "-I", "-q", strconv.FormatFloat(v, 'f', 4, 64))
	}
	if ht {
		lo, hi = math.Log(0.5), math.Log(1e-5)
		encode = func(v float64) {
			args := []string{"-i", src, "-o", ref, "-qstep", strconv.FormatFloat(math.Exp(v), 'f', 8, 64)}
			if comps == 3 {
				args = append(args, "-colour_trans", "true")
			}
			run("ojph_compress", args...)
		}
	}
	below, above := [2]float64{0, 0}, [2]float64{math.Inf(1), 0} // PSNR and bytes
	for i := 0; i < 24 && above[0]-below[0] > 0.01; i++ {
		mid := (lo + hi) / 2
		encode(mid)
		got := [2]float64{p.psnr(ref, dec), float64(bytesOf(ref))}
		if got[0] < want {
			lo, below = mid, got
		} else {
			hi, above = mid, got
		}
	}
	if below[0] == 0 || above[0]-below[0] > 1 {
		fail(fmt.Sprintf("the reference comes to %.2f and %.2f dB, too far from our %.2f", below[0], above[0], want))
	}
	at := (want - below[0]) / (above[0] - below[0])
	bytesThere := math.Exp(math.Log(below[1])*(1-at) + math.Log(above[1])*at)
	fmt.Printf("%d %.0f %.4f %.2f\n", cs.Len(), bytesThere, float64(cs.Len())/bytesThere, want)
}
