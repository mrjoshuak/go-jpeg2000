package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readInt16Raw reads samples stored as little-endian int16, which is how the
// fixtures in testdata/int16 keep their source rasters.
func readInt16Raw(t *testing.T, name string) []int16 {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "int16", name))
	if err != nil {
		t.Fatal(err)
	}
	out := make([]int16, len(raw)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(raw[2*i:]))
	}
	return out
}

// TestDecodeInt16ReadsWhatTheReferencesWrite decodes signed codestreams
// written by OpenJPEG and by OpenJPH and compares every sample with the raster
// each was encoded from.
//
// The files are in testdata/int16, with the script that made them in
// scripts/mkint16fixtures.sh: 24x20, lossless, at 12, 13 and 16 bits, each
// raster holding both ends of its range and the values either side of zero.
// Each reference decoded its own file back to that raster before the file was
// kept. Nothing here passes through this library's encoder, so a sign or
// level-shift convention shared by EncodeInt16 and DecodeInt16 and by nobody
// else cannot hide: until these, the only test that would have caught a DC
// shift applied on both sides was one subtest in thirty-five, by accident.
func TestDecodeInt16ReadsWhatTheReferencesWrite(t *testing.T) {
	for _, depth := range []int{12, 13, 16} {
		want := readInt16Raw(t, fmt.Sprintf("s%d.raw", depth))
		lo, hi := int16(-(1 << (depth - 1))), int16(1<<(depth-1)-1)
		if want[0] != lo || want[1] != hi {
			t.Fatalf("the %d-bit raster starts %d, %d; it should start with the ends of its range, %d and %d",
				depth, want[0], want[1], lo, hi)
		}
		for _, file := range []string{fmt.Sprintf("opj_s%d.j2k", depth), fmt.Sprintf("ojph_s%d.j2c", depth)} {
			t.Run(file, func(t *testing.T) {
				data, err := os.ReadFile(filepath.Join("testdata", "int16", file))
				if err != nil {
					t.Fatal(err)
				}
				got, err := DecodeInt16(bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				if got.Width != 24 || got.Height != 20 || len(got.Components) != 1 {
					t.Fatalf("decoded %dx%d with %d components, want 24x20 with 1",
						got.Width, got.Height, len(got.Components))
				}
				if got.BitDepth != depth {
					t.Errorf("BitDepth = %d, want %d", got.BitDepth, depth)
				}
				bad := 0
				for i, w := range want {
					if g := got.Components[0][i]; g != w {
						if bad < 3 {
							t.Errorf("sample %d: got %d, want %d", i, g, w)
						}
						bad++
					}
				}
				if bad > 0 {
					t.Errorf("%d of %d samples wrong", bad, len(want))
				}
			})
		}
	}
}

// TestEncodeInt16DeclaresItsBitDepth checks that SIZ says what the image says.
//
// ISO/IEC 15444-1 Table A.11: Ssiz bit 7 is set for signed samples and the low
// seven bits hold the precision minus one. So 12-bit signed is 0x8B, 13-bit is
// 0x8C and 16-bit is 0x8F. Each depth is tried with both ends of its range,
// which must come back exactly, and with the image's depth reported on decode.
func TestEncodeInt16DeclaresItsBitDepth(t *testing.T) {
	for _, tc := range []struct {
		depth    int // as set on the image
		wantSsiz byte
		wantBack int // BitDepth after decoding
	}{
		{0, 0x8F, 16},
		{16, 0x8F, 16},
		{13, 0x8C, 13},
		{12, 0x8B, 12},
		{8, 0x87, 8},
		{2, 0x81, 2},
		{1, 0x80, 1},
	} {
		for _, ht := range []bool{false, true} {
			t.Run(fmt.Sprintf("depth=%d/ht=%v", tc.depth, ht), func(t *testing.T) {
				lo, hi := -(1 << (tc.wantBack - 1)), 1<<(tc.wantBack-1)-1
				const w, h = 9, 7
				plane := make([]int16, w*h)
				for i := range plane {
					// The ends, then a walk across the whole range.
					switch i % 3 {
					case 0:
						plane[i] = int16(lo)
					case 1:
						plane[i] = int16(hi)
					default:
						plane[i] = int16(lo + (hi-lo)*i/(w*h))
					}
				}
				o := DefaultOptions()
				o.Format = FormatJ2K
				o.HighThroughput = ht
				o.NumResolutions = 3
				var buf bytes.Buffer
				img := &Int16Image{Width: w, Height: h, Components: [][]int16{plane}, BitDepth: tc.depth}
				if err := EncodeInt16(&buf, img, o); err != nil {
					t.Fatal(err)
				}
				if got := sizSsiz(t, buf.Bytes(), 0); got != tc.wantSsiz {
					t.Errorf("Ssiz = %#02x, want %#02x", got, tc.wantSsiz)
				}
				back, err := DecodeInt16(bytes.NewReader(buf.Bytes()))
				if err != nil {
					t.Fatal(err)
				}
				if back.BitDepth != tc.wantBack {
					t.Errorf("decoded BitDepth = %d, want %d", back.BitDepth, tc.wantBack)
				}
				for i, want := range plane {
					if got := back.Components[0][i]; got != want {
						t.Fatalf("sample %d: got %d, want %d", i, got, want)
					}
				}
			})
		}
	}
}

// TestEncodeInt16RefusesSamplesItsDepthCannotHold checks the one thing a
// declared depth has to guarantee: that the samples fit it.
func TestEncodeInt16RefusesSamplesItsDepthCannotHold(t *testing.T) {
	plane := func(v int16) [][]int16 {
		p := make([]int16, 16)
		p[5] = v
		return [][]int16{p}
	}
	for _, tc := range []struct {
		name  string
		depth int
		value int16
		want  string // "" for no error
	}{
		{"12-bit top", 12, 2047, ""},
		{"12-bit bottom", 12, -2048, ""},
		{"12-bit one over", 12, 2048, "sample 5 is 2048, outside the 12-bit signed range -2048 to 2047"},
		{"12-bit one under", 12, -2049, "sample 5 is -2049, outside the 12-bit signed range -2048 to 2047"},
		{"1-bit holds -1 and 0", 1, -1, ""},
		{"1-bit does not hold 1", 1, 1, "outside the 1-bit signed range -1 to 0"},
		{"depth 17", 17, 0, "BitDepth 17"},
		{"depth -1", -1, 0, "BitDepth -1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := &Int16Image{Width: 4, Height: 4, Components: plane(tc.value), BitDepth: tc.depth}
			err := EncodeInt16(&bytes.Buffer{}, img, nil)
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("refused: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("err = %v, want one mentioning %q", err, tc.want)
			}
		})
	}
}

