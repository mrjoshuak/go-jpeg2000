package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// emptiedPacket is a file with one packet read as empty, which a zero first
// byte of its header makes it (ISO/IEC 15444-1 B.10.3), so that its length by its
// header is not the one its PLT gives it.
type emptiedPacket struct {
	name string
	cs   []byte
	sop  bool
}

// emptiedPackets makes one of each packet that is more than a byte long, of the
// files in testdata with PLT in every tile-part.
//
// Under the race detector it is one in eleven of them. What is done with them is
// reading, on one goroutine, in which the detector has nothing to find; what that
// build still holds is that pooled buffers overwritten at their return change no
// answer. Every packet is emptied without it.
func emptiedPackets(t *testing.T) []emptiedPacket {
	t.Helper()
	var out []emptiedPacket
	found := 0
	for _, pattern := range []string{"testdata/oracle/*plt*.j2k", "testdata/oracle/sop-none.j2k"} {
		names, err := filepath.Glob(pattern)
		if err != nil || len(names) == 0 {
			t.Fatalf("%s: %d files, %v", pattern, len(names), err)
		}
		for _, name := range names {
			cs, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			for i, part := range pltParts(t, cs) {
				at := part.start
				for k, n := range part.lens {
					from := at
					at += n
					sop := bytes.HasPrefix(cs[from:], []byte{0xFF, 0x91})
					if sop {
						from += sopSegmentLen
					}
					// One that holds nothing is as long read as empty.
					body := at - from
					if bytes.HasSuffix(cs[from:at], []byte{0xFF, 0x92}) {
						body -= 2
					}
					if body < 2 || cs[from] < 0x80 {
						continue
					}
					if found++; underRaceDetector && found%11 != 1 {
						continue
					}
					bad := append([]byte(nil), cs...)
					bad[from] = 0
					out = append(out, emptiedPacket{fmt.Sprintf("%s, tile-part %d, packet %d of %d bytes", filepath.Base(name), i, k, n), bad, sop})
				}
			}
		}
	}
	return out
}

// TestAPacketThatContradictsItsPLTIsRefused: the lengths of A.7.3 are the packets
// of the tile-part, and a file where they are not contradicts itself. The decode
// went by the header alone, and gave wrong samples with no error (defect 185).
func TestAPacketThatContradictsItsPLTIsRefused(t *testing.T) {
	files := emptiedPackets(t)
	silent := 0
	for _, f := range files {
		area := image.Rect(0, 0, 8, 8)
		for _, r := range []struct {
			name string
			read func() error
		}{
			{"DecodeFloat", func() error { _, err := DecodeFloat(bytes.NewReader(f.cs)); return err }},
			{"DecodeFloatConfig of an area", func() error {
				_, err := DecodeFloatConfig(bytes.NewReader(f.cs), &Config{DecodeArea: &area})
				return err
			}},
			{"DecodeFloatConfig reduced", func() error {
				_, err := DecodeFloatConfig(bytes.NewReader(f.cs), &Config{ReduceResolution: 1})
				return err
			}},
		} {
			err := r.read()
			if err == nil {
				silent++
			}
			// Where SOP segments show the damage first, that is what is said.
			if err == nil || !f.sop && !strings.Contains(err.Error(), "PLT") {
				t.Errorf("%s: %s: %v; want it refused for its PLT", f.name, r.name, err)
			}
		}
	}
	t.Logf("%d files, %d reads with no error", len(files), silent)
}

// TestATolerantDecodeListsAPacketThatContradictsItsPLT: it reads on by the headers,
// as it does the same file without the PLT, and says what it passed.
func TestATolerantDecodeListsAPacketThatContradictsItsPLT(t *testing.T) {
	for _, f := range emptiedPackets(t) {
		if f.sop {
			continue
		}
		var report, without Report
		got, err := DecodeFloatConfig(bytes.NewReader(f.cs), &Config{Tolerance: Tolerant, Report: &report})
		want, wantErr := DecodeFloatConfig(bytes.NewReader(stripLengthMarkers(t, f.cs)), &Config{Tolerance: Tolerant, Report: &without})
		if (err == nil) != (wantErr == nil) {
			t.Errorf("%s: %v, and %v without its PLT", f.name, err, wantErr)
			continue
		}
		if err != nil {
			continue
		}
		if !reflect.DeepEqual(got.Components, want.Components) {
			t.Errorf("%s: not the samples the headers give", f.name)
		}
		listed := 0
		for _, e := range report.Tolerated {
			if strings.Contains(e.Error(), "PLT") {
				listed++
			}
		}
		if listed != 1 {
			t.Errorf("%s: the report holds %v; want the contradiction, once", f.name, report.Tolerated)
		}
	}
}

