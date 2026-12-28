package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// Defect 160: a header field with a value ISO/IEC 15444-1 Annex A does not allow
// was read on, to a wrong image or a blank one, with no error.
//
// The table is a sweep of the fields of Annex A, each edited into a file that
// decodes. What is refused is refused by every entry point that can see it, by
// Tolerant as by Strict, and what is not has to give the samples of the file it
// was edited into. Values that another part of the standard defines are in
// extensions_refusal_test.go.

// seenBy says which entry points can see what is wrong with a header.
type seenBy int

const (
	inMain seenBy = iota // everything that reads the file
	inTile               // everything but DecodeMetadata, which reads the main header
	inData               // what reads the packets
)

type headerCase struct {
	name, base string
	edit       extEdit
	want       string // what the refusal says, or "" for a file that decodes right
	seen       seenBy
}

// resized gives a main header segment n fewer bytes at its end, or the given
// ones more.
func resized(m codestream.Marker, fewer int, more ...byte) extEdit {
	return func(t *testing.T, cs []byte) []byte {
		pos, n := mainSegment(t, cs, m)
		body := append(append([]byte(nil), cs[pos+4:pos+n-fewer]...), more...)
		return splice(cs, pos, n, segment(m, body...))
	}
}

// without drops a main header segment, and puts it in the first tile-part header
// if inTile is set.
func without(m codestream.Marker, inTile bool) extEdit {
	return func(t *testing.T, cs []byte) []byte {
		pos, n := mainSegment(t, cs, m)
		seg := append([]byte(nil), cs[pos:pos+n]...)
		out := splice(cs, pos, n, nil)
		if inTile {
			out = inTilePartHeader(t, out, 0, seg)
		}
		return out
	}
}

// bare puts a marker with no segment at the end of the main header.
func bare(m codestream.Marker) extEdit {
	return func(t *testing.T, cs []byte) []byte {
		return inMainHeader(t, cs, []byte{byte(m >> 8), byte(m)})
	}
}

// ofCOD puts a segment made from the SPcod of the main COD in the main header, or
// in the first tile-part header, and ofQCD one made from the body of the QCD.
func ofCOD(tile bool, seg func(sp []byte) []byte) extEdit {
	return func(t *testing.T, cs []byte) []byte {
		if s := seg(codSPcod(t, cs)); tile {
			return inTilePartHeader(t, cs, 0, s)
		} else {
			return inMainHeader(t, cs, s)
		}
	}
}

func ofQCD(tile bool, seg func(q []byte) []byte) extEdit {
	return func(t *testing.T, cs []byte) []byte {
		if s := seg(qcdBody(t, cs)); tile {
			return inTilePartHeader(t, cs, 0, s)
		} else {
			return inMainHeader(t, cs, s)
		}
	}
}

