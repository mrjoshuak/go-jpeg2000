package entropy

// mqEstimate is what the MQ coder's output buffer allowed a code-block until
// December 2026: two bytes a coefficient and never less than 16384.
//
// It is an estimate of ordinary blocks and not a bound. EncodeFast5 allocated
// it and never grew it, so a block that coded to more ran off the end of the
// buffer and the encoder panicked: 4096 coefficients of noise in 30
// bit-planes code to about 16600 bytes, and a block built to be expensive
// passes 16384 in 24 planes (TestEncodeBlockPastTheEstimate,
// TestEncodeAdversarialBlock). OpenJPEG sizes the same buffer at four bytes a
// coefficient plus a constant its comments record raising eight times, and
// asks there whether a bound exists (opj_tcd_code_block_enc_allocate_data).
//
// The buffer now starts at this much and the room one bit-plane needs, and
// grows; see mqPlaneRoom. A block that codes to no more than the estimate
// never grows it.
func mqEstimate(width, height int) int {
	n := width*height*2 + 1024
	if n < 16384 {
		n = 16384
	}
	return n
}

// mqPlaneRoom is how many bytes the buffer must have, counting from the last
// one written, before a bit-plane starts, for the three coding passes of that
// bit-plane and the flush after them to be unable to run past the end.
// The encoder checks it once a bit-plane and grows the buffer when it does
// not hold. So the buffer is sized by growth, and not by a bound on the whole
// block. The check is outside the loops that do the coding; inside them
// nothing stands between the coder and the end of the buffer but this bound
// and, if it were wrong, Go's own bounds check and its panic.
//
// The bound on one bit-plane is proved, and loose:
//
//   - A bit-plane codes each coefficient in one of its three passes and no
//     more (ISO/IEC 15444-1 D.3): significance propagation marks what it
//     codes, and the other two skip what is marked. That is at most two
//     decisions for a coefficient, its bit and a sign, so eight for a column
//     of four rows of a stripe; and ten when the cleanup pass takes the
//     column in run-length mode, which codes the run-length decision, two
//     position bits and a sign, then a bit and a sign for each of the three
//     rows below (D.3.4).
//   - A decision shifts the interval register at most 15 places: the least
//     the register can hold after one is Qe = 0x0001 (Table C.2).
//     TestMQDecisionShiftsAtMostFifteen tries every state and register.
//   - A byte leaves the coder once for every 7 or 8 shifts (C.2.7), so the
//     150 shifts of a column put out at most 150/7 bytes, and a bit-plane of
//     n such columns at most (150*n+6)/7.
//   - The flush writes two more (C.2.9), and the index of the last byte has
//     to be less than the length, which is the third.
//
// A proved bound on the whole block follows the same way and is no use for
// sizing anything. A coefficient takes one decision in each bit-plane and one
// for its sign, and a column of four takes two more the one time run-length
// mode ends in it; at 15/7 bytes a decision that is 285 KB for 4096
// coefficients in 31 planes. The most expensive such block the tests know how
// to build codes to 21.7 KB, at 1.33 bits a decision, and noise to 17.1 KB.
func mqPlaneRoom(width, height int) int {
	columns := width * ((height + 3) / 4)
	return (150*columns+6)/7 + 3
}

// growMQ replaces t.mqBuf with a buffer that holds what has been written, the
// first t.mqBp+1 bytes, and has at least room bytes from index t.mqBp on and
// at least twice the length.
func (t *T1) growMQ(room int) {
	n := 2 * len(t.mqBuf)
	if n < t.mqBp+room {
		n = t.mqBp + room
	}
	grown := make([]byte, n)
	copy(grown, t.mqBuf[:t.mqBp+1])
	t.mqBuf = grown
}

