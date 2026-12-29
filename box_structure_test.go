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

// boxForm is a file with its boxes in one form, and what every reader makes of
// it. A form with nothing in says is read, as reads is. Any other is refused by
// each strict reader with one error, which says that and wraps kind, or neither
// ErrTruncated nor ErrUnsupportedFeature where kind is nil. A tolerant one lists
// what listed says, in that order and no more, and returns what reads holds; or,
// where listed is empty, it refuses the file as a strict one does.
type boxForm struct {
	name   string
	file   []byte
	says   string
	kind   error
	listed []string
	reads  []byte // a file every strict reader reads
}

// boxBase is the boxes of a file that the forms are made of.
type boxBase struct {
	name                string
	jp2, jpx, hdr, code jp2Child
	entries             []areaEntry // the decodes that read its samples
}

// boxBases are a palette file, whose picture is another one without its header
// box, and one of signed samples, for DecodeInt16.
func boxBases(t *testing.T) []boxBase {
	t.Helper()
	pal := boxBase{name: "a palette file", entries: []areaEntry{areaImage, areaCost, areaFloat}}
	for _, c := range splitJP2(t, readOracle(t, "pclr.jp2")) {
		switch c.typ {
		case "jp2h":
			pal.hdr = c
		case "jp2c":
			pal.code = c
		}
	}
	cs := readOracleBytes(t, "testdata/int16/opj_s12.j2k")
	signed := boxBase{name: "a file of signed samples", hdr: jp2hBox(t, cs), code: jp2Child{"jp2c", cs}, entries: []areaEntry{areaFloat, areaInt16}}
	bases := []boxBase{pal, signed}
	for i := range bases {
		bases[i].jp2, bases[i].jpx = ftypBox("jp2 ", "jp2 "), ftypBox("jpx ", "jpx ")
	}
	return bases
}

// checkForms holds every reader to one verdict on each form: every decode, whole,
// reduced and in an area, the two that read the headers alone, by Config and by
// the program's default.
func checkForms(t *testing.T, forms func(b boxBase) []boxForm) {
	t.Helper()
	t.Cleanup(func() { SetDefaultTolerance(0) })
	for _, base := range boxBases(t) {
		for _, f := range forms(base) {
			t.Run(base.name+"/"+f.name, func(t *testing.T) { f.check(t, base) })
		}
	}
}

func (f boxForm) check(t *testing.T, base boxBase) {
	// The image package knows a file by its signature box.
	sniffed := bytes.HasPrefix(f.file, jp2Signature)
	text := ""
	refused := func(how string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), f.says) ||
			errors.Is(err, ErrTruncated) != (f.kind == ErrTruncated) || errors.Is(err, ErrUnsupportedFeature) != (f.kind == ErrUnsupportedFeature) {
			t.Errorf("%s: %v, want one that says %q and wraps %v", how, err, f.says, f.kind)
			return
		}
		said := strings.TrimPrefix(err.Error(), "reading format: ")
		if text == "" {
			text = said
		}
		if said != text {
			t.Errorf("%s says %q, and another reader %q", how, said, text)
		}
	}

	SetDefaultTolerance(Strict)
	for _, e := range fileDecodes {
		if e.name == "image.DecodeConfig" && !sniffed {
			continue
		}
		err := e.run(f.file)
		if f.says != "" {
			refused(e.name, err)
			continue
		}
		// Some do not return the samples of this base, whatever its boxes.
		if want := e.run(f.reads); (err == nil) != (want == nil) {
			t.Errorf("%s: %v, and of the file it is to be read as: %v", e.name, err, want)
		}
	}

	area := image.Rect(0, 0, 8, 8)
	for _, e := range base.entries {
		for how, cfg := range map[string]Config{"whole": {}, "reduced": {ReduceResolution: 1}, "an area": {DecodeArea: &area}} {
			how = e.name + ", " + how
			var want areaPlanes
			if f.reads != nil {
				var err error
				if want, err = e.decode(f.reads, &cfg); err != nil {
					t.Fatalf("%s, the file it is to be read as: %v", how, err)
				}
			}
			strict, tolerant := cfg, cfg
			strict.Tolerance = Strict
			got, err := e.decode(f.file, &strict)
			if f.says != "" {
				refused(how, err)
			} else if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %v, or not the samples of the file it is to be read as", how, err)
			}

			var report Report
			tolerant.Tolerance, tolerant.Report = Tolerant, &report
			got, err = e.decode(f.file, &tolerant)
			how += ", tolerant"
			if f.says != "" && len(f.listed) == 0 {
				refused(how, err)
				continue
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %v, or not the samples of the file it is to be read as", how, err)
			}
			said := len(report.Tolerated) == len(f.listed)
			for i := 0; said && i < len(f.listed); i++ {
				said = strings.Contains(report.Tolerated[i].Error(), f.listed[i])
			}
			if !said {
				t.Errorf("%s: the report holds %q, want %q", how, report.Tolerated, f.listed)
			}
		}
	}

	SetDefaultTolerance(Tolerant)
	defer SetDefaultTolerance(Strict)
	for name, read := range map[string]func([]byte) (any, error){
		"image.Decode": func(b []byte) (any, error) { img, _, err := image.Decode(bytes.NewReader(b)); return img, err },
		"image.DecodeConfig": func(b []byte) (any, error) {
			c, _, err := image.DecodeConfig(bytes.NewReader(b))
			return [3]any{c.Width, c.Height, reflect.TypeOf(c.ColorModel)}, err
		},
		"DecodeMetadata": func(b []byte) (any, error) { return DecodeMetadata(bytes.NewReader(b)) },
	} {
		if name != "DecodeMetadata" && !sniffed {
			continue
		}
		got, err := read(f.file)
		name += " under a tolerant default"
		if f.says != "" && len(f.listed) == 0 {
			refused(name, err)
			continue
		}
		want, wantErr := read(f.reads)
		if (err == nil) != (wantErr == nil) || err == nil && !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v and %v, or not what it says of the file it is to be read as", name, err, wantErr)
		}
	}
}