// TestAPacketLongerThanItsHeaderIsNotReconstructed: the packets of such a file, as
// PLT places them, are what a progressive decoder is fed.
func TestAPacketLongerThanItsHeaderIsNotReconstructed(t *testing.T) {
	cs := readOracle(t, "sop-none.j2k")
	files := emptiedPackets(t)
	feed := func(cs []byte) (*FloatImage, error) {
		d, err := NewProgressiveDecoderFromCodestream(cs)
		if err != nil {
			t.Fatal(err)
		}
		packets, err := ExtractPackets(cs)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range packets {
			if err := d.FeedPacket(p); err != nil {
				t.Fatal(err)
			}
		}
		return d.Reconstruct()
	}
	if _, err := feed(cs); err != nil {
		t.Fatalf("the file as written: %v", err)
	}
	n := 0
	for _, f := range files {
		if !strings.HasPrefix(f.name, "sop-") && !strings.HasPrefix(f.name, "tpl-") {
			continue // subsampled, which the progressive decoder does not take
		}
		n++
		if _, err := feed(f.cs); err == nil || !strings.Contains(err.Error(), "PLT") || !errors.Is(err, ErrTruncated) {
			t.Errorf("%s: %v; want it refused for its PLT", f.name, err)
		}
		underTolerantDefault(func() {
			if _, err := feed(f.cs); err != nil {
				t.Errorf("%s, tolerant: %v", f.name, err)
			}
		})
	}
	if n == 0 {
		t.Fatal("no file was fed")
	}
}

// withPLTLength returns the file with length k of its first PLT segment changed by
// one, which leaves it as many bytes long.
func withPLTLength(t *testing.T, cs []byte, k int) []byte {
	t.Helper()
	out := append([]byte(nil), cs...)
	p := bytes.Index(out, []byte{0xFF, 0x58})
	if p < 0 {
		t.Fatal("no PLT segment")
	}
	for p += 5; ; p++ {
		if out[p]&0x80 != 0 {
			continue
		}
		if k == 0 {
			out[p] ^= 1
			return out
		}
		k--
	}
}

// TestATolerantDecodeGoesByTheHeadersWherePLTIsWrong is why it does: the packets
// of this file are whole and every sample is right without its PLT.
func TestATolerantDecodeGoesByTheHeadersWherePLTIsWrong(t *testing.T) {
	cs := readOracle(t, "c420-RPCL-plt.j2k")
	want, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		t.Fatal(err)
	}
	for k := 0; k < len(pltParts(t, cs)[0].lens); k++ {
		bad := withPLTLength(t, cs, k)
		if _, err := DecodeFloat(bytes.NewReader(bad)); err == nil || !strings.Contains(err.Error(), "PLT") || !errors.Is(err, ErrTruncated) {
			t.Errorf("length %d: %v; want it refused for its PLT", k, err)
		}
		var report Report
		got, err := DecodeFloatConfig(bytes.NewReader(bad), &Config{Tolerance: Tolerant, Report: &report})
		if err != nil || !reflect.DeepEqual(got.Components, want.Components) || len(report.Tolerated) != 1 {
			t.Errorf("length %d, tolerant: %v, listed %v; want the samples of the file as written, and one line", k, err, report.Tolerated)
		}
	}
}

// TestATileCutInsideItsLastPacketMayKeepItsPLT cuts a file as B.11 allows at every
// byte of its data. PLT may still give the whole length of the packet the cut is
// in, and the packets after it, or be corrected to what is left of it.
//
// Under the race detector it is every 69th byte. Each cut is decoded on one
// goroutine, in which the detector has nothing to find; what that build still
// holds is that pooled buffers overwritten at their return change no sample. The
// cut is made at every byte without it.
func TestATileCutInsideItsLastPacketMayKeepItsPLT(t *testing.T) {
	cutAtEveryByte(t, readOracle(t, "c420-RPCL-plt.j2k"))
	// With EPH markers, and empty packets, which a cut can leave without theirs.
	cutAtEveryByte(t, markedPLTFile(t))
}

// markedPLTFile is a file of one tile-part with PLT, an EPH marker after each
// header and packets that hold nothing.
func markedPLTFile(t *testing.T) []byte {
	t.Helper()
	src := image.NewGray(image.Rect(0, 0, 40, 40))
	for i := range src.Pix {
		src.Pix[i] = uint8(i*i>>4) >> 6 << 6
	}
	var buf bytes.Buffer
	if err := Encode(&buf, src, &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 3, NumLayers: 4, EnableEPH: true, WritePacketLengths: true}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func cutAtEveryByte(t *testing.T, cs []byte) {
	t.Helper()
	part, sot := pltParts(t, cs)[0], firstSOT(cs)
	decode := func(cs []byte) *FloatImage {
		var report Report
		img, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Report: &report})
		if err != nil || len(report.Tolerated) != 0 {
			t.Fatalf("cut to %d bytes: %v, listed %v", len(cs), err, report.Tolerated)
		}
		return img
	}
	segment := bytes.Index(cs, []byte{0xFF, 0x58})
	k, at := 0, part.start
	for n := part.start + 1; n < part.end; n++ {
		for n >= at+part.lens[k] {
			at += part.lens[k]
			k++
		}
		if underRaceDetector && (n-part.start)%69 != 1 {
			continue
		}
		cut := append(append([]byte(nil), cs[:n]...), 0xFF, 0xD9)
		binary.BigEndian.PutUint32(cut[sot+6:], uint32(n-sot))
		want := decode(stripLengthMarkers(t, cut))
		if got := decode(cut); !reflect.DeepEqual(got.Components, want.Components) {
			t.Fatalf("cut to %d bytes: not the samples without its PLT", n)
		}
		if n == at {
			continue
		}
		// The length of the packet the cut is in, in as many bytes as it had.
		p := segment + 5
		for i := 0; i < k; p++ {
			if cut[p]&0x80 == 0 {
				i++
			}
		}
		end := p
		for cut[end]&0x80 != 0 {
			end++
		}
		for i, left := end, n-at; i >= p; i, left = i-1, left>>7 {
			cut[i] = cut[i]&0x80 | byte(left&0x7F)
		}
		if got := decode(cut); !reflect.DeepEqual(got.Components, want.Components) {
			t.Fatalf("cut to %d bytes with its PLT corrected: not the samples without its PLT", n)
		}
	}
}

