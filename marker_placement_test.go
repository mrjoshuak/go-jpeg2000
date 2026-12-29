package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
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
// or replaces the one before it. A segment out of its header is read so by
// OpenJPH 0.33.0 and refused by opj_decompress 2.5.4 ("Marker is not compliant
// with its position"). Of two the last is in force in OpenJPEG too; OpenJPH
// refuses two COC or two QCC of one component, and reads no QCD or QCC of a
// tile-part header at all. Every row below that is not refused is therefore
//
//	forbidden by Table A.2, tolerated: a reference decoder reads it
//
// and is here so that each can be looked at, and turned over. What is refused is
// a header read wrong: a delimiter taken for a segment, and a code that is no
// marker, which are in headerCases, and packed packet headers in the wrong
// header, which are in TestPackedPacketHeadersOutOfPlaceAreRefused.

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
	{codestream.PRF, mainHeader, onlyOne, fixedBody(16, 0)},
	{codestream.CPF, mainHeader, onlyOne, fixedBody(0, 1)},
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
				if p.where&where == 0 && !isPackedHeaders(p.marker) {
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

func isPackedHeaders(m codestream.Marker) bool { return m == codestream.PPM || m == codestream.PPT }

// packetHeadersOut takes the packet headers out of the data of a file whose
// packets each have an SOP and an EPH marker, for a PPM or PPT segment to hold.
// Nothing left in the data says that they are gone: the markers are taken out,
// and the bits of Scod that allow them. inPlace is the file with its headers where
// they were and no markers, and headers is those of each tile-part.
func packetHeadersOut(t *testing.T, cs []byte) (inPlace, moved []byte, headers [][]byte) {
	t.Helper()
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	scod, _ := mainSegment(t, cs, codestream.COD)
	main := append([]byte(nil), cs[:firstSOT(cs)]...)
	main[scod+4] &^= codestream.CodingStyleSOP | codestream.CodingStyleEPH
	inPlace, moved = main, append([]byte(nil), main...)
	next := 0
	for p := firstSOT(cs); cs[p+1] == 0x90; {
		end := p + int(binary.BigEndian.Uint32(cs[p+6:]))
		sod := p + bytes.Index(cs[p:end], []byte{0xFF, 0x93}) + 2
		var all, heads, bodies []byte
		for ; next < len(idx.entries) && idx.entries[next].offset < end; next++ {
			// No byte pair of a packet header is a marker (B.10.1).
			head, body, ok := bytes.Cut(idx.entries[next].data[sopSegmentLen:], []byte{0xFF, 0x92})
			if !ok {
				t.Fatal("a packet has no EPH marker")
			}
			all, heads, bodies = joined(all, head, body), joined(heads, head), joined(bodies, body)
		}
		for out, data := range map[*[]byte][]byte{&inPlace: all, &moved: bodies} {
			head := append([]byte(nil), cs[p:sod]...)
			binary.BigEndian.PutUint32(head[6:], uint32(len(head)+len(data)))
			*out = joined(*out, head, data)
		}
		headers = append(headers, heads)
		p = end
	}
	return joined(inPlace, eocMarker), joined(moved, eocMarker), headers
}

// TestPackedPacketHeadersOutOfPlaceAreRefused: a PPM in a tile-part header and a
// PPT in the main header are not of the rows above. A segment that is stepped
// over is one the file reads right without, and the tile data of a file whose
// packet headers are in one of these has none (A.7.4, A.7.5): the bytes of
// code-blocks were read as headers, to other samples and no error. opj_decompress
// 2.5.4 refuses both, "Marker is not compliant with its position". So does every
// reader here that reads packets, as it refuses either in its own place.
func TestPackedPacketHeadersOutOfPlaceAreRefused(t *testing.T) {
	const inMainWords, inTileWords = "PPT in the main header (packet headers", "PPM in a tile-part header (packet headers"
	refused := func(name string, cs []byte, want string) {
		t.Helper()
		for _, tol := range []Tolerance{Strict, Tolerant} {
			func() {
				SetDefaultTolerance(tol)
				defer SetDefaultTolerance(0)
				for reader, err := range everyReader(cs) {
					checkRefusal(t, fmt.Sprintf("%s, %s, default %v", name, reader, tol), err, want)
				}
				for reader, err := range headerReaders(cs) {
					checkRefusal(t, fmt.Sprintf("%s, %s, default %v", name, reader, tol), err, want)
				}
				// These read the main header, which describes the image.
				_, metaErr := DecodeMetadata(bytes.NewReader(cs))
				_, _, configErr := image.DecodeConfig(bytes.NewReader(cs))
				if metaErr != nil || configErr != nil {
					t.Errorf("%s: DecodeMetadata: %v, image.DecodeConfig: %v", name, metaErr, configErr)
				}
			}()
			_, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: tol})
			checkRefusal(t, fmt.Sprintf("%s, DecodeConfig, %v", name, tol), err, want)
			_, err = DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: tol})
			checkRefusal(t, fmt.Sprintf("%s, DecodeFloatConfig, %v", name, tol), err, want)
		}
	}

	for _, base := range []string{"layers-tpr-RPCL.j2k", "tpr-tiles.j2c"} {
		cs := oracleFile(t, base)
		for _, p := range placements {
			if !isPackedHeaders(p.marker) {
				continue
			}
			for _, where := range []headerPlace{mainHeader, firstTilePart, laterTilePart} {
				if p.where&where != 0 {
					continue
				}
				want := map[codestream.Marker]string{codestream.PPT: inMainWords, codestream.PPM: inTileWords}[p.marker]
				refused(fmt.Sprintf("%s, %v in %v", base, p.marker, where), putIn(t, cs, where, segment(p.marker, p.body(t, cs)...)), want)
			}
		}
	}

	// The same with every packet header of the file in the segment, in a file of
	// one tile-part, which was read to other samples, and one of several.
	for _, base := range []string{"layers-prec16-sop-eph.j2k", "layers-tpr-RPCL.j2k"} {
		cs := oracleFile(t, base)
		inPlace, moved, headers := packetHeadersOut(t, cs)
		requireSame(t, base+", the headers in place, without SOP and EPH", planes(t, inPlace), planes(t, cs))
		for _, e := range append(append([]entryPoint(nil), sampleEntryPoints...), layoutEntryPoints...) {
			if err := e.run(inPlace); err != nil {
				t.Errorf("%s, the headers in place: %s: %v", base, e.name, err)
			}
		}
		ppt, ppm := []byte{0}, []byte{0} // Zppt and Zppm
		for _, h := range headers {
			ppt = append(ppt, h...)
			ppm = append(binary.BigEndian.AppendUint32(ppm, uint32(len(h))), h...)
		}
		for _, c := range []struct {
			marker codestream.Marker
			body   []byte
			where  headerPlace
			want   string
		}{
			{codestream.PPT, ppt, firstTilePart, "PPT (packet headers packed into a tile-part header, tile 0)"},
			{codestream.PPM, ppm, mainHeader, "PPM (packet headers packed into the main header)"},
			{codestream.PPT, ppt, mainHeader, inMainWords},
			{codestream.PPM, ppm, firstTilePart, inTileWords},
			{codestream.PPM, ppm, laterTilePart, inTileWords},
		} {
			if c.where == laterTilePart && len(headers) == 1 {
				continue
			}
			refused(fmt.Sprintf("%s, every packet header in a %v in %v", base, c.marker, c.where), putIn(t, moved, c.where, segment(c.marker, c.body...)), c.want)
		}
	}
}

