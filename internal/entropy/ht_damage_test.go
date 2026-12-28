package entropy

import (
	"bytes"
	"math/rand"
	"strings"
	"testing"
)

// TestADamagedHTBlockIsNotABlockOfZeros holds defect 161 for every way the block
// decoder gives up on a block: it clears the output, which is what a block of
// zeros looks like, and has to say so.
func TestADamagedHTBlockIsNotABlockOfZeros(t *testing.T) {
	const w, h = 8, 8
	enc := NewHTEncoder(w, h)
	data := make([]int32, w*h)
	for i := range data {
		data[i] = int32(i*37%101 - 50)
	}
	enc.SetData(data)
	good := append([]byte(nil), enc.Encode()...)
	n := len(good)

	withScup := func(scup int) []byte {
		b := append([]byte(nil), good...)
		b[n-1], b[n-2] = byte(scup>>4), b[n-2]&0xF0|byte(scup&15)
		return b
	}
	// The MEL segment starts Scup, here 8, from the end, and from a multiple of four the
	// first four bytes are looked at when it is opened.
	mel := append(make([]byte, 4), 0xFF, 0x90, 0, 0, 0, 0, 8, 0)

	// A segment long enough for a Scup past what the standard allows.
	long := func(scup int) []byte {
		b := make([]byte, 5000)
		b[4998], b[4999] = byte(scup&15), byte(scup>>4)
		return b
	}

	for _, c := range []struct {
		name string
		data []byte
		want string
	}{
		{"no bytes", nil, "it has 0 bytes"},
		{"one byte", good[n-1:], "it has 1 bytes"},
		{"Scup 0", withScup(0), "its Scup is 0,"},
		{"Scup 1", withScup(1), "its Scup is 1,"},
		{"Scup one past the segment", withScup(n + 1), "its Scup is"},
		{"Scup one past the most there is", long(4080), "its Scup is 4080,"},
		{"a MEL byte bit stuffing does not leave", mel, "a byte above 0x8F follows a 0xFF in it,"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := NewHTDecoder(w, h)
			check := func(what string, zero bool, damage error) {
				t.Helper()
				if damage == nil || !strings.Contains(damage.Error(), c.want) {
					t.Errorf("%s: %v, want an error saying %q", what, damage, c.want)
				}
				if !zero {
					t.Errorf("%s: the output is not zero", what)
				}
			}
			for _, planes := range []int{1, 3} {
				// Something else first: these decoders are pooled.
				if _, _, _, damage := d.DecodePlaced(good, planes, maxExponent-2); damage != nil {
					t.Fatalf("the block as it was written: %v", damage)
				}
				got, _, _, damage := d.DecodePlaced(c.data, planes, maxExponent-2)
				zero := true
				for _, v := range got {
					zero = zero && v == 0
				}
				check("DecodePlaced", zero, damage)

				if _, _, damage := d.DecodePlaced64(good, planes, maxExponent-2); damage != nil {
					t.Fatalf("the block as it was written, after a damaged one: %v", damage)
				}
				wide, _, damage := d.DecodePlaced64(c.data, planes, maxExponent-2)
				zero = true
				for _, v := range wide {
					zero = zero && v == 0
				}
				check("DecodePlaced64", zero, damage)
			}
		})
	}

	// The most Scup can be is not damage.
	if _, _, _, damage := NewHTDecoder(w, h).DecodePlaced(long(4079), 1, maxExponent-2); damage != nil {
		t.Errorf("Scup 4079 in a segment of 5,000 bytes: %v", damage)
	}

	// A block of zeros is not damaged.
	enc.SetData(make([]int32, w*h))
	if zeros := enc.Encode(); len(zeros) > 0 {
		if _, _, _, damage := NewHTDecoder(w, h).DecodePlaced(zeros, 1, maxExponent-2); damage != nil {
			t.Errorf("a block of zeros: %v", damage)
		}
	}
}

// TestAWrongScupInRangeIsDamage holds defect 182: a Scup that is wrong and in range
// was decoded to wrong samples. Each edit here is caught by the one condition named,
// and with the bit-planes its block does skip.
func TestAWrongScupInRangeIsDamage(t *testing.T) {
	for _, c := range []struct {
		w, h, scale, skipped int
		own, scup            int
		want                 string
	}{
		{8, 8, 50, 5, 17, 3, "an exponent bound of 8, past the 7 that 5 skipped bit-planes leave it"},
		{8, 8, 50, 5, 17, 2, "26 bits from its VLC part, which has 4 "},
		{8, 8, 50, 5, 17, 19, "382 bits from its MagSgn part, which has 376 "},
		{8, 8, 1000, 9, 19, 39, "an exponent bound that none of its samples reaches"},
		{8, 8, 20000, 14, 18, 29, "its MagSgn part ends in 0xFF"},
		{7, 5, 50, 5, 14, 18, "a sample outside it is significant"},
	} {
		data := make([]int32, c.w*c.h)
		for i := range data {
			data[i] = int32((i*37%101 - 50) * c.scale / 50)
		}
		enc := NewHTEncoder(c.w, c.h)
		enc.SetData(data)
		seg := append([]byte(nil), enc.Encode()...)
		n := len(seg)
		if own := int(seg[n-1])<<4 | int(seg[n-2]&15); own != c.own {
			t.Fatalf("%q: the block has a Scup of %d, want %d", c.want, own, c.own)
		}
		d := NewHTDecoder(c.w, c.h)
		if _, _, _, damage := d.DecodePlaced(seg, 1, c.skipped); damage != nil {
			t.Fatalf("%q: the block as it was written: %v", c.want, damage)
		}
		seg[n-1], seg[n-2] = byte(c.scup>>4), seg[n-2]&0xF0|byte(c.scup&15)
		got, _, _, damage := d.DecodePlaced(seg, 1, c.skipped)
		wide, _, damage64 := d.DecodePlaced64(seg, 1, c.skipped)
		for _, err := range []error{damage, damage64} {
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Scup %d for %d: %v, want an error saying %q", c.scup, c.own, err, c.want)
			}
		}
		for i := range got {
			if got[i] != 0 || wide[i] != 0 {
				t.Fatalf("Scup %d for %d: the output is not zero", c.scup, c.own)
			}
		}
	}
}

