// Package entropy provides HTJ2K (High-Throughput JPEG 2000) block coder.
//
// This implementation is based on the OpenJPEG reference (ht_dec.c),
// which is licensed under the BSD-2-Clause license.
//
// HTJ2K replaces the MQ arithmetic coder with a fast block coding stream (FBCS)
// that uses VLC (Variable Length Codes) and MEL (Magnitude Exponent Length)
// coding for improved throughput.
package entropy

import (
	"bytes"
	"errors"
	"fmt"
	"math/bits"
	"sync"
)

// HTDecoder is the High-Throughput JPEG 2000 block decoder.
type HTDecoder struct {
	// Output coefficient data
	data   []int32
	width  int
	height int

	// Wide output. A binary32 component carried through the NLT Type 3 point
	// transform fills the whole int32 range, and the reversible 5/3 transform
	// widens that to 33 magnitude bits — 35 once the RCT has been applied — so
	// its coefficients do not fit the int32 buffer above. When wide is set the
	// cleanup pass writes data64 instead and data is left alone.
	wide   bool
	data64 []int64

	// magnitudes is every magnitude of the block or'ed together, before any is
	// narrowed to the output word: its length in bits is that of the largest.
	magnitudes uint64

	// damage says why the last block is not one an encoder writes, or is nil.
	// The output is then zero.
	damage error

	// skipped is S_blk, the magnitude bit-planes above those of the cleanup pass,
	// and fault the first thing the pass did that no conforming one does.
	skipped int
	fault   error

	// MEL decoder state
	mel melState

	// VLC bitstream reader (backward)
	vlc revBitstream

	// MagSgn bitstream reader (forward)
	magSgn frwdBitstream

	// MRP bitstream reader (backward) for magnitude refinement
	mrp revBitstream

	// SPP bitstream reader (forward) for significance propagation
	spp frwdBitstream

	// Significance buffers (4 bits per quad column)
	sigma1 []uint8
	sigma2 []uint8

	// Line state buffer (8 bits per quad: MSB=significance, lower 7=max exponent)
	lineState []uint8
}

// melState holds the MEL decoder state.
type melState struct {
	data    []byte // MEL bitstream data
	pos     int    // Current position in data
	tmp     uint64 // Temporary buffer for bits
	bits    int    // Number of bits in tmp
	size    int    // Remaining bytes in MEL segment
	unstuff bool   // True if next bit needs unstuffing
	k       int    // MEL state (0-12)
	numRuns int    // Number of decoded runs in queue
	runs    uint64 // Queue of decoded runs (7 bits each)
}

// revBitstream reads a backward-growing bitstream (VLC, MRP).
type revBitstream struct {
	data    []byte // Bitstream data
	pos     int    // Current position (reading backward)
	tmp     uint64 // Temporary buffer
	bits    uint32 // Number of bits in tmp
	read    int    // Number of bits put in tmp so far, those past the end included
	size    int    // Remaining bytes
	unstuff bool   // True if last byte was > 0x8F
}

// frwdBitstream reads a forward-growing bitstream (MagSgn, SPP).
type frwdBitstream struct {
	data    []byte // Bitstream data
	pos     int    // Current position
	tmp     uint64 // Temporary buffer
	bits    uint32 // Number of bits in tmp
	read    int    // Number of bits put in tmp so far, those past the end included
	unstuff bool   // True if next bit needs unstuffing
	size    int    // Remaining bytes
	x       uint32 // Value to feed when exhausted (0 or 0xFF)
}

// NewHTDecoder creates a new HTJ2K block decoder.
func NewHTDecoder(width, height int) *HTDecoder {
	quadCols := (width+1)/2 + 4
	return &HTDecoder{
		data:      make([]int32, width*height),
		width:     width,
		height:    height,
		sigma1:    make([]uint8, quadCols+1),
		sigma2:    make([]uint8, quadCols+1),
		lineState: make([]uint8, quadCols+1),
	}
}

// decodeWide decodes a code-block whose coefficients need more than 32 bits,
// returning them as int64. It is the same cleanup pass as decodeSegments; only the
// width of the output word differs.
//
// The 32-bit output cannot serve this case by narrowing: a coefficient that needs 33 to 35
// magnitude bits wraps in int32, and because the reversible lifting steps are
// exactly invertible modulo 2^32 the wrap is invisible to a round trip through
// this library and visible to every other decoder.
//
// The whole segment is the cleanup pass: there is no wide entry point taking an
// explicit Lcup, so decodeSPPMRP — which writes the 32-bit buffer — is never
// reached from here.
func (d *HTDecoder) decodeWide(data []byte, skipped int) []int64 {
	if cap(d.data64) < d.width*d.height {
		d.data64 = make([]int64, d.width*d.height)
	} else {
		d.data64 = d.data64[:d.width*d.height]
	}
	d.wide = true
	defer func() { d.wide = false }()
	d.decodeSegments(data, len(data), skipped)
	return d.data64
}

// clearOutput zeroes whichever output buffer this decode is writing to.
func (d *HTDecoder) clearOutput() {
	d.magnitudes = 0
	if d.wide {
		for i := range d.data64 {
			d.data64[i] = 0
		}
		return
	}
	for i := range d.data {
		d.data[i] = 0
	}
}

// maxScup is the most bytes the MEL and VLC segments of a block have together:
// "2 <= Scup <= min(Lcup, 4079)" (ISO/IEC 15444-15 7.1.1). The twelve bits of
// Scup hold up to 4,095.
const maxScup = 4079

// maxExponent is the largest magnitude exponent there is (ISO/IEC 15444-15 7.3.2).
const maxExponent = 75

var (
	errMarkerInside = errors.New("a byte above 0x8F follows a 0xFF in it, which ISO/IEC 15444-15 7.1.1 does not allow")
	errMagSgnEnd    = errors.New("its MagSgn part ends in 0xFF, which ISO/IEC 15444-15 7.1.1 does not allow")
	errOutside      = errors.New("a sample outside it is significant, which ISO/IEC 15444-15 7.3.2 does not allow")
	errExponent     = errors.New("a quad has an exponent bound that none of its samples reaches, which ISO/IEC 15444-15 7.3.2 does not allow")
)

