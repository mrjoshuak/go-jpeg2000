//go:build race || j2kpoison

package entropy

// poolPoison makes every Put overwrite the object it returns to its pool; see
// poison.go. It is on under the race detector, which is how the test suite is
// run before a release, and under the j2kpoison tag for a run without it.
const poolPoison = true
