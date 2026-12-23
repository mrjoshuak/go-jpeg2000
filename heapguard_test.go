package jpeg2000

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime/metrics"
	"strconv"
	"testing"
	"time"
)

// A test that shows a resource bound is a test of code that allocates without
// one when the bound is wrong. Such a test cannot only measure afterwards and
// then fail: on the day it has something to report, the call it is measuring
// does not come back. The header sweep was run once after a bound had been
// loosened, with nothing of this kind around it, and one 96-byte header took
// about 515 GiB of the machine, by the system's own report, before it was
// stopped by hand. Its resident size, which is what was being read, said 36
// GB: the pages were zeroes, and the system had compressed them.
//
// underHeapGuard is the cap such a test runs under. It runs f, and ends the
// test binary if the heap grows past limit while f runs: a message that names
// what was running, and exit status 3, which go test reports as a failure of
// the package. Stopping the process is deliberate. A goroutine that is
// allocating in a loop cannot be made to return, and a failure recorded for
// later is no use once the machine is out of memory.

// heapInUse is the bytes of the heap that hold objects: the live ones, and
// the dead ones the collector has not reached. A slice made with a capacity
// it never fills counts in full, which is what one large mistaken allocation
// looks like. A runtime that does not report the figure stops the test here:
// a guard that reads nothing would guard nothing and say so to no one.
func heapInUse() uint64 {
	const name = "/memory/classes/heap/objects:bytes"
	s := []metrics.Sample{{Name: name}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 {
		panic("heap guard: this runtime does not report " + name + ", so nothing here is under a cap")
	}
	return s[0].Value.Uint64()
}

// underHeapGuard runs f and ends the test binary if the heap grows by more
// than limit bytes before f returns. what says what f is, for the message.
func underHeapGuard(what string, limit uint64, f func()) {
	base := heapInUse()
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if now := heapInUse(); now > base && now-base > limit {
					fmt.Fprintf(os.Stderr, "\nheap guard: %s: the heap has grown by %d MiB, past the %d MiB it is let "+
						"reach here. Whatever was to bound this did not, and it would go on until the machine "+
						"did. Stopping the test binary.\n", what, (now-base)>>20, limit>>20)
					os.Exit(3)
				}
			}
		}
	}()
	defer func() {
		close(done)
		<-stopped
	}()
	f()
}

// heapGuardChild is set in the environment of the child that
// TestTheHeapGuardStopsARunaway starts.
const heapGuardChild = "J2K_HEAP_GUARD_CHILD"

// TestTheHeapGuardStopsARunaway holds the guard to what it is for, on every
// platform the suite runs on. It runs this test binary again as a child that
// allocates and keeps what it allocates, a megabyte each millisecond under a
// guard of 32 MiB, and gives up at 512 MiB if nothing has stopped it. The
// child has to have been ended by the guard: exit status 3, the message
// naming what was running, and the heap grown by less than 128 MiB, a quarter
// of where the child would have given up.
func TestTheHeapGuardStopsARunaway(t *testing.T) {
	const what = "a runaway made for the test"
	if os.Getenv(heapGuardChild) != "" {
		var held [][]byte
		underHeapGuard(what, 32<<20, func() {
			for len(held) < 512 {
				held = append(held, make([]byte, 1<<20))
				time.Sleep(time.Millisecond)
			}
		})
		t.Fatalf("the guard let %d MiB be allocated and kept under a limit of 32", len(held))
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("no path to the test binary, to run the child from: %v", err)
	}
	cmd := exec.Command(exe, "-test.run=^TestTheHeapGuardStopsARunaway$", "-test.count=1")
	cmd.Env = append(os.Environ(), heapGuardChild+"=1")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("the child ended with %v, and the guard ends it with exit status 3:\n%s", err, out)
	}
	m := regexp.MustCompile(`heap guard: ` + what + `: the heap has grown by (\d+) MiB, past the 32 MiB`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("the child's output does not carry the guard's message naming what was running:\n%s", out)
	}
	if grown, _ := strconv.Atoi(string(m[1])); grown >= 128 {
		t.Errorf("the guard stopped the child only after the heap had grown by %d MiB, under a limit of 32", grown)
	}
}
