package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The expected picks below are worked by hand from the rule in the command's
// documentation. The lists are written here and not asked of the network; the
// order they are in is the order `go list -m -versions` gives, earliest
// first, pre-releases before their release and rc.9 before rc.10.

func TestPick(t *testing.T) {
	const pseudo = "v1.6.3-0.20261222101500-2895168a1b2c"
	for _, c := range []struct {
		name       string
		using      string
		versions   string
		beta, line bool
		want       []string
		unknown    bool
	}{
		{name: "nothing newer", using: "v1.6.2",
			versions: "v1.5.12 v1.6.0-beta.1 v1.6.0-rc.1 v1.6.0 v1.6.1-rc.1 v1.6.1 v1.6.2-rc.1 v1.6.2"},
		{name: "a patch candidate on the line in use", using: "v1.6.2",
			versions: "v1.6.1 v1.6.2-rc.1 v1.6.2 v1.6.3-rc.1", want: []string{"v1.6.3-rc.1"}},
		{name: "a later line's candidate as well", using: "v1.6.2",
			versions: "v1.6.2 v1.6.3-rc.1 v1.7.0-rc.1 v1.7.0-rc.2", want: []string{"v1.6.3-rc.1", "v1.7.0-rc.2"}},
		{name: "a candidate whose release exists", using: "v1.6.2",
			versions: "v1.6.2 v1.6.3-rc.1 v1.6.3"},
		{name: "a release out on one line and a candidate waiting on the next", using: "v1.6.2",
			versions: "v1.6.2 v1.6.3-rc.1 v1.6.3 v1.7.0-rc.1", want: []string{"v1.7.0-rc.1"}},
		{name: "rc.10 after rc.9", using: "v1.6.2",
			versions: "v1.6.2 v1.6.3-rc.1 v1.6.3-rc.2 v1.6.3-rc.9 v1.6.3-rc.10", want: []string{"v1.6.3-rc.10"}},
		{name: "two patches waiting on one line", using: "v1.6.2",
			versions: "v1.6.2 v1.6.3-rc.1 v1.6.4-rc.1", want: []string{"v1.6.4-rc.1"}},
		{name: "a candidate in use, and a later one of the same release", using: "v1.6.3-rc.1",
			versions: "v1.6.2 v1.6.3-rc.1 v1.6.3-rc.2", want: []string{"v1.6.3-rc.2"}},
		{name: "a candidate older than the version in use", using: "v1.6.2",
			versions: "v1.6.2-rc.1 v1.6.2 v1.6.3-rc.1", want: []string{"v1.6.3-rc.1"}},
		{name: "a pseudo-version", using: pseudo,
			versions: "v1.6.2 v1.6.3-rc.1", unknown: true},
		{name: "a replaced module", using: "v1.6.2 (replaced)",
			versions: "v1.6.2 v1.6.3-rc.1", unknown: true},
		{name: "no version published", using: "v1.6.2", unknown: true},
		{name: "a beta without -beta", using: "v1.6.2",
			versions: "v1.6.2 v1.7.0-alpha.1 v1.7.0-beta.1 v1.7.0-beta.2"},
		{name: "-beta", using: "v1.6.2", beta: true,
			versions: "v1.6.2 v1.7.0-alpha.1 v1.7.0-beta.1 v1.7.0-beta.2", want: []string{"v1.7.0-beta.2"}},
		{name: "-beta, with a candidate after the betas", using: "v1.6.2", beta: true,
			versions: "v1.6.2 v1.6.3-rc.1 v1.7.0-beta.1 v1.7.0-beta.2 v1.7.0-rc.1", want: []string{"v1.6.3-rc.1", "v1.7.0-rc.1"}},
		{name: "-line", using: "v1.6.2", line: true,
			versions: "v1.6.2 v1.6.3-rc.1 v1.7.0-rc.1 v1.8.0-rc.1", want: []string{"v1.6.3-rc.1"}},
		{name: "-line, with nothing on the line", using: "v1.6.2", line: true,
			versions: "v1.6.2 v1.7.0-rc.1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, published := pick(c.using, strings.Fields(c.versions), c.beta, c.line)
			if published == c.unknown {
				t.Fatalf("published = %v for %q in %q", published, c.using, c.versions)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("using %s of %q: picked %q, and the rule gives %q", c.using, c.versions, got, c.want)
			}
		})
	}
}

