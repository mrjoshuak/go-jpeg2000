package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// The NLT marker segment, ISO/IEC 15444-2 A.3.10: the marker, Lnlt, a 16-bit
// Cnlt, BDnlt and Tnlt. These are the offsets of the last three from the
// marker.
const (
	nltCnlt  = 4
	nltBDnlt = 6
	nltTnlt  = 7
)

// readOracleFloats returns the samples of testdata/oracle/float24x16.pfm as
// bit patterns, top row first. A PFM file holds its bottom row first, and this
// one is little-endian, which its negative scale line says.
func readOracleFloats(t *testing.T) (w, h int, bits []uint32) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "oracle", "float24x16.pfm"))
	if err != nil {
		t.Fatal(err)
	}
	var magic string
	var scale float64
	if n, err := fmt.Sscanf(string(raw[:32]), "%s\n%d %d\n%g\n", &magic, &w, &h, &scale); err != nil || n != 4 {
		t.Fatalf("float24x16.pfm: not a PFM header (%v)", err)
	}
	if magic != "Pf" || scale >= 0 || len(raw) < w*h*4 {
		t.Fatalf("float24x16.pfm: want a one-component little-endian PFM, have %q with scale %g and %d bytes", magic, scale, len(raw))
	}
	body := raw[len(raw)-w*h*4:]
	bits = make([]uint32, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			bits[y*w+x] = binary.LittleEndian.Uint32(body[((h-1-y)*w+x)*4:])
		}
	}
	return w, h, bits
}

// nltFixture reads one of OpenJPH's float files and returns it with the
// offset of its NLT marker segment, after checking the segment is the one the
// test is about: the only one, six bytes, for every component, type 3, with
// BDnlt equal to the component's Ssiz.
func nltFixture(t *testing.T, name string, ssiz byte) (cs []byte, pos int) {
	t.Helper()
	cs, err := os.ReadFile(filepath.Join("testdata", "oracle", name))
	if err != nil {
		t.Fatal(err)
	}
	pos, n := mainSegment(t, cs, codestream.NLT)
	seg := cs[pos : pos+n]
	if n != 8 || binary.BigEndian.Uint16(seg[nltCnlt:]) != codestream.NLTAllComponents ||
		seg[nltBDnlt] != ssiz || seg[nltTnlt] != codestream.NLTTypeBinaryComplement {
		t.Fatalf("%s: the NLT segment is % x, want Lnlt 6, Cnlt 0xffff, BDnlt %#02x, Tnlt 3", name, seg, ssiz)
	}
	if bytes.Count(cs[:pos+n+64], []byte{0xff, 0x76}) != 1 {
		t.Fatalf("%s: more than one NLT marker in the main header", name)
	}
	h, err := parseMainHeader(cs)
	if err != nil {
		t.Fatal(err)
	}
	if h.NumComponents != 1 || h.ComponentInfo[0].BitDepth != ssiz {
		t.Fatalf("%s: %d components, Ssiz %#02x; want one with Ssiz %#02x", name, h.NumComponents, h.ComponentInfo[0].BitDepth, ssiz)
	}
	return cs, pos
}

// with returns cs with the byte at off replaced.
func with(cs []byte, off int, v byte) []byte {
	out := append([]byte(nil), cs...)
	out[off] = v
	return out
}

// nltEntryPoints is every way this package returns samples, the two that
// accept only one kind of image included: an NLT segment is what tells
// DecodeHalf and DecodeInt16 which kind they have.
func nltEntryPoints() []entryPoint {
	return append(append([]entryPoint{}, sampleEntryPoints...),
		entryPoint{"DecodeHalf", func(cs []byte) error {
			_, err := DecodeHalf(bytes.NewReader(cs))
			return err
		}},
		entryPoint{"DecodeInt16", func(cs []byte) error {
			_, err := DecodeInt16(bytes.NewReader(cs))
			return err
		}},
		entryPoint{"NewProgressiveDecoder", mainHeaderOnly},
	)
}

