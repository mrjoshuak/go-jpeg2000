package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// firstPacketOf takes apart blocks16-ht.j2c, which ojph_compress wrote: one
// tile-part and three packets, the first of them the LL band's one code-block.
// Its header begins C0 2F, which is
//
//	1         the packet is not empty (B.10.3)
//	1         the block is in it (B.10.4)
//	00000000 1  eight zero bit-planes (B.10.5)
//	0         one coding pass (Table B.4)
//	1111 ...  increments of Lblock, and the length
//
// It returns the main header, the block's bytes and the packets after the first.
func firstPacketOf(t *testing.T) (main oneBlock, block, rest []byte) {
	t.Helper()
	cs := oracleFile(t, "blocks16-ht.j2c")
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	at, ok := idx.Range(PacketAddress{})
	if !ok || cs[at.Offset] != 0xC0 || cs[at.Offset+1] != 0x2F {
		t.Fatalf("the first packet is not the one described: %+v", at)
	}
	packet := cs[at.Offset : at.Offset+at.Length]
	r := &pktReader{data: packet}
	r.readBits(12)
	width := uint(3)
	for r.readBit() == 1 {
		width++
	}
	n := int(r.readBits(width))
	r.align()
	if r.pos+n != len(packet) {
		t.Fatalf("a header of %d bytes and a block of %d are not the %d of the packet", r.pos, n, len(packet))
	}
	main = oneBlock{head: cs[:bytes.Index(cs, []byte{0xFF, 0x90, 0, 10})]}
	return main, packet[r.pos:], cs[at.Offset+at.Length : len(cs)-2]
}

// placeholderFile is blocks16-ht.j2c in two layers, its first block with three
// placeholder passes before its cleanup pass and one zero bit-plane fewer: the
// first of the passes in layer 0, with no bytes, and the other three in layer 1.
// ISO/IEC 15444-15 B.1 and B.3 (NOTE 4) allow it. The packets:
//
//	1 1 00000001 0 0 000      as above, seven zero bit-planes, one pass, 0 bytes
//	1 1 1100 1..0 length      again in the packet, three passes, one segment
//	0                         for each of the others, an empty packet of layer 1
func placeholderFile(t *testing.T) []byte {
	t.Helper()
	main, block, _ := firstPacketOf(t)
	cs := oracleFile(t, "blocks16-ht.j2c")
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	head := append([]byte(nil), main.head...)
	cod := bytes.Index(head, []byte{0xFF, 0x52})
	if head[cod+5] != 2 || head[cod+7] != 1 {
		t.Fatalf("the file has progression %d and %d layers, want RPCL and 1", head[cod+5], head[cod+7])
	}
	head[cod+7] = 2
	w := &pktWriter{}
	w.writeBits(3, 2)
	w.writeBits(0b1100, 4)
	for i := 0; i < 9; i++ { // Lblock 12, and a bit for floor(log2(3))
		w.writeBit(1)
	}
	w.writeBit(0)
	w.writeBits(uint32(len(block)), 13)
	w.flush()
	if w.lastFF {
		w.buf = append(w.buf, 0)
	}
	data := joined([]byte{0xC0, 0x40}, w.buf, block)
	for res := uint8(1); res < 3; res++ {
		p, err := idx.GetPacket(PacketAddress{Resolution: res})
		if err != nil || len(p) == 0 {
			t.Fatalf("no packet of resolution %d: %v", res, err)
		}
		data = joined(data, p, []byte{0})
	}
	return oneBlock{head: head}.file(data)
}

// headerReaders is everyReader and the readers that are fed packets or decode
// one layer, less the one that reads the main header alone.
func headerReaders(cs []byte) map[string]error {
	out := everyReader(cs)
	delete(out, "ProgressiveDecoder")
	for _, e := range sampleEntryPoints {
		out[e.name] = e.run(cs)
	}
	return out
}

