package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"math/rand"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/entropy"
)

// Reconstructed samples outside their component's range. ISO/IEC 15444-1
// G.1.2 has no rule for them and names clipping to the nearest value in range
// as the typical answer, which is what OpenJPEG and OpenJPH do. No encoder
// writes a file that reaches far outside, so these are made here, and what
// each has to decode to is worked out here too, in 64 bits.

// rangeSpec is a 4x4 image in one tile, one Part 1 code-block a band.
type rangeSpec struct {
	prec   int
	signed bool
	levels int  // 0 or 1
	rct    bool // the reversible color transform, over three components
	guard  int  // guard bits; every exponent is 30, so M_b is guard + 29
	// bands[c] is component c's LL band, and its HL, LH and HH after it where
	// there is a level.
	bands [][][]int32
}

// packetBits writes packet header bits with the stuffing of B.10.1.
type packetBits struct {
	out  []byte
	cur  byte
	n, w int
}

func (b *packetBits) put(v uint32, n int) {
	for i := n - 1; i >= 0; i-- {
		if b.w == 0 {
			b.w = 8
		}
		b.cur = b.cur<<1 | byte(v>>uint(i)&1)
		if b.n++; b.n == b.w {
			b.out = append(b.out, b.cur)
			if b.w = 8; b.cur == 0xFF {
				b.w = 7
			}
			b.cur, b.n = 0, 0
		}
	}
}

func (b *packetBits) bytes() []byte {
	for b.n != 0 {
		b.put(0, 1)
	}
	if n := len(b.out); n > 0 && b.out[n-1] == 0xFF {
		b.out = append(b.out, 0)
	}
	return b.out
}

// rangePacket is one packet of the given bands (B.10), each code-block with
// all its passes.
func rangePacket(bands [][]int32, types []int, side, mb int) []byte {
	b := &packetBits{}
	b.put(1, 1)
	var bodies []byte
	for i, band := range bands {
		planes := 0
		for _, v := range band {
			for m := max(int64(v), -int64(v)); m>>uint(planes) != 0; {
				planes++
			}
		}
		if planes == 0 {
			b.put(0, 1)
			continue
		}
		t1 := entropy.NewT1(side, side)
		t1.SetData(band)
		body := append([]byte{}, t1.Encode(types[i])...)
		b.put(1, 1)
		b.put(1, mb-planes+1)
		passes := 3*planes - 2
		switch { // Table B.4
		case passes == 1:
			b.put(0, 1)
		case passes < 6:
			b.put(3, 2)
			b.put(uint32(passes-3), 2)
		case passes < 37:
			b.put(15, 4)
			b.put(uint32(passes-6), 5)
		default:
			b.put(511, 9)
			b.put(uint32(passes-37), 7)
		}
		width := 3
		for x := passes; x > 1; x >>= 1 {
			width++
		}
		for ; len(body)>>uint(width) != 0; width++ {
			b.put(1, 1)
		}
		b.put(0, 1)
		b.put(uint32(len(body)), width)
		bodies = append(bodies, body...)
	}
	return append(b.bytes(), bodies...)
}

