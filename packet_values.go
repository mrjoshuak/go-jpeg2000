package jpeg2000

import (
	"math"
)

// The values a packet header gives for a code-block (ISO/IEC 15444-1 B.10.6 and
// B.10.7) are read here and nowhere else, each with its range. A header is the
// file's to write, and none of these codes ends at the end of its range: a value
// past it was cut to the word it was kept in, at each place that used it, and
// what followed was read from the wrong bit.
//
//	coding passes      1 to 164             Table B.4; the code gives no other
//	Lblock             3 and up, no limit   B.10.7.1
//	length             0 and up             B.10.7.1

// pastAnyData is a length no data has the bytes for.
const pastAnyData = math.MaxInt64 >> 8

// readNumPasses decodes the coding-pass count, per Table B.4.
func readNumPasses(r *pktReader) int {
	if r.readBit() == 0 {
		return 1
	}
	if r.readBit() == 0 {
		return 2
	}
	if v := r.readBits(2); v < 3 {
		return int(v) + 3
	}
	if v := r.readBits(5); v < 31 {
		return int(v) + 6
	}
	return int(r.readBits(7)) + 37
}

// growLblock reads by how much a packet raises a code-block's Lblock, a one bit
// for each, and returns what it is then. Any number is valid (B.10.7.1). It is as
// many bits as the file has written for it at the most, which is why it is held
// in 64 bits.
func (r *pktReader) growLblock(lblock int64) int64 {
	for r.readBit() == 1 {
		lblock++
	}
	return lblock
}

// readLength reads the length of one codeword segment of so many coding passes:
// Lblock + floor(log2 passes) bits (Equation B-19), however many those are. One
// the word does not hold is past any data there is, and is held there.
func (r *pktReader) readLength(lblock int64, passes int) int64 {
	v := int64(0)
	for n := lblock + int64(log2Floor(passes)); n > 0 && !r.overrun; n-- {
		v = min(v<<1|int64(r.readBit()), pastAnyData)
	}
	return v
}

// readContribution reads the length of what a packet has of a code-block:
// passes coding passes after seen earlier ones. In a Part 1 block they are one
// codeword segment. In an HT block each segment has a length of its own, and
// the sum is returned: a cleanup pass, with the placeholder passes before it,
// three for each bit-plane it passes over, and then the one or two refinement
// passes that follow it (ISO/IEC 15444-15, HT sets and their segments).
func (r *pktReader) readContribution(lblock int64, seen, passes int) int64 {
	if !r.ht {
		return r.readLength(lblock, passes)
	}
	sum := int64(0) // of at most 164 segments, each held to 55 bits
	for passes > 0 && !r.overrun {
		n := 1
		switch {
		case seen == 0:
			n = 3*((passes-1)/3) + 1
		case seen%3 == 1:
			n = min(2, passes)
		}
		sum += r.readLength(lblock, n)
		seen += n
		passes -= n
	}
	return sum
}
