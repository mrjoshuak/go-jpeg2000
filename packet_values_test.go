package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"strings"
	"testing"
)

// oneBlock is a lossless file of one 8x8 code-block in one packet, taken apart
// so that the packet header can be written again with other values.
type oneBlock struct {
	head         []byte // the main header
	zero, passes int
	data         []byte
	want         []float32
}

func readOneBlock(t *testing.T, ht bool) oneBlock {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 8, 8))
	b := oneBlock{}
	for i := range img.Pix {
		img.Pix[i] = uint8(i*37 + i*i)
		b.want = append(b.want, float32(img.Pix[i]))
	}
	var buf bytes.Buffer
	if err := Encode(&buf, img, &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 1, HighThroughput: ht}); err != nil {
		t.Fatal(err)
	}
	cs := buf.Bytes()
	sot := bytes.Index(cs, []byte{0xFF, 0x90, 0, 10})
	sod := bytes.Index(cs, []byte{0xFF, 0x93})
	b.head = cs[:sot]
	r := &pktReader{data: cs[sod+2:]}
	r.readBits(2) // not empty; the block is in it
	for r.readBit() == 0 {
		b.zero++
	}
	b.passes = readNumPasses(r)
	width := uint(3 + log2Floor(b.passes))
	for r.readBit() == 1 {
		width++
	}
	n := int(r.readBits(width))
	r.align()
	b.data = r.data[r.pos : r.pos+n]
	return b
}

// packet writes the block's packet (B.10.8) with so many zero bit-planes, that
// Lblock and that length.
func (b oneBlock) packet(zero, lblock int, length uint64) []byte {
	w := &pktWriter{}
	w.writeBits(3, 2)
	for i := 0; i < zero; i++ {
		w.writeBit(0)
	}
	w.writeBit(1)
	switch p := uint32(b.passes); { // Table B.4
	case p == 1:
		w.writeBit(0)
	case p == 2:
		w.writeBits(2, 2)
	case p < 6:
		w.writeBits(3<<2|(p-3), 4)
	case p < 37:
		w.writeBits(15<<5|(p-6), 9)
	default:
		w.writeBits(0x1FF<<7|(p-37), 16)
	}
	for i := 3; i < lblock; i++ {
		w.writeBit(1)
	}
	w.writeBit(0)
	for i := lblock + log2Floor(b.passes) - 1; i >= 0; i-- {
		w.writeBit(uint32(length >> uint(i) & 1)) // 0 from bit 64 on
	}
	w.flush()
	if w.lastFF {
		w.buf = append(w.buf, 0)
	}
	return append(w.buf, b.data...)
}

// file puts a packet, and segments at the end of the main header, in a file of
// one tile-part that ends where the packet does.
func (b oneBlock) file(packet []byte, segments ...byte) []byte {
	cs := append(append([]byte(nil), b.head...), segments...)
	cs = append(cs, 0xFF, 0x90, 0, 10, 0, 0)
	cs = binary.BigEndian.AppendUint32(cs, uint32(14+len(packet)))
	cs = append(cs, 0, 1, 0xFF, 0x93)
	return append(append(cs, packet...), 0xFF, 0xD9)
}

// read gives a file to every reader that reads packet headers, and returns
// what each says of it, by name. The progressive decoder is fed the packet.
func (b oneBlock) read(cs, packet []byte) (samples [][]float32, errs map[string]error) {
	errs = map[string]error{}
	add := func(name string, f *FloatImage, err error) {
		errs[name] = err
		if err == nil {
			samples = append(samples, f.Components[0])
		}
	}
	f, err := DecodeFloat(bytes.NewReader(cs))
	add("DecodeFloat", f, err)
	area := image.Rect(0, 0, 8, 8)
	f, err = DecodeFloatConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
	add("DecodeFloatConfig of an area", f, err)
	_, errs["Decode"] = Decode(bytes.NewReader(cs))
	_, errs["BuildPacketIndex"] = BuildPacketIndex(cs)
	_, errs["ExtractPackets"] = ExtractPackets(cs)
	pd, err := NewProgressiveDecoderFromCodestream(cs)
	if err == nil {
		err = pd.FeedPacket(Packet{Data: packet})
	}
	f = nil
	if err == nil {
		f, err = pd.Reconstruct()
	}
	add("ProgressiveDecoder", f, err)
	return samples, errs
}

func coderName(ht bool) string {
	if ht {
		return "HT"
	}
	return "Part 1"
}

