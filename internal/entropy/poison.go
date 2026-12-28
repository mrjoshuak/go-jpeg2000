package entropy

// Pool poisoning.
//
// HTDecoder.DecodePlaced, T1.Encode and T1.TruncationPoints return views of the
// object's own buffers, and the object comes from a sync.Pool. A caller that
// reads such a view after the Put is reading a buffer the next borrower may
// already be writing. Sequentially nothing takes the object in between, so the
// read returns the right values and every single-goroutine test passes; under
// load it returns another code-block's coefficients, rarely.
//
// With poolPoison set, Put overwrites every buffer first. A read after Put
// then returns the sentinel on every run, in one goroutine, and a decode that
// did it produces an image no comparison can mistake for the right one. The
// same overwrite catches the opposite mistake — a borrower that relies on what
// the previous one left behind — because what it finds is the sentinel.

const (
	poisonCoeff   int32 = -0x5A5A5A5B
	poisonCoeff64 int64 = -0x5A5A5A5A5A5A5A5B
	poisonByte    byte  = 0xA5
)

func poisonSlice[T any](s []T, v T) {
	s = s[:cap(s)]
	for i := range s {
		s[i] = v
	}
}

func (d *HTDecoder) poison() {
	poisonSlice(d.data, poisonCoeff)
	poisonSlice(d.data64, poisonCoeff64)
	poisonSlice(d.sigma1, poisonByte)
	poisonSlice(d.sigma2, poisonByte)
	poisonSlice(d.lineState, poisonByte)
	// The bitstream readers hold the caller's segment; drop it.
	d.mel, d.vlc, d.magSgn, d.mrp, d.spp = melState{}, revBitstream{}, frwdBitstream{}, revBitstream{}, frwdBitstream{}
}

func (e *HTEncoder) poison() {
	poisonSlice(e.data, poisonCoeff)
	poisonSlice(e.sigma1, poisonByte)
	poisonSlice(e.sigma2, poisonByte)
}

func (t *T1) poison() {
	poisonSlice(t.data, poisonCoeff)
	poisonSlice(t.flags, T1Flags(poisonByte))
	poisonSlice(t.mqBuf, poisonByte)
	poisonSlice(t.truncPoints, -1)
	t.truncPoints = nil
	t.mqDec = nil
}
