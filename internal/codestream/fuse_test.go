package codestream

import (
	"os"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/testfuse"
)

// TestMain runs this package's tests under the fuse every test binary of the
// module has: the binary is ended if it comes to hold more memory than a
// test binary is let reach. A test does not ask for it. See internal/testfuse.
func TestMain(m *testing.M) { os.Exit(testfuse.Main(m)) }

// TestTheFuseIsArmed fails in a test binary whose TestMain did not arm the
// fuse. Every package that has tests has this test, and the gate counts
// them.
func TestTheFuseIsArmed(t *testing.T) {
	if testfuse.Ceiling() == 0 {
		t.Fatal("this test binary is under no fuse: its TestMain has to be os.Exit(testfuse.Main(m))")
	}
}
