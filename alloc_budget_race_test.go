//go:build race

package jpeg2000

// allocBudgetScale multiplies the allocation budget the malformed-input tests
// enforce. The race detector adds shadow state to every allocation, so the
// same decode charges several times as many bytes; the test is measuring the
// decoder's amplification factor, not the instrumentation's.
const allocBudgetScale = 16

// isoDecodeLimitScale multiplies the time the conformance test allows one
// decode before it calls it hung. The race detector instruments every memory
// access and the block decoder is little else: conformance file p0_07,
// 2048x2048 in three components, decodes in under 3 s without the detector
// and in 64 s with it on the machine that measured.
const isoDecodeLimitScale = 5
