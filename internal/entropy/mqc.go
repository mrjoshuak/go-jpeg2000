// Package entropy implements entropy coding for JPEG 2000.
//
// This includes:
// - MQ coder (arithmetic entropy coder)
// - Context modeling for EBCOT
// - Raw (bypass) mode
package entropy

// mqState represents a state in the MQ coder state machine.
// This follows OpenJPEG's implementation with 94 states (47 * 2),
// where even indices have MPS=0 and odd indices have MPS=1.
type mqState struct {
	Qe   uint32 // Probability estimate (fixed-point, qeval)
	NMPS uint8  // Next state index if MPS occurs
	NLPS uint8  // Next state index if LPS occurs
}

// MQ coder state table from OpenJPEG (94 states = 47 * 2)
// Even indices have MPS=0, odd indices have MPS=1
//
// Against ISO/IEC 15444-1 Table C.2, which gives each of its 47 states once:
// row 2k here is state k with a more probable symbol of 0 and row 2k+1 the
// same state with 1, and NMPS and NLPS are row indices. So the table has no
// MPS column and no SWITCH column. The symbol is the low bit of the row's
// index, which is where the coder takes it from, and a switch is an NLPS that
// leads to a row of the other parity: rows 0, 1, 12, 13, 28 and 29, which are
// states 0, 6 and 14.
var mqStates = []mqState{
	{0x5601, 2, 3},   // 0
	{0x5601, 3, 2},   // 1
	{0x3401, 4, 12},  // 2
	{0x3401, 5, 13},  // 3
	{0x1801, 6, 18},  // 4
	{0x1801, 7, 19},  // 5
	{0x0AC1, 8, 24},  // 6
	{0x0AC1, 9, 25},  // 7
	{0x0521, 10, 58}, // 8
	{0x0521, 11, 59}, // 9
	{0x0221, 76, 66}, // 10
	{0x0221, 77, 67}, // 11
	{0x5601, 14, 13}, // 12
	{0x5601, 15, 12}, // 13
	{0x5401, 16, 28}, // 14
	{0x5401, 17, 29}, // 15
	{0x4801, 18, 28}, // 16
	{0x4801, 19, 29}, // 17
	{0x3801, 20, 28}, // 18
	{0x3801, 21, 29}, // 19
	{0x3001, 22, 34}, // 20
	{0x3001, 23, 35}, // 21
	{0x2401, 24, 36}, // 22
	{0x2401, 25, 37}, // 23
	{0x1C01, 26, 40}, // 24
	{0x1C01, 27, 41}, // 25
	{0x1601, 58, 42}, // 26
	{0x1601, 59, 43}, // 27
	{0x5601, 30, 29}, // 28
	{0x5601, 31, 28}, // 29
	{0x5401, 32, 28}, // 30
	{0x5401, 33, 29}, // 31
	{0x5101, 34, 30}, // 32
	{0x5101, 35, 31}, // 33
	{0x4801, 36, 32}, // 34
	{0x4801, 37, 33}, // 35
	{0x3801, 38, 34}, // 36
	{0x3801, 39, 35}, // 37
	{0x3401, 40, 36}, // 38
	{0x3401, 41, 37}, // 39
	{0x3001, 42, 38}, // 40
	{0x3001, 43, 39}, // 41
	{0x2801, 44, 38}, // 42
	{0x2801, 45, 39}, // 43
	{0x2401, 46, 40}, // 44
	{0x2401, 47, 41}, // 45
	{0x2201, 48, 42}, // 46
	{0x2201, 49, 43}, // 47
	{0x1C01, 50, 44}, // 48
	{0x1C01, 51, 45}, // 49
	{0x1801, 52, 46}, // 50
	{0x1801, 53, 47}, // 51
	{0x1601, 54, 48}, // 52
	{0x1601, 55, 49}, // 53
	{0x1401, 56, 50}, // 54
	{0x1401, 57, 51}, // 55
	{0x1201, 58, 52}, // 56
	{0x1201, 59, 53}, // 57
	{0x1101, 60, 54}, // 58
	{0x1101, 61, 55}, // 59
	{0x0AC1, 62, 56}, // 60
	{0x0AC1, 63, 57}, // 61
	{0x09C1, 64, 58}, // 62
	{0x09C1, 65, 59}, // 63
	{0x08A1, 66, 60}, // 64
	{0x08A1, 67, 61}, // 65
	{0x0521, 68, 62}, // 66
	{0x0521, 69, 63}, // 67
	{0x0441, 70, 64}, // 68
	{0x0441, 71, 65}, // 69
	{0x02A1, 72, 66}, // 70
	{0x02A1, 73, 67}, // 71
	{0x0221, 74, 68}, // 72
	{0x0221, 75, 69}, // 73
	{0x0141, 76, 70}, // 74
	{0x0141, 77, 71}, // 75
	{0x0111, 78, 72}, // 76
	{0x0111, 79, 73}, // 77
	{0x0085, 80, 74}, // 78
	{0x0085, 81, 75}, // 79
	{0x0049, 82, 76}, // 80
	{0x0049, 83, 77}, // 81
	{0x0025, 84, 78}, // 82
	{0x0025, 85, 79}, // 83
	{0x0015, 86, 80}, // 84
	{0x0015, 87, 81}, // 85
	{0x0009, 88, 82}, // 86
	{0x0009, 89, 83}, // 87
	{0x0005, 90, 84}, // 88
	{0x0005, 91, 85}, // 89
	{0x0001, 90, 86}, // 90
	{0x0001, 91, 87}, // 91
	{0x5601, 92, 92}, // 92 - Uniform context (MPS=0)
	{0x5601, 93, 93}, // 93 - Uniform context (MPS=1)
}

