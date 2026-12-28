package jpeg2000

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/box"
)

// A decoded index the palette has no entry for: defect 195.
//
// Decode refused every such file, and a valid one gives such an index wherever
// the decode is of less than the whole: the lowpass of the indices 0, 3, 3, 0
// passes 3. The expected pictures are opj_decompress 2.5.4's, kept beside each
// file (testdata/README).

// paletteFixture is a file OpenJPEG coded and this test wrapped in boxes.
type paletteFixture struct {
	name          string
	width, height int
	maxIndex      int // of the PGM coded, which gives the depth of the indices
	index         func(x, y int) int
	encode        string // the options of opj_compress
	entries       int
	columns       []byte // Bi of each
	cdef          []byte
	// pictures are the options of opj_decompress each kept picture was made with.
	pictures []string
	// past says that a whole decode has an index past the last entry.
	past bool
}

// ends is the first entry and the last in no order the wavelet predicts, which
// is what its low band passes the most.
func ends(last int) func(x, y int) int {
	return func(x, y int) int { return ((x*x*x*7 + y*y*13 + x*y*5) % 101 % 2) * last }
}

var paletteFixtures = []paletteFixture{
	{name: "palette-tiles", width: 29, height: 23, maxIndex: 255, index: ends(3),
		encode: "-n 3 -r 4,2,1 -d 3,5 -T 1,2 -t 7,5", entries: 4, columns: []byte{7, 7, 7},
		pictures: []string{"", "-r 1", "-r 2", "-l 1", "-l 2", "-r 1 -l 1"}},
	{name: "palette-lossy", width: 24, height: 16, maxIndex: 255, index: ends(3),
		encode: "-n 3 -I -r 2", entries: 4, columns: []byte{7, 7, 7},
		pictures: []string{"", "-r 1", "-r 2"}, past: true},
	{name: "palette-1024", width: 24, height: 16, maxIndex: 2047, index: ends(1023),
		encode: "-n 4", entries: 1024, columns: []byte{15, 15, 15},
		pictures: []string{"", "-r 1", "-r 2", "-r 3"}},
	{name: "palette-bit", width: 24, height: 16, maxIndex: 3, index: ends(1),
		encode: "-n 3", entries: 2, columns: []byte{0},
		pictures: []string{"", "-r 1", "-r 2"}},
	{name: "palette-alpha", width: 24, height: 16, maxIndex: 255, index: ends(3),
		encode: "-n 3", entries: 4, columns: []byte{7, 7, 7, 7},
		cdef:     cdefBody([3]uint16{0, 0, 1}, [3]uint16{1, 0, 2}, [3]uint16{2, 0, 3}, [3]uint16{3, 1, 0}),
		pictures: []string{"", "-r 1", "-r 2"}},
	// Coded losslessly, with indices its one entry is not.
	{name: "palette-one", width: 24, height: 16, maxIndex: 255, index: ends(3),
		encode: "-n 3", entries: 1, columns: []byte{7, 7, 7},
		pictures: []string{"", "-r 1"}, past: true},
}

// paletteValue is entry e of column c, of depth bits.
func paletteValue(e, c, depth int) uint64 {
	return uint64((e*(4001+c*1300)+c*77+1)%(1<<depth)) & (1<<depth - 1)
}

func (f paletteFixture) pgm() []byte {
	b := []byte(fmt.Sprintf("P5\n%d %d\n%d\n", f.width, f.height, f.maxIndex))
	for y := 0; y < f.height; y++ {
		for x := 0; x < f.width; x++ {
			v := f.index(x, y)
			if f.maxIndex > 255 {
				b = append(b, byte(v>>8))
			}
			b = append(b, byte(v))
		}
	}
	return b
}