func headerCases() []headerCase {
	const (
		rgb   = "depth5-rgb.j2k"
		prec  = "layers-prec16.j2k"
		lay   = "layers-c420-RPCL.j2k" // three layers and three components
		lossy = "gray8-n1-lossy.j2k"
		wide  = "components300.j2k"
	)
	siz, cod, qcd, poc := codestream.SIZ, codestream.COD, codestream.QCD, codestream.POC
	u32 := func(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
	coc := func(comp, scoc byte, at int, v byte) func([]byte) []byte {
		return func(sp []byte) []byte {
			if at >= 0 {
				sp[at] = v
			}
			return cocFor(comp, scoc, sp...)
		}
	}
	// qcc is a QCC of a component that repeats the QCD with fewer bytes or more.
	qcc := func(comp byte, fewer int, more ...byte) func([]byte) []byte {
		return func(q []byte) []byte { return qccFor(comp, append(q[:len(q)-fewer], more...)...) }
	}
	wideSeg := func(m codestream.Marker, comp uint16, fewer int, more ...byte) func([]byte) []byte {
		return func(b []byte) []byte {
			body := append(binary.BigEndian.AppendUint16(nil, comp), b[:len(b)-fewer]...)
			return segment(m, append(body, more...)...)
		}
	}
	scoc0 := func(seg func([]byte) []byte) func([]byte) []byte {
		return func(sp []byte) []byte { return seg(append([]byte{0}, sp...)) }
	}
	// An entry for every packet, and what is left of the tile when none reach it.
	all := []byte{0, 0, 0, 3, 33, 255, 2}
	then := func(b ...byte) extEdit { return addMain(poc, append(append([]byte(nil), b...), all...)...) }
	const none = "define the progression of 0 of its 150 packets"
	const wideAll = "\x00\x00\x00\x00\x01\x21\x00\x00\x00"

	return []headerCase{
		// SIZ, Table A.9.
		{"SIZ Rsiz of no meaning", rgb, withRsiz(0x0FFF), "", inMain},
		{"SIZ Xsiz 0", rgb, patched(siz, 2, 0, 0, 0, 0), "invalid image dimensions: 0x12", inMain},
		{"SIZ Ysiz 0", rgb, patched(siz, 6, 0, 0, 0, 0), "invalid image dimensions: 16x0", inMain},
		{"SIZ XOsiz of Xsiz", rgb, patched(siz, 10, u32(16)...), "image X offset", inMain},
		{"SIZ YOsiz past Ysiz", rgb, patched(siz, 14, u32(1<<32-1)...), "image Y offset", inMain},
		{"SIZ XTsiz 0", rgb, patched(siz, 18, 0, 0, 0, 0), "invalid tile dimensions", inMain},
		{"SIZ YTsiz 0", rgb, patched(siz, 22, 0, 0, 0, 0), "invalid tile dimensions", inMain},
		{"SIZ XTOsiz past XOsiz", rgb, patched(siz, 26, u32(1)...), "tile X offset", inMain},
		{"SIZ YTOsiz past YOsiz", rgb, patched(siz, 30, u32(1)...), "tile Y offset", inMain},
		{"SIZ Csiz 0", rgb, patched(siz, 34, 0, 0), "SIZ length mismatch", inMain},
		{"SIZ Ssiz of 39 bits", rgb, patched(siz, 36, 38), "invalid precision: 39", inMain},
		{"SIZ XRsiz 0", rgb, patched(siz, 37, 0), "invalid subsampling", inMain},
		{"SIZ YRsiz 0", rgb, patched(siz, 38, 0), "invalid subsampling", inMain},
		{"SIZ long", rgb, resized(siz, 0, 7, 1, 1), "SIZ length mismatch", inMain},

		// Table A.2: what a main header has, and what it does not. Both reference
		// decoders step over the delimiters, and read the file.
		{"no COD", rgb, without(cod, false), "no COD marker segment in the main header", inMain},
		{"no QCD", rgb, without(qcd, false), "no QCD marker segment in the main header", inMain},
		{"the COD in the tile-part header", rgb, without(cod, true), "no COD marker segment in the main header", inMain},
		{"the QCD in the tile-part header", rgb, without(qcd, true), "no QCD marker segment in the main header", inMain},
		{"SOC in the main header", rgb, bare(codestream.SOC), "SOC marker in the main header", inMain},
		{"SOD in the main header", rgb, bare(codestream.SOD), "SOD marker in the main header", inMain},
		{"EOC in the main header", rgb, bare(codestream.EOC), "EOC marker in the main header", inMain},
		{"EPH in the main header", rgb, bare(codestream.EPH), "EPH marker in the main header", inMain},

		// The same with what reads as a segment behind them, and two codes that are
		// no marker.
		{"SOC and four bytes in the main header", rgb, addMain(codestream.SOC, 0, 0), "SOC marker in the main header", inMain},
		{"SOD and four bytes in the main header", rgb, addMain(codestream.SOD, 0, 0), "SOD marker in the main header", inMain},
		{"EOC and four bytes in the main header", rgb, addMain(codestream.EOC, 0, 0), "EOC marker in the main header", inMain},
		{"EPH and four bytes in the main header", rgb, addMain(codestream.EPH, 0, 0), "EPH marker in the main header", inMain},
		{"0x1234 in the main header", rgb, addMain(0x1234, 0, 0), "expected a marker, found 0x1234", inMain},
		{"0x0000 in the main header", rgb, addMain(0x0000, 0, 0), "expected a marker, found 0x0000", inMain},
		{"SOC and four bytes in a tile-part header", rgb, addTile(codestream.SOC, 0, 0), "SOC marker in a tile-part header", inTile},
		{"EOC and four bytes in a tile-part header", rgb, addTile(codestream.EOC, 0, 0), "EOC marker in a tile-part header", inTile},
		{"EPH and four bytes in a tile-part header", rgb, addTile(codestream.EPH, 0, 0), "EPH marker in a tile-part header", inTile},

		// COD, Tables A.12 to A.21.
		{"COD progression 5", rgb, patched(cod, 1, 5), "progression order 5", inMain},
		{"COD layers 0", rgb, patched(cod, 2, 0, 0), "0 quality layers", inMain},
		{"COD levels 33", rgb, patched(cod, 5, 33), "33 decomposition levels", inMain},
		{"COD xcb 11", rgb, patched(cod, 6, 9), "code-block width exponent 9", inMain},
		{"COD ycb 11", rgb, patched(cod, 7, 9), "code-block height exponent 9", inMain},
		{"COD xcb + ycb 13", rgb, patched(cod, 6, 5, 4), "sample area limit", inMain},
		{"COD precinct of width 1 above resolution 0", prec, patched(cod, 11, 0x40), "zero exponent", inMain},
		{"COD a precinct size short", prec, resized(cod, 1), "COD marker segment length 14 is too short", inMain},
		{"COD a precinct size long", prec, resized(cod, 0, 0x44), "COD marker segment length 16 is 1 more", inMain},
		{"COD precinct sizes and no bit for them", prec, patched(cod, 0, 0), "more than its fields take", inMain},
		{"COD long, with no precincts", rgb, resized(cod, 0, 0), "COD marker segment length 13 is 1 more", inMain},
		{"tile COD layers 0", rgb, tileCOD(3, 0), "0 quality layers", inTile},
		{"tile COD progression 5", rgb, tileCOD(1, 5), "progression order 5", inTile},
		{"tile COD levels 33", rgb, tileCOD(5, 33), "33 decomposition levels", inTile},
		{"tile COD xcb 11", rgb, tileCOD(6, 9), "code-block width exponent 9", inTile},
		{"tile COD long", rgb, ofCOD(true, func(sp []byte) []byte {
			return segment(cod, append(append([]byte{0, 0, 0, 1, 0}, sp...), 0)...)
		}), "COD marker segment length 13 is 1 more", inTile},

		// COC, Tables A.22 and A.23.
		{"COC of the COD", rgb, ofCOD(false, coc(1, 0, -1, 0)), "", inMain},
		{"COC Scoc 2", rgb, ofCOD(false, coc(1, 2, -1, 0)), "", inMain},
		{"COC of component 3 of 3", rgb, ofCOD(false, coc(3, 0, -1, 0)), "component index 3", inMain},
		{"COC levels 33", rgb, ofCOD(false, coc(1, 0, 0, 33)), "33 decomposition levels", inMain},
		{"COC xcb 11", rgb, ofCOD(false, coc(1, 0, 1, 9)), "code-block width exponent 9", inMain},
		{"COC precinct of width 1 above resolution 0", prec, ofCOD(false, coc(0, 1, 6, 0x40)), "zero exponent", inMain},
		{"COC a precinct size short", prec, ofCOD(false, func(sp []byte) []byte { return cocFor(0, 1, sp[:len(sp)-1]...) }),
			"COC marker segment length 11 is too short", inMain},
		{"COC a precinct size long", prec, ofCOD(false, func(sp []byte) []byte { return cocFor(0, 1, append(sp, 0x44)...) }),
			"COC marker segment length 13 is 1 more", inMain},
		{"COC long, with no precincts", rgb, ofCOD(false, func(sp []byte) []byte { return cocFor(1, 0, append(sp, 0)...) }),
			"COC marker segment length 10 is 1 more", inMain},
		{"tile COC of component 3 of 3", rgb, ofCOD(true, coc(3, 0, -1, 0)), "component index 3", inTile},
		{"tile COC long", rgb, ofCOD(true, func(sp []byte) []byte { return cocFor(1, 0, append(sp, 0)...) }),
			"COC marker segment length 10 is 1 more", inTile},

		// TLM, Tables A.33 and A.34. Nothing here uses its lengths, so one that does
		// not divide into entries is read as the entries it has.
		{"TLM ST 3", rgb, addMain(codestream.TLM, 0, 0x30, 0, 0), "invalid ST value in TLM", inMain},
		{"TLM an entry and a byte", rgb, addMain(codestream.TLM, 0, 0x50, 0, 0, 0, 0, 99, 0), "", inMain},

		// CAP and the code-block style, ISO/IEC 15444-15 Tables A.2 and A.4: HT
		// blocks said to be Part 1's, and Part 1 blocks said to be HT.
		{"CAP all HT, COD none", "blocks16-ht.j2c", patched(cod, 8, 0), "CAP says that every code-block is an HT code-block", inMain},
		{"CAP all HT, COC none", "blocks16-ht.j2c", ofCOD(false, coc(0, 0, 3, 0)), "CAP says that every code-block is an HT code-block", inMain},
		{"CAP all HT, tile COD none", "blocks16-ht.j2c", tileCOD(8, 0), "CAP says that every code-block is an HT code-block", inTile},
		{"CAP all HT over Part 1 code-blocks", rgb, afterSIZ(codestream.CAP, 0, 2, 0, 0, 0, 0), "CAP says that every code-block is an HT code-block", inMain},
		{"CAP HT allowed, over Part 1 code-blocks", rgb, afterSIZ(codestream.CAP, 0, 2, 0, 0, 0x80, 0), "", inMain},
		{"CAP with no Ccap15", rgb, afterSIZ(codestream.CAP, 0, 2, 0, 0), "", inMain},

		// The component transform, G.2 and G.3. In an image of one component it is
		// not done, and OpenJPEG reads the file as this library does.
		{"COD component transform over 4:2:0", lay, patched(cod, 4, 1), "a component transform over components on different grids", inMain},
		{"tile COD component transform over 4:2:0", lay, tileCOD(4, 1), "a component transform over components on different grids", inTile},
		{"COD component transform of one component", "blocks16.j2k", patched(cod, 4, 1), "", inMain},

		// QCD and QCC, Tables A.27 to A.31. A step size too many is allowed by
		// the note under Equation A-4, and both reference decoders read it.
		{"QCD style 31", rgb, patched(qcd, 0, 0x5F), "quantization style 31", inMain},
		{"QCD low bits of an exponent byte", rgb, patched(qcd, 1, 5<<3|7), "", inMain},
		{"QCD a step short", rgb, resized(qcd, 1), "QCD: 3 step sizes for the 4 subbands", inMain},
		{"QCD a step long", rgb, resized(qcd, 0, 0x48), "", inMain},
		{"QCD half a step short", lossy, resized(qcd, 1), "too short for its fields", inMain},
		{"QCD half a step long", lossy, resized(qcd, 0, 0x48), "too short for its fields", inMain},
		{"QCD a two-byte step short", "half-lossy.j2c", resized(qcd, 2), "QCD: 9 step sizes for the 10 subbands", inMain},
		{"QCD M_b below 0", rgb, patched(qcd, 0, 0, 0), "give subband 0 -1 magnitude bit-planes", inMain},
		{"QCC of the QCD", rgb, ofQCD(false, qcc(1, 0)), "", inMain},
		{"QCC of component 3 of 3", rgb, ofQCD(false, qcc(3, 0)), "component index 3", inMain},
		{"QCC a step short", rgb, ofQCD(false, qcc(1, 1)), "QCC component 1: 3 step sizes for the 4 subbands", inMain},
		{"QCC a step long", rgb, ofQCD(false, qcc(1, 0, 0x48)), "", inMain},
		{"tile QCD of the QCD", rgb, ofQCD(true, func(q []byte) []byte { return segment(qcd, q...) }), "", inTile},
		{"tile QCD a step short", rgb, ofQCD(true, func(q []byte) []byte { return segment(qcd, q[:len(q)-1]...) }),
			"QCD: 3 step sizes for the 4 subbands", inTile},
		{"tile QCD a step long", rgb, ofQCD(true, func(q []byte) []byte { return segment(qcd, append(q, 0x48)...) }), "", inTile},
		{"tile QCC a step short", rgb, ofQCD(true, qcc(1, 1)), "QCC component 1: 3 step sizes for the 4 subbands", inTile},
		{"tile QCC of component 3 of 3", rgb, ofQCD(true, qcc(3, 0)), "component index 3", inTile},

		// RGN, Tables A.24 to A.26.
		{"RGN of component 3 of 3", rgb, addMain(codestream.RGN, 3, 0, 0), "names component 3 of 3", inMain},
		{"RGN style 1", rgb, addMain(codestream.RGN, 0, 1, 0), "ROI style 1", inMain},
		{"RGN long", rgb, addMain(codestream.RGN, 0, 0, 0, 0), "RGN: segment is 6 bytes", inMain},
		{"tile RGN of component 3 of 3", rgb, addTile(codestream.RGN, 3, 0, 0), "names component 3 of 3", inTile},

		// POC, Table A.32. An entry out of range names no packets. That is
		// nothing where the others name every one, and leaves the tile's data
		// without a progression where they do not.
		{"POC of every packet", lay, addMain(poc, all...), "", inMain},
		{"POC CEpoc 0, which is 256", lay, addMain(poc, 0, 0, 0, 3, 33, 0, 2), "", inMain},
		{"POC REpoc 34", lay, addMain(poc, 0, 0, 0, 3, 34, 255, 2), "", inMain},
		{"POC of no entries", lay, addMain(poc), "", inMain},
		{"POC progression 5", lay, addMain(poc, 0, 0, 0, 3, 33, 255, 5), "progression order 5", inMain},
		{"POC an entry cut short", lay, addMain(poc, append(all[:7:7], 0, 0, 0)...), "POC marker segment length 12 is too short", inMain},
		{"POC RSpoc 33", lay, addMain(poc, 33, 0, 0, 3, 33, 255, 2), none, inData},
		{"POC CSpoc 3 of 3", lay, addMain(poc, 0, 3, 0, 3, 33, 255, 2), none, inData},
		{"POC LYEpoc 0", lay, addMain(poc, 0, 0, 0, 0, 33, 255, 2), none, inData},
		{"POC REpoc 0", lay, addMain(poc, 0, 0, 0, 3, 0, 255, 2), none, inData},
		{"POC CEpoc of CSpoc", lay, addMain(poc, 0, 1, 0, 3, 33, 1, 2), none, inData},
		{"POC RSpoc 33, then every packet", lay, then(33, 0, 0, 3, 33, 255, 2), "", inMain},
		{"POC CSpoc 3 of 3, then every packet", lay, then(0, 3, 0, 3, 33, 255, 2), "", inMain},
		{"POC LYEpoc 0, then every packet", lay, then(0, 0, 0, 0, 33, 255, 2), "", inMain},
		{"POC REpoc 0, then every packet", lay, then(0, 0, 0, 3, 0, 255, 2), "", inMain},
		{"POC CEpoc of CSpoc, then every packet", lay, then(0, 1, 0, 3, 33, 1, 2), "", inMain},
		{"tile POC progression 5", lay, addTile(poc, 0, 0, 0, 3, 33, 255, 5), "progression order 5", inTile},
		{"tile POC RSpoc 33", lay, addTile(poc, 33, 0, 0, 3, 33, 255, 2), none, inData},
		{"tile POC LYEpoc 0", lay, addTile(poc, 0, 0, 0, 0, 33, 255, 2), none, inData},
		{"tile POC of every packet over a main one of none", lay,
			csEdits(addMain(poc, 33, 0, 0, 3, 33, 255, 2), addTile(poc, all...)), "", inMain},

		// From 257 components up a component index is two bytes.
		{"COC of the COD, component 299", wide, ofCOD(false, scoc0(wideSeg(codestream.COC, 299, 0))), "", inMain},
		{"COC of component 300 of 300", wide, ofCOD(false, scoc0(wideSeg(codestream.COC, 300, 0))), "component index 300", inMain},
		{"COC long, component 299", wide, ofCOD(false, scoc0(wideSeg(codestream.COC, 299, 0, 0))), "is 1 more than its fields take", inMain},
		{"COC short, component 299", wide, ofCOD(false, scoc0(wideSeg(codestream.COC, 299, 1))), "is too short for its fields", inMain},
		{"QCC of the QCD, component 299", wide, ofQCD(false, wideSeg(codestream.QCC, 299, 0)), "", inMain},
		{"QCC of component 300 of 300", wide, ofQCD(false, wideSeg(codestream.QCC, 300, 0)), "component index 300", inMain},
		{"QCC a step short, component 299", wide, ofQCD(false, wideSeg(codestream.QCC, 299, 1)), "QCC component 299:", inMain},
		{"QCC a step long, component 299", wide, ofQCD(false, wideSeg(codestream.QCC, 299, 0, 0x48)), "", inMain},
		{"tile QCC a step short, component 299", wide, ofQCD(true, wideSeg(codestream.QCC, 299, 1)), "QCC component 299:", inTile},
		{"POC of every packet of 300 components", wide, addMain(poc, []byte("\x00\x00\x00\xff\xff\x21\x00\x00\x00")...), "", inMain},
		{"POC an entry a byte short, 300 components", wide, addMain(poc, []byte(wideAll)[:8]...), "POC marker segment length 10 is too short", inMain},
		{"POC CSpoc 300 of 300", wide, addMain(poc, []byte("\x00\x01\x2c\xff\xff\x21\x00\x00\x00")...), "define the progression of 0 of its", inData},
	}
}

// TestAHeaderIsHeldToAnnexA is the sweep.
func TestAHeaderIsHeldToAnnexA(t *testing.T) {
	decode := func(cs []byte, tol Tolerance) (*FloatImage, *Report, error) {
		rep := &Report{}
		img, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: tol, Report: rep})
		return img, rep, err
	}
	for _, c := range headerCases() {
		t.Run(c.name, func(t *testing.T) {
			base := oracleFile(t, c.base)
			cs := c.edit(t, base)
			if bytes.Equal(cs, base) {
				t.Fatal("the edit changes nothing")
			}
			_, metaErr := DecodeMetadata(bytes.NewReader(cs))
			if c.want == "" {
				want, _, err := decode(base, Strict)
				if err != nil {
					t.Fatal(err)
				}
				got, rep, err := decode(cs, Strict)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got.Components, want.Components) {
					t.Error("the samples are not those of the file it was edited into")
				}
				if metaErr != nil || len(rep.Tolerated) > 0 {
					t.Errorf("DecodeMetadata: %v; reported: %v", metaErr, rep.Tolerated)
				}
				if _, err := BuildPacketIndex(cs); err != nil && c.base != "components300.j2k" {
					t.Errorf("BuildPacketIndex: %v", err)
				}
				return
			}
			refused := func(name string, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("%s: %v, want an error saying %q", name, err, c.want)
				}
				if errors.Is(err, ErrTruncated) || errors.Is(err, ErrUnsupportedFeature) {
					t.Errorf("%s: %v is the error of another kind of file", name, err)
				}
			}
			for _, tol := range []Tolerance{Strict, Tolerant} {
				_, _, err := decode(cs, tol)
				refused("decode", err)
			}
			if c.seen == inMain {
				refused("DecodeMetadata", metaErr)
				_, _, err := image.DecodeConfig(bytes.NewReader(cs))
				refused("image.DecodeConfig", err)
			} else if metaErr != nil {
				t.Errorf("DecodeMetadata: %v, of a main header with nothing wrong", metaErr)
			}
			if c.base == "components300.j2k" && c.seen == inData {
				return // more components than an index of packets tells apart
			}
			for _, e := range append(append([]entryPoint(nil), sampleEntryPoints...), layoutEntryPoints...) {
				err := e.run(cs)
				if c.seen == inData && c.base == "layers-c420-RPCL.j2k" && errors.Is(err, ErrUnsupportedFeature) {
					continue // the progressive decoder, of the subsampling
				}
				refused(e.name, err)
			}
		})
	}
}

