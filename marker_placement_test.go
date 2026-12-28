package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"reflect"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// Where a marker segment may stand, and how many of it there may be: Table A.2
// of ISO/IEC 15444-1, with CPF from 15444-15 and NLT from 15444-2.
//
// This library does not hold a file to the table where it reads it right anyway.
// A segment in a header that does not allow it, or one too many, is stepped over
// or replaces the one before it, as OpenJPH reads it, and OpenJPEG where it reads
// it at all. Every row below that is not refused is therefore
//
//	forbidden by Table A.2, tolerated: a reference decoder reads it
//
// and is here so that each can be looked at, and turned over. What is refused is
// a header read wrong: a delimiter taken for a segment, and a code that is no
// marker, which are in headerCases.

type headerPlace int

const (
	mainHeader headerPlace = 1 << iota
	firstTilePart
	laterTilePart
	inTheData // among the packets, and in no header

	anyTilePart = firstTilePart | laterTilePart
)

func (p headerPlace) String() string {
	return map[headerPlace]string{mainHeader: "the main header", firstTilePart: "the first tile-part header",
		laterTilePart: "a later tile-part header"}[p]
}

type howMany int

const (
	onlyOne         howMany = iota // in each header that has it
	oneForComponent                // in each header, for each component
	anyNumber                      // as many as it takes, told apart by an index or not at all
)

// placements is the table. body is a segment that changes nothing in a file it
// is put in, made from the file.
var placements = []struct {
	marker codestream.Marker
	where  headerPlace
	many   howMany
	body   func(t *testing.T, cs []byte) []byte
}{
	{codestream.SIZ, mainHeader, onlyOne, bodyOf(codestream.SIZ)},
	{codestream.CAP, mainHeader, onlyOne, fixedBody(0x20, 0, 0, 0, 0, 0)}, // Part 3: refused where it is read
	{0xFF56 /* PRF */, mainHeader, onlyOne, fixedBody(16, 0)},
	{0xFF59 /* CPF */, mainHeader, onlyOne, fixedBody(0, 1)},
	{codestream.COD, mainHeader | firstTilePart, onlyOne, bodyOf(codestream.COD)},
	{codestream.COC, mainHeader | firstTilePart, oneForComponent, func(t *testing.T, cs []byte) []byte {
		return append([]byte{0, bodyOf(codestream.COD)(t, cs)[0] & 1}, codSPcod(t, cs)...)
	}},
	{codestream.QCD, mainHeader | firstTilePart, onlyOne, bodyOf(codestream.QCD)},
	{codestream.QCC, mainHeader | firstTilePart, oneForComponent, func(t *testing.T, cs []byte) []byte {
		return append([]byte{0}, qcdBody(t, cs)...)
	}},
	{codestream.RGN, mainHeader | firstTilePart, oneForComponent, fixedBody(0, 0, 0)},
	{codestream.POC, mainHeader | anyTilePart, onlyOne, func(t *testing.T, cs []byte) []byte {
		b := bodyOf(codestream.COD)(t, cs)
		return []byte{0, 0, b[2], b[3], 33, 255, b[1]} // the COD's progression
	}},
	{codestream.TLM, mainHeader, anyNumber, fixedBody(0, 0x50, 0, 0, 0, 0, 99)},
	{codestream.PLM, mainHeader, anyNumber, fixedBody(0, 1, 1)},
	{codestream.PLT, anyTilePart, anyNumber, fixedBody(0, 1)},
	{codestream.PPM, mainHeader, anyNumber, fixedBody(0, 0, 0, 0, 1, 0x80)},
	{codestream.PPT, anyTilePart, anyNumber, fixedBody(0, 0x80)},
	{codestream.SOP, inTheData, anyNumber, fixedBody(0, 0)},
	{codestream.CRG, mainHeader, onlyOne, func(t *testing.T, cs []byte) []byte {
		return make([]byte, 4*int(parseHeader(t, cs).NumComponents))
	}},
	{codestream.COM, mainHeader | anyTilePart, anyNumber, fixedBody(0, 1, 'x')},
	{codestream.NLT, mainHeader | firstTilePart, oneForComponent, nil}, // TestAnNLTSegmentInATilePartHeaderIsRefused
}

func fixedBody(b ...byte) func(*testing.T, []byte) []byte {
	return func(*testing.T, []byte) []byte { return b }
}

// bodyOf is what a segment of the main header holds.
func bodyOf(m codestream.Marker) func(*testing.T, []byte) []byte {
	return func(t *testing.T, cs []byte) []byte {
		pos, n := mainSegment(t, cs, m)
		return append([]byte(nil), cs[pos+4:pos+n]...)
	}
}