// TestTheFirstHTCleanupSegmentHasTwoBytes holds defect 198. The first HT cleanup
// segment of a code-block has 2 bytes at the least (ISO/IEC 15444-15 B.3). One of
// 0 bytes was a block of zeros to every reader, with no error and nothing in a
// Report. One of 1 byte was refused where the block was
// decoded, and the packet index took it.
//
// The first packet of blocks16-ht.j2c is written again with no increment of
// Lblock, so that the length has three bits: C0 20 for 0 bytes, C0 21 for 1, and
// the byte or none after it. The other packets are as they were.
func TestTheFirstHTCleanupSegmentHasTwoBytes(t *testing.T) {
	main, block, rest := firstPacketOf(t)
	files := map[string][]byte{}
	for _, c := range []struct {
		packet []byte
		says   string
	}{
		{[]byte{0xC0, 0x20}, "a first cleanup segment of 0 bytes"},
		{[]byte{0xC0, 0x21, block[0]}, "a first cleanup segment of 1 bytes"},
	} {
		cs := main.file(joined(c.packet, rest))
		files[c.says] = cs
		for reader, err := range headerReaders(cs) {
			if !isPacketValue(err) || !strings.Contains(err.Error(), c.says) || errors.Is(err, ErrTruncated) || errors.Is(err, ErrUnsupportedFeature) {
				t.Errorf("%s: %s: %v; want it refused as that", c.says, reader, err)
			}
		}
		// Where the next packet begins is not known without SOP, so a tolerant
		// decode has none of them.
		var report Report
		got, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: &report})
		if err != nil {
			t.Fatalf("%s, tolerant: %v", c.says, err)
		}
		if len(report.Tolerated) != 1 || !isPacketValue(report.Tolerated[0]) {
			t.Errorf("%s, tolerant: the report holds %v", c.says, report.Tolerated)
		}
		requireGray(t, c.says, got)
		// The packet alone, which the progressive decoder is fed as well.
		main.requireRefused(t, c.says, c.says, c.packet)
	}

	// Two bytes are within the range, and what they hold is the block decoder's.
	if _, err := BuildPacketIndex(main.file(joined([]byte{0xC0, 0x22}, block[:2], rest))); err != nil {
		t.Errorf("2 bytes: BuildPacketIndex: %v", err)
	}

	// PLT places the packet, and an index reads no header. A decode does.
	packet := []byte{0xC0, 0x20}
	cs := joined(main.head, []byte{0xFF, 0x90, 0, 10, 0, 0, 0, 0, 0, 14 + 6 + 2, 0, 1},
		[]byte{0xFF, 0x58, 0, 4, 0, byte(len(packet)), 0xFF, 0x93}, packet, eocMarker)
	if _, err := BuildPacketIndex(cs); err != nil {
		t.Errorf("with a PLT: BuildPacketIndex: %v", err)
	}
	for _, e := range sampleEntryPoints {
		if err := e.run(cs); !isPacketValue(err) {
			t.Errorf("with a PLT: %s: %v; want it refused", e.name, err)
		}
	}

	t.Run("references", func(t *testing.T) {
		for _, tool := range []struct{ name, says string }{
			{"opj_decompress", "Malformed HT codeblock. Invalid codeblock length values."},
			{"ojph_expand", "The cleanup segment of an HT codeblock cannot contain less than 2 bytes"},
		} {
			t.Run(tool.name, func(t *testing.T) {
				for what, cs := range files {
					requireToolRefuses(t, tool.name, tool.says, what, cs)
				}
			})
		}
	})
}

