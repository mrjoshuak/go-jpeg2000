package entropy

import (
	"encoding/hex"
	"testing"
)

// A code-block's coding passes, and a decode that stops part of the way
// through them.
//
// The expected values in this file come from ISO/IEC 15444-1: D.3 for which
// pass codes which bit-plane, D.3.1 to D.3.4 for which coefficients each kind
// of pass codes, and E.1.1.2 for where a coefficient with undecoded bit-planes
// is reconstructed. The bytes decoded are a code-block OpenJPEG wrote
// (t1_openjpeg_test.go). This library's encoder is not involved.

// TestPassScheduleAnnexD writes out D.3 for a code-block of three bit-planes
// and checks PassAt against it, then checks every bit-plane count against the
// rule the table is an instance of.
func TestPassScheduleAnnexD(t *testing.T) {
	// Three bit-planes: plane 2 is the most significant. It has a cleanup
	// pass alone; each plane below has all three, in this order.
	table := []struct{ plane, kind int }{
		{2, PassCleanup},
		{1, PassSignificance},
		{1, PassRefinement},
		{1, PassCleanup},
		{0, PassSignificance},
		{0, PassRefinement},
		{0, PassCleanup},
	}
	if got := NumPasses(3); got != len(table) {
		t.Errorf("NumPasses(3) = %d, want %d", got, len(table))
	}
	for p, want := range table {
		plane, kind := PassAt(3, p)
		if plane != want.plane || kind != want.kind {
			t.Errorf("pass %d of 3 bit-planes: plane %d kind %d, want plane %d kind %d",
				p, plane, kind, want.plane, want.kind)
		}
	}

	// One bit-plane is one cleanup pass, and no bit-planes is no pass.
	if plane, kind := PassAt(1, 0); plane != 0 || kind != PassCleanup || NumPasses(1) != 1 {
		t.Errorf("one bit-plane: %d passes, the first plane %d kind %d; want 1 pass, plane 0, cleanup",
			NumPasses(1), plane, kind)
	}
	if NumPasses(0) != 0 || NumPasses(-3) != 0 {
		t.Errorf("NumPasses(0) = %d and NumPasses(-3) = %d, want 0", NumPasses(0), NumPasses(-3))
	}

	// The rule: walk the planes from the most significant down, giving the
	// first a cleanup pass and each of the others significance propagation,
	// magnitude refinement and cleanup.
	for n := 1; n <= 31; n++ {
		p := 0
		for plane := n - 1; plane >= 0; plane-- {
			kinds := []int{PassSignificance, PassRefinement, PassCleanup}
			if plane == n-1 {
				kinds = []int{PassCleanup}
			}
			for _, kind := range kinds {
				gp, gk := PassAt(n, p)
				if gp != plane || gk != kind {
					t.Fatalf("pass %d of %d bit-planes: plane %d kind %d, want plane %d kind %d",
						p, n, gp, gk, plane, kind)
				}
				p++
			}
		}
		if NumPasses(n) != p {
			t.Errorf("NumPasses(%d) = %d, want %d", n, NumPasses(n), p)
		}
	}
}

// reconstructed returns where E.1.1.2 puts a coefficient of magnitude m whose
// bit-planes from plane on up have been decoded and whose lower ones have not:
// zero if nothing decoded is set, and otherwise the decoded bits plus half the
// weight of the last decoded plane, which is the midpoint of the interval the
// missing planes leave. With every plane decoded there is no interval, and the
// half step that remains is the dequantizer's to add, not the block decoder's.
// partial reports whether a midpoint was added.
func reconstructed(m int32, plane int) (v int32, partial bool) {
	known := m >> uint(plane) << uint(plane)
	if known == 0 {
		return 0, false
	}
	if plane == 0 {
		return known, false
	}
	return known | 1<<uint(plane-1), true
}

