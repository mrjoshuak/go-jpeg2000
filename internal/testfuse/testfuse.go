// Package testfuse is the fuse every test binary of this module runs under.
//
// A test of a decoder is a test of code that allocates what a file tells it
// to, and on the day a bound is wrong the test that would have said so does
// not come back: it goes on allocating until the machine has nothing left.
// On 2026-12-22 one did. The system's report has the test binary at about
// 515 GiB, most of it compressed, with swap exhausted and 757 other
// processes killed to make room. What was watching it was a person reading
// the resident size, which said 36 GB: pages a program has only zeroed
// compress to almost nothing, so on that machine the resident size
// understated what the process held fourteen times over.
//
// So nothing here watches the resident size. The fuse reads the Go runtime's
// own account of what it has taken from the system, which counts a page the
// same whether the system has compressed it or not, and ends the test binary
// when that passes a ceiling, naming the tests that were running. A test
// does not have to ask for it: each package's TestMain arms it before any
// test runs, so a new test is under it from its first run.
//
// The ceiling is about twice what the suite reaches when nothing is wrong
// (see DefaultCeiling), and J2K_TEST_FUSE_MIB sets another. underHeapGuard,
// in the root package's tests, is the finer instrument: it holds one call to
// a limit of its own and names the case. This is the one that cannot be
// forgotten.
//
// What it does not see is memory the Go runtime did not map: the race
// detector's shadow of the heap, and anything a child process holds. Those
// are for the other fuse, scripts/fused, which reads what the system has
// charged to a whole tree of processes.
package testfuse

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// EnvCeiling names the environment variable that sets the ceiling, in MiB,
// in place of DefaultCeiling.
const EnvCeiling = "J2K_TEST_FUSE_MIB"

// EnvReport names the environment variable that names a file. Where it is
// set, a test binary adds a line to that file on its way out: its own name,
// the MiB it reached, the MiB of its ceiling, and the tests that were
// running when it reached that. It is how the figure behind DefaultCeiling
// is measured, through whatever starts the binary.
const EnvReport = "J2K_TEST_FUSE_REPORT"

// DefaultCeiling is what a test binary may hold before the fuse ends it,
// where the environment sets nothing else.
//
// It is about twice the most any test binary of the module reaches when
// nothing is wrong, which was 735 MiB, in the root package, over the 39
// runs of the suite it was set from. The same tree reached anything from
// 277 MiB up from one run to the next, by when the collector ran while the
// concurrency audit had 48 decodes going, and the most on a machine busy
// with other work: 540 MiB was the most in the first 33 runs, so a figure
// from one run, or from a quiet machine, is not the peak. CONTRIBUTING.md
// has the measurements, with the day they were taken; they are made again
// with J2K_TEST_FUSE_REPORT.
const DefaultCeiling uint64 = 1536 << 20

// interval is how often the fuse looks. Between two looks a runaway takes
// what it can allocate and write in that time: a test that does nothing
// else was ended 3 to 93 MiB past a ceiling of 64 on the machine this was
// written on.
const interval = 5 * time.Millisecond

// ExitStatus is the status a test binary ends with when the fuse ends it.
// go test reports it as a failure of the package.
const ExitStatus = 3

var ceiling atomic.Uint64

// Ceiling returns the ceiling the binary is running under, in bytes, or zero
// before Main has armed the fuse. A test that needs more than the default by
// right reads it, to refuse to run under anything but what it states.
//
// It reads the fuse's two variables again as it goes, for the go command's
// sake. go test keeps the result of a run and gives it again where nothing
// the tests read has changed, and what it counts as read is what is read
// while the tests run: Main reads the two before they start, which it does
// not see. Until every package's TestTheFuseIsArmed read them here, a run
// asked for a report came back "(cached)" with no line written, and one
// given a ceiling of 1 MiB came back passed.
func Ceiling() uint64 {
	os.Getenv(EnvCeiling)
	os.Getenv(EnvReport)
	return ceiling.Load()
}

// A look allocates nothing, and neither does reading the stacks for a
// report. There are tests in this module that hold a call to what the whole
// process allocates while it runs (allocatedBy), and the fuse's looks land
// in that: a megabyte made here to read the stacks into failed
// TestAComponentCountAnImageCannotHoldIsRefusedBeforeTheWork, which lets a
// refused header a megabyte, in one run of the suite. So everything a look
// writes to is made before the first test starts.
// TestALookAllocatesNothing holds it.

// stackRoom is the room a dump of the stacks is given. A dump that does not
// fit is cut short, and names what it reached.
const stackRoom = 1 << 20

// A fuse is the watch on one test binary.
type fuse struct {
	limit   uint64
	samples []metrics.Sample
	// peak is the most the binary has held at a look.
	peak uint64
	// For a report: the stacks as they were when the binary had last grown
	// by an eighth, what it held then, and a second buffer to read the next
	// into. They are nil where no report was asked for.
	dump, spare []byte
	dumpedAt    uint64
	// out is where a fuse that blows says so, and stop is what ends the
	// binary: os.Exit, but in this package's own tests.
	out  io.Writer
	stop func(status int)
}

