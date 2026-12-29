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

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// Whether a codestream was cut inside a tile-part header, or has one that cannot
// be read with more of the file behind it (defect 227). The packet index took the
// second for the first where the Psot was wrong too, and left out every packet
// behind it with no error. The decodes went on behind the first, and took
// tile-parts out of a comment that the file ended inside.

// headerCutFile is a file of nine tiles, each a tile-part for each resolution or,
// with none, one tile-part.
func headerCutFile(t *testing.T, ht bool, seed, res int, perResolution bool) (mainHeader []byte, parts []tpPart) {
	t.Helper()
	img := tpImage(48, 48)
	for i := range img.Pix {
		img.Pix[i] ^= byte(seed)
	}
	o := DefaultOptions()
	o.Format, o.Lossless, o.HighThroughput = FormatJ2K, true, ht
	o.ProgressionOrder, o.NumResolutions, o.TilePartsPerResolution = RPCL, res, perResolution
	o.TileSize = image.Pt(16, 16)
	var buf bytes.Buffer
	if err := Encode(&buf, img, o); err != nil {
		t.Fatal(err)
	}
	mainHeader, parts = tpSplit(t, buf.Bytes())
	if len(parts)%9 != 0 {
		t.Fatalf("%d tile-parts of 9 tiles", len(parts))
	}
	return mainHeader, parts
}

// commentOf is a COM segment of binary data.
func commentOf(data []byte) []byte {
	return append(append([]byte{0xFF, 0x64}, byte((4+len(data))>>8), byte(4+len(data)), 0, 0), data...)
}

// heldPackets is where each packet that an index holds is.
func heldPackets(idx *PacketIndex) map[PacketAddress]PacketRange {
	out := map[PacketAddress]PacketRange{}
	for _, a := range idx.AllAddresses() {
		if r, ok := idx.Range(a); ok {
			out[a] = r
		}
	}
	return out
}

// checkHeaderVerdict holds every reader to one file with something wrong in the
// tile-part header at sot: the codestream was cut inside it, or, with says, it is a
// header that cannot be read and the error names it so. rest is the file that a
// tolerant decode returns the samples of.
func checkHeaderVerdict(t *testing.T, name string, file []byte, sot int, says string, rest []byte, missing string) {
	t.Helper()
	refused := func(reader string, err error) {
		t.Helper()
		switch {
		case err == nil:
			t.Errorf("%s: %s: no error", name, reader)
		case says == "" && !errors.Is(err, ErrTruncated):
			t.Errorf("%s: %s: %v; want ErrTruncated", name, reader, err)
		case says != "" && (errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "malformed") || !strings.Contains(err.Error(), says)):
			t.Errorf("%s: %s: %v; want one that says malformed and %q, and not cut short", name, reader, err, says)
		}
	}
	decoded := 0
	for reader, run := range decodeEntries(image.Rect(3, 3, 41, 37)) {
		want, _, err := run(rest, Tolerant)
		if err != nil {
			continue // it does not return samples of this kind
		}
		decoded++
		_, _, err = run(file, Strict)
		refused(reader+", strict", err)
		got, report, err := run(file, Tolerant)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %s, tolerant: not the samples of the rest of the file (%v)", name, reader, err)
			continue
		}
		if report == nil {
			continue
		}
		refused(reader+", the report", report[0])
		if last := report[len(report)-1]; !strings.Contains(last.Error(), missing) {
			t.Errorf("%s: %s, tolerant: the report is %v, want %q last", name, reader, report, missing)
		}
	}
	if decoded < 6 {
		t.Fatalf("%s: %d readers decode the file", name, decoded)
	}
	for _, tol := range []Tolerance{Strict, Tolerant} {
		func() {
			SetDefaultTolerance(tol)
			defer SetDefaultTolerance(0)
			m, err := DecodeMetadata(bytes.NewReader(file))
			if err != nil || m.Width != 48 || m.Height != 48 {
				t.Errorf("%s, default %d: DecodeMetadata: %+v, %v", name, tol, m, err)
			}
			if c, _, err := image.DecodeConfig(bytes.NewReader(file)); err != nil || c.Width != 48 || c.Height != 48 {
				t.Errorf("%s, default %d: image.DecodeConfig: %+v, %v", name, tol, c, err)
			}
			_, pdErr := NewProgressiveDecoderFromCodestream(file)
			if tol == Strict && says != "" {
				refused("NewProgressiveDecoderFromCodestream", pdErr)
			} else if pdErr != nil {
				// It takes a codestream that was cut: its packets are fed to it.
				t.Errorf("%s: NewProgressiveDecoderFromCodestream, default %d: %v", name, tol, pdErr)
			}
			if tol == Strict || says != "" {
				for _, e := range layoutEntryPoints {
					refused(fmt.Sprintf("%s, default %d", e.name, tol), e.run(file))
				}
				refused("a progressive decoder fed every packet", progressiveAll(file))
				return
			}
			// What an index of a cut file holds is what lies in front of the header.
			idx, err := BuildPacketIndex(file)
			front, frontErr := BuildPacketIndex(file[:sot])
			if err != nil || frontErr != nil {
				t.Errorf("%s: BuildPacketIndex, tolerant: %v, and %v in front", name, err, frontErr)
				return
			}
			held := heldPackets(idx)
			if len(held) == 0 || !reflect.DeepEqual(held, heldPackets(front)) {
				t.Errorf("%s: the index holds %d packets, and not the %d in front of the header", name, len(held), len(heldPackets(front)))
			}
			for a, r := range held {
				if r.Offset+r.Length > sot {
					t.Errorf("%s: %+v is at %+v, behind the header at %d", name, a, r, sot)
				}
			}
			pkts, err := ExtractPackets(file)
			with := 0
			for _, p := range pkts {
				if len(p.Data) > 0 {
					with++
				}
			}
			if err != nil || with != len(held) {
				t.Errorf("%s: ExtractPackets: %d packets with data, want %d (%v)", name, with, len(held), err)
			}
		}()
	}
}