// TestCleanupBitsAreThoseTheStandardReads holds cleanupBits to importMagSgnBit and
// importVLCBit as ISO/IEC 15444-15 7.1.2 and 7.1.4 write them, run until they are in
// error, on segments of mostly the bytes that bit stuffing turns on.
func TestCleanupBitsAreThoseTheStandardReads(t *testing.T) {
	r := rand.New(rand.NewSource(182))
	some := []byte{0xFF, 0xFF, 0x7F, 0x7F, 0x80, 0x8F, 0x90, 0x00, 0x3A}
	conforming, padded := 0, 0
	for n := 0; n < 200000; n++ {
		cup := make([]byte, 2+r.Intn(12))
		for i := range cup {
			cup[i] = some[r.Intn(len(some))]
		}
		lcup := len(cup)
		pcup := r.Intn(lcup - 1)

		var want error
		for i := 0; i+1 < lcup; i++ {
			if int(cup[i])<<8|int(cup[i+1]) > 0xFF8F {
				want = errMarkerInside
			}
		}
		if want == nil && pcup > 0 && cup[pcup-1] == 0xFF {
			want = errMagSgnEnd
		}
		magSgn, vlc, err := cleanupBits(cup, pcup)
		if (err == nil) != (want == nil) {
			t.Fatalf("% X, Pcup %d: %v, want %v", cup, pcup, err, want)
		}
		if err != nil {
			continue
		}
		conforming++

		modDcup := func(pos int) int {
			switch pos {
			case lcup - 1:
				return 0xFF
			case lcup - 2:
				return int(cup[pos]) | 0x0F
			}
			return int(cup[pos])
		}
		wantMS, last := 0, 0
		for pos := 0; pos <= pcup; pos++ {
			n, tmp := 8, 0xFF
			if last == 0xFF {
				n = 7
			}
			if pos < pcup {
				if tmp = modDcup(pos); tmp&(1<<n) != 0 {
					padded++
					break
				}
			}
			wantMS += n
			last = tmp
		}
		last = modDcup(lcup - 2)
		wantVLC := 4
		if last>>4&7 == 7 {
			wantVLC = 3
		}
		for pos := lcup - 3; pos >= pcup; pos-- {
			tmp := modDcup(pos)
			wantVLC += 8
			if last > 0x8F && tmp&0x7F == 0x7F {
				wantVLC--
			}
			last = tmp
		}
		if magSgn != wantMS || vlc != wantVLC {
			t.Fatalf("% X, Pcup %d: %d MagSgn and %d VLC bits, want %d and %d", cup, pcup, magSgn, vlc, wantMS, wantVLC)
		}
	}
	if conforming < 10000 || padded < 1000 {
		t.Errorf("%d segments conform and %d are padded: too few to say anything", conforming, padded)
	}
}

// TestAPaddedCleanupSegmentIsNotDamage holds the padding ISO/IEC 15444-15 recommends,
// "pairs of bytes in the range 0xFF80 to 0xFF8F" at the end of the MagSgn part, which
// a check of what is left unread there would refuse.
func TestAPaddedCleanupSegmentIsNotDamage(t *testing.T) {
	const w, h = 8, 8
	data := make([]int32, w*h)
	for i := range data {
		data[i] = int32(i*37%101 - 50)
	}
	enc := NewHTEncoder(w, h)
	enc.SetData(data)
	seg := append([]byte(nil), enc.Encode()...)
	pcup := len(seg) - (int(seg[len(seg)-1])<<4 | int(seg[len(seg)-2]&15))
	seg = bytes.Join([][]byte{seg[:pcup], {0xFF, 0x80, 0xFF, 0x8F}, seg[pcup:]}, nil)
	got, _, _, damage := NewHTDecoder(w, h).DecodePlaced(seg, 1, 5)
	if damage != nil {
		t.Fatal(damage)
	}
	for i, v := range data {
		if got[i] != v {
			t.Fatalf("coefficient %d is %d, want %d", i, got[i], v)
		}
	}
}
