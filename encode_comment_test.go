package jpeg2000

import (
	"bytes"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestCommentIsStoredUnderATrueLabel holds the COM marker segment to ISO/IEC
// 15444-1 Table A.44, where Rcom 1 is ISO/IEC 8859-15 text and 0 is binary
// data, and DecodeMetadata to returning the text it was given.
func TestCommentIsStoredUnderATrueLabel(t *testing.T) {
	for _, c := range []struct {
		name, text string
		rcom       byte
		want       []byte
	}{
		{"ASCII", "plain\ttext\n", 1, []byte("plain\ttext\n")},
		{"accents", "é ÿ", 1, []byte{0xE9, ' ', 0xFF}},
		{"the eight codes of 8859-15", "€ŠšŽžŒœŸ", 1, []byte{0xA4, 0xA6, 0xA8, 0xB4, 0xB8, 0xBC, 0xBD, 0xBE}},
		{"what looks like UTF-8", "Ã©", 1, []byte{0xC3, 0xA9}},
		{"the character 0xA4 is in 8859-1", "¤", 0, []byte("¤")},
		{"Japanese", "日本 é", 0, []byte("日本 é")},
		{"Cyrillic", "Привет", 0, []byte("Привет")},
		{"the most in 8859-15", strings.Repeat("é", 65531), 1, bytes.Repeat([]byte{0xE9}, 65531)},
		{"the most in UTF-8", strings.Repeat("日", 21843), 0, []byte(strings.Repeat("日", 21843))},
	} {
		t.Run(c.name, func(t *testing.T) {
			var w bytes.Buffer
			if err := Encode(&w, optionNoise(8, 8), &Options{Lossless: true, Comment: c.text}); err != nil {
				t.Fatal(err)
			}
			seg := mainHeaderSegment(t, w.Bytes(), 0xFF64)
			if seg[0] != 0 || seg[1] != c.rcom || !bytes.Equal(seg[2:], c.want) {
				t.Errorf("Rcom %d and %d bytes, want Rcom %d and the %d bytes of the text", seg[1], len(seg)-2, c.rcom, len(c.want))
			}
			m, err := DecodeMetadata(bytes.NewReader(w.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			if m.Comment != c.text {
				t.Errorf("DecodeMetadata returns another text (%d bytes, want %d)", len(m.Comment), len(c.text))
			}
		})
	}
	requireOptionRefusals(t, []optionRefusal{
		{"one character too long in 8859-15", "Comment takes 65532 bytes", func(o *Options) { o.Comment = strings.Repeat("é", 65532) }},
		{"one character too long in UTF-8", "Comment takes 65532 bytes", func(o *Options) { o.Comment = strings.Repeat("日", 21844) }},
		{"not UTF-8", "Comment is not valid UTF-8", func(o *Options) { o.Comment = "\xE9" }},
	})
}

// TestACommentOfNoTextIsAComment holds defect 224 through DecodeMetadata: a COM
// marker segment of no bytes counts as the last text or the first binary one.
// Each file is read by every decode as it is without the segments.
func TestACommentOfNoTextIsAComment(t *testing.T) {
	const binary, text = 0, 1
	com := func(kind byte, s string) []byte { return segment(codestream.COM, append([]byte{0, kind}, s...)...) }
	for _, name := range []string{extGray, extHT} {
		base := oracleFile(t, name)
		pos, n := mainSegment(t, base, codestream.COM)
		base = splice(base, pos, n, nil)
		want := planes(t, base)
		for _, c := range []struct {
			first, second []byte
			want          string
		}{
			{com(text, ""), com(binary, "bin"), ""},
			{com(binary, ""), com(binary, "second"), ""},
			{com(text, "t"), com(binary, "bin"), "t"},
			{com(binary, "first"), com(binary, "second"), "first"},
			{com(binary, "bin"), com(text, ""), ""},
			{com(binary, ""), com(text, "t"), "t"},
		} {
			cs := inMainHeader(t, inMainHeader(t, base, c.first), c.second)
			m, err := DecodeMetadata(bytes.NewReader(cs))
			if err != nil {
				t.Fatal(err)
			}
			if m.Comment != c.want {
				t.Errorf("%s, COM % x then % x: comment %q, want %q", name, c.first, c.second, m.Comment, c.want)
			}
			requireSame(t, name, planes(t, cs), want)
			if _, err := Decode(bytes.NewReader(cs)); err != nil {
				t.Errorf("%s: Decode: %v", name, err)
			}
		}
	}
}