// cleanupBits returns how many bits a conforming cleanup pass can take from the
// MagSgn and from the VLC part of its segment, whose first pcup bytes are the
// MagSgn part, or why the segment is not a conforming one.
//
// ISO/IEC 15444-15 7.1 gives both. No two bytes of the segment exceed 0xFF8F, and
// the MagSgn part does not end in 0xFF (7.1.1). A byte after a 0xFF there has seven
// bits, and importMagSgnBit is in error where its eighth is set, so a pass ends
// before such a byte: it is padding. Otherwise one byte more than the part has is
// read, as 0xFF, "to replace any byte equal to 0xFF that might have been discarded
// during encoding", and a second one is an error (7.1.2). importVLCBit is in error
// before the first byte of the suffix; the last twelve bits of it are Scup's, and a
// 0x7F read after a byte above 0x8F has seven bits (7.1.4).
//
// The MEL part has no such count: past its end importMELBit reads ones (7.1.3).
func cleanupBits(cup []byte, pcup int) (magSgn, vlc int, err error) {
	magSgn = 8*pcup + 8
	padded := false
	for p := 0; ; p++ {
		i := bytes.IndexByte(cup[p:len(cup)-1], 0xFF)
		if i < 0 {
			break
		}
		p += i
		switch next := cup[p+1]; {
		case next > 0x8F:
			return 0, 0, errMarkerInside
		case p+1 == pcup:
			return 0, 0, errMagSgnEnd
		case p+1 > pcup || padded:
		case next > 0x7F:
			magSgn -= 8 * (pcup - p) // what is before the padding, and no byte more
			padded = true
		default:
			magSgn--
		}
	}

	last := len(cup) - 2
	vlc = 4 + 8*(last-pcup)
	if cup[last]>>4&7 == 7 {
		vlc--
	}
	for p := pcup; p < last; p++ {
		i := bytes.IndexByte(cup[p:last], 0x7F)
		if i < 0 {
			break
		}
		p += i
		if cup[p+1] > 0x8F {
			vlc--
		}
	}
	return magSgn, vlc, nil
}

// checkCleanup is why the cleanup pass just decoded is not one an encoder writes,
// or nil, given what cleanupBits says it can take.
//
// A wrong Scup that is in range moves the start of the MEL part and the end of the
// MagSgn part, and what is read from there on has nothing to do with the block. It
// came back as samples, with no error (defect 182). Of what is checked here
// opj_decompress 2.5.4 checks the exponent bound against the bit-planes, and the
// samples outside; ojph_expand 0.33.0 the first alone.
func (d *HTDecoder) checkCleanup(magSgn, vlc int) error {
	if d.fault != nil {
		return d.fault
	}
	if n := d.magSgn.read - int(d.magSgn.bits); n > magSgn {
		return fmt.Errorf("it takes %d bits from its MagSgn part, which has %d (ISO/IEC 15444-15 7.1.2)", n, magSgn)
	}
	if n := d.vlc.read - int(d.vlc.bits); n > vlc {
		return fmt.Errorf("it takes %d bits from its VLC part, which has %d (ISO/IEC 15444-15 7.1.4)", n, vlc)
	}
	return nil
}

// failed keeps the first fault of a pass.
func (d *HTDecoder) failed(why error) {
	if d.fault == nil {
		d.fault = why
	}
}

// damaged is how decodeSegments ends on a block that cannot be decoded: with the
// output at zero and the reason kept, which DecodePlaced returns. It used to be
// cleared and returned as a block of zeros (defect 161).
func (d *HTDecoder) damaged(why error) []int32 {
	d.clearOutput()
	d.damage = why
	return d.data
}

// decodeSegments decodes an HTJ2K code block with optional SPP/MRP segments.
// data contains all segments concatenated and lcup is the cleanup pass segment length.
// When lcup < len(data), the remaining bytes (len2 = len(data) - lcup) contain
// the SPP and MRP refinement data.
//
// The subband the block belongs to is not an argument: the HT block coder forms its
// contexts from the neighboring quads alone, and codes a block of any subband the same
// way. skipped is S_blk, the bit-planes above those of the cleanup pass, which bounds
// its exponents.
//
// The coefficients come back as the cleanup pass holds them, which are their values
// only for a block coded to its lowest bit-plane. A block that stops above it needs
// each value put in its place, which DecodePlaced does.
func (d *HTDecoder) decodeSegments(data []byte, lcup, skipped int) []int32 {
	d.damage, d.fault, d.skipped = nil, nil, skipped
	if len(data) < 2 {
		return d.damaged(fmt.Errorf("it has %d bytes, and a cleanup segment ends in two that hold its Scup", len(data)))
	}

	if lcup <= 0 || lcup > len(data) {
		lcup = len(data)
	}

	// Parse code block header to get SCUP from the cleanup segment
	// Scup is packed into the last two bytes of the cleanup segment with the
	// final byte holding the high bits: Scup = (data[Lcup-1] << 4) | (low
	// nibble of data[Lcup-2]). Reading it as data[Lcup-1] | (nibble << 8)
	// produced values larger than Lcup on every conforming stream, so the
	// bounds check below rejected them and the decoder returned all zeros —
	// which is exactly what a conforming file decoded to.
	scup := (int(data[lcup-1]) << 4) | int(data[lcup-2]&0x0F)
	if most := min(lcup, maxScup); scup < 2 || scup > most {
		return d.damaged(fmt.Errorf("its Scup is %d, which ISO/IEC 15444-15 7.1.1 has from 2 to %d in a cleanup segment of %d bytes", scup, most, lcup))
	}

	len2 := len(data) - lcup

	magSgnBits, vlcBits, err := cleanupBits(data[:lcup], lcup-scup)
	if err != nil {
		return d.damaged(err)
	}

	// Initialize bitstream readers
	d.initMEL(data, lcup, scup)
	d.initVLC(data, lcup, scup)
	d.initMagSgn(data, lcup-scup)

	// Initialize MRP if present
	if len2 > 0 {
		d.initMRP(data, lcup, len2)
		d.initSPP(data, lcup, len2)
	}

	// Clear significance buffers
	for i := range d.sigma1 {
		d.sigma1[i] = 0
		d.sigma2[i] = 0
	}
	for i := range d.lineState {
		d.lineState[i] = 0
	}

	// Clear the output before decoding. The cleanup pass writes only the
	// samples it finds significant, so anything left over from a previous
	// block would survive — and these decoders are pooled, so "previous block"
	// means a different subband entirely. The reference zeroes insignificant
	// positions inside the code-block as it goes; clearing up front is
	// equivalent and cheaper.
	d.clearOutput()

	// Decode the cleanup pass
	d.decodeCleanup()
	if err := d.checkCleanup(magSgnBits, vlcBits); err != nil {
		return d.damaged(err)
	}

	// Decode SPP and MRP if present
	if len2 > 0 {
		d.decodeSPPMRP()
	}

	return d.data
}

