package jpeg2000

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"reflect"
	"strings"
	"testing"
)

// A codestream with more tiles than it has bytes for tile-parts of is one cut
// short, or one whose other tiles hold no sample (defect 229). Every decode used
// to refuse both for their length, tolerant or not, and not as cut short.

// manyTiles is images of side by side samples in tiles of 4x4, one for each kind of
// sample a decode returns.
func manyTiles(t *testing.T, side int) map[string][]byte {
	t.Helper()
	gray := image.NewGray(image.Rect(0, 0, side, side))
	ints := &Int16Image{Width: side, Height: side, Components: [][]int16{make([]int16, side*side)}}
	halfs := &HalfImage{Width: side, Height: side, Components: [][]uint16{make([]uint16, side*side)}}
	for i := range gray.Pix {
		x, y := i%side, i/side
		gray.Pix[i] = uint8(x*37 + y*91 + x*y)
		ints.Components[0][i] = int16((x*37+y*91)%4000 - 2000)
		halfs.Components[0][i] = uint16(0x3000 + (x*37+y*91)%0x0C00)
	}
	opts := &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 2, TileSize: image.Pt(4, 4)}
	var g, i, h bytes.Buffer
	if err := errors.Join(Encode(&g, gray, opts), EncodeInt16(&i, ints, opts), EncodeHalf(&h, halfs, opts)); err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{"gray": g.Bytes(), "int16": i.Bytes(), "half": h.Bytes()}
}

// cutAt is what a cut leaves of a file of one tile-part a tile, in tile order.
type cutAt struct {
	whole, begun int  // tile-parts that are whole, and those with a whole header
	inside       bool // the cut is in a tile-part, or in the EOC marker
}

func cutOf(parts []wireTilePart, n int) cutAt {
	var at cutAt
	for _, p := range parts {
		switch {
		case p.start+p.length <= n:
			at.whole++
			at.begun++
		case p.start+14 <= n:
			at.begun++
			at.inside = true
		case p.start < n:
			at.inside = true
		}
	}
	last := parts[len(parts)-1]
	at.inside = at.inside || n == last.start+last.length+1
	return at
}

// checkCutReport holds a report to the tile-part the cut is in and the tiles
// that are not there.
func checkCutReport(t *testing.T, name string, at cutAt, tiles int, report []error) {
	t.Helper()
	var wants []string
	if at.inside {
		wants = append(wants, "")
	}
	if n := tiles - at.begun; n > 0 {
		wants = append(wants, fmt.Sprintf("%d of the %d tiles are not in the codestream (tile %d", n, tiles, at.begun))
	}
	if len(report) != len(wants) {
		t.Errorf("%s: the report is %v, want %d entries", name, report, len(wants))
		return
	}
	for i, want := range wants {
		if !errors.Is(report[i], ErrTruncated) || !strings.Contains(report[i].Error(), want) {
			t.Errorf("%s: entry %d is %v, want one that says %q and is ErrTruncated", name, i, report[i], want)
		}
	}
}

// TestACutFileOfManyTilesIsCutShort cuts a file of 64 tiles at every byte from
// its second tile-part on. By default each is cut short but the one that lacks
// the EOC marker alone. A tolerant decode returns every one, with the tiles in
// front of the cut as they were, and lists the tiles that are not there.
func TestACutFileOfManyTilesIsCutShort(t *testing.T) {
	cs := manyTiles(t, 32)["gray"]
	parts, _ := walkCodestream(t, cs)
	if len(parts) != 64 {
		t.Fatalf("%d tile-parts, want 64", len(parts))
	}
	whole := planes(t, cs)
	end := parts[63].start + parts[63].length
	tried, read, short := 0, 0, 0
	for n := parts[1].start; n < len(cs); n++ {
		if tried++; underRaceDetector && tried%11 != 1 && n < end-1 {
			continue
		}
		name, at := fmt.Sprintf("cut to %d bytes", n), cutOf(parts, n)
		_, err := DecodeFloatConfig(bytes.NewReader(cs[:n]), &Config{Tolerance: Strict})
		switch {
		case at.whole == 64 && !at.inside && err == nil:
			read++
		case (at.whole < 64 || at.inside) && errors.Is(err, ErrTruncated):
			short++
		default:
			t.Errorf("%s, with %d of the 64 tiles: %v", name, at.whole, err)
		}
		var rep Report
		got, err := DecodeFloatConfig(bytes.NewReader(cs[:n]), &Config{Tolerance: Tolerant, Report: &rep})
		if err != nil {
			t.Errorf("%s, tolerant: %v", name, err)
			continue
		}
		checkCutReport(t, name, at, 64, rep.Tolerated)
		for i, v := range got.Components[0] {
			if tile := i/32/4*8 + i%32/4; tile < at.whole && v != whole.Components[0][i] {
				t.Errorf("%s, tolerant: sample %d, of tile %d, is %v, and %v in the whole file", name, i, tile, v, whole.Components[0][i])
				break
			}
		}
		if t.Failed() {
			return // the other cuts say the same
		}
	}
	if read != 1 || short < 200 {
		t.Errorf("%d cuts were read and %d cut short", read, short)
	}
}

