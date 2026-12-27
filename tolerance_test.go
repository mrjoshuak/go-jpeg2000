package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// A codestream cut short is refused by default and decoded as far as it goes
// on request. The cut codestreams are under testdata/cut: the first bytes of
// a file OpenJPEG wrote (Part 1) and of one OpenJPH wrote (HT), cut where a
// packet begins, inside its header and inside its body, with no EOC marker
// and the tile-part's Psot saying more than is there. Each reference raster
// beside them is a reference decoder's partial decode of that cut file:
// opj_decompress -allow-partial of OpenJPEG 2.5.4 and ojph_expand -resilient
// true of OpenJPH 0.33.0. testdata/cut/README.md has the commands.

var cutFiles = []string{
	"p1-between.j2k", "p1-header.j2k", "p1-body.j2k", "p1-l0-header.j2k", "p1-l0-body.j2k",
	"ht-between.j2c", "ht-header.j2c", "ht-body.j2c",
}

const cutW, cutH = 96, 64

// cutSource is the raster the cut files were encoded from (mksrc.py).
func cutSource() []byte {
	px := make([]byte, 0, cutW*cutH)
	for y := 0; y < cutH; y++ {
		for x := 0; x < cutW; x++ {
			px = append(px, byte(40+(3*x+2*y)%160))
		}
	}
	return px
}

func readCut(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "cut", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// cutReference returns the samples of a reference raster, or nil where the
// reference decoder refused the cut file and wrote none.
func cutReference(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "cut", name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return b[len(b)-cutW*cutH:]
}

// decodeCut decodes cs under cfg to its 8-bit samples.
func decodeCut(t *testing.T, cs []byte, cfg *Config) []byte {
	t.Helper()
	img, err := DecodeConfig(bytes.NewReader(cs), cfg)
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	g, ok := img.(*image.Gray)
	if !ok || g.Bounds().Dx() != cutW || g.Bounds().Dy() != cutH {
		t.Fatalf("DecodeConfig returned a %T of %v", img, img.Bounds())
	}
	return g.Pix
}

// meanError is the mean absolute difference of two rasters.
func meanError(a, b []byte) float64 {
	sum := 0
	for i := range a {
		d := int(a[i]) - int(b[i])
		sum += max(d, -d)
	}
	return float64(sum) / float64(len(a))
}

// TestACodestreamCutShortIsRefusedByDefault holds every decode entry point to
// an error that wraps ErrTruncated, which is what both reference decoders do
// in their default modes: opj_decompress says "Tile part length size
// inconsistent with stream length" and ojph_expand "error reading from file"
// for each of these files.
func TestACodestreamCutShortIsRefusedByDefault(t *testing.T) {
	for _, name := range cutFiles {
		cs := readCut(t, name)
		entries := map[string]func() error{
			"Decode": func() error { _, err := Decode(bytes.NewReader(cs)); return err },
			"DecodeConfig nil": func() error {
				_, err := DecodeConfig(bytes.NewReader(cs), nil)
				return err
			},
			"DecodeConfig default": func() error {
				_, err := DecodeConfig(bytes.NewReader(cs), &Config{})
				return err
			},
			"DecodeConfig Strict": func() error {
				_, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Strict})
				return err
			},
			"DecodeConfigCost": func() error {
				_, _, err := DecodeConfigCost(bytes.NewReader(cs), nil)
				return err
			},
			"DecodeFloat":  func() error { _, err := DecodeFloat(bytes.NewReader(cs)); return err },
			"image.Decode": func() error { _, _, err := image.Decode(bytes.NewReader(cs)); return err },
		}
		for entry, decode := range entries {
			if err := decode(); !errors.Is(err, ErrTruncated) {
				t.Errorf("%s: %s returned %v; want an error wrapping ErrTruncated", name, entry, err)
			}
		}
	}
}