// initMEL initializes the MEL decoder.
func (d *HTDecoder) initMEL(data []byte, lcup, scup int) {
	m := &d.mel
	m.data = data
	m.pos = lcup - scup
	m.bits = 0
	m.tmp = 0
	m.unstuff = false
	m.size = scup - 1 // Size is MEL+VLC-1
	m.k = 0
	m.numRuns = 0
	m.runs = 0

	// Prime the bit buffer. Two rules here are easy to get one step out of
	// step with the reference (mel_init in ht_dec.c), and both of them only
	// show up on a short MEL segment:
	//
	//   - the low nibble of the segment's *last* byte is forced to ones,
	//     because the MEL and VLC segments may overlap in that byte. The test
	//     is on the count before this byte is consumed, so it selects the byte
	//     being read now, not the one after it.
	//   - once the segment is exhausted the stream reads as 0xFF forever, and
	//     those bits still count. Stopping early instead leaves the buffer
	//     short of the padding the run decoder is entitled to.
	//
	// Getting either wrong corrupts the first MEL byte, and a code-block whose
	// only significant sample sits in its last quad then decodes to nothing:
	// its significance was carried by exactly those MEL bits.
	num := 4 - (m.pos & 0x3)
	if num > 4 {
		num = 4
	}
	for i := 0; i < num; i++ {
		b := byte(0xFF)
		if m.size > 0 && m.pos < len(m.data) {
			b = m.data[m.pos]
		}
		if m.size == 1 {
			b |= 0x0F
		}
		if m.size > 0 {
			m.pos++
			m.size--
		}
		dBits := 8
		if m.unstuff {
			dBits = 7
		}
		m.tmp = (m.tmp << dBits) | uint64(b)
		m.bits += dBits
		m.unstuff = (b == 0xFF)
	}
	m.tmp <<= (64 - m.bits)
}

// initVLC initializes the VLC bitstream reader.
func (d *HTDecoder) initVLC(data []byte, lcup, scup int) {
	v := &d.vlc
	v.data = data
	v.pos = lcup - 2 // Start at end of data
	v.size = scup - 2
	v.tmp = 0
	v.bits = 0

	// Read first half-byte
	if v.pos >= 0 && v.pos < len(v.data) {
		b := v.data[v.pos]
		v.pos--
		v.tmp = uint64(b >> 4)
		// Reference rev_init: bits = 4 - ((tmp & 7) == 7). The half byte is
		// short by one bit only when its low three bits are all ones, which is
		// the stuffing case; treating 4, 5 and 6 the same way dropped a bit and
		// desynchronised the whole VLC stream.
		v.bits = 4
		if v.tmp&7 == 7 {
			v.bits = 3
		}
		v.unstuff = (b | 0x0F) > 0x8F
	}

	// Read to align
	num := 1 + (v.pos & 0x3)
	if num > v.size {
		num = v.size
	}
	for i := 0; i < num; i++ {
		var b byte
		if v.pos >= 0 && v.pos < len(v.data) {
			b = v.data[v.pos]
			v.pos--
		}
		dBits := uint32(8)
		if v.unstuff && (b&0x7F) == 0x7F {
			dBits = 7
		}
		v.tmp |= uint64(b) << v.bits
		v.bits += dBits
		v.unstuff = b > 0x8F
	}
	v.size -= num
	v.read = int(v.bits)
	d.revRead(&d.vlc)
}

// revRead reads 32 bits from a backward-growing bitstream.
func (d *HTDecoder) revRead(v *revBitstream) {
	if v.bits > 32 {
		return
	}

	var val uint32
	if v.size > 3 {
		// Read 4 bytes in little-endian order
		p := v.pos - 3
		if p >= 0 && p+3 < len(v.data) {
			val = uint32(v.data[p]) | uint32(v.data[p+1])<<8 |
				uint32(v.data[p+2])<<16 | uint32(v.data[p+3])<<24
		}
		v.pos -= 4
		v.size -= 4
	} else if v.size > 0 {
		i := 24
		for v.size > 0 {
			if v.pos >= 0 && v.pos < len(v.data) {
				val |= uint32(v.data[v.pos]) << i
				v.pos--
			}
			v.size--
			i -= 8
		}
	}

	// Accumulate with unstuffing
	tmp := val >> 24
	bits := uint32(8)
	if v.unstuff && ((val>>24)&0x7F) == 0x7F {
		bits = 7
	}
	unstuff := (val >> 24) > 0x8F

	tmp |= ((val >> 16) & 0xFF) << bits
	if unstuff && ((val>>16)&0x7F) == 0x7F {
		bits += 7
	} else {
		bits += 8
	}
	unstuff = ((val >> 16) & 0xFF) > 0x8F

	tmp |= ((val >> 8) & 0xFF) << bits
	if unstuff && ((val>>8)&0x7F) == 0x7F {
		bits += 7
	} else {
		bits += 8
	}
	unstuff = ((val >> 8) & 0xFF) > 0x8F

	tmp |= (val & 0xFF) << bits
	if unstuff && (val&0x7F) == 0x7F {
		bits += 7
	} else {
		bits += 8
	}
	v.unstuff = (val & 0xFF) > 0x8F

	v.tmp |= uint64(tmp) << v.bits
	v.bits += bits
	v.read += int(bits)
}

// revFetch ensures at least 32 bits are available and returns them.
func (d *HTDecoder) revFetch(v *revBitstream) uint32 {
	if v.bits < 32 {
		d.revRead(v)
		if v.bits < 32 {
			d.revRead(v)
		}
	}
	return uint32(v.tmp)
}

// revAdvance consumes bits from the VLC stream.
func (d *HTDecoder) revAdvance(v *revBitstream, numBits uint32) uint32 {
	v.tmp >>= numBits
	v.bits -= numBits
	return uint32(v.tmp)
}

// initMagSgn initializes the MagSgn bitstream reader.
func (d *HTDecoder) initMagSgn(data []byte, size int) {
	f := &d.magSgn
	f.data = data
	f.pos = 0
	f.size = size
	f.tmp = 0
	f.bits = 0
	f.unstuff = false
	f.x = 0xFF // MagSgn feeds 0xFF when exhausted

	// Read to align
	num := 4 - (f.pos & 0x3)
	for i := 0; i < num; i++ {
		var b byte
		if f.size > 0 && f.pos < len(f.data) {
			b = f.data[f.pos]
			f.pos++
			f.size--
		} else {
			b = byte(f.x)
		}
		dBits := uint32(8)
		if f.unstuff {
			dBits = 7
		}
		f.tmp |= uint64(b) << f.bits
		f.bits += dBits
		f.unstuff = (b == 0xFF)
	}
	f.read = int(f.bits)
	d.frwdRead(&d.magSgn)
}

