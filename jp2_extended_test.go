package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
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
		{"JPX with whole boxes behind the codestream", gray, jp2File(ftypBox("jpx ", "jpx "), code, jp2Child{"uuid", make([]byte, 20)}, hdr,
			jp2Child{"xml ", []byte("<a/>")}, jp2Child{"free", nil})},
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

// splicedComponents is an HT codestream of n unsigned 8-bit components of
// 16x16, and its samples. Encode takes one, three or four, so this puts
// together n codestreams of one component: with no decomposition each holds
// one packet, and the packets of one with n are those in turn (T.800 B.12).
func splicedComponents(t *testing.T, n int) (cs []byte, stored [][]uint8) {
	t.Helper()
	const headerEnd = 12 + 2 // SOT and SOD
	var packets []byte
	for c := 0; c < n; c++ {
		g := image.NewGray(image.Rect(0, 0, 16, 16))
		for i := range g.Pix {
			g.Pix[i] = uint8(i*(7+2*c) + 31*c)
		}
		var b bytes.Buffer
		if err := Encode(&b, g, &Options{Format: FormatJ2K, Lossless: true, HighThroughput: true, NumResolutions: 1}); err != nil {
			t.Fatal(err)
		}
		one := b.Bytes()
		sot := bytes.Index(one, []byte{0xFF, 0x90, 0, 10})
		if c == 0 {
			cs = append(cs, one[:sot+headerEnd]...)
		}
		packets = append(packets, one[sot+headerEnd:len(one)-2]...)
		stored = append(stored, g.Pix)
	}
	sot := len(cs) - headerEnd
	binary.BigEndian.PutUint32(cs[sot+6:], uint32(headerEnd+len(packets)))
	// SIZ follows SOC: Lsiz at 4, Csiz at 40, and three bytes a component.
	binary.BigEndian.PutUint16(cs[4:], uint16(38+3*n))
	binary.BigEndian.PutUint16(cs[40:], uint16(n))
	siz := append([]byte(nil), cs[:42]...)
	for c := 0; c < n; c++ {
		siz = append(siz, 7, 1, 1)
	}
	cs = append(append(siz, cs[45:]...), packets...)
	return append(cs, 0xFF, 0xD9), stored
}