// TestACodestreamCutShortIsRefusedAtEachPlaceItCanEnd cuts an intact file at
// the places it can end, each refused by default: inside the main header,
// which a tolerant decode cannot go past either, inside the first tile-part's
// SOT marker segment, inside its header, and in a
// tile-part whose Psot of 0 runs to an EOC marker that is not there, inside
// a packet. A JP2 file whose codestream box is longer than the file is
// refused too, and a tolerant decode of it reads what the box holds.
func TestACodestreamCutShortIsRefusedAtEachPlaceItCanEnd(t *testing.T) {
	cs := readCut(t, "p1-between.j2k")
	sot := bytes.Index(cs, []byte{0xFF, 0x90, 0x00, 0x0A})
	if sot < 0 || !bytes.Equal(cs[sot+12:sot+14], []byte{0xFF, 0x93}) {
		t.Fatal("p1-between.j2k: expected SOD straight after the SOT segment")
	}
	// Before the first SOT segment is whole, the main header has not ended,
	// and there is nothing a tolerant decode can read either.
	for what, c := range map[string][]byte{
		"inside the main header": cs[:sot-5],
		"before the first SOT":   cs[:sot],
		"inside the SOT marker":  cs[:sot+1],
	} {
		for _, tol := range []Tolerance{Strict, Tolerant} {
			if _, err := DecodeConfig(bytes.NewReader(c), &Config{Tolerance: tol}); !errors.Is(err, ErrTruncated) {
				t.Errorf("%s: DecodeConfig with Tolerance %d returned %v; want ErrTruncated", what, tol, err)
			}
		}
		if _, err := DecodeMetadata(bytes.NewReader(c)); !errors.Is(err, ErrTruncated) {
			t.Errorf("%s: DecodeMetadata returned %v; want ErrTruncated", what, err)
		}
	}
	cases := map[string][]byte{
		"inside the SOT marker segment": cs[:sot+7],
		"inside the tile-part header":   cs[:sot+13],
	}
	open := append([]byte(nil), cs...)
	binary.BigEndian.PutUint32(open[sot+6:], 0)
	cases["inside a packet, with a Psot of 0"] = open[:len(open)-30]
	for what, c := range cases {
		if _, err := Decode(bytes.NewReader(c)); !errors.Is(err, ErrTruncated) {
			t.Errorf("%s: Decode returned %v; want ErrTruncated", what, err)
		}
		var report Report
		if _, err := DecodeConfig(bytes.NewReader(c), &Config{Tolerance: Tolerant, Report: &report}); err != nil {
			t.Errorf("%s: tolerant DecodeConfig: %v", what, err)
		}
		// Inside the first tile-part's header, there is no tile-part either.
		want := 2
		if what == "inside a packet, with a Psot of 0" {
			want = 1
		}
		if len(report.Tolerated) != want || !errors.Is(report.Tolerated[0], ErrTruncated) {
			t.Errorf("%s: the report holds %v; want %d, each ErrTruncated", what, report.Tolerated, want)
		}
	}
	// The open tile-part ends where a packet does: nothing says it was cut.
	if _, err := Decode(bytes.NewReader(open)); err != nil {
		t.Errorf("a Psot of 0 with the data ending between packets: Decode: %v", err)
	}

	// A JP2 file, its codestream box a byte longer than the file holds.
	var jp2 bytes.Buffer
	if err := Encode(&jp2, image.NewGray(image.Rect(0, 0, 16, 16)), &Options{Format: FormatJP2, Lossless: true, NumResolutions: 2}); err != nil {
		t.Fatal(err)
	}
	file := jp2.Bytes()
	box := bytes.Index(file, []byte("jp2c")) - 4
	if box < 0 || int(binary.BigEndian.Uint32(file[box:])) != len(file)-box {
		t.Fatal("expected the codestream box last, with its length")
	}
	binary.BigEndian.PutUint32(file[box:], uint32(len(file)-box+1))
	if _, err := Decode(bytes.NewReader(file)); !errors.Is(err, ErrTruncated) {
		t.Errorf("a JP2 codestream box longer than the file: Decode returned %v; want ErrTruncated", err)
	}
	var report Report
	if _, err := DecodeConfig(bytes.NewReader(file), &Config{Tolerance: Tolerant, Report: &report}); err != nil {
		t.Errorf("a JP2 codestream box longer than the file: tolerant DecodeConfig: %v", err)
	}
	if len(report.Tolerated) != 1 || !errors.Is(report.Tolerated[0], ErrTruncated) {
		t.Errorf("a JP2 codestream box longer than the file: the report holds %v", report.Tolerated)
	}
}

