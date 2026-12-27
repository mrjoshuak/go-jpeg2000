package jpeg2000

import (
	"bytes"
	"image"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestZeroQualityLayersAreRefused holds defect 152. ISO/IEC 15444-1 Table A.14
// gives a file 1 to 65,535 layers. With 0 written in its COD, OpenJPEG's file
// of three was read as one of one: the packets of the other two were passed
// over and the image came back with no error.
func TestZeroQualityLayersAreRefused(t *testing.T) {
	const want = "COD: 0 quality layers is outside the range 1 to 65535"
	layers := func(n byte) extEdit { return patched(codestream.COD, 2, 0, n) }
	// The same in a COD of the first tile-part, beside a main header of one
	// layer, which zero was taken to be, and of three.
	inTile := func(t *testing.T, cs []byte) []byte {
		pos, n := mainSegment(t, cs, codestream.COD)
		body := append([]byte(nil), cs[pos+4:pos+n]...)
		body[2], body[3] = 0, 0
		return inTilePartHeader(t, cs, 0, segment(codestream.COD, body...))
	}
	const three = "layers-c420-RPCL.j2k"
	if n := parseHeader(t, oracleFile(t, three)).CodingStyle.NumLayers; n != 3 {
		t.Fatalf("%s has %d layers, want 3", three, n)
	}
	entries := append(append([]entryPoint{
		{"DecodeMetadata", func(cs []byte) error { _, err := DecodeMetadata(bytes.NewReader(cs)); return err }},
		{"image.DecodeConfig", func(cs []byte) error { _, _, err := image.DecodeConfig(bytes.NewReader(cs)); return err }},
		{"NewProgressiveDecoderFromCodestream", func(cs []byte) error { _, err := NewProgressiveDecoderFromCodestream(cs); return err }},
		{"DecodeConfig, tolerant", func(cs []byte) error {
			_, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant})
			return err
		}},
		{"DecodeFloatConfig, tolerant", func(cs []byte) error {
			_, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant})
			return err
		}},
	}, sampleEntryPoints...), layoutEntryPoints...)
	for _, c := range []struct {
		name, base string
		edit       extEdit
		tile       bool
	}{
		{"three layers", three, layers(0), false},
		{"one layer", extGray, layers(0), false},
		{"HT", extHT, layers(0), false},
		{"a tile-part of a file of one layer", extGray, inTile, true},
		{"a tile-part of a file of three", three, inTile, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cs := c.edit(t, oracleFile(t, c.base))
			for i, e := range entries {
				err := e.run(cs)
				if c.tile && i < 2 {
					// These read the main header alone, and it is sound.
					if err != nil {
						t.Errorf("%s: %v", e.name, err)
					}
					continue
				}
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%s: %v, want it to say %q", e.name, err, want)
				}
			}
		})
	}

	// The program-wide setting is what the packet index and the progressive
	// decoder go by.
	defer SetDefaultTolerance(Strict)
	SetDefaultTolerance(Tolerant)
	cs := layers(0)(t, oracleFile(t, three))
	for _, e := range entries {
		if err := e.run(cs); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s, Tolerant by default: %v, want it to say %q", e.name, err, want)
		}
	}
}