// TestNLTTypesOtherThanThreeAreRefused holds the decoder to the Tnlt of an NLT
// marker segment (ISO/IEC 15444-2 A.3.10), which it stored and did not read. It applied type 3, the sign-magnitude transform, to a
// component with an NLT segment of any type.
//
// The files are OpenJPH's: ojph_compress 0.33.0 writes one NLT segment for a
// .pfm input, type 3 for every component, and nothing installed writes any
// other, so the other types are reached by changing that one byte. What
// ojph_expand does with each edited file is the expectation:
//
//   - Tnlt 0 says the component has no non-linearity. It decodes the file to
//     samples that all differ from the unedited file's.
//   - Tnlt 1, 2, 4 and 255 it refuses ("Unsupported nonlinearity type", or
//     for 2 and 4 "invalid number of points field").
//   - Cnlt 0 in place of 0xFFFF on a one-component image changes nothing.
//
// Before the check this decoder returned the unedited file's samples for all
// of the first two, with a nil error, from every entry point that took the
// file at all.
func TestNLTTypesOtherThanThreeAreRefused(t *testing.T) {
	w, h, src := readOracleFloats(t)

	// The controls: the unedited files decode to what OpenJPH decodes them to.
	// ojph_expand returns the source floats from the 32-bit file, and from the
	// 16-bit one the source with the low sixteen bits of each pattern cleared,
	// which is what -bit_depth 16 keeps.
	cs32, pos32 := nltFixture(t, "float24x16.j2c", 0x9f)
	img, err := DecodeFloat(bytes.NewReader(cs32))
	if err != nil {
		t.Fatalf("DecodeFloat of the unedited 32-bit file: %v", err)
	}
	if img.Width != w || img.Height != h || len(img.Components) != 1 {
		t.Fatalf("the 32-bit file decodes as %dx%d with %d components", img.Width, img.Height, len(img.Components))
	}
	for i, v := range img.Components[0] {
		if math.Float32bits(v) != src[i] {
			t.Fatalf("the unedited 32-bit file: sample %d is %#08x, the source has %#08x", i, math.Float32bits(v), src[i])
		}
	}
	cs16, pos16 := nltFixture(t, "float24x16-depth16.j2c", 0x8f)
	half, err := DecodeHalf(bytes.NewReader(cs16))
	if err != nil {
		t.Fatalf("DecodeHalf of the unedited 16-bit file: %v", err)
	}
	for i, v := range half.Components[0] {
		if uint32(v) != src[i]>>16 {
			t.Fatalf("the unedited 16-bit file: sample %d is %#04x, the source's high half is %#04x", i, v, src[i]>>16)
		}
	}

	refused := func(t *testing.T, cs []byte, want string) {
		t.Helper()
		for _, e := range nltEntryPoints() {
			err := e.run(cs)
			switch {
			case err == nil:
				t.Errorf("%s: returned no error", e.name)
			case !errors.Is(err, ErrUnsupportedFeature):
				t.Errorf("%s: the error does not wrap ErrUnsupportedFeature: %v", e.name, err)
			case !strings.Contains(err.Error(), want):
				t.Errorf("%s: the error does not name the feature.\n  got:  %v\n  want: %s", e.name, err, want)
			}
		}
		// The segment says nothing about where a packet is, so the two entry
		// points that only locate packets have nothing to refuse, and the
		// header is still read.
		for _, e := range layoutEntryPoints {
			if err := e.run(cs); err != nil {
				t.Errorf("%s: refused a codestream whose packets are where they always are: %v", e.name, err)
			}
		}
		if m, err := DecodeMetadata(bytes.NewReader(cs)); err != nil || m.Width != w || m.Height != h {
			t.Errorf("DecodeMetadata: %v, %+v", err, m)
		}
	}

	for _, f := range []struct {
		name string
		cs   []byte
		pos  int
		ssiz byte
	}{{"32-bit", cs32, pos32, 0x9f}, {"16-bit", cs16, pos16, 0x8f}} {
		for _, tnlt := range []byte{0, 1, 2, 4, 255} {
			t.Run(fmt.Sprintf("%s, Tnlt %d", f.name, tnlt), func(t *testing.T) {
				refused(t, with(f.cs, f.pos+nltTnlt, tnlt), fmt.Sprintf("NLT type %d,", tnlt))
			})
		}
	}

	// Naming the one component by its index is the same statement as naming
	// all of them, and decodes to the same samples.
	t.Run("Cnlt 0", func(t *testing.T) {
		named := append([]byte(nil), cs32...)
		binary.BigEndian.PutUint16(named[pos32+nltCnlt:], 0)
		got, err := DecodeFloat(bytes.NewReader(named))
		if err != nil {
			t.Fatal(err)
		}
		if n, first := sameFloatBits(img.Components[0], got.Components[0]); n != 0 {
			t.Fatalf("%d samples differ from the unedited file's, first at %d", n, first)
		}
	})

	// A gamma or lookup-table segment carries parameters after Tnlt, and
	// Lnlt counts them. The parser stopped at Tnlt and took what followed for
	// the next marker, so such a file failed as "failed to skip marker
	// 0x0000". It has to be read to its end and refused for what it is.
	t.Run("Tnlt 1 with parameters", func(t *testing.T) {
		long := splice(with(cs32, pos32+nltTnlt, 1), pos32+8, 0, make([]byte, 17))
		binary.BigEndian.PutUint16(long[pos32+2:], 6+17)
		refused(t, long, "NLT type 1,")
	})

	// Type 3 has no parameters. OpenJPH refuses a type 3 segment of another
	// length ("it has an incorrect length of 10"), and so does this parser:
	// that is a malformed segment, not a feature.
	t.Run("Tnlt 3 with four bytes too many", func(t *testing.T) {
		long := splice(cs32, pos32+8, 0, make([]byte, 4))
		binary.BigEndian.PutUint16(long[pos32+2:], 10)
		_, err := DecodeFloat(bytes.NewReader(long))
		if err == nil || errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), "10 bytes long, want 6") {
			t.Errorf("want a parse error giving the length, got %v", err)
		}
	})
}