// TestLblockHasNoLimit reads a block whose length is written in more bits than
// it needs, which any number may be (B.10.7.1, NOTE 2). Past 32 the length was
// read from the wrong bit: 61 of 64 samples wrong, and no error (defect 173).
// OpenJPH 0.33.0 returns the source from the HT files to 60; OpenJPEG 2.5.4
// refuses every length written in more than 32 bits.
func TestLblockHasNoLimit(t *testing.T) {
	for _, ht := range []bool{false, true} {
		b := readOneBlock(t, ht)
		for _, lblock := range []int{12, 31, 32, 33, 34, 40, 60, 64, 65, 300, 5000} {
			packet := b.packet(b.zero, lblock, uint64(len(b.data)))
			cs := b.file(packet)
			samples, errs := b.read(cs, packet)
			for name, err := range errs {
				if err != nil {
					t.Fatalf("%s, Lblock %d: %s: %v", coderName(ht), lblock, name, err)
				}
			}
			for _, got := range samples {
				if !sameSamples(got, b.want) {
					t.Errorf("%s, Lblock %d: not the source", coderName(ht), lblock)
				}
			}
			packets, err := ExtractPackets(cs)
			if err != nil || len(packets) != 1 || !bytes.Equal(packets[0].Data, packet) {
				t.Errorf("%s, Lblock %d: ExtractPackets does not return the packet: %v", coderName(ht), lblock, err)
			}
		}
	}
}

// requireRefused holds every reader to one refusal of a packet with a value no
// codestream holds, and a tolerant one to the image and index of the file
// without that packet.
func (b oneBlock) requireRefused(t *testing.T, what, says string, packet []byte, segments ...byte) {
	t.Helper()
	cs := b.file(packet, segments...)
	_, errs := b.read(cs, packet)
	for name, err := range errs {
		if !isPacketValue(err) || !strings.Contains(err.Error(), says) || errors.Is(err, ErrTruncated) || errors.Is(err, ErrUnsupportedFeature) {
			t.Errorf("%s: %s: %v; want it refused as %q", what, name, err, says)
		}
	}
	var report Report
	got, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: &report})
	if err != nil {
		t.Fatalf("%s, tolerant: %v", what, err)
	}
	if len(report.Tolerated) != 1 || !isPacketValue(report.Tolerated[0]) {
		t.Errorf("%s, tolerant: the report holds %v", what, report.Tolerated)
	}
	requireGray(t, what, got)
	underTolerantDefault(func() {
		idx, err := BuildPacketIndex(cs)
		if err != nil {
			t.Fatalf("%s, tolerant: BuildPacketIndex: %v", what, err)
		}
		if _, has := idx.Range(PacketAddress{}); has {
			t.Errorf("%s, tolerant: the index has the packet", what)
		}
		pd, err := NewProgressiveDecoderFromCodestream(cs)
		if err == nil {
			err = pd.FeedPacket(Packet{Data: packet})
		}
		if err == nil {
			got, err = pd.Reconstruct()
		}
		if err != nil {
			t.Fatalf("%s, tolerant: ProgressiveDecoder: %v", what, err)
		}
	})
}

// requireGray holds an image to that of no coefficients: the level shift.
func requireGray(t *testing.T, what string, f *FloatImage) {
	t.Helper()
	for i, v := range f.Components[0] {
		if v != 128 {
			t.Fatalf("%s: sample %d is %v; the packet is not used, and the rest is 128", what, i, v)
		}
	}
}

// TestTheLongestLengthAPacketCanGive holds the line between a packet cut short
// and one that is wrong (defect 174). A tile may be cut inside its last packet
// (B.11), so a length up to the longest a segment can have may be more than
// there is, and the packet is then not there. A longer one is of no codestream,
// and used to lose the bits above the 32nd and be read as what was left.
func TestTheLongestLengthAPacketCanGive(t *testing.T) {
	for _, ht := range []bool{false, true} {
		b := readOneBlock(t, ht)
		most := uint64(maxLength)
		if ht {
			most = maxHTCleanupLength
		}
		n := uint64(len(b.data))
		for _, length := range []uint64{n + 1, min(most, 1<<31-1), min(most, 1<<31), most} {
			packet := b.packet(b.zero, 33, length)
			got, err := DecodeFloat(bytes.NewReader(b.file(packet)))
			if err != nil {
				t.Fatalf("%s, %d bytes: %v; the last packet of a tile may be cut", coderName(ht), length, err)
			}
			requireGray(t, coderName(ht), got)
		}
		for _, length := range []uint64{most + 1, 1<<32 + n, 1<<40 + n, 1<<63 + n} {
			b.requireRefused(t, coderName(ht), "more than", b.packet(b.zero, 64, length))
		}
	}
}