// wrap returns the JP2 file of the codestream.
func (f paletteFixture) wrap(t *testing.T, cs []byte) []byte {
	var rows [][3]int
	for c := range f.columns {
		rows = append(rows, [3]int{0, 1, c})
	}
	enum := uint32(16)
	if len(f.columns) == 1 {
		enum = 17
	}
	pclr := pclrBody(f.entries, f.columns, func(e, c int) uint64 { return paletteValue(e, c, int(f.columns[c])+1) })
	header := edits(replacedBox("colr", enumColr(enum)), withBox("pclr", pclr), withBox("cmap", cmapBody(rows...)))
	if f.cdef != nil {
		header = edits(header, withBox("cdef", f.cdef))
	}
	return editJP2(t, jp2File(ftypBox("jp2 ", "jp2 "), jp2hBox(t, cs), jp2Child{"jp2c", cs}), header)
}

func pictureName(name, options string) string {
	return name + strings.NewReplacer(" ", "", "-", ".").Replace(options) + ".pnm"
}

// decodeAs is the Config that asks for what the options of opj_decompress do.
func decodeAs(t *testing.T, options string) Config {
	var cfg Config
	args := strings.Fields(options)
	for i := 0; i+1 < len(args); i += 2 {
		n, err := strconv.Atoi(args[i+1])
		if err != nil {
			t.Fatal(err)
		}
		switch args[i] {
		case "-r":
			cfg.ReduceResolution = n
		case "-l":
			cfg.QualityLayers = n
		default:
			t.Fatalf("no field of Config for %s", args[i])
		}
	}
	return cfg
}

// readPicture reads a PNM OpenJPEG wrote; one of four channels is a PAM.
func readPicture(t *testing.T, path string) (w, h, chans, maxv int, samples []int) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	head, body, ok := bytes.Cut(b, []byte("ENDHDR\n"))
	if !ok {
		return readOracleRaster(t, path)
	}
	for field, to := range map[string]*int{"WIDTH": &w, "HEIGHT": &h, "DEPTH": &chans, "MAXVAL": &maxv} {
		_, rest, _ := bytes.Cut(head, []byte("\n"+field+" "))
		line, _, _ := bytes.Cut(rest, []byte("\n"))
		if *to, err = strconv.Atoi(string(line)); err != nil {
			t.Fatalf("%s: %s: %v", path, field, err)
		}
	}
	if maxv > 255 || len(body) != w*h*chans {
		t.Fatalf("%s: %d bytes for %dx%d, %d channels, maxval %d", path, len(body), w, h, chans, maxv)
	}
	for _, v := range body {
		samples = append(samples, int(v))
	}
	return w, h, chans, maxv, samples
}

// requirePicture holds every sample of img, at the picture's depth, to the
// picture at path.
func requirePicture(t *testing.T, what string, img image.Image, path string) {
	t.Helper()
	w, h, _, _, _ := readPicture(t, path)
	if b := img.Bounds(); b.Dx() != w || b.Dy() != h {
		t.Errorf("%s: decoded as %v, OpenJPEG's picture is %dx%d", what, b, w, h)
		return
	}
	requireCorner(t, what, img, path)
}

// requireCorner is requirePicture for an image of the top left of the picture.
func requireCorner(t *testing.T, what string, img image.Image, path string) {
	t.Helper()
	w, _, chans, maxv, want := readPicture(t, path)
	b := img.Bounds()
	for n := 0; n < b.Dx()*b.Dy(); n++ {
		x, y := n%b.Dx(), n/b.Dx()
		i := y*w + x
		var px [4]int
		switch c := img.At(b.Min.X+x, b.Min.Y+y).(type) {
		case color.NRGBA:
			px = [4]int{int(c.R) * 257, int(c.G) * 257, int(c.B) * 257, int(c.A) * 257}
		default:
			r, g, b, a := c.RGBA()
			px = [4]int{int(r), int(g), int(b), int(a)}
		}
		for c := 0; c < chans; c++ {
			if got := int((int64(px[c])*int64(maxv) + 32767) / 65535); got != want[i*chans+c] {
				t.Errorf("%s: pixel (%d,%d) channel %d is %d, OpenJPEG's is %d", what, x, y, c, got, want[i*chans+c])
				return
			}
		}
	}
}

