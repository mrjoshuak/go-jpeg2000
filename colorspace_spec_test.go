// Spec-based colorspace conversion tests
//
// These tests use reference values derived from the ISO/IEC 15444-1 specification
// and standard color science formulas to verify correctness.

package jpeg2000

import (
	"testing"
)

// TestSpecYCbCrToRGB tests YCbCr conversions against values of ITU-R BT.601-5's
// matrix and of sYCC's.
func TestSpecYCbCrToRGB(t *testing.T) {
	// Test vectors for 8-bit YCbCr to RGB conversion
	// The inverse of ITU-R BT.601-5's matrix (3.5.1, 3.5.2), at the full range
	// ISO/IEC 15444-2 Table M.25 gives YCbCr(2):
	//             R = Y + 1.402*(Cr-128)
	//             G = Y - 0.344136*(Cb-128) - 0.714136*(Cr-128)
	//             B = Y + 1.772*(Cb-128)
	//
	// sYCC is BT.601's matrix as IEC 61966-2-1 Amendment 1 gives it, Equation
	// F.3: R = Y + 1.4020*(Cr-128), G = Y - 0.3441*(Cb-128) - 0.7141*(Cr-128),
	// B = Y + 1.7720*(Cb-128).

	tests := []struct {
		name      string
		conv      colorConversion
		y, cb, cr int32 // Input YCbCr
		r, g, b   int32 // Expected RGB (approximate)
		tolerance int32
	}{
		// sYCC, IEC 61966-2-1 Amendment 1 Annex F: the forward of
		// Equations F.19 and F.20 for each 8-bit sRGB colour, and back
		// through F.15 to F.17.
		{"sYCC_gray", convertSYCCToRGB, 128, 128, 128, 128, 128, 128, 2},
		{"sYCC_black", convertSYCCToRGB, 0, 128, 128, 0, 0, 0, 2},
		{"sYCC_white", convertSYCCToRGB, 255, 128, 128, 255, 255, 255, 2},
		// Pure red: Y = round(0.2990*255) = 76, Cb = round(-0.1687*255 + 128)
		// = 85, Cr = round(0.5*255 + 128) limited to 255.
		{"sYCC_red", convertSYCCToRGB, 76, 85, 255, 255, 0, 0, 2},
		// Pure green: Y = round(0.5870*255) = 150, Cb = round(-0.3313*255 +
		// 128) = 44, Cr = round(-0.4187*255 + 128) = 21.
		{"sYCC_green", convertSYCCToRGB, 150, 44, 21, 0, 255, 0, 2},
		// Pure blue: Y = round(0.1140*255) = 29, Cb limited to 255, Cr =
		// round(-0.0813*255 + 128) = 107.
		{"sYCC_blue", convertSYCCToRGB, 29, 255, 107, 0, 0, 255, 2},

		// BT.601 - neutral gray
		{"BT601_gray", convertYCbCr601ToRGB, 128, 128, 128, 128, 128, 128, 2},
		// BT.601 - black
		{"BT601_black", convertYCbCr601ToRGB, 0, 128, 128, 0, 0, 0, 2},
		// BT.601 - white
		{"BT601_white", convertYCbCr601ToRGB, 255, 128, 128, 255, 255, 255, 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			componentData := [][]int32{{tt.y}, {tt.cb}, {tt.cr}}
			tt.conv(componentData, 8)

			r, g, b := componentData[0][0], componentData[1][0], componentData[2][0]

			if abs32(r-tt.r) > tt.tolerance {
				t.Errorf("R = %d, want %d (±%d)", r, tt.r, tt.tolerance)
			}
			if abs32(g-tt.g) > tt.tolerance {
				t.Errorf("G = %d, want %d (±%d)", g, tt.g, tt.tolerance)
			}
			if abs32(b-tt.b) > tt.tolerance {
				t.Errorf("B = %d, want %d (±%d)", b, tt.b, tt.tolerance)
			}
		})
	}
}