// signatureBox is the box every file starts with.
var signatureBox = jp2Child{"jP  ", []byte("\r\n\x87\n")}

// TestASecondSignatureBoxIsMalformed: "all files shall contain one and only one
// JPEG 2000 Signature box" (T.800 I.5.1). opj_decompress 2.5.4 refuses a second
// one wherever it is. Only a file that ext judges, a JPX file, is read behind its
// codestream, so only there is one behind it refused.
func TestASecondSignatureBoxIsMalformed(t *testing.T) {
	const second = "jpeg2000: the file holds more than one signature box (jP); T.800 I.5.1 allows one"
	sig := signatureBox
	checkForms(t, func(b boxBase) []boxForm {
		var forms []boxForm
		for _, ftyp := range []jp2Child{b.jp2, b.jpx} {
			whole := jp2File(ftyp, b.hdr, b.code)
			brand := string(ftyp.body[:3])
			refused := func(name string, faults int, boxes ...jp2Child) {
				forms = append(forms, boxForm{name: name + " in a " + brand + " file", file: jp2File(boxes...), says: second,
					listed: []string{second, second}[:faults], reads: whole})
			}
			refused("directly behind the first", 1, sig, ftyp, b.hdr, b.code)
			refused("behind the file type box", 1, ftyp, sig, b.hdr, b.code)
			refused("in front of the codestream", 1, ftyp, b.hdr, sig, b.code)
			refused("two more", 2, ftyp, sig, b.hdr, sig, b.code)
			behind := jp2File(ftyp, b.hdr, b.code, sig)
			if brand == "jpx" {
				refused("behind the codestream", 1, ftyp, b.hdr, b.code, sig)
			} else {
				forms = append(forms, boxForm{name: "behind the codestream, which is not read, in a jp2 file", file: behind, reads: whole})
			}
			forms = append(forms, boxForm{name: "one, in a " + brand + " file", file: whole, reads: whole})
		}
		return forms
	})
}