// codestream writes the file. steps, where it is not nil, makes it a 9/7 one
// with those SPqcd values.
func (s rangeSpec) codestream(steps []uint16) []byte {
	be16, be32 := binary.BigEndian.AppendUint16, binary.BigEndian.AppendUint32
	n := len(s.bands)
	cs := be16([]byte{0xFF, 0x4F, 0xFF, 0x51}, uint16(38+3*n))
	cs = be16(cs, 0)
	for _, v := range []uint32{4, 4, 0, 0, 4, 4, 0, 0} {
		cs = be32(cs, v)
	}
	cs = be16(cs, uint16(n))
	ssiz := byte(s.prec - 1)
	if s.signed {
		ssiz |= 0x80
	}
	for i := 0; i < n; i++ {
		cs = append(cs, ssiz, 1, 1)
	}
	rct, kernel := byte(0), byte(1)
	if s.rct {
		rct = 1
	}
	if steps != nil {
		kernel = 0
	}
	cs = append(cs, 0xFF, 0x52, 0, 12, 0, 0, 0, 1, rct, byte(s.levels), 4, 4, 0, kernel)
	mb := s.guard + 29
	if steps != nil {
		cs = be16(append(cs, 0xFF, 0x5C), uint16(3+2*len(steps)))
		cs = append(cs, byte(s.guard<<5|2))
		for _, v := range steps {
			cs = be16(cs, v)
		}
		mb = s.guard + int(steps[0]>>11) - 1
	} else {
		cs = append(cs, 0xFF, 0x5C, 0, byte(4+3*s.levels), byte(s.guard<<5))
		for i := 0; i < 1+3*s.levels; i++ {
			cs = append(cs, 30<<3)
		}
	}
	var data []byte
	for _, b := range s.bands {
		data = append(data, rangePacket(b[:1], []int{entropy.BandLL}, 4>>uint(s.levels), mb)...)
	}
	for _, b := range s.bands {
		if s.levels == 1 {
			data = append(data, rangePacket(b[1:], []int{entropy.BandHL, entropy.BandLH, entropy.BandHH}, 2, mb)...)
		}
	}
	cs = append(cs, 0xFF, 0x90, 0, 10, 0, 0)
	cs = append(be32(cs, uint32(14+len(data))), 0, 1, 0xFF, 0x93)
	return append(append(cs, data...), 0xFF, 0xD9)
}

// want is what the 5/3 file reconstructs, before the level shift: the
// synthesis of F.3.8 and the color transform of G.2.2, in 64 bits.
func (s rangeSpec) want() [][]int64 {
	line := func(a []int64) {
		at := func(i int) int64 {
			if i < 0 {
				i = -i
			}
			if i > 3 {
				i = 6 - i
			}
			return a[i]
		}
		for i := 0; i < 4; i += 2 {
			a[i] -= (at(i-1) + at(i+1) + 2) >> 2
		}
		for i := 1; i < 4; i += 2 {
			a[i] += (at(i-1) + at(i+1)) >> 1
		}
	}
	out := make([][]int64, len(s.bands))
	for c, b := range s.bands {
		g := make([]int64, 16)
		for i := range g {
			x, y := i%4, i/4
			if s.levels == 0 {
				g[i] = int64(b[0][i])
			} else {
				g[i] = int64(b[y&1*2+x&1][y/2*2+x/2])
			}
		}
		if s.levels == 1 {
			for y := 0; y < 4; y++ {
				line(g[4*y : 4*y+4])
			}
			for x := 0; x < 4; x++ {
				col := []int64{g[x], g[4+x], g[8+x], g[12+x]}
				line(col)
				for y, v := range col {
					g[4*y+x] = v
				}
			}
		}
		out[c] = g
	}
	if s.rct {
		for i := range out[0] {
			y, u, v := out[0][i], out[1][i], out[2][i]
			g := y - (u+v)>>2
			out[0][i], out[1][i], out[2][i] = v+g, g, u+g
		}
	}
	return out
}

// inRange is the sample a value before the level shift stands for, clipped.
func (s rangeSpec) inRange(v int64) int64 {
	lo, hi := int64(0), int64(1)<<uint(s.prec)-1
	if s.signed {
		lo, hi = -(int64(1) << uint(s.prec-1)), int64(1)<<uint(s.prec-1)-1
	} else {
		v += int64(1) << uint(s.prec-1)
	}
	return min(max(v, lo), hi)
}

