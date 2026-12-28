package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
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
