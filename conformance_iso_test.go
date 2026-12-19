package jpeg2000

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// The ISO/IEC 15444-4 conformance codestreams, decoded and compared with the
// reference images the standard ships for them.
//
// Every other sample-level test in this package compares the decoder with
// this library's own encoder, or with one of two encoders run at a handful of
// settings. These files were written by neither and exercise what an encoder
// rarely chooses: code-block styles, progression order changes, packed packet
// headers, per-component coding styles and quantization, signed and odd-depth
// components, subsampling, regions of interest and tile-parts.
//
// The data is not in this repository. It is the conformance directory of
// https://github.com/uclouvain/openjpeg-data, whose COPYRIGHT file permits use
// for testing conformance to the standard. Point J2K_CONFORMANCE_DIR at a
// checkout (the directory holding input/ and baseline/); without it the test
// looks in reference/openjpeg-data and skips if that is absent. Set
// J2K_CONFORMANCE=required, as CI does, to make absence a failure.
//
// A class 1 decoder must reproduce each component within the peak error and
// mean squared error of ISO/IEC 15444-4 Tables C.6 and C.7. The limits below
// are those tables as OpenJPEG's own conformance suite carries them
// (tests/conformance/CMakeLists.txt, C1P0_* and C1P1_*); a limit of zero means
// exact.

// isoCase is one conformance codestream and its class 1 limits.
type isoCase struct {
	file   string    // under input/conformance
	ref    string    // under baseline/conformance, followed by _<component>.pgx
	reduce int       // resolution levels to discard before comparing
	peak   []int     // per component: largest allowed absolute error
	mse    []float64 // per component: largest allowed mean squared error
}

var isoClass1 = []isoCase{
	// Profile 0, Table C.6.
	{"p0_01.j2k", "c1p0_01", 0, []int{0}, []float64{0}},
	{"p0_02.j2k", "c1p0_02", 0, []int{0}, []float64{0}},
	{"p0_03.j2k", "c1p0_03", 0, []int{0}, []float64{0}},
	{"p0_04.j2k", "c1p0_04", 0, []int{5, 4, 6}, []float64{0.776, 0.626, 1.070}},
	{"p0_05.j2k", "c1p0_05", 0, []int{2, 2, 2, 0}, []float64{0.302, 0.307, 0.269, 0}},
	{"p0_06.j2k", "c1p0_06", 0, []int{635, 403, 378, 0}, []float64{11287, 6124, 3968, 0}},
	{"p0_07.j2k", "c1p0_07", 0, []int{0, 0, 0}, []float64{0, 0, 0}},
	{"p0_08.j2k", "c1p0_08", 1, []int{0, 0, 0}, []float64{0, 0, 0}},
	{"p0_09.j2k", "c1p0_09", 0, []int{0}, []float64{0}},
	{"p0_10.j2k", "c1p0_10", 0, []int{0, 0, 0}, []float64{0, 0, 0}},
	{"p0_11.j2k", "c1p0_11", 0, []int{0}, []float64{0}},
	{"p0_12.j2k", "c1p0_12", 0, []int{0}, []float64{0}},
	{"p0_13.j2k", "c1p0_13", 0, []int{0, 0, 0, 0}, []float64{0, 0, 0, 0}},
	{"p0_14.j2k", "c1p0_14", 0, []int{0, 0, 0}, []float64{0, 0, 0}},
	{"p0_15.j2k", "c1p0_15", 0, []int{0}, []float64{0}},
	{"p0_16.j2k", "c1p0_16", 0, []int{0}, []float64{0}},
	// Profile 1, Table C.7.
	{"p1_01.j2k", "c1p1_01", 0, []int{0}, []float64{0}},
	{"p1_02.j2k", "c1p1_02", 0, []int{5, 4, 6}, []float64{0.765, 0.616, 1.051}},
	{"p1_03.j2k", "c1p1_03", 0, []int{2, 2, 1, 0}, []float64{0.3, 0.210, 0.200, 0}},
	{"p1_04.j2k", "c1p1_04", 0, []int{624}, []float64{3080}},
	{"p1_05.j2k", "c1p1_05", 0, []int{40, 40, 40}, []float64{8.458, 9.816, 10.154}},
	{"p1_06.j2k", "c1p1_06", 0, []int{2, 2, 2}, []float64{0.6, 0.6, 0.6}},
	{"p1_07.j2k", "c1p1_07", 0, []int{0, 0}, []float64{0, 0}},
}

