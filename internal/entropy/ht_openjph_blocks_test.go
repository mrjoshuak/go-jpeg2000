package entropy

import "testing"

// More HT code-blocks written by OpenJPH, chosen for what the one block in
// ht_openjph_test.go does not reach: quads with small magnitude exponents next
// to each other in the first line-pair, where the two U-VLC codewords of a quad
// pair are interleaved differently, long runs of empty quads, and 16-bit
// samples.
//
// Each block is the body of the single packet of a codestream written by
// OpenJPH 0.33.0,
//
//	ojph_compress -i <image>.pgm -o <image>.j2c -num_decomps 0 -reversible true
//
// for a small greyscale image, 8x8 unless noted. With no decomposition there
// is no wavelet, so the coefficients are the DC level shifted samples, sample
// - 128 or sample - 32768, and are known from the image alone. ojph_expand
// returns every image but the last unchanged; that one is the exception, and
// says so.
//
// The packet headers were taken apart by hand (ISO/IEC 15444-1 B.10): one bit
// for a non-empty packet, one for inclusion, the zero-bit-plane count as that
// many zeros and a one, a zero for a single coding pass, the Lblock increment
// as a run of ones and a zero, and the length in 3 + increment bits. In every
// case the length read this way equals the number of bytes between the header
// and EOC. The number of bit-planes handed to the block decoder is M_b + 1
// less the zero bit-planes, with M_b = G + eps - 1 from QCD: 1 + 7 - 1 = 7 and
// six zero bit-planes for the 8-bit images, 1 + 15 - 1 = 15 and fourteen for
// the 16-bit ones, so 2 throughout.
var openjphBlocks = []struct {
	name   string
	width  int    // 8 when zero
	image  string // how the image was made
	header string // the packet header, for the record
	body   []byte
	coefs  []int32
}{
	{
		name:   "small amplitudes",
		image:  "sample(x, y) = 128 + ((3x + 5y) mod 7) - 3",
		header: "c0 ba 10: 1, 1, 0000001, 0, 1110, length 100001 = 33",
		body: []byte{
			0x69, 0xa0, 0x1c, 0xca, 0xa1, 0x1c, 0xca, 0x41, 0x72, 0x28, 0x87, 0xa4,
			0xa1, 0x1c, 0xd2, 0x62, 0xbc, 0x5f, 0x55, 0xfa, 0x2f, 0x99, 0xb2, 0xf9,
			0x75, 0x6a, 0xed, 0xea, 0x0e, 0xd0, 0x3a, 0x72, 0x01,
		},
		coefs: []int32{
			-3, 0, 3, -1, 2, -2, 1, -3,
			2, -2, 1, -3, 0, 3, -1, 2,
			0, 3, -1, 2, -2, 1, -3, 0,
			-2, 1, -3, 0, 3, -1, 2, -2,
			3, -1, 2, -2, 1, -3, 0, 3,
			1, -3, 0, 3, -1, 2, -2, 1,
			-1, 2, -2, 1, -3, 0, 3, -1,
			-3, 0, 3, -1, 2, -2, 1, -3,
		},
	},
	{
		name: "sparse",
		image: "128 everywhere except (1,0) = 129, (6,1) = 126, (2,3) = 131, " +
			"(3,3) = 127, (7,6) = 140, (0,7) = 121",
		header: "c0 ac: 1, 1, 0000001, 0, 10, length 1100 = 12",
		body: []byte{
			0x52, 0xed, 0x55, 0x80, 0x60, 0xe8, 0xb8, 0x04, 0x7f, 0xfe, 0x2a, 0x00,
		},
		coefs: []int32{
			0, 1, 0, 0, 0, 0, 0, 0,
			0, 0, 0, 0, 0, 0, -2, 0,
			0, 0, 0, 0, 0, 0, 0, 0,
			0, 0, 3, -1, 0, 0, 0, 0,
			0, 0, 0, 0, 0, 0, 0, 0,
			0, 0, 0, 0, 0, 0, 0, 0,
			0, 0, 0, 0, 0, 0, 0, 12,
			-7, 0, 0, 0, 0, 0, 0, 0,
		},
	},
	{
		name: "small and large quads side by side",
		image: "sample(x, y) = 128 + (((7x + 3y) mod 5) - 2) * s, with s = 1 where " +
			"floor(x/2) + floor(y/2) is odd and 20 where it is even",
		header: "c0 bb 60: 1, 1, 0000001, 0, 1110, length 110110 = 54",
		body: []byte{
			0x8f, 0xe9, 0x29, 0xe6, 0xf9, 0x98, 0x1b, 0x08, 0x40, 0xf0, 0x98, 0x9e,
			0x22, 0x08, 0xf3, 0x7c, 0xcc, 0xa7, 0x33, 0x10, 0x80, 0xe0, 0x31, 0x3d,
			0x45, 0x10, 0x40, 0x30, 0x00, 0x4f, 0x67, 0x20, 0x00, 0xc1, 0x63, 0x7a,
			0xfe, 0x6e, 0x71, 0x77, 0xd5, 0x99, 0xe1, 0xbe, 0x56, 0xce, 0x7d, 0x04,
			0x29, 0x80, 0x86, 0xba, 0x71, 0x01,
		},
		coefs: []int32{
			-40, 0, 2, -1, 20, -40, 0, 2,
			20, -40, 0, 2, -20, 20, -2, 0,
			-1, 1, -40, 0, 2, -1, 20, -40,
			2, -1, 20, -40, 0, 2, -20, 20,
			0, 40, -1, 1, -40, 0, 2, -1,
			-40, 0, 2, -1, 20, -40, 0, 2,
			1, -2, 0, 40, -1, 1, -40, 0,
			-1, 1, -40, 0, 2, -1, 20, -40,
		},
	},
	{
		name: "medium amplitudes in the first line-pair",
		image: "sample(x, y) = 128 + ((5x + 3y) mod 13) - 6, then row 0 = 128 + " +
			"(6, -5, 12, -9, 1, 0, 0, 0) and row 1 = 128 + (-7, 5, -11, 16, 0, -1, 0, 0)",
		header: "c0 ba 60: 1, 1, 0000001, 0, 1110, length 100110 = 38",
		body: []byte{
			0xea, 0x84, 0x55, 0xb8, 0x84, 0x59, 0x82, 0x5b, 0x21, 0xde, 0xa3, 0x0f,
			0x54, 0x86, 0x98, 0x0a, 0x91, 0xf7, 0xc0, 0xfa, 0x40, 0x65, 0xfe, 0x01,
			0xc2, 0x28, 0x47, 0x37, 0xf7, 0x0d, 0x29, 0x08, 0x63, 0x22, 0xdd, 0x31,
			0xbf, 0x00,
		},
		coefs: []int32{
			6, -5, 12, -9, 1, 0, 0, 0,
			-7, 5, -11, 16, 0, -1, 0, 0,
			0, 5, -3, 2, -6, -1, 4, -4,
			3, -5, 0, 5, -3, 2, -6, -1,
			6, -2, 3, -5, 0, 5, -3, 2,
			-4, 1, 6, -2, 3, -5, 0, 5,
			-1, 4, -4, 1, 6, -2, 3, -5,
			2, -6, -1, 4, -4, 1, 6, -2,
		},
	},
	{
		// 16 samples wide, so the first line-pair holds four pairs of quads:
		// a medium quad beside a small one, beside one with no magnitude
		// above 1 on either side, and a small one before a medium one.
		name:  "16x8, every mix of quads in the first line-pair",
		width: 16,
		image: "sample(x, y) = 128 + ((5x + 3y) mod 13) - 6, then row 0 = 128 + " +
			"(6, -5, 2, -2, 12, -9, 1, 0, 0, 1, 5, 6, 2, 3, 9, -10) and row 1 = 128 + " +
			"(-7, 5, 1, 2, -11, 16, 0, -1, -1, 0, -8, 7, -2, 1, 15, -13)",
		header: "c0 bd 2c: 1, 1, 0000001, 0, 11110, length 1001011 = 75",
		body: []byte{
			0xea, 0x04, 0x59, 0x85, 0x1b, 0x5e, 0xe9, 0x00, 0x3c, 0x49, 0x4c, 0x09,
			0x6e, 0x85, 0xd8, 0x5e, 0xc0, 0xfa, 0x40, 0xe5, 0x10, 0x66, 0xe9, 0x03,
			0x95, 0x21, 0xa6, 0xc2, 0x1a, 0x79, 0x0f, 0xac, 0x0f, 0x54, 0xe4, 0x3d,
			0xb0, 0x3e, 0x50, 0x19, 0x62, 0x2a, 0xac, 0x91, 0xf7, 0xfc, 0x60, 0xca,
			0x16, 0x6f, 0xee, 0x11, 0x42, 0x38, 0x3c, 0xca, 0x16, 0x6f, 0xee, 0x1a,
			0x4d, 0xae, 0x5c, 0x02, 0xc0, 0x72, 0x34, 0x21, 0xca, 0xe5, 0xb3, 0x11,
			0xa9, 0xbd, 0x01,
		},
		coefs: []int32{
			6, -5, 2, -2, 12, -9, 1, 0, 0, 1, 5, 6, 2, 3, 9, -10,
			-7, 5, 1, 2, -11, 16, 0, -1, -1, 0, -8, 7, -2, 1, 15, -13,
			0, 5, -3, 2, -6, -1, 4, -4, 1, 6, -2, 3, -5, 0, 5, -3,
			3, -5, 0, 5, -3, 2, -6, -1, 4, -4, 1, 6, -2, 3, -5, 0,
			6, -2, 3, -5, 0, 5, -3, 2, -6, -1, 4, -4, 1, 6, -2, 3,
			-4, 1, 6, -2, 3, -5, 0, 5, -3, 2, -6, -1, 4, -4, 1, 6,
			-1, 4, -4, 1, 6, -2, 3, -5, 0, 5, -3, 2, -6, -1, 4, -4,
			2, -6, -1, 4, -4, 1, 6, -2, 3, -5, 0, 5, -3, 2, -6, -1,
		},
	},
	{
		name:   "16-bit, large amplitudes",
		image:  "sample(x, y) = (32768 + 4099 (x - 3) + 2551 (y - 4)) mod 65536",
		header: "c0 00 be 83: 1, 1, fourteen zeros and a one, 0, 111110, length 10000011 = 131",
		body: []byte{
			0xc9, 0xaf, 0xdb, 0x9b, 0xe1, 0x47, 0xf5, 0xbe, 0xf7, 0x7d, 0xde, 0x6e,
			0x9f, 0xe4, 0x3d, 0xf6, 0x0d, 0xef, 0xd5, 0x07, 0x44, 0xb0, 0x20, 0x23,
			0xd2, 0x0b, 0x66, 0x22, 0xda, 0x0f, 0xff, 0x73, 0xe7, 0xe7, 0xfc, 0x69,
			0xf8, 0x31, 0x3f, 0x6f, 0x9f, 0xed, 0x53, 0xf5, 0xb1, 0x60, 0x2e, 0x98,
			0x83, 0xd1, 0xe0, 0x22, 0x8c, 0x0e, 0x86, 0xc2, 0x8e, 0x00, 0x47, 0x98,
			0x0b, 0x40, 0x07, 0x5b, 0x00, 0x5e, 0x30, 0xec, 0x13, 0x01, 0x28, 0x3f,
			0x2b, 0x00, 0xf8, 0x13, 0x04, 0xd8, 0x7f, 0x6e, 0x01, 0x20, 0xa0, 0xd4,
			0xe0, 0x47, 0xe4, 0x0b, 0x16, 0x44, 0x50, 0x1f, 0xe1, 0xad, 0x7d, 0x90,
			0x37, 0xf8, 0xe1, 0xbc, 0x99, 0x9f, 0xd4, 0x3b, 0xfb, 0x41, 0x7b, 0x23,
			0x7f, 0x02, 0xdf, 0xfd, 0x0f, 0x5e, 0xb9, 0xda, 0xa7, 0x1d, 0xd6, 0x7e,
			0x19, 0x62, 0xa4, 0xe6, 0x01, 0x00, 0xe8, 0x02, 0xaf, 0x33, 0x01,
		},
		coefs: []int32{
			-22501, -18402, -14303, -10204, -6105, -2006, 2093, 6192,
			-19950, -15851, -11752, -7653, -3554, 545, 4644, 8743,
			-17399, -13300, -9201, -5102, -1003, 3096, 7195, 11294,
			-14848, -10749, -6650, -2551, 1548, 5647, 9746, 13845,
			-12297, -8198, -4099, 0, 4099, 8198, 12297, 16396,
			-9746, -5647, -1548, 2551, 6650, 10749, 14848, 18947,
			-7195, -3096, 1003, 5102, 9201, 13300, 17399, 21498,
			-4644, -545, 3554, 7653, 11752, 15851, 19950, 24049,
		},
	},
	{
		// The sample 0 at (1,1) is the coefficient -32768, whose magnitude
		// 2^15 is one more than the fifteen bit-planes OpenJPH signals for a
		// 16-bit image without a decomposition can hold. OpenJPH does not
		// carry it: ojph_expand reads this codestream back with (1,1) =
		// 32768, coefficient 0, and every other sample unchanged. The values
		// below are therefore what ojph_expand returns, less 32768, which
		// differ from the image at that one sample. (The same happens to
		// sample 0 of an 8-bit image, coefficient -128.)
		name: "16-bit, extremes among small values",
		image: "sample(x, y) = 32768 + ((x + 2y) mod 3) - 1, then (0,0) = 65535 " +
			"and (1,1) = 0",
		header: "c0 00 b6 40: 1, 1, fourteen zeros and a one, 0, 110, length 11001 = 25",
		body: []byte{
			0xfc, 0x7f, 0x00, 0x80, 0x6a, 0x55, 0xaa, 0xaa, 0xea, 0x00, 0xd3, 0xac,
			0xce, 0xdf, 0x4e, 0x8a, 0xeb, 0x0e, 0x5f, 0x9d, 0xba, 0x80, 0xf3, 0x70,
			0x01,
		},
		coefs: []int32{
			32767, 0, 1, -1, 0, 1, -1, 0,
			1, 0, 0, 1, -1, 0, 1, -1,
			0, 1, -1, 0, 1, -1, 0, 1,
			-1, 0, 1, -1, 0, 1, -1, 0,
			1, -1, 0, 1, -1, 0, 1, -1,
			0, 1, -1, 0, 1, -1, 0, 1,
			-1, 0, 1, -1, 0, 1, -1, 0,
			1, -1, 0, 1, -1, 0, 1, -1,
		},
	},
}

