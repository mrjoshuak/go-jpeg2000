package jpeg2000

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/entropy"
)

// A reader builds a precinct when it first reads a packet for it that is not
// empty, and no longer builds every precinct a header describes. That this
// changes nothing a reader returns is an argument (readPacketInto has it),
// and the tests in this file are what holds the argument to the code: every
// codestream here is read both ways, lazily and with every precinct built
// from the header as before, and the two have to give the same samples, the
// same errors and the same packet index at every entry point.
//
// If the two ever differ, the difference is the finding. The eager side is
// the reference and is not to be adjusted to agree.

// underRaceDetector is true in a build with the race detector, where the
// allocation tests' budget is scaled for it.
const underRaceDetector = allocBudgetScale > 1

// everyAnswer returns what each entry point of the package says of a
// codestream, a line each: a digest of the samples or of the index, or the
// error in full.
func everyAnswer(data []byte) []string {
	var lines []string
	add := func(name string, f func() (string, error)) {
		v, err := func() (v string, err error) {
			defer func() {
				if r := recover(); r != nil {
					v, err = "", fmt.Errorf("PANIC: %v", r)
				}
			}()
			return f()
		}()
		if err != nil {
			v = "error: " + err.Error()
		}
		lines = append(lines, name+"\t"+v)
	}
	sum := func(b []byte) string { h := sha256.Sum256(b); return fmt.Sprintf("%x", h[:12]) }
	floats := func(img *FloatImage) string {
		var b bytes.Buffer
		fmt.Fprintf(&b, "%dx%dx%d:", img.Width, img.Height, len(img.Components))
		buf := make([]byte, 4)
		for _, c := range img.Components {
			for _, v := range c {
				binary.LittleEndian.PutUint32(buf, math.Float32bits(v))
				b.Write(buf)
			}
		}
		return sum(b.Bytes())
	}
	pixels := func(img image.Image) string {
		head := fmt.Sprintf("%T %v:", img, img.Bounds())
		switch m := img.(type) {
		case *image.Gray:
			return head + sum(m.Pix)
		case *image.Gray16:
			return head + sum(m.Pix)
		case *image.RGBA:
			return head + sum(m.Pix)
		case *image.RGBA64:
			return head + sum(m.Pix)
		case *image.YCbCr:
			// The planes it holds, each on its own grid, and not its colors:
			// those are the conversion of the three, which gives one color to
			// samples that differ wherever it clamps. A codestream of a luma
			// and two color differences that names no colorspace is read as
			// one of these (defect 190).
			return head + fmt.Sprintf("%v:", m.SubsampleRatio) + sum(m.Y) + sum(m.Cb) + sum(m.Cr)
		case *image.NYCbCrA:
			return head + fmt.Sprintf("%v:", m.SubsampleRatio) + sum(m.Y) + sum(m.Cb) + sum(m.Cr) + sum(m.A)
		}
		var b bytes.Buffer
		r := img.Bounds()
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				cr, cg, cb, ca := img.At(x, y).RGBA()
				b.Write([]byte{byte(cr >> 8), byte(cr), byte(cg >> 8), byte(cg), byte(cb >> 8), byte(cb), byte(ca >> 8), byte(ca)})
			}
		}
		return head + sum(b.Bytes())
	}
	decode := func(cfg *Config) func() (string, error) {
		return func() (string, error) {
			var img image.Image
			var err error
			if cfg == nil {
				img, err = Decode(bytes.NewReader(data))
			} else {
				img, err = DecodeConfig(bytes.NewReader(data), cfg)
			}
			if err != nil {
				return "", err
			}
			return pixels(img), nil
		}
	}
	// A codestream cut short is refused by default, so the configured
	// decodes are tolerant: they are what reads such a codestream's packets.
	area := image.Rect(3, 2, 19, 13)
	add("Decode", decode(nil))
	add("DecodeConfig tolerant", decode(&Config{Tolerance: Tolerant}))
	add("DecodeConfig reduced", decode(&Config{ReduceResolution: 1, Tolerance: Tolerant}))
	add("DecodeConfig area", decode(&Config{DecodeArea: &area, Tolerance: Tolerant}))
	add("DecodeConfig one layer", decode(&Config{QualityLayers: 1, Tolerance: Tolerant}))
	add("DecodeFloat", func() (string, error) {
		img, err := DecodeFloatConfig(bytes.NewReader(data), &Config{Tolerance: Tolerant})
		if err != nil {
			return "", err
		}
		return floats(img), nil
	})
	add("DecodeInt16", func() (string, error) {
		img, err := DecodeInt16(bytes.NewReader(data))
		if err != nil {
			return "", err
		}
		var b bytes.Buffer
		fmt.Fprintf(&b, "%dx%dx%d/%d:", img.Width, img.Height, len(img.Components), img.BitDepth)
		for _, c := range img.Components {
			binary.Write(&b, binary.LittleEndian, c)
		}
		return sum(b.Bytes()), nil
	})

	// The index and the progressive decoder take a codestream, so a file
	// format's boxes are stepped over to its SOC and SIZ. The index is
	// tolerant for the reason the decodes are.
	cs := data
	if i := bytes.Index(data, []byte{0xFF, 0x4F, 0xFF, 0x51}); i > 0 {
		cs = data[i:]
	}
	add("BuildPacketIndex", func() (string, error) {
		var idx *PacketIndex
		var err error
		underTolerantDefault(func() { idx, err = BuildPacketIndex(cs) })
		if err != nil {
			return "", err
		}
		// A header may describe more packets than there is memory to list
		// (see AllAddresses); past a million only the count is compared.
		if idx.Len() > 1<<20 {
			return fmt.Sprintf("%d packets, not listed", idx.Len()), nil
		}
		var b bytes.Buffer
		addrs := idx.AllAddresses()
		for _, a := range addrs {
			rg, ok := idx.Range(a)
			fmt.Fprintf(&b, "%+v %v %v;", a, rg, ok)
		}
		// A region's packets, and one packet's bytes, are answered from the
		// same index.
		for _, a := range idx.PacketsForRegion(3, 2, 19, 13, 1) {
			fmt.Fprintf(&b, "region %+v;", a)
		}
		if len(addrs) > 0 {
			d, err := idx.GetPacket(addrs[len(addrs)/2])
			fmt.Fprintf(&b, "packet %s %v;", sum(d), err)
		}
		// Len counts the packets the codestream does not reach by
		// arithmetic, and AllAddresses lists them by walking; they are the
		// same packets.
		if len(addrs) != idx.Len() {
			return "", fmt.Errorf("AllAddresses lists %d packets and Len says %d", len(addrs), idx.Len())
		}
		return fmt.Sprintf("%d %s", len(addrs), sum(b.Bytes())), nil
	})
	var packets []Packet
	add("ExtractPackets", func() (string, error) {
		var err error
		underTolerantDefault(func() { packets, err = ExtractPackets(cs) })
		if err != nil {
			return "", err
		}
		if n := len(packets); n > 1<<20 {
			packets = nil
			return fmt.Sprintf("%d packets, not listed", n), nil
		}
		var b bytes.Buffer
		for _, p := range packets {
			fmt.Fprintf(&b, "%+v %s;", p.Address, sum(p.Data))
		}
		return fmt.Sprintf("%d %s", len(packets), sum(b.Bytes())), nil
	})
	add("ProgressiveDecoder", func() (string, error) {
		pd, err := NewProgressiveDecoderFromCodestream(cs)
		if err != nil {
			return "", err
		}
		for _, p := range packets {
			if err := pd.FeedPacket(p); err != nil {
				return "", fmt.Errorf("feeding %+v: %w", p.Address, err)
			}
		}
		img, err := pd.Reconstruct()
		if err != nil {
			return "", err
		}
		return floats(img), nil
	})
	// Half of the packets, every other one: a reconstruction from what has
	// arrived so far, where a precinct may have its later layers and not its
	// first.
	add("ProgressiveDecoder, every other packet", func() (string, error) {
		pd, err := NewProgressiveDecoderFromCodestream(cs)
		if err != nil {
			return "", err
		}
		for i, p := range packets {
			if i%2 == 1 {
				continue
			}
			if err := pd.FeedPacket(p); err != nil {
				return "", fmt.Errorf("feeding %+v: %w", p.Address, err)
			}
		}
		img, err := pd.Reconstruct()
		if err != nil {
			return "", err
		}
		return floats(img), nil
	})
	return lines
}