// isoKnownFailures names the conformance files this decoder does not yet
// decode within the class 1 limits, each with what it does instead.
//
// The list is a ratchet and is checked in both directions. A file that fails
// and is not listed fails the test, so nothing can regress quietly. A file
// that is listed and passes also fails the test, so a fix has to remove its
// entry and the list can only shrink. An entry is a debt, not an exemption:
// each one is a legal codestream this library reads wrongly or refuses.
var isoKnownFailures = map[string]string{
	// Refused with an error.
	"p0_02.j2k": "refused: the parser reads a length after the reserved marker 0xFF30, which has none (A.1). Carries COC, code-block style 0x34, SOP and EPH",
	"p0_03.j2k": "refused: POC with CEpoc = 255 on a one-component image, which A.6.6 allows. Carries signed 4-bit samples, QCC, RGN in tile-part headers, 4 tiles",
	"p0_13.j2k": "refused: POC with REpoc = 33 on two resolutions, which A.6.6 allows. Carries COC, QCC, RGN, 257 components",
	"p0_15.j2k": "refused: POC with CEpoc = 255 on a one-component image. Carries QCC, RGN in tile-part headers, 4 tiles",
	"p1_07.j2k": "refused: the header parse runs off the end of the file. Carries COC, two components subsampled 4x1 and 1x1, precincts",

	// Decoded to the wrong samples with a nil error.
	"p0_04.j2k": "wrong samples: peak error 20408 against a limit of 5. Carries 9/7 with ICT, QCC, code-block style 0x04, 20 layers, RLCP",
	"p0_05.j2k": "wrong samples: peak error 147 against a limit of 2. Carries COC and QCC mixing 9/7 and 5/3 components, 2x2 subsampling, PCRL",
	"p0_06.j2k": "wrong samples: peak error 2852 against a limit of 635. Carries 12-bit samples, RGN with a shift of 11, COC, QCC, subsampling, RPCL",
	"p0_07.j2k": "wrong samples in one tile of 256: peak error 63585, exact required. Carries signed 12-bit samples, a tile in two tile-parts, POC and PLT in tile-part headers",
	"p0_08.j2k": "wrong samples: peak error 67146, exact required. Carries signed 12-bit samples, COC, QCC, CPRL, 30 layers; compared one resolution down",
	"p0_11.j2k": "wrong samples: peak error 103, exact required. Carries code-block style 0x20 (segmentation symbols), SOP, precincts",
	"p0_12.j2k": "wrong samples: peak error 96, exact required. Carries code-block style 0x04 (termination on each pass), EPH",
	"p1_01.j2k": "wrong samples: peak error 3513, exact required. Carries COC, code-block style 0x34, SOP and EPH, 2x1 subsampling",
	"p1_02.j2k": "wrong samples: peak error 22521 against a limit of 5. Carries PPT, code-block style 0x0A, 9/7 with ICT, QCC",
	"p1_03.j2k": "wrong samples: peak error 10550 against a limit of 2. Carries PPM, COC, QCC, code-block style 0x05, 2x2 subsampling",
	"p1_04.j2k": "wrong samples: peak error 1758 against a limit of 624. Carries 9/7 on 12-bit samples, 64 tiles, QCD in tile-part headers",
	"p1_05.j2k": "wrong samples: peak error 14775 against a limit of 40. Carries PPM, code-block style 0x19, 9/7 with ICT, 225 tiles, image and tile offsets",
	"p1_06.j2k": "wrong samples: peak error 1087 against a limit of 2. Carries PPT, code-block style 0x28, 9/7 with ICT, 16 tiles of 3x3",
}