// layeredFile returns a file of one tile in the given progression order, and how
// its packets lie.
func layeredFile(t *testing.T, order ProgressionOrder) ([]byte, *PacketIndex) {
	t.Helper()
	img := image.NewYCbCr(image.Rect(0, 0, 48, 40), image.YCbCrSubsampleRatio444)
	for i := range img.Y {
		img.Y[i], img.Cb[i], img.Cr[i] = uint8(i*i>>3), uint8(i*7), uint8(i*i>>5)
	}
	var b bytes.Buffer
	if err := Encode(&b, img, &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 3, NumLayers: 3, ProgressionOrder: order}); err != nil {
		t.Fatal(err)
	}
	idx, err := BuildPacketIndex(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes(), idx
}

// cutBefore ends the tile of a file before the first packet that is one of those
// left out, with its length and the EOC marker corrected as ISO/IEC 15444-1 B.11
// has it.
func cutBefore(t *testing.T, cs []byte, idx *PacketIndex, leftOut func(a PacketAddress) bool) []byte {
	t.Helper()
	for _, e := range idx.entries {
		if leftOut(e.addr) {
			out := append(append([]byte(nil), cs[:e.offset]...), 0xFF, 0xD9)
			sot := firstSOT(cs)
			binary.BigEndian.PutUint32(out[sot+6:], uint32(e.offset-sot))
			return out
		}
	}
	t.Fatal("nothing is left out")
	return nil
}