// TestTheFileTypeBoxIsTheSecondAndTheOnlyOne: the file type box "shall
// immediately follow the JPEG 2000 Signature box", there is "one and only one",
// and it is two fields and a list, each of four bytes (T.800 I.5.2, Table I.4).
// opj_decompress 2.5.4 refuses a file that has it otherwise. A file read without
// its own is read by the rules of a JP2 file, so a JPH file loses the color that
// only its format has, and its picture is another one. Only a file that ext
// judges is read behind its codestream, so only there is a second one refused.
func TestTheFileTypeBoxIsTheSecondAndTheOnlyOne(t *testing.T) {
	const (
		notSecond = "jpeg2000: the box behind the signature box is not the file type box (ftyp); T.800 I.5.2 requires it there"
		second    = "jpeg2000: the file holds more than one file type box (ftyp); T.800 I.5.2 allows one"
		length    = "bytes of contents; T.800 I.5.2 requires 8, and 4 for each entry of its list"
	)
	checkForms(t, func(b boxBase) []boxForm {
		uuid := jp2Child{"uuid", make([]byte, 16)}
		whole := jp2File(b.jp2, b.hdr, b.code)
		var forms []boxForm
		refused := func(name string, reads []byte, listed []string, boxes ...jp2Child) {
			says := listed[0]
			if reads == nil {
				listed = nil
			}
			forms = append(forms, boxForm{name: name, file: jp2File(boxes...), says: says, listed: listed, reads: reads})
		}
		one := func(s string) []string { return []string{s} }
		refused("missing", whole, one(notSecond), b.hdr, b.code)
		refused("behind the header box", whole, one(notSecond), b.hdr, b.jp2, b.code)
		refused("behind the header box, in a jpx file", whole, one(notSecond), b.hdr, b.jpx, b.code)
		refused("behind another box, in a jpx file", whole, one(notSecond), uuid, b.jpx, b.code, b.hdr)
		refused("behind the codestream", whole, one(notSecond), b.hdr, b.code, b.jp2)
		refused("twice", whole, one(second), b.jp2, b.jp2, b.hdr, b.code)
		refused("three times", whole, []string{second, second}, b.jp2, b.jp2, b.hdr, b.jp2, b.code)
		refused("behind another box and twice", whole, []string{notSecond, second}, uuid, b.jp2, b.jp2, b.hdr, b.code)
		refused("again behind the codestream of a jpx file", whole, one(second), b.jpx, b.hdr, b.code, b.jpx)
		for _, ftyp := range []jp2Child{b.jp2, b.jpx} {
			for _, n := range []int{0, 4, 7, 9, 11, 13, 15} {
				reads := whole
				if n < 8 {
					reads = nil
				}
				cut := append(append([]byte(nil), ftyp.body...), 0, 0, 0)[:n]
				refused(fmt.Sprintf("%s, of %d bytes", ftyp.body[:3], n), reads, one(length), jp2Child{"ftyp", cut}, b.hdr, b.code)
			}
		}
		read := func(name string, boxes ...jp2Child) {
			forms = append(forms, boxForm{name: name, file: jp2File(boxes...), reads: whole})
		}
		read("in its place", b.jp2, uuid, b.hdr, b.code)
		read("in its place, in a jpx file", b.jpx, uuid, b.hdr, b.code)
		read("with no list", jp2Child{"ftyp", b.jp2.body[:8]}, b.hdr, b.code)
		read("with a long list", ftypBox("jp2 ", "jp2 ", "J2P0", "abcd"), b.hdr, b.code)
		read("again behind the codestream of a jp2 file, which is not read", b.jp2, b.hdr, b.code, b.jp2)
		return forms
	})

	// The rules of a JP2 file ignore a color of METH 5 (T.800 Table I.9), as if
	// the box were not there.
	var cs []byte
	for _, c := range splitJP2(t, readOracle(t, "sycc.jp2")) {
		if c.typ == "jp2c" {
			cs = c.body
		}
	}
	points := parameterizedColr(1, 13, 5, true)
	jph := colorFile(t, "jph ", cs, points)
	asJP2 := colorFile(t, "jp2 ", cs, points)
	own, err := Decode(bytes.NewReader(jph))
	if err != nil {
		t.Fatal(err)
	}
	other, err := Decode(bytes.NewReader(asJP2))
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(own, other) {
		t.Fatal("the two formats give one picture, so the file below shows nothing")
	}
	boxes := splitJP2(t, jph)
	base := boxBase{entries: []areaEntry{areaImage, areaCost, areaFloat}}
	boxForm{name: "a JPH file without its own", file: joinJP2(append(boxes[:1:1], boxes[2:]...)), says: notSecond, listed: []string{notSecond}, reads: asJP2}.check(t, base)
	boxForm{name: "a JPH file, then one of a JP2 file", file: joinJP2(append(append(boxes[:2:2], ftypBox("jp2 ", "jp2 ")), boxes[2:]...)), says: second, listed: []string{second}, reads: asJP2}.check(t, base)
}

// TestEveryWayOutOfTheWalkAsksForTheImageHeaderBox: a JPX file whose JP2 header
// box has no image header box (T.800 I.5.3.1) has that fault whatever else is
// wrong with it, and a tolerant decode lists both, as it does of a JP2 file. A
// strict one returns the one it comes to first: the image header box may be
// behind the codestream (T.801 M.11.6), so what is wrong there comes before. Where
// nothing else is wrong the file is not told from one cut in front of that box.
func TestEveryWayOutOfTheWalkAsksForTheImageHeaderBox(t *testing.T) {
	const none = "jpeg2000: " + noImageHeader
	checkForms(t, func(b boxBase) []boxForm {
		inner := splitJP2(t, b.hdr.body)
		ihdr := jp2Child{"jpch", joinJP2(inner[:1])}
		bare := jp2Child{"jp2h", joinJP2(inner[1:])}
		uuid := jp2Child{"uuid", make([]byte, 16)}
		whole := jp2File(b.jpx, b.hdr, b.code)
		short := []byte("\x00\x00\x00\x04uuid")
		cut := func(file []byte) []byte { return file[:len(file)-3] }
		const box, long = `behind the codestream: invalid box length: a "uuid" box of 4 bytes`, `the file ends inside its "jplh" box`
		return []boxForm{
			{name: "the end of the file", file: jp2File(b.jpx, bare, b.code), says: noneInHeaderBox, kind: ErrTruncated, listed: []string{noneInHeaderBox}, reads: whole},
			{name: "a box cut short that is stepped over", file: cut(jp2File(b.jpx, bare, b.code, uuid)), says: noneInHeaderBox, kind: ErrTruncated, listed: []string{noneInHeaderBox}, reads: whole},
			{name: "a codestream to the end of the file", file: statedLength(t, jp2File(b.jpx, bare, b.code), "jp2c", 0, false), says: noneInHeaderBox, listed: []string{noneInHeaderBox}, reads: whole},
			{name: "a box of LBox 4", file: append(jp2File(b.jpx, bare, b.code), short...), says: box, listed: []string{box, none}, reads: whole},
			{name: "a box cut short that is read", file: cut(jp2File(b.jpx, bare, b.code, jp2Child{"jplh", make([]byte, 16)})), says: long, kind: ErrTruncated, listed: []string{long, none}, reads: whole},
			{name: "a codestream box past the end of the file", file: statedLength(t, jp2File(b.jpx, bare, b.code), "jp2c", uint64(len(b.code.body)+9), false),
				says: "the codestream box is", kind: ErrTruncated, listed: []string{"the codestream box is", none}, reads: whole},
			{name: "a box of LBox 4, and one in the codestream header box", file: append(jp2File(b.jpx, bare, ihdr, b.code), short...), says: box, listed: []string{box}, reads: whole},
			{name: "one in the codestream header box behind", file: jp2File(b.jpx, bare, b.code, ihdr), reads: whole},
		}
	})
}