// TestAHeaderIsCutOnlyWhereTheCodestreamEndsInIt goes through what can be wrong
// with a tile-part header, its Psot, whether tile-parts are behind it and whether
// an EOC marker ends the file. A file is cut there if a segment runs past its end,
// the Psot leads nowhere in it and its last bytes are no EOC marker.
func TestAHeaderIsCutOnlyWhereTheCodestreamEndsInIt(t *testing.T) {
	faults := []struct {
		name   string
		put    []byte // in front of SOD
		noSOD  bool
		ranOut bool
	}{
		{"a segment past the end", []byte{0xFF, 0x64, 0xFF, 0xFF, 0, 1}, false, true},
		{"a segment of a byte", []byte{0xFF, 0x64, 0, 1}, false, false},
		{"no SOD", nil, true, false},
		// A delimiter has no length. The two bytes behind it, here those of SOD, read
		// as one that leads past the end of the file.
		{"an SOC", []byte{0xFF, 0x4F}, false, false},
		{"an EPH", []byte{0xFF, 0x92}, false, false},
		{"an EOC", []byte{0xFF, 0xD9}, false, false},
	}
	tried := 0
	for _, ht := range []bool{false, true} {
		mainHeader, parts := headerCutFile(t, ht, 0, 2, true)
		for _, f := range faults {
			for _, at := range []int{9, 17} { // tile 4's second, and the last of all
				for _, psot := range []string{"right", "past the end", "0"} {
					for _, eoc := range []bool{true, false} {
						// Every fault, Psot and ending comes up in one of thirteen.
						if tried++; underRaceDetector && tried%13 != 1 {
							continue
						}
						name := fmt.Sprintf("HT %v, %s, Psot %s, %d tile-parts behind, EOC %v", ht, f.name, psot, len(parts)-1-at, eoc)
						sot := len(tpJoin(mainHeader, parts[:at])) - 2
						bad := parts[at]
						bad.header = append(append([]byte{}, bad.header...), f.put...)
						all := append([]tpPart{}, parts...)
						all[at] = bad
						file := tpJoin(mainHeader, all)
						if f.noSOD {
							file[sot+12+len(bad.header)] = 0x12
						}
						switch psot {
						case "past the end":
							binary.BigEndian.PutUint32(file[sot+6:], uint32(len(file)+1000))
						case "0":
							binary.BigEndian.PutUint32(file[sot+6:], 0)
						}
						if !eoc {
							file = file[:len(file)-2]
						}
						says := fmt.Sprintf("tile %d: the header of tile-part %d", bad.tile, bad.index)
						kept := append([]tpPart{}, parts[:at]...)
						for _, p := range parts[at+1:] {
							if p.tile != bad.tile {
								kept = append(kept, p)
							}
						}
						missing := says
						if f.ranOut && psot != "right" && !eoc {
							says, kept, missing = "", parts[:at], ErrTruncated.Error()
						}
						if bad.index != 1 || bad.count != 2 {
							t.Fatalf("tile-part %d of %d", bad.index, bad.count)
						}
						checkHeaderVerdict(t, name, file, sot, says, tpJoin(mainHeader, kept), missing)
					}
				}
			}
		}
	}
}