// TestChannelDefinitionsAreFaultsOrUnsupported holds the two questions asked of
// a channel definition box apart: whether the format of the file allows it, and
// whether an image.Image holds what it says. A box at fault gets an error that
// does not wrap ErrUnsupportedFeature, and one that is only not returned gets
// one that does and names DecodeFloat. They were one pass, and the answer was
// whichever record came first: a JPH file with two opacities, which T.814
// D.6.1 forbids, was called unsupported, and a second description of a channel,
// which T.800 I.5.3.6 allows, malformed. DecodeFloat returns the components of
// every file, and DecodeMetadata describes it.
func TestChannelDefinitionsAreFaultsOrUnsupported(t *testing.T) {
	const none = 65535
	type def = [3]uint16
	rgb := func(more ...def) []def { return append([]def{{0, 0, 1}, {1, 0, 2}, {2, 0, 3}}, more...) }
	const (
		returned = iota
		unsupported
		fault
	)
	type verdict struct {
		kind int
		says string
	}
	ok := verdict{}
	missing := verdict{fault, "defines 2 colors"}
	noColor := verdict{unsupported, "a color channel associated with no color"}
	several := verdict{unsupported, "a channel with several descriptions"}
	oneColor := verdict{unsupported, "an opacity channel that applies to one color"}
	ofNothing := verdict{unsupported, "an opacity channel associated with neither the image nor a color"}
	twoOpacities := verdict{unsupported, "more than one opacity channel"}
	equalPair := verdict{fault, "gives type 1 and association 0 to channels 3 and 4; T.800 I.5.3.6"}
	second := verdict{fault, "more than one description of an opacity; T.814 D.6.1"}
	notWhole := verdict{fault, "T.814 D.6.1 requires 0, the whole image"}
	bayer := verdict{unsupported, "several channels of one color"}
	for _, c := range []struct {
		name          string
		n             int
		enumCS        uint32
		defs          []def
		jp2, jph, jpx verdict // jpx: a JPX file that does not list jp2
	}{
		{"RGB and a color channel of no color", 4, 16, rgb(def{3, 0, none}), noColor, noColor, noColor},
		{"the same, listed first", 4, 16, []def{{3, 0, none}, {0, 0, 1}, {1, 0, 2}, {2, 0, 3}}, noColor, noColor, noColor},
		{"RGB and two color channels of no color", 5, 16, rgb(def{3, 0, none}, def{4, 0, none}), noColor, noColor, noColor},
		{"gray and a color channel of no color", 2, 17, []def{{0, 0, 1}, {1, 0, none}}, noColor, noColor, noColor},
		{"a color channel of no color for blue", 3, 16, []def{{0, 0, 1}, {1, 0, 2}, {2, 0, none}}, missing, missing, missing},

		{"the example of T.800 I.5.3.6", 5, 16, rgb(def{3, 1, 1}, def{3, 1, 2}, def{4, 1, 3}), oneColor, notWhole, oneColor},
		{"one opacity for R, G and B", 4, 16, rgb(def{3, 1, 1}, def{3, 1, 2}, def{3, 1, 3}), oneColor, notWhole, oneColor},
		{"an opacity recorded twice", 4, 16, rgb(def{3, 1, 0}, def{3, 1, 0}), ok, ok, ok},
		{"a color recorded twice", 3, 16, rgb(def{0, 0, 1}), ok, ok, ok},
		{"one channel as R, G and B", 1, 16, []def{{0, 0, 1}, {0, 0, 2}, {0, 0, 3}}, several, several, several},
		{"one channel as blue and as the opacity", 3, 16, rgb(def{2, 1, 0}), several, several, several},

		{"two opacities of the image", 5, 16, rgb(def{3, 1, 0}, def{4, 1, 0}), equalPair, second, twoOpacities},
		{"an opacity and a premultiplied one", 5, 16, rgb(def{3, 1, 0}, def{4, 2, 0}), twoOpacities, second, twoOpacities},
		{"an opacity for red", 4, 16, rgb(def{3, 1, 1}), oneColor, notWhole, oneColor},
		{"a premultiplied opacity for green", 4, 16, rgb(def{3, 2, 2}), oneColor, notWhole, oneColor},
		{"opacities for red and for green", 5, 16, rgb(def{3, 1, 1}, def{4, 1, 2}), oneColor, notWhole, oneColor},
		{"an opacity of nothing", 4, 16, rgb(def{3, 1, none}), ofNothing, notWhole, ofNothing},

		{"RGB in order", 3, 16, rgb(), ok, ok, ok},
		{"RGB and an opacity", 4, 16, rgb(def{3, 1, 0}), ok, ok, ok},
		{"RGB and a channel of no stated type", 4, 16, rgb(def{3, none, none}),
			verdict{unsupported, "a channel of unspecified type"}, verdict{unsupported, "a channel of unspecified type"}, verdict{unsupported, "a channel of unspecified type"}},
		{"two greens", 4, 16, []def{{0, 0, 1}, {1, 0, 2}, {2, 0, 2}, {3, 0, 3}}, verdict{fault, "gives color 2 to channels 1 and 2"}, bayer, bayer},
		{"two greens and no blue", 3, 16, []def{{0, 0, 1}, {1, 0, 2}, {2, 0, 2}}, verdict{fault, "gives color 2 to channels 1 and 2"}, missing, missing},
		// The fault is the last record, behind one that is only unsupported.
		{"an opacity for red, and a reserved type", 5, 16, rgb(def{3, 1, 1}, def{4, 9, 0}),
			verdict{fault, "Table I.16 reserves"}, notWhole, verdict{fault, "Table I.16 reserves"}},
	} {
		cs, stored := splicedComponents(t, c.n)
		for _, f := range []struct {
			name string
			ftyp jp2Child
			want verdict
		}{
			{"jp2", ftypBox("jp2 ", "jp2 "), c.jp2},
			{"jpx that lists jp2", ftypBox("jpx ", "jpx ", "jp2 "), c.jp2},
			{"jph", ftypBox("jph ", "jph "), c.jph},
			{"jpx", ftypBox("jpx ", "jpx "), c.jpx},
		} {
			t.Run(c.name+"/"+f.name, func(t *testing.T) {
				hdr := jp2hBox(t, cs, jp2Child{"cdef", cdefBody(c.defs...)})
				hdr.body = joinJP2(replacedBox("colr", enumColr(c.enumCS))(splitJP2(t, hdr.body)))
				file := jp2File(f.ftyp, hdr, jp2Child{"jp2c", cs})
				check := func(how string, err error) {
					t.Helper()
					switch {
					case f.want.kind == returned && err == nil:
					case f.want.kind == returned:
						t.Errorf("%s: %v", how, err)
					case err == nil:
						t.Errorf("%s: no error, want %q", how, f.want.says)
					case errors.Is(err, ErrUnsupportedFeature) != (f.want.kind == unsupported) || !strings.Contains(err.Error(), f.want.says):
						t.Errorf("%s: wraps ErrUnsupportedFeature %v: %v; want %v and %q", how, errors.Is(err, ErrUnsupportedFeature), err, f.want.kind == unsupported, f.want.says)
					case f.want.kind == unsupported && !strings.Contains(err.Error(), "DecodeFloat returns the components as stored"):
						t.Errorf("%s: %v, and it does not say which decode reads the file", how, err)
					}
				}
				img, err := Decode(bytes.NewReader(file))
				check("Decode", err)
				_, _, err = image.DecodeConfig(bytes.NewReader(file))
				check("image.DecodeConfig", err)
				if img != nil {
					for i := range stored[0] {
						at := color.NRGBAModel.Convert(img.At(i%16, i/16)).(color.NRGBA)
						want := color.NRGBA{stored[0][i], stored[1][i], stored[2][i], 255}
						if c.n == 4 {
							want.A = stored[3][i]
						}
						if at != want {
							t.Fatalf("pixel %d is %v, coded %v", i, at, want)
						}
					}
				}
				p, err := DecodeFloat(bytes.NewReader(file))
				if err != nil {
					t.Fatal(err)
				}
				for k := range stored {
					for i, v := range stored[k] {
						if p.Components[k][i] != float32(v) {
							t.Fatalf("DecodeFloat: component %d sample %d is %v, coded %d", k, i, p.Components[k][i], v)
						}
					}
				}
				if m, err := DecodeMetadata(bytes.NewReader(file)); err != nil || m.NumComponents != c.n {
					t.Errorf("DecodeMetadata: %+v, %v", m, err)
				}
			})
		}
	}
}