// Flat arrays for faster access (cache-friendly)
// These are indexed directly by state number without struct field access.
var (
	mqQe   [94]uint32 // Probability estimates
	mqNMPS [94]uint8  // Next state for MPS
	mqNLPS [94]uint8  // Next state for LPS
)

func init() {
	for i, s := range mqStates {
		mqQe[i] = s.Qe
		mqNMPS[i] = s.NMPS
		mqNLPS[i] = s.NLPS
	}
}

// Context indices for EBCOT coding passes.
const (
	// Zero coding contexts (9 contexts based on neighbors)
	CtxZC0 = iota // LL band
	CtxZC1
	CtxZC2
	CtxZC3
	CtxZC4
	CtxZC5
	CtxZC6
	CtxZC7
	CtxZC8

	// Sign coding contexts (5 contexts)
	CtxSC0
	CtxSC1
	CtxSC2
	CtxSC3
	CtxSC4

	// Magnitude refinement contexts (3 contexts)
	CtxMag0
	CtxMag1
	CtxMag2

	// Run-length context
	CtxRL

	// Uniform context
	CtxUni

	NumContexts // Total number of contexts
)

// resetContexts restores the Table D.7 initial states: every context starts at
// state index 0 (MPS=0) except the uniform context (state 46), the run-length
// context (state 3) and zero-coding context 0 (state 4). The 94-entry table
// above holds each state twice (even = MPS 0, odd = MPS 1), so state index i
// with MPS 0 is entry 2*i.
//
// Omitting the run-length and zero-coding seeds desynchronises the arithmetic
// coder on the very first decision of a conforming code-block.
func resetContexts(c *[NumContexts]uint8) {
	for i := range c {
		c[i] = 0
	}
	c[CtxUni] = 2 * 46
	c[CtxRL] = 2 * 3
	c[CtxZC0] = 2 * 4
}

// MQDecoder implements the MQ arithmetic decoder.
type MQDecoder struct {
	// Code register
	C uint32
	// Interval size
	A uint32
	// Bit counter
	CT uint32
	// Input buffer position
	bp int
	// Input data
	data []byte
	// Context states - each context holds an index into mqStates
	contexts [NumContexts]uint8
}

// NewMQDecoder creates a new MQ decoder.
func NewMQDecoder(data []byte) *MQDecoder {
	d := &MQDecoder{
		A:    0x8000,
		C:    0,
		CT:   0,
		data: data,
		bp:   -1,
	}
	resetContexts(&d.contexts)

	// Initialize C register (INITDEC procedure)
	// C.3.5 Initialization of the decoder
	if len(data) == 0 {
		d.C = 0xFF << 16
	} else {
		d.bp = 0
		d.C = uint32(data[0]) << 16
	}
	d.byteIn()
	d.C <<= 7
	d.CT -= 7
	d.A = 0x8000

	return d
}