// readPGX reads one component in the PGX format the conformance references
// use: a text header "PG <ML|LM> [+|-]<depth> <width> <height>" and one sample
// per pixel in 1, 2 or 4 bytes, ML meaning most significant byte first.
func readPGX(path string) (samples []int32, w, h int, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, 0, err
	}
	nl := bytes.IndexByte(raw, '\n')
	if nl < 0 {
		return nil, 0, 0, fmt.Errorf("%s: no header line", path)
	}
	f := strings.Fields(string(raw[:nl]))
	// The sign may be attached to the depth or stand alone before it.
	if len(f) == 6 && (f[2] == "+" || f[2] == "-") {
		f = append(f[:2], append([]string{f[2] + f[3]}, f[4:]...)...)
	}
	if len(f) != 5 || f[0] != "PG" || (f[1] != "ML" && f[1] != "LM") {
		return nil, 0, 0, fmt.Errorf("%s: unrecognized header %q", path, raw[:nl])
	}
	signed := strings.HasPrefix(f[2], "-")
	depth, err1 := strconv.Atoi(strings.TrimLeft(f[2], "+-"))
	w, err2 := strconv.Atoi(f[3])
	h, err3 := strconv.Atoi(f[4])
	if err1 != nil || err2 != nil || err3 != nil || depth < 1 || depth > 32 {
		return nil, 0, 0, fmt.Errorf("%s: unrecognized header %q", path, raw[:nl])
	}
	size := (depth + 7) / 8
	if size == 3 {
		size = 4
	}
	body := raw[nl+1:]
	if len(body) != w*h*size {
		return nil, 0, 0, fmt.Errorf("%s: %d bytes of samples, want %d", path, len(body), w*h*size)
	}
	samples = make([]int32, w*h)
	for i := range samples {
		var v uint32
		for k := 0; k < size; k++ {
			b := body[i*size+k]
			if f[1] == "ML" {
				v = v<<8 | uint32(b)
			} else {
				v |= uint32(b) << (8 * k)
			}
		}
		if signed {
			shift := uint(32 - 8*size)
			samples[i] = int32(v<<shift) >> shift
		} else {
			samples[i] = int32(v)
		}
	}
	return samples, w, h, nil
}

// isoDecode decodes one conformance codestream to its component planes. A
// panic or a decode that does not finish is reported as an error: both are
// things this decoder has done with legal input, and neither may take the
// test binary down with it.
func isoDecode(data []byte, reduce int) (planes [][]int32, w, h int, hdr *codestream.Header, err error) {
	type result struct {
		planes [][]int32
		w, h   int
		hdr    *codestream.Header
		err    error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		defer func() {
			if p := recover(); p != nil {
				r = result{err: fmt.Errorf("panic: %v", p)}
			}
			done <- r
		}()
		d := newDecoder(bytes.NewReader(data))
		if r.err = d.readFormat(); r.err != nil {
			return
		}
		if r.err = d.parseCodestream(); r.err != nil {
			return
		}
		var cfg *Config
		if reduce > 0 {
			cfg = &Config{ReduceResolution: reduce}
		}
		r.hdr = d.header
		r.planes, r.w, r.h, r.err = d.decodePlanes(cfg)
	}()
	select {
	case r := <-done:
		return r.planes, r.w, r.h, r.hdr, r.err
	case <-time.After(60 * time.Second):
		return nil, 0, 0, nil, fmt.Errorf("decode did not finish in 60 s")
	}
}