// TestADelimiterInATilePartHeaderIsNamed: a delimiter with a segment's worth of
// bytes behind it is in headerCases. With the SOD or a segment right behind it, two
// bytes of a marker are read for its length, which leads past the end of the file,
// and the refusal has to say what stands there and not what that length was. A
// tolerant decode goes on without the tile-part, and lists the same.
func TestADelimiterInATilePartHeaderIsNamed(t *testing.T) {
	cs := oracleFile(t, extRGB)
	for _, m := range []codestream.Marker{codestream.SOC, codestream.EOC, codestream.EPH} {
		want := fmt.Sprintf("the header of tile-part 0: %v marker in a tile-part header, where ISO/IEC 15444-1 Table A.2 does not allow it", m)
		bare := []byte{byte(m >> 8), byte(m)}
		for name, seg := range map[string][]byte{
			"last":                bare,
			"in front of a COM":   joined(bare, segment(codestream.COM, 0, 1, 'x')),
			"behind a COM":        joined(segment(codestream.COM, 0, 1, 'x'), bare),
			"in front of another": joined(bare, []byte{0xFF, 0x4F}),
		} {
			file := inTilePartHeader(t, cs, 0, seg)
			for _, readers := range []map[string]error{everyReader(file), headerReaders(file)} {
				for reader, err := range readers {
					if err == nil || !strings.Contains(err.Error(), want) || errors.Is(err, ErrTruncated) || errors.Is(err, ErrUnsupportedFeature) {
						t.Errorf("%v %s: %s: %v, want %q", m, name, reader, err, want)
					}
				}
			}
			rep := &Report{}
			if _, err := DecodeConfig(bytes.NewReader(file), &Config{Tolerance: Tolerant, Report: rep}); err != nil {
				t.Errorf("%v %s, tolerant: %v", m, name, err)
			} else if len(rep.Tolerated) == 0 || !strings.Contains(rep.Tolerated[0].Error(), want) {
				t.Errorf("%v %s, tolerant: reported %v, want %q", m, name, rep.Tolerated, want)
			}
		}
	}

	// In a tile-part of more than 64 KB the length read behind the marker leads to
	// bytes of the data, and what was found there was the error.
	large := refusalEncode(t, refusalGray(400, 300), Options{Lossless: true})
	if len(large) < 80_000 {
		t.Fatalf("%d bytes, too few to hold the length", len(large))
	}
	for _, m := range []codestream.Marker{codestream.SOC, codestream.EOC, codestream.EPH} {
		want := fmt.Sprintf("the header of tile-part 0: %v marker in a tile-part header", m)
		for reader, err := range everyReader(inTilePartHeader(t, large, 0, []byte{byte(m >> 8), byte(m)})) {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%v in a large tile-part: %s: %v, want %q", m, reader, err, want)
			}
		}
	}

	// The answer kept for a place in a header is of what stands from there on.
	header := joined([]byte{0xFF, 0x92, 0, 4, 0, 0}, []byte{0xFF, 0x64, 0xFF, 0xFF, 0, 1})
	for _, order := range [][]int{{0, 6}, {6, 0}} {
		s := tilePartScan{cs: header, limit: len(header)}
		for _, p := range order {
			_, fault := s.header(p)
			want := map[int]string{0: "EPH marker in a tile-part header", 6: "the marker segment at offset 6 declares 65535 bytes"}[p]
			ranOut := p == 6 // a delimiter is wrong where it stands
			if fault == nil || fault.ranOut != ranOut || !strings.Contains(fault.err.Error(), want) {
				t.Errorf("from %d of the header, in the order %v: %+v, want %q, and ranOut %v", p, order, fault, want, ranOut)
			}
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
