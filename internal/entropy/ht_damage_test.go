package entropy

import (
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
		{"a MEL byte bit stuffing does not leave", mel, "follows a 0xFF in its MEL segment"},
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
				if _, _, _, damage := d.DecodePlaced(good, planes); damage != nil {
					t.Fatalf("the block as it was written: %v", damage)
				}
				got, _, _, damage := d.DecodePlaced(c.data, planes)
				zero := true
				for _, v := range got {
					zero = zero && v == 0
				}
				check("DecodePlaced", zero, damage)

				if _, _, damage := d.DecodePlaced64(good, planes); damage != nil {
					t.Fatalf("the block as it was written, after a damaged one: %v", damage)
				}
				wide, _, damage := d.DecodePlaced64(c.data, planes)
				zero = true
				for _, v := range wide {
					zero = zero && v == 0
				}
				check("DecodePlaced64", zero, damage)
			}
		})
	}

	// The most Scup can be is not damage.
	if _, _, _, damage := NewHTDecoder(w, h).DecodePlaced(long(4079), 1); damage != nil {
		t.Errorf("Scup 4079 in a segment of 5,000 bytes: %v", damage)
	}

	// A block of zeros is not damaged.
	enc.SetData(make([]int32, w*h))
	if zeros := enc.Encode(); len(zeros) > 0 {
		if _, _, _, damage := NewHTDecoder(w, h).DecodePlaced(zeros, 1); damage != nil {
			t.Errorf("a block of zeros: %v", damage)
		}
	}
}