// frwdRead reads 32 bits from a forward-growing bitstream.
func (d *HTDecoder) frwdRead(f *frwdBitstream) {
	if f.bits > 32 {
		return
	}

	var val uint32
	if f.size > 3 {
		// Read 4 bytes in little-endian order
		if f.pos+3 < len(f.data) {
			val = uint32(f.data[f.pos]) | uint32(f.data[f.pos+1])<<8 |
				uint32(f.data[f.pos+2])<<16 | uint32(f.data[f.pos+3])<<24
		}
		f.pos += 4
		f.size -= 4
	} else if f.size > 0 {
		if f.x != 0 {
			val = 0xFFFFFFFF
		}
		i := 0
		for f.size > 0 {
			if f.pos < len(f.data) {
				v := uint32(f.data[f.pos])
				m := ^(uint32(0xFF) << i)
				val = (val & m) | (v << i)
				f.pos++
			}
			f.size--
			i += 8
		}
	} else {
		if f.x != 0 {
			val = 0xFFFFFFFF
		}
	}

	// Accumulate with unstuffing
	bits := uint32(8)
	if f.unstuff {
		bits = 7
	}
	t := val & 0xFF
	unstuff := (val & 0xFF) == 0xFF

	t |= ((val >> 8) & 0xFF) << bits
	if unstuff {
		bits += 7
	} else {
		bits += 8
	}
	unstuff = ((val >> 8) & 0xFF) == 0xFF

	t |= ((val >> 16) & 0xFF) << bits
	if unstuff {
		bits += 7
	} else {
		bits += 8
	}
	unstuff = ((val >> 16) & 0xFF) == 0xFF

	t |= ((val >> 24) & 0xFF) << bits
	if unstuff {
		bits += 7
	} else {
		bits += 8
	}
	f.unstuff = ((val >> 24) & 0xFF) == 0xFF

	f.tmp |= uint64(t) << f.bits
	f.bits += bits
	f.read += int(bits)
}

// frwdFetch ensures at least 32 bits are available and returns them.
func (d *HTDecoder) frwdFetch(f *frwdBitstream) uint32 {
	if f.bits < 32 {
		d.frwdRead(f)
		if f.bits < 32 {
			d.frwdRead(f)
		}
	}
	return uint32(f.tmp)
}

// frwdReadWord reads n bits from a forward bitstream, where n may exceed the 32
// bits frwdFetch guarantees, and consumes them.
//
// A binary32 component needs up to 36 magnitude bits in one MagSgn codeword.
// The buffer cannot simply be topped up to that width: frwdRead adds up to 32
// bits at a time and refuses to run on a buffer already holding more than 32,
// because 33 + 32 would not fit the 64-bit accumulator. So a wide codeword is
// taken as two fetches with an advance between them, each within the guarantee.
func (d *HTDecoder) frwdReadWord(f *frwdBitstream, n uint32) uint64 {
	w := uint64(d.frwdFetch(f))
	if n <= 32 {
		d.frwdAdvance(f, n)
		return w
	}
	d.frwdAdvance(f, 32)
	w |= uint64(d.frwdFetch(f)) << 32
	d.frwdAdvance(f, n-32)
	return w
}

// frwdAdvance consumes bits from a forward bitstream.
func (d *HTDecoder) frwdAdvance(f *frwdBitstream, numBits uint32) uint32 {
	f.tmp >>= numBits
	f.bits -= numBits
	return uint32(f.tmp)
}

// initMRP initializes the MRP bitstream reader.
func (d *HTDecoder) initMRP(data []byte, lcup, len2 int) {
	m := &d.mrp
	m.data = data
	m.pos = lcup + len2 - 1
	m.size = len2
	m.unstuff = true
	m.bits = 0
	m.tmp = 0

	// Read to align
	num := 1 + (m.pos & 0x3)
	for i := 0; i < num; i++ {
		var b byte
		if m.size > 0 && m.pos >= 0 && m.pos < len(m.data) {
			b = m.data[m.pos]
			m.pos--
			m.size--
		}
		dBits := uint32(8)
		if m.unstuff && (b&0x7F) == 0x7F {
			dBits = 7
		}
		m.tmp |= uint64(b) << m.bits
		m.bits += dBits
		m.unstuff = b > 0x8F
	}
	d.revRead(&d.mrp)
}

// initSPP initializes the SPP bitstream reader.
func (d *HTDecoder) initSPP(data []byte, lcup, len2 int) {
	f := &d.spp
	f.data = data
	f.pos = lcup
	f.size = len2
	f.tmp = 0
	f.bits = 0
	f.unstuff = false
	f.x = 0 // SPP feeds 0 when exhausted

	// Read to align
	num := 4 - (f.pos & 0x3)
	for i := 0; i < num; i++ {
		var b byte
		if f.size > 0 && f.pos < len(f.data) {
			b = f.data[f.pos]
			f.pos++
			f.size--
		}
		dBits := uint32(8)
		if f.unstuff {
			dBits = 7
		}
		f.tmp |= uint64(b) << f.bits
		f.bits += dBits
		f.unstuff = (b == 0xFF)
	}
	d.frwdRead(&d.spp)
}

