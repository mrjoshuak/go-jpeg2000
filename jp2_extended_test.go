package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"reflect"
	"strings"
	"testing"
)

// The files here hold codestreams OpenJPEG 2.5.4 and OpenJPH 0.33.0 wrote, in
// boxes laid out as ITU-T T.801 (06/2021) Annex M defines them. No tool here
// writes a JPX file of more than one image, so the boxes are witnessed by the
// text alone.

func ftypBox(brands ...string) jp2Child {
	return jp2Child{"ftyp", []byte(brands[0] + "\x00\x00\x00\x00" + strings.Join(brands[1:], ""))}
}

// jp2hBox is the header box of a gray codestream, with more boxes in it.
func jp2hBox(t *testing.T, cs []byte, more ...jp2Child) jp2Child {
	h := parseHeader(t, cs)
	ihdr := binary.BigEndian.AppendUint32(nil, h.ImageHeight-h.ImageYOffset)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h.ImageWidth-h.ImageXOffset)
	ihdr = append(ihdr, 0, byte(h.NumComponents), h.ComponentInfo[0].BitDepth, 7, 0, 0)
	return jp2Child{"jp2h", joinJP2(append([]jp2Child{{"ihdr", ihdr}, {"colr", enumColr(17)}}, more...))}
}

func jp2File(boxes ...jp2Child) []byte {
	return joinJP2(append([]jp2Child{{"jP  ", []byte("\r\n\x87\n")}}, boxes...))
}

// fileDecodes is every decode that takes a file, and the two that read only
// its headers.
var fileDecodes = append(append([]entryPoint(nil), sampleEntryPoints[:6]...),
	entryPoint{"DecodeInt16", func(f []byte) error { _, err := DecodeInt16(bytes.NewReader(f)); return err }},
	entryPoint{"DecodeHalf", func(f []byte) error { _, err := DecodeHalf(bytes.NewReader(f)); return err }},
	entryPoint{"DecodeMetadata", func(f []byte) error { _, err := DecodeMetadata(bytes.NewReader(f)); return err }},
	entryPoint{"image.DecodeConfig", func(f []byte) error { _, _, err := image.DecodeConfig(bytes.NewReader(f)); return err }})