// putIn puts a segment last in a header: the main one, that of the first
// tile-part, or that of the second, which is of the same tile.
func putIn(t *testing.T, cs []byte, where headerPlace, seg []byte) []byte {
	t.Helper()
	switch where {
	case mainHeader:
		return inMainHeader(t, cs, seg)
	case firstTilePart:
		return inTilePartHeader(t, cs, 0, seg)
	}
	first := firstSOT(cs)
	second := first + int(binary.BigEndian.Uint32(cs[first+6:]))
	if cs[second+1] != 0x90 || !bytes.Equal(cs[second+4:second+6], cs[first+4:first+6]) {
		t.Fatal("the second tile-part is not of the first tile")
	}
	out := splice(cs, second+12, 0, seg)
	binary.BigEndian.PutUint32(out[second+6:], binary.BigEndian.Uint32(out[second+6:])+uint32(len(seg)))
	return out
}

// TestAMarkerSegmentOutOfPlaceChangesNothing puts each segment of the table in
// each header it does not allow, and a second time in the first it does, in a
// Part 1 file and an HT file of several tile-parts to a tile.
func TestAMarkerSegmentOutOfPlaceChangesNothing(t *testing.T) {
	for _, base := range []string{"layers-tpr-RPCL.j2k", "tpr-tiles.j2c"} {
		cs := oracleFile(t, base)
		want, err := DecodeFloat(bytes.NewReader(cs))
		if err != nil {
			t.Fatal(err)
		}
		same := func(name string, edited []byte) {
			t.Helper()
			for _, tol := range []Tolerance{Strict, Tolerant} {
				var rep Report
				got, err := DecodeFloatConfig(bytes.NewReader(edited), &Config{Tolerance: tol, Report: &rep})
				if err != nil || len(rep.Tolerated) > 0 {
					t.Errorf("%s, %s: %v, reported %v", base, name, err, rep.Tolerated)
				} else if !reflect.DeepEqual(got.Components, want.Components) {
					t.Errorf("%s, %s: other samples", base, name)
				}
			}
			if _, err := DecodeMetadata(bytes.NewReader(edited)); err != nil {
				t.Errorf("%s, %s: DecodeMetadata: %v", base, name, err)
			}
			if _, err := BuildPacketIndex(edited); err != nil {
				t.Errorf("%s, %s: BuildPacketIndex: %v", base, name, err)
			}
		}
		for _, p := range placements {
			if p.body == nil {
				continue
			}
			if p.marker == codestream.POC && strings.HasSuffix(base, "c") {
				continue // its packets are counted for 48 layers of nothing: the Part 1 file has the row
			}
			seg := segment(p.marker, p.body(t, cs)...)
			for _, where := range []headerPlace{mainHeader, firstTilePart, laterTilePart} {
				if p.where&where == 0 {
					same(fmt.Sprintf("%v in %v", p.marker, where), putIn(t, cs, where, seg))
				}
			}
			if p.many == anyNumber || p.marker == codestream.CAP {
				continue // the Part 3 CAP is refused where the table allows it
			}
			for _, where := range []headerPlace{mainHeader, firstTilePart} {
				if p.where&where != 0 {
					same(fmt.Sprintf("%v twice in %v", p.marker, where), putIn(t, putIn(t, cs, where, seg), where, seg))
				}
			}
		}
	}

	// A CAP twice, the second with no capability in it.
	ht := oracleFile(t, "tpr-tiles.j2c")
	pos, n := mainSegment(t, ht, codestream.CAP)
	for name, second := range map[string][]byte{"the same": ht[pos : pos+n], "Pcap 0": segment(codestream.CAP, 0, 0, 0, 0)} {
		got, err := DecodeFloat(bytes.NewReader(splice(ht, pos+n, 0, second)))
		want, _ := DecodeFloat(bytes.NewReader(ht))
		if err != nil || !reflect.DeepEqual(got.Components, want.Components) {
			t.Errorf("CAP twice, %s: %v, or other samples", name, err)
		}
	}
}