// bothWaysRead counts the inputs answersBothWays has been given.
var bothWaysRead int

// answersBothWays reads a codestream with precincts built on their first
// packet, again with every precinct built from the header, and again with
// packet headers read along the grid, every code-block of a precinct looked
// at, and fails the test for each entry point that does not say the same
// each time. It returns what the first reading said.
func answersBothWays(t *testing.T, name string, data []byte) []string {
	t.Helper()
	var lazy, eager, grid []string
	// Under a cap of its own: see heapguard_test.go. The eager side is the
	// one that builds what a header describes, and the reading along the
	// grid the one that builds every code-block of a precinct a packet
	// names.
	bothWaysRead++
	underHeapGuard(name, 512<<20, func() {
		lazy = everyAnswer(data)
		// Under the race detector, one input in three is read a second way.
		if underRaceDetector && bothWaysRead%3 != 0 {
			eager = lazy
			return
		}
		// Under the race detector, the reading along the grid for one input
		// in fifteen: a decode is one goroutine, and the detector has
		// nothing to find in reading the same bytes a third way.
		if !underRaceDetector || bothWaysRead%15 == 0 {
			alongTheGrid(func() { grid = everyAnswer(data) })
		}
		eagerPrecincts = true
		defer func() { eagerPrecincts = false }()
		eager = everyAnswer(data)
	})
	for i := range lazy {
		// The index counts the packets a codestream does not reach by
		// arithmetic and lists them by walking, and everyAnswer makes an
		// error of the two disagreeing. Both readings would make the same
		// one, so it is looked for by name.
		if strings.Contains(lazy[i], "AllAddresses lists") {
			t.Errorf("%s: %s", name, lazy[i])
		}
		if lazy[i] != eager[i] {
			t.Errorf("%s: built on the first packet and built from the header differ\n  first packet: %s\n  from header:  %s",
				name, lazy[i], eager[i])
		}
		if grid != nil && lazy[i] != grid[i] {
			t.Errorf("%s: packet headers read down the tree and along the grid differ\n  down the tree:  %s\n  along the grid: %s",
				name, lazy[i], grid[i])
		}
	}
	return lazy
}