// TestATolerantDecodeOfACutCodestreamIsTheReferencesPartialDecode holds a
// tolerant decode of each cut file to every reference decoder that returns
// an image for it, sample for sample, and its report to one ErrTruncated.
//
// The two Part 1 cuts inside a packet of the second layer are not held here:
// OpenJPEG's partial decode drops every code-block the cut packet names, with
// what the first layer gave it (TestATolerantDecodeKeepsWhatACutPacketDelivered).
// In the first layer there is nothing earlier to drop, and the two agree.
func TestATolerantDecodeOfACutCodestreamIsTheReferencesPartialDecode(t *testing.T) {
	held := 0
	for _, name := range cutFiles {
		cs := readCut(t, name)
		var report Report
		got := decodeCut(t, cs, &Config{Tolerance: Tolerant, Report: &report})
		if len(report.Tolerated) != 1 || !errors.Is(report.Tolerated[0], ErrTruncated) {
			t.Errorf("%s: the report holds %v; want one ErrTruncated", name, report.Tolerated)
		}
		for _, ref := range []string{".opj.pgm", ".ojph.pgm"} {
			want := cutReference(t, name+ref)
			if want == nil || name == "p1-header.j2k" || name == "p1-body.j2k" {
				continue
			}
			held++
			differ := 0
			for i := range want {
				if got[i] != want[i] {
					differ++
				}
			}
			if differ != 0 {
				t.Errorf("%s: %d of %d samples differ from %s", name, differ, len(want), name+ref)
			}
		}
	}
	if held != 8 {
		t.Errorf("held to %d references; testdata/cut has 8 for these cuts", held)
	}
}

// TestATolerantDecodeReadsNoByteTwice holds a tolerant decode of each cut
// file to entropy-decoding at most the bytes its tile-part holds after the
// SOT segment and SOD. A walk that went on after a packet the data ends
// inside read the rest of that packet as more packets, and gave the same
// bytes to a code-block of each (defect 63).
func TestATolerantDecodeReadsNoByteTwice(t *testing.T) {
	for _, name := range cutFiles {
		cs := readCut(t, name)
		sot := bytes.Index(cs, []byte{0xFF, 0x90, 0x00, 0x0A})
		_, cost, err := DecodeConfigCost(bytes.NewReader(cs), &Config{Tolerance: Tolerant})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if held := len(cs) - sot - 14; cost.Decoded > held {
			t.Errorf("%s: %d bytes of code-blocks decoded from a tile-part that holds %d", name, cost.Decoded, held)
		}
	}
}

// TestEveryCutIsRefusedByDefaultAndDecodedOnRequest cuts the longest files
// of testdata/cut at every byte after the main header. Each prefix is refused
// by default with ErrTruncated, and a tolerant decode returns an image and a
// report of one ErrTruncated. Over every such prefix of the whole files,
// OpenJPH's resilient mode returned what the tolerant decode returns at each
// of the 1,358 of ht.j2c, and OpenJPEG's partial mode at each of the 1,339 of
// it that it reads.
//
// A walk that went on after a packet the data ends inside read the rest of
// it as more packets, and refused 47 of 168 cuts of 24 HT files for a
// feature they do not have (defect 63).
func TestEveryCutIsRefusedByDefaultAndDecodedOnRequest(t *testing.T) {
	for _, name := range []string{"p1-body.j2k", "ht-body.j2c"} {
		cs := readCut(t, name)
		sot := bytes.Index(cs, []byte{0xFF, 0x90, 0x00, 0x0A})
		for n := sot + 2; n < len(cs); n++ {
			// Under the race detector, one in eight.
			if underRaceDetector && n%8 != 0 {
				continue
			}
			c := cs[:n]
			if _, err := Decode(bytes.NewReader(c)); !errors.Is(err, ErrTruncated) {
				t.Fatalf("%s cut to %d bytes: Decode returned %v; want ErrTruncated", name, n, err)
			}
			var report Report
			if _, err := DecodeConfig(bytes.NewReader(c), &Config{Tolerance: Tolerant, Report: &report}); err != nil {
				t.Fatalf("%s cut to %d bytes: tolerant DecodeConfig: %v", name, n, err)
			}
			want := 1
			if n < sot+14 {
				want = 2 // the cut, and the tile, which has no tile-part yet
			}
			if len(report.Tolerated) != want || !errors.Is(report.Tolerated[0], ErrTruncated) {
				t.Fatalf("%s cut to %d bytes: the report holds %v", name, n, report.Tolerated)
			}
		}
	}
}