// requireToolRefuses holds a reference decoder to refusing a file in its words.
func requireToolRefuses(t *testing.T, tool, says, what string, cs []byte) {
	t.Helper()
	path := quantTool(t, tool)
	in, out := filepath.Join(t.TempDir(), "in.j2c"), filepath.Join(t.TempDir(), "out.pgm")
	if err := os.WriteFile(in, cs, 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := exec.Command(path, "-i", in, "-o", out).CombinedOutput()
	if err == nil || !strings.Contains(string(text), says) {
		t.Errorf("%s: %s: %v, and says\n%s\nwant it to fail with %q", what, tool, err, text, says)
	}
	for _, line := range strings.Split(string(text), "\n") {
		if strings.Contains(line, says) {
			t.Logf("%s: %s: %v: %s", what, tool, err, line)
		}
	}
}

// TestHTPassesWithNoBytesBeforeTheLastLayerAreNotCalledMalformed: one pass with
// no bytes is a cleanup pass only where no later packet can add to it. Before
// the last layer it may be the first of three placeholder passes, and the file is
// then valid. It is refused as not supported, by every reader, as three such
// passes in one packet are. In the last layer it is malformed, whichever that is.
//
// The last layer is the file's: a decode of one layer of the two says what a
// decode of both does.
//
// That the file is valid is by those clauses alone, since neither reference reads
// it. opj_decompress 2.5.4 fails on the length of a segment, and the one it names
// is not the block's.
func TestHTPassesWithNoBytesBeforeTheLastLayerAreNotCalledMalformed(t *testing.T) {
	valid := placeholderFile(t)
	for reader, err := range headerReaders(valid) {
		if !errors.Is(err, ErrUnsupportedFeature) || isPacketValue(err) ||
			!strings.Contains(err.Error(), "an HT code-block with placeholder passes (its first coding pass has no bytes, in a layer before the last)") {
			t.Errorf("%s: %v; want placeholder passes refused as not supported", reader, err)
		}
	}

	// The block is first in layer 1, the last: 1, not empty; 01, the layer in
	// the inclusion tag tree (B.10.4); and from there as C0 20 is.
	//	1 01 00000001 0 0 000
	main, _, _ := firstPacketOf(t)
	head := append([]byte(nil), main.head...)
	head[bytes.Index(head, []byte{0xFF, 0x52})+7] = 2
	for reader, err := range headerReaders(oneBlock{head: head}.file([]byte{0x00, 0xA0, 0x20})) {
		if !isPacketValue(err) || !strings.Contains(err.Error(), "a first cleanup segment of 0 bytes") {
			t.Errorf("in the last layer: %s: %v; want it refused as malformed", reader, err)
		}
	}

	t.Run("opj_decompress", func(t *testing.T) {
		requireToolRefuses(t, "opj_decompress", "read: segment too long (4503) with max (1450) for codeblock 0 (p=0, b=0, r=0, c=0)", "placeholders", valid)
	})
	t.Run("ojph_expand", func(t *testing.T) {
		requireToolRefuses(t, "ojph_expand", "The current implementation supports 1 quality layer only.", "placeholders", valid)
	})
}

// TestHTPassesOfNoBytesPastOneKeepTheirRefusal: two passes with no bytes, three,
// which can be placeholders and no more (ISO/IEC 15444-15 B.3, NOTE 4), and four
// are refused for how many they are.
func TestHTPassesOfNoBytesPastOneKeepTheirRefusal(t *testing.T) {
	b := readOneBlock(t, true)
	b.data = nil
	for b.passes = 2; b.passes <= 4; b.passes++ {
		packet := b.packet(b.zero, 3, 0)
		_, errs := b.read(b.file(packet), packet)
		for reader, err := range errs {
			if !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), "with refinement passes") {
				t.Errorf("%d passes: %s: %v; want them refused as refinement passes", b.passes, reader, err)
			}
		}
	}
}

