package jpeg2000

import (
	"bytes"
	"errors"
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
// each one is a legal codestream this library refuses.
//
// Refuses, and nothing else. The test holds every listed file to an error
// that wraps ErrUnsupportedFeature, and its entry to quoting that error, so
// the list cannot record a file that decodes to the wrong samples with no
// error — which is what thirteen of these did before the decoder refused
// what it does not implement.
var isoKnownFailures = map[string]string{
	// Each entry quotes the error and then lists what else the file carries
	// that this decoder does not implement, since the error names only the
	// first thing it meets.
	"p0_02.j2k": "refused: code-block style 0x34: termination on each coding pass (0x04) is not supported. Also carries a COC that overrides the COD for its one component, SOP and EPH, 6 layers, and a reserved marker 0xFF30",
	"p0_03.j2k": "refused: a region of interest coded below its shift (RGN with a max-shift of 7 on component 0, and a code-block carrying bit-planes below it) is not supported. The RGN is in tile 0's tile-part header. Also carries signed 4-bit samples, a QCC that overrides a scalar derived QCD, a POC, 4 tiles",
	"p0_04.j2k": "refused: quantization that differs between components (QCC: component 1 has step size 0: exponent 14 mantissa 1814 against exponent 16 mantissa 1814 on component 0) is not supported. Also carries code-block style 0x04, 9/7 with ICT, 20 layers, RLCP",
	"p0_05.j2k": "refused: a coding style that differs between components (COC: component 1 has 3 decomposition levels against 6 on component 0) is not supported. Also carries a 5/3 component among 9/7 ones, QCC with scalar derived quantization, 2x2 subsampling, PCRL",
	"p0_06.j2k": "refused: quantization that differs between components (QCC: component 1 has 4 guard bits against 3 on component 0) is not supported. Also carries RGN with a shift of 11 and of 9 in the tile-part header, a COC, 12-bit samples, subsampling, RPCL",
	"p0_08.j2k": "refused: a coding style that differs between components (COC: component 1 has 7 decomposition levels against 6 on component 0) is not supported. Also carries QCC, signed 12-bit samples, CPRL, 30 layers; compared one resolution down",
	"p0_12.j2k": "refused: code-block style 0x04: termination on each coding pass (0x04) is not supported",
	"p0_13.j2k": "refused: quantization that differs between components (QCC: component 1 has 3 guard bits against 2 on component 0) is not supported. Also carries a COC, RGN with a shift of 11, a POC of two progressions, 257 components",
	"p0_15.j2k": "refused: a region of interest coded below its shift (RGN with a max-shift of 7 on component 0, and a code-block carrying bit-planes below it) is not supported. The RGN is in tile 0's tile-part header. Also carries a QCC that overrides a scalar derived QCD, a POC, 4 tiles",
	"p1_01.j2k": "refused: code-block style 0x34: termination on each coding pass (0x04) is not supported. Also carries a COC that overrides the COD for its one component, SOP and EPH, 2x1 subsampling, image and tile offsets",
	"p1_02.j2k": "refused: quantization that differs between components (QCC: component 1 has step size 0: exponent 14 mantissa 1814 against exponent 16 mantissa 1814 on component 0) is not supported. Also carries PPT, code-block style 0x0A, 9/7 with ICT",
	"p1_03.j2k": "refused: a coding style that differs between components (COC: component 1 has 3 decomposition levels against 6 on component 0) is not supported. Also carries PPM, QCC with scalar derived quantization, code-block style 0x05 (bypass and termination), 2x2 subsampling",
	"p1_05.j2k": "refused: PPM (packet headers packed into the main header) is not supported. Also carries code-block style 0x19 (bypass), 9/7 with ICT, 225 tiles, image and tile offsets",
	"p1_06.j2k": "refused: PPT (packet headers packed into a tile-part header, tile 0) is not supported. Also carries code-block style 0x28, 9/7 with ICT, 16 tiles of 3x3",
	"p1_07.j2k": "refused: a coding style that differs between components (COC: component 1 has precinct size 2^1x2^1 against 2^0x2^0 at resolution 0 on component 0) is not supported. Also carries two components subsampled 4x1 and 1x1",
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
		// As each entry point does before it comes to decodePlanes.
		if r.err = d.checkSupported(); r.err != nil {
			return
		}
		r.planes, r.w, r.h, r.err = d.decodePlanes(cfg)
	}()
	limit := isoDecodeLimitScale * 60 * time.Second
	select {
	case r := <-done:
		return r.planes, r.w, r.h, r.hdr, r.err
	case <-time.After(limit):
		return nil, 0, 0, nil, fmt.Errorf("decode did not finish in %v", limit)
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
// Where that is the decode returning an error, the error is returned too.
func isoCheck(root string, c isoCase) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "input", "conformance", c.file))
	if err != nil {
		return "cannot read the codestream: " + err.Error(), nil
	}
	planes, w, h, hdr, err := isoDecode(data, c.reduce)
	if err != nil {
		return "decode error: " + firstLine(err.Error()), err
	}
	for comp := range c.peak {
		ref, rw, rh, err := readPGX(filepath.Join(root, "baseline", "conformance",
			fmt.Sprintf("%s_%d.pgx", c.ref, comp)))
		if err != nil {
			return "cannot read the reference: " + err.Error(), nil
		}
		if comp >= len(planes) {
			return fmt.Sprintf("component %d: not decoded (%d components returned)", comp, len(planes)), nil
		}
		got, gw, gh := planes[comp], w, h
		if c.reduce == 0 && len(got) == w*h {
			got, gw, gh = isoComponent(got, w, h, hdr, comp)
		}
		if rw != gw || rh != gh || len(got) != rw*rh {
			return fmt.Sprintf("component %d: decoded as %dx%d, the reference is %dx%d", comp, gw, gh, rw, rh), nil
		}
		// A lossy component is clipped to its declared range before it is
		// compared, because the reference images are decoded images and a
		// decoded image is clipped (ISO/IEC 15444-1 G.1.2, note), while
		// decodePlanes returns the overshoot the inverse transform leaves:
		// p1_04, twelve bits unsigned, comes back spanning -874 to 4495. A
		// component that must be exact is compared as it came, since a
		// lossless decode has no overshoot and clipping one would hide a
		// wrong sample wherever the reference sits at the end of the range.
		ci := hdr.ComponentInfo[comp]
		lo, hi := int32(math.MinInt32), int32(math.MaxInt32)
		if c.peak[comp] > 0 {
			lo, hi = 0, int32(1)<<uint(ci.Precision())-1
			if ci.IsSigned() {
				lo, hi = -(int32(1) << uint(ci.Precision()-1)), int32(1)<<uint(ci.Precision()-1)-1
			}
		}
		peak, sum, wrong := 0, 0.0, 0
		for i, want := range ref {
			d := int(min(max(got[i], lo), hi)) - int(want)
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
				comp, peak, c.peak[comp], trimFloat(mse), trimFloat(c.mse[comp]), wrong, len(ref)), nil
		}
	}
	return "", nil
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
		// 2048x2048 in three components takes a minute under the race
		// detector, all but a second of what the whole list does. There it is
		// read and decoded three levels down, and not compared.
		if underRaceDetector && c.file == "p0_07.j2k" {
			data, err := os.ReadFile(filepath.Join(root, "input", "conformance", c.file))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DecodeFloatConfig(bytes.NewReader(data), &Config{ReduceResolution: 3}); err != nil {
				t.Errorf("%s, three levels down: %v", c.file, err)
			}
			continue
		}
		got, decodeErr := isoCheck(root, c)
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
			// A listed file has to be one the decoder refuses, by name. The
			// list held thirteen files that decoded to the wrong samples with
			// no error; that is not a state it may record again.
			var refusal *unsupportedError
			switch {
			case !errors.Is(decodeErr, ErrUnsupportedFeature) || !errors.As(decodeErr, &refusal):
				t.Errorf("%s is listed as a known failure and is not refused as an unsupported feature: %s", c.file, got)
			case !strings.Contains(known, "refused: "+strings.TrimPrefix(refusal.Error(), "jpeg2000: ")):
				t.Errorf("%s: its entry does not quote the error it is refused with.\n  entry: %s\n  error: %s",
					c.file, known, refusal.Error())
			}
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
