package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// deepSource is the raster testdata/oracle/deep25.j2c and deep31.j2c were
// encoded from, by the expression their entry in testdata/README gives: 24x16,
// unsigned at the given depth, the two ends of the range and then odd values
// spread over it, which float32 rounds wherever they pass 2^24.
func deepSource(depth int) []uint32 {
	const w, h = 24, 16
	v := []uint32{0, uint32(1)<<depth - 1}
	for i := 2; i < w*h; i++ {
		v = append(v, uint32((uint64(i)*2654435761)%(uint64(1)<<depth))|1)
	}
	return v
}

// TestA31BitImageDecodesFromItsDarkestToItsBrightestSample is defect 107 at the
// deepest samples still read: an unsigned value near 2^31 came back as the
// lowest sample. OpenJPH's file holds both ends of the range, through three
// levels of the 5/3, and every sample is held to the source.
func TestA31BitImageDecodesFromItsDarkestToItsBrightestSample(t *testing.T) {
	const top = 1<<31 - 1
	data, err := os.ReadFile(filepath.Join("testdata", "oracle", "deep31.j2c"))
	if err != nil {
		t.Fatal(err)
	}
	src := deepSource(31)
	if src[0] != 0 || src[1] != top {
		t.Fatalf("the source starts %d, %d and does not hold both ends of the range", src[0], src[1])
	}
	img, err := Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	pix := img.(*image.Gray16).Pix
	if dark, bright := binary.BigEndian.Uint16(pix), binary.BigEndian.Uint16(pix[2:]); dark != 0 || bright != 65535 {
		t.Errorf("the darkest sample is %d and the brightest %d, want 0 and 65535", dark, bright)
	}
	for i, v := range src {
		if got, want := binary.BigEndian.Uint16(pix[2*i:]), uint16(uint64(v)*65535/top); got != want {
			t.Fatalf("sample %d, %d of %d, is %d, want %d", i, v, top, got, want)
		}
	}
}

// TestSamplesDeeperThan24BitsAreRefusedAsFloat32 holds defect 45. DecodeFloat
// and the progressive decoder return integer samples as float32, which holds
// 24 bits; a deeper sample lost its low bits with no error. They now refuse a
// component deeper than that, by name and whatever the tolerance.
//
// The files were written by OpenJPH 0.33 (ojph_compress -bit_depth 25 and 31,
// the commands in testdata/README), and ojph_expand returns the source from
// each byte for byte. 25 bits is the first depth refused. The progressive
// decoder is asked of the 25-bit file only: it refuses the 31-bit one for its
// coefficients, which need 64-bit words, before its depth is looked at.
//
// Decode is not refused: it returns 16-bit samples by its own rule at every
// depth above 16, and it is held here to that rule against the source, which
// is the scaling the capability runner holds it to (api.decode.odd-depth).
func TestSamplesDeeperThan24BitsAreRefusedAsFloat32(t *testing.T) {
	for _, depth := range []int{25, 31} {
		t.Run(fmt.Sprint(depth), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", "oracle", fmt.Sprintf("deep%d.j2c", depth)))
			if err != nil {
				t.Fatal(err)
			}
			src := deepSource(depth)
			rounded := 0
			for _, v := range src {
				if uint32(float32(v)) != v {
					rounded++
				}
			}
			if rounded < len(src)/4 {
				t.Fatalf("float32 rounds only %d of %d source samples; the fixture has no signal",
					rounded, len(src))
			}

			refusals := map[string]func() error{
				"DecodeFloat": func() error {
					_, err := DecodeFloat(bytes.NewReader(data))
					return err
				},
				"DecodeFloatConfig Tolerant": func() error {
					_, err := DecodeFloatConfig(bytes.NewReader(data), &Config{Tolerance: Tolerant, Report: &Report{}})
					return err
				},
			}
			if depth == 25 {
				refusals["NewProgressiveDecoderFromCodestream"] = func() error {
					_, err := NewProgressiveDecoderFromCodestream(data)
					return err
				}
				refusals["NewProgressiveDecoder"] = func() error {
					_, err := NewProgressiveDecoder(parseHeader(t, data))
					return err
				}
			}
			for name, decode := range refusals {
				t.Run(name, func(t *testing.T) {
					err := decode()
					if err == nil {
						t.Fatal("no error")
					}
					if !errors.Is(err, ErrUnsupportedFeature) {
						t.Errorf("error does not wrap ErrUnsupportedFeature: %v", err)
					}
					if !strings.Contains(err.Error(), "deeper than 24 bits") {
						t.Errorf("error does not say the samples are deeper than 24 bits: %v", err)
					}
				})
			}

			t.Run("Decode", func(t *testing.T) {
				m, err := Decode(bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				g, ok := m.(*image.Gray16)
				if !ok {
					t.Fatalf("Decode returned %T, want *image.Gray16", m)
				}
				maxVal := uint64(1)<<depth - 1
				bad := 0
				for i, v := range src {
					want := uint16(uint64(v) * 65535 / maxVal)
					if got := binary.BigEndian.Uint16(g.Pix[2*i:]); got != want {
						bad++
					}
				}
				if bad > 0 {
					t.Errorf("%d of %d samples differ from the source scaled to 16 bits", bad, len(src))
				}
			})
		})
	}
}