// decodeCleanup decodes the cleanup pass, following ISO/IEC 15444-15 as
// implemented in OpenJPEG's ht_dec.c.
//
// The block is scanned in stripes two rows tall; each iteration handles a pair
// of 2x2 quads spanning four sample columns. Significance patterns come from a
// VLC table indexed by the context of neighbouring quads, and whenever that
// context is zero the pattern is gated by an event from the MEL run decoder.
//
// The initial stripe has no stripe above it, so its context comes only from
// the quad to the left and kappa is 1. Later stripes take context from the
// line state written by the stripe above and add its exponent to U_q.
func (d *HTDecoder) decodeCleanup() {
	width := d.width
	height := d.height

	// Runs of MEL events gate the zero-context quads.
	run := d.melGetRun()

	// Initial stripe.
	cq := uint32(0)
	lsp := 0
	for x := 0; x < width; x += 4 {
		var qinf [2]uint16

		// One fetch covers both quads: the longest VLC codeword is 7 bits and
		// u takes at most 8, so 32 bits are always sufficient.
		vlcVal := d.revFetch(&d.vlc)

		qinf[0] = vlcTbl0[(cq<<7)|(vlcVal&0x7F)]
		if cq == 0 {
			// Event counts are doubled, so a run reaching -1 means the event
			// was a one and the decoded pattern stands; otherwise discard it.
			run -= 2
			if run != -1 {
				qinf[0] = 0
			}
			if run < 0 {
				run = d.melGetRun()
			}
		}
		cq = ((uint32(qinf[0]) & 0x10) >> 4) | ((uint32(qinf[0]) & 0xE0) >> 5)
		vlcVal = d.revAdvance(&d.vlc, uint32(qinf[0]&0x7))

		qinf[1] = 0
		if x+2 < width {
			qinf[1] = vlcTbl0[(cq<<7)|(vlcVal&0x7F)]
			if cq == 0 {
				run -= 2
				if run != -1 {
					qinf[1] = 0
				}
				if run < 0 {
					run = d.melGetRun()
				}
			}
			cq = ((uint32(qinf[1]) & 0x10) >> 4) | ((uint32(qinf[1]) & 0xE0) >> 5)
			vlcVal = d.revAdvance(&d.vlc, uint32(qinf[1]&0x7))
		}

		uvlcMode := ((uint32(qinf[0]) & 0x8) >> 3) | ((uint32(qinf[1]) & 0x8) >> 2)
		if uvlcMode == 3 {
			run -= 2
			if run == -1 {
				uvlcMode++
			}
			if run < 0 {
				run = d.melGetRun()
			}
		}
		var u [2]uint32
		var uext uint32
		consumed := d.decodeInitUVLC(vlcVal, uvlcMode, &u, &uext)
		d.revAdvance(&d.vlc, consumed)
		d.readUVLCExt(&u, uext)

		d.decodeQuad(qinf[0], u[0], x, 0, lsp)
		d.decodeQuad(qinf[1], u[1], x+2, 0, lsp+1)
		lsp += 2
	}

	// Non-initial stripes.
	for y := 2; y < height; y += 2 {
		lsp = 0
		ls0 := d.lineState[0]
		d.lineState[0] = 0
		cq = 0

		for x := 0; x < width; x += 4 {
			var qinf [2]uint16

			// Context, eqn. 2 in ITU T.814: cq already holds sigma^W|sigma^SW
			// from the previous quad; add sigma^NW|sigma^N and sigma^NE|sigma^NF.
			cq |= uint32(ls0 >> 7)
			cq |= uint32(d.lineState[lsp+1]>>5) & 0x4

			vlcVal := d.revFetch(&d.vlc)
			qinf[0] = vlcTbl1[(cq<<7)|(vlcVal&0x7F)]
			if cq == 0 {
				run -= 2
				if run != -1 {
					qinf[0] = 0
				}
				if run < 0 {
					run = d.melGetRun()
				}
			}
			cq = ((uint32(qinf[0]) & 0x40) >> 5) | ((uint32(qinf[0]) & 0x80) >> 6)
			vlcVal = d.revAdvance(&d.vlc, uint32(qinf[0]&0x7))

			qinf[1] = 0
			if x+2 < width {
				cq |= uint32(d.lineState[lsp+1] >> 7)
				cq |= uint32(d.lineState[lsp+2]>>5) & 0x4
				qinf[1] = vlcTbl1[(cq<<7)|(vlcVal&0x7F)]
				if cq == 0 {
					run -= 2
					if run != -1 {
						qinf[1] = 0
					}
					if run < 0 {
						run = d.melGetRun()
					}
				}
				cq = ((uint32(qinf[1]) & 0x40) >> 5) | ((uint32(qinf[1]) & 0x80) >> 6)
				vlcVal = d.revAdvance(&d.vlc, uint32(qinf[1]&0x7))
			}

			uvlcMode := ((uint32(qinf[0]) & 0x8) >> 3) | ((uint32(qinf[1]) & 0x8) >> 2)
			var u [2]uint32
			var uext uint32
			consumed := d.decodeNonInitUVLC(vlcVal, uvlcMode, &u, &uext)
			d.revAdvance(&d.vlc, consumed)
			d.readUVLCExt(&u, uext)

			// E^max, eqns 5 and 6 in ITU T.814. U_q already carries u_q + 1,
			// so subtract 2 rather than 1.
			if r := uint32(qinf[0]) & 0xF0; r&(r-1) != 0 {
				e := uint32(ls0 & 0x7F)
				if v := uint32(d.lineState[lsp+1] & 0x7F); v > e {
					e = v
				}
				if e > 2 {
					u[0] += e - 2
				}
			}
			if r := uint32(qinf[1]) & 0xF0; r&(r-1) != 0 {
				e := uint32(d.lineState[lsp+1] & 0x7F)
				if v := uint32(d.lineState[lsp+2] & 0x7F); v > e {
					e = v
				}
				if e > 2 {
					u[1] += e - 2
				}
			}

			ls0 = d.lineState[lsp+2]
			d.lineState[lsp+1] = 0
			d.lineState[lsp+2] = 0

			d.decodeQuad(qinf[0], u[0], x, y, lsp)
			d.decodeQuad(qinf[1], u[1], x+2, y, lsp+1)
			lsp += 2
		}
	}
}

// uvlcExtThreshold is the largest u the five-bit UVLC suffix can express on its
// own. Above it the codeword carries a four-bit extension holding u/4.
const uvlcExtThreshold = 32

// extBit returns the mask bit for u entry k when the decoded suffix value says
// an extension follows.
func extBit(val uint32, k uint) uint32 {
	if val > uvlcExtThreshold {
		return 1 << k
	}
	return 0
}

// readUVLCExt consumes the four-bit UVLC extensions the mask says are present
// and folds them into the u values, in the order the encoder wrote them: u[0]
// first, then u[1], both after every prefix and suffix of the pair.
//
// The VLC word the caller decoded from is only guaranteed to hold 32 bits, of
// which the prefixes and suffixes have already taken up to 16, so the stream is
// re-fetched here rather than reusing what is left of it.
func (d *HTDecoder) readUVLCExt(u *[2]uint32, mask uint32) {
	if mask == 0 {
		return
	}
	w := d.revFetch(&d.vlc)
	consumed := uint32(0)
	if mask&1 != 0 {
		u[0] += 4 * (w & 0xF)
		w >>= 4
		consumed += 4
	}
	if mask&2 != 0 {
		u[1] += 4 * (w & 0xF)
		consumed += 4
	}
	d.revAdvance(&d.vlc, consumed)
}