// quotingFile is a file whose fifth tile has a comment in its header that holds the
// tile-part of the ninth of another picture, with sot where that header begins and
// sod where it ends.
func quotingFile(t *testing.T, ht bool) (file []byte, sot, sod int) {
	t.Helper()
	mainHeader, parts := headerCutFile(t, ht, 0, 2, false)
	_, others := headerCutFile(t, ht, 0x5A, 2, false)
	quote := tpJoin(nil, others[8:])
	quote = quote[:len(quote)-2]
	parts[4].header = append(append([]byte{}, parts[4].header...), commentOf(append(quote, "and more of the comment"...))...)
	sot = len(tpJoin(mainHeader, parts[:4])) - 2
	return tpJoin(mainHeader, parts), sot, sot + 12 + len(parts[4].header)
}

// TestACutInACommentEndsTheCodestream cuts a file at every byte of a tile-part
// header with a comment that quotes a tile-part of a tile behind it. A tolerant
// decode returned the comment's samples as that tile, and a strict one named what
// is wrong with the tile-part in the comment.
func TestACutInACommentEndsTheCodestream(t *testing.T) {
	tried := 0
	for _, ht := range []bool{false, true} {
		file, sot, sod := quotingFile(t, ht)
		whole := planes(t, file)
		for end := sot + 2; end < sod+2; end++ {
			if tried++; underRaceDetector && tried%29 != 1 {
				continue // the readers do the same at each of them
			}
			cut := file[:end:end]
			if lastTilePartEnd(cut) != end {
				t.Fatalf("cut to %d the file ends with the bytes of an EOC marker", end)
			}
			name := fmt.Sprintf("HT %v, cut to %d of the header at %d", ht, end-sot, sot)
			checkHeaderVerdict(t, name, cut, sot, "", file[:sot], "5 of the 9 tiles are not in the codestream (tile 4, 5, 6, 7, 8)")
			got, err := DecodeFloatConfig(bytes.NewReader(cut), &Config{Tolerance: Tolerant})
			if err != nil {
				t.Fatal(err)
			}
			for i, v := range got.Components[0] {
				tile := i/48/16*3 + i%48/16
				if tile < 4 && v != whole.Components[0][i] || tile >= 4 && v != got.Components[0][len(got.Components[0])-1] {
					t.Fatalf("%s: sample %d of tile %d is %v, and %v in the whole file", name, i, tile, v, whole.Components[0][i])
				}
			}
		}
	}
}