// answers stands in for the go command. It says which version the module
// uses, which are published and whether a workspace is in effect, and fails
// the tests against one version if told to. It keeps every command it was
// given with the environment added for it, and what each copy of go.mod it
// was pointed at held when `go get` ran, then writes to the copy as go get
// would.
type answers struct {
	using, versions string
	workspace       string // what `go env GOWORK` prints
	listFails       int    // 1 or 2: that `go list` fails
	failing         string
	lists           int
	commands        [][]string // each as the program name and its arguments
	envs            [][]string // what each was given beside the environment
	copies          []string
}

func (a *answers) run(dir string, env []string, name string, args ...string) (string, error) {
	a.commands = append(a.commands, append([]string{name}, args...))
	a.envs = append(a.envs, env)
	switch args[0] {
	case "list":
		if a.lists++; a.lists == a.listFails {
			return "go: the list could not be had\n", errors.New("exit status 1")
		}
		if a.lists == 1 {
			return a.using + "\n", nil
		}
		return a.versions + "\n", nil
	case "env":
		return a.workspace + "\n", nil
	case "get":
		modfile := strings.TrimPrefix(args[1], "-modfile=")
		data, err := os.ReadFile(modfile)
		if err != nil {
			return "", err
		}
		a.copies = append(a.copies, string(data))
		return "", os.WriteFile(modfile, append(data, "// changed by go get\n"...), 0o644)
	}
	if get := a.commands[len(a.commands)-2]; get[len(get)-1] == module+"@"+a.failing {
		return "--- FAIL: TestTheirs (0.00s)\nFAIL\n", errors.New("exit status 1")
	}
	return "ok\n", nil
}

