package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"math"
	"reflect"
	"strings"
	"testing"
)

// statedLength returns a JP2 file whose first box of the given type states n
// for its length, in the eight-byte form (T.800 I.4) if long says so. What
// follows the box's header is as it was.
func statedLength(t *testing.T, file []byte, typ string, n uint64, long bool) []byte {
	t.Helper()
	at := bytes.Index(file, []byte(typ)) - 4
	if at < 0 || binary.BigEndian.Uint32(file[at:]) == 1 {
		t.Fatalf("no %q box with a length of four bytes", typ)
	}
	out := append([]byte(nil), file[:at]...)
	if !long {
		if n > math.MaxUint32 {
			t.Fatalf("%d does not fit LBox", n)
		}
		out = append(binary.BigEndian.AppendUint32(out, uint32(n)), typ...)
	} else {
		out = binary.BigEndian.AppendUint64(append(append(out, 0, 0, 0, 1), typ...), n)
	}
	return append(out, file[at+8:]...)
}

// longCodestreamBoxes are lengths a codestream box may state, with more than
// 2^30 bytes of contents.
var longCodestreamBoxes = []struct {
	n    uint64
	long bool
}{
	{1<<30 + 9, false}, {1<<32 - 1, false}, {1<<30 + 17, true}, {1<<32 + 17, true}, {1 << 63, true}, {math.MaxUint64, true},
}

// pastInt says whether a box has more contents than an int of this target counts.
func pastInt(n uint64, long bool) bool {
	header := uint64(8)
	if long {
		header = 16
	}
	return math.MaxInt < math.MaxInt64 && n-header > math.MaxInt
}

// TestACodestreamBoxOfAnyLengthIsRead holds defect 203. A codestream box of
// more than 2^30 bytes was refused by every full decode, and the same codestream
// was read raw and in a box that runs to the end of the file; opj_decompress
// 2.5.4 reads it in each. No test here can hold such a file, so the box states
// the length and the file ends behind a small codestream. That is a file cut
// short, by name, and a tolerant decode returns what the codestream holds: the
// samples of the unedited file, from every decode, whole, reduced and in an
// area. Where an int is 32 bits a length past it is refused by name.
func TestACodestreamBoxOfAnyLengthIsRead(t *testing.T) {
	area := image.Rect(0, 0, 8, 8)
	ran := map[string]bool{}
	for _, f := range areaFiles(t) {
		file := f.cs
		if !bytes.HasPrefix(file, jp2Signature) {
			if parseHeader(t, file).NumComponents != 1 {
				continue // jp2hBox describes one component
			}
			file = jp2File(ftypBox("jp2 ", "jp2 "), jp2hBox(t, file), jp2Child{"jp2c", file})
		}
		for _, e := range f.entries {
			ran[e.name] = true
			for _, c := range longCodestreamBoxes {
				edited := statedLength(t, file, "jp2c", c.n, c.long)
				for _, cfg := range []Config{{}, {ReduceResolution: 1}, {DecodeArea: &area}} {
					what := fmt.Sprintf("%s, a codestream box of %d bytes, %s, reduction %d, area %v", f.name, c.n, e.name, cfg.ReduceResolution, cfg.DecodeArea)
					want, err := e.decode(file, &cfg)
					if err != nil {
						t.Fatalf("%s, unedited: %v", what, err)
					}
					strict, tolerant := cfg, cfg
					strict.Tolerance = Strict
					var report Report
					tolerant.Tolerance, tolerant.Report = Tolerant, &report
					_, strictErr := e.decode(edited, &strict)
					got, err := e.decode(edited, &tolerant)
					if pastInt(c.n, c.long) {
						checkRefusal(t, what, strictErr, `a "jp2c" box of`)
						checkRefusal(t, what+", tolerant", err, `a "jp2c" box of`)
						continue
					}
					if !errors.Is(strictErr, ErrTruncated) {
						t.Errorf("%s: %v, want ErrTruncated", what, strictErr)
					}
					if err != nil || !reflect.DeepEqual(got, want) {
						t.Errorf("%s, tolerant: %v, or not the samples of the unedited file", what, err)
					}
					if len(report.Tolerated) != 1 || !errors.Is(report.Tolerated[0], ErrTruncated) {
						t.Errorf("%s, tolerant: the report holds %v, want one ErrTruncated", what, report.Tolerated)
					}
				}
			}
		}
	}
	if len(ran) != 5 {
		t.Errorf("the files ran %v; want the five decodes that take a Config", ran)
	}

	// Every decode that takes a file. The two that read its headers open the
	// box in a JP2 file, and do not come to its end. In a JPX file they read
	// what is behind it too, and so the box.
	cs := oracleFile(t, extGray)
	for _, brand := range []string{"jp2 ", "jpx "} {
		file := jp2File(ftypBox(brand, brand), jp2hBox(t, cs), jp2Child{"jp2c", cs})
		for _, c := range longCodestreamBoxes {
			edited := statedLength(t, file, "jp2c", c.n, c.long)
			for _, e := range fileDecodes {
				what := fmt.Sprintf("%s in a %sfile, a codestream box of %d bytes", e.name, brand, c.n)
				err := e.run(edited)
				switch headers := e.name == "DecodeMetadata" || e.name == "image.DecodeConfig"; {
				case headers && brand == "jp2 ":
					if err != nil {
						t.Errorf("%s: %v", what, err)
					}
				case pastInt(c.n, c.long):
					checkRefusal(t, what, err, `a "jp2c" box of`)
				case !errors.Is(err, ErrTruncated):
					t.Errorf("%s: %v, want ErrTruncated", what, err)
				}
			}
		}
	}
}