// TestDecodeInt16SaturatesAtTheDeclaredDepth decodes an irreversible 12-bit
// signed codestream written by OpenJPEG from a raster that sits at both ends of
// the range, so the decoded samples overshoot them.
//
// The overshoot has to be cut off at the range the codestream declares. It
// used to be cut off at the range of int16, so a 12-bit component could decode
// to values no 12-bit sample can have; OpenJPEG's own decode of this file
// spans exactly -2048 to 2047.
//
// This test is about the range only. How close the samples are to OpenJPEG's
// is a separate matter, which TestTruncatedPassesThroughDecodeConfig holds on
// a file of the same kind. This file's code-blocks are truncated, and until
// the decoder honored the coding-pass count 467 of its 480 samples were more
// than one count from OpenJPEG's; one now differs, by one.
func TestDecodeInt16SaturatesAtTheDeclaredDepth(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "int16", "opj_lossy_s12.j2k"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeInt16(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if got.BitDepth != 12 {
		t.Errorf("BitDepth = %d, want 12", got.BitDepth)
	}
	lo, hi := got.Components[0][0], got.Components[0][0]
	for _, v := range got.Components[0] {
		lo, hi = min(lo, v), max(hi, v)
	}
	if lo < -2048 || hi > 2047 {
		t.Errorf("decoded samples span %d to %d, outside the 12-bit signed range", lo, hi)
	}
	// The file has to push against the ends, or this shows nothing.
	if lo != -2048 || hi != 2047 {
		t.Errorf("decoded samples span %d to %d; the fixture should saturate at -2048 and 2047", lo, hi)
	}
}