// TestACommentTooLongInAWholeFileIsNotACut is the other face of it: the same tile
// with a comment whose length leads past the end, and a Psot that does, in a file
// that ends with its EOC marker. The index held the four tiles in front and gave no
// error, where a decode has eight.
func TestACommentTooLongInAWholeFileIsNotACut(t *testing.T) {
	for _, ht := range []bool{false, true} {
		mainHeader, parts := headerCutFile(t, ht, 0, 2, false)
		kept := append(append([]tpPart{}, parts[:4]...), parts[5:]...)
		parts[4].header = append(append([]byte{}, parts[4].header...), commentOf([]byte("a comment"))...)
		file, sot := tpJoin(mainHeader, parts), len(tpJoin(mainHeader, parts[:4]))-2
		com := bytes.Index(file[sot:], []byte("a comment")) + sot - 6
		binary.BigEndian.PutUint16(file[com+2:], 0xFFFF)
		binary.BigEndian.PutUint32(file[sot+6:], uint32(len(file)+100000))
		checkHeaderVerdict(t, fmt.Sprintf("HT %v", ht), file, sot, "tile 4: the header of tile-part 0",
			tpJoin(mainHeader, kept), "1 of the 9 tiles have no tile-part that can be used")
	}
}

// TestACutInTheCommentOfP104 cuts a conformance codestream inside a comment of
// 65,535 bytes that quotes a codestream whole. Its tolerant decode was refused, for
// the tile-parts of that one were taken for ones out of their order.
func TestACutInTheCommentOfP104(t *testing.T) {
	dir, err := isoConformanceRoot()
	if err != nil {
		if os.Getenv("J2K_CONFORMANCE") == "required" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	cs, err := os.ReadFile(filepath.Join(dir, "input", "conformance", "p1_04.j2k"))
	if err != nil {
		t.Fatal(err)
	}
	const sot, com, comEnd = 14291, 14303, 14303 + 2 + 65535
	if !bytes.Equal(cs[sot:sot+2], []byte{0xFF, 0x90}) || codestream.Marker(binary.BigEndian.Uint16(cs[com:])) != codestream.COM || binary.BigEndian.Uint16(cs[com+2:]) != 65535 {
		t.Fatal("not the file this test is about")
	}
	front, err := DecodeFloatConfig(bytes.NewReader(cs[:sot]), &Config{Tolerance: Tolerant})
	if err != nil {
		t.Fatal(err)
	}
	tried := 0
	for end := com + 5; end < comEnd; end += 4001 {
		if tried++; underRaceDetector && tried%5 != 1 {
			continue
		}
		cut := cs[:end:end]
		if _, err := DecodeFloat(bytes.NewReader(cut)); !errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "tile 29: tile-part 0") {
			t.Errorf("cut to %d, strict: %v", end, err)
		}
		var rep Report
		got, err := DecodeFloatConfig(bytes.NewReader(cut), &Config{Tolerance: Tolerant, Report: &rep})
		if err != nil {
			t.Errorf("cut to %d, tolerant: %v", end, err)
			continue
		}
		requireSame(t, fmt.Sprintf("cut to %d", end), got, front)
		if len(rep.Tolerated) != 2 || !strings.Contains(rep.Tolerated[1].Error(), "35 of the 64 tiles are not in the codestream") {
			t.Errorf("cut to %d, tolerant: the report is %v", end, rep.Tolerated)
		}
	}
}

// lostQuote is a whole file whose fifth tile has a header that cannot be read, with
// a comment in it that holds the bytes of quote. sot is where that header begins.
func lostQuote(mainHeader []byte, parts []tpPart, quote []byte, tooLong bool) (file []byte, sot int) {
	all := append([]tpPart{}, parts...)
	seg := commentOf(quote)
	if tooLong {
		seg[2], seg[3] = 0xFF, 0xFF
	} else {
		seg = append(seg, 0xFF, 0x4F) // an SOC in front of SOD
	}
	all[4].header = append(append([]byte{}, parts[4].header...), seg...)
	return tpJoin(mainHeader, all), len(tpJoin(mainHeader, all[:4])) - 2
}