// TestAJPXFileHasAnImageHeaderBox holds defect 207. A JPX file may leave out its
// JP2 header box (T.801 M.11.5), and its image header box is in a codestream
// header box then (M.11.6, Table M.13). One with neither was read with no error,
// and that is what is left of a file whose header box is behind its codestream
// and lost: a palette file came back as its indices, in gray. Bytes too few for
// the length and type of a box end the file in silence, and so does a box that is
// stepped over, as long as the file has its image header box. A fault that is
// named and may hide it is the only one listed.
func TestAJPXFileHasAnImageHeaderBox(t *testing.T) {
	checkForms(t, func(b boxBase) []boxForm {
		inner := splitJP2(t, b.hdr.body)
		jpch := jp2Child{"jpch", joinJP2(inner[:1])}
		uuid := jp2Child{"uuid", make([]byte, 16)}
		alone, behind := jp2File(b.jpx, b.code), jp2File(b.jpx, b.code, b.hdr)
		front := jp2File(b.jpx, b.hdr, b.code)
		// The samples of the codestream, with no color. The size is in the file
		// twice, and the codestream's is what is used.
		bare := jp2File(b.jpx, jp2Child{"jp2h", joinJP2(inner[:1])}, b.code)
		one := []string{noHeaderBoxes}
		const four, cut = `a "uuid" box of 4 bytes`, "the codestream box is"
		short := []byte("\x00\x00\x00\x04uuid")
		inUUID := statedLength(t, jp2File(b.jpx, b.code, uuid, b.hdr), "uuid", uint64(len(uuid.body)+16), false)
		forms := []boxForm{
			{name: "none", file: alone, says: noHeaderBoxes, kind: ErrTruncated, listed: one, reads: bare},
			{name: "a codestream header box without one", file: jp2File(b.jpx, jp2Child{"jpch", joinJP2([]jp2Child{{"lbl ", []byte("one")}})}, b.code), says: noHeaderBoxes, kind: ErrTruncated, listed: one, reads: bare},
			{name: "one in a codestream header box", file: jp2File(b.jpx, jpch, b.code), reads: bare},
			{name: "one in a codestream header box behind", file: jp2File(b.jpx, b.code, uuid, jpch), reads: bare},
			{name: "one in a codestream header box, and stray bytes", file: append(jp2File(b.jpx, jpch, b.code), 0, 0, 0), reads: bare},
			{name: "the header box behind a box that is 8 bytes too long", file: inUUID, says: noHeaderBoxes, kind: ErrTruncated, listed: one, reads: bare},
			// No more of the file would be a header box, so it is not cut short.
			{name: "a box to the end of the file", file: append(jp2File(b.jpx, b.code), "\x00\x00\x00\x00uuid0123"...), says: noHeaderBoxes, listed: one, reads: bare},
			{name: "a box of LBox 4", file: append(jp2File(b.jpx, b.code), short...), says: four, listed: []string{four}, reads: bare},
			{name: "a codestream box past the end of the file", file: statedLength(t, alone, "jp2c", uint64(len(b.code.body)+9), false), says: cut, kind: ErrTruncated, listed: []string{cut}, reads: bare},
			{name: "the file ends behind the length and type of its header box", file: behind[:len(alone)+8], says: `inside its "jp2h" box`, kind: ErrTruncated, listed: []string{`inside its "jp2h" box`}, reads: bare},
		}
		for n := 1; n < 8; n++ {
			header := behind[len(alone) : len(alone)+n]
			forms = append(forms,
				boxForm{name: fmt.Sprintf("the file ends %d bytes into its header box", n), file: behind[:len(alone)+n], says: noHeaderBoxes, kind: ErrTruncated, listed: one, reads: bare},
				boxForm{name: fmt.Sprintf("the file ends %d bytes into a box behind its header box", n), file: append(front[:len(front):len(front)], header...), reads: front})
		}
		return forms
	})
}

