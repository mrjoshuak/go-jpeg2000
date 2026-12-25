package jpeg2000

import (
	"testing"
)

func TestGetColorConversion(t *testing.T) {
	tests := []struct {
		cs      ColorSpace
		hasConv bool
		name    string
	}{
		{ColorSpaceUnknown, false, "Unknown"},
		{ColorSpaceUnspecified, false, "Unspecified"},
		{ColorSpaceSRGB, false, "sRGB"},
		{ColorSpaceGray, false, "Gray"},
		{ColorSpaceBilevel, false, "Bilevel"},
		{ColorSpaceSYCC, true, "sYCC"},
		{ColorSpaceYCbCr2, true, "YCbCr2"},
		{ColorSpaceYCbCr3, true, "YCbCr3"},
		{ColorSpacePhotoYCC, false, "PhotoYCC"},
		{ColorSpaceCMY, true, "CMY"},
		{ColorSpaceCMYK, false, "CMYK"},
		{ColorSpaceYCCK, false, "YCCK"},
		{ColorSpaceCIELab, false, "CIELab"},
		{ColorSpaceCIEJab, false, "CIEJab"},
		{ColorSpaceESRGB, true, "eSRGB"},
		{ColorSpaceROMMRGB, false, "ROMMRGB"},
		{ColorSpaceYPbPr60, true, "YPbPr60"},
		{ColorSpaceYPbPr50, true, "YPbPr50"},
		{ColorSpaceEYCC, true, "EYCC"},
		{ColorSpaceYCbCr1, false, "YCbCr1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conv := getColorConversion(tt.cs)
			if tt.hasConv && conv == nil {
				t.Errorf("getColorConversion(%v) = nil, want non-nil", tt.cs)
			}
			if !tt.hasConv && conv != nil {
				t.Errorf("getColorConversion(%v) = non-nil, want nil", tt.cs)
			}
		})
	}
}

func TestConvertSYCCToRGB(t *testing.T) {
	// Test sYCC to RGB conversion with known values
	// sYCC: Y=128, Cb=128, Cr=128 should be neutral gray R=G=B=128 (approximately)
	precision := 8
	componentData := [][]int32{
		{128}, // Y
		{128}, // Cb (centered)
		{128}, // Cr (centered)
	}

	convertSYCCToRGB(componentData, precision)

	// After conversion, should be approximately gray
	// Allow some tolerance due to rounding
	if diff := abs(componentData[0][0] - 128); diff > 2 {
		t.Errorf("R = %d, want ~128", componentData[0][0])
	}
	if diff := abs(componentData[1][0] - 128); diff > 2 {
		t.Errorf("G = %d, want ~128", componentData[1][0])
	}
	if diff := abs(componentData[2][0] - 128); diff > 2 {
		t.Errorf("B = %d, want ~128", componentData[2][0])
	}
}

func TestConvertYCbCr601ToRGB(t *testing.T) {
	// BT.601 YCbCr with neutral gray
	precision := 8
	componentData := [][]int32{
		{128}, // Y
		{128}, // Cb (centered)
		{128}, // Cr (centered)
	}

	convertYCbCr601ToRGB(componentData, precision)

	// Should be approximately gray
	if diff := abs(componentData[0][0] - 128); diff > 2 {
		t.Errorf("R = %d, want ~128", componentData[0][0])
	}
}

func TestConvertCMYToRGB(t *testing.T) {
	precision := 8
	maxVal := int32(255)

	// Test: C=0, M=0, Y=0 should give R=255, G=255, B=255 (white)
	componentData := [][]int32{
		{0}, // C
		{0}, // M
		{0}, // Y
	}

	convertCMYToRGB(componentData, precision)

	if componentData[0][0] != maxVal {
		t.Errorf("R = %d, want %d", componentData[0][0], maxVal)
	}
	if componentData[1][0] != maxVal {
		t.Errorf("G = %d, want %d", componentData[1][0], maxVal)
	}
	if componentData[2][0] != maxVal {
		t.Errorf("B = %d, want %d", componentData[2][0], maxVal)
	}

	// Test: C=255, M=255, Y=255 should give R=0, G=0, B=0 (black)
	componentData = [][]int32{
		{255}, // C
		{255}, // M
		{255}, // Y
	}

	convertCMYToRGB(componentData, precision)

	if componentData[0][0] != 0 {
		t.Errorf("R = %d, want 0", componentData[0][0])
	}
	if componentData[1][0] != 0 {
		t.Errorf("G = %d, want 0", componentData[1][0])
	}
	if componentData[2][0] != 0 {
		t.Errorf("B = %d, want 0", componentData[2][0])
	}
}

