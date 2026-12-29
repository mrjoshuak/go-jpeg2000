package jpeg2000

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// What the comments of ProgressiveDecoder, Reconstruct and FloatImage say of the
// files the readers disagree on (record 228).

// TestTheProgressiveDecoderRefusesWhatItSaysItDoes runs every codestream in
// testdata through DecodeFloat and through the progressive decoder. One that
// either refuses as unsupported and the other reads has to be of a kind that the
// comment of ProgressiveDecoder names, and each kind it names has to be there, but
// for the precincts, which TestPacketsWithNoAddressAreRefusedByName has. The
// comment said that everything the full decoder refuses is refused, and
// did not say which decode it meant.
func TestTheProgressiveDecoderRefusesWhatItSaysItDoes(t *testing.T) {
	source, err := os.ReadFile("progressive.go")
	if err != nil {
		t.Fatal(err)
	}
	// A checkout that converts line endings, which CI's Windows rows have, ends
	// each line of the source with a carriage return as well.
	source = bytes.ReplaceAll(source, []byte("\r\n"), []byte("\n"))
	comment, _, found := strings.Cut(string(source), "\ntype ProgressiveDecoder struct {")
	if at := strings.LastIndex(comment, "\n\n"); found && at >= 0 {
		comment = strings.Join(strings.Fields(strings.ReplaceAll(comment[at:], "\n//", " ")), " ")
	}

	kinds := []struct {
		named string // in the comment
		reads bool   // the progressive decoder reads it, and DecodeFloat refuses it
		err   string // of the one that refuses it
		shows string // a file of the kind, which every run reads
		files int
	}{
		{named: "an NLT of type 3 over signed samples of up to 24 bits that are not of 16", reads: true, err: "jpeg2000: NLT type 3 over ", shows: "float7x3-depth24.j2c"},
		{named: "- subsampled components", err: "subsampled components in the progressive decoder", shows: "area-sub.j2k"},
		{named: "- coefficients wider than 32 bits", err: "coefficients wider than 32 bits in the progressive decoder", shows: "float24x16.j2c"},
		{named: "more than 256 components", err: "addressing the packets of more than 256 components", shows: "components300.j2k"},
		{named: "- samples deeper than 24 bits under an NLT", err: "returning integer samples deeper than 24 bits as float32", shows: "float24x16-lossy.j2c"},
	}
	for _, k := range kinds {
		if !strings.Contains(comment, k.named) {
			t.Errorf("the comment of ProgressiveDecoder does not say %q", k.named)
		}
	}

	both, tried := 0, 0
	shows := map[string]bool{}
	for _, k := range kinds {
		shows[k.shows] = true
	}
	compare := func(name string, cs []byte) {
		t.Helper()
		_, floatErr := DecodeFloat(bytes.NewReader(cs))
		progressiveErr := progressiveAll(cs)
		if floatErr == nil && progressiveErr == nil {
			both++
		}
		refusal, reads := progressiveErr, false
		if progressiveErr == nil {
			refusal, reads = floatErr, true
		}
		if (floatErr == nil) == (progressiveErr == nil) || !errors.Is(refusal, ErrUnsupportedFeature) {
			return
		}
		for i := range kinds {
			if kinds[i].reads == reads && strings.Contains(refusal.Error(), kinds[i].err) {
				kinds[i].files++
				return
			}
		}
		t.Errorf("%s: DecodeFloat says %v and the progressive decoder %v, which the comment of ProgressiveDecoder does not name", name, floatErr, progressiveErr)
	}
	err = filepath.WalkDir("testdata", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if tried++; underRaceDetector && tried%3 != 1 && !shows[d.Name()] {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if at := bytes.Index(data, []byte{0xFF, 0x4F, 0xFF, 0x51}); at >= 0 { // SOC and SIZ
			compare(path, data[at:])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if both < 80 && !underRaceDetector {
		t.Errorf("both read %d files, want 80 or more", both)
	}
	for _, k := range kinds {
		if k.files == 0 {
			t.Errorf("no file of testdata shows %q", k.named)
		}
	}

	// Each width an NLT can be over: both read 16 bits, the progressive decoder alone
	// every other up to 24, and DecodeFloat alone 32. The integers are those of
	// the file without the segment.
	for bits := 1; bits <= 38; bits++ {
		band := make([]int32, 16)
		for i := range band {
			band[i] = int32(i-8) << 27 >> uint(32-min(bits, 32)) // each in range
		}
		s := rangeSpec{prec: bits, signed: true, guard: 2, bands: [][][]int32{{band}}}
		plain := s.codestream(nil)
		cs := inMainHeader(t, plain, segment(codestream.NLT, 0xFF, 0xFF, 0x80|byte(bits-1), 3))
		compare(fmt.Sprintf("an NLT over %d bits", bits), cs)
		_, floatErr := DecodeFloat(bytes.NewReader(cs))
		if (floatErr == nil) != (bits == 16 || bits == 32) {
			t.Errorf("an NLT over %d bits: DecodeFloat: %v", bits, floatErr)
		}
		progressiveErr := progressiveAll(cs)
		if (progressiveErr == nil) != (bits <= 24) {
			t.Errorf("an NLT over %d bits: the progressive decoder: %v", bits, progressiveErr)
		}
		if bits > 24 {
			continue
		}
		packets, err := ExtractPackets(cs)
		if err != nil {
			t.Fatal(err)
		}
		got, err := feedInto(t, cs, packets).Reconstruct()
		if err != nil {
			t.Fatal(err)
		}
		want, err := DecodeFloat(bytes.NewReader(plain))
		if err != nil {
			t.Fatal(err)
		}
		if !sameImage(got, want) || got.BitDepth != bits || !got.Signed {
			t.Errorf("an NLT over %d bits: the progressive decoder's image of %d bits, signed %v, is not of the integers coded", bits, got.BitDepth, got.Signed)
		}
	}

	// Decode refuses signed samples and two components, which this returns.
	for name, cs := range map[string][]byte{"signed": readFixture(t, "int16", "opj_s12.j2k"), "two components": twoComponents(t)} {
		if _, err := Decode(bytes.NewReader(cs)); !errors.Is(err, ErrUnsupportedFeature) {
			t.Errorf("%s: Decode: %v, want ErrUnsupportedFeature", name, err)
		}
		if err := progressiveAll(cs); err != nil {
			t.Errorf("%s: the progressive decoder: %v", name, err)
		}
	}
}

// twoComponents is a codestream of two components of 8 bits.
func twoComponents(t *testing.T) []byte {
	t.Helper()
	s := baseHeader(9, 7)
	s.comps = 2
	return s.codestream()
}

// TestReconstructRefusesAnHTBlockWhateverTheDefault holds what Reconstruct,
// Tolerant and SetDefaultTolerance say of an HT code-block that is damaged, and of
// one whose coefficients need more bit-planes than are held: under a tolerant
// default a decode leaves the block out and lists it, and Reconstruct refuses it
// as a strict decode does, where a short packet is what it leaves out.
func TestReconstructRefusesAnHTBlockWhateverTheDefault(t *testing.T) {
	t.Cleanup(func() { SetDefaultTolerance(Strict) })
	var b bytes.Buffer
	if err := Encode(&b, optionNoise(32, 32), &Options{Format: FormatJ2K, HighThroughput: true, Lossless: true, NumResolutions: 1}); err != nil {
		t.Fatal(err)
	}
	whole := append([]byte(nil), b.Bytes()...)
	damaged := append([]byte(nil), whole...)
	damaged[len(damaged)-3] = 0 // the last byte of the block: the high bits of Scup
	b.Reset()
	if err := Encode(&b, optionNoise(32, 32), &Options{Format: FormatJ2K, HighThroughput: true, Quality: 90, NumResolutions: 1}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		cs   []byte
		kind error
		want string
	}{
		{"damaged", damaged, ErrTruncated, "an HT code-block is damaged"},
		{"past the word", withEveryExponent(t, b.Bytes(), 7, 31), ErrUnsupportedFeature, "an HT code-block whose coefficients need"},
	} {
		for _, tol := range []Tolerance{Strict, Tolerant} {
			SetDefaultTolerance(tol)
			err := progressiveAll(c.cs)
			if !errors.Is(err, c.kind) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s, default %d: Reconstruct: %v, want one that says %q", c.name, tol, err, c.want)
			}
			var r Report
			_, err = DecodeFloatConfig(bytes.NewReader(c.cs), &Config{Report: &r})
			if tol == Strict {
				if !errors.Is(err, c.kind) {
					t.Errorf("%s: a strict DecodeFloat: %v", c.name, err)
				}
				continue
			}
			if err != nil || len(r.Tolerated) != 1 || !errors.Is(r.Tolerated[0], c.kind) {
				t.Errorf("%s: a tolerant DecodeFloat: %v, with %v in its report; want the image and the one block", c.name, err, r.Tolerated)
			}
		}
	}

	// A short packet, under each default.
	packets, err := ExtractPackets(whole)
	if err != nil {
		t.Fatal(err)
	}
	last := &packets[len(packets)-1]
	last.Data = last.Data[:len(last.Data)-1]
	for _, tol := range []Tolerance{Strict, Tolerant} {
		SetDefaultTolerance(tol)
		if _, err := feedInto(t, whole, packets).Reconstruct(); (err == nil) != (tol == Tolerant) {
			t.Errorf("a short packet, default %d: Reconstruct: %v", tol, err)
		}
	}
}

// TestFloatImageOfAnNLTOnSomeComponents holds what FloatImage says of an image
// whose NLT is of its second component alone: 32 and true, that component
// floats and the others the integers coded.
func TestFloatImageOfAnNLTOnSomeComponents(t *testing.T) {
	cs := oracleFile(t, "float9x6-nlt-on-1.j2c")
	h := parseHeader(t, cs)
	if h.HasNLT(0) || !h.HasNLT(1) || h.HasNLT(2) {
		t.Fatalf("the NLT is of components %v, %v and %v, want the second alone", h.HasNLT(0), h.HasNLT(1), h.HasNLT(2))
	}
	got, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		t.Fatal(err)
	}
	packets, err := ExtractPackets(cs)
	if err != nil {
		t.Fatal(err)
	}
	integers, err := feedInto(t, cs, packets).Reconstruct()
	if err != nil {
		t.Fatal(err)
	}
	if got.Width != 9 || got.Height != 6 || got.BitDepth != 32 || !got.Signed {
		t.Errorf("DecodeFloat: %dx%d of %d bits, signed %v; want 9x6 of 32, true", got.Width, got.Height, got.BitDepth, got.Signed)
	}
	if integers.BitDepth != 16 || !integers.Signed {
		t.Errorf("the progressive decoder: %d bits, signed %v; want 16, true", integers.BitDepth, integers.Signed)
	}
	for c := range got.Components {
		for i, v := range got.Components[c] {
			// A PFM has its rows from the bottom up.
			x, y := i%9, 5-i/9
			source := float32((x*3+y*5+c*7)%11-5) / 4
			// ojph_compress -bit_depth 16 keeps the first 16 bits of the
			// binary32 word. The integer coded is that, with the other bits of
			// one whose sign is set inverted.
			kept := uint16(math.Float32bits(source) >> 16)
			word := int16(kept)
			if word < 0 {
				word ^= math.MaxInt16
			}
			want := float32(word)
			if integers.Components[c][i] != want {
				t.Errorf("component %d, sample %d: the progressive decoder has %v, want %v", c, i, integers.Components[c][i], want)
			}
			if c == 1 {
				want = halfToFloat32(kept) // a 16-bit float is a binary16 here
			}
			if v != want {
				t.Errorf("component %d, sample %d: DecodeFloat has %v, want %v", c, i, v, want)
			}
		}
	}
}