// TestATolerantDecodeKeepsWhatACutPacketDelivered holds what a tolerant
// decode makes of the packet a Part 1 cut in the second layer falls in. A
// header the data ends inside gives nothing, so the decode is the one at the
// packet's start. A body the data ends inside gives the code-blocks before
// the cut their bytes, so the decode is closer to the source than that one,
// and gives the one it falls in nothing, so a byte fewer of it is the same
// decode.
//
// OpenJPEG's partial decode is further from the source at both: it marks
// every code-block the cut packet names as corrupt and decodes it to zero,
// with what the first layer gave it (opj_t2_read_packet_data and
// opj_t1_clbl_decode_processor, t2.c and t1.c of OpenJPEG 2.5.4).
func TestATolerantDecodeKeepsWhatACutPacketDelivered(t *testing.T) {
	src := cutSource()
	tolerant := &Config{Tolerance: Tolerant}
	start := decodeCut(t, readCut(t, "p1-between.j2k"), tolerant)
	header := decodeCut(t, readCut(t, "p1-header.j2k"), tolerant)
	body := decodeCut(t, readCut(t, "p1-body.j2k"), tolerant)
	if !bytes.Equal(header, start) {
		t.Errorf("cut inside a header: %.3f from the source, against %.3f at the packet's start; want the same samples",
			meanError(header, src), meanError(start, src))
	}
	if meanError(body, src) >= meanError(start, src) {
		t.Errorf("cut inside a body: %.3f from the source, against %.3f at the packet's start; want closer",
			meanError(body, src), meanError(start, src))
	}
	cs := readCut(t, "p1-body.j2k")
	if !bytes.Equal(decodeCut(t, cs[:len(cs)-1], tolerant), body) {
		t.Error("cut inside a body: a byte fewer of the code-block it falls in is another decode, so its bytes were used")
	}
	for name, got := range map[string][]byte{"p1-header.j2k": header, "p1-body.j2k": body} {
		opj := cutReference(t, name+".opj.pgm")
		if opj == nil {
			t.Fatalf("%s: no OpenJPEG reference", name)
		}
		if meanError(got, src) >= meanError(opj, src) {
			t.Errorf("%s: %.3f from the source, OpenJPEG's partial decode %.3f", name, meanError(got, src), meanError(opj, src))
		}
	}
}

// TestACodestreamTruncatedAsTheStandardAllowsDecodesByDefault holds the
// cuts the standard allows to a decode with no error: each cut file with its
// tile-part length set to what is there and an EOC marker after it, which
// ISO/IEC 15444-1 B.11 permits ("the final packet appearing in the tile may
// be partially truncated. The tile length marker segment parameters shall
// reflect this"), decodes to what the tolerant decode of the cut file gives.
// So does a file that ends after a whole tile-part with no EOC marker.
func TestACodestreamTruncatedAsTheStandardAllowsDecodesByDefault(t *testing.T) {
	for _, name := range cutFiles {
		cs := readCut(t, name)
		sot := bytes.Index(cs, []byte{0xFF, 0x90, 0x00, 0x0A})
		if sot < 0 {
			t.Fatalf("%s: no SOT segment", name)
		}
		legal := append(append([]byte(nil), cs...), 0xFF, 0xD9)
		binary.BigEndian.PutUint32(legal[sot+6:], uint32(len(cs)-sot))
		want := decodeCut(t, cs, &Config{Tolerance: Tolerant})
		var report Report
		got := decodeCut(t, legal, &Config{Report: &report})
		if !bytes.Equal(got, want) {
			t.Errorf("%s with its Psot corrected: not the samples of the tolerant decode of the cut", name)
		}
		if len(report.Tolerated) != 0 {
			t.Errorf("%s with its Psot corrected: the report holds %v", name, report.Tolerated)
		}
	}

	var buf bytes.Buffer
	src := image.NewGray(image.Rect(0, 0, 32, 32))
	for i := range src.Pix {
		src.Pix[i] = byte(i * 7)
	}
	if err := Encode(&buf, src, &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 3, TilePartsPerResolution: true}); err != nil {
		t.Fatal(err)
	}
	cs := buf.Bytes()
	sot := bytes.Index(cs, []byte{0xFF, 0x90, 0x00, 0x0A})
	end := sot + int(binary.BigEndian.Uint32(cs[sot+6:]))
	if end >= len(cs)-2 || !bytes.Equal(cs[end:end+2], []byte{0xFF, 0x90}) {
		t.Fatal("expected a second tile-part after the first")
	}
	if _, err := Decode(bytes.NewReader(cs[:end])); err != nil {
		t.Errorf("a file that ends after its first tile-part: Decode: %v", err)
	}
}