// TestATileCutToItsProgressionsDecodes: A.6.6 has a POC define "the progression of
// every packet in the codestream", so a file that ends with the packets its POC
// defines is whole, and decodes to what the uncut file has of them. The same POC
// in the uncut file leaves bytes of no progression, and is refused.
//
// The limit of that: a POC that leaves packets out and names the rest in another
// order than they lie in has them misread, and where one is misread as longer than
// the rest of the tile there are no bytes after it. Such a tile is not told from one
// cut inside its last packet, which B.11 allows, and decodes to a wrong image with
// no error and nothing in the Report. Of 5,350 small POCs that leave packets out of
// a complete file, ten do.
func TestATileCutToItsProgressionsDecodes(t *testing.T) {
	for _, c := range []struct {
		name    string
		order   ProgressionOrder
		poc     []byte
		leftOut func(a PacketAddress) bool
		of      Config // the decode of the uncut file that has those packets
	}{
		{"one layer of three", LRCP, []byte{0, 0, 0, 1, 33, 255, 0},
			func(a PacketAddress) bool { return a.Layer >= 1 }, Config{QualityLayers: 1}},
		{"two layers of three, an entry each", LRCP, []byte{0, 0, 0, 1, 33, 255, 0, 0, 0, 0, 2, 33, 255, 0},
			func(a PacketAddress) bool { return a.Layer >= 2 }, Config{QualityLayers: 2}},
		{"two resolutions of three", RLCP, []byte{0, 0, 0, 3, 2, 255, 1},
			func(a PacketAddress) bool { return a.Resolution >= 2 }, Config{ReduceResolution: 1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cs, idx := layeredFile(t, c.order)
			want, err := DecodeFloatConfig(bytes.NewReader(cs), &c.of)
			if err != nil {
				t.Fatal(err)
			}
			poc := addMain(codestream.POC, c.poc...)
			cut := poc(t, cutBefore(t, cs, idx, c.leftOut))
			got, err := DecodeFloatConfig(bytes.NewReader(cut), &Config{ReduceResolution: c.of.ReduceResolution})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Components, want.Components) {
				t.Error("the samples are not those of the uncut file limited to the packets that are there")
			}
			if _, err := DecodeFloat(bytes.NewReader(cut)); err != nil {
				t.Errorf("decoded whole: %v", err)
			}
			if _, err := BuildPacketIndex(cut); err != nil {
				t.Errorf("its packet index: %v", err)
			}
			_, err = DecodeFloat(bytes.NewReader(poc(t, cs)))
			if err == nil || !strings.Contains(err.Error(), "A.6.6") {
				t.Errorf("the uncut file with that POC: %v, want it refused by A.6.6", err)
			}
			if _, got := BuildPacketIndex(poc(t, cs)); !sameVerdict(got, err) {
				t.Errorf("the packet index of the uncut file with that POC: %v, and a decode: %v", got, err)
			}
		})
	}
}