const noEntryText = "jpeg2000: component 0 holds the palette index "

// TestAPaletteIndexPastTheLastEntryIsOpenJPEGsPicture decodes each file as each
// kept picture was asked for. At a reduced size and with fewer layers than the
// file has, an index past the last entry takes the last and nothing is listed.
// In a whole decode it is an error by default, is taken and listed once by a
// tolerant decode, and is taken with Config.MatchOpenJPEG.
func TestAPaletteIndexPastTheLastEntryIsOpenJPEGsPicture(t *testing.T) {
	for _, f := range paletteFixtures {
		file := readOracle(t, f.name+".jp2")
		passed := false
		for _, options := range f.pictures {
			path := filepath.Join("testdata", "oracle", pictureName(f.name, options))
			asked := decodeAs(t, options)
			whole := options == ""
			indices, err := DecodeFloatConfig(bytes.NewReader(file), &asked)
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range indices.Components[0] {
				passed = passed || int(v) >= f.entries
			}
			for _, mode := range []struct {
				name      string
				tolerance Tolerance
				match     bool
			}{{"default", 0, false}, {"tolerant", Tolerant, false}, {"MatchOpenJPEG", 0, true}, {"both", Tolerant, true}} {
				what := fmt.Sprintf("%s %q, %s", f.name, options, mode.name)
				cfg, report := asked, Report{}
				cfg.Tolerance, cfg.MatchOpenJPEG, cfg.Report = mode.tolerance, mode.match, &report
				img, err := DecodeConfig(bytes.NewReader(file), &cfg)
				fault := whole && f.past && !mode.match
				if fault && mode.tolerance != Tolerant {
					if err == nil || !strings.Contains(err.Error(), noEntryText) || errors.Is(err, ErrUnsupportedFeature) || errors.Is(err, ErrTruncated) {
						t.Errorf("%s: the error is %v", what, err)
					}
					continue
				}
				if err != nil {
					t.Errorf("%s: %v", what, err)
					continue
				}
				requirePicture(t, what, img, path)
				if !fault && len(report.Tolerated) != 0 || fault && (len(report.Tolerated) != 1 || !strings.HasPrefix(report.Tolerated[0].Error(), noEntryText)) {
					t.Errorf("%s: the report lists %v", what, report.Tolerated)
				}
			}
		}
		if !passed {
			t.Errorf("%s: no decode has an index past the palette, and the file shows nothing", f.name)
		}
	}
}