// TestAFileCutAnywhereIsCutShortOrRead: a file that ends before a box it must have
// is cut short as far as a reader can tell, so a caller that waits for more of
// the file on ErrTruncated comes to the whole of it from any byte. Every proper
// prefix of a JP2 file, of a JPX file whose only header box is behind its
// codestream, and of one whose header box is in front and whose image header box
// is in a codestream header box behind, is that in every strict reader, or it has all that is required and
// is read as the whole file is. The two that read the headers alone come to that
// in a JP2 file at the end of the codestream's main header (defect 123). The image
// package does not know a file by fewer than its first 12 bytes.
func TestAFileCutAnywhereIsCutShortOrRead(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := range src.Pix {
		src.Pix[i] = byte(i * 37)
		if i%4 == 3 {
			src.Pix[i] = 255
		}
	}
	var cs bytes.Buffer
	if err := Encode(&cs, src, &Options{Format: FormatJ2K, Lossless: true}); err != nil {
		t.Fatal(err)
	}
	inner := splitJP2(t, colorFile(t, "jp2 ", cs.Bytes(), enumColr(18))) // sYCC
	hdr, code := inner[2], inner[3]
	uuid := jp2Child{"uuid", make([]byte, 16)}
	inHeader := splitJP2(t, hdr.body)
	bare, jpch := jp2Child{"jp2h", joinJP2(inHeader[1:])}, jp2Child{"jpch", joinJP2(inHeader[:1])}
	picture := func(f []byte) (any, error) { return Decode(bytes.NewReader(f)) }
	if stored, err := picture(code.body); err != nil {
		t.Fatal(err)
	} else if converted, err := picture(jp2File(ftypBox("jp2 ", "jp2 "), hdr, code)); err != nil || reflect.DeepEqual(stored, converted) {
		t.Fatalf("the header box changes nothing, so a prefix cannot show that it was read (%v)", err)
	}

	for name, c := range map[string]struct {
		boxes    []jp2Child
		required int // the boxes up to the last one that is required
	}{
		"a JP2 file": {[]jp2Child{ftypBox("jp2 ", "jp2 "), uuid, hdr, uuid, code, uuid}, 5},
		"a JPX file": {[]jp2Child{ftypBox("jpx ", "jpx "), uuid, code, uuid, hdr, uuid}, 5},
		"a JPX file with its image header box behind": {[]jp2Child{ftypBox("jpx ", "jpx "), bare, uuid, code, uuid, jpch, uuid}, 6},
	} {
		whole, required := jp2File(c.boxes...), len(jp2File(c.boxes[:c.required]...))
		type reader struct {
			name string
			read func(f []byte) (any, error)
		}
		readers := []reader{
			{"the picture", picture},
			{"DecodeMetadata", func(f []byte) (any, error) { return DecodeMetadata(bytes.NewReader(f)) }},
			{"image.DecodeConfig", func(f []byte) (any, error) {
				c, _, err := image.DecodeConfig(bytes.NewReader(f))
				return [2]int{c.Width, c.Height}, err
			}},
		}
		for _, e := range fileDecodes {
			run := e.run
			readers = append(readers, reader{e.name, func(f []byte) (any, error) { return nil, run(f) }})
		}
		for _, r := range readers {
			want, wantErr := r.read(whole)
			headers := name == "a JP2 file" && (r.name == "DecodeMetadata" || r.name == "image.DecodeConfig")
			for n := 1; n < len(whole); n++ {
				got, err := r.read(whole[:n])
				switch {
				case n < 12 && err == image.ErrFormat:
				case errors.Is(err, ErrTruncated) && n < required:
				case (n >= required || headers && err == nil) && fmt.Sprint(err) == fmt.Sprint(wantErr) && reflect.DeepEqual(got, want):
				default:
					t.Errorf("%s, the first %d of %d bytes, %d of them required, %s: %v, or not what the whole file gives", name, n, len(whole), required, r.name, err)
				}
			}
		}
	}
}

