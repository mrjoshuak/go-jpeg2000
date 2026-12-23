package testfuse

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain puts this package's own tests under the fuse, as every other
// package's are.
func TestMain(m *testing.M) { os.Exit(Main(m)) }

// TestTheFuseIsArmed fails in a test binary whose TestMain did not arm the
// fuse. Every package that has tests has this test, and the gate counts
// them.
func TestTheFuseIsArmed(t *testing.T) {
	if Ceiling() == 0 {
		t.Fatal("this test binary is under no fuse: its TestMain has to be os.Exit(testfuse.Main(m))")
	}
}

// plantedChild is set in the environment of the test binary that
// TestTheFuseStopsARunaway and its neighbors start again as a child.
const plantedChild = "J2K_TEST_FUSE_CHILD"

// plantedEnd is where the planted runaway stops by itself. A fuse that does
// not work is then a child that runs to its end and a parent that says so,
// and not a machine out of memory.
const plantedEnd = 768 << 20

// TestPlantedRunaway is the runaway the fuse is shown to stop. It does
// nothing unless this binary was started as the child of a test below, and
// then it allocates a megabyte each millisecond, writes to every page of it
// and keeps it: what a decoder does with a size a header told it and nothing
// bounded, at a pace that leaves a fuse on a crowded machine time to look.
func TestPlantedRunaway(t *testing.T) {
	switch os.Getenv(plantedChild) {
	case "":
		t.Skip("runs only as the child of TestTheFuseStopsARunaway")
	case "idle":
		return
	}
	var kept [][]byte
	for held := 0; held < plantedEnd; held += 1 << 20 {
		b := make([]byte, 1<<20)
		for i := 0; i < len(b); i += 512 {
			b[i] = 1
		}
		kept = append(kept, b)
		time.Sleep(time.Millisecond)
	}
	runtime.KeepAlive(kept)
	t.Logf("the planted runaway held %d MiB and came to its own end: nothing stopped it", plantedEnd>>20)
}

// child runs this test binary again, the planted test alone, with the
// environment given, and returns what it printed and how it ended.
func child(t *testing.T, env ...string) (out string, status int) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestPlantedRunaway$", "-test.count=1", "-test.v")
	// What this binary was itself run with is not passed on: the child gets
	// the ceiling and the report its test gives it and no other.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, EnvCeiling+"=") && !strings.HasPrefix(kv, EnvReport+"=") && !strings.HasPrefix(kv, plantedChild+"=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, env...)
	b, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		status = ee.ExitCode()
	default:
		t.Fatalf("the child did not run: %v", err)
	}
	return string(b), status
}

// TestTheFuseStopsARunaway holds the fuse to what it is for, on every
// platform the suite runs on. The child is this binary with a ceiling of 64
// MiB and a test that allocates without end. It has to be ended by the fuse:
// the fuse's status, a message that says how much it held and what the
// ceiling was, and the name of the test that was running. It has to be ended
// near its ceiling as well: a child that runs to the planted test's own end,
// 768 MiB on, was not stopped by anything, and one stopped past 512 MiB was
// two thirds of the way there. With the pause taken out of the planted test,
// so that it does nothing but allocate, it was stopped at 67 to 157 MiB on
// the machine this was written on, the most with one processor, where the
// fuse waits for the runaway to be interrupted.
func TestTheFuseStopsARunaway(t *testing.T) {
	out, status := child(t, plantedChild+"=runaway", EnvCeiling+"=64")
	if status != ExitStatus {
		t.Fatalf("the child ended with status %d, want the fuse's %d. It printed:\n%s", status, ExitStatus, out)
	}
	for _, want := range []string{"past the 64 MiB", "Running: TestPlantedRunaway.", EnvCeiling} {
		if !strings.Contains(out, want) {
			t.Errorf("the fuse's message does not say %q. The child printed:\n%s", want, out)
		}
	}
	if strings.Contains(out, "came to its own end") {
		t.Errorf("the planted runaway ran to its end. The child printed:\n%s", out)
	}
	m := regexp.MustCompile(`test fuse: this test binary holds (\d+) MiB`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("the fuse's message does not say what the binary held. The child printed:\n%s", out)
	}
	// The message gives whole MiB, so a child ended just past its ceiling
	// says 64.
	if got, _ := strconv.Atoi(m[1]); got < 64 || got > 512 {
		t.Errorf("the fuse ended the child at %d MiB, under a ceiling of 64: want 64 or more and no more than 512", got)
	}
}