// isoComponent extracts component comp's own samples from a decoded plane.
//
// The decoder returns every component on the reference grid, each sample of a
// subsampled component repeated across the XRsiz by YRsiz samples it covers
// (A.5.1). The reference image holds the component as it was coded: sample
// (i, j) of a component subsampled by (dx, dy) sits at reference-grid position
// ((cx0+i)*dx, (cy0+j)*dy), where cx0 = ceil(XOsiz/dx). Where the image
// offset cuts into a sample's footprint, the first position inside the image
// is taken.
func isoComponent(plane []int32, w, h int, hdr *codestream.Header, comp int) (out []int32, cw, ch int) {
	dx := max(int(hdr.ComponentInfo[comp].SubsamplingX), 1)
	dy := max(int(hdr.ComponentInfo[comp].SubsamplingY), 1)
	if dx == 1 && dy == 1 {
		return plane, w, h
	}
	x0, y0 := int(hdr.ImageXOffset), int(hdr.ImageYOffset)
	x1, y1 := int(hdr.ImageWidth), int(hdr.ImageHeight)
	cx0, cy0 := ceilDivInt(x0, dx), ceilDivInt(y0, dy)
	cw, ch = ceilDivInt(x1, dx)-cx0, ceilDivInt(y1, dy)-cy0
	out = make([]int32, cw*ch)
	for j := 0; j < ch; j++ {
		py := max((cy0+j)*dy-y0, 0)
		for i := 0; i < cw; i++ {
			px := max((cx0+i)*dx-x0, 0)
			if px < w && py < h {
				out[j*cw+i] = plane[py*w+px]
			}
		}
	}
	return out, cw, ch
}

// isoCheck decodes one case and returns "" if every listed component is
// within its limits, or a one-line description of the first thing that is not.
func isoCheck(root string, c isoCase) string {
	data, err := os.ReadFile(filepath.Join(root, "input", "conformance", c.file))
	if err != nil {
		return "cannot read the codestream: " + err.Error()
	}
	planes, w, h, hdr, err := isoDecode(data, c.reduce)
	if err != nil {
		return "decode error: " + firstLine(err.Error())
	}
	for comp := range c.peak {
		ref, rw, rh, err := readPGX(filepath.Join(root, "baseline", "conformance",
			fmt.Sprintf("%s_%d.pgx", c.ref, comp)))
		if err != nil {
			return "cannot read the reference: " + err.Error()
		}
		if comp >= len(planes) {
			return fmt.Sprintf("component %d: not decoded (%d components returned)", comp, len(planes))
		}
		got, gw, gh := planes[comp], w, h
		if c.reduce == 0 && len(got) == w*h {
			got, gw, gh = isoComponent(got, w, h, hdr, comp)
		}
		if rw != gw || rh != gh || len(got) != rw*rh {
			return fmt.Sprintf("component %d: decoded as %dx%d, the reference is %dx%d", comp, gw, gh, rw, rh)
		}
		peak, sum, wrong := 0, 0.0, 0
		for i, want := range ref {
			d := int(got[i]) - int(want)
			if d < 0 {
				d = -d
			}
			if d > 0 {
				wrong++
			}
			if d > peak {
				peak = d
			}
			sum += float64(d) * float64(d)
		}
		mse := sum / float64(len(ref))
		if peak > c.peak[comp] || mse > c.mse[comp] {
			return fmt.Sprintf("component %d: peak error %d (limit %d), MSE %s (limit %s), %d of %d samples differ",
				comp, peak, c.peak[comp], trimFloat(mse), trimFloat(c.mse[comp]), wrong, len(ref))
		}
	}
	return ""
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

func trimFloat(v float64) string {
	if v == math.Trunc(v) && v < 1e9 {
		return strconv.Itoa(int(v))
	}
	return strconv.FormatFloat(v, 'g', 4, 64)
}

// isoConformanceRoot finds the conformance data, or says why it cannot.
func isoConformanceRoot() (string, error) {
	candidates := []string{os.Getenv("J2K_CONFORMANCE_DIR"), filepath.Join("reference", "openjpeg-data")}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(c, "input", "conformance", "p0_01.j2k")); err == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("no ISO/IEC 15444-4 conformance data: set J2K_CONFORMANCE_DIR to a checkout of " +
		"github.com/uclouvain/openjpeg-data (input/conformance and baseline/conformance are enough)")
}