// EncodeFast5 encodes the code-block: the three coding passes of each
// bit-plane, then the flush. It is the only Part 1 block encoder.
//
// The passes are in encodePlanes, which codes bit-planes for as long as the
// output buffer has room for a whole one and never replaces the buffer. This
// function grows it between bit-planes; see mqPlaneRoom.
func (t *T1) EncodeFast5(bandType int) []byte {
	t.bandType = bandType

	// Find number of bit-planes
	maxVal := int32(0)
	for _, v := range t.data {
		if v > maxVal {
			maxVal = v
		}
	}
	if maxVal == 0 {
		t.truncPoints = nil
		return nil
	}
	numBPS := 0
	for maxVal > 0 {
		numBPS++
		maxVal >>= 1
	}
	t.numBPS = numBPS
	t.truncPoints = make([]int, numBPS)

	// The output buffer starts with room for the estimate and one bit-plane
	// past it, so a block inside the estimate never grows it.
	mqRoom := mqPlaneRoom(t.width, t.height)
	if startSize := mqEstimate(t.width, t.height) + mqRoom; cap(t.mqBuf) >= startSize {
		t.mqBuf = t.mqBuf[:cap(t.mqBuf)]
	} else {
		t.mqBuf = make([]byte, startSize)
	}
	t.mqBuf[0] = 0
	t.mqBp = 0
	t.mqA = 0x8000
	t.mqC = 0
	t.mqCT = 12
	resetContexts(&t.mqContexts)

	for bp := numBPS - 1; bp >= 0; {
		if len(t.mqBuf)-t.mqBp < mqRoom {
			t.growMQ(mqRoom)
		}
		bp = t.encodePlanes(bp, mqRoom)
	}

	// Flush MQ encoder. The room checked before the last bit-plane covers
	// the two bytes this writes.
	mqBuf := t.mqBuf
	mqBp := t.mqBp
	mqC := t.mqC
	mqCT := t.mqCT
	tempC := mqC + t.mqA
	mqC |= 0xFFFF
	if mqC >= tempC {
		mqC -= 0x8000
	}

	mqC <<= mqCT
	mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
	mqC <<= mqCT
	mqBp, _, _ = mqByteOutLocal(mqBuf, mqBp, mqC)

	endPos := mqBp + 1
	if endPos > 0 && mqBuf[endPos-1] == 0xFF {
		endPos--
	}

	if endPos > 1 {
		result := mqBuf[1:endPos]
		if len(t.truncPoints) > 0 {
			t.truncPoints[len(t.truncPoints)-1] = len(result)
		}
		return result
	}
	t.truncPoints = nil
	return nil
}

