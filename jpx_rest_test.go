package jpeg2000

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

// restCase is what is behind the codestream of a JPX file, and what a decode
// says of it: nothing for a file that is read, or a part of the error, which
// wraps kind or, where that is nil, neither ErrTruncated nor
// ErrUnsupportedFeature. A tolerant decode goes past those that are listed.
type restCase struct {
	name   string
	front  bool // the header box is in front of the codestream
	rest   []byte
	says   string
	kind   error
	listed bool
}

// restCases are the ends a file may have behind its codestream, with hdr its
// header box.
func restCases(t *testing.T, hdr, code jp2Child) []restCase {
	t.Helper()
	whole := joinJP2([]jp2Child{hdr})
	size := uint64(len(whole))
	states := func(n uint64, long bool) []byte { return statedLength(t, whole, "jp2h", n, long) }
	short := func(typ string) []byte { return append([]byte{0, 0, 0, 40}, typ+"\x00\x00\x00"...) }
	four := []byte("\x00\x00\x00\x04uuid0123")
	override := joinJP2([]jp2Child{{"jplh", joinJP2([]jp2Child{{"cgrp", joinJP2([]jp2Child{{"colr", enumColr(16)}})}})}})
	uuid, xml, free := jp2Child{"uuid", make([]byte, 20)}, jp2Child{"xml ", []byte("<a/>")}, jp2Child{"free", nil}
	jpch := jp2Child{"jpch", joinJP2(splitJP2(t, hdr.body)[:1])}
	const limit = "past this library's limit of 1073741824"

	cases := []restCase{
		// T.801 M.11.5 lets the header box be anywhere, or be left out, and then the
		// image header box is in a codestream header box (M.11.6): Table M.13
		// requires it of every JPX file.
		{name: "the header box", rest: whole},
		{name: "the header box among others", rest: joinJP2([]jp2Child{uuid, xml, hdr, free, uuid})},
		{"nothing and no header box", false, nil, noHeaderBoxes, ErrTruncated, true},
		{"whole boxes and no header box", false, joinJP2([]jp2Child{uuid, xml, free}), noHeaderBoxes, ErrTruncated, true},
		{name: "a codestream header box and no header box", rest: joinJP2([]jp2Child{jpch})},
		{name: "a codestream header box among whole boxes and no header box", rest: joinJP2([]jp2Child{uuid, xml, jpch, free})},
		{name: "whole boxes", front: true, rest: joinJP2([]jp2Child{uuid, xml, free})},
		{name: "a box to the end of the file", front: true, rest: []byte("\x00\x00\x00\x00uuid0123")},

		{"a header box of LBox 4", false, states(4, false), `invalid box length: a "jp2h" box of 4 bytes`, nil, true},
		{"a header box of LBox 7", false, states(7, false), `invalid box length: a "jp2h" box of 7 bytes`, nil, true},
		{"a header box of XLBox 15", false, states(15, true), `invalid box length: a "jp2h" box of 15 bytes`, nil, true},
		{"a header box a byte short", false, states(size-1, false), "jp2h box: reading box contents", nil, false},
		{"a header box a byte long", false, states(size+1, false), `inside its "jp2h" box`, ErrTruncated, true},
		{"a header box of 2^20", false, states(1<<20, false), `inside its "jp2h" box`, ErrTruncated, true},
		{"a header box at the limit", false, states(1<<30+8, false), `inside its "jp2h" box`, ErrTruncated, true},
		{"a header box past the limit", false, states(1<<30+9, false), limit, ErrUnsupportedFeature, false},
		{"a header box of 2^30+100", false, states(1<<30+100, false), limit, ErrUnsupportedFeature, false},
		{"a header box of 2^32-1", false, states(1<<32-1, false), limit, ErrUnsupportedFeature, false},
		{"a header box of 2^40", false, states(1<<40, true), limit, ErrUnsupportedFeature, false},
		{"a layer header past the limit", true, []byte("\x40\x00\x00\x09jplh"), limit, ErrUnsupportedFeature, false},

		{"a box of LBox 4 and the header box", false, append(append([]byte(nil), four...), whole...), `a "uuid" box of 4 bytes`, nil, true},
		// These two were refused without the box in front, and read with it.
		{"a box of LBox 4 and a layer's own color", true, append(append([]byte(nil), four...), override...), `a "uuid" box of 4 bytes`, nil, true},
		{"a box of LBox 4 and a second codestream", true, append(append([]byte(nil), four...), joinJP2([]jp2Child{code})...), `a "uuid" box of 4 bytes`, nil, true},
		{"a layer's own color", true, override, "cgrp box in a jplh box", ErrUnsupportedFeature, false},
		// It is a second codestream however much of it there is.
		{"a second codestream cut short", true, short("jp2c"), "more than one codestream", ErrUnsupportedFeature, false},

		// What names nothing: the file ends there, as record 167 has it.
		{name: "a stepped over box, its extended length cut short", front: true, rest: []byte("\x00\x00\x00\x01uuid\x00\x00")},
		{name: "a stepped over box, its extended length not there", front: true, rest: []byte("\x00\x00\x00\x01uuid")},
		{name: "a stepped over box of 2^64-1", front: true, rest: []byte("\x00\x00\x00\x01uuid\xFF\xFF\xFF\xFF\xFF\xFF\xFF\xFF0123")},
	}
	for n := 1; n < 8; n++ {
		cases = append(cases, restCase{name: string(rune('0'+n)) + " bytes", front: true, rest: make([]byte, n)})
	}
	for _, typ := range []string{"uuid", "xml "} {
		cases = append(cases, restCase{name: typ + " cut short", front: true, rest: short(typ)})
	}
	for _, typ := range []string{"rreq", "jpch", "jplh"} {
		cases = append(cases, restCase{typ + " cut short", true, short(typ), `inside its "` + typ + `" box`, ErrTruncated, true})
	}
	// The type is there, and the file ends in the length behind it.
	for _, typ := range []string{"rreq", "jpch", "jplh", "jp2h"} {
		for _, xl := range []string{"", "\x00", "\x00\x00\x00\x00\x00\x00\x00"} {
			cases = append(cases, restCase{fmt.Sprintf("%s with %d bytes of its extended length", typ, len(xl)), typ != "jp2h", []byte("\x00\x00\x00\x01" + typ + xl), `inside its "` + typ + `" box`, ErrTruncated, true})
		}
	}
	for _, xl := range []string{"", "\x00"} {
		cases = append(cases, restCase{fmt.Sprintf("a second codestream with %d bytes of its extended length", len(xl)), true, []byte("\x00\x00\x00\x01jp2c" + xl), "more than one codestream", ErrUnsupportedFeature, false})
	}
	return cases
}

