package jpeg2000

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"
)

// TestAComponentCountAnImageCannotHoldIsRefusedBeforeTheWork holds Decode and
// DecodeConfig to refusing a component count before they allocate for it.
//
// An image.Image is one, three or four channels here, which is this package's
// own contract (createImage) and not the standard's: the planar decodes
// return any number. The refusal used to be createImage's, the last step of
// a decode, so a header was decoded in full and then turned away. The headers
// are 512x512 with nothing behind them, written field by field; with the
// refusal where it was, 16 components cost Decode 33 MiB, and the header
// sweep's 4,096 components of 256x256 cost it 2.2 GiB.
//
// The ceiling is a megabyte: refusing is reading a header of a few hundred
// bytes. The controls are the counts an image holds, which decode, and the
// same 16 components through DecodeFloat, which returns them.
func TestAComponentCountAnImageCannotHoldIsRefusedBeforeTheWork(t *testing.T) {
	const ceiling = (1 << 20) * allocBudgetScale
	header := func(comps int) []byte {
		s := baseHeader(512, 512)
		s.psot = 0
		s.comps = comps
		return s.codestream()
	}
	entries := []struct {
		name string
		run  func(cs []byte) (image.Image, error)
	}{
		{"Decode", func(cs []byte) (image.Image, error) { return Decode(bytes.NewReader(cs)) }},
		{"DecodeConfig-reduced", func(cs []byte) (image.Image, error) {
			return DecodeConfig(bytes.NewReader(cs), &Config{ReduceResolution: 1})
		}},
		{"DecodeConfig-area", func(cs []byte) (image.Image, error) {
			area := image.Rect(8, 8, 72, 72)
			return DecodeConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
		}},
	}
	for _, comps := range []int{2, 5, 16} {
		cs := header(comps)
		for _, e := range entries {
			t.Run(fmt.Sprintf("%d/%s", comps, e.name), func(t *testing.T) {
				var err error
				var grew uint64
				// Under a cap of its own: see heapguard_test.go.
				underHeapGuard(t.Name(), 256<<20, func() { grew = allocatedBy(func() { _, err = e.run(cs) }) })
				if err == nil {
					t.Fatalf("%d components were returned as an image.Image", comps)
				}
				if want := fmt.Sprintf("%d channels as an image.Image", comps); !strings.Contains(err.Error(), want) || !errors.Is(err, ErrUnsupportedFeature) {
					t.Errorf("the refusal does not say %q: %v", want, err)
				}
				if grew > ceiling {
					t.Errorf("%d KiB were allocated before %d components were refused; the header is %d bytes and the ceiling %d KiB",
						grew>>10, comps, len(cs), ceiling>>10)
				}
			})
		}
	}
	for _, comps := range []int{1, 3, 4} {
		t.Run(fmt.Sprintf("%d/decodes", comps), func(t *testing.T) {
			img, err := Decode(bytes.NewReader(header(comps)))
			if err != nil {
				t.Fatalf("%d components, which an image.Image holds, were refused: %v", comps, err)
			}
			if b := img.Bounds(); b.Dx() != 512 || b.Dy() != 512 {
				t.Errorf("%d components decoded to %v, not 512x512", comps, b)
			}
		})
	}
	t.Run("16/DecodeFloat", func(t *testing.T) {
		img, err := DecodeFloat(bytes.NewReader(header(16)))
		if err != nil {
			t.Fatalf("DecodeFloat refused 16 components: %v", err)
		}
		if n := img.ComponentCount(); n != 16 {
			t.Errorf("DecodeFloat returned %d components of 16", n)
		}
	})
}