// TestWhatIsBehindACodestreamThatDoesNotEndIsNotKnown holds defect 208. In a JPX
// file whose codestream box states a length a little off, the box behind was read
// from the wrong byte, as one of a type nobody knows that the file ends inside,
// and that ends a file in silence: a palette there was lost, and its indices came
// back as gray. The contents of the box are a complete codestream (T.800 I.5.4),
// so where they do not end with an EOC marker (A.4.4) and the file goes on, where
// it goes on is not known. A tolerant decode has the boxes in front.
//
// A file with its header box in front of the codestream has its picture whatever
// is behind, and is read as a JP2 file is: a codestream that ends behind a whole
// tile-part without an EOC marker decodes, and so does one with bytes behind the
// marker, which opj_decompress 2.5.4 reads too.
func TestWhatIsBehindACodestreamThatDoesNotEndIsNotKnown(t *testing.T) {
	const lost = "bytes that do not end with an EOC marker, and the file goes on behind it, so where the next box starts is not known; T.800 I.5.4"
	checkForms(t, func(b boxBase) []boxForm {
		n := uint64(len(b.code.body) + 8)
		uuid := jp2Child{"uuid", make([]byte, 16)}
		front, behind := jp2File(b.jpx, b.hdr, b.code), jp2File(b.jpx, b.code, b.hdr)
		// What is left of the image is the codestream's own, with no color. The
		// size is in the file twice, and the codestream's is what is used.
		inner := splitJP2(t, b.hdr.body)
		bare := jp2File(b.jpx, jp2Child{"jp2h", joinJP2(inner[:1])}, b.code)
		jpch := jp2Child{"jpch", joinJP2(inner[:1])}
		noEOC := jp2Child{"jp2c", b.code.body[:len(b.code.body)-2]}
		padded := jp2Child{"jp2c", append(append([]byte(nil), b.code.body...), 0, 0)}
		states := func(file []byte, n uint64, long bool) []byte { return statedLength(t, file, "jp2c", n, long) }
		forms := []boxForm{
			{name: "the header box behind it", file: behind, reads: front},
			{name: "a byte short of nothing behind it", file: jp2File(b.jpx, b.hdr, noEOC), reads: jp2File(b.jp2, b.hdr, noEOC)},
			{name: "stray bytes behind it", file: append(jp2File(b.jpx, b.hdr, b.code), 0, 0, 0), reads: front},
			{name: "a box cut short behind it", file: append(jp2File(b.jpx, b.hdr, b.code), "\x00\x00\x00\x20uuid0"...), reads: front},
			{name: "no EOC and a box behind it", file: jp2File(b.jpx, b.hdr, noEOC, uuid), reads: front},
			{name: "no EOC and stray bytes behind it", file: append(jp2File(b.jpx, b.hdr, noEOC), 0, 0, 0), reads: front},
			{name: "two bytes behind the EOC and a box behind it", file: jp2File(b.jpx, b.hdr, padded, uuid), reads: front},
			{name: "no EOC and the header box behind it", file: jp2File(b.jpx, noEOC, b.hdr), says: lost, listed: []string{lost}, reads: bare},
			{name: "two bytes behind the EOC and the header box behind it", file: jp2File(b.jpx, padded, b.hdr), says: lost, listed: []string{lost}, reads: bare},
			// The image header box is there, and the color is what is lost.
			{name: "LBox 8 more, an image header box in front and the header box behind", file: states(jp2File(b.jpx, jpch, b.code, b.hdr), n+8, false), says: lost, listed: []string{lost}, reads: bare},
			{name: "no EOC in a jp2 file", file: jp2File(b.jp2, b.hdr, noEOC, uuid), reads: front},
			{name: "LBox a byte more in a jp2 file", file: states(jp2File(b.jp2, b.hdr, b.code, uuid), n+1, false), reads: front},
			// Nothing is behind a box that runs to the end of the file (I.4).
			{name: "LBox 0 and the header box in front", file: states(jp2File(b.jpx, b.hdr, b.code), 0, false), reads: front},
			// It is the end of the file, so its codestream is not asked for an EOC
			// marker. The header box is in it, so the file has no image header box
			// (T.801 M.11.6), and it is refused for that.
			{name: "LBox 0 and the header box behind, which is in it", file: states(behind, 0, false), says: noHeaderBoxes, listed: []string{noHeaderBoxes}, reads: bare},
			{name: "LBox 0 and a box behind", file: states(jp2File(b.jpx, b.hdr, b.code, uuid), 0, false), reads: front},
		}
		for _, long := range []bool{false, true} {
			size, form := n, "LBox"
			if long {
				size, form = n+8, "XLBox"
			}
			for _, more := range []uint64{1, 7, 8, 9} {
				forms = append(forms,
					boxForm{name: fmt.Sprintf("%s %d more, the header box behind", form, more), file: states(behind, size+more, long), says: lost, listed: []string{lost}, reads: bare},
					boxForm{name: fmt.Sprintf("%s %d more, the header box in front", form, more), file: states(jp2File(b.jpx, b.hdr, b.code, uuid), size+more, long), reads: front})
			}
			forms = append(forms,
				boxForm{name: form + " 2 less, the header box behind", file: states(behind, size-2, long), says: lost, listed: []string{lost}, reads: bare},
				boxForm{name: form + " 2 less, the header box in front", file: states(jp2File(b.jpx, b.hdr, b.code, uuid), size-2, long), reads: front})
		}
		return forms
	})
}