// TestBytesAfterATilesLastPacketAreIgnored: where every packet of a tile has a
// progression, by its COD or by a POC, bytes behind the last are no packet. They
// are ignored, as they always were. Only a POC that leaves packets out makes them
// something the file says and the decode would not read, so the difference between
// the two is meant.
func TestBytesAfterATilesLastPacketAreIgnored(t *testing.T) {
	cs, _ := layeredFile(t, LRCP)
	want, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		t.Fatal(err)
	}
	more := append(append([]byte(nil), cs[:len(cs)-2]...), 1, 2, 3, 4, 5, 0xFF, 0xD9)
	sot := firstSOT(cs)
	binary.BigEndian.PutUint32(more[sot+6:], uint32(len(more)-2-sot))
	for name, file := range map[string][]byte{
		"no POC":                more,
		"a POC of every packet": addMain(codestream.POC, 0, 0, 0, 3, 33, 255, 0)(t, more),
	} {
		got, err := DecodeFloat(bytes.NewReader(file))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if !reflect.DeepEqual(got.Components, want.Components) {
			t.Errorf("%s: the samples are not those of the file without the bytes", name)
		}
		if _, err := BuildPacketIndex(file); err != nil {
			t.Errorf("%s: its packet index: %v", name, err)
		}
	}
}

