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

// TestTheReadersOfHeadersFollowTheDefaultTolerance holds defect 206. Under a
// tolerant default image.Decode returned the picture of a file with a fault in
// the boxes about its codestream, and image.DecodeConfig and DecodeMetadata
// refused the same bytes, so that a program that asks for the size first never
// came to the picture. The three have one verdict under each default. They all
// refuse, or all read, and then what the two say is what the picture is: its
// size, its color model, its components, and its color, which is the file's label
// where the picture was converted by it and none where the label was lost.
//
// A fault in the packets is not here. The two do not read those, and leave it to
// the decode whether they are whole.
func TestTheReadersOfHeadersFollowTheDefaultTolerance(t *testing.T) {
	t.Cleanup(func() { SetDefaultTolerance(0) })

	var hdr, code jp2Child
	for _, c := range splitJP2(t, readOracle(t, "esycc.jp2")) {
		switch c.typ {
		case "jp2h":
			hdr = c
		case "jp2c":
			code = c
		}
	}
	jpx, jp2 := ftypBox("jpx ", "jpx "), ftypBox("jp2 ", "jp2 ")
	stored, err := Decode(bytes.NewReader(code.body))
	if err != nil {
		t.Fatal(err)
	}
	converted, err := Decode(bytes.NewReader(jp2File(jp2, hdr, code)))
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(stored, converted) {
		t.Fatal("the label changes nothing, so the files below cannot show whether it was read")
	}

	type file struct {
		restCase
		data    []byte
		labeled bool // the color is in what can be read
	}
	var files []file
	// Behind the codestream: defects 167 and 204, and the files that are whole.
	for _, c := range restCases(t, hdr, code) {
		files = append(files, file{c, c.file(hdr, code), c.front || c.says == "" && bytes.Contains(c.rest, []byte("jp2h"))})
	}
	// A header box with no image header box: defect 205. In a JPX file it may be in
	// a codestream header box behind the codestream, which every reader reads, so a
	// file with none cannot be told from one cut in front of that box.
	var colr []jp2Child
	for _, b := range splitJP2(t, hdr.body) {
		if b.typ == "colr" {
			colr = append(colr, b)
		}
	}
	empty, colorOnly := jp2Child{"jp2h", nil}, jp2Child{"jp2h", joinJP2(colr)}
	for name, boxes := range map[string][]jp2Child{
		"in front in a JP2 file": {jp2, {}, code}, "in front in a JPX file": {jpx, {}, code}, "behind in a JPX file": {jpx, code, {}},
	} {
		with := func(h jp2Child) []byte {
			out := append([]jp2Child(nil), boxes...)
			for i := range out {
				if out[i].typ == "" {
					out[i] = h
				}
			}
			return jp2File(out...)
		}
		says, kind := noImageHeader, error(nil)
		if strings.HasSuffix(name, "in a JPX file") {
			says, kind = noneInHeaderBox, ErrTruncated
		}
		files = append(files,
			file{restCase{name: "an empty header box " + name, says: says, kind: kind, listed: true}, with(empty), false},
			file{restCase{name: "a header box with a color alone " + name, says: says, kind: kind, listed: true}, with(colorOnly), true})
	}
	// A codestream box longer than the file, which the two read to its end in a
	// JPX file. In a JP2 file they do not come to its end.
	long := jp2File(jpx, hdr, code)
	files = append(files, file{restCase{name: "a codestream box longer than a JPX file", says: "the codestream box is", kind: ErrTruncated, listed: true},
		statedLength(t, long, "jp2c", uint64(len(code.body)+9), false), true})
	// Nothing can be read without the main header, whatever the tolerance.
	const mainHeader = "ends inside its main header"
	cut := code.body[:40]
	for name, data := range map[string][]byte{
		"raw": cut, "in a JP2 file": jp2File(jp2, hdr, jp2Child{"jp2c", cut}), "in a JPX file": jp2File(jpx, hdr, jp2Child{"jp2c", cut}),
	} {
		files = append(files, file{restCase{name: "a main header cut short, " + name, says: mainHeader, kind: ErrTruncated}, data, true})
	}

	for _, def := range []Tolerance{Strict, Tolerant} {
		SetDefaultTolerance(def)
		for _, f := range files {
			what := fmt.Sprintf("under a default of %d", def)
			img, _, decodeErr := image.Decode(bytes.NewReader(f.data))
			cfg, _, configErr := image.DecodeConfig(bytes.NewReader(f.data))
			m, metadataErr := DecodeMetadata(bytes.NewReader(f.data))
			if f.says != "" && (def == Strict || !f.listed) {
				f.check(t, what+", image.Decode", decodeErr)
				f.check(t, what+", image.DecodeConfig", configErr)
				f.check(t, what+", DecodeMetadata", metadataErr)
				continue
			}
			if decodeErr != nil || configErr != nil || metadataErr != nil {
				t.Errorf("%s, %s: image.Decode %v, image.DecodeConfig %v, DecodeMetadata %v; want all to read it", f.name, what, decodeErr, configErr, metadataErr)
				continue
			}
			want, color := stored, ColorSpaceUnspecified
			if f.labeled {
				want, color = converted, ColorSpaceEYCC
			}
			if !reflect.DeepEqual(img, want) {
				t.Errorf("%s, %s: image.Decode did not return the image its boxes describe", f.name, what)
			}
			size := img.Bounds().Size()
			if cfg.Width != size.X || cfg.Height != size.Y || cfg.ColorModel != img.ColorModel() {
				t.Errorf("%s, %s: image.DecodeConfig says %dx%d, and the image is %v, or of another color model", f.name, what, cfg.Width, cfg.Height, size)
			}
			if m.Width != size.X || m.Height != size.Y || m.NumComponents != 3 || m.ColorSpace != color {
				t.Errorf("%s, %s: DecodeMetadata says %dx%d, %d components, color %v; the image is %v, of 3 and %v", f.name, what, m.Width, m.Height, m.NumComponents, m.ColorSpace, size, color)
			}
		}
	}

	// A Config rules a decode whatever the default, which is Tolerant here.
	f := file{restCase: restCase{name: "a header box a byte long", says: `inside its "jp2h" box`, kind: ErrTruncated}}
	data := jp2File(jpx, code, hdr)
	_, err = DecodeConfig(bytes.NewReader(data[:len(data)-1]), &Config{Tolerance: Strict})
	if f.check(t, "Strict in the Config", err); !errors.Is(err, ErrTruncated) {
		t.Error("a decode built from the default kept its tolerance")
	}
}