// TestSpecCMYToRGB tests CMY conversion against the standard formula.
func TestSpecCMYToRGB(t *testing.T) {
	// CMY to RGB: R = 255 - C, G = 255 - M, B = 255 - Y
	// This is the exact formula, no tolerance needed.

	tests := []struct {
		name    string
		c, m, y int32 // Input CMY
		r, g, b int32 // Expected RGB
	}{
		{"white", 0, 0, 0, 255, 255, 255},
		{"black", 255, 255, 255, 0, 0, 0},
		{"red", 0, 255, 255, 255, 0, 0},
		{"green", 255, 0, 255, 0, 255, 0},
		{"blue", 255, 255, 0, 0, 0, 255},
		{"cyan", 255, 0, 0, 0, 255, 255},
		{"magenta", 0, 255, 0, 255, 0, 255},
		{"yellow", 0, 0, 255, 255, 255, 0},
		{"gray", 128, 128, 128, 127, 127, 127},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			componentData := [][]int32{{tt.c}, {tt.m}, {tt.y}}
			convertCMYToRGB(componentData, 8)

			r, g, b := componentData[0][0], componentData[1][0], componentData[2][0]

			if r != tt.r {
				t.Errorf("R = %d, want %d", r, tt.r)
			}
			if g != tt.g {
				t.Errorf("G = %d, want %d", g, tt.g)
			}
			if b != tt.b {
				t.Errorf("B = %d, want %d", b, tt.b)
			}
		})
	}
}

// TestSpecExtendedColorspaces tests e-sRGB and e-sYCC extended gamut handling.
func TestSpecExtendedColorspaces(t *testing.T) {
	t.Run("eSRGB_neutral", func(t *testing.T) {
		// 10 bits, a depth PIMA 7667 defines e-sRGB at: 639 is half way
		// between its black, 384, and its white, 894, and the non-linear
		// value 0.5 is sRGB's 0.5, 511.5 at 10 bits.
		componentData := [][]int32{{639}, {639}, {639}}
		convertESRGBToRGB(componentData, 10)

		r, g, b := componentData[0][0], componentData[1][0], componentData[2][0]
		if abs32(r-512) > 1 || abs32(g-512) > 1 || abs32(b-512) > 1 {
			t.Errorf("Unexpected output: R=%d, G=%d, B=%d", r, g, b)
		}
	})

	t.Run("eYCC_neutral", func(t *testing.T) {
		// Neutral e-sYCC (Y=128, Cb=Cr=128) should give gray
		componentData := [][]int32{{128}, {128}, {128}}
		convertEYCCToRGB(componentData, 8)

		r, g, b := componentData[0][0], componentData[1][0], componentData[2][0]
		if abs32(r-128) > 5 || abs32(g-128) > 5 || abs32(b-128) > 5 {
			t.Errorf("Expected gray ~128, got R=%d, G=%d, B=%d", r, g, b)
		}
	})
}

// TestSpec16BitPrecision tests colorspace conversions at 16-bit precision.
func TestSpec16BitPrecision(t *testing.T) {
	// 16-bit versions of the same tests
	precision := 16
	halfVal := int32(32768) // 2^15
	maxVal := int32(65535)  // 2^16 - 1

	t.Run("sYCC_gray_16bit", func(t *testing.T) {
		componentData := [][]int32{{halfVal}, {halfVal}, {halfVal}}
		convertSYCCToRGB(componentData, precision)

		r, g, b := componentData[0][0], componentData[1][0], componentData[2][0]
		tolerance := int32(200)
		if abs32(r-halfVal) > tolerance || abs32(g-halfVal) > tolerance || abs32(b-halfVal) > tolerance {
			t.Errorf("Expected ~32768, got R=%d, G=%d, B=%d", r, g, b)
		}
	})

	t.Run("CMY_white_16bit", func(t *testing.T) {
		componentData := [][]int32{{0}, {0}, {0}}
		convertCMYToRGB(componentData, precision)

		r, g, b := componentData[0][0], componentData[1][0], componentData[2][0]
		if r != maxVal || g != maxVal || b != maxVal {
			t.Errorf("Expected 65535, got R=%d, G=%d, B=%d", r, g, b)
		}
	})
}

// TestSpecRoundTrip tests that colorspace conversions are mathematically consistent.
func TestSpecRoundTrip(t *testing.T) {
	// For CMY, the conversion is exact and reversible
	t.Run("CMY_roundtrip", func(t *testing.T) {
		for c := int32(0); c <= 255; c += 51 { // Test several values
			for m := int32(0); m <= 255; m += 51 {
				for y := int32(0); y <= 255; y += 51 {
					componentData := [][]int32{{c}, {m}, {y}}
					convertCMYToRGB(componentData, 8)

					r, g, b := componentData[0][0], componentData[1][0], componentData[2][0]

					// Reverse: CMY = 255 - RGB
					cBack := 255 - r
					mBack := 255 - g
					yBack := 255 - b

					if cBack != c || mBack != m || yBack != y {
						t.Errorf("CMY(%d,%d,%d) -> RGB(%d,%d,%d) -> CMY(%d,%d,%d)",
							c, m, y, r, g, b, cBack, mBack, yBack)
					}
				}
			}
		}
	})
}

func abs32(x int32) int32 {
	if x < 0 {
		return -x
	}
	return x
}