// TestABoxOfLength0InASuperBoxIsMalformed: a box of length 0 runs to the end of
// the file, so the super-box around it has length 0 too (T.800 I.4). In one that
// has not, the boxes behind it were taken for its contents: a palette was lost,
// and its indices came back as gray. opj_decompress 2.5.4 refuses it: "Cannot
// handle box of undefined sizes". Nothing says what the boxes behind it are, so a
// tolerant decode refuses it as it does a box longer than its super-box.
func TestABoxOfLength0InASuperBoxIsMalformed(t *testing.T) {
	says := func(super, typ string) string {
		return fmt.Sprintf("jpeg2000: %s box: box of length 0: a %q box, inside one that does not run to the end of the file; T.800 I.4", super, typ)
	}
	// toEnd is the boxes with 0 for the length of the one at i.
	toEnd := func(i int, boxes ...jp2Child) []byte {
		out := joinJP2(boxes)
		copy(out[len(joinJP2(boxes[:i])):], []byte{0, 0, 0, 0})
		return out
	}
	checkForms(t, func(b boxBase) []boxForm {
		inner := splitJP2(t, b.hdr.body)
		uuid := jp2Child{"uuid", make([]byte, 16)}
		label := jp2Child{"lbl ", []byte("one")}
		whole := jp2File(b.jp2, b.hdr, b.code)
		withUUID := append(append(inner[:1:1], uuid), inner[1:]...)
		zeros := jp2Child{"jp2h", append(append([]byte(nil), b.hdr.body...), make([]byte, 8)...)}
		forms := []boxForm{
			{name: "none", file: jp2File(b.jp2, jp2Child{"jp2h", joinJP2(withUUID)}, b.code), reads: whole},
			{name: "eight bytes of zeros", file: jp2File(b.jp2, zeros, b.code), says: says("jp2h", "\x00\x00\x00\x00")},
			// jpch and jplh are walked as jp2h is.
			{name: "in a codestream header box", file: jp2File(b.jpx, b.hdr, jp2Child{"jpch", toEnd(0, label)}, b.code), says: says("jpch", "lbl ")},
			{name: "in a layer header box behind", file: jp2File(b.jpx, b.hdr, b.code, jp2Child{"jplh", toEnd(0, label)}), says: says("jplh", "lbl ")},
			{name: "in a codestream header box that runs to the end of the file",
				file: append(jp2File(b.jpx, b.hdr, b.code), toEnd(0, jp2Child{"jpch", toEnd(0, label)})...), reads: whole},
			{name: "in a header box that runs to the end of the file",
				file: append(jp2File(b.jpx, b.code), toEnd(0, jp2Child{"jp2h", toEnd(len(inner), append(inner[:len(inner):len(inner)], uuid)...)})...), reads: whole},
		}
		for i := range withUUID {
			hdr := jp2Child{"jp2h", toEnd(i, withUUID...)}
			name := fmt.Sprintf("the %s box, %d of %d,", withUUID[i].typ, i+1, len(withUUID))
			for _, ftyp := range []jp2Child{b.jp2, b.jpx} {
				forms = append(forms, boxForm{name: name + " in a " + string(ftyp.body[:3]) + " file", file: jp2File(ftyp, hdr, b.code), says: says("jp2h", withUUID[i].typ)})
			}
			forms = append(forms, boxForm{name: name + " behind the codestream", file: jp2File(b.jpx, b.code, hdr), says: says("jp2h", withUUID[i].typ)})
		}
		return forms
	})
}

// TestAnImageHeaderBoxIsHeldToItsTable: an image header box has 14 bytes of
// contents, a height and a width of 1 or more, and 1 to 16,384 components (T.800
// I.5.3.1, Table I.5). opj_decompress 2.5.4 refuses one that has not. The
// codestream says all of it again, so a tolerant decode returns the image. That
// the two disagree is another question, and such a file is read.
func TestAnImageHeaderBoxIsHeldToItsTable(t *testing.T) {
	const (
		size  = "bytes of contents; T.800 I.5.3.1 requires 14"
		side  = "T.800 Table I.5 requires 1 or more"
		count = "components (NC); T.800 Table I.5 requires 1 to 16384"
	)
	put := func(at int, v ...byte) func([]byte) []byte {
		return func(b []byte) []byte { copy(b[at:], v); return b }
	}
	resized := func(n int) func([]byte) []byte {
		return func(b []byte) []byte { return append(b, make([]byte, 100)...)[:n] }
	}
	checkForms(t, func(b boxBase) []boxForm {
		inner := splitJP2(t, b.hdr.body)
		whole := jp2File(b.jp2, b.hdr, b.code)
		var forms []boxForm
		for _, c := range []struct {
			name string
			edit func([]byte) []byte
			says string
			lost bool // not every field is there
		}{
			{"unedited", resized(14), "", false},
			{"of 0 bytes", resized(0), size, true},
			{"of 13 bytes", resized(13), size, true},
			{"of 15 bytes", resized(15), size, false},
			{"of 100 bytes", resized(100), size, false},
			{"HEIGHT 0", put(0, 0, 0, 0, 0), side, false},
			{"WIDTH 0", put(4, 0, 0, 0, 0), side, false},
			{"HEIGHT 1", put(0, 0, 0, 0, 1), "", false},
			{"HEIGHT 2^32-1", put(0, 255, 255, 255, 255), "", false},
			{"WIDTH 1", put(4, 0, 0, 0, 1), "", false},
			{"WIDTH 2^32-1", put(4, 255, 255, 255, 255), "", false},
			{"NC 0", put(8, 0, 0), count, false},
			{"NC 16385", put(8, 0x40, 1), count, false},
			{"NC 65535", put(8, 0xFF, 0xFF), count, false},
			{"NC 1", put(8, 0, 1), "", false},
			{"NC 16384", put(8, 0x40, 0), "", false},
		} {
			ihdr := jp2Child{"ihdr", c.edit(append([]byte(nil), inner[0].body...))}
			hdr := jp2Child{"jp2h", joinJP2(append([]jp2Child{ihdr}, inner[1:]...))}
			jpch := jp2Child{"jpch", joinJP2([]jp2Child{ihdr})}
			add := func(where, super string, boxes ...jp2Child) {
				f := boxForm{name: c.name + ", " + where, file: jp2File(boxes...), reads: whole}
				if c.says != "" {
					f.says = "jpeg2000: " + super + " box: the image header box (ihdr) has "
					f.listed = []string{c.says}
				}
				if c.lost {
					f.reads, f.listed = nil, nil
				}
				forms = append(forms, f)
				if c.says != "" {
					f.says = c.says
					forms = append(forms, f)
				}
			}
			add("in a jp2 file", "jp2h", b.jp2, hdr, b.code)
			add("in a jpx file", "jp2h", b.jpx, hdr, b.code)
			add("behind the codestream", "jp2h", b.jpx, b.code, hdr)
			add("in the codestream header box", "jpch", b.jpx, b.hdr, jpch, b.code)
			add("in the codestream header box behind", "jpch", b.jpx, b.hdr, b.code, jpch)
		}
		// opj_decompress 2.5.4 ignores a second one, with a warning.
		second := jp2Child{"ihdr", put(8, 0, 0)(append([]byte(nil), inner[0].body...))}
		forms = append(forms, boxForm{name: "a second one of no components, which is ignored", reads: whole,
			file: jp2File(b.jp2, jp2Child{"jp2h", joinJP2(append(append(inner[:1:1], second), inner[1:]...))}, b.code)})
		return forms
	})
}

