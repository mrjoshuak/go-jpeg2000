package jpeg2000

import (
	"fmt"
	"os"
	"runtime/metrics"
	"time"
)

// A test that shows a resource bound is a test of code that allocates without
// one when the bound is wrong. Such a test cannot only measure afterwards and
// then fail: on the day it has something to report, the call it is measuring
// does not come back. The header sweep was run once after a bound had been
// loosened, with nothing of this kind around it, and one 96-byte header took
// 36 GB of the machine before it was stopped by hand.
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
// looks like.
func heapInUse() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 {
		return 0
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
