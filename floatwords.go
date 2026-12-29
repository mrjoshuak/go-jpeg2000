package jpeg2000

import "github.com/mrjoshuak/go-jpeg2000/internal/codestream"

// Floating-point samples in a decode that is not exact.
//
// A float codestream stores each sample's bit pattern as a signed integer, a
// word, in an order the type 3 point transform makes that of the values. A
// whole lossless decode returns every word as it was. Any other returns words
// near them, and those can pass the largest finite value: the lowpass band of
// -65504, -65504, 65504 begins with -47615, where a half's words end at
// -32768. Kept to 16 bits that is the pattern of 0.749. From the largest
// finite word to the end of the width the patterns are infinities and NaNs,
// which a file of finite samples does not hold either.

// approximate reports whether a decode returns samples near the ones that
// were coded rather than those themselves. It is the one place that is
// decided. reduce is the resolution levels left out, and partial says that the
// decode did without something else the file describes; decoder.partial and
// ProgressiveDecoder.Reconstruct say what that is for each.
func approximate(h *codestream.Header, reduce int, partial bool) bool {
	return reduce > 0 || partial || !h.CodingStyle.IsReversible()
}

// partial reports whether the decode did without any of the coded data: layers
// the caller left out, packets that were not there or could not be placed, or
// coding passes the packets do not hold. It is known once the tiles are
// decoded.
func (d *decoder) partial(cfg *Config) bool {
	if d.fewerLayers(cfg) {
		return true
	}
	return d.leftOut || d.resyncs > 0 || d.truncatedBlocks > 0
}

// fewerLayers reports whether the caller asked for fewer quality layers than
// the file has. Every tile has as many: a file whose tiles differ in it is
// refused.
func (d *decoder) fewerLayers(cfg *Config) bool {
	return cfg != nil && cfg.QualityLayers > 0 && cfg.QualityLayers < d.header.CodingStyle.Layers()
}

// floatWords is the range of a float component's words. One outside lo to hi
// becomes the word of the largest finite value of its sign, minFinite or
// maxFinite. The words are in the order of the values, so that is the finite
// value nearest to it.
type floatWords struct {
	lo, hi, minFinite, maxFinite int64
}

// newFloatWords returns the range for words of a width. An exact decode keeps
// every word the width holds, the infinities and NaNs of the file among them,
// and an approximate one only the finite. A width that is no float's has no
// such patterns.
func newFloatWords(precision int, approx bool) floatWords {
	hi := int64(1)<<(precision-1) - 1
	finite := hi
	switch precision {
	case 16:
		finite = 0x7BFF // 65504
	case 32:
		finite = 0x7F7FFFFF // 3.4028235e38
	}
	w := floatWords{lo: -hi - 1, hi: hi, minFinite: -finite - 1, maxFinite: finite}
	if approx {
		w.lo, w.hi = w.minFinite, w.maxFinite
	}
	return w
}

// hold returns v, or the nearest finite word where v is outside the range.
func (w floatWords) hold(v int64) int64 {
	if v > w.hi {
		return w.maxFinite
	}
	if v < w.lo {
		return w.minFinite
	}
	return v
}

// holdFloatWords holds the words of every component with an NLT point
// transform to their range, after the color transform and before inverseNLT.
// One bit has a range too, -1 and 0: the progressive decoder returns samples of any
// width, and not only those of a float.
func holdFloatWords(h *codestream.Header, componentData [][]int32, approx bool) {
	for c := range componentData {
		precision, ok := h.NLTPrecision(c)
		if !ok || precision < 1 || precision > 32 {
			continue
		}
		w := newFloatWords(precision, approx)
		// Every word is tested, a pass without a branch: outside the range one
		// of the two differences is negative. Few planes have such a word.
		outside, lo, hi := int64(0), w.lo, w.hi
		for _, v := range componentData[c] {
			outside |= (int64(v) - lo) | (hi - int64(v))
		}
		if outside >= 0 {
			continue
		}
		for i, v := range componentData[c] {
			componentData[c][i] = int32(w.hold(int64(v)))
		}
	}
}