// TestTheFuseLeavesAloneWhatIsWithinItsCeiling: a binary that stays under
// its ceiling runs as it would with no fuse and says nothing, and where it is
// asked what it reached it adds one line to the file it is given.
func TestTheFuseLeavesAloneWhatIsWithinItsCeiling(t *testing.T) {
	out, status := child(t, plantedChild+"=idle")
	if status != 0 || strings.Contains(out, "test fuse:") {
		t.Errorf("a child that was asked nothing ended with status %d and printed:\n%s", status, out)
	}
	report := filepath.Join(t.TempDir(), "reached.txt")
	for i := 0; i < 2; i++ {
		if out, status := child(t, plantedChild+"=idle", EnvCeiling+"=64", EnvReport+"="+report); status != 0 {
			t.Fatalf("the child ended with status %d. It printed:\n%s", status, out)
		}
	}
	for _, f := range reportLines(t, report, 2) {
		if f[2] != "64" {
			t.Errorf("a child under a ceiling of 64 MiB reports one of %q", f[2])
		}
		if mib, err := strconv.Atoi(f[1]); err != nil || mib >= 64 {
			t.Errorf("a child that does nothing reports it reached %q MiB", f[1])
		}
	}
	// A report that cannot be written is not a pass.
	if out, status := child(t, plantedChild+"=idle", EnvReport+"="+filepath.Join(t.TempDir(), "no", "such", "directory")); status != ExitStatus {
		t.Errorf("a child given a report it cannot write ended with status %d. It printed:\n%s", status, out)
	}
}

// reportLines reads a report and returns the fields of its lines, which have
// to be as many as want, of four fields, the first the name of this binary.
func reportLines(t *testing.T, path string, want int) [][]string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(lines) != want {
		t.Fatalf("the report has %d lines, want %d:\n%s", len(lines), want, b)
	}
	var out [][]string
	for _, line := range lines {
		f := strings.Split(line, "\t")
		if len(f) != 4 || f[0] != filepath.Base(exe) {
			t.Fatalf("a line of the report is %q, want the binary's name, what it reached, its ceiling and what was running", line)
		}
		out = append(out, f)
	}
	return out
}

// TestTheCeilingIsWhatTheEnvironmentSays: the default where it says nothing,
// its number of MiB where it gives one, and a refusal to run under a ceiling
// that is not a number, since a fuse set to nothing is no fuse.
func TestTheCeilingIsWhatTheEnvironmentSays(t *testing.T) {
	want := DefaultCeiling
	if v := os.Getenv(EnvCeiling); v != "" {
		mib, err := strconv.ParseUint(v, 10, 32)
		if err != nil {
			t.Fatalf("this binary is running with %s=%q", EnvCeiling, v)
		}
		want = mib << 20
	}
	if got := Ceiling(); got != want {
		t.Errorf("this binary runs under a ceiling of %d bytes, want %d", got, want)
	}
	for _, bad := range []string{"0", "-5", "lots", "1.5", "99999999999999"} {
		out, status := child(t, plantedChild+"=idle", EnvCeiling+"="+bad)
		if status != ExitStatus || !strings.Contains(out, "is not a number of MiB above zero") {
			t.Errorf("%s=%s: the child ended with status %d and printed:\n%s", EnvCeiling, bad, status, out)
		}
	}
}

// What follows holds the same things inside this process, where a fuse that
// blows writes to a buffer and stops nothing. The children above are the
// proof that a binary is ended; these say what each part does on the way.