func TestConvertESRGBToRGB(t *testing.T) {
	// e-sRGB is defined at 10, 12 and 16 bits (PIMA 7667 clause 4.1).
	precision := 10

	// Mid-range e-sRGB should give approximately mid-range sRGB
	componentData := [][]int32{
		{639},
		{639},
		{639},
	}

	convertESRGBToRGB(componentData, precision)

	// Should be clamped and converted to valid sRGB
	if componentData[0][0] < 0 || componentData[0][0] > 1023 {
		t.Errorf("R = %d, want 0-1023", componentData[0][0])
	}
}

func TestConvertEYCCToRGB(t *testing.T) {
	precision := 8

	// Extended YCC with neutral values
	componentData := [][]int32{
		{128},
		{128},
		{128},
	}

	convertEYCCToRGB(componentData, precision)

	if diff := abs(componentData[0][0] - 128); diff > 2 {
		t.Errorf("R = %d, want ~128", componentData[0][0])
	}
}

func TestColorConversionEdgeCases(t *testing.T) {
	t.Run("empty_data", func(t *testing.T) {
		componentData := [][]int32{}
		convertSYCCToRGB(componentData, 8)
		convertCMYToRGB(componentData, 8)
		if len(componentData) != 0 {
			t.Error("empty data should remain empty")
		}
	})

	t.Run("insufficient_components", func(t *testing.T) {
		componentData := [][]int32{{128}, {128}} // Only 2 components
		convertSYCCToRGB(componentData, 8)
		if componentData[0][0] != 128 || componentData[1][0] != 128 {
			t.Error("insufficient components: data should be unchanged")
		}
		convertCMYToRGB(componentData, 8)
		if componentData[0][0] != 128 || componentData[1][0] != 128 {
			t.Error("insufficient components: data should be unchanged")
		}
	})

	t.Run("16bit_precision", func(t *testing.T) {
		// sYCC neutral at 16-bit: Y=32768, Cb=32768, Cr=32768
		// Neutral gray should produce R≈G≈B≈32768
		componentData := [][]int32{
			{32768},
			{32768},
			{32768},
		}
		convertSYCCToRGB(componentData, 16)
		r, g, b := componentData[0][0], componentData[1][0], componentData[2][0]
		if abs(r-32768) > 100 {
			t.Errorf("R = %d, want ~32768", r)
		}
		if abs(g-32768) > 100 {
			t.Errorf("G = %d, want ~32768", g)
		}
		if abs(b-32768) > 100 {
			t.Errorf("B = %d, want ~32768", b)
		}
	})
}

func TestClampToInt32(t *testing.T) {
	tests := []struct {
		v, min, max float64
		want        int32
	}{
		{50.0, 0, 255, 50},
		{-10.0, 0, 255, 0},
		{300.0, 0, 255, 255},
		{127.5, 0, 255, 128}, // Tests rounding
	}

	for _, tt := range tests {
		got := clampToInt32(tt.v, tt.min, tt.max)
		if got != tt.want {
			t.Errorf("clampToInt32(%v, %v, %v) = %d, want %d",
				tt.v, tt.min, tt.max, got, tt.want)
		}
	}
}

func TestColorConversionInsufficientComponents(t *testing.T) {
	precision := 8

	tests := []struct {
		name string
		conv colorConversion
		need int
	}{
		{"BT.601 video", convertBT601VideoToRGB, 3},
		{"BT.709 video", convertBT709VideoToRGB, 3},
	}

	for _, tt := range tests {
		t.Run(tt.name+"_empty", func(t *testing.T) {
			componentData := [][]int32{}
			tt.conv(componentData, precision)
			if len(componentData) != 0 {
				t.Error("empty data should remain empty after guard return")
			}
		})

		t.Run(tt.name+"_insufficient", func(t *testing.T) {
			componentData := make([][]int32, tt.need-1)
			for i := range componentData {
				componentData[i] = []int32{128}
			}
			tt.conv(componentData, precision)
			// Data should be unchanged when guard triggers early return
			for i, comp := range componentData {
				if comp[0] != 128 {
					t.Errorf("component %d changed from 128 to %d; should be unchanged", i, comp[0])
				}
			}
		})
	}
}

func abs(x int32) int32 {
	if x < 0 {
		return -x
	}
	return x
}
