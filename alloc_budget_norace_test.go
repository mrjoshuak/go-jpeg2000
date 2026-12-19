//go:build !race

package jpeg2000

// allocBudgetScale multiplies the allocation budget the malformed-input tests
// enforce. Without the race detector the budget is used as written.
const allocBudgetScale = 1

// isoDecodeLimitScale multiplies the time the conformance test allows one
// decode before it calls it hung. Without the race detector the limit is used
// as written.
const isoDecodeLimitScale = 1