// TestABoxShorterThanItsHeaderIsMalformed: T.800 Table I.1 has LBox 0, 1 or 8
// and more, and XLBox 16 and more. A codestream box of 16 bytes has a length and
// no codestream.
func TestABoxShorterThanItsHeaderIsMalformed(t *testing.T) {
	cs := oracleFile(t, extGray)
	for _, brand := range []string{"jp2 ", "jpx "} {
		file := jp2File(ftypBox(brand, brand), jp2hBox(t, cs), jp2Child{"jp2c", cs})
		for _, c := range []struct {
			n    uint64
			long bool
			want string
		}{
			{7, false, `a "jp2c" box of 7 bytes`},
			{15, true, `a "jp2c" box of 15 bytes`},
			{1, true, `a "jp2c" box of 1 bytes`},
			{16, true, "ends inside its main header"},
		} {
			edited := statedLength(t, file, "jp2c", c.n, c.long)
			for _, e := range append(append([]entryPoint(nil), fileDecodes...), tolerantDecode) {
				err := e.run(edited)
				if err == nil || !strings.Contains(err.Error(), c.want) || errors.Is(err, ErrUnsupportedFeature) || errors.Is(err, ErrTruncated) != (c.n == 16) {
					t.Errorf("%s in a %sfile, a codestream box of %d bytes: %v, want one that says %q", e.name, brand, c.n, err, c.want)
				}
			}
		}
	}
}

// TestAnotherBoxPastTheLimitIsRefusedByName: a full decode reads the boxes in
// front of the codestream whole, and those keep a limit of 2^30 bytes of
// contents. A longer one is a box T.800 I.4 allows, so the refusal is
// ErrUnsupportedFeature and names it. One at the limit is read, and this one is
// not all there.
func TestAnotherBoxPastTheLimitIsRefusedByName(t *testing.T) {
	cs := oracleFile(t, extGray)
	for _, typ := range []string{"uuid", "xml "} {
		file := jp2File(ftypBox("jp2 ", "jp2 "), jp2hBox(t, cs), jp2Child{typ, []byte("0123456789abcdef")}, jp2Child{"jp2c", cs})
		for _, c := range []struct {
			n    uint64
			long bool
		}{{1<<30 + 9, false}, {1<<30 + 17, true}, {math.MaxUint64, true}} {
			edited := statedLength(t, file, typ, c.n, c.long)
			for _, e := range append(append([]entryPoint(nil), fileDecodes...), tolerantDecode) {
				checkRefusal(t, fmt.Sprintf("%s, a box of %d bytes", e.name, c.n), e.run(edited), fmt.Sprintf("a %q box of", typ))
				checkRefusal(t, fmt.Sprintf("%s, a box of %d bytes", e.name, c.n), e.run(edited), "past this library's limit of 1073741824")
			}
		}
		edited := statedLength(t, file, typ, 1<<30+8, false)
		for _, e := range fileDecodes {
			if err := e.run(edited); err == nil || errors.Is(err, ErrUnsupportedFeature) {
				t.Errorf("%s, a %q box at the limit that the file ends inside: %v", e.name, typ, err)
			}
		}
	}
}

var tolerantDecode = entryPoint{"DecodeConfig, Tolerant", func(f []byte) error {
	_, err := DecodeConfig(bytes.NewReader(f), &Config{Tolerance: Tolerant})
	return err
}}