// decodeInitUVLC decodes initial UVLC to get u values.
//
// ext receives a bitmask of the u entries whose codeword is followed by a
// four-bit extension: the five-bit suffix saturates at 32, and anything above
// that is carried in the extension (ISO/IEC 15444-15 Table 5). Only a component
// wide enough to reach a magnitude exponent of 32 can produce one.
func (d *HTDecoder) decodeInitUVLC(vlc, mode uint32, u *[2]uint32, ext *uint32) uint32 {
	// UVLC prefix decoder table
	dec := [8]uint8{
		3 | (5 << 2) | (5 << 5), // 000
		1 | (0 << 2) | (1 << 5), // 001 = xx1
		2 | (0 << 2) | (2 << 5), // 010 = x10
		1 | (0 << 2) | (1 << 5), // 011 = xx1
		3 | (1 << 2) | (3 << 5), // 100
		1 | (0 << 2) | (1 << 5), // 101 = xx1
		2 | (0 << 2) | (2 << 5), // 110 = x10
		1 | (0 << 2) | (1 << 5), // 111 = xx1
	}

	consumed := uint32(0)
	if mode == 0 {
		u[0] = 1
		u[1] = 1
	} else if mode <= 2 {
		t := dec[vlc&0x7]
		prefixLen := uint32(t & 0x3)
		vlc >>= prefixLen
		consumed += prefixLen

		suffixLen := uint32((t >> 2) & 0x7)
		consumed += suffixLen

		val := uint32(t>>5) + (vlc & ((1 << suffixLen) - 1))
		if mode == 1 {
			u[0] = val + 1
			u[1] = 1
			*ext |= extBit(val, 0)
		} else {
			u[0] = 1
			u[1] = val + 1
			*ext |= extBit(val, 1)
		}
	} else if mode == 3 {
		t1 := dec[vlc&0x7]
		prefixLen1 := uint32(t1 & 0x3)
		vlc >>= prefixLen1
		consumed += prefixLen1

		if prefixLen1 > 2 {
			u[1] = (vlc & 1) + 2
			consumed++
			vlc >>= 1

			suffixLen := uint32((t1 >> 2) & 0x7)
			consumed += suffixLen
			val := uint32(t1>>5) + (vlc & ((1 << suffixLen) - 1))
			u[0] = val + 1
			*ext |= extBit(val, 0)
		} else {
			t2 := dec[vlc&0x7]
			prefixLen2 := uint32(t2 & 0x3)
			vlc >>= prefixLen2
			consumed += prefixLen2

			suffixLen1 := uint32((t1 >> 2) & 0x7)
			consumed += suffixLen1
			val1 := uint32(t1>>5) + (vlc & ((1 << suffixLen1) - 1))
			u[0] = val1 + 1
			*ext |= extBit(val1, 0)
			vlc >>= suffixLen1

			suffixLen2 := uint32((t2 >> 2) & 0x7)
			consumed += suffixLen2
			val2 := uint32(t2>>5) + (vlc & ((1 << suffixLen2) - 1))
			u[1] = val2 + 1
			*ext |= extBit(val2, 1)
		}
	} else if mode == 4 {
		t1 := dec[vlc&0x7]
		prefixLen1 := uint32(t1 & 0x3)
		vlc >>= prefixLen1
		consumed += prefixLen1

		t2 := dec[vlc&0x7]
		prefixLen2 := uint32(t2 & 0x3)
		vlc >>= prefixLen2
		consumed += prefixLen2

		suffixLen1 := uint32((t1 >> 2) & 0x7)
		consumed += suffixLen1
		val1 := uint32(t1>>5) + (vlc & ((1 << suffixLen1) - 1))
		u[0] = val1 + 3
		*ext |= extBit(val1, 0)
		vlc >>= suffixLen1

		suffixLen2 := uint32((t2 >> 2) & 0x7)
		consumed += suffixLen2
		val2 := uint32(t2>>5) + (vlc & ((1 << suffixLen2) - 1))
		u[1] = val2 + 3
		*ext |= extBit(val2, 1)
	}
	return consumed
}

// decodeNonInitUVLC decodes non-initial UVLC to get u values. ext carries the
// same meaning as in decodeInitUVLC.
func (d *HTDecoder) decodeNonInitUVLC(vlc, mode uint32, u *[2]uint32, ext *uint32) uint32 {
	dec := [8]uint8{
		3 | (5 << 2) | (5 << 5),
		1 | (0 << 2) | (1 << 5),
		2 | (0 << 2) | (2 << 5),
		1 | (0 << 2) | (1 << 5),
		3 | (1 << 2) | (3 << 5),
		1 | (0 << 2) | (1 << 5),
		2 | (0 << 2) | (2 << 5),
		1 | (0 << 2) | (1 << 5),
	}

	consumed := uint32(0)
	if mode == 0 {
		u[0] = 1
		u[1] = 1
	} else if mode <= 2 {
		t := dec[vlc&0x7]
		prefixLen := uint32(t & 0x3)
		vlc >>= prefixLen
		consumed += prefixLen

		suffixLen := uint32((t >> 2) & 0x7)
		consumed += suffixLen

		val := uint32(t>>5) + (vlc & ((1 << suffixLen) - 1))
		if mode == 1 {
			u[0] = val + 1
			u[1] = 1
			*ext |= extBit(val, 0)
		} else {
			u[0] = 1
			u[1] = val + 1
			*ext |= extBit(val, 1)
		}
	} else if mode == 3 {
		t1 := dec[vlc&0x7]
		prefixLen1 := uint32(t1 & 0x3)
		vlc >>= prefixLen1
		consumed += prefixLen1

		t2 := dec[vlc&0x7]
		prefixLen2 := uint32(t2 & 0x3)
		vlc >>= prefixLen2
		consumed += prefixLen2

		suffixLen1 := uint32((t1 >> 2) & 0x7)
		consumed += suffixLen1
		val1 := uint32(t1>>5) + (vlc & ((1 << suffixLen1) - 1))
		u[0] = val1 + 1
		*ext |= extBit(val1, 0)
		vlc >>= suffixLen1

		suffixLen2 := uint32((t2 >> 2) & 0x7)
		consumed += suffixLen2
		val2 := uint32(t2>>5) + (vlc & ((1 << suffixLen2) - 1))
		u[1] = val2 + 1
		*ext |= extBit(val2, 1)
	}
	return consumed
}

// isSignificant checks if sample at (x,y) is significant using the sigma buffers.
// sigma1 tracks significance for the first two rows of each stripe (y%4 < 2),
// sigma2 tracks significance for the last two rows (y%4 >= 2).
// Each sigma byte holds 4 bits of significance for a column of 4 samples.
func (d *HTDecoder) isSignificant(x, y int) bool {
	if x < 0 || x >= d.width || y < 0 || y >= d.height {
		return false
	}
	qx := x / 4
	bit := uint(x % 4)
	row := y % 4
	if row < 2 {
		return d.sigma1[qx]&(1<<bit) != 0
	}
	return d.sigma2[qx]&(1<<bit) != 0
}

// setSignificant marks sample at (x,y) as significant in the sigma buffers.
func (d *HTDecoder) setSignificant(x, y int) {
	qx := x / 4
	bit := uint(x % 4)
	row := y % 4
	if row < 2 {
		d.sigma1[qx] |= 1 << bit
	} else {
		d.sigma2[qx] |= 1 << bit
	}
}

// hasSignificantNeighbor checks if any of the 8-connected neighbors of (x,y)
// are significant.
func (d *HTDecoder) hasSignificantNeighbor(x, y int) bool {
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			if dx == 0 && dy == 0 {
				continue
			}
			if d.isSignificant(x+dx, y+dy) {
				return true
			}
		}
	}
	return false
}

// decodeSPPMRP decodes the SPP (Significance Propagation Pass) and
// MRP (Magnitude Refinement Pass).
func (d *HTDecoder) decodeSPPMRP() {
	width := d.width
	height := d.height

	// SPP: For each insignificant sample with a significant neighbor,
	// read a significance bit. If significant, read a sign bit.
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if d.isSignificant(x, y) {
				continue
			}
			if !d.hasSignificantNeighbor(x, y) {
				continue
			}

			// Read significance bit from SPP stream
			val := d.frwdFetch(&d.spp)
			sig := val & 1
			d.frwdAdvance(&d.spp, 1)

			if sig == 0 {
				continue
			}

			// Read sign bit
			val = d.frwdFetch(&d.spp)
			sign := val & 1
			d.frwdAdvance(&d.spp, 1)

			// Mark as significant
			d.setSignificant(x, y)

			// Set coefficient: magnitude 1 with sign
			idx := y*width + x
			if idx < len(d.data) {
				if sign != 0 {
					d.data[idx] = -1
				} else {
					d.data[idx] = 1
				}
			}
		}
	}

	// MRP: For each significant sample, read one refinement bit and
	// shift the magnitude left by 1, OR-ing in the new bit.
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if !d.isSignificant(x, y) {
				continue
			}

			// Read refinement bit from MRP stream
			val := d.revFetch(&d.mrp)
			bit := val & 1
			d.revAdvance(&d.mrp, 1)

			idx := y*width + x
			if idx < len(d.data) {
				coeff := d.data[idx]
				if coeff < 0 {
					d.data[idx] = -((-coeff << 1) | int32(bit))
				} else {
					d.data[idx] = (coeff << 1) | int32(bit)
				}
			}
		}
	}
}