// TestWhatALostTilePartHoldsIsNotTheFiles holds defect 232. A tile-part ends where
// its Psot leads (A.4.2), and with a header that cannot be read too. A tolerant
// decode looked for tile-parts in it, and returned the one that a comment quotes as
// a tile behind, for the EOC marker of the quoted codestream ended the file. What the
// rule costs is a tile-part of the file that a Psot too large by the whole of it
// covers: it is left out, and listed.
func TestWhatALostTilePartHoldsIsNotTheFiles(t *testing.T) {
	for _, ht := range []bool{false, true} {
		mainHeader, parts := headerCutFile(t, ht, 0, 2, false)
		_, others := headerCutFile(t, ht, 0x5A, 2, false)
		rest := tpJoin(mainHeader, append(append([]tpPart{}, parts[:4]...), parts[5:]...))
		last := tpJoin(nil, others[8:])
		for name, quote := range map[string][]byte{
			"a tile-part and EOC":     last,
			"a tile-part and no EOC":  append(append([]byte{}, last[:len(last)-2]...), "more"...),
			"a codestream":            tpJoin(mainHeader, others),
			"its last two tile-parts": tpJoin(nil, others[7:]),
		} {
			for _, tooLong := range []bool{true, false} {
				name := fmt.Sprintf("HT %v, %s quoted, the comment too long %v", ht, name, tooLong)
				file, sot := lostQuote(mainHeader, parts, quote, tooLong)
				checkHeaderVerdict(t, name, file, sot, "tile 4: the header of tile-part 0", rest, "1 of the 9 tiles have no tile-part that can be used")
				var rep Report
				if _, err := DecodeFloatConfig(bytes.NewReader(file), &Config{Tolerance: Tolerant, Report: &rep}); err != nil || len(rep.Tolerated) != 2 {
					t.Errorf("%s: %v, and the report is %v, want the header and its tile", name, err, rep.Tolerated)
				}
			}
		}

		name := fmt.Sprintf("HT %v, a Psot that covers the next tile-part", ht)
		file, sot := lostQuote(mainHeader, parts, []byte("a comment"), false)
		next := sot + int(binary.BigEndian.Uint32(file[sot+6:]))
		binary.BigEndian.PutUint32(file[sot+6:], uint32(next-sot)+binary.BigEndian.Uint32(file[next+6:]))
		without := tpJoin(mainHeader, append(append([]tpPart{}, parts[:4]...), parts[6:]...))
		checkHeaderVerdict(t, name, file, sot, "tile 4: the header of tile-part 0", without, "1 of the 9 tiles are not in the codestream (tile 5)")
		var rep Report
		if _, err := DecodeFloatConfig(bytes.NewReader(file), &Config{Tolerance: Tolerant, Report: &rep}); err != nil || len(rep.Tolerated) != 3 {
			t.Errorf("%s: %v, and the report is %v, want the header, its tile and the one covered", name, err, rep.Tolerated)
		}
	}
}

// TestAQuoteBehindALostHeaderOfAWrongPsot holds what is not told apart: with a Psot
// that leads nowhere as well, a tile-part that a comment quotes with an EOC marker
// behind it reads as the last of the file. It is returned as the tile it names, and
// the tiles behind the comment are listed as not there (the comment of Tolerant).
func TestAQuoteBehindALostHeaderOfAWrongPsot(t *testing.T) {
	for _, ht := range []bool{false, true} {
		mainHeader, parts := headerCutFile(t, ht, 0, 2, false)
		_, others := headerCutFile(t, ht, 0x5A, 2, false)
		file, sot := lostQuote(mainHeader, parts, tpJoin(nil, others[8:]), true)
		binary.BigEndian.PutUint32(file[sot+6:], uint32(len(file)+100000))
		rest := tpJoin(mainHeader, append(append([]tpPart{}, parts[:4]...), others[8]))
		checkHeaderVerdict(t, fmt.Sprintf("HT %v", ht), file, sot, "tile 4: the header of tile-part 0", rest,
			"3 of the 9 tiles are not in the codestream (tile 5, 6, 7)")
	}
}