// TestABlownFuseSaysWhatWasRunning: a fuse past its ceiling stops the binary
// with the fuse's status and names the test that was running, and so does
// one that cannot read what the binary holds.
func TestABlownFuseSaysWhatWasRunning(t *testing.T) {
	var out bytes.Buffer
	status := -1
	f := newFuse(1<<20, false, &out)
	f.stop = func(s int) { status = s }
	f.look()
	if status != ExitStatus {
		t.Fatalf("a test binary holds more than a megabyte, and a fuse with that ceiling stopped it with status %d, want %d", status, ExitStatus)
	}
	for _, want := range []string{"past the 1 MiB", "Running: TestABlownFuseSaysWhatWasRunning.", EnvCeiling + " sets another ceiling"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the message does not say %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	status = -1
	f = newFuse(1<<62, false, &out)
	f.stop = func(s int) { status = s }
	f.samples[1].Name = "/no/such/figure:bytes"
	f.look()
	if status != ExitStatus || !strings.Contains(out.String(), "does not report /no/such/figure:bytes, so nothing here is under a ceiling") {
		t.Errorf("a fuse that cannot read what the binary holds stopped it with status %d and said:\n%s", status, out.String())
	}
}

// TestALookAllocatesNothing: tests of this module hold a call to what the
// whole process allocates while it runs, and a look lands in that, as does
// the reading of the stacks a report asks for. Neither may add to it.
func TestALookAllocatesNothing(t *testing.T) {
	f := newFuse(1<<62, false, io.Discard)
	if n := testing.AllocsPerRun(100, f.look); n != 0 {
		t.Errorf("a look makes %v allocations, and it is made two hundred times a second under every test", n)
	}
	f = newFuse(1<<62, true, io.Discard)
	if n := testing.AllocsPerRun(20, func() { f.dumpedAt = 0; f.look() }); n != 0 {
		t.Errorf("a look that reads the stacks for a report makes %v allocations", n)
	}
	if got := named(f.dump); got != "TestALookAllocatesNothing" {
		t.Errorf("the stacks read while this test ran name %q", got)
	}
	if f.peak == 0 {
		t.Error("a look kept nothing of what the binary held")
	}
	if got := named([]byte("goroutine 1 [running]:\nmain.main()\n")); got != "no test function is on a stack" {
		t.Errorf("stacks with no test on them name %q", got)
	}
}

// runs is a set of tests that does nothing and ends with the status it is.
type runs int

func (r runs) Run() int { return int(r) }

// TestMainReturnsWhatTheTestsDid: the status of the tests, whatever it is,
// with the report's line added where a report is asked for; and the fuse's
// own status, with a line that says why, where the report cannot be written
// or the ceiling is not a number.
func TestMainReturnsWhatTheTestsDid(t *testing.T) {
	var said bytes.Buffer
	report := filepath.Join(t.TempDir(), "reached.txt")
	t.Setenv(EnvReport, report)
	if got := run(runs(7), &said); got != 7 || said.Len() != 0 {
		t.Errorf("tests that ended with status 7 came back as %d, with %q said", got, said.String())
	}
	if f := reportLines(t, report, 1)[0]; f[2] != strconv.FormatUint(Ceiling()>>20, 10) {
		t.Errorf("the report's line is %q, want this binary's ceiling of %d MiB in it", f, Ceiling()>>20)
	}
	t.Setenv(EnvReport, filepath.Join(t.TempDir(), "no", "such", "directory"))
	if got := run(runs(0), &said); got != ExitStatus || !strings.Contains(said.String(), EnvReport+" names a file this could not add to") {
		t.Errorf("a report that could not be written came back as status %d, with %q said", got, said.String())
	}
	said.Reset()
	t.Setenv(EnvReport, "")
	t.Setenv(EnvCeiling, "lots")
	if got := run(runs(0), &said); got != ExitStatus || !strings.Contains(said.String(), "is not a number of MiB above zero") {
		t.Errorf("a ceiling that is not a number came back as status %d, with %q said", got, said.String())
	}
}

// BenchmarkALook is what the fuse costs: one look, of which there are two
// hundred a second.
func BenchmarkALook(b *testing.B) {
	f := newFuse(1<<62, false, io.Discard)
	for i := 0; i < b.N; i++ {
		f.look()
	}
}