// sameVerdict reports whether the packet index and a decode of a file say the
// same of it: neither anything, or the one what the other says inside what it
// says of where it was.
func sameVerdict(index, decode error) bool {
	if index == nil || decode == nil {
		return index == nil && decode == nil
	}
	return strings.HasSuffix(decode.Error(), index.Error())
}

// TestTheIndexRefusesThePOCADecodeDoes: a POC that leaves packets of a tile out
// is refused by the packet index where a decode refuses it, in the same words,
// whether the packets are read or placed by a PLT, and in one tile-part or
// several, of which the last may be past all that the POC names.
func TestTheIndexRefusesThePOCADecodeDoes(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 48, 40))
	for i := range img.Pix {
		img.Pix[i] = uint8(i * i >> 3)
	}
	refused, accepted := 0, 0
	for name, o := range map[string]Options{
		"plain":               {},
		"SOP and EPH":         {EnableSOP: true, EnableEPH: true},
		"PLT":                 {WritePacketLengths: true},
		"tile-parts":          {TilePartsPerResolution: true},
		"tile-parts and PLT":  {TilePartsPerResolution: true, WritePacketLengths: true},
		"tile-parts and SOP":  {TilePartsPerResolution: true, EnableSOP: true},
		"tiles in tile-parts": {TileSize: image.Pt(24, 24), TilePartsPerResolution: true},
	} {
		o.Format, o.Lossless, o.NumResolutions, o.NumLayers, o.ProgressionOrder = FormatJ2K, true, 3, 2, RLCP
		var b bytes.Buffer
		if err := Encode(&b, img, &o); err != nil {
			t.Fatal(err)
		}
		for _, entry := range [][]byte{
			{0, 0, 0, 2, 33, 255, 1}, // every packet
			{0, 0, 0, 2, 2, 255, 1},  // all but the highest resolution
			{0, 0, 0, 2, 1, 255, 1},  // the lowest
			{0, 1, 0, 2, 33, 255, 1}, // a component there is not
		} {
			cs := addMain(codestream.POC, entry...)(t, b.Bytes())
			for _, tol := range []Tolerance{Strict, Tolerant} {
				_, want := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: tol})
				index := func() {
					_, got := BuildPacketIndex(cs)
					if !sameVerdict(got, want) {
						t.Errorf("%s, POC %v, tolerance %v: the packet index returned %v, and a decode %v", name, entry, tol, got, want)
					}
				}
				if tol == Tolerant {
					underTolerantDefault(index)
				} else {
					index()
				}
				if want == nil {
					accepted++
				} else if strings.Contains(want.Error(), "A.6.6") {
					refused++
				}
				if tol != Strict {
					continue
				}
				for _, e := range append(append([]entryPoint(nil), sampleEntryPoints...), layoutEntryPoints...) {
					if err := e.run(cs); (err == nil) != (want == nil) || err != nil && !strings.Contains(err.Error(), "A.6.6") {
						t.Errorf("%s, POC %v: %s returned %v, and a decode %v", name, entry, e.name, err, want)
					}
				}
			}
		}
	}
	if accepted != 14 || refused != 42 {
		t.Errorf("%d accepted and %d refused by A.6.6, want 14 and 42", accepted, refused)
	}
}

