package entropy

import "math/bits"

// DecodePlaced decodes a code-block and puts what its cleanup pass holds in
// its place among the bit-planes of its subband.
//
// planes is how many magnitude bit-planes the packet header leaves the
// block: the band's M_b (ISO/IEC 15444-1 Equation E-2) less the count the
// header gives of the planes skipped. For the first HT set of a block that
// count is S_blk: "S_blk = P + P0 + S_skip, where P is the number of
// zero-bit-planes recovered from the packet that contains the first
// contribution for the code-block" (ISO/IEC 15444-15 B.3).
//
// Where the pass sits, and what its magnitudes are worth, is in 7.6 of the
// same text: "The number of decoded magnitude bit-planes is found from
// N_b(x_n, y_n) = S_blk + 1 + z_n", and "for each i in the range 1 <= i <=
// S_blk + 1, the magnitude bit MSB_i(b, x_n, y_n) is given by
// mod(floor(mu_n / 2^(S_blk + 1 - i)), 2)". Those are Part 1's magnitude
// bits, and Part 1 gives the i-th of them the weight 2^(M_b - i) (Equation
// E-1). So the magnitude mu_n the cleanup pass decodes is worth mu_n *
// 2^(M_b - N_b), and M_b - N_b is planes - 1: nothing for a block coded down
// to its lowest bit-plane, and one bit-plane for each that the encoder left
// out below the pass, as one working to a rate does.
//
// A coefficient whose low planes were not decoded lies in an interval, and
// Part 1 reconstructs it inside the interval: "(q_b(u,v) + r 2^(M_b -
// N_b(u,v)))" for a positive one, the reversible case likewise when N_b is
// less than M_b (E.1.1.2 and E.1.2.2, Equations E-6 and E-8), with r
// "arbitrarily chosen by the decoder" and "a common value is r = 1/2". This
// decoder takes the midpoint, as it does for a Part 1 block cut short
// (T1.DecodePasses). So a nonzero coefficient comes back as mu * 2^(planes -
// 1) + 2^(planes - 2), signed, and truncated marks it as holding its half
// already, so that dequantization adds none. With one plane the coefficients
// are decodeSegments's and truncated is nil.
//
// OpenJPEG and OpenJPH return the same values: on files of OpenJPH's with
// every exponent of the QCD raised by one, two and three, which raises every
// M_b and changes nothing else, their decodes are this decoder's. That is a
// check on this reading and not a second and third reading of the text: the
// HT block decoders of both, and of Grok, carry one notice (Aous Naman,
// Kakadu Software, The University of New South Wales), and in them the
// sample is stored as (v_n + 2) << (p - 1), p being planes, which is the
// value above in units of a half.
//
// Before this the count was not read at all: the coefficients were
// taken as they came, the block was decoded as if coded to its last bit, and
// later such a block was refused.
//
// skipped is S_blk itself, which bounds the exponents the pass can have.
//
// need is the number of magnitude bit-planes the largest coefficient takes once
// placed. An int32 holds 31. Of a block that needs more, coeffs are not its
// coefficients, and the caller has to refuse it. They used to be held at the
// largest value, or to wrap, with nothing said (defect 153).
//
// damage is why data is not a block an encoder writes, or nil. The coefficients
// of such a block are all zero, which the caller has to tell from a block that
// holds zeros.
func (d *HTDecoder) DecodePlaced(data []byte, planes, skipped int) (coeffs []int32, truncated []bool, need int, damage error) {
	coeffs = d.decodeSegments(data, len(data), skipped)
	if planes <= 1 {
		return coeffs, nil, d.planesNeeded(1), d.damage
	}
	if need = d.planesNeeded(planes); need > 31 {
		return coeffs, nil, need, nil
	}
	shift := uint(planes - 1)
	truncated = make([]bool, len(coeffs))
	for i, v := range coeffs {
		if v == 0 {
			continue
		}
		coeffs[i] = int32(placeHT(int64(v), shift))
		truncated[i] = true
	}
	return coeffs, truncated, need, d.damage
}

// DecodePlaced64 is DecodePlaced for a code-block whose coefficients need
// more than 32 bits. Those are reversible, where dequantization adds no half
// step to leave out, so there is nothing to mark. An int64 holds a need of 63.
func (d *HTDecoder) DecodePlaced64(data []byte, planes, skipped int) (coeffs []int64, need int, damage error) {
	coeffs = d.decodeWide(data, skipped)
	if planes <= 1 {
		return coeffs, d.planesNeeded(1), d.damage
	}
	if need = d.planesNeeded(planes); need > 63 {
		return coeffs, need, nil
	}
	shift := uint(planes - 1)
	for i, v := range coeffs {
		if v != 0 {
			coeffs[i] = placeHT(v, shift)
		}
	}
	return coeffs, need, d.damage
}

// planesNeeded is how many magnitude bit-planes the largest coefficient of the
// block just decoded takes, with planes left to the block: 0 where all are zero.
func (d *HTDecoder) planesNeeded(planes int) int {
	if d.magnitudes == 0 {
		return 0
	}
	return bits.Len64(d.magnitudes) + planes - 1
}

// placeHT moves a nonzero coefficient up by shift bit-planes, shift being at
// least one, and sets the half of what was left out below it. The caller has
// seen that the result fits.
func placeHT(v int64, shift uint) int64 {
	half := int64(1) << (shift - 1)
	if v < 0 {
		return -(-v<<shift + half)
	}
	return v<<shift + half
}