// TestADamagedHTPacketIsNotTakenForAnUnsupportedOne: what a damaged header says is
// often that a code-block has refinement passes, which are not decoded here, and
// the file was refused as one that uses them. PLT shows that it does not.
func TestADamagedHTPacketIsNotTakenForAnUnsupportedOne(t *testing.T) {
	src := image.NewGray(image.Rect(0, 0, 128, 128))
	for i := range src.Pix {
		src.Pix[i] = uint8(i*i>>5 ^ i>>2)
	}
	var buf bytes.Buffer
	if err := Encode(&buf, src, &Options{Format: FormatJ2K, Lossless: true, HighThroughput: true, NumResolutions: 5, WritePacketLengths: true}); err != nil {
		t.Fatal(err)
	}
	cs := buf.Bytes()
	unsupported := 0
	at := pltParts(t, cs)[0].start
	for k, n := range pltParts(t, cs)[0].lens {
		bad := append([]byte(nil), cs...)
		bad[at] = 0
		at += n
		if n == 1 {
			continue
		}
		if _, err := DecodeFloat(bytes.NewReader(bad)); err == nil || errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), "PLT") {
			t.Errorf("packet %d: %v; want it refused for its PLT", k, err)
		}
		// A bit of the header that adds coding passes or takes them away.
		for bit := 0; bit < 24; bit++ {
			bad := append([]byte(nil), cs...)
			bad[at-n+bit/8] ^= 0x80 >> (bit % 8)
			if _, err := DecodeFloat(bytes.NewReader(stripLengthMarkers(t, bad))); errors.Is(err, ErrUnsupportedFeature) {
				unsupported++
			}
			_, err := DecodeFloat(bytes.NewReader(bad))
			if errors.Is(err, ErrUnsupportedFeature) {
				t.Errorf("packet %d, bit %d: %v; no code-block of the file has refinement passes", k, bit, err)
			}
		}
	}
	if unsupported == 0 {
		t.Error("no change of a header made it say refinement passes: nothing was tested")
	}
}

// TestHTRefinementPassesUnderPLTAreStillRefusedByName is
// TestHTRefinementPassesBehindSOPAreStillRefusedByName, whose headers these are,
// with PLT and not SOP to say where the packet ends. A valid file that uses the
// passes does not contradict its PLT.
func TestHTRefinementPassesUnderPLTAreStillRefusedByName(t *testing.T) {
	for _, c := range []struct {
		what   string
		header []byte
		body   int
	}{
		{"two passes", []byte{0xF0, 0x90}, 2},
		{"three passes", []byte{0xF8, 0x22}, 2},
		{"four passes", []byte{0xFA, 0x08}, 1},
	} {
		for _, extra := range []int{0, 1} {
			s := baseHeader(4, 4)
			s.levels, s.layers, s.style = 0, 2, 0x40
			packet := len(c.header) + c.body + extra
			s.data = append(append([]byte(nil), c.header...), make([]byte, c.body+extra+1)...) // and an empty packet
			cs := inTilePartHeader(t, s.codestream(), 0, []byte{0xFF, 0x58, 0, 5, 0, byte(packet), 1})
			for _, tol := range []Tolerance{Strict, Tolerant} {
				var report Report
				_, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: tol, Report: &report})
				named := extra == 0 || tol == Tolerant // which reads on by the header
				if errors.Is(err, ErrUnsupportedFeature) != named || errors.Is(err, ErrTruncated) == named {
					t.Errorf("%s, %d bytes too long, tolerance %v: %v", c.what, extra, tol, err)
				}
				if want := extra == 1 && tol == Tolerant; (len(report.Tolerated) == 1) != want {
					t.Errorf("%s, %d bytes too long, tolerance %v: listed %v", c.what, extra, tol, report.Tolerated)
				}
			}
		}
	}
}