// TestTheMainHeaderEndsWhereItsSegmentLengthsSay: the parser says where the first
// tile-part begins, for the decoder and the packet index, and firstSOT finds the
// same place from the lengths alone.
func TestTheMainHeaderEndsWhereItsSegmentLengthsSay(t *testing.T) {
	files, err := os.ReadDir("testdata/oracle")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".j2k") && !strings.HasSuffix(f.Name(), ".j2c") {
			continue
		}
		// A comment, a TLM entry and a half, and a segment of no meaning here.
		for _, seg := range [][]byte{nil, segment(codestream.COM, 0, 1, 'x'), segment(codestream.TLM, 0, 0, 1, 2, 3), segment(0xFF67, 1, 2, 3)} {
			cs := oracleFile(t, f.Name())
			if seg != nil {
				cs = inMainHeader(t, cs, seg)
			}
			h, err := parseMainHeader(cs)
			if err != nil {
				continue // refused for what it is
			}
			n++
			if h.Length != firstSOT(cs) {
				t.Errorf("%s: the main header ends at %d, want %d", f.Name(), h.Length, firstSOT(cs))
			}
		}
	}
	if n < 100 {
		t.Errorf("only %d headers were read", n)
	}
}

// TestMetadataOfALongerPart2COD: a COD of ISO/IEC 15444-2 with single sample
// overlap is longer than Part 1's fields. Decode refuses the extension by name,
// and DecodeMetadata goes on describing the file, so its length is not judged by
// the equation of Part 1.
func TestMetadataOfALongerPart2COD(t *testing.T) {
	cs := csEdits(withRsiz(0x8010), longerCOD(0x90, 0x44))(t, oracleFile(t, extGray))
	m, err := DecodeMetadata(bytes.NewReader(cs))
	if err != nil {
		t.Fatal(err)
	}
	if want, err := DecodeMetadata(bytes.NewReader(oracleFile(t, extGray))); err != nil || m.Width != want.Width || m.Height != want.Height {
		t.Errorf("described as %dx%d: %v", m.Width, m.Height, err)
	}
}