// encodePlanes codes bit-planes of the code-block from bp downward, with the
// MQ coder written out inline and its state held in locals, and returns the
// bit-plane it stopped before: -1 when it has coded the last, or the first
// one it found the buffer without mqRoom bytes for. The coder's state is read
// from t and left there, so a second call carries on where the first stopped.
//
// The buffer is fixed for the length of a call, and the growth is in the
// caller, so that nothing in these loops depends on a slice that can change:
// they are the loops as they were with a fixed buffer, and one comparison
// for each bit-plane. BenchmarkBlockEncode, averaged over six link layouts of
// each on an Apple M3 Max, put this 0.7% slower than the fixed buffer in each
// of two runs. Growing the buffer inside the bit-plane loop measured 0.4% to
// 1.6% slower in three, and on a sparse 64x64 block 2% to 4% slower in each
// of four, where this was between 2% slower and no different. Two layouts of
// one source differ by 1% to 12%, so none of that is far from noise.
//
// The loops index the flag and coefficient slices like any other Go code.
// Until December 2026 they read and wrote them through unsafe.Pointer; the
// same loops with bounds checks measured within 2.4% of that on amd64 and
// faster on arm64, so the checks stay.
func (t *T1) encodePlanes(bp, mqRoom int) int {
	numBPS := t.numBPS
	width := t.width
	height := t.height
	stride := width + 2
	bandOffset := t.bandType * 256

	// Pre-compute constant offsets
	offsetN := -stride
	offsetS := stride
	offsetNW := -stride - 1
	offsetNE := -stride + 1
	offsetSW := stride - 1
	offsetSE := stride + 1

	// The MQ state as locals
	mqA := t.mqA
	mqC := t.mqC
	mqCT := t.mqCT
	mqBp := t.mqBp
	mqBuf := t.mqBuf
	mqContexts := t.mqContexts

	flags := t.flags
	data := t.data

	// Encode each bit-plane
	for ; bp >= 0; bp-- {
		// A bit-plane writes at most mqRoom bytes; see mqPlaneRoom.
		if len(mqBuf)-mqBp < mqRoom {
			break
		}
		bit := int32(1) << bp

		// ============ SIGNIFICANCE PROPAGATION PASS ============
		for y0 := 0; y0 < height; y0 += 4 {
			for x := 0; x < width; x++ {
				for y := y0; y < y0+4 && y < height; y++ {
					rowStart := (y + 1) * stride
					dataRowStart := y * width
					isFirstRow := y == 0
					isLastRow := y == height-1

					// Index of the start of the row (x=0 is at rowStart+1)
					fRow := rowStart + 1
					dRow := dataRowStart

					fi := fRow + x
					f := flags[fi]

					if f&T1Sig != 0 {
						continue
					}

					// Quick check using cardinal neighbor flags
					cardinalSigs := f & (T1SigN | T1SigS | T1SigE | T1SigW)

					var fW, fE, fN, fS, fNW, fNE, fSW, fSE T1Flags
					if cardinalSigs == 0 {
						// No cardinal neighbors significant - only check diagonals
						fNW = flags[fi+offsetNW]
						fNE = flags[fi+offsetNE]
						fSW = flags[fi+offsetSW]
						fSE = flags[fi+offsetSE]
						if (fNW|fNE|fSW|fSE)&T1Sig == 0 {
							continue
						}
					} else {
						fW = flags[fi-1]
						fE = flags[fi+1]
						fN = flags[fi+offsetN]
						fS = flags[fi+offsetS]
						fNW = flags[fi+offsetNW]
						fNE = flags[fi+offsetNE]
						fSW = flags[fi+offsetSW]
						fSE = flags[fi+offsetSE]
					}

					coeff := data[dRow+x]
					sig := int(coeff>>bp) & 1

					// Build ZC context
					packed := uint8(fW&T1Sig) |
						(uint8(fE&T1Sig) << 1) |
						(uint8(fN&T1Sig) << 2) |
						(uint8(fS&T1Sig) << 3) |
						(uint8(fNW&T1Sig) << 4) |
						(uint8(fNE&T1Sig) << 5) |
						(uint8(fSW&T1Sig) << 6) |
						(uint8(fSE&T1Sig) << 7)
					ctx := int(lutZCCtx[bandOffset+int(packed)])

					// INLINE MQ ENCODE
					stateIdx := mqContexts[ctx]
					qe := mqQe[stateIdx]
					mps := stateIdx & 1
					mqA -= qe

					if uint8(sig) == mps {
						if (mqA & 0x8000) == 0 {
							if mqA < qe {
								mqA = qe
							} else {
								mqC += qe
							}
							mqContexts[ctx] = mqNMPS[stateIdx]
							for (mqA & 0x8000) == 0 {
								mqA <<= 1
								mqC <<= 1
								mqCT--
								if mqCT == 0 {
									mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
								}
							}
						} else {
							mqC += qe
						}
					} else {
						if mqA < qe {
							mqC += qe
						} else {
							mqA = qe
						}
						mqContexts[ctx] = mqNLPS[stateIdx]
						for (mqA & 0x8000) == 0 {
							mqA <<= 1
							mqC <<= 1
							mqCT--
							if mqCT == 0 {
								mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
							}
						}
					}

					if sig != 0 {
						wSig := int(fW&T1Sig) >> 0
						wChi := int(fW&T1SignNeg) >> 3
						eSig := int(fE&T1Sig) >> 0
						eChi := int(fE&T1SignNeg) >> 3
						nSig := int(fN&T1Sig) >> 0
						nChi := int(fN&T1SignNeg) >> 3
						sSig := int(fS&T1Sig) >> 0
						sChi := int(fS&T1SignNeg) >> 3

						scIdx := wSig | (wChi << 1) | (eSig << 2) | (eChi << 3) |
							(nSig << 4) | (nChi << 5) | (sSig << 6) | (sChi << 7)

						ctx := int(lutSignCtx[scIdx]) + CtxSC0
						pred := int(lutSignPred[scIdx])

						sign := 0
						if f&T1SignNeg != 0 {
							sign = 1
						}
						decision := sign ^ pred

						stateIdx := mqContexts[ctx]
						qe := mqQe[stateIdx]
						mps := stateIdx & 1
						mqA -= qe

						if uint8(decision) == mps {
							if (mqA & 0x8000) == 0 {
								if mqA < qe {
									mqA = qe
								} else {
									mqC += qe
								}
								mqContexts[ctx] = mqNMPS[stateIdx]
								for (mqA & 0x8000) == 0 {
									mqA <<= 1
									mqC <<= 1
									mqCT--
									if mqCT == 0 {
										mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
									}
								}
							} else {
								mqC += qe
							}
						} else {
							if mqA < qe {
								mqC += qe
							} else {
								mqA = qe
							}
							mqContexts[ctx] = mqNLPS[stateIdx]
							for (mqA & 0x8000) == 0 {
								mqA <<= 1
								mqC <<= 1
								mqCT--
								if mqCT == 0 {
									mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
								}
							}
						}

						flags[fi] |= T1Sig
						if !isFirstRow {
							flags[fi+offsetN] |= T1SigS
						}
						if !isLastRow {
							flags[fi+offsetS] |= T1SigN
						}
						if x > 0 {
							flags[fi-1] |= T1SigE
						}
						if x < width-1 {
							flags[fi+1] |= T1SigW
						}
					}
					flags[fi] |= T1Visit
				}
			}
		}

		// ============ MAGNITUDE REFINEMENT PASS ============
		for y0 := 0; y0 < height; y0 += 4 {
			for x := 0; x < width; x++ {
				for y := y0; y < y0+4 && y < height; y++ {
					rowStart := (y + 1) * stride
					dataRowStart := y * width

					fRow := rowStart + 1
					dRow := dataRowStart

					fi := fRow + x
					f := flags[fi]

					if f&T1Sig == 0 || f&T1Visit != 0 {
						continue
					}

					coeff := data[dRow+x]
					refBit := 0
					if coeff&bit != 0 {
						refBit = 1
					}

					var ctx int
					if f&T1Refine == 0 {
						fW := flags[fi-1]
						fE := flags[fi+1]
						fN := flags[fi+offsetN]
						fS := flags[fi+offsetS]
						fNW := flags[fi+offsetNW]
						fNE := flags[fi+offsetNE]
						fSW := flags[fi+offsetSW]
						fSE := flags[fi+offsetSE]
						if (fW|fE|fN|fS|fNW|fNE|fSW|fSE)&T1Sig != 0 {
							ctx = CtxMag1
						} else {
							ctx = CtxMag0
						}
					} else {
						ctx = CtxMag2
					}

					stateIdx := mqContexts[ctx]
					qe := mqQe[stateIdx]
					mps := stateIdx & 1
					mqA -= qe

					if uint8(refBit) == mps {
						if (mqA & 0x8000) == 0 {
							if mqA < qe {
								mqA = qe
							} else {
								mqC += qe
							}
							mqContexts[ctx] = mqNMPS[stateIdx]
							for (mqA & 0x8000) == 0 {
								mqA <<= 1
								mqC <<= 1
								mqCT--
								if mqCT == 0 {
									mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
								}
							}
						} else {
							mqC += qe
						}
					} else {
						if mqA < qe {
							mqC += qe
						} else {
							mqA = qe
						}
						mqContexts[ctx] = mqNLPS[stateIdx]
						for (mqA & 0x8000) == 0 {
							mqA <<= 1
							mqC <<= 1
							mqCT--
							if mqCT == 0 {
								mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
							}
						}
					}

					flags[fi] |= T1Refine
				}
			}
		}

		// ============ CLEANUP PASS ============
		for y := 0; y < height; y += 4 {
			for x := 0; x < width; x++ {
				canRL := y+4 <= height
				if canRL {
					for yy := 0; yy < 4; yy++ {
						idx := (y+yy+1)*stride + x + 1
						fi := idx
						f := flags[fi]
						if f&(T1Sig|T1Visit) != 0 {
							canRL = false
							break
						}
						fW := flags[fi-1]
						fE := flags[fi+1]
						fN := flags[fi+offsetN]
						fS := flags[fi+offsetS]
						fNW := flags[fi+offsetNW]
						fNE := flags[fi+offsetNE]
						fSW := flags[fi+offsetSW]
						fSE := flags[fi+offsetSE]
						if (fW|fE|fN|fS|fNW|fNE|fSW|fSE)&T1Sig != 0 {
							canRL = false
							break
						}
					}
				}

				if canRL {
					firstSig := -1
					for i := 0; i < 4; i++ {
						coeff := data[(y+i)*width+x]
						if coeff&bit != 0 {
							firstSig = i
							break
						}
					}

					decision := 0
					if firstSig >= 0 {
						decision = 1
					}

					ctx := CtxRL
					stateIdx := mqContexts[ctx]
					qe := mqQe[stateIdx]
					mps := stateIdx & 1
					mqA -= qe

					if uint8(decision) == mps {
						if (mqA & 0x8000) == 0 {
							if mqA < qe {
								mqA = qe
							} else {
								mqC += qe
							}
							mqContexts[ctx] = mqNMPS[stateIdx]
							for (mqA & 0x8000) == 0 {
								mqA <<= 1
								mqC <<= 1
								mqCT--
								if mqCT == 0 {
									mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
								}
							}
						} else {
							mqC += qe
						}
					} else {
						if mqA < qe {
							mqC += qe
						} else {
							mqA = qe
						}
						mqContexts[ctx] = mqNLPS[stateIdx]
						for (mqA & 0x8000) == 0 {
							mqA <<= 1
							mqC <<= 1
							mqCT--
							if mqCT == 0 {
								mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
							}
						}
					}

					if firstSig < 0 {
						continue
					}

					// Position bits
					for _, posBit := range []int{(firstSig >> 1) & 1, firstSig & 1} {
						ctx := CtxUni
						stateIdx := mqContexts[ctx]
						qe := mqQe[stateIdx]
						mps := stateIdx & 1
						mqA -= qe

						if uint8(posBit) == mps {
							if (mqA & 0x8000) == 0 {
								if mqA < qe {
									mqA = qe
								} else {
									mqC += qe
								}
								mqContexts[ctx] = mqNMPS[stateIdx]
								for (mqA & 0x8000) == 0 {
									mqA <<= 1
									mqC <<= 1
									mqCT--
									if mqCT == 0 {
										mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
									}
								}
							} else {
								mqC += qe
							}
						} else {
							if mqA < qe {
								mqC += qe
							} else {
								mqA = qe
							}
							mqContexts[ctx] = mqNLPS[stateIdx]
							for (mqA & 0x8000) == 0 {
								mqA <<= 1
								mqC <<= 1
								mqCT--
								if mqCT == 0 {
									mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
								}
							}
						}
					}

					// First significant sample
					yy := y + firstSig
					idx := (yy+1)*stride + x + 1
					fi := idx
					f := flags[fi]
					fW := flags[fi-1]
					fE := flags[fi+1]
					fN := flags[fi+offsetN]
					fS := flags[fi+offsetS]

					wSig := int(fW&T1Sig) >> 0
					wChi := int(fW&T1SignNeg) >> 3
					eSig := int(fE&T1Sig) >> 0
					eChi := int(fE&T1SignNeg) >> 3
					nSig := int(fN&T1Sig) >> 0
					nChi := int(fN&T1SignNeg) >> 3
					sSig := int(fS&T1Sig) >> 0
					sChi := int(fS&T1SignNeg) >> 3

					scIdx := wSig | (wChi << 1) | (eSig << 2) | (eChi << 3) |
						(nSig << 4) | (nChi << 5) | (sSig << 6) | (sChi << 7)

					signCtx := int(lutSignCtx[scIdx]) + CtxSC0
					pred := int(lutSignPred[scIdx])

					sign := 0
					if f&T1SignNeg != 0 {
						sign = 1
					}

					ctx = signCtx
					stateIdx = mqContexts[ctx]
					qe = mqQe[stateIdx]
					mps = stateIdx & 1
					mqA -= qe
					decision = sign ^ pred

					if uint8(decision) == mps {
						if (mqA & 0x8000) == 0 {
							if mqA < qe {
								mqA = qe
							} else {
								mqC += qe
							}
							mqContexts[ctx] = mqNMPS[stateIdx]
							for (mqA & 0x8000) == 0 {
								mqA <<= 1
								mqC <<= 1
								mqCT--
								if mqCT == 0 {
									mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
								}
							}
						} else {
							mqC += qe
						}
					} else {
						if mqA < qe {
							mqC += qe
						} else {
							mqA = qe
						}
						mqContexts[ctx] = mqNLPS[stateIdx]
						for (mqA & 0x8000) == 0 {
							mqA <<= 1
							mqC <<= 1
							mqCT--
							if mqCT == 0 {
								mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
							}
						}
					}

					flags[fi] |= T1Sig
					if yy > 0 {
						flags[fi+offsetN] |= T1SigS
					}
					if yy < height-1 {
						flags[fi+offsetS] |= T1SigN
					}
					if x > 0 {
						flags[fi-1] |= T1SigE
					}
					if x < width-1 {
						flags[fi+1] |= T1SigW
					}

					// Remaining samples
					for i := firstSig + 1; i < 4; i++ {
						yy := y + i
						idx := (yy+1)*stride + x + 1
						fi := idx
						f := flags[fi]

						coeff := data[yy*width+x]
						sig := 0
						if coeff&bit != 0 {
							sig = 1
						}

						fW := flags[fi-1]
						fE := flags[fi+1]
						fN := flags[fi+offsetN]
						fS := flags[fi+offsetS]
						fNW := flags[fi+offsetNW]
						fNE := flags[fi+offsetNE]
						fSW := flags[fi+offsetSW]
						fSE := flags[fi+offsetSE]

						packed := uint8(fW&T1Sig) |
							(uint8(fE&T1Sig) << 1) |
							(uint8(fN&T1Sig) << 2) |
							(uint8(fS&T1Sig) << 3) |
							(uint8(fNW&T1Sig) << 4) |
							(uint8(fNE&T1Sig) << 5) |
							(uint8(fSW&T1Sig) << 6) |
							(uint8(fSE&T1Sig) << 7)
						ctx := int(lutZCCtx[bandOffset+int(packed)])

						stateIdx := mqContexts[ctx]
						qe := mqQe[stateIdx]
						mps := stateIdx & 1
						mqA -= qe

						if uint8(sig) == mps {
							if (mqA & 0x8000) == 0 {
								if mqA < qe {
									mqA = qe
								} else {
									mqC += qe
								}
								mqContexts[ctx] = mqNMPS[stateIdx]
								for (mqA & 0x8000) == 0 {
									mqA <<= 1
									mqC <<= 1
									mqCT--
									if mqCT == 0 {
										mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
									}
								}
							} else {
								mqC += qe
							}
						} else {
							if mqA < qe {
								mqC += qe
							} else {
								mqA = qe
							}
							mqContexts[ctx] = mqNLPS[stateIdx]
							for (mqA & 0x8000) == 0 {
								mqA <<= 1
								mqC <<= 1
								mqCT--
								if mqCT == 0 {
									mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
								}
							}
						}

						if sig != 0 {
							wSig := int(fW&T1Sig) >> 0
							wChi := int(fW&T1SignNeg) >> 3
							eSig := int(fE&T1Sig) >> 0
							eChi := int(fE&T1SignNeg) >> 3
							nSig := int(fN&T1Sig) >> 0
							nChi := int(fN&T1SignNeg) >> 3
							sSig := int(fS&T1Sig) >> 0
							sChi := int(fS&T1SignNeg) >> 3

							scIdx := wSig | (wChi << 1) | (eSig << 2) | (eChi << 3) |
								(nSig << 4) | (nChi << 5) | (sSig << 6) | (sChi << 7)

							signCtx := int(lutSignCtx[scIdx]) + CtxSC0
							pred := int(lutSignPred[scIdx])

							sign := 0
							if f&T1SignNeg != 0 {
								sign = 1
							}
							decision := sign ^ pred

							stateIdx := mqContexts[signCtx]
							qe := mqQe[stateIdx]
							mps := stateIdx & 1
							mqA -= qe

							if uint8(decision) == mps {
								if (mqA & 0x8000) == 0 {
									if mqA < qe {
										mqA = qe
									} else {
										mqC += qe
									}
									mqContexts[signCtx] = mqNMPS[stateIdx]
									for (mqA & 0x8000) == 0 {
										mqA <<= 1
										mqC <<= 1
										mqCT--
										if mqCT == 0 {
											mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
										}
									}
								} else {
									mqC += qe
								}
							} else {
								if mqA < qe {
									mqC += qe
								} else {
									mqA = qe
								}
								mqContexts[signCtx] = mqNLPS[stateIdx]
								for (mqA & 0x8000) == 0 {
									mqA <<= 1
									mqC <<= 1
									mqCT--
									if mqCT == 0 {
										mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
									}
								}
							}

							flags[fi] |= T1Sig
							if yy > 0 {
								flags[fi+offsetN] |= T1SigS
							}
							if yy < height-1 {
								flags[fi+offsetS] |= T1SigN
							}
							if x > 0 {
								flags[fi-1] |= T1SigE
							}
							if x < width-1 {
								flags[fi+1] |= T1SigW
							}
						}
					}
					continue
				}

				// Non run-length cleanup
				yEnd := y + 4
				if yEnd > height {
					yEnd = height
				}
				for yy := y; yy < yEnd; yy++ {
					idx := (yy+1)*stride + x + 1
					fi := idx
					f := flags[fi]

					if f&T1Visit != 0 {
						flags[fi] &^= T1Visit
						continue
					}
					if f&T1Sig != 0 {
						continue
					}

					coeff := data[yy*width+x]
					sig := 0
					if coeff&bit != 0 {
						sig = 1
					}

					fW := flags[fi-1]
					fE := flags[fi+1]
					fN := flags[fi+offsetN]
					fS := flags[fi+offsetS]
					fNW := flags[fi+offsetNW]
					fNE := flags[fi+offsetNE]
					fSW := flags[fi+offsetSW]
					fSE := flags[fi+offsetSE]

					packed := uint8(fW&T1Sig) |
						(uint8(fE&T1Sig) << 1) |
						(uint8(fN&T1Sig) << 2) |
						(uint8(fS&T1Sig) << 3) |
						(uint8(fNW&T1Sig) << 4) |
						(uint8(fNE&T1Sig) << 5) |
						(uint8(fSW&T1Sig) << 6) |
						(uint8(fSE&T1Sig) << 7)
					ctx := int(lutZCCtx[bandOffset+int(packed)])

					stateIdx := mqContexts[ctx]
					qe := mqQe[stateIdx]
					mps := stateIdx & 1
					mqA -= qe

					if uint8(sig) == mps {
						if (mqA & 0x8000) == 0 {
							if mqA < qe {
								mqA = qe
							} else {
								mqC += qe
							}
							mqContexts[ctx] = mqNMPS[stateIdx]
							for (mqA & 0x8000) == 0 {
								mqA <<= 1
								mqC <<= 1
								mqCT--
								if mqCT == 0 {
									mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
								}
							}
						} else {
							mqC += qe
						}
					} else {
						if mqA < qe {
							mqC += qe
						} else {
							mqA = qe
						}
						mqContexts[ctx] = mqNLPS[stateIdx]
						for (mqA & 0x8000) == 0 {
							mqA <<= 1
							mqC <<= 1
							mqCT--
							if mqCT == 0 {
								mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
							}
						}
					}

					if sig != 0 {
						wSig := int(fW&T1Sig) >> 0
						wChi := int(fW&T1SignNeg) >> 3
						eSig := int(fE&T1Sig) >> 0
						eChi := int(fE&T1SignNeg) >> 3
						nSig := int(fN&T1Sig) >> 0
						nChi := int(fN&T1SignNeg) >> 3
						sSig := int(fS&T1Sig) >> 0
						sChi := int(fS&T1SignNeg) >> 3

						scIdx := wSig | (wChi << 1) | (eSig << 2) | (eChi << 3) |
							(nSig << 4) | (nChi << 5) | (sSig << 6) | (sChi << 7)

						signCtx := int(lutSignCtx[scIdx]) + CtxSC0
						pred := int(lutSignPred[scIdx])

						sign := 0
						if f&T1SignNeg != 0 {
							sign = 1
						}
						decision := sign ^ pred

						stateIdx := mqContexts[signCtx]
						qe := mqQe[stateIdx]
						mps := stateIdx & 1
						mqA -= qe

						if uint8(decision) == mps {
							if (mqA & 0x8000) == 0 {
								if mqA < qe {
									mqA = qe
								} else {
									mqC += qe
								}
								mqContexts[signCtx] = mqNMPS[stateIdx]
								for (mqA & 0x8000) == 0 {
									mqA <<= 1
									mqC <<= 1
									mqCT--
									if mqCT == 0 {
										mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
									}
								}
							} else {
								mqC += qe
							}
						} else {
							if mqA < qe {
								mqC += qe
							} else {
								mqA = qe
							}
							mqContexts[signCtx] = mqNLPS[stateIdx]
							for (mqA & 0x8000) == 0 {
								mqA <<= 1
								mqC <<= 1
								mqCT--
								if mqCT == 0 {
									mqBp, mqC, mqCT = mqByteOutLocal(mqBuf, mqBp, mqC)
								}
							}
						}

						flags[fi] |= T1Sig
						if yy > 0 {
							flags[fi+offsetN] |= T1SigS
						}
						if yy < height-1 {
							flags[fi+offsetS] |= T1SigN
						}
						if x > 0 {
							flags[fi-1] |= T1SigE
						}
						if x < width-1 {
							flags[fi+1] |= T1SigW
						}
					}
				}
			}
		}

		// Record truncation point after this bit-plane.
		// mqBp is the index of the last written byte in mqBuf (0-based with
		// sentinel at index 0). Payload starts at mqBuf[1], so mqBp gives
		// the payload byte count.
		t.truncPoints[numBPS-1-bp] = mqBp
	}

	t.mqA = mqA
	t.mqC = mqC
	t.mqCT = mqCT
	t.mqBp = mqBp
	t.mqContexts = mqContexts
	return bp
}