// codestreamFiles returns the codestreams and files under a directory,
// sorted, as paths relative to it.
func codestreamFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".j2k", ".j2c", ".jp2", ".jph", ".jhc":
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// TestAPrecinctBuiltOnItsFirstPacketAnswersAsOneBuiltFromTheHeader reads
// every codestream in testdata both ways, whole and cut to each eighth of
// its length, and every header of the sweep that an eager build can afford.
//
// J2K_DIFFERENTIAL=all adds the conformance codestreams, whole and cut, where
// they have been fetched.
//
// Under the race detector it is one file in eight, whole, and one header in eight.
// Each is read on one goroutine, in which the detector has nothing to find; what
// that build still holds is that pooled buffers overwritten at their return
// change no answer. Every file and header is read without it.
func TestAPrecinctBuiltOnItsFirstPacketAnswersAsOneBuiltFromTheHeader(t *testing.T) {
	files := 0
	dirs := []string{"testdata"}
	if os.Getenv("J2K_DIFFERENTIAL") == "all" {
		root, err := isoConformanceRoot()
		if err != nil {
			t.Fatalf("J2K_DIFFERENTIAL=all: %v", err)
		}
		dirs = append(dirs, filepath.Join(root, "input"))
	}
	answers, errors := 0, 0
	count := func(lines []string) {
		for _, l := range lines {
			answers++
			if strings.Contains(l, "\terror: ") {
				errors++
			}
		}
	}
	for _, dir := range dirs {
		for _, rel := range codestreamFiles(t, dir) {
			data, err := os.ReadFile(filepath.Join(dir, rel))
			if err != nil {
				t.Fatal(err)
			}
			if files++; underRaceDetector && files%8 != 2 {
				continue
			}
			count(answersBothWays(t, rel, data))
			for k := 1; k < 8; k++ {
				// Under the race detector this test is thirty times slower,
				// and the files are read whole only.
				if underRaceDetector {
					break
				}
				count(answersBothWays(t, fmt.Sprintf("%s cut to %d/8", rel, k), data[:len(data)*k/8]))
			}
		}
	}
	if files < 60 {
		t.Fatalf("%d codestreams found under testdata; there are more than 60", files)
	}

	// The headers of the sweep. An eager build costs what the header
	// describes, which is what the sweep is made of, so only the headers
	// whose precincts and code-blocks an eager build can afford are read
	// both ways: 2 KB a precinct and 100 bytes a code-block, 64 MiB in all.
	// And only those that return no more than four million samples, whole
	// or reduced: each is decoded two dozen times here.
	headers, left := 0, []string{}
	for i, e := range extremes() {
		// Under the race detector, every eighth header.
		if underRaceDetector && i%8 != 0 {
			continue
		}
		samples, precincts := e.spec.declares(0)
		reduced, _ := e.spec.declares(1)
		if samples > 1<<22 || reduced > 1<<22 {
			left = append(left, e.name)
			continue
		}
		across := (uint64(e.spec.xsiz-e.spec.xosiz) + 1<<uint(e.spec.xcb) - 1) >> uint(e.spec.xcb)
		down := (uint64(e.spec.ysiz-e.spec.yosiz) + 1<<uint(e.spec.ycb) - 1) >> uint(e.spec.ycb)
		blocks := 3*precincts + 2*uint64(e.spec.comps)*across*down
		if e.heavy || across > 1<<20 || down > 1<<20 || precincts*2048+blocks*100 > 64<<20 {
			left = append(left, e.name)
			continue
		}
		headers++
		count(answersBothWays(t, "header: "+e.name, e.spec.codestream()))
	}
	if headers < 30 && !underRaceDetector {
		t.Errorf("only %d headers of the sweep were read both ways; left out: %s", headers, strings.Join(left, "; "))
	}
	t.Logf("%d codestreams whole and cut to eighths and %d headers, %d answers each way, %d of them errors; headers an eager build cannot afford: %s",
		files, headers, answers, errors, strings.Join(left, "; "))
	if errors == 0 || errors == answers {
		t.Errorf("%d of %d answers are errors; both a decode and a refusal have to be among them", errors, answers)
	}
}