func TestHTDecodeOpenJPHBlocks(t *testing.T) {
	const numBitPlanes = 2 // M_b + 1 - zero bit-planes; see above
	for _, b := range openjphBlocks {
		w := b.width
		if w == 0 {
			w = 8
		}
		got := NewHTDecoder(w, 8).Decode(b.body, numBitPlanes, BandLL)
		if len(got) != len(b.coefs) {
			t.Errorf("%s: %d coefficients, want %d", b.name, len(got), len(b.coefs))
			continue
		}
		wrong, first := 0, -1
		for i := range b.coefs {
			if got[i] != b.coefs[i] {
				if first < 0 {
					first = i
				}
				wrong++
			}
		}
		if wrong != 0 {
			t.Errorf("%s: %d of %d coefficients wrong; first at (%d,%d): got %d, want %d\n got  %v\n want %v",
				b.name, wrong, len(b.coefs), first%w, first/w, got[first], b.coefs[first], got, b.coefs)
		}

		// The 64-bit decoder reads the same block to the same values.
		got64 := NewHTDecoder(w, 8).Decode64(b.body, numBitPlanes, BandLL)
		if len(got64) != len(b.coefs) {
			t.Errorf("%s: Decode64 returned %d coefficients, want %d", b.name, len(got64), len(b.coefs))
			continue
		}
		for i := range b.coefs {
			if got64[i] != int64(b.coefs[i]) {
				t.Errorf("%s: Decode64 coefficient (%d,%d) = %d, want %d", b.name, i%w, i/w, got64[i], b.coefs[i])
				break
			}
		}
	}
}
