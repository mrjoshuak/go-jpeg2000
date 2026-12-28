package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

// A codestream that ends inside an SOP segment (defect 104). The two to five
// bytes of the segment that were there were read as a packet header, and an
// HT file was refused for refinement passes it does not have.

// withSOPSegments returns a file of one tile with an SOP segment put in front
// of every packet, numbered as A.8.1 has them, Scod saying so (Table A.13) and
// each Psot made to agree. No encoder of HT files here writes them. The
// packets are where the index of the file has them.
func withSOPSegments(t *testing.T, cs []byte) []byte {
	t.Helper()
	parts, _ := walkCodestream(t, cs)
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	begins := map[int]int{}
	for k, a := range idx.AllAddresses() {
		r, ok := idx.Range(a)
		if !ok || a.Tile != 0 {
			t.Fatalf("packet %+v: a file of one tile with every packet is wanted", a)
		}
		begins[r.Offset] = k
	}
	cod := bytes.Index(cs, []byte{0xFF, 0x52})
	out := append([]byte(nil), cs[:parts[0].start]...)
	out[cod+4] |= 0x02
	for _, p := range parts {
		at := len(out)
		for i := p.start; i < p.start+p.length; i++ {
			if k, ok := begins[i]; ok {
				out = append(out, 0xFF, 0x91, 0, 4, byte(k>>8), byte(k))
			}
			out = append(out, cs[i])
		}
		binary.BigEndian.PutUint32(out[at+6:], uint32(len(out)-at))
	}
	return append(out, 0xFF, 0xD9)
}

// TestACutInsideAnSOPSegmentIsACutWhereItBegins cuts files with SOP segments
// at every byte of their last tile-part. Every cut, tolerated, decodes with
// one ErrTruncated in the report, and one inside a segment is the decode of
// the cut where the segment begins: nothing of its packet is there.
//
// With the Psot corrected and an EOC marker added each is a codestream
// truncated as ISO/IEC 15444-1 B.11 allows: "Any tile's representation may be
// truncated by discarding one or more trailing bytes ... the final packet
// appearing in the tile may be partially truncated. The tile length marker
// segment parameters shall reflect this." A default decode returns the same
// samples and no error. ojph_expand 0.33.0 -resilient true returns the image
// of the cut at 133 for v1.5.12-sop-plt-ht.j2c cut to 134, 135 and 138.
//
// Under the race detector it is one segment in twenty-seven of each file, cut at
// each of its bytes, and one cut in twenty-five of the packet after it. Each is
// decoded on one goroutine, in which the detector has nothing to find; what that
// build still holds is that pooled buffers overwritten at their return change no
// sample. Every segment is cut without it.
func TestACutInsideAnSOPSegmentIsACutWhereItBegins(t *testing.T) {
	files := map[string][]byte{
		"OpenJPH's HT file with SOP put in":     withSOPSegments(t, readOracle(t, "ht-placement-rev.j2c")),
		"OpenJPH's 340 packets with SOP put in": withSOPSegments(t, readOracle(t, "smallest-precincts.j2c")),
		"v1.5.12's HT file":                     readFixture(t, "releases", "v1.5.12-sop-plt-ht.j2c"),
		"OpenJPEG's Part 1 file":                readOracle(t, "layers-prec16-sop-eph.j2k"),
	}
	for name, cs := range files {
		parts, _ := walkCodestream(t, cs)
		last := parts[len(parts)-1]
		data := last.start + bytes.Index(cs[last.start:], []byte{0xFF, 0x93}) + 2
		inside := 0
		var atSegment []float32
		segment, segments := -1, 0
		for n := data; n < last.start+last.length; n++ {
			if n+6 <= len(cs) && bytes.Equal(cs[n:n+4], []byte{0xFF, 0x91, 0, 4}) {
				segment, atSegment = n, nil
				segments++
			}
			in := segment >= 0 && n < segment+6
			// Outside a segment, one cut in five; under the race detector
			// one in twenty-five, and one segment in twenty-seven.
			if !in && n%5 != 0 || underRaceDetector && (segments%27 != 1 || !in && n%25 != 0) {
				continue
			}
			var report Report
			img, err := DecodeFloatConfig(bytes.NewReader(cs[:n]), &Config{Tolerance: Tolerant, Report: &report})
			if err != nil {
				t.Fatalf("%s cut to %d, %d bytes into an SOP segment: %v", name, n, n-segment, err)
			}
			if len(report.Tolerated) != 1 || !errors.Is(report.Tolerated[0], ErrTruncated) {
				t.Fatalf("%s cut to %d: the report holds %v", name, n, report.Tolerated)
			}
			got := img.Components[0]
			if n == segment {
				atSegment = got
			} else if in {
				inside++
				if !sameSamples(got, atSegment) {
					t.Fatalf("%s cut to %d, %d bytes into an SOP segment: not the decode of the cut where it begins", name, n, n-segment)
				}
			}
			legal := append(append([]byte(nil), cs[:n]...), 0xFF, 0xD9)
			binary.BigEndian.PutUint32(legal[last.start+6:], uint32(n-last.start))
			img, err = DecodeFloat(bytes.NewReader(legal))
			if err != nil {
				t.Fatalf("%s truncated to %d with its Psot corrected: %v", name, n, err)
			}
			if !sameSamples(img.Components[0], got) {
				t.Fatalf("%s truncated to %d with its Psot corrected: not the tolerant decode of the cut", name, n)
			}
		}
		if inside == 0 {
			t.Errorf("%s: no cut fell inside an SOP segment", name)
		}
	}
}

func sameSamples(a, b []float32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