// everyNLTReader runs a codestream through every reader, strict and tolerant, and
// hands each error to check. Nothing may be listed as tolerated.
func everyNLTReader(t *testing.T, cs []byte, check func(name string, err error)) {
	t.Helper()
	area := image.Rect(0, 0, 8, 8)
	readers := append(append(nltEntryPoints(), layoutEntryPoints...),
		entryPoint{"DecodeMetadata", func(cs []byte) error {
			_, err := DecodeMetadata(bytes.NewReader(cs))
			return err
		}},
		entryPoint{"image.DecodeConfig", func(cs []byte) error {
			_, _, err := image.DecodeConfig(bytes.NewReader(cs))
			return err
		}},
		entryPoint{"image.Decode", func(cs []byte) error {
			_, _, err := image.Decode(bytes.NewReader(cs))
			return err
		}},
		entryPoint{"DecodeFloatConfig of a region", func(cs []byte) error {
			_, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
			return err
		}},
		entryPoint{"NewProgressiveDecoderFromCodestream", func(cs []byte) error {
			_, err := NewProgressiveDecoderFromCodestream(cs)
			return err
		}},
	)
	defer SetDefaultTolerance(Strict)
	for _, tol := range []Tolerance{Strict, Tolerant} {
		SetDefaultTolerance(tol)
		for _, e := range readers {
			check(fmt.Sprintf("%s, tolerance %d", e.name, tol), e.run(cs))
		}
		rep := &Report{}
		_, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: tol, Report: rep})
		check(fmt.Sprintf("DecodeFloatConfig with a report, tolerance %d", tol), err)
		if len(rep.Tolerated) != 0 {
			t.Errorf("tolerance %d: the report lists %v", tol, rep.Tolerated)
		}
	}
}