func (c restCase) file(hdr, code jp2Child) []byte {
	boxes := []jp2Child{ftypBox("jpx ", "jpx ")}
	if c.front {
		boxes = append(boxes, hdr)
	}
	return append(jp2File(append(boxes, code)...), c.rest...)
}

// check holds err to what a decode that goes past nothing says of the file.
func (c restCase) check(t *testing.T, what string, err error) {
	t.Helper()
	if c.says == "" {
		if err != nil {
			t.Errorf("%s, %s: %v", c.name, what, err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), c.says) ||
		errors.Is(err, ErrTruncated) != (c.kind == ErrTruncated) || errors.Is(err, ErrUnsupportedFeature) != (c.kind == ErrUnsupportedFeature) {
		t.Errorf("%s, %s: %v, want one that says %q and wraps %v", c.name, what, err, c.says, c.kind)
	}
}

// TestWhatStopsTheWalkBehindACodestreamIsNamed holds defect 204. The boxes
// behind the codestream of a JPX file may hold its color, or say that it is more
// than one image. Whatever stopped the reading of them, but for a JP2 header box
// the file ended inside, was taken for the end of the file: the image came back
// without its color, or was one the file is refused for, with no error and
// nothing listed. The walk ends in silence only where a box does, or at what
// names nothing: a box that is stepped over, or too few bytes for the length and
// type of one. Every reader has the same verdict, and a tolerant decode returns the samples of the
// codestream, which is whole, and lists the one error a strict one returns.
func TestWhatStopsTheWalkBehindACodestreamIsNamed(t *testing.T) {
	gray := oracleFile(t, extGray)
	hdr, code := jp2hBox(t, gray), jp2Child{"jp2c", gray}
	for _, c := range restCases(t, hdr, code) {
		for _, e := range fileDecodes {
			if c.says == "" && (e.name == "DecodeInt16" || e.name == "DecodeHalf") {
				continue // the samples are neither; the files below are
			}
			c.check(t, e.name, e.run(c.file(hdr, code)))
		}
	}

	// The decodes that take a Config, each of a file it reads.
	area := image.Rect(0, 0, 8, 8)
	ran := map[string]bool{}
	for _, f := range areaFiles(t) {
		for _, e := range f.entries {
			if ran[e.name] || bytes.HasPrefix(f.cs, jp2Signature) {
				continue
			}
			ran[e.name] = true
			hdr, code := jp2hBox(t, f.cs), jp2Child{"jp2c", f.cs}
			for _, c := range restCases(t, hdr, code) {
				for how, cfg := range map[string]Config{"whole": {}, "reduced": {ReduceResolution: 1}, "an area": {DecodeArea: &area}} {
					want, err := e.decode(jp2File(ftypBox("jpx ", "jpx "), hdr, code), &cfg)
					if err != nil {
						t.Fatalf("%s, %s: %v", f.name, e.name, err)
					}
					strict, tolerant := cfg, cfg
					strict.Tolerance = Strict
					_, err = e.decode(c.file(hdr, code), &strict)
					c.check(t, e.name+", "+how, err)

					var report Report
					tolerant.Tolerance, tolerant.Report = Tolerant, &report
					got, err := e.decode(c.file(hdr, code), &tolerant)
					what := e.name + ", " + how + ", tolerant"
					if c.says != "" && !c.listed {
						c.check(t, what, err)
						continue
					}
					if err != nil || !reflect.DeepEqual(got, want) {
						t.Errorf("%s, %s: %v, or not the samples of the codestream", c.name, what, err)
					}
					if !c.listed {
						if len(report.Tolerated) != 0 {
							t.Errorf("%s, %s: the report holds %v", c.name, what, report.Tolerated)
						}
						continue
					}
					if len(report.Tolerated) != 1 {
						t.Errorf("%s, %s: the report holds %v, want one entry", c.name, what, report.Tolerated)
						continue
					}
					c.check(t, what+", its report", report.Tolerated[0])
				}
			}
		}
	}
	if len(ran) != 5 {
		t.Errorf("the files ran %v; want the five decodes that take a Config", ran)
	}
}

// TestAColorBehindTheCodestreamIsNotLostInSilence is defect 204 in the samples:
// a header box that converts them, behind the codestream and stating more than
// this library holds. Decode returned YCbCr as RGB, and the indices of a palette
// as gray.
func TestAColorBehindTheCodestreamIsNotLostInSilence(t *testing.T) {
	for _, name := range []string{"esycc.jp2", "sycc.jp2", "pclr.jp2"} {
		var hdr, code jp2Child
		for _, c := range splitJP2(t, readOracle(t, name)) {
			switch c.typ {
			case "jp2h":
				hdr = c
			case "jp2c":
				code = c
			}
		}
		file := jp2File(ftypBox("jpx ", "jpx "), code, hdr)
		want, err := Decode(bytes.NewReader(file))
		if err != nil {
			t.Fatal(err)
		}
		if stored, err := Decode(bytes.NewReader(code.body)); err != nil || reflect.DeepEqual(stored, want) {
			t.Fatalf("%s: the header box changes nothing, so the file shows nothing (%v)", name, err)
		}
		img, err := Decode(bytes.NewReader(statedLength(t, file, "jp2h", 1<<30+100, false)))
		checkRefusal(t, name, err, `a "jp2h" box of`)
		if img != nil {
			t.Errorf("%s: an image with the error", name)
		}
	}
}

// TestATolerantDecodeOfAWholeCodestreamIsExact: what is wrong behind the
// codestream takes nothing from its samples. Infinities and NaNs are held to
// finite values in a decode without all of the coded data, and this has it.
func TestATolerantDecodeOfAWholeCodestreamIsExact(t *testing.T) {
	const n = 16
	src := make([]float32, n*n)
	for i := range src {
		src[i] = float32(i)
	}
	src[3], src[40], src[90] = float32(math.Inf(1)), float32(math.Inf(-1)), float32(math.NaN())
	var b bytes.Buffer
	if err := EncodeFloat(&b, &FloatImage{Width: n, Height: n, Components: [][]float32{src}}, &Options{Format: FormatJ2K, Lossless: true}); err != nil {
		t.Fatal(err)
	}
	file := jp2File(ftypBox("jpx ", "jpx "), jp2Child{"jp2c", b.Bytes()}, jp2hBox(t, b.Bytes()))
	file = file[:len(file)-3]
	var report Report
	got, err := DecodeFloatConfig(bytes.NewReader(file), &Config{Tolerance: Tolerant, Report: &report})
	if err != nil || len(report.Tolerated) != 1 {
		t.Fatalf("%v, and a report of %v", err, report.Tolerated)
	}
	for i, v := range got.Components[0] {
		if math.Float32bits(v) != math.Float32bits(src[i]) {
			t.Errorf("sample %d is %v, coded %v", i, v, src[i])
		}
	}
}

// TestAReaderThatFailsBehindTheCodestreamIsReturned: the input is not at fault,
// and the error is the reader's own, whatever the tolerance.
func TestAReaderThatFailsBehindTheCodestreamIsReturned(t *testing.T) {
	cs := oracleFile(t, extGray)
	hdr, code := jp2hBox(t, cs), jp2Child{"jp2c", cs}
	failed := errors.New("the disk is gone")
	for name, rest := range map[string]string{
		"at a box": "", "in a box's header": "\x00\x00", "in an extended length": "\x00\x00\x00\x01uuid\x00", "in a box stepped over": "\x00\x00\x00\x28uuid", "in a box to the end of the file": "\x00\x00\x00\x00uuid", "in a header box": "\x00\x00\x00\x28jp2h",
	} {
		file := append(jp2File(ftypBox("jpx ", "jpx "), code), rest...)
		if name != "in a header box" {
			file = append(jp2File(ftypBox("jpx ", "jpx "), hdr, code), rest...)
		}
		read := func() io.Reader { return io.MultiReader(bytes.NewReader(file), iotest.ErrReader(failed)) }
		_, strict := Decode(read())
		_, tolerant := DecodeConfig(read(), &Config{Tolerance: Tolerant})
		_, metadata := DecodeMetadata(read())
		for how, err := range map[string]error{"Decode": strict, "Tolerant": tolerant, "DecodeMetadata": metadata} {
			if !errors.Is(err, failed) || errors.Is(err, ErrTruncated) {
				t.Errorf("%s, %s: %v, want the reader's error", name, how, err)
			}
		}
	}
}
