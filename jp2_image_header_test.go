package jpeg2000

import (
	"bytes"
	"errors"
	"image"
	"reflect"
	"strings"
	"testing"
)

// TestAHeaderBoxWithoutAnImageHeaderIsMalformed holds defect 205. "The contents
// of the JP2 Header box shall start with an Image Header box" (T.800 I.5.3.1),
// and one with none, or with nothing in it, was read with no error.
// opj_decompress 2.5.4 refuses both ("no 'ihdr' box"), and so does every read
// here, wherever the header box is. The codestream has the geometry, so a
// tolerant decode returns the image, by the color specification box if there is
// one, and lists the fault.
//
// Three forms the standard does not have either are read, and are to stay so:
// opj_decompress reads each, to the same samples. They are an image header box
// that is not the first, a header box with no color specification box, and a
// second image header box, which it ignores with a warning.
//
// A JPX file may have its image header box in the codestream header box, and then
// need not have one in the JP2 header box (T.801 M.11.6). That one may be behind
// the codestream, which every reader reads. So a JPX file with none cannot be told
// from one cut in front of its codestream header box, and is ErrTruncated.
func TestAHeaderBoxWithoutAnImageHeaderIsMalformed(t *testing.T) {
	const fault = "the JP2 header box (jp2h) holds no image header box (ihdr); T.800 I.5.3.1"
	var ihdr, colr, code jp2Child
	for _, c := range splitJP2(t, readOracle(t, "esycc.jp2")) {
		switch c.typ {
		case "jp2h":
			for _, b := range splitJP2(t, c.body) {
				switch b.typ {
				case "ihdr":
					ihdr = b
				case "colr":
					colr = b
				}
			}
		case "jp2c":
			code = c
		}
	}
	jp2h := func(boxes ...jp2Child) jp2Child { return jp2Child{"jp2h", joinJP2(boxes)} }
	jpch := jp2Child{"jpch", joinJP2([]jp2Child{ihdr})}
	cut := jp2Child{"uuid", make([]byte, 20)}
	label := jp2Child{"jpch", joinJP2([]jp2Child{{"lbl ", []byte("one")}})}

	stored, err := Decode(bytes.NewReader(code.body))
	if err != nil {
		t.Fatal(err)
	}
	converted, err := Decode(bytes.NewReader(jp2File(ftypBox("jp2 ", "jp2 "), jp2h(ihdr, colr), code)))
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(stored, converted) {
		t.Fatal("the color specification box changes nothing, so the files below cannot show that it is read")
	}

	jp2, jph, jpx, both := ftypBox("jp2 ", "jp2 "), ftypBox("jph ", "jph "), ftypBox("jpx ", "jpx "), ftypBox("jpx ", "jpx ", "jp2 ")
	type file struct {
		name    string
		boxes   []jp2Child
		refused bool
		img     image.Image
	}
	var files []file
	for _, c := range []struct {
		name    string
		hdr     jp2Child
		refused bool
		img     image.Image
	}{
		{"nothing in it", jp2h(), true, stored},
		{"a color and no image header", jp2h(colr), true, converted},
		{"the image header last", jp2h(colr, ihdr), false, converted},
		{"no color", jp2h(ihdr), false, stored},
		{"two image headers", jp2h(ihdr, ihdr, colr), false, converted},
	} {
		files = append(files,
			file{"in front in a JP2 file, " + c.name, []jp2Child{jp2, c.hdr, code}, c.refused, c.img},
			file{"in front in a JPH file, " + c.name, []jp2Child{jph, c.hdr, code}, c.refused, c.img},
			file{"in front in a JPX file for a JP2 reader, " + c.name, []jp2Child{both, c.hdr, code}, c.refused, c.img},
			file{"in front in a JPX file, " + c.name, []jp2Child{jpx, c.hdr, code}, c.refused, c.img},
			file{"behind in a JPX file, " + c.name, []jp2Child{jpx, code, c.hdr}, c.refused, c.img},
			file{"in a JPX file, with a codestream header that has none, " + c.name, []jp2Child{jpx, c.hdr, label, code}, c.refused, c.img},
			file{"in a JPX file, with one in the codestream header, " + c.name, []jp2Child{jpx, c.hdr, jpch, code}, false, c.img},
			file{"in a JPX file, with one in the codestream header behind, " + c.name, []jp2Child{jpx, c.hdr, code, jpch}, false, c.img},
			// The file ends in the box that is cut short, which is stepped over.
			file{"in a JPX file, and a box cut short behind, " + c.name, []jp2Child{jpx, c.hdr, code, cut}, c.refused, c.img},
			// What a JP2 reader reads has to be there for one.
			file{"in a JPX file for a JP2 reader, with one in the codestream header, " + c.name, []jp2Child{both, c.hdr, jpch, code}, c.refused, c.img},
		)
	}

	area := image.Rect(0, 0, 8, 8)
	for _, f := range files {
		data := jp2File(f.boxes...)
		if last := f.boxes[len(f.boxes)-1]; last.typ == cut.typ {
			data = data[:len(data)-3]
		}
		fault, cutShort := fault, bytes.Equal(f.boxes[0].body, jpx.body)
		if cutShort {
			fault = noneInHeaderBox
		}
		held := func(how string, err error) {
			t.Helper()
			if f.refused && (err == nil || !strings.Contains(err.Error(), fault) || errors.Is(err, ErrTruncated) != cutShort || errors.Is(err, ErrUnsupportedFeature)) {
				t.Errorf("%s, %s: %v, want one that says %q", f.name, how, err, fault)
			}
			if !f.refused && err != nil {
				t.Errorf("%s, %s: %v", f.name, how, err)
			}
		}
		for _, e := range fileDecodes {
			if !f.refused && (e.name == "DecodeInt16" || e.name == "DecodeHalf") {
				continue // the samples are neither
			}
			held(e.name, e.run(data))
		}
		for _, e := range []areaEntry{areaImage, areaCost, areaFloat} {
			for _, cfg := range []Config{{}, {ReduceResolution: 1}, {DecodeArea: &area}} {
				var report Report
				cfg.Tolerance, cfg.Report = Tolerant, &report
				if _, err := e.decode(data, &cfg); err != nil {
					t.Errorf("%s, %s, tolerant: %v", f.name, e.name, err)
				}
				if f.refused && len(report.Tolerated) == 1 {
					held(e.name+", its report", report.Tolerated[0])
				} else if f.refused || len(report.Tolerated) != 0 {
					t.Errorf("%s, %s, tolerant: the report holds %v", f.name, e.name, report.Tolerated)
				}
			}
		}
		img, err := DecodeConfig(bytes.NewReader(data), &Config{Tolerance: Tolerant})
		if err != nil || !reflect.DeepEqual(img, f.img) {
			t.Errorf("%s, tolerant: %v, or not the image the boxes that are there describe", f.name, err)
		}
	}
}
