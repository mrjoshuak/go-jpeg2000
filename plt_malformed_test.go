package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// PLT marker segments that ISO/IEC 15444-1 A.7.3 does not allow, in OpenJPEG's own
// file. The decodes read past them with no word, and the packet index refused
// the file (defect 192).

// malformedPLT is a file whose first tile-part has a PLT that cannot be read.
type malformedPLT struct {
	name, want  string
	cs          []byte
	unsupported bool // a limit of this library, and nothing A.7.3 rules out
	// opjReads says that opj_decompress 2.5.4 reads the file. It keeps no
	// length, and does not compare the numbers of the segments.
	opjReads bool
}

// malformedPLTs are of a file of three tile-parts, a layer each, whose packets are
// read against those of the tile-parts before.
func malformedPLTs(t *testing.T) (whole []byte, out []malformedPLT) {
	t.Helper()
	whole = readOracle(t, "tpl-plt.j2k")
	at := firstSOT(whole) + 12
	if binary.BigEndian.Uint16(whole[at:]) != uint16(codestream.PLT) {
		t.Fatal("no PLT segment after the first SOT")
	}
	goesOn := append([]byte(nil), whole...)
	goesOn[at+1+int(binary.BigEndian.Uint16(goesOn[at+2:]))] |= 0x80
	none := withoutPLT(t, whole, func(i int) bool { return i == 0 })
	with := func(cs []byte, body ...byte) []byte {
		return inTilePartHeader(t, cs, 0, segment(codestream.PLT, body...))
	}
	return whole, []malformedPLT{
		{name: "it ends inside a length", want: "ends inside a packet length", cs: goesOn},
		{name: "two of one Zplt", want: "a second segment with Zplt 0", cs: with(whole, 0, 1), opjReads: true},
		{name: "no Zplt", want: "has no Zplt", cs: with(none)},
		{name: "a length past 31 bits", want: "a packet of more than 2147483647 bytes", cs: with(none, 0, 0x88, 0x80, 0x80, 0x80, 0), unsupported: true, opjReads: true},
	}
}

// TestAMalformedPLTIsRefusedByEveryReader holds them to one error, in one text.
func TestAMalformedPLTIsRefusedByEveryReader(t *testing.T) {
	_, files := malformedPLTs(t)
	for _, f := range files {
		said := map[string]string{}
		for reader, err := range everyReader(f.cs) {
			if err == nil || !strings.Contains(err.Error(), f.want) || !strings.Contains(err.Error(), "tile-part 0") {
				t.Errorf("%s, %s: %v; want it to say %q", f.name, reader, err, f.want)
				continue
			}
			if errors.Is(err, ErrUnsupportedFeature) != f.unsupported || errors.Is(err, ErrTruncated) {
				t.Errorf("%s, %s: %v; unsupported should be %v", f.name, reader, err, f.unsupported)
			}
			said[err.Error()[strings.Index(err.Error(), "jpeg2000: "):]] = reader
		}
		if len(said) != 1 {
			t.Errorf("%s: %d texts: %v", f.name, len(said), said)
		}
		// These read the main header, and nothing behind it.
		if _, err := DecodeMetadata(bytes.NewReader(f.cs)); err != nil {
			t.Errorf("%s, DecodeMetadata: %v", f.name, err)
		}
		if _, _, err := image.DecodeConfig(bytes.NewReader(f.cs)); err != nil {
			t.Errorf("%s, image.DecodeConfig: %v", f.name, err)
		}
	}
	t.Run("OpenJPEG", func(t *testing.T) {
		tool := openJPEG(t)
		for _, f := range files {
			if got := opjReads(t, tool, f.cs); got != f.opjReads {
				t.Errorf("%s: opj_decompress reads it: %v, want %v", f.name, got, f.opjReads)
			}
		}
	})
}

// opjReads reports whether opj_decompress, which is tool, decodes cs.
func opjReads(t *testing.T, tool string, cs []byte) bool {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, "in.j2k")
	if err := os.WriteFile(in, cs, 0o644); err != nil {
		t.Fatal(err)
	}
	return exec.Command(tool, "-i", in, "-o", filepath.Join(dir, "out.pgm")).Run() == nil
}