// TestAFileHasOneHeaderBoxInFrontOfItsCodestream holds defect 167. A second
// JP2 header box replaced the first, and a file with none in front of its
// codestream was decoded with its color not known, so an sYCC file came back
// unconverted with no error. T.800 I.5.3 has "one and only one", "before the
// Contiguous Codestream box", so a file for a JP2 or JPH reader that has not
// is malformed, for every read and in every mode. T.801 M.11.5 lets a JPX file
// have it anywhere, where it is read, or leave it out, and then the image header
// box, which every JPX file has (Table M.13), is in its codestream header box
// (M.11.6). One with neither is malformed (defect 207), and a tolerant decode
// returns its samples as stored and lists that.
func TestAFileHasOneHeaderBoxInFrontOfItsCodestream(t *testing.T) {
	var hdr, code jp2Child
	for _, c := range splitJP2(t, readOracle(t, "sycc.jp2")) {
		switch c.typ {
		case "jp2h":
			hdr = c
		case "jp2c":
			code = c
		}
	}
	srgb := jp2Child{"jp2h", joinJP2(replacedBox("colr", enumColr(16))(splitJP2(t, hdr.body)))}
	xml := jp2Child{"xml ", []byte("<a/>")}
	jpch := jp2Child{"jpch", joinJP2(splitJP2(t, hdr.body)[:1])}
	const second, none = "more than one JP2 header box (jp2h); T.800 I.5.3", "no JP2 header box (jp2h) comes before the codestream; T.800 I.5.3"
	reads := append(append([]entryPoint(nil), fileDecodes...),
		entryPoint{"DecodeConfig, Tolerant", func(f []byte) error {
			_, err := DecodeConfig(bytes.NewReader(f), &Config{Tolerance: Tolerant, Report: &Report{}})
			return err
		}},
		entryPoint{"DecodeConfig, MatchOpenJPEG", func(f []byte) error {
			_, err := DecodeConfig(bytes.NewReader(f), &Config{MatchOpenJPEG: true})
			return err
		}})

	want, err := Decode(bytes.NewReader(jp2File(ftypBox("jpx ", "jpx "), hdr, code)))
	if err != nil {
		t.Fatal(err)
	}
	stored, err := Decode(bytes.NewReader(code.body))
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(want, stored) {
		t.Fatal("the conversion changes nothing, so the files below cannot show that it is made")
	}
	for _, brands := range [][]string{{"jp2 ", "jp2 "}, {"jph ", "jph "}, {"jpx ", "jpx ", "jp2 "}, {"jpx ", "jpx ", "jph "}, {"jpx ", "jpx "}} {
		one := len(brands) > 2 || brands[0] != "jpx " // a JP2 or JPH reader reads it
		for _, c := range []struct {
			name     string
			boxes    []jp2Child
			one, jpx string      // the fault, or "" for a file that is read
			img      image.Image // what a file that is read holds
		}{
			{"in its place", []jp2Child{hdr, code}, "", "", want},
			{"two", []jp2Child{hdr, srgb, code}, second, second, nil},
			{"two alike", []jp2Child{hdr, hdr, code}, second, second, nil},
			{"behind the codestream", []jp2Child{code, hdr}, none, "", want},
			{"behind the codestream and another box", []jp2Child{code, xml, hdr, xml}, none, "", want},
			{"two behind the codestream", []jp2Child{code, hdr, srgb}, none, second, nil},
			{"none", []jp2Child{code}, none, noHeaderBoxes, stored},
			{"none, and an image header box in a codestream header box", []jp2Child{jpch, code}, none, "", stored},
			{"none, and an image header box in a codestream header box behind", []jp2Child{code, jpch}, none, "", stored},
			// A JP2 file is read as far as its first codestream, which is what
			// lets its metadata be had from its start (defect 123).
			{"a second behind the codestream", []jp2Child{hdr, code, srgb}, "", second, want},
		} {
			fault := c.jpx
			if one {
				fault = c.one
			}
			t.Run(fmt.Sprint(brands, " ", c.name), func(t *testing.T) {
				file := jp2File(append([]jp2Child{ftypBox(brands...)}, c.boxes...)...)
				if fault == "" {
					img, err := Decode(bytes.NewReader(file))
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(img, c.img) {
						t.Error("the image is not the one its header box describes")
					}
					if _, err := DecodeMetadata(bytes.NewReader(file)); err != nil {
						t.Error(err)
					}
					report := &Report{}
					if _, err := DecodeConfig(bytes.NewReader(file), &Config{Tolerance: Tolerant, Report: report}); err != nil || len(report.Tolerated) != 0 {
						t.Errorf("Tolerant: %v, tolerated %v", err, report.Tolerated)
					}
					return
				}
				for _, e := range reads {
					if fault == noHeaderBoxes && e.name == "DecodeConfig, Tolerant" {
						report := &Report{}
						img, err := DecodeConfig(bytes.NewReader(file), &Config{Tolerance: Tolerant, Report: report})
						if err != nil || !reflect.DeepEqual(img, c.img) || len(report.Tolerated) != 1 || !strings.Contains(report.Tolerated[0].Error(), fault) {
							t.Errorf("%s: %v, tolerated %v, or not the samples as stored", e.name, err, report.Tolerated)
						}
						continue
					}
					err := e.run(file)
					if err == nil || errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), fault) {
						t.Errorf("%s: %v; want a fault of the file, %q", e.name, err, fault)
					}
					if fault == noHeaderBoxes && !errors.Is(err, ErrTruncated) {
						t.Errorf("%s: %v; want ErrTruncated: the file may go on", e.name, err)
					}
				}
			})
		}
	}

	// A header box behind the codestream that the file ends inside.
	file := jp2File(ftypBox("jpx ", "jpx "), code, hdr)
	file = file[:len(file)-3]
	for _, e := range fileDecodes {
		if err := e.run(file); !errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "inside its \"jp2h\" box") {
			t.Errorf("%s of a header box cut short: %v, want ErrTruncated", e.name, err)
		}
	}
	report := &Report{}
	if _, err := DecodeConfig(bytes.NewReader(file), &Config{Tolerance: Tolerant, Report: report}); err != nil || len(report.Tolerated) != 1 {
		t.Errorf("Tolerant of a header box cut short: %v, tolerated %v", err, report.Tolerated)
	}
}