// TestEveryReaderOfACutFileOfManyTiles gives cuts of the files of each kind of
// sample to every reader. Those that read headers alone describe the image. The two
// packet functions list the packets of a tile that is not there as absent, so to
// them a file cut between tile-parts is no error.
func TestEveryReaderOfACutFileOfManyTiles(t *testing.T) {
	entries := decodeEntries(image.Rect(3, 3, 41, 37))
	files, tried := manyTiles(t, 64), 0
	for _, kind := range []string{"gray", "int16", "half"} {
		cs := files[kind]
		parts, _ := walkCodestream(t, cs)
		decodes := map[string]bool{}
		for reader, run := range entries {
			_, _, err := run(cs, Strict)
			decodes[reader] = err == nil
		}
		second, last := parts[1].start, parts[255].start
		// Behind a tile-part, in the header of one and in its data, with few of the
		// tiles, half of them, and all but one.
		for _, n := range []int{second, second + 5, second + 15, parts[128].start, parts[128].start + 15, last, last + 5} {
			if tried++; underRaceDetector && tried%2 != 1 {
				continue
			}
			at := cutOf(parts, n)
			name := fmt.Sprintf("%s, cut to %d of %d bytes", kind, n, len(cs))
			decoded := 0
			for reader, run := range entries {
				if !decodes[reader] {
					continue // it does not return samples of this kind
				}
				decoded++
				if _, _, err := run(cs[:n], Strict); !errors.Is(err, ErrTruncated) {
					t.Errorf("%s: %s, strict: %v, want ErrTruncated", name, reader, err)
				}
				_, report, err := run(cs[:n], Tolerant)
				if err != nil {
					t.Errorf("%s: %s, tolerant: %v", name, reader, err)
				} else if report != nil {
					checkCutReport(t, name+": "+reader, at, 256, report)
				}
			}
			if decoded < 6 {
				t.Fatalf("%s: %d readers decode the whole file", name, decoded)
			}
			for _, tol := range []Tolerance{Strict, Tolerant} {
				name := fmt.Sprintf("%s, default %d", name, tol)
				func() {
					SetDefaultTolerance(tol)
					defer SetDefaultTolerance(0)
					for _, e := range layoutEntryPoints {
						if err := e.run(cs[:n]); at.inside && tol == Strict != errors.Is(err, ErrTruncated) || (!at.inside || tol == Tolerant) && err != nil {
							t.Errorf("%s: %s: %v", name, e.name, err)
						}
					}
					if _, err := NewProgressiveDecoderFromCodestream(cs[:n]); err != nil {
						t.Errorf("%s: NewProgressiveDecoderFromCodestream: %v", name, err)
					}
					sameHeaders(t, name, cs[:n], cs)
				}()
			}
		}
	}
}

// sameHeaders holds what reads the headers alone to saying the same of two files.
func sameHeaders(t *testing.T, name string, file, control []byte) {
	t.Helper()
	got, err := DecodeMetadata(bytes.NewReader(file))
	want, wantErr := DecodeMetadata(bytes.NewReader(control))
	if err != nil || wantErr != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%s: DecodeMetadata: %+v, %v; want %+v, %v", name, got, err, want, wantErr)
	}
	c, _, err := image.DecodeConfig(bytes.NewReader(file))
	wantC, _, wantErr := image.DecodeConfig(bytes.NewReader(control))
	if fmt.Sprint(err) != fmt.Sprint(wantErr) || !reflect.DeepEqual(c, wantC) {
		t.Errorf("%s: image.DecodeConfig: %+v, %v; want %+v, %v", name, c, err, wantC, wantErr)
	}
}

