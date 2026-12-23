package jpeg2000

import (
	"encoding/binary"
)

// headerSpec is a codestream written out field by field from Annex A of
// ISO/IEC 15444-1: SOC, SIZ, COD, QCD, and then tile-parts that hold whatever
// bytes they are given, which for the tests that use it is next to nothing.
//
// It is not this package's writer, and that is its use. A header is a few
// dozen bytes of the file's choosing, each field of which sizes something a
// reader builds, and the writer only produces the headers of images that
// exist. This produces the ones that do not: an image of 2^31-1 samples a
// side, 16,384 components, 65,535 layers, a precinct for every sample, and a
// tile-part with one byte in it or none.
//
// The zero value is not a header. baseHeader is the plain one the tests start
// from and change.
type headerSpec struct {
	// SIZ (A.5.1).
	xsiz, ysiz, xosiz, yosiz     uint32
	xtsiz, ytsiz, xtosiz, ytosiz uint32
	comps                        int
	depth                        int // bits, 1 to 38
	signed                       bool
	// sub gives XRsiz and YRsiz of component c. Nil is 1 and 1 for all.
	sub func(c int) (uint8, uint8)

	// COD (A.6.1).
	order     byte // 0 LRCP to 4 CPRL
	layers    int
	mct       byte
	levels    int    // decomposition levels, NL
	xcb, ycb  int    // code-block exponents, 2 to 10
	style     byte   // code-block style
	lossy     bool   // the 9-7 transform, with expounded step sizes
	precincts []byte // PPx | PPy<<4 for each resolution from the lowest; nil for none

	// QCD (A.6.4).
	guard    int
	exponent int // every subband's

	// segments is written at the end of the main header, after QCD: marker
	// segments whole, marker and length included.
	segments []byte

	// Tile-parts: one for each of the first tiles tiles, in order, each the
	// first and only tile-part of its tile and each holding data. psot is
	// the Psot written: psotExact for the tile-part's real length, or a
	// literal, of which 0 means "to the end of the codestream" (A.4.2).
	tiles int
	data  []byte
	psot  int64
}

// psotExact asks for the tile-part's real length in Psot.
const psotExact = -1

// baseHeader returns a w by h image of one unsigned 8-bit component in one tile:
// six resolutions, one layer, 64x64 code-blocks, the 5-3 transform, no
// precinct partition, and one tile-part that holds nothing and says how long
// it is.
func baseHeader(w, h uint32) headerSpec {
	return headerSpec{
		xsiz: w, ysiz: h, xtsiz: w, ytsiz: h,
		comps: 1, depth: 8,
		layers: 1, levels: 5, xcb: 6, ycb: 6,
		guard: 2, exponent: 10,
		tiles: 1, psot: psotExact,
	}
}

// smallestPrecincts returns the precinct bytes for the smallest partition the
// standard has: one sample at the lowest resolution and 2x2 samples at each
// of the others (B.6; an exponent of 0 is allowed at the lowest only).
func smallestPrecincts(levels int) []byte {
	p := make([]byte, levels+1)
	for i := 1; i < len(p); i++ {
		p[i] = 0x11
	}
	return p
}

// codestream writes the header and its tile-parts out.
func (s headerSpec) codestream() []byte {
	be16 := func(b []byte, v int) []byte { return binary.BigEndian.AppendUint16(b, uint16(v)) }
	be32 := func(b []byte, v uint32) []byte { return binary.BigEndian.AppendUint32(b, v) }

	cs := []byte{0xFF, 0x4F} // SOC

	// SIZ: Lsiz, Rsiz, the eight coordinates, Csiz, then Ssiz, XRsiz and
	// YRsiz for each component.
	cs = append(cs, 0xFF, 0x51)
	cs = be16(cs, 38+3*s.comps)
	cs = be16(cs, 0)
	for _, v := range []uint32{s.xsiz, s.ysiz, s.xosiz, s.yosiz, s.xtsiz, s.ytsiz, s.xtosiz, s.ytosiz} {
		cs = be32(cs, v)
	}
	cs = be16(cs, s.comps)
	for c := 0; c < s.comps; c++ {
		ssiz := byte(s.depth - 1)
		if s.signed {
			ssiz |= 0x80
		}
		rx, ry := uint8(1), uint8(1)
		if s.sub != nil {
			rx, ry = s.sub(c)
		}
		cs = append(cs, ssiz, rx, ry)
	}

	// COD: Lcod, Scod, then the progression order, layers and component
	// transform, then the levels, code-block exponents less two, style,
	// transform and the precinct sizes if Scod says there are any.
	scod := byte(0)
	if s.precincts != nil {
		scod = 1
	}
	transform := byte(1)
	if s.lossy {
		transform = 0
	}
	cs = append(cs, 0xFF, 0x52)
	cs = be16(cs, 12+len(s.precincts))
	cs = append(cs, scod, s.order)
	cs = be16(cs, s.layers)
	cs = append(cs, s.mct, byte(s.levels), byte(s.xcb-2), byte(s.ycb-2), s.style, transform)
	cs = append(cs, s.precincts...)

	// QCD: Lqcd, Sqcd, then a step size for each of the 3*NL+1 subbands: an
	// exponent in the top five bits of a byte with no quantization, and of
	// two bytes with a mantissa of zero for the 9-7.
	bands := 3*s.levels + 1
	cs = append(cs, 0xFF, 0x5C)
	if s.lossy {
		cs = be16(cs, 3+2*bands)
		cs = append(cs, byte(s.guard<<5)|2)
		for i := 0; i < bands; i++ {
			cs = be16(cs, s.exponent<<11)
		}
	} else {
		cs = be16(cs, 3+bands)
		cs = append(cs, byte(s.guard<<5))
		for i := 0; i < bands; i++ {
			cs = append(cs, byte(s.exponent<<3))
		}
	}
	cs = append(cs, s.segments...)

	// SOT (Lsot, Isot, Psot, TPsot, TNsot), SOD and the data, for each tile.
	for i := 0; i < s.tiles; i++ {
		psot := uint32(12 + 2 + len(s.data))
		if s.psot != psotExact {
			psot = uint32(s.psot)
		}
		cs = append(cs, 0xFF, 0x90)
		cs = be16(cs, 10)
		cs = be16(cs, i)
		cs = be32(cs, psot)
		cs = append(cs, 0, 1, 0xFF, 0x93)
		cs = append(cs, s.data...)
	}
	return append(cs, 0xFF, 0xD9) // EOC
}