// TestAFileHasTheChannelsOfItsColorspace holds defect 181. Every EnumCS of T.800
// Table I.10 and T.801 Table M.25, and a reserved number, labels files of one to
// five components of 8 bits, and of one of one bit, with no channel definition
// box and with one that says the same of the channels. The two have one verdict,
// in kind too: only the first was held to the number of colors when it had the
// box, so one component labeled CMY came back as gray, with 0% ink black. A
// count no standard gives the colorspace, and a bi-level sample of more than one
// bit, are faults of the file. Two and five components are what no image.Image
// holds, whatever the label: unsupported, as in a raw codestream, so that a
// caller goes on to DecodeFloat, which returns every component. Files of many
// bands are written with labels 16 and 17 and no channel definition box. Config.MatchOpenJPEG returns each as stored, as
// opj_decompress 2.5.4 does.
func TestAFileHasTheChannelsOfItsColorspace(t *testing.T) {
	colorsOf := map[uint32]int{0: 1, 1: 3, 3: 3, 4: 3, 9: 3, 11: 3, 12: 4, 14: 3, 15: 1, 16: 3, 17: 1, 18: 3, 19: 3,
		20: 3, 21: 3, 22: 3, 23: 3, 24: 3, 25: 3, 26: 1}
	// Refused at the right count too: no definition to convert by, or, for 20,
	// none at 8 bits.
	unsupported := map[uint32]bool{1: true, 9: true, 14: true, 19: true, 20: true, 21: true, 25: true, 26: true}
	unchanged := map[uint32]bool{12: true, 14: true} // by Config.MatchOpenJPEG

	bit := image.NewGray(image.Rect(0, 0, 16, 16))
	for i := range bit.Pix {
		bit.Pix[i] = uint8(i%3/2) * 255
	}
	var oneBit bytes.Buffer
	if err := Encode(&oneBit, bit, &Options{Format: FormatJ2K, Lossless: true, Precision: 1}); err != nil {
		t.Fatal(err)
	}
	type file struct {
		n, depth int
		cs       []byte
		stored   [][]uint8
	}
	files := []file{{1, 1, oneBit.Bytes(), [][]uint8{bit.Pix}}}
	for n := 1; n <= 5; n++ {
		cs, stored := splicedComponents(t, n)
		files = append(files, file{n, 8, cs, stored})
	}
	for _, f := range files {
		for enumcs, colors := range colorsOf {
			// A fourth channel of a space of three colors is an opacity.
			given := f.n
			if f.n == 4 && colors == 3 {
				given = 3
			}
			bilevel := enumcs == 0 || enumcs == 15
			graySRGB := enumcs == 16 && f.n == 1
			fault := given != colors && !graySRGB || bilevel && f.depth != 1
			for _, defined := range []bool{false, true} {
				t.Run(fmt.Sprintf("%d, %d of %d bits, cdef %v", enumcs, f.n, f.depth, defined), func(t *testing.T) {
					var rows [][3]uint16
					for c := 0; c < f.n; c++ {
						row := [3]uint16{uint16(c), 0, uint16(c + 1)}
						if c == given {
							row = [3]uint16{uint16(c), 2, 0}
						}
						rows = append(rows, row)
					}
					hdr := jp2hBox(t, f.cs)
					boxes := replacedBox("colr", enumColr(enumcs))(splitJP2(t, hdr.body))
					if defined {
						boxes = append(boxes, jp2Child{"cdef", cdefBody(rows...)})
					}
					hdr.body = joinJP2(boxes)
					data := jp2File(ftypBox("jp2 ", "jp2 "), hdr, jp2Child{"jp2c", f.cs})
					img, err := Decode(bytes.NewReader(data))
					_, _, cerr := image.DecodeConfig(bytes.NewReader(data))
					if (err == nil) != (cerr == nil) || errors.Is(err, ErrUnsupportedFeature) != errors.Is(cerr, ErrUnsupportedFeature) {
						t.Errorf("Decode: %v; image.DecodeConfig: %v", err, cerr)
					}
					switch {
					case f.n == 2 || f.n == 5:
						if !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), "an image.Image") {
							t.Errorf("%T, %v; want ErrUnsupportedFeature for the count", img, err)
						}
						if _, err := DecodeConfig(bytes.NewReader(data), &Config{MatchOpenJPEG: true}); !errors.Is(err, ErrUnsupportedFeature) {
							t.Errorf("with MatchOpenJPEG: %v; want ErrUnsupportedFeature", err)
						}
					case fault:
						if err == nil || errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), fmt.Sprintf("(EnumCS %d)", enumcs)) {
							t.Errorf("%T, %v; want a fault of the file that names the colorspace", img, err)
						}
					case unsupported[enumcs]:
						if !errors.Is(err, ErrUnsupportedFeature) {
							t.Errorf("%T, %v; want ErrUnsupportedFeature", img, err)
						}
					case err != nil:
						t.Error(err)
					case graySRGB:
						// Kept: the samples are right as they stand, OpenJPEG returns
						// them, and such files are likely to exist.
						for i, v := range f.stored[0] {
							want := v
							if f.depth == 1 {
								want = v & 1 * 255
							}
							if img.(*image.Gray).Pix[i] != want {
								t.Fatalf("pixel %d is %d, coded %d", i, img.(*image.Gray).Pix[i], want)
							}
						}
					}
					if p, err := DecodeFloat(bytes.NewReader(data)); err != nil || len(p.Components) != f.n {
						t.Errorf("DecodeFloat: %v", err)
					} else if f.depth == 8 {
						for c, plane := range p.Components {
							for i, v := range plane {
								if v != float32(f.stored[c][i]) {
									t.Fatalf("DecodeFloat: component %d sample %d is %v, coded %d", c, i, v, f.stored[c][i])
								}
							}
						}
					}
					if m, err := DecodeMetadata(bytes.NewReader(data)); err != nil || m.NumComponents != f.n {
						t.Errorf("DecodeMetadata: %v", err)
					}
					if !fault || unchanged[enumcs] || f.n == 2 || f.n == 5 || defined && f.n == 4 {
						return // four that are all colors are an image.Image's only as CMYK
					}
					img, err = DecodeConfig(bytes.NewReader(data), &Config{MatchOpenJPEG: true})
					if err != nil {
						t.Fatalf("with MatchOpenJPEG: %v", err)
					}
					for i := 0; i < 256; i++ {
						r, g, b, _ := img.At(i%16, i/16).RGBA()
						for c, v := range []uint32{r, g, b}[:min(f.n, 3)] {
							if f.depth == 8 && uint8(v>>8) != f.stored[c][i] {
								t.Fatalf("with MatchOpenJPEG pixel %d is %v, stored %d in component %d", i, img.At(i%16, i/16), f.stored[c][i], c)
							}
						}
					}
				})
			}
		}
	}
}
