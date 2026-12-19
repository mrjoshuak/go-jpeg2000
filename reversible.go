package jpeg2000

import (
	"fmt"
	"math/bits"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/dwt"
)

// Magnitude bit-planes on the reversible (5/3) path.
//
// A reversible codestream has no step sizes, but its QCD marker still carries
// an exponent ε_b for every subband and a guard-bit count G, and the two fix
//
//	M_b = G + ε_b − 1                                               (E-2)
//
// the number of magnitude bit-planes subband b is allowed to occupy. A packet
// header says how many of those M_b planes a code-block leaves empty, and that
// is the only way the number it does use is carried. So M_b is a promise about
// the coefficients, and nothing in the format checks it: a block with more
// magnitude bits than M_b cannot be described, the count of empty planes goes
// negative and is written as zero, and every decoder then reads the block's
// planes one position too low.
//
// The exponents used to be precision + ⌊i/3⌋ over the index i of the subband in
// the marker, which is not what the standard gives: it is one short for the
// three detail bands of the coarsest level, right for the next level, and one
// too many for each level after that. With two guard bits that left the
// coarsest HL and LH bands exactly as many planes as a full-range signal
// nominally needs and none for what the lowpass filter adds on the way down,
// and nothing measured whether it was enough. A 16x16 image of 0 and 65535 at
// three resolutions came back with 181 of 256 samples wrong from this library
// and from OpenJPEG alike, with no error from either; the same image through
// the HT coder was refused by OpenJPEG and OpenJPH.
//
// Two things replace that. The exponents are the standard's, and the guard
// bits are whatever the coefficients actually need.

// reversibleExponent returns ε_b for one subband of a reversible codestream.
//
// With no quantization ε_b is the nominal dynamic range of the subband,
// R_b = R_I + log2(gain_b): the component's precision plus the gain ISO/IEC
// 15444-1 Table E.1 gives the band's orientation, 0 for LL, 1 for HL and LH and
// 2 for HH, whatever its decomposition level. OpenJPEG writes the same values:
// 16, 17, 17, 18, 17, 17, 18 for a 16-bit image at three resolutions.
//
// This is the only place the expression appears. generateQCD writes it and
// bandMb counts empty bit-planes against it, and the two must be the same
// number or the packet headers describe planes the marker does not.
func reversibleExponent(prec, res, detail int) int {
	return prec + codestream.BandGainLog2(res, detail)
}

// reversibleExponents returns ε_b for every subband, in QCD order.
func reversibleExponents(numRes, prec int) []int {
	out := make([]int, 0, 3*(numRes-1)+1)
	for res := 0; res < numRes; res++ {
		details := 1
		if res > 0 {
			details = 3
		}
		for detail := 0; detail < details; detail++ {
			out = append(out, reversibleExponent(prec, res, detail))
		}
	}
	return out
}

// minReversibleGuardBits is the guard-bit count a reversible codestream gets
// when its coefficients ask for no more. It is what OpenJPEG writes, and with
// the exponents above it covers the nominal range of every subband with one
// plane to spare.
const minReversibleGuardBits = 2

// maxGuardBits is the largest count the three-bit field in Sqcd holds
// (ISO/IEC 15444-1 Table A.28).
const maxGuardBits = 7

// reversibleGuardBits returns the smallest guard-bit count, no lower than
// minReversibleGuardBits, for which M_b = G + ε_b − 1 covers the largest
// coefficient of every subband.
//
// bandMax holds the largest magnitude in each subband and exps its exponent,
// both in QCD order and of the same length. It is an error for a subband to
// need more than seven guard bits can give: the alternative is the file this
// function exists to prevent, one that declares fewer bit-planes than it
// carries.
//
// What a magnitude needs is its own bit length, under either block coder. For
// the MQ coder that is the definition: one bit-plane per bit. For the HT coder
// it was measured, because the quantity that coder signals is not the
// magnitude but the bit length U_q of 2·|c| − 1, which is one more: with
// M_b = 7, OpenJPEG and OpenJPH both decode exactly a block whose largest
// magnitude is 127, where U_q is 8, and OpenJPH returns the wrong sample for
// 128. So both references hold U_q to M_b + 1, which is the magnitude to M_b.
func reversibleGuardBits(bandMax []uint64, exps []int) (int, error) {
	guard := minReversibleGuardBits
	for i, m := range bandMax {
		need := bits.Len64(m)
		g := need - exps[i] + 1
		if g > maxGuardBits {
			return 0, fmt.Errorf("jpeg2000: subband %d needs %d magnitude bit-planes, and QCD can declare at most %d for it (exponent %d, %d guard bits)",
				i, need, maxGuardBits+exps[i]-1, exps[i], maxGuardBits)
		}
		if g > guard {
			guard = g
		}
	}
	return guard, nil
}