// checkRange decodes cs every way that takes its components and holds each
// sample to want, the values before the level shift.
func (s rangeSpec) checkRange(t *testing.T, name string, cs []byte, want [][]int64) {
	t.Helper()
	ran := 0
	compare := func(how string, err error, at func(c, i int) int64, scale func(int64) int64) {
		t.Helper()
		ran++
		if err != nil {
			t.Errorf("%s: %s: %v", name, how, err)
			return
		}
		for c := range want {
			for i, v := range want[c] {
				w := s.inRange(v)
				if scale != nil {
					w = scale(w)
				}
				if got := at(c, i); got != w {
					t.Errorf("%s: %s: component %d, sample %d, reconstructed as %d: got %d, want %d", name, how, c, i, v, got, w)
					return
				}
			}
		}
	}
	if !s.signed {
		img, err := Decode(bytes.NewReader(cs))
		compare("Decode", err, func(c, i int) int64 {
			switch m := img.(type) {
			case *image.Gray:
				return int64(m.Pix[i])
			case *image.Gray16:
				return int64(m.Gray16At(i%4, i/4).Y)
			case *image.RGBA:
				return int64(m.Pix[4*i+c])
			case *image.RGBA64:
				return int64(binary.BigEndian.Uint16(m.Pix[8*i+2*c:]))
			}
			return -1
		}, func(v int64) int64 {
			if s.prec <= 8 {
				return v * 255 / (1<<uint(s.prec) - 1)
			}
			p := uint(min(s.prec, 31)) // Decode scales the highest 31 bits to 16
			return v >> (uint(s.prec) - p) * 65535 / (1<<p - 1)
		})
	}
	if s.signed && s.prec <= 16 {
		m, err := DecodeInt16(bytes.NewReader(cs))
		compare("DecodeInt16", err, func(c, i int) int64 { return int64(m.Components[c][i]) }, nil)
	}
	if s.prec <= 24 {
		m, err := DecodeFloat(bytes.NewReader(cs))
		compare("DecodeFloat", err, func(c, i int) int64 { return int64(m.Components[c][i]) }, nil)
	}
	if s.prec <= 24 && s.guard < 3 {
		m, err := progressiveWhole(cs)
		compare("the progressive decoder", err, func(c, i int) int64 { return int64(m.Components[c][i]) }, nil)
	}
	if ran == 0 {
		t.Fatalf("%s: no decode takes it", name)
	}
}

// progressiveWhole reconstructs cs from all its packets.
func progressiveWhole(cs []byte) (*FloatImage, error) {
	packets, err := ExtractPackets(cs)
	if err != nil {
		return nil, err
	}
	d, err := NewProgressiveDecoderFromCodestream(cs)
	if err != nil {
		return nil, err
	}
	for _, p := range packets {
		if err := d.FeedPacket(p); err != nil {
			return nil, err
		}
	}
	return d.Reconstruct()
}

// rangeDepths are the components the tests below make: every decode has some
// it takes, and 31 and 32 bits are where a sample just past the range, not
// only one far past it, used to wrap.
var rangeDepths = []struct {
	prec   int
	signed bool
}{{1, false}, {8, false}, {12, false}, {16, false}, {24, false}, {30, false}, {31, false}, {32, false},
	{8, true}, {12, true}, {16, true}, {24, true}}

// TestSampleOutsideTheRangeIsTheNearestInIt decodes files whose values before
// the level shift sit at each end of the range, just past it and as far past
// it as 31 bit-planes go, at every depth and both signs. Up to defect 107 an
// unsigned value within 2^(p-1) of 2^31 came back as the lowest sample, not
// the highest, and DecodeFloat and the progressive decoder clipped nothing.
func TestSampleOutsideTheRangeIsTheNearestInIt(t *testing.T) {
	for _, d := range rangeDepths {
		half := int64(1) << uint(d.prec-1)
		const most = 1<<31 - 1
		var v []int32
		for _, x := range []int64{0, half - 1, half, half + 1, -half, -half - 1, 1 << 30, 1<<30 - 1, most, most - half + 1, most - half,
			-most, -(1 << 30), 5, -5, most - 1} {
			v = append(v, int32(min(max(x, -most), most)))
		}
		s := rangeSpec{prec: d.prec, signed: d.signed, guard: 2, bands: [][][]int32{{v}}}
		s.checkRange(t, fmt.Sprintf("%d bits, signed %v", d.prec, d.signed), s.codestream(nil), s.want())
	}
}