// TestISOConformanceClass1 decodes every class 1 conformance codestream and
// holds the result to the standard's limits, with isoKnownFailures as the
// record of where this decoder falls short.
func TestISOConformanceClass1(t *testing.T) {
	root, err := isoConformanceRoot()
	if err != nil {
		if os.Getenv("J2K_CONFORMANCE") == "required" {
			t.Fatal(err)
		}
		t.Skip(err)
	}

	conform := 0
	var report []string
	for _, c := range isoClass1 {
		got := isoCheck(root, c)
		known, listed := isoKnownFailures[c.file]
		switch {
		case got == "" && !listed:
			conform++
		case got == "" && listed:
			t.Errorf("%s now conforms; remove it from isoKnownFailures (it was listed as: %s)", c.file, known)
		case got != "" && !listed:
			t.Errorf("%s does not conform: %s", c.file, got)
		default:
			report = append(report, fmt.Sprintf("%s: %s", c.file, got))
		}
	}
	for name := range isoKnownFailures {
		found := false
		for _, c := range isoClass1 {
			found = found || c.file == name
		}
		if !found {
			t.Errorf("isoKnownFailures lists %s, which is not a conformance case", name)
		}
	}
	sort.Strings(report)
	t.Logf("%d of %d class 1 conformance codestreams decode within the standard's limits", conform, len(isoClass1))
	for _, r := range report {
		t.Logf("known failure: %s", r)
	}
}

// TestReadPGX checks the reference reader against hand-made files, since every
// conformance verdict depends on it: both byte orders, both signs, and each
// sample width.
func TestReadPGX(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name   string
		header string
		body   []byte
		want   []int32
	}{
		{"8-bit unsigned", "PG ML 8 2 1\n", []byte{0x00, 0xFF}, []int32{0, 255}},
		{"8-bit signed, attached sign", "PG ML -8 2 1\n", []byte{0x80, 0x7F}, []int32{-128, 127}},
		{"8-bit signed, separate sign", "PG ML - 8 2 1\n", []byte{0xFF, 0x01}, []int32{-1, 1}},
		{"explicit plus", "PG ML +8 1 1\n", []byte{0xC8}, []int32{200}},
		{"12-bit big-endian", "PG ML 12 2 1\n", []byte{0x0F, 0xFF, 0x01, 0x02}, []int32{4095, 258}},
		{"12-bit little-endian", "PG LM 12 2 1\n", []byte{0xFF, 0x0F, 0x02, 0x01}, []int32{4095, 258}},
		{"16-bit signed big-endian", "PG ML -16 2 1\n", []byte{0x80, 0x00, 0xFF, 0xFE}, []int32{-32768, -2}},
		{"4-bit signed", "PG ML -4 2 1\n", []byte{0xF8, 0x07}, []int32{-8, 7}},
		{"two spaces before the depth", "PG ML  8 1 2\n", []byte{1, 2}, []int32{1, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".pgx")
			if err := os.WriteFile(p, append([]byte(tc.header), tc.body...), 0o644); err != nil {
				t.Fatal(err)
			}
			got, w, h, err := readPGX(p)
			if err != nil {
				t.Fatal(err)
			}
			if w*h != len(tc.want) || len(got) != len(tc.want) {
				t.Fatalf("read %dx%d with %d samples, want %d", w, h, len(got), len(tc.want))
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("sample %d = %d, want %d", i, got[i], tc.want[i])
				}
			}
		})
	}
	if _, _, _, err := readPGX(filepath.Join(dir, "missing.pgx")); err == nil {
		t.Error("a missing file was read")
	}
	short := filepath.Join(dir, "short.pgx")
	os.WriteFile(short, []byte("PG ML 8 2 2\n\x00"), 0o644)
	if _, _, _, err := readPGX(short); err == nil {
		t.Error("a file one sample long was read as 2x2")
	}
}
