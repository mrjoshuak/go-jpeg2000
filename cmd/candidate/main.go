// Command candidate tests the module in the current directory against the
// release candidates of go-jpeg2000 that it does not use yet.
//
//	go run github.com/mrjoshuak/go-jpeg2000/cmd/candidate@beta [-beta] [-line] [-- arguments for go test]
//
// @beta is a branch that sits on the newest beta or candidate, so this
// command is there before the first release that holds it.
//
// A release of go-jpeg2000 is the commit of its last candidate, vX.Y.Z-rc.N,
// with nothing added. A module that runs its own tests against each candidate
// has therefore tested every release before it is one. For the minor line the
// module uses and for each later one, this takes the newest candidate whose
// release is not out yet and runs "go test ./..." against it, on copies of
// go.mod and go.sum, so the module's own are left as they are. It prints a
// line for each candidate and exits 1 if the tests failed against any.
//
// The run is of this module alone, against what the candidate brings. A
// go.work workspace is set aside for it (GOWORK=off), and says so in the
// first line; a vendor directory is not used (-mod=readonly to ask for the
// versions, -mod=mod to test). Neither is changed.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const module = "github.com/mrjoshuak/go-jpeg2000"

// run runs a command in dir, with env added to the environment, and returns
// everything it printed. Nothing else here starts a process, so a test can
// put written answers in its place.
var run = func(dir string, env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func main() { os.Exit(candidate(".", os.Args[1:], os.Stdout)) }

// candidate is the command: dir holds the module to test, args are the
// command line, and what it returns is the exit status.
func candidate(dir string, args []string, w io.Writer) int {
	flags := flag.NewFlagSet("candidate", flag.ContinueOnError)
	flags.SetOutput(w)
	beta := flags.Bool("beta", false, "test betas, vX.Y.Z-beta.N, as well as candidates: while a release is in beta they are all it has")
	line := flags.Bool("line", false, "keep to the minor line the module uses")
	if flags.Parse(args) != nil {
		return 2
	}
	test := flags.Args()
	if len(test) == 0 {
		test = []string{"./..."}
	}
	// Two questions for the go command: the version in use, and every one published, in order.
	// -mod=readonly because a vendor directory cannot answer the second, and nothing may be written.
	// -retracted because the list leaves a retracted version out without it, and a module on
	// one is the module that most needs the next candidate.
	out, err := run(dir, nil, "go", "list", "-m", "-mod=readonly", "-f", "{{.Version}}{{if .Replace}} (replaced){{end}}", module)
	using := strings.TrimSpace(out)
	if err == nil {
		out, err = run(dir, nil, "go", "list", "-m", "-mod=readonly", "-retracted", "-versions", "-f", "{{range .Versions}}{{.}} {{end}}", module)
	}
	if err != nil {
		fmt.Fprintf(w, "%scandidate: go list did not say which version of %s this module uses and which are published\n", out, module)
		return 2
	}
	picked, published := pick(using, strings.Fields(out), *beta, *line)
	if !published {
		fmt.Fprintf(w, "%q is not a published version of %s (a pseudo-version, or a replace): no candidate chosen\n", using, module)
		return 0
	}
	if len(picked) == 0 {
		fmt.Fprintf(w, "no candidate newer than %s\n", using)
		return 0
	}
	// A workspace decides which versions are built whatever a go.mod says, the copy included.
	if work, _ := run(dir, nil, "go", "env", "GOWORK"); strings.TrimSpace(work) != "" && strings.TrimSpace(work) != "off" {
		fmt.Fprintf(w, "workspace %s set aside: each candidate is tested with this module alone\n", strings.TrimSpace(work))
	}
	status := 0
	for _, version := range picked {
		out, err := try(dir, version, test)
		if err == nil {
			fmt.Fprintf(w, "%s: ok\n", version)
			continue
		}
		if out == "" {
			out = err.Error() + "\n"
		}
		fmt.Fprintf(w, "%s%s: FAIL\n", out, version)
		status = 1
	}
	return status
}

// pick chooses the versions worth testing for a module that uses version
// using. versions is every published version in the order go list gives,
// earliest first, and that order is the only one used here. For the minor
// line in use and for each later one it takes the newest candidate, or beta
// if beta is set, that comes after using and whose release is not in the
// list; with line it keeps to the line in use. published is false if using is
// not in the list, and then nothing is chosen.
func pick(using string, versions []string, beta, line bool) (picked []string, published bool) {
	released := map[string]bool{}
	at := -1
	for i, v := range versions {
		released[v] = true
		if v == using {
			at = i
		}
	}
	if at < 0 {
		return nil, false
	}
	own, _, _ := strings.Cut(using, "-")
	last := "" // the minor line of the version picked last
	for _, v := range versions[at+1:] {
		release, suffix, pre := strings.Cut(v, "-")
		if !pre || released[release] || !(strings.HasPrefix(suffix, "rc.") || beta && strings.HasPrefix(suffix, "beta.")) {
			continue
		}
		if line && minor(release) != minor(own) {
			continue
		}
		// Later in the list is newer, so a later version of a line takes the place of an earlier one.
		if minor(release) == last {
			picked[len(picked)-1] = v
			continue
		}
		picked, last = append(picked, v), minor(release)
	}
	return picked, true
}

// minor is the minor line of a release, with its dot: "v1.6." for "v1.6.3".
func minor(release string) string {
	return release[:strings.LastIndex(release, ".")+1]
}

// try runs the tests of the module in dir against one version of this module
// and returns what the go command printed. It works on copies of go.mod and
// go.sum in a directory of its own, which -modfile points the go command at.
// The copy is all that may decide the versions: no workspace, and for the
// tests no vendor directory, which the copy no longer matches. go get has no
// -mod flag and never reads one.
func try(dir, version string, test []string) (string, error) {
	tmp, err := os.MkdirTemp("", "candidate-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil {
			err = os.WriteFile(filepath.Join(tmp, name), data, 0o644)
		}
		if err != nil && !(name == "go.sum" && errors.Is(err, fs.ErrNotExist)) {
			return "", err
		}
	}
	alone := []string{"GOWORK=off"}
	modfile := "-modfile=" + filepath.Join(tmp, "go.mod")
	if out, err := run(dir, alone, "go", "get", modfile, module+"@"+version); err != nil {
		return out, err
	}
	return run(dir, alone, "go", append([]string{"test", "-mod=mod", modfile}, test...)...)
}