// TestATileLargerThanAnIntOf32BitsDecodes holds defect 177. Table A.9 allows XTsiz
// and YTsiz up to 2^32-1, and any size that covers the image from the tile origin
// says the same thing: one tile. Over 2^31-1 it was refused as malformed.
// opj_decompress 2.5.4 decodes these files, to the unedited file's samples.
func TestATileLargerThanAnIntOf32BitsDecodes(t *testing.T) {
	const xt, yt = 18, 22 // XTsiz and YTsiz in SIZ, from behind Lsiz
	for _, base := range []string{"blocks16.j2k", "offset-97-61.j2k", "c420-RPCL-plt.j2k", "layers-tpr-RPCL.j2k"} {
		cs := oracleFile(t, base)
		if h, err := parseMainHeader(cs); err != nil || h.NumTilesX*h.NumTilesY != 1 {
			t.Fatalf("%s is not a file of one tile (%v)", base, err)
		}
		for _, size := range [][2]uint32{{1 << 31, 1 << 31}, {1<<32 - 1, 1<<32 - 1}, {1<<32 - 1, 4096}, {4096, 1<<32 - 1}} {
			name := fmt.Sprintf("%s in a tile of %dx%d", base, size[0], size[1])
			big := patched(codestream.SIZ, xt, binary.BigEndian.AppendUint32(nil, size[0])...)(t, cs)
			big = patched(codestream.SIZ, yt, binary.BigEndian.AppendUint32(nil, size[1])...)(t, big)
			requireSame(t, name, planes(t, big), planes(t, cs))
			for _, e := range append(append([]entryPoint(nil), sampleEntryPoints...), layoutEntryPoints...) {
				was, err := e.run(cs), e.run(big)
				if (was == nil) != (err == nil) {
					t.Errorf("%s, %s: %v, and of the unedited file %v", name, e.name, err, was)
				}
			}

			m, err := DecodeMetadata(bytes.NewReader(big))
			if uint64(max(size[0], size[1])) > math.MaxInt {
				if !errors.Is(err, ErrUnsupportedFeature) {
					t.Errorf("%s: DecodeMetadata: %v, of a size its field cannot hold", name, err)
				}
			} else if err != nil || uint64(m.TileWidth) != uint64(size[0]) || uint64(m.TileHeight) != uint64(size[1]) {
				t.Errorf("%s: DecodeMetadata: %+v, %v", name, m, err)
			}
		}
	}
}

// TestAnImagePastTheLimitIsUnsupported holds the other half of defect 177. Table A.9
// allows Xsiz and Ysiz up to 2^32-1 and this library reads up to 2^31-1. The file is
// a 48x40 image whose origin, with that of its tile, is moved out by a multiple of
// 2^16, which moves nothing in its data: a valid file, so the refusal is
// ErrUnsupportedFeature, with the limit, from every reader. opj_decompress 2.5.4
// does not decode it.
func TestAnImagePastTheLimitIsUnsupported(t *testing.T) {
	const want = "past this library's limit of 2147483647"
	cs := oracleFile(t, "blocks16.j2k")
	area := image.Rect(0, 0, 8, 8)
	inArea := &Config{DecodeArea: &area}
	readers := append(append(nltEntryPoints(), layoutEntryPoints...),
		entryPoint{"DecodeMetadata", func(cs []byte) error { _, err := DecodeMetadata(bytes.NewReader(cs)); return err }},
		entryPoint{"image.DecodeConfig", func(cs []byte) error { _, _, err := image.DecodeConfig(bytes.NewReader(cs)); return err }},
		entryPoint{"DecodeFloatConfig of a region", func(cs []byte) error { _, err := DecodeFloatConfig(bytes.NewReader(cs), inArea); return err }},
		entryPoint{"DecodeHalfConfig of a region", func(cs []byte) error { _, err := DecodeHalfConfig(bytes.NewReader(cs), inArea); return err }},
		entryPoint{"DecodeInt16Config of a region", func(cs []byte) error { _, err := DecodeInt16Config(bytes.NewReader(cs), inArea); return err }},
		entryPoint{"DecodeConfig, Tolerant", func(cs []byte) error {
			_, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant})
			return err
		}},
	)
	pos, _ := mainSegment(t, cs, codestream.SIZ)
	// moved adds by to the image's end, its origin and the tile's on one axis.
	moved := func(cs []byte, axis int, by uint32) []byte {
		out := append([]byte(nil), cs...)
		for _, field := range []int{0, 2, 6} { // Xsiz, XOsiz and XTOsiz; the axes alternate
			at := out[pos+6+4*(field+axis):]
			binary.BigEndian.PutUint32(at, binary.BigEndian.Uint32(at)+by)
		}
		return out
	}

	// Under the limit the moved image is the same one.
	requireSame(t, "moved to 2^31-2^16", planes(t, moved(moved(cs, 0, 1<<31-1<<16), 1, 1<<31-1<<16)), planes(t, cs))

	for _, by := range []uint32{1 << 31, 1<<32 - 1<<16} {
		for name, far := range map[string][]byte{"X": moved(cs, 0, by), "Y": moved(cs, 1, by), "both": moved(moved(cs, 0, by), 1, by)} {
			for _, e := range readers {
				checkRefusal(t, fmt.Sprintf("%s moved by %d, %s", name, by, e.name), e.run(far), want)
			}
			// What is malformed is still called that, whichever segment it is in.
			bad := patched(codestream.COD, 1, 9)(t, far)
			if _, err := Decode(bytes.NewReader(bad)); err == nil || errors.Is(err, ErrUnsupportedFeature) {
				t.Errorf("%s moved by %d, with a progression order of 9: %v", name, by, err)
			}
		}
	}

	h, err := parseMainHeader(cs)
	if err != nil {
		t.Fatal(err)
	}
	h.ImageWidth, h.TileWidth = 1<<31, 1<<31
	_, err = NewProgressiveDecoder(h)
	checkRefusal(t, "NewProgressiveDecoder given such a header", err, want)
}