// TestAnNLTDepthOtherThanTheComponentsIsMalformed gives an NLT segment of type 3
// a BDnlt that is not the component's Ssiz, which ISO/IEC 15444-2 K.2.3 does not
// allow, and requires every reader to refuse the file as malformed, those that
// read the main header alone and a tolerant decode among them. ojph_expand 0.33.0
// refuses each ("Mismatch between Ssiz ... and BDnlt").
//
// A segment for one component stands in front of one for all of them (A.3.10), so
// the depth of the second is not asked of that component. ojph_expand decodes
// those files, with the segments in either order, to the samples of the unedited
// one.
func TestAnNLTDepthOtherThanTheComponentsIsMalformed(t *testing.T) {
	for _, f := range []struct {
		name  string
		ssiz  byte
		other []byte
	}{
		// The sign alone, a depth one less, and the depth of the other file.
		{"float24x16.j2c", 0x9f, []byte{0x1f, 0x9e, 0x8f}},
		{"float24x16-depth16.j2c", 0x8f, []byte{0x0f, 0x8e, 0x9f}},
	} {
		cs, pos := nltFixture(t, f.name, f.ssiz)
		seg := func(cnlt uint16, bdnlt byte) []byte {
			return segment(codestream.NLT, byte(cnlt>>8), byte(cnlt), bdnlt, 3)
		}
		for _, bd := range f.other {
			for _, c := range []struct {
				name string
				segs [][]byte
			}{
				{"for all", [][]byte{seg(codestream.NLTAllComponents, bd)}},
				{"for the component", [][]byte{seg(0, bd)}},
				{"for the component, and a right one for all", [][]byte{seg(codestream.NLTAllComponents, f.ssiz), seg(0, bd)}},
			} {
				t.Run(fmt.Sprintf("%s, BDnlt %#02x %s", f.name, bd, c.name), func(t *testing.T) {
					want := fmt.Sprintf("NLT type 3 over a depth or sign other than the component's, which ISO/IEC 15444-2 K.2.3 "+
						"does not allow (component 0: BDnlt %#02x, Ssiz %#02x)", bd, f.ssiz)
					everyNLTReader(t, splice(cs, pos, 8, bytes.Join(c.segs, nil)), func(name string, err error) {
						if err == nil || errors.Is(err, ErrUnsupportedFeature) || errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), want) {
							t.Errorf("%s: %v\nwant an error of no kind that says %s", name, err, want)
						}
					})
				})
			}

			// With a multiple component transform BDnlt is held to the CBD
			// segment, not to Ssiz, and the transform is what is refused.
			t.Run(fmt.Sprintf("%s, BDnlt %#02x with a CBD segment", f.name, bd), func(t *testing.T) {
				mct := addMain(codestream.CBD, 0, 1, bd)(t, with(cs, pos+nltBDnlt, bd))
				everyNLTReader(t, mct, func(name string, err error) {
					checkRefusal(t, name, err, "a multiple component transform")
				})
			})
		}

		want, err := DecodeFloat(bytes.NewReader(cs))
		if err != nil {
			t.Fatal(err)
		}
		for name, segs := range map[string][][]byte{
			"after": {seg(codestream.NLTAllComponents, f.other[2]), seg(0, f.ssiz)},
			"first": {seg(0, f.ssiz), seg(codestream.NLTAllComponents, f.other[2])},
		} {
			t.Run(f.name+", the component's own segment "+name, func(t *testing.T) {
				both := splice(cs, pos, 8, bytes.Join(segs, nil))
				got, err := DecodeFloat(bytes.NewReader(both))
				if err != nil {
					t.Fatal(err)
				}
				if n, first := sameFloatBits(want.Components[0], got.Components[0]); n != 0 {
					t.Errorf("%d samples differ from the unedited file's, first at %d", n, first)
				}
				// DecodeHalf and DecodeInt16 each take one kind of image.
				unedited := map[string]string{}
				everyNLTReader(t, cs, func(name string, err error) { unedited[name] = fmt.Sprint(err) })
				everyNLTReader(t, both, func(name string, err error) {
					if fmt.Sprint(err) != unedited[name] {
						t.Errorf("%s: %v, and of the unedited file %s", name, err, unedited[name])
					}
				})
			})
		}
	}
}

// TestOfTwoNLTSegmentsForOneComponentTheLastIsUsed gives a main header two NLT
// segments of type 3 for one component, or two for all. ISO/IEC 15444-2 A.3.10
// allows one of each. OpenJPH 0.33.0 goes by the last, which the subtest of its name
// holds, and so does every reader here: the file is read where the last has the
// component's depth, and is malformed where it does not.
func TestOfTwoNLTSegmentsForOneComponentTheLastIsUsed(t *testing.T) {
	const right, wrong, all = 0x9f, 0x8f, codestream.NLTAllComponents
	cs, pos := nltFixture(t, "float24x16.j2c", right)
	want, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		t.Fatal(err)
	}
	// DecodeHalf, DecodeInt16 and others refuse this kind of image.
	unedited := map[string]string{}
	everyNLTReader(t, cs, func(name string, err error) { unedited[name] = fmt.Sprint(err) })

	type nlt struct {
		cnlt  uint16
		bdnlt byte
	}
	forms := []struct {
		name  string
		segs  []nlt
		reads bool
	}{
		{"two right defaults", []nlt{{all, right}, {all, right}}, true},
		{"a right default and then a wrong one", []nlt{{all, right}, {all, wrong}}, false},
		{"a wrong default and then a right one", []nlt{{all, wrong}, {all, right}}, true},
		{"its own right and then its own wrong", []nlt{{all, right}, {0, right}, {0, wrong}}, false},
		{"its own wrong and then its own right", []nlt{{all, right}, {0, wrong}, {0, right}}, true},
	}
	file := func(segs []nlt) []byte {
		var b []byte
		for _, s := range segs {
			b = append(b, segment(codestream.NLT, byte(s.cnlt>>8), byte(s.cnlt), s.bdnlt, 3)...)
		}
		return splice(cs, pos, 8, b)
	}
	for _, f := range forms {
		t.Run(f.name, func(t *testing.T) {
			edited := file(f.segs)
			everyNLTReader(t, edited, func(name string, err error) {
				switch {
				case f.reads && fmt.Sprint(err) != unedited[name]:
					t.Errorf("%s: %v, and of the unedited file %s", name, err, unedited[name])
				case !f.reads && (err == nil || errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), "K.2.3 does not allow")):
					t.Errorf("%s: %v, want it refused as malformed by K.2.3", name, err)
				}
			})
			if !f.reads {
				return
			}
			got, err := DecodeFloat(bytes.NewReader(edited))
			if err != nil {
				t.Fatal(err)
			}
			if n, first := sameFloatBits(want.Components[0], got.Components[0]); n != 0 {
				t.Errorf("%d samples differ from the unedited file's, first at %d", n, first)
			}
		})
	}

	t.Run("ojph_expand", func(t *testing.T) {
		tool := quantTool(t, "ojph_expand")
		dir := t.TempDir()
		expand := func(cs []byte) (pfm []byte, text string, err error) {
			in, out := filepath.Join(dir, "in.j2c"), filepath.Join(dir, "out.pfm")
			if err := os.WriteFile(in, cs, 0o644); err != nil {
				t.Fatal(err)
			}
			said, err := exec.Command(tool, "-i", in, "-o", out).CombinedOutput()
			if err != nil {
				return nil, string(said), err
			}
			pfm, err = os.ReadFile(out)
			return pfm, string(said), err
		}
		base, text, err := expand(cs)
		if err != nil {
			t.Fatalf("the unedited file: %v\n%s", err, text)
		}
		for _, f := range forms {
			pfm, text, err := expand(file(f.segs))
			switch {
			case f.reads && (err != nil || !bytes.Equal(pfm, base)):
				t.Errorf("%s: %v, want the unedited file's picture\n%s", f.name, err, text)
			case !f.reads && (err == nil || !strings.Contains(text, "Mismatch between Ssiz")):
				t.Errorf("%s: %v, want it to refuse the depth\n%s", f.name, err, text)
			}
		}
	})
}