// TestT1DecodePassesStopsAtEveryPass decodes the first k coding passes of a
// code-block OpenJPEG wrote, for every k, and checks each coefficient against
// what those passes can have told the decoder about it.
//
// The block is the 8x8 one of TestT1DecodeOpenJPEGBlock: seven bit-planes in
// nineteen passes, whose coefficients are known because the codestream has no
// wavelet and no quantization.
//
// After the cleanup pass of plane p every coefficient has been coded in plane
// p (D.3.4 codes whatever the other two passes left), so every coefficient is
// known down to plane p. After the significance propagation pass of plane p a
// coefficient that was already significant has not been touched, and is known
// down to plane p+1; one that was not is either still zero or was found
// significant in this pass (D.3.1), which needs its bit in plane p to be its
// highest. After the magnitude refinement pass of plane p every coefficient
// that was significant before the plane began has had its bit in plane p
// decoded (D.3.3), and the rest are as the significance pass left them.
func TestT1DecodePassesStopsAtEveryPass(t *testing.T) {
	data, err := hex.DecodeString(openjpegMQBlockHex)
	if err != nil {
		t.Fatalf("bad fixture: %v", err)
	}
	truth := tinyPGMCoefficients()
	const n = openjpegMQBlockNumBPS
	total := 3*n - 2

	// The passes in order, written from D.3 and not taken from PassAt.
	type pass struct{ plane, kind int }
	var passes []pass
	for plane := n - 1; plane >= 0; plane-- {
		if plane < n-1 {
			passes = append(passes, pass{plane, PassSignificance}, pass{plane, PassRefinement})
		}
		passes = append(passes, pass{plane, PassCleanup})
	}
	if len(passes) != total {
		t.Fatalf("%d passes listed for %d bit-planes, want %d", len(passes), n, total)
	}

	for k := 0; k <= total+3; k++ {
		got, truncated := NewT1(8, 8).DecodePasses(data, n, k, BandLL)
		if len(got) != len(truth) {
			t.Fatalf("%d passes: %d coefficients decoded, want %d", k, len(got), len(truth))
		}
		if k == 0 {
			for i, v := range got {
				if v != 0 {
					t.Errorf("no passes: coefficient %d is %d, want 0", i, v)
				}
			}
			if truncated != nil {
				t.Error("no passes: coefficients are marked truncated, and none is nonzero")
			}
			continue
		}
		last := passes[min(k, total)-1]
		bad := 0
		for i, c := range truth {
			m, neg := c, false
			if m < 0 {
				m, neg = -m, true
			}
			wasSignificant := m>>uint(last.plane+1) != 0

			// The values this coefficient may hold, and for each whether it
			// is short of its last bit-plane.
			type state struct {
				v       int32
				partial bool
			}
			var allowed []state
			add := func(plane int) {
				v, partial := reconstructed(m, plane)
				allowed = append(allowed, state{v, partial})
			}
			switch {
			case last.kind == PassCleanup:
				add(last.plane)
			case last.kind == PassSignificance && wasSignificant:
				add(last.plane + 1)
			case last.kind == PassRefinement && wasSignificant:
				add(last.plane)
			default:
				// Not significant when the plane began: still zero, or found
				// significant by the significance propagation pass.
				allowed = append(allowed, state{0, false})
				if m>>uint(last.plane) != 0 {
					add(last.plane)
				}
			}

			gv := got[i]
			if gv != 0 && (gv < 0) != neg {
				if bad++; bad <= 8 {
					t.Errorf("%d passes: coefficient %d is %d, with the wrong sign for %d", k, i, gv, c)
				}
				continue
			}
			if gv < 0 {
				gv = -gv
			}
			gotPartial := truncated != nil && truncated[i]
			ok := false
			for _, s := range allowed {
				ok = ok || (s.v == gv && s.partial == gotPartial)
			}
			if !ok {
				if bad++; bad <= 8 {
					t.Errorf("%d passes, ending on kind %d of plane %d: coefficient %d (true value %d) decoded as magnitude %d, truncated %v; allowed %v",
						k, last.kind, last.plane, i, c, gv, gotPartial, allowed)
				}
			}
		}
		if bad > 8 {
			t.Errorf("%d passes: %d coefficients wrong in all", k, bad)
		}
		if k >= total && truncated != nil {
			t.Errorf("%d passes: every pass was decoded, and coefficients are still marked truncated", k)
		}
	}
}

// TestT1DecodeIsDecodePassesInFull pins Decode to the full pass count, which
// is what every caller that has no pass count to give relies on.
func TestT1DecodeIsDecodePassesInFull(t *testing.T) {
	data, err := hex.DecodeString(openjpegMQBlockHex)
	if err != nil {
		t.Fatalf("bad fixture: %v", err)
	}
	want := tinyPGMCoefficients()
	whole := NewT1(8, 8).Decode(data, openjpegMQBlockNumBPS, BandLL)
	counted, truncated := NewT1(8, 8).DecodePasses(data, openjpegMQBlockNumBPS,
		NumPasses(openjpegMQBlockNumBPS), BandLL)
	for i := range want {
		if whole[i] != want[i] || counted[i] != want[i] {
			t.Fatalf("coefficient %d: Decode gives %d and DecodePasses in full gives %d, want %d",
				i, whole[i], counted[i], want[i])
		}
	}
	if truncated != nil {
		t.Error("DecodePasses in full marks coefficients truncated")
	}
}