// TestAPart1BlockOfPassesAndNoBytesIsZeros: T.800 has no least length, and its
// decoder reads on past the last byte in ones (D.4.1), which leaves this block
// zeros. opj_decompress gives the same picture, a flat one.
func TestAPart1BlockOfPassesAndNoBytesIsZeros(t *testing.T) {
	b := readOneBlock(t, false)
	b.data = nil
	packet := b.packet(b.zero, 3, 0)
	cs := b.file(packet)
	samples, errs := b.read(cs, packet)
	for reader, err := range errs {
		if err != nil {
			t.Errorf("%s: %v", reader, err)
		}
	}
	for _, got := range samples {
		requireGray(t, "a Part 1 block", &FloatImage{Components: [][]float32{got}})
	}
	var report Report
	if _, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: &report}); err != nil || len(report.Tolerated) != 0 {
		t.Errorf("tolerant: %v, and the report holds %v", err, report.Tolerated)
	}

	t.Run("opj_decompress", func(t *testing.T) {
		path := quantTool(t, "opj_decompress")
		in, out := filepath.Join(t.TempDir(), "in.j2k"), filepath.Join(t.TempDir(), "out.pgm")
		if err := os.WriteFile(in, cs, 0o644); err != nil {
			t.Fatal(err)
		}
		if text, err := exec.Command(path, "-i", in, "-o", out).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, text)
		}
		pgm, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasSuffix(pgm, bytes.Repeat([]byte{128}, 64)) {
			t.Errorf("opj_decompress wrote % x, want 64 samples of 128", pgm)
		}
	})
}

// blankFirstBlock writes a packet of ht-placement-rev.j2c again with a length of
// 0 for the first of its code-blocks, and without that block's bytes. The file
// has one code-block a band, so a packet of the LL band is of one and the others
// of three, and each is given in the header alone: 1, it is in the packet; a 0
// for each zero bit-plane and a 1; 0, one pass; Lblock, and the length. The first
// block is given so many zero bit-planes fewer. It returns that block's bytes too,
// and its Lblock.
func blankFirstBlock(t *testing.T, packet []byte, blocks, fewer int) (blank, block []byte, lblock int) {
	t.Helper()
	r, w := &pktReader{data: packet}, &pktWriter{}
	if r.readBit() != 1 {
		t.Fatal("the packet is empty")
	}
	w.writeBit(1)
	lengths := make([]int, blocks)
	for i := range lengths {
		if r.readBit() != 1 {
			t.Fatalf("block %d is not in the packet", i)
		}
		w.writeBit(1)
		zero := 0
		for r.readBit() == 0 {
			zero++
		}
		if i == 0 {
			zero -= fewer
		}
		for ; zero > 0; zero-- {
			w.writeBit(0)
		}
		w.writeBit(1)
		if readNumPasses(r) != 1 {
			t.Fatalf("block %d has more passes than one", i)
		}
		w.writeBit(0)
		width := 3
		for ; r.readBit() == 1; width++ {
			w.writeBit(1)
		}
		w.writeBit(0)
		lengths[i] = int(r.readBits(uint(width)))
		if i == 0 {
			lblock = width
			w.writeBits(0, uint(width))
		} else {
			w.writeBits(uint32(lengths[i]), uint(width))
		}
	}
	r.align()
	body, sum := packet[r.pos:], 0
	for _, n := range lengths {
		sum += n
	}
	if sum != len(body) {
		t.Fatalf("blocks of %v bytes, and the packet has %d", lengths, len(body))
	}
	w.flush()
	if w.lastFF {
		w.buf = append(w.buf, 0)
	}
	return joined(w.buf, body[lengths[0]:]), body[:lengths[0]], lblock
}