// HTEncoder is the High-Throughput JPEG 2000 block encoder.
type HTEncoder struct {
	// Input coefficient data
	data   []int32
	width  int
	height int

	// VLC bitstream writer (backward-growing)

	// MagSgn bitstream writer (forward-growing)

	// Significance buffers
	sigma1 []uint8
	sigma2 []uint8
}

// NewHTEncoder creates a new HTJ2K block encoder.
func NewHTEncoder(width, height int) *HTEncoder {
	quadCols := (width+1)/2 + 4
	return &HTEncoder{
		data:   make([]int32, width*height),
		width:  width,
		height: height,
		sigma1: make([]uint8, quadCols+1),
		sigma2: make([]uint8, quadCols+1),
	}
}

// SetData sets the coefficient data to encode.
func (e *HTEncoder) SetData(data []int32) {
	// A pooled encoder still holds its previous block; a short input must
	// not leave the rest of this one filled with it.
	n := copy(e.data, data)
	clear(e.data[n:])
}

// Encode encodes the code block using HTJ2K and returns the encoded data.
// It is not told the subband, which the HT block coder does not code by.
func (e *HTEncoder) Encode() []byte {
	// Every coefficient zero means an empty code-block, which is signalled by
	// omitting it from the packet rather than by an empty segment.
	nonZero := false
	for _, v := range e.data {
		if v != 0 {
			nonZero = true
			break
		}
	}
	if !nonZero {
		return nil
	}
	// p = 0: encode every magnitude bit. See encodeCleanupHT.
	return encodeCleanupHT(e.data, e.width, e.height, 0)
}

// The SPP and MRP refinement passes are not written by this package.
//
// An implementation of them lived here and was never reachable from the live
// encoder. It round-tripped through this package's own decoder, which is what
// kept it looking correct, and OpenJPH refused its output outright: "ojph error
// 0x000300A1 ... Error decoding a codeblock". Both halves shared one deviation
// from the standard, which is the exact shape of defect this repository has
// spent its releases removing, so the encoder was deleted rather than left in
// place looking usable. ROADMAP.md records what closing this would take.
//
// A single cleanup pass is a conforming HT code-block, so what this package
// writes is legal; what it gives up is truncating a code-block partway, which
// quality layers already provide at packet granularity in both directions.

// htDecoderPool provides pooled HT decoders to reduce allocations.
var htDecoderPool = sync.Pool{
	New: func() interface{} {
		return NewHTDecoder(64, 64)
	},
}

// htEncoderPool provides pooled HT encoders to reduce allocations.
var htEncoderPool = sync.Pool{
	New: func() interface{} {
		return NewHTEncoder(64, 64)
	},
}

// GetHTDecoder returns a pooled HT decoder, resizing if necessary.
func GetHTDecoder(width, height int) *HTDecoder {
	d := htDecoderPool.Get().(*HTDecoder)
	d.Resize(width, height)
	return d
}

// PutHTDecoder returns an HT decoder to the pool.
func PutHTDecoder(d *HTDecoder) {
	if poolPoison {
		d.poison()
	}
	htDecoderPool.Put(d)
}

// GetHTEncoder returns a pooled HT encoder, resizing if necessary.
func GetHTEncoder(width, height int) *HTEncoder {
	e := htEncoderPool.Get().(*HTEncoder)
	e.Resize(width, height)
	return e
}

// PutHTEncoder returns an HT encoder to the pool.
func PutHTEncoder(e *HTEncoder) {
	if poolPoison {
		e.poison()
	}
	htEncoderPool.Put(e)
}

// Resize resizes the HT decoder for a new code block size.
func (d *HTDecoder) Resize(width, height int) {
	d.width = width
	d.height = height

	dataSize := width * height
	if cap(d.data) < dataSize {
		d.data = make([]int32, dataSize)
	} else {
		d.data = d.data[:dataSize]
	}

	quadCols := (width+1)/2 + 4
	if cap(d.sigma1) < quadCols+1 {
		d.sigma1 = make([]uint8, quadCols+1)
		d.sigma2 = make([]uint8, quadCols+1)
		d.lineState = make([]uint8, quadCols+1)
	} else {
		d.sigma1 = d.sigma1[:quadCols+1]
		d.sigma2 = d.sigma2[:quadCols+1]
		d.lineState = d.lineState[:quadCols+1]
	}
}

// Resize resizes the HT encoder for a new code block size.
func (e *HTEncoder) Resize(width, height int) {
	e.width = width
	e.height = height

	dataSize := width * height
	if cap(e.data) < dataSize {
		e.data = make([]int32, dataSize)
	} else {
		e.data = e.data[:dataSize]
	}

	quadCols := (width+1)/2 + 4
	if cap(e.sigma1) < quadCols+1 {
		e.sigma1 = make([]uint8, quadCols+1)
		e.sigma2 = make([]uint8, quadCols+1)
	} else {
		e.sigma1 = e.sigma1[:quadCols+1]
		e.sigma2 = e.sigma2[:quadCols+1]
	}
}

// decodeSample decodes sample n of a quad from the MagSgn stream, following
// ISO/IEC 15444-15 as implemented in OpenJPEG's ht_dec.c.
//
// The number of magnitude bits is U_q less the EMB e_k bit for that sample
// (qinf bits 12..15). Bit 0 of the fetched word carries the sign, the EMB e_1
// bit (qinf bits 8..11) supplies the MSB, and the bin centre is restored.
//
// It returns v_n, which the caller folds into the line state as the exponent
// the stripe below uses for context, and whether the sample was significant.
func (d *HTDecoder) decodeSample(qinf uint16, uq uint32, n, x, y int) (uint64, bool) {
	if qinf&(0x10<<uint(n)) == 0 {
		return 0, false
	}
	// The number of magnitude bits can exceed 32 for a binary32 component, so
	// the MagSgn word is read 64 bits wide. Below 32 bits this is the single
	// fetch and advance it has always been.
	mn := uq - ((uint32(qinf) >> uint(12+n)) & 1)
	ms := d.frwdReadWord(&d.magSgn, mn)

	vn := ms & (1<<mn - 1)
	vn |= uint64((uint32(qinf)>>uint(8+n))&1) << mn
	vn |= 1 // centre of bin

	if x < d.width && y < d.height {
		// The reference keeps samples in a shifted domain for dequantisation,
		// storing (v_n + 2) << (p-1) and shifting down by p later. Returning
		// plain coefficients, those cancel to a single right shift: the
		// representation is 2*mu + 0.5, so mu = (v_n + 2) >> 1.
		// v_n is odd, so that is v_n>>1 + 1, which no v_n carries out of the word.
		mu := vn>>1 + 1
		d.magnitudes |= mu
		mag := int64(mu)
		if ms&1 != 0 {
			mag = -mag
		}
		if d.wide {
			d.data64[y*d.width+x] = mag
		} else {
			d.data[y*d.width+x] = int32(mag)
		}
	} else {
		d.failed(errOutside)
	}
	return vn, true
}