// TestEveryReaderGivesAPaletteIndexPastTheLastEntryOneVerdict puts the same
// bytes through each reader. Those that apply the palette to a whole decode
// refuse the files whose own indices pass it; the rest never do. An area is
// held to the same in each mode, and to the top left of OpenJPEG's picture, at
// full size and, where no mode refuses it or lists anything, at half.
func TestEveryReaderGivesAPaletteIndexPastTheLastEntryOneVerdict(t *testing.T) {
	applies := map[string]bool{"Decode": true, "image.Decode": true, "DecodeConfig of a region": true, "DecodeConfigCost": true}
	readers := append([]entryPoint{{"image.Decode", func(b []byte) error {
		_, _, err := image.Decode(bytes.NewReader(b))
		return err
	}}}, fileDecodes...)
	for _, f := range paletteFixtures {
		file := readOracle(t, f.name+".jp2")
		seen := 0
		for _, r := range readers {
			err := r.run(file)
			refused := err != nil && strings.Contains(err.Error(), noEntryText)
			if applies[r.name] {
				seen++
				if refused != f.past || err != nil && !refused {
					t.Errorf("%s: %s: %v", f.name, r.name, err)
				}
			} else if refused {
				t.Errorf("%s: %s: %v", f.name, r.name, err)
			}
		}
		if seen != len(applies) {
			t.Errorf("%d of the %d readers named were run", seen, len(applies))
		}
		// Decode here is by default, and the others that apply the palette are
		// tolerant. DecodeInt16 refuses unsigned samples, whatever they are.
		for _, line := range everyAnswer(file) {
			name, answer, _ := strings.Cut(line, "\t")
			if strings.HasPrefix(answer, "error: ") != (name == "Decode" && f.past || name == "DecodeInt16") {
				t.Errorf("%s: %s: %s", f.name, name, answer)
			}
		}
		underTolerantDefault(func() {
			img, _, err := image.Decode(bytes.NewReader(file))
			if err != nil {
				t.Errorf("%s: image.Decode under a tolerant default: %v", f.name, err)
				return
			}
			requirePicture(t, f.name+", image.Decode under a tolerant default", img, filepath.Join("testdata", "oracle", pictureName(f.name, "")))
		})
		area := image.Rect(0, 0, 16, 12)
		for _, options := range []string{"", "-r 1"} {
			for _, mode := range []Config{{}, {Tolerance: Tolerant}, {MatchOpenJPEG: true}} {
				what := fmt.Sprintf("%s %q, an area, tolerance %d, MatchOpenJPEG %v", f.name, options, mode.Tolerance, mode.MatchOpenJPEG)
				cfg, report := decodeAs(t, options), Report{}
				cfg.DecodeArea, cfg.Tolerance, cfg.MatchOpenJPEG, cfg.Report = &area, mode.Tolerance, mode.MatchOpenJPEG, &report
				img, err := DecodeConfig(bytes.NewReader(file), &cfg)
				fault := options == "" && f.past && !mode.MatchOpenJPEG
				if fault && mode.Tolerance != Tolerant {
					if err == nil || !strings.Contains(err.Error(), noEntryText) {
						t.Errorf("%s: the error is %v", what, err)
					}
					continue
				}
				if err != nil {
					t.Errorf("%s: %v", what, err)
					continue
				}
				if listed := len(report.Tolerated); listed != 0 != fault || listed > 1 {
					t.Errorf("%s: the report lists %v", what, report.Tolerated)
				}
				requireCorner(t, what, img, filepath.Join("testdata", "oracle", pictureName(f.name, options)))
			}
		}
	}
}