// newFuse returns a fuse that blows past limit bytes, says so on out, and
// keeps what a report needs if report is set.
func newFuse(limit uint64, report bool, out io.Writer) *fuse {
	f := &fuse{
		limit: limit,
		// What the runtime has mapped, and what of that it has given back.
		samples: []metrics.Sample{
			{Name: "/memory/classes/total:bytes"},
			{Name: "/memory/classes/heap/released:bytes"},
		},
		out:  out,
		stop: os.Exit,
	}
	if report {
		f.dump, f.spare = make([]byte, 0, stackRoom), make([]byte, 0, stackRoom)
	}
	return f
}

// held is what the Go runtime holds from the system: everything it has
// mapped, less what it has given back. A slice made and never written
// counts in full, which is what one large mistaken allocation looks like.
func held(s []metrics.Sample) (uint64, error) {
	metrics.Read(s)
	for i := range s {
		if s[i].Value.Kind() != metrics.KindUint64 {
			return 0, fmt.Errorf("this runtime does not report %s", s[i].Name)
		}
	}
	total, released := s[0].Value.Uint64(), s[1].Value.Uint64()
	if released > total {
		return 0, nil
	}
	return total - released, nil
}

// look reads what the binary holds and ends the binary if that is past the
// ceiling. A runtime that does not report the figures ends it as well, since
// a fuse that reads nothing would guard nothing and say so to no one.
func (f *fuse) look() {
	now, err := held(f.samples)
	if err != nil {
		fmt.Fprintf(f.out, "\ntest fuse: %v, so nothing here is under a ceiling. Stopping the test binary.\n", err)
		f.stop(ExitStatus)
		return
	}
	if now > f.limit {
		stacks := make([]byte, stackRoom)
		fmt.Fprintf(f.out, "\ntest fuse: this test binary holds %d MiB, past the %d MiB a test binary of this "+
			"module is let reach (%s sets another ceiling). Running: %s. Whatever was to bound it did not, and it "+
			"would go on until the machine did. Stopping the test binary.\n",
			now>>20, f.limit>>20, EnvCeiling, named(stacks[:runtime.Stack(stacks, true)]))
		f.stop(ExitStatus)
		return
	}
	if now > f.peak {
		f.peak = now
	}
	// Reading every stack stops the program, so it is done only for a
	// report, and only when the binary has grown by an eighth since it last
	// was.
	if f.spare != nil && now > f.dumpedAt+f.dumpedAt/8 {
		f.spare = f.spare[:runtime.Stack(f.spare[:stackRoom], true)]
		f.dump, f.spare, f.dumpedAt = f.spare, f.dump, now
	}
}

// testName finds the names of test, benchmark and fuzz functions in a dump
// of the goroutines' stacks.
var testName = regexp.MustCompile(`\.((?:Test|Benchmark|Fuzz)[A-Za-z0-9_]*)(?:\.func[0-9.]+)?\(`)

// named returns the names of the tests that have a goroutine at work in a
// dump of the stacks, since the testing package tells a TestMain nothing of
// what it is running.
func named(dump []byte) string {
	var names []string
	seen := map[string]bool{}
	for _, m := range testName.FindAllSubmatch(dump, -1) {
		if name := string(m[1]); !seen[name] && name != "TestMain" {
			seen[name] = true
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "no test function is on a stack"
	}
	return strings.Join(names, ", ")
}

// addTo adds the report's line to the file named: the binary's name, the MiB
// it reached, the MiB of its ceiling, and the tests that were running when
// the stacks were last read.
func (f *fuse) addTo(path string) error {
	line := fmt.Sprintf("%s\t%d\t%d\t%s\n", filepath.Base(os.Args[0]), f.peak>>20, f.limit>>20, named(f.dump))
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(line); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// limitFromEnv returns the ceiling the environment asks for, or the default.
func limitFromEnv() (uint64, error) {
	v := os.Getenv(EnvCeiling)
	if v == "" {
		return DefaultCeiling, nil
	}
	mib, err := strconv.ParseUint(v, 10, 32)
	if err != nil || mib == 0 {
		return 0, fmt.Errorf("%s=%q is not a number of MiB above zero", EnvCeiling, v)
	}
	return mib << 20, nil
}

// Main runs a package's tests under the fuse and returns the status to exit
// with. A package's TestMain is os.Exit(testfuse.Main(m)).
func Main(m interface{ Run() int }) int { return run(m, os.Stderr) }

// run is Main, saying what it has to say on errs.
func run(m interface{ Run() int }, errs io.Writer) int {
	limit, err := limitFromEnv()
	if err != nil {
		fmt.Fprintln(errs, "test fuse:", err)
		return ExitStatus
	}
	ceiling.Store(limit)
	report := os.Getenv(EnvReport)
	f := newFuse(limit, report != "", errs)
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				f.look()
			}
		}
	}()
	code := m.Run()
	close(done)
	<-stopped
	if report == "" {
		return code
	}
	if err := f.addTo(report); err != nil {
		// A measurement that was asked for and not recorded is not a pass.
		fmt.Fprintf(errs, "test fuse: %s names a file this could not add to: %v\n", EnvReport, err)
		return ExitStatus
	}
	return code
}