// TestSetDefaultTolerance changes the default for decodes that do not choose
// one, image.Decode among them, and holds a Config that chooses Strict to it
// whatever the default, from goroutines while the default changes.
func TestSetDefaultTolerance(t *testing.T) {
	defer SetDefaultTolerance(0)
	cs := readCut(t, "p1-body.j2k")

	SetDefaultTolerance(Tolerant)
	if _, err := Decode(bytes.NewReader(cs)); err != nil {
		t.Errorf("under a tolerant default: Decode: %v", err)
	}
	if _, _, err := image.Decode(bytes.NewReader(cs)); err != nil {
		t.Errorf("under a tolerant default: image.Decode: %v", err)
	}
	if _, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Strict}); !errors.Is(err, ErrTruncated) {
		t.Errorf("Strict under a tolerant default returned %v; want ErrTruncated", err)
	}

	SetDefaultTolerance(0)
	if _, err := Decode(bytes.NewReader(cs)); !errors.Is(err, ErrTruncated) {
		t.Errorf("after SetDefaultTolerance(0): Decode returned %v; want ErrTruncated", err)
	}
	if _, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant}); err != nil {
		t.Errorf("Tolerant under a strict default: %v", err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				SetDefaultTolerance(Tolerance(i % 3))
			}
		}
	}()
	var strict sync.WaitGroup
	for g := 0; g < 4; g++ {
		strict.Add(1)
		go func() {
			defer strict.Done()
			for i := 0; i < 20; i++ {
				if _, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Strict}); !errors.Is(err, ErrTruncated) {
					t.Errorf("Strict while the default changes returned %v", err)
					return
				}
			}
		}()
	}
	strict.Wait()
	close(stop)
	wg.Wait()
}

// TestAReportIsEmptiedByEachDecode reuses a Config with a Report: a decode
// that tolerates nothing, and a strict one that refuses, leave it empty.
func TestAReportIsEmptiedByEachDecode(t *testing.T) {
	cut := readCut(t, "p1-between.j2k")
	legal := append(append([]byte(nil), cut...), 0xFF, 0xD9)
	sot := bytes.Index(legal, []byte{0xFF, 0x90, 0x00, 0x0A})
	binary.BigEndian.PutUint32(legal[sot+6:], uint32(len(cut)-sot))

	cfg := &Config{Tolerance: Tolerant, Report: &Report{}}
	decodeCut(t, cut, cfg)
	if len(cfg.Report.Tolerated) != 1 {
		t.Fatalf("the report holds %v; want one", cfg.Report.Tolerated)
	}
	decodeCut(t, legal, cfg)
	if len(cfg.Report.Tolerated) != 0 {
		t.Errorf("after an intact decode the report holds %v", cfg.Report.Tolerated)
	}
	decodeCut(t, cut, cfg)
	cfg.Tolerance = Strict
	if _, err := DecodeConfig(bytes.NewReader(cut), cfg); !errors.Is(err, ErrTruncated) {
		t.Fatalf("Strict: %v", err)
	}
	if len(cfg.Report.Tolerated) != 0 {
		t.Errorf("after a strict decode the report holds %v", cfg.Report.Tolerated)
	}
}