// TestAFileCutInFrontOfItsCodestreamIsNamed holds defect 214. A file that ends
// inside its signature box or its codestream box was ErrTruncated, and one that
// ends anywhere between was an error of no kind, so a caller that waits for more
// of the file on ErrTruncated stopped at byte 12. It is ErrTruncated at every
// byte, and says where the file ends. A box whose length is no box's is not cut
// short, and one that runs to the end of the file leaves no room for a codestream.
func TestAFileCutInFrontOfItsCodestreamIsNamed(t *testing.T) {
	checkForms(t, func(b boxBase) []boxForm {
		uuid := jp2Child{"uuid", make([]byte, 16)}
		var forms []boxForm
		for _, ftyp := range []jp2Child{b.jp2, b.jpx} {
			// Where each box begins, its contents begin, and the last one ends.
			boxes := []jp2Child{ftyp, b.hdr, uuid}
			front := jp2File(boxes...)
			for n := 1; n < len(front)+8; n++ {
				if n > 60 && n < len(front)-60 && n%37 != 0 {
					continue // inside the contents of the header box
				}
				says := fmt.Sprintf("jpeg2000: the file ends %d bytes in", n)
				start, last := 12, "jP  "
				for _, c := range append(boxes[:3:3], b.code) {
					switch in := n - start; {
					case in == 0:
						says = fmt.Sprintf("jpeg2000: the file ends behind its %q box, and no codestream box (jp2c) has come", last)
					case in > 0 && in < 8:
						says = fmt.Sprintf("jpeg2000: the file ends inside the length and type of the box behind its %q box", last)
					case in >= 8 && in < 8+len(c.body):
						says = fmt.Sprintf("jpeg2000: the %q box is %d bytes long, and the file ends %d bytes into its contents", c.typ, 8+len(c.body), in-8)
					}
					start, last = start+8+len(c.body), c.typ
				}
				forms = append(forms, boxForm{name: fmt.Sprintf("%s, %d bytes", ftyp.body[:3], n), file: jp2File(append(boxes[:3:3], b.code)...)[:n], says: says, kind: ErrTruncated})
			}
			long := append(jp2File(ftyp, b.hdr), "\x00\x00\x00\x01uuid\x00\x00"...)
			toEnd := append(jp2File(ftyp, b.hdr), "\x00\x00\x00\x00uuid0123"...)
			forms = append(forms,
				boxForm{name: string(ftyp.body[:3]) + ", in an extended length", file: long, says: `the length and type of the box behind its "jp2h" box`, kind: ErrTruncated},
				boxForm{name: string(ftyp.body[:3]) + ", a box to the end of the file", file: toEnd,
					says: `jpeg2000: the file ends with its "uuid" box, which has length 0 and takes all there is, and no codestream box (jp2c) has come`},
				boxForm{name: string(ftyp.body[:3]) + ", a box of LBox 4", file: append(jp2File(ftyp, b.hdr), "\x00\x00\x00\x04uuid"...),
					says: `invalid box length: a "uuid" box of 4 bytes`})
		}
		return forms
	})
}

// TestAFileWithoutItsSignatureBoxIsMalformed: the signature box "shall be the
// first box in the file" (T.800 I.5.1). A file that starts with a file type box of
// a brand this package reads is one that has lost it, and was called an ISO base
// media file such as HEIF, and unsupported. A file of any other brand still is.
func TestAFileWithoutItsSignatureBoxIsMalformed(t *testing.T) {
	checkForms(t, func(b boxBase) []boxForm {
		var forms []boxForm
		for _, brand := range []string{"jp2 ", "jpx ", "jph "} {
			forms = append(forms, boxForm{name: brand, file: joinJP2([]jp2Child{ftypBox(brand, brand), b.hdr, b.code}),
				says: fmt.Sprintf("jpeg2000: the file starts with its file type box (ftyp, brand %q) and has no signature box (jP) in front of it; T.800 I.5.1", brand)})
		}
		for _, brand := range []string{"heic", "avif", "j2ki"} {
			forms = append(forms, boxForm{name: brand, file: joinJP2([]jp2Child{ftypBox(brand, brand), b.hdr, b.code}),
				says: fmt.Sprintf("an ISO base media file such as HEIF (brand %q", brand), kind: ErrUnsupportedFeature})
		}
		return forms
	})
}
