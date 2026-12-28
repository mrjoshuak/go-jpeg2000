package jpeg2000

import "github.com/mrjoshuak/go-jpeg2000/internal/codestream"

// The walk of a tile's packets that packetWalk took the place of. It goes
// through the progressions of a tile, and every resolution of every component
// each one names, to find what is new in it, and keeps for every precinct how
// many of its layers it has visited. It comes to the packets from the other
// side, so the two are compared. It has no bound: it is for small headers.

// referenceWalk visits every packet of a tile, until visit returns false.
func referenceWalk(h *codestream.Header, tile int, visit func(layer, res, comp, prec int) bool) {
	x0, y0, x1, y1 := h.TileBounds(tile%int(h.NumTilesX), tile/int(h.NumTilesX))
	numRes, numComp := h.CodingStyle.NumResolutions(), len(h.ComponentInfo)
	pos := newPosInfo(x0, y0, x1, y1, numComp, numRes,
		func(c int) (int, int) { return subsampling(h, c) },
		func(r int) (int, int) { return precinctExps(h.CodingStyle, r) })
	numPrec := func(r, c int) int { return int(precinctCount(h, x0, y0, x1, y1, c, r)) }

	layers := h.CodingStyle.Layers()
	entries := h.ProgressionOrderChanges
	if len(entries) == 0 {
		entries = []codestream.ProgressionOrderChange{{ResolutionEnd: uint8(numRes), LayerEnd: uint16(layers), ProgressionOrder: h.CodingStyle.ProgressionOrder}}
	}
	done := map[precKey]int{} // layers of each precinct already visited
	stop := false
	for _, poc := range entries {
		rg := packetRange{
			layEnd:   min(int(poc.LayerEnd), layers),
			resStart: int(poc.ResolutionStart), resEnd: min(int(poc.ResolutionEnd), numRes),
			compStart: int(poc.ComponentStart), compEnd: min(int(poc.ComponentEnd), numComp),
		}
		if poc.ComponentEnd == 0 {
			rg.compEnd = numComp
		}
		referenceRange(codestream.ProgressionOrder(poc.ProgressionOrder), rg, numPrec, pos, func(layer, res, comp, prec int) bool {
			k := precKey{comp, res, prec}
			if layer < done[k] {
				return true
			}
			done[k] = layer + 1
			stop = !visit(layer, res, comp, prec)
			return !stop
		})
		if stop {
			return
		}
	}
}

// packetRange is the part of a tile one progression covers: layers below
// layEnd, resolutions from resStart up to but not including resEnd, and
// components likewise. A COD's progression covers the whole tile; a POC entry
// covers what it names (A.6.6).
type packetRange struct {
	layEnd             int
	resStart, resEnd   int
	compStart, compEnd int
}

// referenceRange visits the packets of one progression in its order.
func referenceRange(order codestream.ProgressionOrder, rg packetRange,
	numPrec func(res, comp int) int, pos *posInfo, visit func(layer, res, comp, prec int) bool) {

	// there is the resolutions that have a precinct, each with the components
	// that do, for the orders with the layer outside the component.
	type level struct {
		res   int
		comps []int
	}
	var there []level
	if order != codestream.RPCL && order != codestream.PCRL && order != codestream.CPRL {
		for r := rg.resStart; r < rg.resEnd; r++ {
			var comps []int
			for c := rg.compStart; c < rg.compEnd; c++ {
				if numPrec(r, c) > 0 {
					comps = append(comps, c)
				}
			}
			if len(comps) > 0 {
				there = append(there, level{r, comps})
			}
		}
		if len(there) == 0 {
			return
		}
	}

	// visitAll runs the precinct dimension for one (layer, res, comp) triple.
	// A packet exists per precinct, so this is where a multi-precinct
	// codestream stops being one packet per resolution.
	visitAll := func(l, r, c int) bool {
		for p := 0; p < numPrec(r, c); p++ {
			if !visit(l, r, c, p) {
				return false
			}
		}
		return true
	}
	// layers runs the layer dimension for one precinct the position loops
	// have come to, which is innermost in all three of their orders.
	layers := func(r, c, p int) bool {
		if p >= numPrec(r, c) {
			return true
		}
		for l := 0; l < rg.layEnd; l++ {
			if !visit(l, r, c, p) {
				return false
			}
		}
		return true
	}

	switch order {
	case codestream.RLCP:
		for _, at := range there {
			for l := 0; l < rg.layEnd; l++ {
				for _, c := range at.comps {
					if !visitAll(l, at.res, c) {
						return
					}
				}
			}
		}
	case codestream.RPCL:
		for r := rg.resStart; r < rg.resEnd; r++ {
			one := rg
			one.resStart, one.resEnd = r, r+1
			if !eachStartIn(pos, one, layers) {
				return
			}
		}
	case codestream.CPRL:
		for c := rg.compStart; c < rg.compEnd; c++ {
			one := rg
			one.compStart, one.compEnd = c, c+1
			if !eachStartIn(pos, one, layers) {
				return
			}
		}
	case codestream.PCRL:
		eachStartIn(pos, rg, layers)
	default: // LRCP
		for l := 0; l < rg.layEnd; l++ {
			for _, at := range there {
				for _, c := range at.comps {
					if !visitAll(l, at.res, c) {
						return
					}
				}
			}
		}
	}
}

// eachStartIn is posInfo.eachStartOf for the resolutions and components of a
// range.
func eachStartIn(pi *posInfo, rg packetRange, visit func(res, comp, prec int) bool) bool {
	var of []compRes
	for c := max(rg.compStart, 0); c < rg.compEnd && c < len(pi.dx); c++ {
		for r := max(rg.resStart, 0); r < rg.resEnd && r < len(pi.ppx); r++ {
			if pi.pw(r, c) > 0 {
				of = append(of, compRes{c, r})
			}
		}
	}
	return pi.eachStartOf(of, visit)
}
