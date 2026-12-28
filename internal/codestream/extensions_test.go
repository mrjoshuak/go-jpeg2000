package codestream

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// The segments are laid out by hand from ITU-T T.801 (06/2021), which is Part
// 2, T.809 for NSI, T.807 for SEC and T.810 for EPC and RED. What a decode of
// a file with them does is held in the package above.

// hexSIZWith is hexSIZ1 with another Rsiz.
func hexSIZWith(rsiz string) string { return "ff51 0029 " + rsiz + hexSIZ1[len("ff51 00290000"):] }

func TestHexSIZWithIsHexSIZ1(t *testing.T) {
	if !bytes.Equal(specHex(hexSIZWith("0000")), specHex(hexSIZ1)) {
		t.Fatal("hexSIZWith does not put Rsiz where hexSIZ1 has it")
	}
}

func TestUnsupportedExtension(t *testing.T) {
	const cod = "ff52 000c 00 00 0001 00 01 02 02 00 01"
	with := func(old, new string) string { return strings.Replace(cod, old, new, 1) }
	for _, c := range []struct {
		name   string
		stream []byte
		want   string // "" for none
		image  bool   // the header describes the image
	}{
		{"Part 1", specStream(hexSIZ1, hexCOD, hexQCD), "", true},
		{"every marker not read", specStream(hexSIZ1, hexCOD, hexQCD, "ff71 0002 ff70 0002 ff71 0002"), "visual masking (VMS", true},
		{"QPD", specStream(hexSIZ1, hexCOD, hexQCD, "ff5a 0002"), "quantization by precinct (QPD", true},
		{"NSI", specStream(hexSIZ1, "ff54 0002", hexCOD, hexQCD), "a volume (NSI", false},
		{"CBD", specStream(hexSIZ1, hexCOD, hexQCD, "ff78 0002"), "a multiple component transform (CBD", false},
		{"SGcod 2", specStream(hexSIZ1, with("0001 00", "0001 02"), hexQCD), "a multiple component transform, array-based (SGcod 2", false},
		{"SGcod 3", specStream(hexSIZ1, with("0001 00", "0001 03"), hexQCD), "a reserved component transform (SGcod 3)", false},
		{"SGcod 4", specStream(hexSIZ1, with("0001 00", "0001 04"), hexQCD), "a multiple component transform, wavelet-based (SGcod 4", false},
		{"SGcod 5", specStream(hexSIZ1, with("0001 00", "0001 05"), hexQCD), "a reserved component transform (SGcod 5)", false},
		{"SGcod 6", specStream(hexSIZ1, with("0001 00", "0001 06"), hexQCD), "array-based and wavelet-based (SGcod 6", false},
		{"SGcod 7", specStream(hexSIZ1, with("0001 00", "0001 07"), hexQCD), "a reserved component transform (SGcod 7)", false},
		{"a kernel", specStream(hexSIZ1, with("02 00 01", "02 00 05"), hexQCD), "an arbitrary wavelet kernel (SPcod transform 5", true},
		{"Scod 0x10", specStream(hexSIZ1, with("000c 00", "000c 10"), hexQCD), "a code-block partition with an offset (Scod 0x10", true},
		{"Scod 0x20", specStream(hexSIZ1, with("000c 00", "000c 20"), hexQCD), "a block coder extension (Scod 0x20", true},
		{"Scod 0x40", specStream(hexSIZ1, with("000c 00", "000c 40"), hexQCD), "a reserved coding style (Scod 0x40)", true},
		{"two COCs", specStream(hexSIZ3, hexCOD, hexQCD, "ff53 0009 02 00 01 02 02 00 03", "ff53 0009 01 08 01 02 02 00 01"), "(Scoc 0x08, ISO/IEC 15444-2), in the COC of component 1,", true},
		{"Rsiz 0x8100", specStream(hexSIZWith("8100"), hexCOD, hexQCD), "a multiple component transform (Rsiz 0x8100", false},
		{"Rsiz 0x9000", specStream(hexSIZWith("9000"), hexCOD, hexQCD), "a reserved capability (Rsiz 0x9000", true},
		{"Rsiz 0x0101, no Part 2", specStream(hexSIZWith("0101"), hexCOD, hexQCD), "", true},
		{"CAP, Parts 2, 11 and 15", specStream(hexSIZ1, "ff50 000c 40220000 0000 0000 8000", hexCOD, hexQCD), "", true},
		{"CAP, Part 8", specStream(hexSIZ1, "ff50 0008 01000000 0000", hexCOD, hexQCD), "a capability of ISO/IEC 15444-8", true},
		{"CAP, Part 17", specStream(hexSIZ1, "ff50 0008 00008000 0000", hexCOD, hexQCD), "a capability of ISO/IEC 15444-17", true},
		{"EPC, technique 0", specStream(hexSIZ1, hexCOD, hexQCD, "ff68 000e 0000 00000000 80 0000 0001 07"), "", true},
		{"EPC, technique 2 behind it", specStream(hexSIZ1, hexCOD, hexQCD, "ff68 0012 0000 00000000 80 0000 0001 07 0002 0000"), "error protection technique 2", true},
		{"EPC, a technique longer than the segment", specStream(hexSIZ1, hexCOD, hexQCD, "ff68 000d 0000 00000000 80 0000 00ff"), "", true},
		{"EPC with none", specStream(hexSIZ1, hexCOD, hexQCD, "ff68 0009 0000 00000000 40"), "", true},
		{"RED, error-free", specStream(hexSIZ1, hexCOD, hexQCD, "ff69 0003 40"), "", true},
		{"RED, errors", specStream(hexSIZ1, hexCOD, hexQCD, "ff69 0003 41"), "data with errors left in it", true},
	} {
		h, err := NewParser(bytes.NewReader(c.stream)).ReadHeader()
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		got := h.UnsupportedExtension()
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if s := h.HeaderIsNotTheImage(); (s == "") != c.image {
			t.Errorf("%s: HeaderIsNotTheImage = %q, want one: %v", c.name, s, !c.image)
		}
	}
}