// reversibleGuard returns the guard-bit count of a reversible codestream:
// what transformReversible measured, or the minimum for an encoder whose
// markers are being written without it having run.
func (e *encoder) reversibleGuard() int {
	if e.revGuardBits > 0 {
		return e.revGuardBits
	}
	return minReversibleGuardBits
}

// transformReversible applies the 5/3 transform to every tile-component and
// fixes the guard bits QCD has to carry for the result.
//
// It runs before any marker is written, for the reason transformIrreversible
// does: there is one QCD for the codestream, so the largest coefficient of each
// subband has to be known over every tile and component first. A tiled image
// used to be transformed tile by tile while it was being coded, after the
// header had gone out; its tiles are now transformed here, each at its own
// absolute origin, and kept in revTiles for encodeTileAt.
func (e *encoder) transformReversible(numLevels int) error {
	numRes := numLevels + 1
	bandMax := make([]uint64, 3*numLevels+1)

	// measure folds one tile-component's coefficients into bandMax. The walk
	// is at the tile-component's own coordinates: a tile away from the origin
	// has subbands of a different size from one of the same dimensions at it
	// (Equation B-15), and a coefficient counted against the wrong subband is
	// held to the wrong exponent.
	measure := func(coefs []int32, x0, y0, x1, y1 int) {
		stride := x1 - x0
		codestream.ForEachSubbandAt(x0, y0, x1, y1, numRes, func(sb codestream.SubbandRect) {
			m := bandMax[sb.Index]
			for y := 0; y < sb.H; y++ {
				row := (sb.Y0+y)*stride + sb.X0
				for _, v := range coefs[row : row+sb.W] {
					a := uint64(int64(v))
					if v < 0 {
						a = uint64(-int64(v))
					}
					if a > m {
						m = a
					}
				}
			}
			bandMax[sb.Index] = m
		})
	}

	if e.numTiles() <= 1 {
		for c := 0; c < e.numComponents; c++ {
			// The transform runs on the component's own plane, which a
			// subsampled component makes smaller than the image.
			w, h := e.planeDims(c)
			if e.maxPrecision() > 16 {
				dwt.DecomposeMultiLevel53_32bit(e.componentData[c], w, h, numLevels)
			} else {
				dwt.DecomposeMultiLevel53(e.componentData[c], w, h, numLevels)
			}
			measure(e.componentData[c], 0, 0, w, h)
		}
	} else {
		// The wavelet does not run across a tile boundary, and which
		// coefficients are lowpass depends on where the tile starts: the
		// subband a sample lands in depends on whether its coordinate is even,
		// and a tile does not generally start at an even coordinate once it
		// has been halved a few times.
		e.revTiles = make([][][]int32, e.numTiles())
		for idx := range e.revTiles {
			e.revTiles[idx] = make([][]int32, e.numComponents)
		}
		for c := 0; c < e.numComponents; c++ {
			pw, _ := e.planeDims(c)
			for idx := range e.revTiles {
				cx0, cy0, cx1, cy1 := e.tileComponentBounds(idx, c)
				tile, ok := cutTileComponent(e.componentData[c], pw, cx0, cy0, cx1, cy1)
				if !ok {
					return fmt.Errorf("tile %d: component %d is short of samples", idx, c)
				}
				dwt.DecomposeMultiLevel53Tile(tile, cx1-cx0, cy1-cy0, cx0, cy0, numLevels)
				measure(tile, cx0, cy0, cx1, cy1)
				e.revTiles[idx][c] = tile
			}
			// Every sample of this plane is in a tile now and nothing reads
			// the plane again, so it is not kept beside them.
			e.componentData[c] = nil
		}
	}

	guard, err := reversibleGuardBits(bandMax, reversibleExponents(numRes, e.maxPrecision()))
	if err != nil {
		return err
	}
	e.revGuardBits = guard
	return nil
}
