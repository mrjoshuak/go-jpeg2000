package codestream

import (
	"bytes"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// Shared pieces for the tests that check this package against ISO/IEC 15444-1
// and against bytes written by other implementations.
//
// Marker segments are written as hexadecimal text, field by field, so that a
// reader can check each one against the tables of Annex A without running
// anything. Nothing here computes a length or a field from the code under
// test: the lengths in the fixtures are the ones the standard prescribes for
// the fields that follow them.

// knownDefect skips a test whose expectation comes from the standard and which
// the code under test does not meet. The test stays in the tree as the
// statement of what is wrong; delete the call once the defect is fixed and the
// test starts guarding the fix.
//
// Run with J2K_RUN_DEFECT_TESTS=1 to execute these tests and see them fail.
func knownDefect(t *testing.T, what string) {
	t.Helper()
	if os.Getenv("J2K_RUN_DEFECT_TESTS") == "" {
		t.Skip("DEFECT: " + what)
	}
}

// specHex decodes hexadecimal text, ignoring the whitespace used to lay fields
// out.
func specHex(parts ...string) []byte {
	b, err := hex.DecodeString(strings.Join(strings.Fields(strings.Join(parts, "")), ""))
	if err != nil {
		panic("bad hex in test fixture: " + err.Error())
	}
	return b
}

// specStream assembles SOC, the given marker segments and the SOT marker code
// that ends the main header.
func specStream(segments ...string) []byte {
	return specHex(hexSOC, strings.Join(segments, ""), hexSOT)
}

// specReadHeader parses a main header that is expected to be valid.
func specReadHeader(t *testing.T, stream []byte) *Header {
	t.Helper()
	h, err := NewParser(bytes.NewReader(stream)).ReadHeader()
	if err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	return h
}

const (
	hexSOC = "ff4f"
	hexSOT = "ff90"

	// hexSIZ1 is a SIZ marker segment (A.5.1) for a 16x16 image of one 8-bit
	// unsigned component in a single tile.
	hexSIZ1 = "ff51 0029" + // SIZ, Lsiz = 38 + 3*1 = 41
		"0000" + // Rsiz
		"00000010 00000010" + // Xsiz, Ysiz = 16, 16
		"00000000 00000000" + // XOsiz, YOsiz
		"00000010 00000010" + // XTsiz, YTsiz = 16, 16
		"00000000 00000000" + // XTOsiz, YTOsiz
		"0001" + // Csiz
		"07 01 01" // Ssiz = 7 (8 bits unsigned), XRsiz = 1, YRsiz = 1

	// hexSIZ3 is the same image with three components.
	hexSIZ3 = "ff51 002f" + // SIZ, Lsiz = 38 + 3*3 = 47
		"0000" +
		"00000010 00000010" +
		"00000000 00000000" +
		"00000010 00000010" +
		"00000000 00000000" +
		"0003" +
		"07 01 01" + "07 01 01" + "07 01 01"

	// hexCOD is a COD marker segment (A.6.1): no precincts, LRCP, one layer,
	// no component transform, NL = 1, 64x64 code-blocks, 5/3 reversible.
	hexCOD = "ff52 000c" + // COD, Lcod = 12
		"00" + // Scod
		"00 0001 00" + // SGcod: progression, layers, MCT
		"01 04 04 00 01" // SPcod: NL, xcb-2, ycb-2, style, transformation

	// hexQCD is a QCD marker segment (A.6.4) for the reversible transform of
	// an 8-bit component at NL = 1: two guard bits, no quantization, and
	// exponents 8, 9, 9, 10 for LL, HL, LH, HH.
	hexQCD = "ff5c 0007" + // QCD, Lqcd = 3 + (3*NL + 1) = 7
		"40" + // Sqcd: guard bits 2 (top three bits), style 0
		"40 48 48 50" // SPqcd: exponent in the top five bits of each byte
)

// hexSIZ257 is a SIZ marker segment for a 16x16 image of 257 8-bit components,
// the smallest count at which Ccoc, Cqcc, Crgn, CSpoc and CEpoc widen to 16
// bits (Tables A.22, A.31, A.24 and A.32).
var hexSIZ257 = "ff51 0329" + // SIZ, Lsiz = 38 + 3*257 = 809 = 0x329
	"0000" +
	"00000010 00000010" +
	"00000000 00000000" +
	"00000010 00000010" +
	"00000000 00000000" +
	"0101" + // Csiz = 257
	strings.Repeat("07 01 01", 257)

// Main headers written by other implementations. Each is the start of a real
// codestream, cut immediately after the first SOT marker code, which is where
// ReadHeader stops. The test image, in.ppm, is 13x11 with pixel (x, y) =
// ((19x + 7y) mod 256, (5x + 23y + 40) mod 256, (3xy + 11) mod 256); in16.pgm
// is 13x11 16-bit with (4099x + 257y + 1000) mod 65536; in.pfm is 13x11
// binary32 with (x - 6) / 4 + y / 8.

// opjLossyHeader was written by OpenJPEG 2.5.4:
//
//	opj_compress -i in.ppm -o a.j2k -n 3 -b 32,16 -c '[64,64],[32,32],[16,16]' \
//	    -p RPCL -SOP -EPH -I -r 20,10,1 -d 5,3 -t 8,8 -T 2,1 -M 8 -C hand -TLM
//
// and opj_dump -i a.j2k reports, from its own parser:
//
//	x0=5, y0=3, x1=18, y1=14, numcomps=3, each dx=1 dy=1 prec=8 sgnd=0
//	tx0=2, ty0=1, tdx=8, tdy=8, tw=2, th=2
//	csty=0x7, prg=0x2, numlayers=3, mct=1
//	numresolutions=3, cblkw=2^5, cblkh=2^4, cblksty=0x8, qmfbid=0
//	preccintsize (w,h)=(4,4) (5,5) (6,6)
//	qntsty=2, numgbits=2
//	stepsizes (m,e)=(1874,11) (5,10) (5,10) (71,10) (2003,10) (2003,10) (1890,10)
//	tile-parts at 123..466, 466..876, 876..1273, 1273..1728
var opjLossyHeader = specHex(
	"ff4f ff51 002f 0000 0000 0012 0000 000e",
	"0000 0005 0000 0003 0000 0008 0000 0008",
	"0000 0002 0000 0001 0003 0701 0107 0101",
	"0701 01ff 5200 0f07 0200 0301 0203 0208",
	"0044 5566 ff5c 0011 425f 5250 0550 0550",
	"4757 d357 d357 62ff 5500 1800 5000 0000",
	"0157 0100 0001 9a02 0000 018d 0300 0001",
	"c7ff 6400 0800 0168 616e 64ff 90",
)

// opjReversibleROIHeader was written by OpenJPEG 2.5.4:
//
//	opj_compress -i in.ppm -o b.j2k -n 3 -ROI c=1,U=5 -r 1
//
// and opj_dump -i b.j2k reports:
//
//	x0=0, y0=0, x1=13, y1=11, numcomps=3, each dx=1 dy=1 prec=8 sgnd=0
//	tx0=0, ty0=0, tdx=13, tdy=11, tw=1, th=1
//	csty=0, prg=0, numlayers=1, mct=1
//	numresolutions=3, cblkw=2^6, cblkh=2^6, cblksty=0, qmfbid=1
//	qntsty=0, numgbits=2
//	stepsizes (m,e)=(0,8) (0,9) (0,9) (0,10) (0,9) (0,9) (0,10)
//	roishift=0 for components 0 and 2, roishift=5 for component 1
var opjReversibleROIHeader = specHex(
	"ff4f ff51 002f 0000 0000 000d 0000 000b",
	"0000 0000 0000 0000 0000 000d 0000 000b",
	"0000 0000 0000 0000 0003 0701 0107 0101",
	"0701 01ff 5200 0c00 0000 0101 0204 0400",
	"01ff 5c00 0a40 4048 4850 4848 50ff 5e00",
	"0501 0005 ff64 0025 0001 4372 6561 7465",
	"6420 6279 204f 7065 6e4a 5045 4720 7665",
	"7273 696f 6e20 322e 352e 34ff 90",
)

// ojphReversibleFloatHeader was written by OpenJPH 0.33.0:
//
//	ojph_compress -i in.pfm -o fr.j2c -num_decomps 2 -reversible true
//
// OpenJPH has no dump tool, so the fields are read off the bytes with the
// tables of Annex A, CAP's among them, and the NLT definition of ISO/IEC
// 15444-2 A.3.10:
//
//	ff51 0029                  SIZ, Lsiz = 41
//	c200                       Rsiz
//	0000000d 0000000b          Xsiz = 13, Ysiz = 11
//	00000000 00000000          XOsiz, YOsiz
//	0000000d 0000000b          XTsiz = 13, YTsiz = 11
//	00000000 00000000          XTOsiz, YTOsiz
//	0001                       Csiz = 1
//	9f 01 01                   Ssiz = 0x9f: signed, 32 bits; XRsiz = YRsiz = 1
//	ff50 0008                  CAP, Lcap = 8
//	00020000                   Pcap: bit 15 set, Part 15
//	0015                       Ccap15
//	ff52 000c                  COD, Lcod = 12
//	00 02 0001 00              Scod = 0; RPCL, 1 layer, no component transform
//	02 04 04 40 01             NL = 2, 64x64 blocks, style 0x40 (HT), 5/3
//	ff5c 000a                  QCD, Lqcd = 3 + 7 = 10
//	80                         Sqcd: guard bits 4, style 0
//	f0 f8 f8 f8 f0 f0 f0       exponents 30, 31, 31, 31, 30, 30, 30
//	ff76 0006                  NLT, Lnlt = 6
//	ffff 9f 03                 Cnlt = all components, BDnlt = signed 32, Tnlt = 3
//	ff64 0017 0001 ...         COM, Latin-1, "OpenJPH Ver 0.33.0."
var ojphReversibleFloatHeader = specHex(
	"ff4f ff51 0029 c200 0000 000d 0000 000b",
	"0000 0000 0000 0000 0000 000d 0000 000b",
	"0000 0000 0000 0000 0001 9f01 01ff 5000",
	"0800 0200 0000 15ff 5200 0c00 0200 0100",
	"0204 0440 01ff 5c00 0a80 f0f8 f8f8 f0f0",
	"f0ff 7600 06ff ff9f 03ff 6400 1700 014f",
	"7065 6e4a 5048 2056 6572 2030 2e33 332e",
	"302e ff90",
)

// ojphReversible16Header was written by OpenJPH 0.33.0:
//
//	ojph_compress -i in16.pgm -o h16.j2c -num_decomps 1 -reversible true
//
//	ff51 0029 4000 ... 0001    SIZ as above with Rsiz = 0x4000
//	0f 01 01                   Ssiz = 0x0f: unsigned, 16 bits
//	ff50 0008 00020000 0009    CAP: Pcap bit 15, Ccap15 = 9
//	ff52 000c                  COD, Lcod = 12
//	00 02 0001 00              Scod = 0; RPCL, 1 layer, no component transform
//	01 04 04 40 01             NL = 1, 64x64 blocks, style 0x40 (HT), 5/3
//	ff5c 0007                  QCD, Lqcd = 3 + 4 = 7
//	20                         Sqcd: guard bits 1, style 0
//	88 88 88 88                exponents 17, 17, 17, 17
//	ff64 0017 0001 ...         COM
var ojphReversible16Header = specHex(
	"ff4f ff51 0029 4000 0000 000d 0000 000b",
	"0000 0000 0000 0000 0000 000d 0000 000b",
	"0000 0000 0000 0000 0001 0f01 01ff 5000",
	"0800 0200 0000 09ff 5200 0c00 0200 0100",
	"0104 0440 01ff 5c00 0720 8888 8888 ff64",
	"0017 0001 4f70 656e 4a50 4820 5665 7220",
	"302e 3333 2e30 2eff 90",
)