// moduleDir makes a directory holding a go.mod, and a go.sum if sum is not empty.
func moduleDir(t *testing.T, mod, sum string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0o644); err != nil {
		t.Fatal(err)
	}
	if sum != "" {
		if err := os.WriteFile(filepath.Join(dir, "go.sum"), []byte(sum), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// command runs the command against written answers and returns its exit
// status and what it printed.
func command(t *testing.T, a *answers, dir string, args ...string) (int, string) {
	t.Helper()
	real := run
	run = a.run
	defer func() { run = real }()
	var out strings.Builder
	return candidate(dir, args, &out), out.String()
}

const theirMod = "module example.com/theirs\n\ngo 1.21\n\nrequire github.com/mrjoshuak/go-jpeg2000 v1.6.2\n"

func TestCandidateSaysWhenThereIsNothingToTest(t *testing.T) {
	a := &answers{using: "v1.6.2", versions: "v1.6.1 v1.6.2-rc.1 v1.6.2", workspace: "/work/go.work"}
	status, out := command(t, a, moduleDir(t, theirMod, ""))
	if status != 0 || out != "no candidate newer than v1.6.2\n" {
		t.Errorf("status %d, output %q", status, out)
	}
	if len(a.commands) != 2 {
		t.Errorf("with nothing to test it ran %q, and should only have asked the two lists", a.commands)
	}
}

func TestCandidateTestsEachCandidateAndReportsEach(t *testing.T) {
	a := &answers{using: "v1.6.2", versions: "v1.6.2 v1.6.3-rc.1 v1.7.0-rc.1 v1.7.0-rc.2", failing: "v1.7.0-rc.2"}
	dir := moduleDir(t, theirMod, "their sums\n")
	status, out := command(t, a, dir)
	if want := "v1.6.3-rc.1: ok\n--- FAIL: TestTheirs (0.00s)\nFAIL\nv1.7.0-rc.2: FAIL\n"; status != 1 || out != want {
		t.Errorf("status %d, output %q; want 1 and %q", status, out, want)
	}
	// The commands: the two lists and the workspace asked for, as the module stands; then each candidate
	// fetched and tested, in order, through a go.mod that is not the module's own.
	if len(a.commands) != 7 {
		t.Fatalf("ran %q", a.commands)
	}
	for i := 0; i < 3; i++ {
		if a.envs[i] != nil {
			t.Errorf("%q was asked with %q added to the environment, and is asked of the module as it stands", a.commands[i], a.envs[i])
		}
	}
	// -mod=readonly for the lists: with a vendor directory the go command will not say which versions
	// are published without it, and with -mod=mod it could write to the module's own go.mod.
	for i := 0; i < 2; i++ {
		if list := a.commands[i]; len(list) < 4 || list[1] != "list" || list[2] != "-m" || list[3] != "-mod=readonly" {
			t.Errorf("the go command was asked %q, and needs -mod=readonly to answer beside a vendor directory", list)
		}
	}
	// -retracted for the list of versions: without it the go command leaves a retracted version
	// out, and a module that uses one would be told its version is not a published one.
	if list := strings.Join(a.commands[1], " "); !strings.Contains(list, " -retracted ") || !strings.Contains(list, " -versions ") {
		t.Errorf("the published versions were asked for with %q, and need -retracted to hold a retracted one", list)
	}
	for i, version := range []string{"v1.6.3-rc.1", "v1.7.0-rc.2"} {
		get, test := a.commands[3+2*i], a.commands[4+2*i]
		if len(get) != 4 || get[1] != "get" || get[3] != module+"@"+version {
			t.Errorf("fetching %s ran %q", version, get)
		}
		// -mod=mod for the tests: a vendor directory holds the version in use, not the candidate.
		if len(test) != 5 || test[1] != "test" || test[2] != "-mod=mod" || test[3] != get[2] || test[4] != "./..." {
			t.Errorf("testing %s ran %q after %q", version, test, get)
		}
		// GOWORK=off for both: a workspace would choose the versions whatever the copy says.
		for _, n := range []int{3 + 2*i, 4 + 2*i} {
			if !reflect.DeepEqual(a.envs[n], []string{"GOWORK=off"}) {
				t.Errorf("%q ran with %q added to the environment, and needs GOWORK=off", a.commands[n][:2], a.envs[n])
			}
		}
		modfile := strings.TrimPrefix(get[2], "-modfile=")
		if modfile == get[2] || filepath.Dir(modfile) == dir || filepath.Base(modfile) != "go.mod" {
			t.Errorf("%s was fetched through %q, which is not a copy of go.mod somewhere else", version, get[2])
		}
		if _, err := os.Stat(filepath.Dir(modfile)); !os.IsNotExist(err) {
			t.Errorf("the copies for %s were left behind in %s", version, filepath.Dir(modfile))
		}
	}
	// Each candidate started from the module's go.mod as it is, not from what the one before left.
	if want := []string{theirMod, theirMod}; !reflect.DeepEqual(a.copies, want) {
		t.Errorf("the copies of go.mod held %q", a.copies)
	}
	for name, want := range map[string]string{"go.mod": theirMod, "go.sum": "their sums\n"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Errorf("the module's own %s is %q (%v) after the run, and was %q", name, got, err, want)
		}
	}
}

func TestCandidateSaysFirstThatAWorkspaceIsSetAside(t *testing.T) {
	for workspace, first := range map[string]string{
		"/work/go.work": "workspace /work/go.work set aside: each candidate is tested with this module alone\n",
		"off":           "", // GOWORK=off in the environment: no workspace is in effect
		"":              "",
	} {
		a := &answers{using: "v1.6.2", versions: "v1.6.2 v1.6.3-rc.1", workspace: workspace}
		status, out := command(t, a, moduleDir(t, theirMod, ""))
		if status != 0 || out != first+"v1.6.3-rc.1: ok\n" {
			t.Errorf("go env GOWORK printing %q: status %d, output %q", workspace, status, out)
		}
	}
}

func TestCandidatePassesItsArgumentsToGoTest(t *testing.T) {
	a := &answers{using: "v1.6.2", versions: "v1.6.2 v1.6.3-rc.1 v1.7.0-beta.1 v1.7.0-rc.1"}
	status, out := command(t, a, moduleDir(t, theirMod, ""), "-line", "--", "-race", "./codec/...")
	if status != 0 || out != "v1.6.3-rc.1: ok\n" {
		t.Errorf("-line: status %d, output %q", status, out)
	}
	if got := a.commands[len(a.commands)-1]; len(got) != 6 || got[1] != "test" || got[4] != "-race" || got[5] != "./codec/..." {
		t.Errorf("go test was run as %q", got)
	}
	a = &answers{using: "v1.6.2", versions: "v1.6.2 v1.7.0-beta.1"}
	if status, out := command(t, a, moduleDir(t, theirMod, ""), "-beta"); status != 0 || out != "v1.7.0-beta.1: ok\n" {
		t.Errorf("-beta: status %d, output %q", status, out)
	}
}

func TestCandidateDoesNotGuessFromAVersionThatIsNotPublished(t *testing.T) {
	for _, using := range []string{"v1.6.3-0.20261222101500-2895168a1b2c", "v1.6.2 (replaced)"} {
		a := &answers{using: using, versions: "v1.6.2 v1.6.3-rc.1"}
		status, out := command(t, a, moduleDir(t, theirMod, ""))
		if status != 0 || !strings.Contains(out, using) || !strings.Contains(out, "no candidate chosen") {
			t.Errorf("using %s: status %d, output %q", using, status, out)
		}
		if len(a.commands) != 2 {
			t.Errorf("using %s it went on to run %q", using, a.commands[2:])
		}
	}
}

func TestCandidateStopsWhenTheGoCommandCannotAnswer(t *testing.T) {
	for fails := 1; fails <= 2; fails++ {
		a := &answers{using: "v1.6.2", versions: "v1.6.2 v1.6.3-rc.1", listFails: fails}
		status, out := command(t, a, moduleDir(t, theirMod, ""))
		if status != 2 || !strings.HasPrefix(out, "go: the list could not be had\ncandidate: ") || len(a.commands) != fails {
			t.Errorf("list %d failing: status %d, output %q, commands %q", fails, status, out, a.commands)
		}
	}
	a := &answers{using: "v1.6.2", versions: "v1.6.2 v1.6.3-rc.1"}
	if status, out := command(t, a, moduleDir(t, theirMod, ""), "-nightly"); status != 2 || !strings.Contains(out, "-nightly") || len(a.commands) != 0 {
		t.Errorf("a flag it does not have: status %d, output %q, commands %q", status, out, a.commands)
	}
	// A directory with no go.mod to copy: the candidate fails, with the reason in place of test output.
	status, out := command(t, a, t.TempDir())
	if status != 1 || !strings.HasSuffix(out, "\nv1.6.3-rc.1: FAIL\n") || !strings.Contains(out, "go.mod") {
		t.Errorf("no go.mod: status %d, output %q", status, out)
	}
}

// The one function the tests above replace, run for real on commands that
// need no network.
func TestRunReturnsWhatACommandPrints(t *testing.T) {
	// In the directory it is given: there the go command finds this go.mod and no other.
	dir := moduleDir(t, "module example.com/theirs\n", "")
	out, err := run(dir, nil, "go", "env", "GOMOD")
	if err != nil {
		t.Fatalf("go env GOMOD: %v\n%s", err, out)
	}
	found, err1 := os.Stat(strings.TrimSpace(out))
	made, err2 := os.Stat(filepath.Join(dir, "go.mod"))
	if err1 != nil || err2 != nil || !os.SameFile(found, made) {
		t.Errorf("go env GOMOD in %s printed %q, which is not the go.mod there (%v, %v)", dir, out, err1, err2)
	}
	// With what it is given added to the environment: the go command reports the workspace switched off.
	if out, err := run(dir, []string{"GOWORK=off"}, "go", "env", "GOWORK"); err != nil || strings.TrimSpace(out) != "off" {
		t.Errorf("go env GOWORK with GOWORK=off added printed %q (%v)", out, err)
	}
	if out, err := run(t.TempDir(), nil, "go", "no-such-command"); err == nil || !strings.Contains(out, "no-such-command") {
		t.Errorf("a command that fails returned %q and %v", out, err)
	}
}