// layeredFixture is a codestream OpenJPEG wrote in several quality layers.
// testdata/README has the commands and the controls.
type layeredFixture struct {
	name   string
	order  codestream.ProgressionOrder
	planes []layeredPlane
	// sop says every packet is preceded by an SOP segment.
	sop bool
	// tileParts is how many tile-parts the one tile is in.
	tileParts int
}

// layeredPlane is one component: its size and the sample at (x, y).
type layeredPlane struct {
	w, h int
	at   func(x, y int) int
}

// layersSource is the 64x64 image the single-component fixtures were coded
// from: a left half of four values and a right half of the pattern the other
// fixtures use.
func layersSource(x, y int) int {
	if x < 32 {
		return 100 + (x*3+y*5)%4
	}
	return (x*7 + y*13 + (x*y)%11*17) % 256
}

func layeredFixtures() []layeredFixture {
	gray := []layeredPlane{{64, 64, layersSource}}
	chroma := func(c int) layeredPlane {
		w, h := 32, 48
		if c > 0 {
			w, h = 16, 24
		}
		return layeredPlane{w, h, func(x, y int) int { return posFixture{}.plane(c, x, y) }}
	}
	c420 := []layeredPlane{chroma(0), chroma(1), chroma(2)}
	return []layeredFixture{
		{"layers-prec16.j2k", codestream.LRCP, gray, false, 1},
		{"layers-prec16-sop-eph.j2k", codestream.LRCP, gray, true, 1},
		{"layers-tpl.j2k", codestream.LRCP, gray, false, 4},
		{"layers-tpr-RPCL.j2k", codestream.RPCL, gray, true, 3},
		{"layers-c420-RPCL.j2k", codestream.RPCL, c420, false, 1},
		{"layers-c420-PCRL.j2k", codestream.PCRL, c420, false, 1},
		{"layers-c420-CPRL.j2k", codestream.CPRL, c420, false, 1},
	}
}

// packetsOf lists a codestream's packets from its index: each one's address
// and its bytes, and whether it is empty. A packet is empty when the first
// bit of its header is 0 (B.10.3); the header follows an SOP segment of six
// bytes where there is one (A.8.1).
type indexedPacket struct {
	addr          PacketAddress
	offset, n     int
	sop, notEmpty bool
}

func packetsOf(t *testing.T, cs []byte) []indexedPacket {
	t.Helper()
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatalf("BuildPacketIndex: %v", err)
	}
	var out []indexedPacket
	for _, a := range idx.AllAddresses() {
		rg, ok := idx.Range(a)
		if !ok || rg.Length < 1 || rg.Offset+rg.Length > len(cs) {
			t.Fatalf("packet %+v has no bytes in the index (%+v)", a, rg)
		}
		p := indexedPacket{addr: a, offset: rg.Offset, n: rg.Length}
		body := cs[rg.Offset : rg.Offset+rg.Length]
		if bytes.HasPrefix(body, []byte{0xFF, 0x91}) {
			p.sop = true
			body = body[6:]
		}
		p.notEmpty = len(body) > 0 && body[0]&0x80 != 0
		out = append(out, p)
	}
	return out
}

// latePrecincts counts the precincts whose packet in layer 0 is empty and
// which have a later packet that is not: late of them, the last of those
// first packets in layer latest.
func latePrecincts(packets []indexedPacket) (precincts, late, latest int) {
	type key struct{ tile, res, comp, prec int }
	first, seen := map[key]int{}, map[key]bool{}
	for _, p := range packets {
		k := key{int(p.addr.Tile), int(p.addr.Resolution), int(p.addr.Component), int(p.addr.Precinct)}
		seen[k] = true
		if _, ok := first[k]; !ok && p.notEmpty {
			first[k] = int(p.addr.Layer)
		}
	}
	for _, l := range first {
		if l > 0 {
			late++
			latest = max(latest, l)
		}
	}
	return len(seen), late, latest
}