// TestATolerantReaderReadsPastAMalformedPLT: the packets are whole, so every
// sample is the source's by their headers, and each tile-part whose PLT cannot be
// read is listed once. The packet functions have the packets of the whole file.
func TestATolerantReaderReadsPastAMalformedPLT(t *testing.T) {
	src, _, _ := readOraclePGM(t, "mixed48x40.pgm")
	whole, files := malformedPLTs(t)
	want, err := ExtractPackets(whole)
	if err != nil {
		t.Fatal(err)
	}
	area := image.Rect(8, 8, 40, 40)
	for _, f := range files {
		for name, cfg := range map[string]Config{"whole": {}, "an area": {DecodeArea: &area}, "reduced": {ReduceResolution: 1}} {
			var report Report
			cfg.Tolerance, cfg.Report = Tolerant, &report
			got, err := DecodeFloatConfig(bytes.NewReader(f.cs), &cfg)
			if err != nil || len(report.Tolerated) != 1 || !strings.Contains(report.Tolerated[0].Error(), f.want) {
				t.Errorf("%s, %s: %v, listed %v; want %q, once", f.name, name, err, report.Tolerated, f.want)
				continue
			}
			for i, v := range got.Components[0] {
				if name == "whole" && v != float32(src[i]) {
					t.Fatalf("%s: sample %d is %v, the source has %d", f.name, i, v, src[i])
				}
			}
		}
		underTolerantDefault(func() {
			for reader, err := range everyReader(f.cs) {
				if err != nil {
					t.Errorf("%s, tolerant, %s: %v", f.name, reader, err)
				}
			}
			if got, err := ExtractPackets(f.cs); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s: ExtractPackets: %v, or other packets than the whole file's", f.name, err)
			}
		})
	}
}

// TestEachMalformedPLTIsListed breaks the PLT of every tile-part, and of the last
// alone, whose tile a decode comes to with the lengths of the others in use.
func TestEachMalformedPLTIsListed(t *testing.T) {
	for _, name := range []string{"tpl-plt.j2k", "tpl-plt-sop-tiles.j2k"} {
		cs := readOracle(t, name)
		parts, _ := walkCodestream(t, cs)
		for _, from := range []int{0, len(parts) - 1} {
			bad := append([]byte(nil), cs...)
			for _, p := range parts[from:] {
				at := p.start + 12
				bad[at+1+int(binary.BigEndian.Uint16(bad[at+2:]))] |= 0x80
			}
			var report Report
			got, err := DecodeFloatConfig(bytes.NewReader(bad), &Config{Tolerance: Tolerant, Report: &report})
			if err != nil || len(report.Tolerated) != len(parts)-from {
				t.Fatalf("%s from tile-part %d: %v, listed %v; want %d", name, from, err, report.Tolerated, len(parts)-from)
			}
			if want, _ := DecodeFloat(bytes.NewReader(cs)); !reflect.DeepEqual(got.Components, want.Components) {
				t.Errorf("%s from tile-part %d: other samples", name, from)
			}
			want, _ := ExtractPackets(cs)
			underTolerantDefault(func() {
				if got, err := ExtractPackets(bad); err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("%s from tile-part %d: ExtractPackets: %v, or other packets", name, from, err)
				}
			})
		}
	}
}

// TestAPLTThatListsNothingIsRead: OpenJPEG writes an Lplt of 3, Zplt and no length,
// in a tile-part with no packets, though Table A.37 begins at 4. And Zplt is an
// "index of this marker segment relative to all other PLT marker segments present
// in the current header" (A.7.3), which need not begin at 0.
func TestAPLTThatListsNothingIsRead(t *testing.T) {
	src, w, h := readOraclePGM(t, "mixed48x40.pgm")
	cs := readOracle(t, "tpr-no-packet.j2k")
	if n := bytes.Count(cs, []byte{0xFF, 0x58, 0, 3, 0, 0xFF, 0x93}); n == 0 {
		t.Fatal("no PLT segment with an Lplt of 3")
	}
	other := append([]byte(nil), readOracle(t, "tpl-plt.j2k")...)
	other[firstSOT(other)+12+4] = 5
	for name, cs := range map[string][]byte{"Lplt 3": cs, "one segment, of Zplt 5": other} {
		requireOraclePGM(t, name, cs, src, w, h)
		for reader, err := range everyReader(cs) {
			if err != nil {
				t.Errorf("%s, %s: %v", name, reader, err)
			}
		}
	}
	t.Run("OpenJPEG", func(t *testing.T) {
		tool := openJPEG(t)
		if !opjReads(t, tool, cs) || !opjReads(t, tool, other) {
			t.Error("opj_decompress does not read them")
		}
	})
}