// TestFilesOfMoreThanOneImageAreRefusedByName holds defect 144: each returned
// its first codestream, or was said to hold none.
func TestFilesOfMoreThanOneImageAreRefusedByName(t *testing.T) {
	cs := oracleFile(t, extGray)
	hdr, code := jp2hBox(t, cs), jp2Child{"jp2c", cs}
	jpx := ftypBox("jpx ", "jpx ", "jpxb")
	layer := func(boxes ...jp2Child) jp2Child { return jp2Child{"jplh", joinJP2(boxes)} }
	long := jp2Child{"jp2c", cs[:len(cs)-9]} // the file ends inside its second codestream
	cut := jp2File(jpx, hdr, code, long)
	for _, c := range []struct {
		name string
		file []byte
		want string
	}{
		{"a second codestream", jp2File(jpx, hdr, code, code), "a JPX file with more than one codestream"},
		{"a second codestream behind other boxes", jp2File(jpx, hdr, code, jp2Child{"xml ", []byte("<a/>")}, code), "more than one codestream"},
		{"a second codestream that is cut short", cut[:len(cut)-200], "more than one codestream"},
		{"multiple codestream box", jp2File(jpx, hdr, code, jp2Child{"j2cx", nil}), "more than one codestream"},
		{"fragments", jp2File(jpx, hdr, jp2Child{"ftbl", nil}, jp2Child{"mdat", cs}), "a codestream in fragments (ftbl box)"},
		{"fragments behind a codestream", jp2File(jpx, hdr, code, jp2Child{"ftbl", nil}), "a codestream in fragments"},
		{"a composition", jp2File(jpx, hdr, jp2Child{"comp", nil}, code), "a composition (comp box)"},
		{"a composition behind the codestream", jp2File(jpx, hdr, code, jp2Child{"comp", nil}), "a composition (comp box)"},
		{"two layers", jp2File(jpx, hdr, layer(), code, layer()), "more than one compositing layer (jplh boxes)"},
		{"layer extensions", jp2File(jpx, hdr, code, jp2Child{"jclx", nil}), "more than one compositing layer (jclx box)"},
		{"a layer's own colors", jp2File(jpx, hdr, layer(jp2Child{"cgrp", nil}), code), "cgrp box in a jplh box"},
		{"a chroma key", jp2File(jpx, hdr, code, layer(jp2Child{"opct", []byte{2, 1, 0}})), "opct box in a jplh box"},
		{"a codestream's own palette", jp2File(jpx, hdr, jp2Child{"jpch", joinJP2([]jp2Child{{"pclr", nil}})}, code), "pclr box in a jpch box"},
		{"a header elsewhere", jp2File(jpx, jp2hBox(t, cs, jp2Child{"cref", nil}), code), "a header stored elsewhere"},
		{"fixed-point samples", jp2File(jpx, jp2hBox(t, cs, jp2Child{"pxfm", []byte{0, 1, 0, 0, 0x30, 4}}), code), "pxfm box, format 0x3004"},
		{"a JPEG codestream", jp2File(jpx, jp2Child{"jp2h", joinJP2([]jp2Child{{"ihdr", []byte{0, 0, 0, 16, 0, 0, 0, 16, 0, 1, 7, 5, 0, 0}}})}, code), "compression type 5"},
		// ML 1, FUAM, DCM, then features of Table M.14 with their masks.
		{"requirements", jp2File(jpx, jp2Child{"rreq", []byte{1, 0xC0, 0xC0, 0, 2, 0, 5, 0x80, 0, 17, 0x40, 0, 0}}, hdr, code), "(rreq box: 17, compositing)"},
		{"a vendor's requirement", jp2File(jpx, jp2Child{"rreq", append([]byte{1, 0x80, 0x80, 0, 0, 0, 1}, append(make([]byte, 16), 0x80)...)}, hdr, code), "(rreq box: a vendor's own)"},
		{"a brand not known", jp2File(ftypBox("abcd"), hdr, code, code), `a file of brand "abcd" with more than one codestream`},
		{"JPM", jp2File(ftypBox("jpm ", "jpm "), hdr, code), "a JPM compound image file (ISO/IEC 15444-6)"},
		{"MJ2", jp2File(ftypBox("mjp2", "mjp2"), jp2Child{"mdat", joinJP2([]jp2Child{code})}), "a Motion JPEG 2000 file (ISO/IEC 15444-3)"},
		{"HEIF", joinJP2([]jp2Child{ftypBox("j2ki", "mif1"), {"mdat", cs}}), `an ISO base media file such as HEIF (brand "j2ki"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, e := range fileDecodes {
				if c.name == "HEIF" && e.name == "image.DecodeConfig" {
					continue // the image package knows files by their first bytes, and these are not ours
				}
				checkRefusal(t, e.name, e.run(c.file), c.want)
			}
		})
	}
}

// TestFilesOfOneImageAreRead holds the line on its other side: a file a JP2 or
// JPH reader is said to read, whatever else it holds, and a JPX file whose
// boxes describe one image.
func TestFilesOfOneImageAreRead(t *testing.T) {
	gray, ht := oracleFile(t, extGray), oracleFile(t, extHT)
	hdr, code := jp2hBox(t, gray), jp2Child{"jp2c", gray}
	other := jp2Child{"jp2c", oracleFile(t, extRGB)}
	for _, c := range []struct {
		name string
		cs   []byte
		file []byte
	}{
		{"JP2", gray, jp2File(ftypBox("jp2 ", "jp2 "), hdr, code)},
		// T.800 I.5.4: "shall ignore all codestreams after the first".
		{"JP2 with a second codestream", gray, jp2File(ftypBox("jp2 ", "jp2 "), hdr, code, other)},
		// T.800 I.5.2: "jp2 " in the list says a JP2 reader reads it as meant.
		{"JPX that lists jp2, with a composition", gray, jp2File(ftypBox("jpx ", "jpx ", "jp2 "), hdr, jp2Child{"comp", nil}, code, other)},
		{"JPH", ht, jp2File(ftypBox("jph ", "jph "), jp2hBox(t, ht), jp2Child{"jp2c", ht})},
		// T.814 D.5, the note.
		{"JPH with a second codestream", ht, jp2File(ftypBox("jph ", "jph "), jp2hBox(t, ht), jp2Child{"jp2c", ht}, other)},
		{"JPX of one codestream", gray, jp2File(ftypBox("jpx ", "jpx ", "jpxb"),
			jp2Child{"rreq", []byte{1, 0xC0, 0x80, 0, 3, 0, 5, 0x80, 0, 36, 0x40, 0, 17, 0x20, 0, 0}}, // compositing is listed and not in DCM
			hdr, jp2Child{"jpch", joinJP2([]jp2Child{{"lbl ", []byte("one")}})}, jp2Child{"jplh", nil}, code, jp2Child{"xml ", []byte("<a/>")})},
		{"JPX that requires what the codestream says too", gray, jp2File(ftypBox("jpx ", "jpx "),
			jp2Child{"rreq", []byte{1, 0x80, 0x80, 0, 1, 0, 72, 0x80, 0, 0}}, hdr, code)},
		{"JPX with integers named as integers", gray, jp2File(ftypBox("jpx ", "jpx "), jp2hBox(t, gray, jp2Child{"pxfm", []byte{0, 1, 0, 0, 0, 0}}), code)},
		{"JPX with bytes behind its last box", gray, append(jp2File(ftypBox("jpx ", "jpx "), hdr, code), 0, 0, 0)},
		{"JPX whose codestream runs to the end of the file", gray, func() []byte {
			f := jp2File(ftypBox("jpx ", "jpx "), hdr, code)
			copy(f[len(f)-len(gray)-8:], []byte{0, 0, 0, 0})
			return f
		}()},
	} {
		t.Run(c.name, func(t *testing.T) {
			want, err := DecodeFloat(bytes.NewReader(c.cs))
			if err != nil {
				t.Fatal(err)
			}
			got, err := DecodeFloat(bytes.NewReader(c.file))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Components, want.Components) {
				t.Error("the samples are not the codestream's")
			}
			if _, err := Decode(bytes.NewReader(c.file)); err != nil {
				t.Errorf("Decode: %v", err)
			}
			if _, err := DecodeMetadata(bytes.NewReader(c.file)); err != nil {
				t.Errorf("DecodeMetadata: %v", err)
			}
		})
	}
}

// TestMalformedJPXHeadersAreErrors cuts the boxes that decide.
func TestMalformedJPXHeadersAreErrors(t *testing.T) {
	cs := oracleFile(t, extGray)
	code := jp2Child{"jp2c", cs}
	for _, rreq := range [][]byte{{}, {0}, {9}, {1, 0}, {1, 0, 0}, {1, 0, 0, 0, 1, 0}, {1, 0, 0, 0, 0}, {1, 0, 0, 0xFF, 0xFF, 0, 5, 1}} {
		f := jp2File(ftypBox("jpx ", "jpx "), jp2Child{"rreq", rreq}, code)
		if _, err := Decode(bytes.NewReader(f)); err == nil || !strings.Contains(err.Error(), "reader requirements box is malformed") {
			t.Errorf("rreq % x: %v", rreq, err)
		}
	}
	f := jp2File(ftypBox("jpx ", "jpx "), jp2Child{"jplh", []byte{0, 0, 0, 99, 'c', 'g', 'r', 'p'}}, code)
	if _, err := Decode(bytes.NewReader(f)); err == nil || !strings.Contains(err.Error(), "jplh box") {
		t.Errorf("a layer header cut short: %v", err)
	}
}

// TestBoxesBehindTheCodestreamAreSteppedOver has a media data box declare more
// than the file can hold behind the codestream, and holds what is read for it
// to nothing.
func TestBoxesBehindTheCodestreamAreSteppedOver(t *testing.T) {
	cs := oracleFile(t, extGray)
	f := jp2File(ftypBox("jpx ", "jpx "), jp2hBox(t, cs), jp2Child{"jp2c", cs})
	f = append(f, 0, 0, 0, 1, 'm', 'd', 'a', 't', 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF)
	big := make([]byte, 96<<20)
	underHeapGuard("a media data box behind the codestream", 48<<20, func() {
		if _, err := Decode(io.MultiReader(bytes.NewReader(f), bytes.NewReader(big))); err != nil {
			t.Error(err)
		}
	})
}

// TestSeveralChannelsOfOneColorAreRefusedByFormat holds defect 156. A channel
// definition box that gives color 2 to two channels, the greens of a Bayer
// pattern, is one a JPH file may have (T.814 D.6.2), and a JPX file that does
// not list jp2 (T.801 M.11.7.5). No image.Image holds them, and the error said
// the box was at fault and did not wrap ErrUnsupportedFeature. In a file for a
// JP2 reader the box is at fault (T.800 I.5.3.6). DecodeFloat returns the four
// components of each, and DecodeMetadata describes it.
func TestSeveralChannelsOfOneColorAreRefusedByFormat(t *testing.T) {
	src := transformImage(12, 10)
	var b bytes.Buffer
	if err := Encode(&b, src, &Options{Format: FormatJ2K, Lossless: true, HighThroughput: true, NumResolutions: 2}); err != nil {
		t.Fatal(err)
	}
	cs := b.Bytes()
	cdef := jp2Child{"cdef", cdefBody([3]uint16{0, 0, 1}, [3]uint16{1, 0, 2}, [3]uint16{2, 0, 2}, [3]uint16{3, 0, 3})}
	for _, c := range []struct {
		name    string
		ftyp    jp2Child
		allowed bool
	}{
		{"jph", ftypBox("jph ", "jph "), true},
		{"jpx", ftypBox("jpx ", "jpx "), true},
		{"jpx that lists jp2", ftypBox("jpx ", "jpx ", "jp2 "), false},
		{"jp2", ftypBox("jp2 ", "jp2 "), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			hdr := jp2hBox(t, cs, cdef)
			hdr.body = joinJP2(replacedBox("colr", enumColr(16))(splitJP2(t, hdr.body)))
			file := jp2File(c.ftyp, hdr, jp2Child{"jp2c", cs})
			for _, e := range fileDecodes {
				if !strings.HasPrefix(e.name, "Decode") || strings.HasPrefix(e.name, "DecodeFloat") || e.name == "DecodeMetadata" {
					continue
				}
				if e.name == "DecodeInt16" || e.name == "DecodeHalf" {
					continue // the samples are neither
				}
				checkSharedColor(t, e.name, e.run(file), c.allowed)
			}
			_, _, err := image.DecodeConfig(bytes.NewReader(file))
			checkSharedColor(t, "image.DecodeConfig", err, c.allowed)

			f, err := DecodeFloat(bytes.NewReader(file))
			if err != nil {
				t.Fatal(err)
			}
			for i, v := range src.Pix {
				if got := f.Components[i%4][i/4]; got != float32(v) {
					t.Fatalf("DecodeFloat: sample %d of component %d is %v, coded %d", i/4, i%4, got, v)
				}
			}
			if m, err := DecodeMetadata(bytes.NewReader(file)); err != nil || m.NumComponents != 4 {
				t.Errorf("DecodeMetadata: %+v, %v", m, err)
			}
		})
	}
}

// checkSharedColor holds an error to a refusal that says which decode reads
// the file where the format allows it, and to the box's fault elsewhere.
func checkSharedColor(t *testing.T, how string, err error, allowed bool) {
	t.Helper()
	if allowed {
		checkRefusal(t, how, err, "several channels of one color, such as those of a Bayer pattern")
		checkRefusal(t, how, err, "gives color 2 to channels 1 and 2; DecodeFloat returns the components as stored")
		return
	}
	if err == nil || errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), "(cdef) gives color 2 to channels 1 and 2") {
		t.Errorf("%s: %v, want an error of the box's that does not wrap ErrUnsupportedFeature", how, err)
	}
}

// TestAChannelOfApplicationColorIsRefusedByFormat holds the other half of
// defect 156. T.814 D.6.3 gives a JPH file a channel type of its own, 3, for a
// color the application defines, with any association. No image.Image holds
// one, and the error said T.800 Table I.16 reserves the type and did not wrap
// ErrUnsupportedFeature. It is reserved in a JP2 file, and in a JPX file, to
// whose types T.801 M.11.7.5 adds none; so is every type from 4 on in a JPH
// file too. DecodeFloat returns the components of each.
func TestAChannelOfApplicationColorIsRefusedByFormat(t *testing.T) {
	cs, stored := colorMethodCodestream(t, 8, true)
	for _, c := range []struct {
		name    string
		ftyp    jp2Child
		typ     uint16
		allowed bool
	}{
		{"jph", ftypBox("jph ", "jph "), 3, true},
		{"jph, type 4", ftypBox("jph ", "jph "), 4, false},
		{"jph, type 65534", ftypBox("jph ", "jph "), 65534, false},
		{"jpx", ftypBox("jpx ", "jpx "), 3, false},
		{"jpx that lists jp2", ftypBox("jpx ", "jpx ", "jp2 "), 3, false},
		{"jp2", ftypBox("jp2 ", "jp2 "), 3, false},
	} {
		for _, assoc := range []uint16{0, 3, 700, 65535} {
			t.Run(fmt.Sprintf("%s/association %d", c.name, assoc), func(t *testing.T) {
				hdr := jp2hBox(t, cs, jp2Child{"cdef", cdefBody([3]uint16{0, 0, 1}, [3]uint16{1, 0, 2}, [3]uint16{2, c.typ, assoc})})
				hdr.body = joinJP2(replacedBox("colr", enumColr(16))(splitJP2(t, hdr.body)))
				file := jp2File(c.ftyp, hdr, jp2Child{"jp2c", cs})
				check := func(how string, err error) {
					t.Helper()
					if c.allowed {
						checkRefusal(t, how, err, "a channel whose color the application defines")
						checkRefusal(t, how, err, "gives channel 2 type 3; DecodeFloat returns the components as stored")
						return
					}
					want := fmt.Sprintf("(cdef) gives channel 2 type %d, which T.800 Table I.16 reserves", c.typ)
					if err == nil || errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), want) {
						t.Errorf("%s: %v, want %q and not ErrUnsupportedFeature", how, err, want)
					}
				}
				_, err := Decode(bytes.NewReader(file))
				check("Decode", err)
				_, err = DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
				check("DecodeConfig with MatchOpenJPEG", err)
				_, _, err = image.DecodeConfig(bytes.NewReader(file))
				check("image.DecodeConfig", err)
				if !reflect.DeepEqual(componentSamples(t, file), stored) {
					t.Error("DecodeFloat does not return the stored samples")
				}
				if m, err := DecodeMetadata(bytes.NewReader(file)); err != nil || m.NumComponents != 3 {
					t.Errorf("DecodeMetadata: %+v, %v", m, err)
				}
			})
		}
	}
}