// TestTheLayeredFixturesAreWhatTheyAreKeptFor is the control for the
// OpenJPEG files the two-way reading leans on: each decodes to the image it
// was coded from, each is in the order, the layers and the tile-parts it is
// named for, and SOP is before every packet where the name says so.
func TestTheLayeredFixturesAreWhatTheyAreKeptFor(t *testing.T) {
	for _, fx := range layeredFixtures() {
		t.Run(fx.name, func(t *testing.T) {
			cs, err := os.ReadFile(filepath.Join("testdata", "oracle", fx.name))
			if err != nil {
				t.Fatal(err)
			}
			h, err := parseMainHeader(cs)
			if err != nil {
				t.Fatal(err)
			}
			if got := codestream.ProgressionOrder(h.CodingStyle.ProgressionOrder); got != fx.order {
				t.Errorf("progression order %v, not %v", got, fx.order)
			}
			if h.CodingStyle.NumLayers < 3 {
				t.Errorf("%d layers; the file is kept for having several", h.CodingStyle.NumLayers)
			}

			img, err := DecodeFloat(bytes.NewReader(cs))
			if err != nil {
				t.Fatalf("DecodeFloat: %v", err)
			}
			if len(img.Components) != len(fx.planes) {
				t.Fatalf("%d components, not %d", len(img.Components), len(fx.planes))
			}
			for c, pl := range fx.planes {
				// The planes come back on the reference grid; a subsampled
				// component is read at its own samples.
				dx, dy := img.Width/pl.w, img.Height/pl.h
				wrong := 0
				for y := 0; y < pl.h; y++ {
					for x := 0; x < pl.w; x++ {
						if got := img.Components[c][y*dy*img.Width+x*dx]; got != float32(pl.at(x, y)) {
							wrong++
						}
					}
				}
				if wrong > 0 {
					t.Errorf("component %d: %d of %d samples are not the source's", c, wrong, pl.w*pl.h)
				}
			}

			packets := packetsOf(t, cs)
			sops, sots, lastEnd := 0, 0, 0
			for _, p := range packets {
				if p.sop {
					sops++
				}
				// A tile-part header between two packets begins with SOT.
				if lastEnd > 0 && p.offset > lastEnd && bytes.HasPrefix(cs[lastEnd:p.offset], []byte{0xFF, 0x90}) {
					sots++
				}
				lastEnd = p.offset + p.n
			}
			if fx.sop && sops != len(packets) {
				t.Errorf("%d of %d packets begin with SOP; the file is kept for having it before each", sops, len(packets))
			} else if !fx.sop && sops != 0 {
				t.Errorf("%d packets begin with SOP in a file written without it", sops)
			}
			if sots != fx.tileParts-1 {
				t.Errorf("%d tile-part headers between packets, so %d tile-parts; the file is kept for %d", sots, sots+1, fx.tileParts)
			}
		})
	}
}

// lateLayerCodestream builds a codestream in which most precincts have
// nothing in the first layer: the case a precinct built on its first packet
// has to get right, and one no encoder here writes. OpenJPEG never writes an
// empty packet, this package's encoder puts something of every code-block in
// the first layer, and OpenJPH writes one layer.
//
// The image is 32x32, one unsigned 8-bit component, with no wavelet
// decomposition, so its one subband is the samples less 128 (G.1.2) and the
// expected decode is the source. It is in 16 precincts of 8x8 (PPx and PPy
// of 3 at the only resolution, B.6) of four 4x4 code-blocks each, in three
// layers, LRCP. Precinct p has its first packet that is not empty in layer
// p mod 3, and within a precinct the code-blocks begin in different layers
// where there is a later one to begin in. A code-block's bit-planes are
// split between the layer it begins in and the last.
//
// The packet headers are written by this package's packet writer, which is
// the writer the gate holds to OpenJPEG; the gate also has OpenJPEG decode
// this very codestream to the source. It returns the codestream and the
// sample at (x, y).
func lateLayerCodestream(t *testing.T) ([]byte, func(x, y int) int) {
	t.Helper()
	const side, layers = 32, 3
	source := func(x, y int) int { return (x*7 + y*13 + (x*y)%11*17) % 256 }
	s := baseHeader(side, side)
	s.levels, s.layers = 0, layers
	s.xcb, s.ycb = 2, 2
	s.precincts = []byte{0x33}
	s.guard, s.exponent = 2, 8
	const mb = 2 + 8 - 1 // Mb = G + epsilon - 1 (E-2)

	var precincts []*t2Band
	for py := 0; py < side/8; py++ {
		for px := 0; px < side/8; px++ {
			p := py*(side/8) + px
			bg := &t2Band{cbX: 2, cbY: 2, incl: newTagTreeEnc(2, 2), imsb: newTagTreeEnc(2, 2)}
			for b := 0; b < 4; b++ {
				x0, y0 := px*8+b%2*4, py*8+b/2*4
				coeffs := make([]int32, 16)
				for i := range coeffs {
					coeffs[i] = int32(source(x0+i%4, y0+i/4) - 128)
				}
				t1 := entropy.NewT1(4, 4)
				t1.SetData(coeffs)
				coded := append([]byte(nil), t1.Encode(entropy.BandLL)...)
				planes := append([]int(nil), t1.TruncationPoints()...)
				if len(coded) == 0 || len(planes) == 0 {
					t.Fatalf("precinct %d block %d coded to nothing; the pattern has no flat 4x4 block", p, b)
				}
				// The block begins in the precinct's layer, or one later
				// where there is one; its first planes go there and the rest
				// to the last layer.
				first := min(p%layers+b%2, layers-1)
				cb := &t2Block{zeroPlanes: mb - len(planes), layers: make([]t2Contribution, layers), lblock: 3}
				cut := (len(planes) + 1) / 2
				if first == layers-1 || planes[cut-1] == 0 || planes[cut-1] == len(coded) {
					cut = len(planes)
				}
				cb.layers[first] = t2Contribution{data: coded[:planes[cut-1]], passes: 3*cut - 2}
				if cut < len(planes) {
					cb.layers[layers-1] = t2Contribution{data: coded[planes[cut-1]:], passes: 3 * (len(planes) - cut)}
				} else {
					cb.layers[first].data = coded
				}
				bg.blocks = append(bg.blocks, cb)
			}
			bg.setTagTreeLeaves(layers)
			precincts = append(precincts, bg)
		}
	}
	for l := 0; l < layers; l++ {
		for _, bg := range precincts {
			s.data = append(s.data, encodePacket([]*t2Band{bg}, l, false)...)
		}
	}
	return s.codestream(), source
}

