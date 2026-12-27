package jpeg2000

import (
	"bytes"
	"math"
	"reflect"
	"testing"
)

// TestAFileWithNLTDeclaresItInRsiz holds defect 154. ISO/IEC 15444-2 A.3.10
// lets an NLT segment be present only where Rsiz has the bit for it, 0x0200,
// which Table A.2 gives under 0x8000, the bit of a file that uses Part 2.
// EncodeFloat and EncodeHalf wrote the segment and neither bit. A file without
// the segment has to have neither.
func TestAFileWithNLTDeclaresItInRsiz(t *testing.T) {
	const w, h = 24, 16
	fl := &FloatImage{Width: w, Height: h, Components: [][]float32{make([]float32, w*h)}}
	hf := &HalfImage{Width: w, Height: h, Components: [][]uint16{make([]uint16, w*h)}}
	for i := 0; i < w*h; i++ {
		fl.Components[0][i] = float32(math.Sin(float64(i))) * float32(i)
		hf.Components[0][i] = uint16(0x3000+i*13) | uint16(i&1)<<15
	}
	ht := func(on bool) *Options { return &Options{Format: FormatJ2K, HighThroughput: on, Lossless: true} }
	float := func(o *Options) func(*bytes.Buffer) error {
		return func(b *bytes.Buffer) error { return EncodeFloat(b, fl, o) }
	}
	half := func(o *Options) func(*bytes.Buffer) error {
		return func(b *bytes.Buffer) error { return EncodeHalf(b, hf, o) }
	}
	gray := func(o *Options) func(*bytes.Buffer) error {
		return func(b *bytes.Buffer) error { return Encode(b, optionNoise(w, h), o) }
	}
	for _, c := range []struct {
		name   string
		encode func(*bytes.Buffer) error
		rsiz   Profile
		nlt    bool
	}{
		// EncodeFloat always takes the HT block coder.
		{"float", float(ht(false)), 0xC200, true},
		{"float, HT asked for", float(ht(true)), 0xC200, true},
		{"half, HT", half(ht(true)), 0xC200, true},
		{"half, Part 1", half(ht(false)), 0x8200, true},
		{"integer, HT", gray(ht(true)), 0x4000, false},
		{"integer, Part 1", gray(ht(false)), 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var b bytes.Buffer
			if err := c.encode(&b); err != nil {
				t.Fatal(err)
			}
			cs := b.Bytes()
			siz := mainHeaderSegment(t, cs, 0xFF51)
			if got := Profile(siz[0])<<8 | Profile(siz[1]); got != c.rsiz {
				t.Errorf("Rsiz is 0x%04X, want 0x%04X", uint16(got), uint16(c.rsiz))
			}
			if _, got := parseHeader(t, cs).NLTPrecision(0); got != c.nlt {
				t.Errorf("an NLT segment is there: %v, want %v", got, c.nlt)
			}
			if !c.nlt {
				return
			}
			// The refusal of files that need Part 2 must not take these. The
			// entry points that return samples are below, where they can: an
			// image.Image does not hold signed samples.
			for _, e := range layoutEntryPoints {
				if err := e.run(cs); err != nil {
					t.Errorf("%s: %v", e.name, err)
				}
			}
		})
	}

	var b bytes.Buffer
	if err := EncodeFloat(&b, fl, ht(true)); err != nil {
		t.Fatal(err)
	}
	gotF, err := DecodeFloat(bytes.NewReader(b.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotF.Components, fl.Components) {
		t.Error("DecodeFloat does not return the samples EncodeFloat was given")
	}
	for _, on := range []bool{true, false} {
		b.Reset()
		if err := EncodeHalf(&b, hf, ht(on)); err != nil {
			t.Fatal(err)
		}
		gotH, err := DecodeHalf(bytes.NewReader(b.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(gotH.Components, hf.Components) {
			t.Errorf("HT %v: DecodeHalf does not return the samples EncodeHalf was given", on)
		}
	}

	// No profile can be in the field with the two bits.
	for _, p := range []Profile{1, 2, ProfileBroadcastSingle | 11, ProfileIMF2K, ProfilePart2} {
		o := studioOptions(p, true)
		b.Reset()
		requireRefused(t, EncodeHalf(&b, hf, &o), &b, "Options.Profile")
	}
}

// TestTheProfileOfAFileIsTakenForItsReEncode gives Options.Profile what
// DecodeMetadata reports of a file, and requires the same file again, for each
// kind that declares something of itself. The number is one the file carries
// anyway, so any other kind has to refuse it.
func TestTheProfileOfAFileIsTakenForItsReEncode(t *testing.T) {
	const w, h = 24, 16
	fl := &FloatImage{Width: w, Height: h, Components: [][]float32{make([]float32, w*h)}}
	hf := &HalfImage{Width: w, Height: h, Components: [][]uint16{make([]uint16, w*h)}}
	for i := 0; i < w*h; i++ {
		fl.Components[0][i] = float32(math.Sin(float64(i))) * float32(i)
		hf.Components[0][i] = uint16(0x3000+i*13) | uint16(i&1)<<15
	}
	kinds := []struct {
		name    string
		profile Profile
		ht      bool
		encode  func(b *bytes.Buffer, o *Options) error
		takes   []Profile
	}{
		// 0x4000 is what a release that did not declare NLT reported of an HT
		// float file. It is still taken, and the file says 0xC200.
		{"float", 0xC200, false, func(b *bytes.Buffer, o *Options) error { return EncodeFloat(b, fl, o) }, []Profile{0x4000}},
		{"float, HT asked for", 0xC200, true, func(b *bytes.Buffer, o *Options) error { return EncodeFloat(b, fl, o) }, []Profile{0x4000}},
		{"half, HT", 0xC200, true, func(b *bytes.Buffer, o *Options) error { return EncodeHalf(b, hf, o) }, []Profile{0x4000}},
		{"half, Part 1", 0x8200, false, func(b *bytes.Buffer, o *Options) error { return EncodeHalf(b, hf, o) }, nil},
		{"integer, HT", 0x4000, true, func(b *bytes.Buffer, o *Options) error { return Encode(b, optionNoise(w, h), o) }, nil},
		{"integer, Part 1", 0, false, func(b *bytes.Buffer, o *Options) error { return Encode(b, optionNoise(w, h), o) }, nil},
	}
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			o := Options{Format: FormatJ2K, Lossless: true, HighThroughput: k.ht}
			var first bytes.Buffer
			if err := k.encode(&first, &o); err != nil {
				t.Fatal(err)
			}
			m, err := DecodeMetadata(bytes.NewReader(first.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			if m.Profile != k.profile {
				t.Fatalf("Metadata.Profile is 0x%04X, want 0x%04X", uint16(m.Profile), uint16(k.profile))
			}
			for _, p := range append([]Profile{m.Profile}, k.takes...) {
				o.Profile = p
				var again bytes.Buffer
				if err := k.encode(&again, &o); err != nil {
					t.Errorf("Options.Profile 0x%04X: %v", uint16(p), err)
				} else if !bytes.Equal(again.Bytes(), first.Bytes()) {
					t.Errorf("Options.Profile 0x%04X gives another file", uint16(p))
				}
			}
			for _, p := range []Profile{0x4000, 0x8000, 0x8200, 0xC000, 0xC200, 0x0200 | 0x4000} {
				taken := p == k.profile
				for _, q := range k.takes {
					taken = taken || p == q
				}
				if taken {
					continue
				}
				o.Profile = p
				var b bytes.Buffer
				requireRefused(t, k.encode(&b, &o), &b, "Options.Profile")
			}
		})
	}
}