// expOf returns the exponent E stored in the line state for a decoded v_n.
func expOf(vn uint64) uint8 {
	return uint8(64 - bits.LeadingZeros64(vn))
}

// decodeQuad decodes one 2x2 quad and maintains the line state entries that
// the next stripe reads as its context. Quad sample n sits at
// (x0 + n>>1, y0 + n&1); samples 1 and 3 are the bottom row and are the ones
// that contribute to the line state.
//
// uq is U_q. A cleanup pass over S_blk skipped bit-planes gives the first S_blk + 1 of
// a magnitude (ISO/IEC 15444-15 7.6), so no exponent is above S_blk + 2 (Table 1),
// and where the quad's codeword has an unsigned residual, bit 3 of qinf, U_q is "equal
// to the maximum of the magnitude exponents" (7.3.2).
func (d *HTDecoder) decodeQuad(qinf uint16, uq uint32, x0, y0, lsp int) {
	if int(uq) > d.skipped+2 {
		d.failed(fmt.Errorf("a quad has an exponent bound of %d, past the %d that %d skipped bit-planes leave it (ISO/IEC 15444-15 7.6)", uq, d.skipped+2, d.skipped))
	}
	v0, _ := d.decodeSample(qinf, uq, 0, x0, y0)

	v1, ok := d.decodeSample(qinf, uq, 1, x0, y0+1)
	if ok && lsp < len(d.lineState) {
		t := d.lineState[lsp] & 0x7F // E^NW
		e := expOf(v1)
		if t > e {
			e = t
		}
		d.lineState[lsp] = 0x80 | e
	}

	lsp++
	v2, _ := d.decodeSample(qinf, uq, 2, x0+1, y0)
	if lsp < len(d.lineState) {
		d.lineState[lsp] = 0
	}
	v3, ok := d.decodeSample(qinf, uq, 3, x0+1, y0+1)
	if ok && lsp < len(d.lineState) {
		d.lineState[lsp] = 0x80 | expOf(v3)
	}
	if qinf&8 != 0 && uint32(expOf(v0|v1|v2|v3)) != uq {
		d.failed(errExponent)
	}
}

// melRead refills the MEL bit buffer from the MEL segment, undoing the bit
// stuffing applied by the encoder. Ported from OpenJPEG's ht_dec.c mel_read.
func (d *HTDecoder) melRead() {
	m := &d.mel
	if m.bits > 32 {
		return
	}

	val := uint32(0xFFFFFFFF) // feed 0xFF once the segment is exhausted
	if m.size > 4 {
		if m.pos+3 < len(m.data) {
			val = uint32(m.data[m.pos]) | uint32(m.data[m.pos+1])<<8 |
				uint32(m.data[m.pos+2])<<16 | uint32(m.data[m.pos+3])<<24
		}
		m.pos += 4
		m.size -= 4
	} else if m.size > 0 {
		i := uint(0)
		for m.size > 1 {
			var v uint32
			if m.pos < len(m.data) {
				v = uint32(m.data[m.pos])
			}
			m.pos++
			mask := ^(uint32(0xFF) << i)
			val = (val & mask) | (v << i)
			m.size--
			i += 8
		}
		var v uint32
		if m.pos < len(m.data) {
			v = uint32(m.data[m.pos])
		}
		m.pos++
		// The MEL and VLC segments may overlap in the final byte.
		v |= 0x0F
		mask := ^(uint32(0xFF) << i)
		val = (val & mask) | (v << i)
		m.size--
	}

	bits := 32
	if m.unstuff {
		bits--
	}

	t := val & 0xFF
	unstuff := (val & 0xFF) == 0xFF
	if unstuff {
		bits--
	}
	t <<= 8 - b2i(unstuff)

	t |= (val >> 8) & 0xFF
	unstuff = ((val >> 8) & 0xFF) == 0xFF
	if unstuff {
		bits--
	}
	t <<= 8 - b2i(unstuff)

	t |= (val >> 16) & 0xFF
	unstuff = ((val >> 16) & 0xFF) == 0xFF
	if unstuff {
		bits--
	}
	t <<= 8 - b2i(unstuff)

	t |= (val >> 24) & 0xFF
	m.unstuff = ((val >> 24) & 0xFF) == 0xFF

	m.tmp |= uint64(t) << uint(64-bits-m.bits)
	m.bits += bits
}

func b2i(b bool) uint {
	if b {
		return 1
	}
	return 0
}

// melDecode decodes MEL codewords into the run queue. Ported from OpenJPEG's
// ht_dec.c mel_decode.
func (d *HTDecoder) melDecode() {
	m := &d.mel
	if m.bits < 6 {
		d.melRead()
	}

	for m.bits >= 6 && m.numRuns < 8 {
		eval := melExp[m.k]
		run := 0
		if m.tmp&(1<<63) != 0 {
			// A one: a stretch of zero events not terminating in a one.
			run = (1 << uint(eval)) - 1
			if m.k+1 < 12 {
				m.k++
			} else {
				m.k = 12
			}
			m.tmp <<= 1
			m.bits--
			run <<= 1
		} else {
			// A zero: a stretch of zero events terminating with a one.
			run = int(m.tmp>>uint(63-eval)) & ((1 << uint(eval)) - 1)
			if m.k-1 > 0 {
				m.k--
			} else {
				m.k = 0
			}
			m.tmp <<= uint(eval + 1)
			m.bits -= eval + 1
			run = (run << 1) + 1
		}
		shift := uint(m.numRuns * 7)
		m.runs &= ^(uint64(0x3F) << shift)
		m.runs |= uint64(run) << shift
		m.numRuns++
	}
}

// melGetRun returns the next MEL run, decoding more of the segment if the
// queue is empty. Ported from OpenJPEG's ht_dec.c mel_get_run.
func (d *HTDecoder) melGetRun() int {
	m := &d.mel
	if m.numRuns == 0 {
		d.melDecode()
	}
	t := int(m.runs & 0x7F)
	m.runs >>= 7
	m.numRuns--
	return t
}