// TestAPrecinctWhoseFirstPacketIsInALateLayerDecodesToItsSource decodes the
// codestream lateLayerCodestream builds and holds it to the source, which is
// what the standard's reading of an empty packet followed by one that is not
// comes to: the inclusion tag tree of the later packet is read from its
// first state, at that packet's layer (B.10.2, B.10.4).
//
// Ten of the 16 precincts are late, five with their first packet in layer 1
// and five in layer 2, counted from the index and not from the builder.
// J2K_WRITE_LATE_LAYER names a file to write the codestream to, which is how
// the gate gives it to OpenJPEG.
func TestAPrecinctWhoseFirstPacketIsInALateLayerDecodesToItsSource(t *testing.T) {
	cs, source := lateLayerCodestream(t)
	if path := os.Getenv("J2K_WRITE_LATE_LAYER"); path != "" {
		if err := os.WriteFile(path, cs, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	packets := packetsOf(t, cs)
	precincts, late, latest := latePrecincts(packets)
	if len(packets) != 48 || precincts != 16 || late != 10 || latest != 2 {
		t.Fatalf("%d packets of %d precincts, %d of them late and the latest in layer %d; built for 48 of 16, 10 late, the latest in layer 2",
			len(packets), precincts, late, latest)
	}
	for _, mode := range []struct {
		name  string
		eager bool
	}{{"built on its first packet", false}, {"built from the header", true}} {
		t.Run(mode.name, func(t *testing.T) {
			eagerPrecincts = mode.eager
			defer func() { eagerPrecincts = false }()
			img, err := DecodeFloat(bytes.NewReader(cs))
			if err != nil {
				t.Fatalf("DecodeFloat: %v", err)
			}
			wrong := 0
			for y := 0; y < img.Height; y++ {
				for x := 0; x < img.Width; x++ {
					if img.Components[0][y*img.Width+x] != float32(source(x, y)) {
						wrong++
					}
				}
			}
			if img.Width != 32 || img.Height != 32 || wrong > 0 {
				t.Errorf("%dx%d, %d of %d samples are not the source's", img.Width, img.Height, wrong, img.Width*img.Height)
			}
		})
	}
}

// TestAPrecinctBuiltOnItsFirstPacketAnswersAsOneBuiltFromTheHeaderAtEveryCut
// reads the codestreams made to stress the claim both ways at every cut that
// matters to it: after each packet and in the middle of each.
//
// Under the race detector it is every 48th packet. Each cut is read on one
// goroutine, in which the detector has nothing to find; what that build still
// holds is that pooled buffers overwritten at their return change no answer.
// Every packet is cut at without it.
func TestAPrecinctBuiltOnItsFirstPacketAnswersAsOneBuiltFromTheHeaderAtEveryCut(t *testing.T) {
	late, _ := lateLayerCodestream(t)
	inputs := map[string][]byte{"the late-layer codestream": late}
	for _, fx := range layeredFixtures() {
		cs, err := os.ReadFile(filepath.Join("testdata", "oracle", fx.name))
		if err != nil {
			t.Fatal(err)
		}
		inputs[fx.name] = cs
	}
	names := make([]string, 0, len(inputs))
	for name := range inputs {
		names = append(names, name)
	}
	sort.Strings(names)
	cuts := 0
	for _, name := range names {
		cs := inputs[name]
		answersBothWays(t, name, cs)
		for i, p := range packetsOf(t, cs) {
			// Under the race detector, every 48th packet.
			if underRaceDetector && i%48 != 0 {
				continue
			}
			answersBothWays(t, fmt.Sprintf("%s cut after the packet at %d", name, p.offset), cs[:p.offset+p.n])
			answersBothWays(t, fmt.Sprintf("%s cut inside the packet at %d", name, p.offset), cs[:p.offset+(p.n+1)/2])
			cuts += 2
		}
	}
	t.Logf("%d codestreams, %d cuts, each read both ways", len(names), cuts)
	if want := 1000; cuts < want && !underRaceDetector {
		t.Errorf("%d cuts; the eight codestreams have more than 500 packets", cuts)
	}
}

// TestTheIndexAnswersForThePacketsACodestreamDoesNotReach cuts a codestream
// short and holds its index to every packet the header describes: the count
// B.10 gives, which is a packet for each layer of each precinct, and the
// addresses of the whole file's index in the whole file's order. The packets
// past the cut are not stored, so each way of asking for one is asked: Len
// counts them, AllAddresses and ExtractPackets list them, GetPacket returns
// no bytes for one and an error for a packet of a tile that is not there,
// and Range and PacketsForRegion do not offer them. The index is a tolerant
// one, since by default a codestream cut short is refused.
//
// The counts are the header's arithmetic (B.6). layers-prec16.j2k is 64x64
// in three resolutions under 16x16 precincts, 1, 4 and 16 of them, in four
// layers. layers-tpl.j2k has one precinct to a resolution, and its packets
// are in four tile-parts, so a cut leaves whole tile-parts unread.
// layers-c420-PCRL.j2k has 2, 6 and 24 precincts of luma and 1, 2 and 6 of
// each chroma component, in three layers. smallest-precincts.j2k is the
// 1,408 of testdata/README.
func TestTheIndexAnswersForThePacketsACodestreamDoesNotReach(t *testing.T) {
	for _, fx := range []struct {
		name    string
		packets int
	}{
		{"layers-prec16.j2k", 4 * (1 + 4 + 16)},
		{"layers-tpl.j2k", 4 * 3},
		{"layers-c420-PCRL.j2k", 3 * ((2 + 6 + 24) + 2*(1+2+6))},
		{"smallest-precincts.j2k", 1408},
	} {
		t.Run(fx.name, func(t *testing.T) {
			cs, err := os.ReadFile(filepath.Join("testdata", "oracle", fx.name))
			if err != nil {
				t.Fatal(err)
			}
			whole, err := BuildPacketIndex(cs)
			if err != nil {
				t.Fatal(err)
			}
			want := whole.AllAddresses()
			if len(want) != fx.packets || whole.Len() != fx.packets {
				t.Fatalf("the whole file's index lists %d packets and counts %d; its header describes %d", len(want), whole.Len(), fx.packets)
			}
			// Each cut is at the end of a packet: the first, and those a
			// quarter, a half and three quarters of the way through. The
			// cuts inside a packet are in index_cut_test.go.
			SetDefaultTolerance(Tolerant)
			defer SetDefaultTolerance(0)
			for _, k := range []int{0, len(want) / 4, len(want) / 2, len(want) * 3 / 4} {
				at, _ := whole.Range(want[k])
				cut := at.Offset + at.Length
				idx, err := BuildPacketIndex(cs[:cut])
				if err != nil {
					t.Fatalf("cut to %d: %v", cut, err)
				}
				if idx.Len() != fx.packets {
					t.Errorf("cut to %d: Len is %d; the header describes %d packets", cut, idx.Len(), fx.packets)
				}
				got := idx.AllAddresses()
				if len(got) != len(want) {
					t.Fatalf("cut to %d: AllAddresses lists %d packets; the header describes %d", cut, len(got), fx.packets)
				}
				held, past := 0, 0
				for i, a := range got {
					if a != want[i] {
						t.Fatalf("cut to %d: packet %d is %+v; the whole file's is %+v", cut, i, a, want[i])
					}
					if _, ok := idx.Range(a); ok {
						held++
						continue
					}
					past++
					if data, err := idx.GetPacket(a); err != nil || len(data) != 0 {
						t.Fatalf("cut to %d: GetPacket of %+v, which the cut does not reach, returned %d bytes and %v", cut, a, len(data), err)
					}
				}
				if held != k+1 || past != fx.packets-k-1 {
					t.Errorf("cut to %d, the end of packet %d: %d packets held and %d past the cut", cut, k, held, past)
				}
				if _, err := idx.GetPacket(PacketAddress{Tile: 7}); err == nil {
					t.Errorf("cut to %d: GetPacket returned a packet of tile 7, which the image does not have", cut)
				}
				if n := len(idx.PacketsForRegion(0, 0, 1<<20, 1<<20, -1)); n != held {
					t.Errorf("cut to %d: PacketsForRegion offers %d packets over the whole image; the index holds %d", cut, n, held)
				}
				packets, err := ExtractPackets(cs[:cut])
				if err != nil || len(packets) != fx.packets {
					t.Fatalf("cut to %d: ExtractPackets returned %d packets and %v", cut, len(packets), err)
				}
				empty := 0
				for i, p := range packets {
					if p.Address != want[i] {
						t.Fatalf("cut to %d: ExtractPackets has %+v at %d; the whole file's index has %+v", cut, p.Address, i, want[i])
					}
					if len(p.Data) == 0 {
						empty++
					}
				}
				if empty != past {
					t.Errorf("cut to %d: ExtractPackets has %d packets with no bytes; %d are past the cut", cut, empty, past)
				}
			}
		})
	}
}

// TestTheIndexCountsWhatAProgressionOrderChangeReaches holds the index of a
// header with a POC marker segment to the packets its one progression
// reaches, and to no others. The header declares three layers and six
// resolutions; the progression is LRCP over the first four resolutions as
// far as the second layer (RSpoc 0, REpoc 4, LYEpoc 2, A.6.6), so the tile's
// packets are eight, a layer at a time over resolutions 0 to 3, and the
// packets of the last layer and of the two highest resolutions are in no
// progression and are not packets of the codestream.
//
// There is no data behind the header, so all eight are packets the
// codestream does not reach: counted from the header, listed by the walk.
func TestTheIndexCountsWhatAProgressionOrderChangeReaches(t *testing.T) {
	s := baseHeader(512, 512)
	s.layers = 3
	cs := s.codestream()
	sot := bytes.Index(cs, []byte{0xFF, 0x90})
	if sot < 0 {
		t.Fatal("the header writer wrote no SOT")
	}
	// POC: Lpoc of 9, then RSpoc, CSpoc, LYEpoc, REpoc, CEpoc and Ppoc.
	poc := []byte{0xFF, 0x5F, 0, 9, 0, 0, 0, 2, 4, 1, 0}
	cs = append(append(append([]byte{}, cs[:sot]...), poc...), cs[sot:]...)

	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatalf("BuildPacketIndex: %v", err)
	}
	var want []PacketAddress
	for l := 0; l < 2; l++ {
		for r := 0; r < 4; r++ {
			want = append(want, PacketAddress{Resolution: uint8(r), Layer: uint16(l)})
		}
	}
	if idx.Len() != len(want) {
		t.Errorf("Len is %d; the progression reaches %d packets", idx.Len(), len(want))
	}
	got := idx.AllAddresses()
	if len(got) != len(want) {
		t.Fatalf("AllAddresses lists %d packets; the progression reaches %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("packet %d is %+v, not %+v", i, got[i], want[i])
		}
		if data, err := idx.GetPacket(want[i]); err != nil || len(data) != 0 {
			t.Errorf("GetPacket of %+v, which the progression reaches and the codestream does not hold, returned %d bytes and %v", want[i], len(data), err)
		}
	}
	for _, a := range []PacketAddress{{Resolution: 0, Layer: 2}, {Resolution: 4, Layer: 0}, {Resolution: 5, Layer: 1}} {
		if _, err := idx.GetPacket(a); err == nil {
			t.Errorf("GetPacket returned a packet for %+v, which no progression reaches", a)
		}
	}
}

// TestAProgressionOrderChangeOverAHugePartitionIsGoneThroughAtOnce indexes a
// header of 256 components with as many precincts at the highest resolution of
// each as a packet's address tells apart, 65,536, with a POC marker segment, and
// then one that declares 2^31-1 square under the smallest precincts, 2^60 of
// them, which has no addresses and is refused for that. A walk under POC used
// to look at the precincts of the resolutions each progression names before it
// walked them, to learn what the progression adds. No reader comes to the walk
// with 2^60 now, so the walk itself is asked for them too.
func TestAProgressionOrderChangeOverAHugePartitionIsGoneThroughAtOnce(t *testing.T) {
	for _, c := range []struct {
		side  uint32
		comps int
		want  string
	}{{512, 256, ""}, {1<<31 - 1, 1, "more than 65,536 precincts"}} {
		s := baseHeader(c.side, c.side)
		s.comps, s.precincts, s.psot = c.comps, smallestPrecincts(5), 0
		cs := s.codestream()
		sot := bytes.Index(cs, []byte{0xFF, 0x90})
		// POC: one progression, LRCP, over every resolution and layer.
		poc := []byte{0xFF, 0x5F, 0, 9, 0, 0, 0, 1, 6, 0, 0}
		cs = append(append(append([]byte{}, cs[:sot]...), poc...), cs[sot:]...)

		done := make(chan error, 1)
		go func() {
			_, err := BuildPacketIndex(cs)
			done <- err
		}()
		select {
		case err := <-done:
			if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("%d square in %d components: BuildPacketIndex returned %v; want %q", c.side, c.comps, err, c.want)
			}
		case <-time.After(10 * time.Second * allocBudgetScale):
			t.Fatal("BuildPacketIndex has not returned after ten seconds: it is looking at the header's precincts one at a time")
		}
	}

	s := baseHeader(1<<31-1, 1<<31-1)
	s.precincts = smallestPrecincts(5)
	h, err := parseMainHeader(s.codestream())
	if err != nil {
		t.Fatal(err)
	}
	h.ProgressionOrderChanges = []codestream.ProgressionOrderChange{{LayerEnd: 1, ResolutionEnd: 6}}
	done := make(chan int, 1)
	go func() {
		w := newPacketWalk(h, newSampledComponents(h))
		w.moveTo(h, 0)
		w.packets()
		n := 0
		w.each(0, func(int, int, int, int) bool { n++; return n < 10 })
		done <- n
	}()
	select {
	case n := <-done:
		if n != 10 {
			t.Errorf("a walk stopped at its tenth packet visited %d", n)
		}
	case <-time.After(10 * time.Second * allocBudgetScale):
		t.Fatal("a walk of ten packets has not returned after ten seconds: it is looking at the precincts first")
	}
}