// TestSynthesisOutsideInt32IsTheNearestInRange does the same where it is the
// inverse 5/3 or the inverse color transform that passes 32 bits. Each used
// to wrap before the level shift was reached. With three guard bits M_b is
// 32 and the codestream is decoded in 64 bits throughout; that path refused
// such a sample.
func TestSynthesisOutsideInt32IsTheNearestInRange(t *testing.T) {
	r := rand.New(rand.NewSource(107))
	outside := 0
	for _, d := range rangeDepths {
		for _, comps := range []int{1, 3} {
			for _, levels := range []int{0, 1} {
				for _, guard := range []int{2, 3} {
					for trial := 0; trial < 12; trial++ {
						s := rangeSpec{prec: d.prec, signed: d.signed, levels: levels, rct: comps == 3, guard: guard}
						for c := 0; c < comps; c++ {
							side := 16 >> uint(2*levels)
							bands := make([][]int32, 1+3*levels)
							for b := range bands {
								bands[b] = make([]int32, side)
								for i := range bands[b] {
									bands[b][i] = int32(1<<31 - 1 - r.Intn(1<<uint(10+trial)))
									if r.Intn(2) == 0 {
										bands[b][i] = -bands[b][i]
									}
								}
							}
							s.bands = append(s.bands, bands)
						}
						want := s.want()
						for _, p := range want {
							for _, v := range p {
								if v != int64(int32(v)) {
									outside++
								}
							}
						}
						s.checkRange(t, fmt.Sprintf("%d bits, signed %v, %d components, %d levels, %d guard bits, trial %d",
							d.prec, d.signed, comps, levels, guard, trial), s.codestream(nil), want)
						if t.Failed() {
							return
						}
					}
				}
			}
		}
	}
	if outside == 0 {
		t.Error("no sample here is outside int32, so nothing was tested")
	}
}

// TestIrreversibleSampleOutsideInt32IsTheNearestInRange does the same through
// dequantization: with an exponent of 1 a step is 2^(p-1), and an index of up
// to seven bits puts the bin's center (E.1.1.2) past 2^31 at 31 bits.
func TestIrreversibleSampleOutsideInt32IsTheNearestInRange(t *testing.T) {
	q := []int32{0, 1, -1, 2, -2, 3, -3, 63, -63, 64, -64, 100, -100, 127, -127, 10}
	for _, d := range rangeDepths {
		if d.prec < 2 {
			continue // half a step is not a whole number
		}
		s := rangeSpec{prec: d.prec, signed: d.signed, guard: 7, bands: [][][]int32{{q}}}
		want := make([]int64, len(q))
		for i, v := range q {
			// (|q| + 1/2) * 2^(p-1), and zero for zero.
			if v > 0 {
				want[i] = (2*int64(v) + 1) << uint(d.prec-2)
			} else if v < 0 {
				want[i] = -((-2*int64(v) + 1) << uint(d.prec-2))
			}
		}
		s.checkRange(t, fmt.Sprintf("9/7, %d bits, signed %v", d.prec, d.signed), s.codestream([]uint16{1 << 11}), [][]int64{want})
	}
}

// TestLossyOvershootIsClipped decodes a coarse lossy file of black and white
// bars, whose synthesis rings past both ends of the range as any lossy file's
// may, and requires DecodeFloat to return the samples Decode does. It used to
// return them unclipped, where opj_decompress and ojph_expand clip.
func TestLossyOvershootIsClipped(t *testing.T) {
	w, h := 64, 64
	m := image.NewGray(image.Rect(0, 0, w, h))
	for i := range m.Pix {
		if (i%w/9+i/w/7)%2 == 1 {
			m.Pix[i] = 255
		}
	}
	var cs bytes.Buffer
	if err := Encode(&cs, m, &Options{Format: FormatJ2K, Quality: 5, NumResolutions: 5}); err != nil {
		t.Fatal(err)
	}
	f, err := DecodeFloat(bytes.NewReader(cs.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	img, err := Decode(bytes.NewReader(cs.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range f.Components[0] {
		if want := img.(*image.Gray).Pix[i]; v != float32(want) {
			t.Fatalf("sample %d: DecodeFloat returns %v and Decode %d", i, v, want)
		}
	}
}