// TestTilesWithNoSampleNeedNoTilePart reads a file of 256 tiles with tile-parts of
// the four that hold a sample, too short for one of each. OpenJPH wrote it with all
// of them, and every reader says of the one what it says of the other. The samples
// are those opj_decompress and ojph_expand write (testdata/README).
func TestTilesWithNoSampleNeedNoTilePart(t *testing.T) {
	sparse, all := oracleFile(t, "sparse-tiles.j2c"), oracleFile(t, "sparse-tiles-all.j2c")
	parts, _ := walkCodestream(t, all)
	held := map[int]bool{0: true, 8: true, 128: true, 136: true}
	if len(parts) != 256 || !bytes.Equal(sparse, withoutParts(all, parts, true, func(p wireTilePart) bool { return !held[p.tile] })) {
		t.Fatal("sparse-tiles.j2c is not sparse-tiles-all.j2c without the tile-parts that hold no sample")
	}
	read := 0
	for reader, run := range decodeEntries(image.Rect(3, 3, 13, 11)) {
		for _, tol := range []Tolerance{Strict, Tolerant} {
			got, report, err := run(sparse, tol)
			want, _, wantErr := run(all, tol)
			if fmt.Sprint(err) != fmt.Sprint(wantErr) || !reflect.DeepEqual(got, want) {
				t.Errorf("%s, tolerance %d: %v, and %v with every tile-part, or not the same samples", reader, tol, err, wantErr)
			}
			if len(report) != 0 {
				t.Errorf("%s, tolerance %d: the report is %v", reader, tol, report)
			}
			if err == nil {
				read++
			}
		}
	}
	if read < 16 {
		t.Errorf("%d decodes read the file", read)
	}
	img := planes(t, sparse)
	for i, v := range img.Components[0] {
		if want := []float32{90, 127, 170, 207}[i/16/8*2+i%16/8]; v != want {
			t.Fatalf("sample %d is %v, want %v", i, v, want)
		}
	}
	for _, tol := range []Tolerance{Strict, Tolerant} {
		func() {
			SetDefaultTolerance(tol)
			defer SetDefaultTolerance(0)
			name := fmt.Sprintf("default %d", tol)
			sameHeaders(t, name, sparse, all)
			got, err := ExtractPackets(sparse)
			want, wantErr := ExtractPackets(all)
			if err != nil || wantErr != nil || len(got) != 4 || !reflect.DeepEqual(got, want) {
				t.Errorf("%s: ExtractPackets: %v, %v; want %v, %v", name, got, err, want, wantErr)
			}
			idx, err := BuildPacketIndex(sparse)
			if err != nil || idx.Len() != 4 {
				t.Errorf("%s: BuildPacketIndex: %v", name, err)
			}
			// It takes no subsampled components.
			_, err = NewProgressiveDecoderFromCodestream(sparse)
			_, wantErr = NewProgressiveDecoderFromCodestream(all)
			if !errors.Is(err, ErrUnsupportedFeature) || err.Error() != wantErr.Error() {
				t.Errorf("%s: NewProgressiveDecoderFromCodestream: %v, want %v", name, err, wantErr)
			}
		}()
	}

	// Without one of the four it is cut short, and that tile alone is named.
	lost := withoutParts(all, parts, true, func(p wireTilePart) bool { return !held[p.tile] || p.tile == 128 })
	const says = "1 of the 256 tiles are not in the codestream (tile 128)"
	if _, err := Decode(bytes.NewReader(lost)); !errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), says) {
		t.Errorf("without tile 128: %v, want %q", err, says)
	}
	var rep Report
	if _, err := DecodeConfig(bytes.NewReader(lost), &Config{Tolerance: Tolerant, Report: &rep}); err != nil {
		t.Errorf("without tile 128, tolerant: %v", err)
	}
	requireReport(t, "without tile 128", rep, says)
}