// TestAnHTBlockOfNoBytesIsNotBlankedInAPicture: with other blocks beside it, a
// block read as zeros leaves a picture that is wrong in part. Read so, that of
// ht-placement-rev.j2c is wrong in 1,656 of its 1,920 samples for the LL band's
// block, by up to 12, and in 1,520, by up to 15, for the HL band's of the
// next resolution. A tolerant decode has the packets before the refused one, and
// so the picture of the file that ends there.
func TestAnHTBlockOfNoBytesIsNotBlankedInAPicture(t *testing.T) {
	cs := oracleFile(t, "ht-placement-rev.j2c")
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	var packets [3][]byte
	for res := range packets {
		if packets[res], err = idx.GetPacket(PacketAddress{Resolution: uint8(res)}); err != nil || len(packets[res]) == 0 {
			t.Fatalf("no packet of resolution %d: %v", res, err)
		}
	}
	main := oneBlock{head: cs[:bytes.Index(cs, []byte{0xFF, 0x90, 0, 10})]}
	files := map[string][]byte{}
	for _, c := range []struct {
		band        string
		res, blocks int
	}{{"LL", 0, 1}, {"HL", 1, 3}} {
		held := packets
		held[c.res], _, _ = blankFirstBlock(t, held[c.res], c.blocks, 0)
		bad := main.file(joined(held[:]...))
		files[c.band] = bad
		for reader, err := range headerReaders(bad) {
			if !isPacketValue(err) || !strings.Contains(err.Error(), "a first cleanup segment of 0 bytes") {
				t.Errorf("%s: %s: %v; want the length refused", c.band, reader, err)
			}
		}
		var report Report
		got, err := DecodeFloatConfig(bytes.NewReader(bad), &Config{Tolerance: Tolerant, Report: &report})
		if err != nil {
			t.Fatalf("%s, tolerant: %v", c.band, err)
		}
		if len(report.Tolerated) != 1 || !isPacketValue(report.Tolerated[0]) {
			t.Errorf("%s: the report holds %v; want the one length", c.band, report.Tolerated)
		}
		// Empty packets for the refused one and those after it.
		want, err := DecodeFloat(bytes.NewReader(main.file(append(joined(packets[:c.res]...), make([]byte, len(packets)-c.res)...))))
		if err != nil {
			t.Fatal(err)
		}
		if !sameImage(got, want) {
			t.Errorf("%s: the tolerant image is not that of the packets before the refused one", c.band)
		}
	}
	t.Run("references", func(t *testing.T) {
		for band, bad := range files {
			requireToolRefuses(t, "opj_decompress", "Malformed HT codeblock. Invalid codeblock length values.", band, bad)
			requireToolRefuses(t, "ojph_expand", "The cleanup segment of an HT codeblock cannot contain less than 2 bytes", band, bad)
		}
	})
}