// TestHeadersOnlyAnExtensionCanRead has the parser stop at a value it has no
// field for, or at one another part explains, and requires the error to name
// that part. A damaged header that declares nothing is not called unsupported.
func TestHeadersOnlyAnExtensionCanRead(t *testing.T) {
	for _, c := range []struct {
		name   string
		stream []byte
		want   string
	}{
		{"quantization style 4", specStream(hexSIZ1, hexCOD, "ff5c 0004 44 40"), "a variable deadzone (QCD: quantization style 4"},
		{"quantization style 9", specStream(hexSIZ3, hexCOD, hexQCD, "ff5d 0005 01 49 40"), "trellis coded quantization (QCC component 1"},
		{"decomposition 0x81", specStream(hexSIZ1, "ff52 000c 00 00 0001 00 81 02 02 00 01", hexQCD), "an arbitrary decomposition style (COD decomposition 0x81"},
		{"RGN style 1", specStream(hexSIZ1, hexCOD, hexQCD, "ff5e 0015 00 01 04", strings.Repeat("00", 16)), "a region of interest of arbitrary shape"},
		{"33 levels under a declared volume", specStream(hexSIZ1, "ff54 0002 ff52 000c 00 00 0001 00 21 02 02 00 01", hexQCD), "a volume (NSI"},
	} {
		_, err := NewParser(bytes.NewReader(c.stream)).ReadHeader()
		var ext *UnsupportedError
		if !errors.As(err, &ext) || !strings.Contains(err.Error(), c.want) || !strings.HasSuffix(err.Error(), "is not supported") {
			t.Errorf("%s: %v, want an UnsupportedError saying %q", c.name, err, c.want)
		}
	}
	_, err := NewParser(bytes.NewReader(specStream(hexSIZ1, "ff52 000c 00 00 0001 09 21 02 02 00 07", hexQCD))).ReadHeader()
	var ext *UnsupportedError
	if err == nil || errors.As(err, &ext) {
		t.Errorf("33 decomposition levels and nothing declared: %v, want an error that is not an UnsupportedError", err)
	}
}

func TestTilePartHeaderExtensions(t *testing.T) {
	main := specReadHeader(t, specStream(hexSIZ1, hexCOD, hexQCD))
	for _, c := range []struct{ name, segments, want string }{
		{"RLT", "ff94 0008 80000000 0009", ""},
		{"ADS", "ff73 0002", "an arbitrary decomposition style (ADS"},
		{"a kernel", "ff52 000c 00 00 0001 00 01 02 02 00 02", "an arbitrary wavelet kernel (SPcod transform 2"},
		{"RED", "ff69 0003 01", "data with errors left in it"},
	} {
		tph := &TilePartHeader{}
		if err := ParseTilePartHeader(main, specHex(c.segments), tph); err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		got := tph.UnsupportedExtension()
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if tph.Overrides() != (c.want != "") {
			t.Errorf("%s: Overrides = %v", c.name, tph.Overrides())
		}
	}
	for _, s := range []string{"ff68 0009 0000", "ff69 0001", "ff70 0001", "ff68"} {
		if err := ParseTilePartHeader(main, specHex(s), &TilePartHeader{}); err == nil {
			t.Errorf("% s: no error for a segment cut short", s)
		}
	}
}

func TestExtensionMarkersHaveNames(t *testing.T) {
	for m := range extensionMarkers {
		if m.String() == "UNKNOWN" || !strings.Contains(extensionMarkers[m], "("+m.String()+",") {
			t.Errorf("marker 0x%04X: %q does not name %s", uint16(m), extensionMarkers[m], m)
		}
	}
	for _, m := range []Marker{EPC, RED} {
		if m.String() == "UNKNOWN" {
			t.Errorf("marker 0x%04X has no name", uint16(m))
		}
	}
}