// TestTheLastOfTwoSegmentsIsInForce: Table A.2 has one COD, QCD, COC of a
// component and QCC of a component in a header. Of two that differ the last is
// used, as OpenJPEG uses it, so the file decodes as the one that has only that.
// And a QCD in a later tile-part header, where the table allows it in the first,
// is the whole tile's.
func TestTheLastOfTwoSegmentsIsInForce(t *testing.T) {
	const base = "blocks16.j2k"
	cs := oracleFile(t, base)
	cod, qcd := bodyOf(codestream.COD)(t, cs), qcdBody(t, cs)
	otherCOD, otherQCD := append([]byte(nil), cod...), append([]byte(nil), qcd...)
	otherCOD[6]++    // the code-block width
	otherQCD[1] += 8 // the exponent of the LL band
	coc := func(cod []byte) []byte { return cocFor(0, cod[0]&1, cod[5:]...) }

	parts := oracleFile(t, "layers-tpr-RPCL.j2k")
	partsQCD := qcdBody(t, parts)
	partsQCD[1] += 8
	inPart := func(where headerPlace) []byte { return putIn(t, parts, where, segment(codestream.QCD, partsQCD...)) }

	for _, c := range []struct {
		name       string
		two, alone []byte
	}{
		{"COD", inMainHeader(t, cs, segment(codestream.COD, otherCOD...)), patched(codestream.COD, 0, otherCOD...)(t, cs)},
		{"QCD", inMainHeader(t, cs, segment(codestream.QCD, otherQCD...)), patched(codestream.QCD, 0, otherQCD...)(t, cs)},
		{"COC", inMainHeader(t, inMainHeader(t, cs, coc(cod)), coc(otherCOD)), inMainHeader(t, cs, coc(otherCOD))},
		{"QCC", inMainHeader(t, inMainHeader(t, cs, qccFor(0, qcd...)), qccFor(0, otherQCD...)), inMainHeader(t, cs, qccFor(0, otherQCD...))},
		{"QCD in a tile-part header", inTilePartHeader(t, inTilePartHeader(t, cs, 0, segment(codestream.QCD, qcd...)), 0, segment(codestream.QCD, otherQCD...)),
			inTilePartHeader(t, cs, 0, segment(codestream.QCD, otherQCD...))},
		{"QCD in a later tile-part header", inPart(laterTilePart), inPart(firstTilePart)},
	} {
		want, err := DecodeFloat(bytes.NewReader(c.alone))
		if err != nil {
			t.Errorf("%s alone: %v", c.name, err)
			continue
		}
		got, err := DecodeFloat(bytes.NewReader(c.two))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !reflect.DeepEqual(got.Components, want.Components) {
			t.Errorf("%s: not the samples of the file with the last alone", c.name)
		}
		if one, err := DecodeFloat(bytes.NewReader(map[bool][]byte{true: parts, false: cs}[strings.Contains(c.name, "later")])); err != nil {
			t.Fatal(err)
		} else if reflect.DeepEqual(got.Components, one.Components) {
			t.Errorf("%s: the second segment changes nothing, and it has to for this to say anything", c.name)
		}
	}
}

// TestFieldsAtOddsAreReadAsOpenJPEGReadsThem: header fields that do not go together
// and are read all the same. No file with two fields at odds has a right answer.
// These are tolerated because opj_decompress 2.5.4 reads them, and to the samples
// this library returns: exactly with the 5/3 wavelet, and with the 9/7 all but 14
// of 5,760, which are off by one, as they are in any file.
func TestFieldsAtOddsAreReadAsOpenJPEGReadsThem(t *testing.T) {
	img := image.NewYCbCr(image.Rect(0, 0, 48, 40), image.YCbCrSubsampleRatio444)
	for i := range img.Y {
		img.Y[i], img.Cb[i], img.Cr[i] = uint8(i*i>>3), uint8(i*7), uint8(i*i>>5)
	}
	file := func(o Options) []byte {
		var b bytes.Buffer
		o.Format, o.NumResolutions = FormatJ2K, 3
		if err := Encode(&b, img, &o); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	lossless, lossy := file(Options{Lossless: true}), file(Options{Quality: 90})
	const ssiz2, transform, wavelet = 36 + 2*3, 4, 9 // offsets in SIZ and COD
	decode := func(name string, cs []byte) *FloatImage {
		got, err := DecodeFloat(bytes.NewReader(cs))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := DecodeMetadata(bytes.NewReader(cs)); err != nil {
			t.Errorf("%s: DecodeMetadata: %v", name, err)
		}
		if _, err := BuildPacketIndex(cs); err != nil {
			t.Errorf("%s: BuildPacketIndex: %v", name, err)
		}
		return got
	}

	decode("the 9/7 with no quantization", patched(codestream.COD, wavelet, 0)(t, lossless))
	decode("the 5/3 with step sizes", patched(codestream.COD, wavelet, 1)(t, lossy))

	// The component transform over a third component of nine bits. Its level
	// shift is 256 for 128, and nothing else is changed.
	transformed := patched(codestream.COD, transform, 1)(t, lossless)
	want := decode("the component transform", transformed)
	got := decode("the component transform over two depths", patched(codestream.SIZ, ssiz2, 8)(t, transformed))
	for c := range want.Components {
		for i, v := range want.Components[c] {
			if c == 2 {
				if v == 0 || v == 255 {
					continue // held to the range of eight bits
				}
				v += 128
			}
			if got.Components[c][i] != v {
				t.Fatalf("two depths: component %d sample %d is %v, want %v", c, i, got.Components[c][i], v)
			}
		}
	}
}