// TestAnAreaOfAPaletteFileIsThatPartOfTheWhole holds an area to the whole
// decode: refused where it has an index without an entry and read where only
// the rest of the image does, and at a reduced size read in either case.
func TestAnAreaOfAPaletteFileIsThatPartOfTheWhole(t *testing.T) {
	file := readOracle(t, "palette-lossy.jp2")
	indices, err := DecodeFloat(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	whole, err := DecodeConfig(bytes.NewReader(file), &Config{Tolerance: Tolerant})
	if err != nil {
		t.Fatal(err)
	}
	refused, read := 0, 0
	for y := 0; y < indices.Height; y++ {
		for x := 0; x < indices.Width; x++ {
			area := image.Rect(x, y, x+1, y+1)
			img, err := DecodeConfig(bytes.NewReader(file), &Config{DecodeArea: &area})
			if indices.Components[0][y*indices.Width+x] >= 4 {
				refused++
				if err == nil || !strings.Contains(err.Error(), noEntryText) {
					t.Fatalf("(%d,%d): %v", x, y, err)
				}
				continue
			}
			read++
			if err != nil || img.At(img.Bounds().Min.X, img.Bounds().Min.Y) != whole.At(x, y) {
				t.Fatalf("(%d,%d): not the pixel of the whole image (%v)", x, y, err)
			}
		}
	}
	if refused == 0 || read == 0 {
		t.Errorf("%d pixels refused and %d read; the file is to have both", refused, read)
	}
	area := image.Rect(0, 0, 16, 16)
	if _, err := DecodeConfig(bytes.NewReader(file), &Config{DecodeArea: &area, ReduceResolution: 1}); err != nil {
		t.Errorf("a reduced area: %v", err)
	}
}

// TestALayerLimitThatLeavesNoneOutIsAWholeDecode: only a limit under the
// file's number of layers, here one, asks for less than the file holds.
func TestALayerLimitThatLeavesNoneOutIsAWholeDecode(t *testing.T) {
	file := readOracle(t, "palette-lossy.jp2")
	for _, n := range []int{1, 2} {
		if _, err := DecodeConfig(bytes.NewReader(file), &Config{QualityLayers: n}); err == nil || !strings.Contains(err.Error(), noEntryText) {
			t.Errorf("QualityLayers %d of 1: %v", n, err)
		}
	}
}

// TestAPaletteIndexOutsideThePaletteTakesTheNearestEntry gives the palette its
// indices directly. None is below 0 in a file: LevelShiftSamples keeps an
// unsigned component to its range, as OpenJPEG does, and a signed one is
// refused. Every column is read by the same index, and it is reported once.
func TestAPaletteIndexOutsideThePaletteTakesTheNearestEntry(t *testing.T) {
	p := &channelPlan{sources: []channelSource{{comp: 0, column: 0}, {comp: 0, column: 1}},
		palette: &box.PaletteBox{Entries: [][]uint64{{10, 11, 12}, {20, 21, 22}}}}
	var asked []error
	got, err := p.channels([][]int32{{-5, -1, 0, 1, 2, 3, 1 << 30}}, func(err error) error {
		asked = append(asked, err)
		return nil
	})
	if want := "[[10 10 10 11 12 12 12] [20 20 20 21 22 22 22]]"; err != nil || fmt.Sprint(got) != want {
		t.Errorf("%v, %v; want %s", got, err, want)
	}
	if len(asked) != 1 {
		t.Errorf("asked %d times: %v", len(asked), asked)
	}
}

// TestThePaletteFixturesAreOpenJPEGs makes each file and each picture again
// where OpenJPEG is installed. With J2K_WRITE_PALETTE_FIXTURES set it writes
// them. The bytes of the lossy file are not held: its coefficients are
// floating point, which a platform may round its own way.
func TestThePaletteFixturesAreOpenJPEGs(t *testing.T) {
	decompress := openJPEG(t)
	compress, err := exec.LookPath("opj_compress")
	if err != nil {
		t.Skip("opj_compress is not on PATH")
	}
	write := os.Getenv("J2K_WRITE_PALETTE_FIXTURES") != ""
	run := func(args ...string) {
		if text, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, text)
		}
	}
	for _, f := range paletteFixtures {
		dir := t.TempDir()
		src, j2k := filepath.Join(dir, "in.pgm"), filepath.Join(dir, "idx.j2k")
		if err := os.WriteFile(src, f.pgm(), 0o644); err != nil {
			t.Fatal(err)
		}
		run(append([]string{compress, "-i", src, "-o", j2k}, strings.Fields(f.encode)...)...)
		cs, err := os.ReadFile(j2k)
		if err != nil {
			t.Fatal(err)
		}
		kept := filepath.Join("testdata", "oracle", f.name+".jp2")
		if write {
			if err := os.WriteFile(kept, f.wrap(t, cs), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if !strings.Contains(f.encode, "-I") && !bytes.Equal(f.wrap(t, cs), readOracle(t, f.name+".jp2")) {
			t.Errorf("%s: the command makes another file than the one kept", f.name)
		}
		for _, options := range f.pictures {
			picture := filepath.Join(dir, pictureName(f.name, options))
			run(append([]string{decompress, "-i", kept, "-o", picture}, strings.Fields(options)...)...)
			got, err := os.ReadFile(picture)
			if err != nil {
				t.Fatal(err)
			}
			if write {
				if err := os.WriteFile(filepath.Join("testdata", "oracle", pictureName(f.name, options)), got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(got, readOracle(t, pictureName(f.name, options))) {
				t.Errorf("%s %q: opj_decompress makes another picture than the one kept", f.name, options)
			}
		}
	}
}