// TestAPlaceholderPassWithBlocksAfterItKeepsItsRefusal: the packet header is read
// to its end past a placeholder pass, since where the packet then ends, against
// the next SOP segment or the PLT, says whether it is what it says or is damaged.
// Left at the pass, the packet seems to end before it does, and a file that is
// valid was said to be cut short.
//
// The file is ht-placement-rev.j2c in two layers. The packet of resolution 1 in
// layer 0 has three code-blocks, and the first is given one zero bit-plane fewer
// and a placeholder pass; the other two are as they were. In layer 1:
//
//	1               the packet is not empty
//	1 1100 0 length the first block again: three passes, no increment of Lblock,
//	                and its bytes, two placeholder passes and the cleanup pass
//	0 0             neither of the others
//
// The packets of layer 1 of the other resolutions are empty.
func TestAPlaceholderPassWithBlocksAfterItKeepsItsRefusal(t *testing.T) {
	cs := oracleFile(t, "ht-placement-rev.j2c")
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	var packets [][]byte
	for res := uint8(0); res < 3; res++ {
		p, err := idx.GetPacket(PacketAddress{Resolution: res})
		if err != nil || len(p) == 0 {
			t.Fatalf("no packet of resolution %d: %v", res, err)
		}
		packets = append(packets, p, []byte{0})
	}
	blank, block, lblock := blankFirstBlock(t, packets[2], 3, 1)
	w := &pktWriter{}
	w.writeBits(3, 2)
	w.writeBits(0b1100, 4)
	w.writeBit(0)
	w.writeBits(uint32(len(block)), uint(lblock+1)) // a bit for floor(log2(3))
	w.writeBits(0, 2)
	w.flush()
	if w.lastFF {
		w.buf = append(w.buf, 0)
	}
	packets[2], packets[3] = blank, joined(w.buf, block)

	head := append([]byte(nil), cs[:bytes.Index(cs, []byte{0xFF, 0x90, 0, 10})]...)
	cod := bytes.Index(head, []byte{0xFF, 0x52})
	head[cod+7] = 2 // layers
	plain := oneBlock{head: head}.file(joined(packets...))

	lengths := []byte{0} // Zplt, and seven bits of a length to a byte (A.7.3)
	for _, p := range packets {
		if len(p) >= 1<<14 {
			t.Fatalf("a packet of %d bytes", len(p))
		}
		if len(p) >= 1<<7 {
			lengths = append(lengths, 0x80|byte(len(p)>>7))
		}
		lengths = append(lengths, byte(len(p)&0x7F))
	}
	plt := inTilePartHeader(t, plain, 0, append([]byte{0xFF, 0x58, 0, byte(2 + len(lengths))}, lengths...))

	sopHead := append([]byte(nil), head...)
	sopHead[cod+4] |= 2 // Scod: SOP segments may be used
	var data []byte
	for k, p := range packets {
		data = append(append(data, 0xFF, 0x91, 0, 4, 0, byte(k)), p...)
	}
	sop := oneBlock{head: sopHead}.file(data)

	for _, c := range []struct {
		what string
		cs   []byte
		plt  bool
	}{{"neither", plain, false}, {"SOP", sop, false}, {"PLT", plt, true}} {
		for _, tol := range []Tolerance{Strict, Tolerant} {
			SetDefaultTolerance(tol)
			errs := headerReaders(c.cs)
			SetDefaultTolerance(0)
			for reader, err := range errs {
				if c.plt && (reader == "BuildPacketIndex" || reader == "ExtractPackets") {
					if err != nil { // they read no header
						t.Errorf("%s, tolerance %v: %s: %v", c.what, tol, reader, err)
					}
					continue
				}
				if !errors.Is(err, ErrUnsupportedFeature) || errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "placeholder passes") {
					t.Errorf("%s, tolerance %v: %s: %v; want placeholder passes refused as not supported", c.what, tol, reader, err)
				}
			}
		}
	}
}

// TestAnHTBlockRefusedForItsLengthCostsItsPacket: with SOP segments the packets
// after it are found and used.
func TestAnHTBlockRefusedForItsLengthCostsItsPacket(t *testing.T) {
	main, _, _ := firstPacketOf(t)
	idx, err := BuildPacketIndex(oracleFile(t, "blocks16-ht.j2c"))
	if err != nil {
		t.Fatal(err)
	}
	head := append([]byte(nil), main.head...)
	head[bytes.Index(head, []byte{0xFF, 0x52})+4] |= 2 // Scod: SOP segments may be used
	file := func(first []byte) []byte {
		var data []byte
		for res := uint8(0); res < 3; res++ {
			p, err := idx.GetPacket(PacketAddress{Resolution: res})
			if err != nil {
				t.Fatal(err)
			}
			if res == 0 {
				p = first
			}
			data = binary.BigEndian.AppendUint16(append(data, 0xFF, 0x91, 0, 4), uint16(res))
			data = append(data, p...)
		}
		return oneBlock{head: head}.file(data)
	}
	bad := file([]byte{0xC0, 0x20})
	for reader, err := range headerReaders(bad) {
		if !isPacketValue(err) {
			t.Errorf("%s: %v; want the length refused", reader, err)
		}
	}
	var report Report
	got, err := DecodeFloatConfig(bytes.NewReader(bad), &Config{Tolerance: Tolerant, Report: &report})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Tolerated) != 1 || !isPacketValue(report.Tolerated[0]) {
		t.Errorf("the report holds %v; want the one length", report.Tolerated)
	}
	want, err := DecodeFloat(bytes.NewReader(file([]byte{0})))
	if err != nil {
		t.Fatal(err)
	}
	if !sameImage(got, want) {
		t.Error("the tolerant image is not that of the file with the packet empty")
	}
}