// TestAnNLTSegmentInATilePartHeaderIsRefused holds defect 164. ISO/IEC 15444-2
// A.3.10 has the segment in the "main and first tile-part header of a given
// tile", and that of a tile in front of the main header's. It was passed over: a
// half file with its segment there came back from DecodeFloat as the integers it
// is coded in, and from DecodeInt16 as float bit patterns, with no error.
//
// The file is a valid one, so the error is ErrUnsupportedFeature, whatever the
// type is and whichever kind of image is asked for. Nothing is wrong with its main
// header or with where its packets are.
func TestAnNLTSegmentInATilePartHeaderIsRefused(t *testing.T) {
	const want = "an NLT segment in a tile-part header"
	half, _ := nltFixture(t, "float24x16-depth16.j2c", 0x8f)
	float, _ := nltFixture(t, "float24x16.j2c", 0x9f)
	parts := oracleFile(t, "layers-tpr-RPCL.j2k")
	for _, c := range []struct {
		name string
		cs   []byte
	}{
		{"half, type 3 moved there", without(codestream.NLT, true)(t, half)},
		{"float, type 3 moved there", without(codestream.NLT, true)(t, float)},
		{"half, type 3 again", addTile(codestream.NLT, 0xFF, 0xFF, 0x8F, 3)(t, half)},
		{"half, type 0, which turns the main header's off", addTile(codestream.NLT, 0, 0, 0x8F, 0)(t, half)},
		{"integers, type 1", addTile(codestream.NLT, 0, 0, 7, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)(t, oracleFile(t, "blocks16.j2k"))},
		{"integers, type 2", addTile(codestream.NLT, 0, 0, 7, 2, 0, 0)(t, oracleFile(t, "blocks16.j2k"))},
		{"integers, a later tile-part", putIn(t, parts, laterTilePart, segment(codestream.NLT, 0, 0, 7, 3))},
	} {
		for _, e := range nltEntryPoints() {
			if e.name == "NewProgressiveDecoder" {
				continue // it is given a main header alone
			}
			checkRefusal(t, c.name+", "+e.name, e.run(c.cs), want)
		}
		_, err := DecodeFloatConfig(bytes.NewReader(c.cs), &Config{Tolerance: Tolerant})
		checkRefusal(t, c.name+", Tolerant", err, want)

		if _, err := DecodeMetadata(bytes.NewReader(c.cs)); err != nil {
			t.Errorf("%s: DecodeMetadata: %v", c.name, err)
		}
		for _, e := range layoutEntryPoints {
			if err := e.run(c.cs); err != nil {
				t.Errorf("%s, %s: %v", c.name, e.name, err)
			}
		}
	}
}
