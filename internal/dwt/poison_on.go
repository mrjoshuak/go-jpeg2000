//go:build race || j2kpoison

package dwt

// poolPoison makes every scratch buffer come back to its pool overwritten, so
// a transform that reads an element it did not write reads the sentinel. See
// internal/entropy/poison.go.
const poolPoison = true