// byteIn reads a byte with bit stuffing handling.
func (d *MQDecoder) byteIn() {
	if d.bp < 0 {
		d.bp = 0
	}

	// Check if we're past the end
	if d.bp >= len(d.data) {
		d.C += 0xFF00
		d.CT = 8
		return
	}

	// Get next byte
	var nextByte byte
	if d.bp+1 < len(d.data) {
		nextByte = d.data[d.bp+1]
	} else {
		nextByte = 0xFF
	}

	if d.data[d.bp] == 0xFF {
		if nextByte > 0x8F {
			// Marker - don't advance
			d.C += 0xFF00
			d.CT = 8
		} else {
			d.bp++
			d.C += uint32(nextByte) << 9
			d.CT = 7
		}
	} else {
		d.bp++
		d.C += uint32(nextByte) << 8
		d.CT = 8
	}
}

// Decode decodes a binary decision for the given context.
// Optimized: uses flat arrays and inlines exchange handling.
func (d *MQDecoder) Decode(ctx int) int {
	stateIdx := d.contexts[ctx]
	qe := mqQe[stateIdx]
	mps := int(stateIdx & 1)

	d.A -= qe

	if (d.C >> 16) < qe {
		// Upper (LPS) sub-interval
		var decision int
		if d.A < qe {
			// Conditional exchange: actually MPS
			d.A = qe
			decision = mps
			d.contexts[ctx] = mqNMPS[stateIdx]
		} else {
			// LPS
			d.A = qe
			decision = 1 - mps
			d.contexts[ctx] = mqNLPS[stateIdx]
		}
		d.renormDec()
		return decision
	}

	// Lower (MPS) sub-interval
	d.C -= qe << 16
	if (d.A & 0x8000) == 0 {
		var decision int
		if d.A < qe {
			// Conditional exchange: actually LPS
			decision = 1 - mps
			d.contexts[ctx] = mqNLPS[stateIdx]
		} else {
			// MPS
			decision = mps
			d.contexts[ctx] = mqNMPS[stateIdx]
		}
		d.renormDec()
		return decision
	}
	return mps
}

// renormDec performs decoder interval renormalization.
func (d *MQDecoder) renormDec() {
	for (d.A & 0x8000) == 0 {
		if d.CT == 0 {
			d.byteIn()
		}
		d.A <<= 1
		d.C <<= 1
		d.CT--
	}
}

// ResetAllContexts resets all contexts to their initial states.
func (d *MQDecoder) ResetAllContexts() {
	resetContexts(&d.contexts)
}

// RawDecoder implements raw (bypass) mode decoding.
type RawDecoder struct {
	data []byte
	pos  int
	c    byte
	ct   int
}

// NewRawDecoder creates a new raw decoder.
func NewRawDecoder(data []byte) *RawDecoder {
	return &RawDecoder{
		data: data,
		pos:  0,
		c:    0,
		ct:   0,
	}
}

// DecodeBit decodes a single bit in raw mode.
func (r *RawDecoder) DecodeBit() int {
	if r.ct == 0 {
		if r.c == 0xFF {
			if r.pos < len(r.data) && r.data[r.pos] > 0x8F {
				r.c = 0xFF
				r.ct = 8
			} else if r.pos < len(r.data) {
				r.c = r.data[r.pos]
				r.pos++
				r.ct = 7
			} else {
				r.c = 0xFF
				r.ct = 8
			}
		} else {
			if r.pos < len(r.data) {
				r.c = r.data[r.pos]
				r.pos++
				r.ct = 8
			} else {
				r.c = 0xFF
				r.ct = 8
			}
		}
	}
	r.ct--
	return int((r.c >> r.ct) & 1)
}

// RawEncoder implements raw (bypass) mode encoding.
type RawEncoder struct {
	buf []byte
	c   uint32
	ct  int
}

// NewRawEncoder creates a new raw encoder.
func NewRawEncoder() *RawEncoder {
	return &RawEncoder{
		buf: make([]byte, 0, 64),
		c:   0,
		ct:  8,
	}
}

// EncodeBit encodes a single bit in raw mode.
func (r *RawEncoder) EncodeBit(bit int) {
	r.ct--
	r.c = r.c + (uint32(bit&1) << r.ct)
	if r.ct == 0 {
		r.buf = append(r.buf, byte(r.c))
		r.ct = 8
		if byte(r.c) == 0xFF {
			r.ct = 7
		}
		r.c = 0
	}
}

// Flush flushes remaining bits and returns the data.
func (r *RawEncoder) Flush() []byte {
	if r.ct < 8 {
		r.buf = append(r.buf, byte(r.c))
	}
	return r.buf
}