// TestZeroBitPlanesPastAnyBandAreRefused: more than 74 were read as 75, with
// what followed from the wrong bit, and 63 of 64 samples came back wrong with no
// error (defect 175). M_b is at most 37 (Equation E-2) and P no more (B.10.5).
func TestZeroBitPlanesPastAnyBandAreRefused(t *testing.T) {
	for _, ht := range []bool{false, true} {
		b := readOneBlock(t, ht)
		n := uint64(len(b.data))
		for _, zero := range []int{maxZeroPlanes + 1, maxZeroPlanes + 2, 200} {
			b.requireRefused(t, coderName(ht), "zero bit-planes", b.packet(zero, 12, n))
		}
		if _, err := BuildPacketIndex(b.file(b.packet(maxZeroPlanes, 12, n))); err != nil {
			t.Errorf("%s, %d zero bit-planes: %v", coderName(ht), maxZeroPlanes, err)
		}
		// With an RGN shift of 100 there are as many bit-planes more (H.1).
		rgn := []byte{0xFF, 0x5E, 0, 5, 0, 0, 100}
		packet := b.packet(maxBandPlanes+100, 12, n)
		packets, err := ExtractPackets(b.file(packet, rgn...))
		if err != nil || len(packets) != 1 || !bytes.Equal(packets[0].Data, packet) {
			t.Errorf("%s, a shift of 100 and %d zero bit-planes: not the packet: %v", coderName(ht), maxBandPlanes+100, err)
		}
		if _, err := BuildPacketIndex(b.file(b.packet(maxBandPlanes+101, 12, n), rgn...)); !isPacketValue(err) {
			t.Errorf("%s, a shift of 100 and %d zero bit-planes: %v; want it refused", coderName(ht), maxBandPlanes+101, err)
		}
	}
}

// TestAPacketRefusedForAValueCostsWhatDependsOnIt: with SOP segments the next
// packet is found, and a tolerant decode goes on there.
func TestAPacketRefusedForAValueCostsWhatDependsOnIt(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 32, 32))
	for i := range img.Pix {
		img.SetGray(i%32, i/32, color.Gray{Y: uint8(i*37 + i*i/5)})
	}
	var buf bytes.Buffer
	if err := Encode(&buf, img, &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 3, EnableSOP: true}); err != nil {
		t.Fatal(err)
	}
	cs := buf.Bytes()
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	at, ok := idx.Range(PacketAddress{Resolution: 1})
	if !ok || at.Length < 30 {
		t.Fatalf("resolution 1 is at %+v", at)
	}
	bad := append([]byte(nil), cs...)
	copy(bad[int(at.Offset)+6:], append([]byte{0xC0}, make([]byte, 20)...)) // over 74 zeros
	if _, err := DecodeFloat(bytes.NewReader(bad)); !isPacketValue(err) {
		t.Errorf("DecodeFloat: %v; want the value refused", err)
	}
	if _, err := BuildPacketIndex(bad); !isPacketValue(err) {
		t.Errorf("BuildPacketIndex: %v; want the value refused", err)
	}
	var report Report
	got, err := DecodeFloatConfig(bytes.NewReader(bad), &Config{Tolerance: Tolerant, Report: &report})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Tolerated) != 1 || !isPacketValue(report.Tolerated[0]) {
		t.Errorf("the report holds %v; want the one value", report.Tolerated)
	}
	// The same file with that packet empty is the image without it.
	empty := append([]byte(nil), cs[:int(at.Offset)+6]...)
	empty = append(append(empty, 0), cs[int(at.Offset+at.Length):]...)
	sot := bytes.Index(empty, []byte{0xFF, 0x90, 0, 10})
	binary.BigEndian.PutUint32(empty[sot+6:], binary.BigEndian.Uint32(empty[sot+6:])-uint32(len(cs)-len(empty)))
	want, err := DecodeFloat(bytes.NewReader(empty))
	if err != nil {
		t.Fatal(err)
	}
	if !sameImage(got, want) {
		t.Error("the tolerant image is not that of the file without the packet")
	}
}
