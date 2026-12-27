package codestream

// ISO/IEC 8859-15, the character set of a COM marker segment with Rcom 1
// (ISO/IEC 15444-1 Table A.44). It is ISO/IEC 8859-1, whose codes are the
// first 256 of Unicode, with eight codes given to other characters.
var latin9 = map[byte]rune{
	0xA4: '€', 0xA6: 'Š', 0xA8: 'š', 0xB4: 'Ž', 0xB8: 'ž', 0xBC: 'Œ', 0xBD: 'œ', 0xBE: 'Ÿ',
}

// DecodeLatin9 returns ISO/IEC 8859-15 text as UTF-8.
func DecodeLatin9(b []byte) string {
	out := make([]rune, len(b))
	for i, c := range b {
		out[i] = rune(c)
		if r, ok := latin9[c]; ok {
			out[i] = r
		}
	}
	return string(out)
}

// EncodeLatin9 returns UTF-8 text as ISO/IEC 8859-15, and false if it has a
// character that set does not.
func EncodeLatin9(s string) ([]byte, bool) {
	out := make([]byte, 0, len(s))
next:
	for _, r := range s {
		for c, moved := range latin9 {
			if r == moved {
				out = append(out, c)
				continue next
			}
		}
		if r > 0xFF || latin9[byte(r)] != 0 {
			return nil, false
		}
		out = append(out, byte(r))
	}
	return out, true
}
