#!/usr/bin/env python3
"""
run.py -- mutation-kill evidence for this repository's codec tests.

WHY THIS EXISTS
---------------
Nearly every codec test in this repository is symmetric: a round trip, one
in-repo implementation checked against another, or a fixture this library
itself produced.  A defect applied identically to the encoder and the decoder
is invisible to all three.  Such a test cannot fail, so it is not evidence of
anything.

This harness measures that instead of asserting it.  It applies one deliberate
defect at a time to the subject code, runs the tests that claim to cover that
code, records whether they failed, and puts the source back.  A test that stays
green under a mutation that genuinely changes the bytes on the wire is vacuous
and needs a real, spec-anchored assertion.

Every mutation carries a `spec` field naming the document and the clause the
mutated value comes from, so "this mutation is wrong" is a citation and not an
opinion.

USAGE
-----
    python3 scripts/mutation/run.py --check              # manifest sanity only
    python3 scripts/mutation/run.py --phase existing     # tests as they were
    python3 scripts/mutation/run.py --phase added        # the new spec anchors
    python3 scripts/mutation/run.py --phase both         # the whole table
    python3 scripts/mutation/run.py --id piz-wenc16-aoffset
    python3 scripts/mutation/run.py --shard 2/4          # the second of four parts
    python3 scripts/mutation/run.py --self-test          # the harness's own check
    python3 scripts/mutation/run.py --convert OLD.json   # old single file to entries

    --json PATH   also write the raw results as JSON

SHARDS
------
One run of the whole manifest takes longer with every entry, so CI runs it as
several jobs at once, each with --shard K/N. The N shards are worked out from
the entries alone, so each job finds its own part and no two overlap: every
entry is in exactly one, and two runs of the same tree agree. They are balanced
on the number of tests the entries name; see shards. --check --shard K/N checks
the whole manifest and says how large that shard is, and runs nothing.

THE MANIFEST
------------
The manifest is the directory scripts/mutation/entries: one file for each
entry, named for its id (nlt-mask-narrow.json), holding that entry as one JSON
object. The harness refuses a file whose name is not its id, an id that
appears twice, and anything in the directory that is not an entry. Entries run
in the order of their ids.

It was one file, scripts/mutation/mutations.json, until every branch that
added an entry collided with every other in it. --convert takes a manifest in
that form and writes the files for the entries the directory does not have. It
leaves alone, and names, any it has whose content differs.

An entry is one deliberate defect, applied by this script and then reverted.
This harness measures which tests are self-referential, instead of taking an
opinion on it. A test is self-referential when it checks this library against
itself, and the way that fails is specific: a defect applied identically to
the encoder and the decoder round-trips perfectly. nltType3 is the sharpest
case — it is ONE function shared by both directions and an involution besides,
so a wrong mask still undoes itself. Each entry records which pre-existing
test survives the defect (the self-referentiality being measured) and which
spec- or cost-anchored test kills it.

  id              stable name, used with --id, and the file's name
  codec           which area this is evidence about
  description     what the defect is, in one line
  spec            the clause or measurement the correct behaviour comes from
  symmetric       true when the defect is applied identically to both
                  directions, which a round trip cannot see by construction
  edits           exact-text replacements; count must match, so a refactor
                  that moves the anchor fails loudly instead of testing nothing
  existing_tests  the tests that claimed to cover this code before the harness
  added_tests     the anchored tests that actually kill the defect
  expect          the measured outcome per phase; run.py exits non-zero on a mismatch

GUARANTEES
----------
* One mutation is live at a time; a mutation may touch several places when the
  defect is by definition symmetric (encoder and decoder together), which is
  the case this harness exists to expose.
* Sources are restored in a `finally`, and again on SIGINT/SIGTERM, so an
  interrupted run does not leave the tree mutated.  `--verify-clean` re-runs
  `git status --porcelain` at the end and fails if anything is left modified.
* A named test has three outcomes under a mutation, and only two are results.
  It ran and failed: the mutation is killed.  It ran and passed: the mutation
  survived.  It did not run: that is an error that names the entry and the
  reason, and is never counted either way.  A test does not run when the
  mutant does not build, when no test has that name, or when a subtest's label
  matches nothing.  `go test` exits 0 for the last two and 1 for the first, so
  the exit status settles none of them: a mutant that did not compile used to
  be counted as killed, and a test that did not exist as survived.
* So a kill needs the test's own "--- FAIL" line, or the run to have stopped
  after go test printed that it started the test or something above it.  A
  survival needs the test's own "--- PASS" line.  Every test and subtest the
  manifest names is also run on the unmutated tree first and has to pass there.
  An entry is exact names, not a pattern: see named_tests.
* A run stopped by the time limit this gives go test is a kill too, and its
  result line says so: "KILLED (time limit, 300 s)". No assertion decided it.
  The mutant hung, or the test waits for a cost it could count or ask of a
  smaller input, and every run of the manifest then waits out the limit.
* The harness checks itself before a full run (self_test): planted entries
  whose mutant does not build, whose test does not exist and whose subtest
  matches nothing each have to come out as an error, beside ones that are
  really killed and really survive.

EXIT STATUS
-----------
0 if every mutation's outcome matched its declared `expect` field, 1 otherwise,
and 1 if any named test did not run.
"""

import argparse
import json
import os
import re
import signal
import subprocess
import sys
import tempfile
import time

REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
ENTRIES = os.path.join(os.path.dirname(os.path.abspath(__file__)), "entries")

_originals = {}  # abs path -> original bytes, for the signal handler


def git_status():
    proc = subprocess.run(["git", "status", "--porcelain"], cwd=REPO,
                          capture_output=True, text=True)
    return proc.stdout.splitlines()


def parse_entries(files):
    """The entries in a list of (file name, text), in the order of their ids,
    and what is wrong with the files: (entries, problems).

    A file's name is its entry's id and ".json". A file that is not named so,
    that does not hold one JSON object, or whose id another file has too is a
    problem and not an entry. Ids that differ only in case count as the same
    id, since a checkout on a case-insensitive file system holds one of them."""
    entries, problems, seen = [], [], {}
    for name, text in files:
        if not name.endswith(".json"):
            problems.append(f"{name}: not an entry; the directory holds <id>.json files and nothing else")
            continue
        try:
            entry = json.loads(text)
        except ValueError as e:
            problems.append(f"{name}: not JSON: {e}")
            continue
        if not isinstance(entry, dict):
            problems.append(f"{name}: holds a JSON {type(entry).__name__}, not one entry")
            continue
        mid = entry.get("id")
        if mid != name[:-len(".json")]:
            problems.append(f"{name}: its id is {mid!r}; the file's name has to be the id and \".json\"")
            continue
        key = mid.casefold()
        if key in seen:
            problems.append(f"{name}: the id {mid!r} appears twice, here and in {seen[key]}")
            continue
        seen[key] = name
        entries.append(entry)
    entries.sort(key=lambda m: m["id"])
    return entries, problems


def load_entries(directory):
    """The entries in a manifest directory, and what is wrong with its files.
    A name that starts with "." is not read: it is the file system's or an
    editor's, not an entry."""
    files = []
    for name in sorted(os.listdir(directory)):
        if name.startswith("."):
            continue
        path = os.path.join(directory, name)
        if not os.path.isfile(path):
            files.append((name + "/", ""))
            continue
        with open(path, "r", encoding="utf-8") as f:
            files.append((name, f.read()))
    return parse_entries(files)


def entry_text(entry):
    """An entry's file, as --convert writes it: the form the single file held
    each entry in, at the left margin."""
    return json.dumps(entry, indent=2, ensure_ascii=False) + "\n"


def convert(old, directory, say=print):
    """Write the entries of a manifest in the old single-file form into the
    directory, for each one it does not have. Returns True unless something
    was refused or an entry the directory has differs from the old file's.

    An entry the directory has already is left as it is, whatever the old file
    says: the old file is a branch's copy from before the split, and the
    directory may have moved on since. One that differs is named, so the
    branch can carry its change over by hand."""
    with open(old, "r", encoding="utf-8") as f:
        data = json.load(f)
    if not isinstance(data, dict) or not isinstance(data.get("mutations"), list):
        say(f"convert: {old} is not a manifest in the old form (an object with a \"mutations\" list)")
        return False
    present, problems = load_entries(directory)
    if problems:
        say(f"convert: {directory} has problems of its own; nothing written")
        for p in problems:
            say("  " + p)
        return False
    have = {m["id"].casefold(): m for m in present}
    refused, ids = [], set()
    for m in data["mutations"]:
        mid = m.get("id") if isinstance(m, dict) else None
        if not isinstance(mid, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", mid):
            refused.append(f"an entry whose id {mid!r} cannot be a file's name")
        elif mid.casefold() in ids:
            refused.append(f"the id {mid!r} appears twice in {old}")
        ids.add(mid.casefold() if isinstance(mid, str) else None)
    if refused:
        say(f"convert: {old} is refused; nothing written")
        for r in refused:
            say("  " + r)
        return False
    written, same, differ = [], [], []
    for m in data["mutations"]:
        there = have.get(m["id"].casefold())
        if there is None:
            with open(os.path.join(directory, m["id"] + ".json"), "x", encoding="utf-8") as f:
                f.write(entry_text(m))
            written.append(m["id"])
        elif there == m:
            same.append(m["id"])
        else:
            fields = sorted(k for k in set(there) | set(m) if there.get(k) != m.get(k))
            differ.append((m["id"], fields))
    rel = os.path.relpath(directory, REPO)
    for mid in written:
        say(f"  wrote    {rel}/{mid}.json")
    for mid, fields in differ:
        say(f"  DIFFERS  {rel}/{mid}.json is not the entry {old} holds (it differs in "
            f"{', '.join(fields)}); left as it is")
    say(f"convert: {len(data['mutations'])} entries in {old}: {len(written)} written, "
        f"{len(same)} here already and the same, {len(differ)} here already and different")
    return not differ


def load_manifest():
    return load_entries(ENTRIES)


def shard_arg(text):
    """The (K, N) of a --shard K/N, which counts from 1."""
    m = re.fullmatch(r"([0-9]{1,6})/([0-9]{1,6})", text)
    if not m or not 1 <= int(m[1]) <= int(m[2]):
        raise argparse.ArgumentTypeError(
            f"{text!r} is not a shard: it is K/N, the K-th of N parts, with K from 1 to N")
    return int(m[1]), int(m[2])


def cost(entry):
    """What an entry is taken to cost: the number of tests it names, over both
    phases.

    Each of them is a go test of its own, and in CI on 2026-12-28 that was what
    the time followed: about two seconds for each, whichever entries they
    belonged to. The exception is a mutant that hangs its test, which costs the
    test's whole timeout, and nothing in an entry says that it will."""
    return sum(t["run"].count("|") + 1
               for phase in ("existing", "added") for t in entry.get(phase + "_tests", []))


def shards(entries, n):
    """The entries in n parts of about equal cost, each in the order of its ids.

    The costliest entry left goes to the part that has the least so far. Ties
    go by id, and then to the lowest-numbered part, so the parts depend on
    nothing but the entries: not on their order here, nor on the machine."""
    parts, load = [[] for _ in range(n)], [0] * n
    for m in sorted(entries, key=lambda m: (-cost(m), m["id"])):
        k = min(range(n), key=lambda i: (load[i], i))
        parts[k].append(m)
        load[k] += cost(m)
    for part in parts:
        part.sort(key=lambda m: m["id"])
    return parts


def check_edits(mutation):
    """Return a list of problems with this mutation's edits, without changing anything."""
    problems = []
    for edit in mutation["edits"]:
        path = os.path.join(REPO, edit["file"])
        if not os.path.exists(path):
            problems.append(f"{edit['file']}: no such file")
            continue
        with open(path, "r", encoding="utf-8") as f:
            text = f.read()
        want = edit.get("count", 1)
        got = text.count(edit["old"])
        if got != want:
            problems.append(
                f"{edit['file']}: anchor text occurs {got} times, manifest says {want}"
            )
        if edit["old"] == edit["new"]:
            problems.append(f"{edit['file']}: mutation is a no-op")
    return problems


def apply_mutation(mutation):
    """Apply every edit. Returns a dict of path -> original text for restoration."""
    saved = {}
    try:
        for edit in mutation["edits"]:
            path = os.path.join(REPO, edit["file"])
            with open(path, "r", encoding="utf-8") as f:
                text = f.read()
            if path not in saved:
                saved[path] = text
                _originals[path] = text
            want = edit.get("count", 1)
            got = text.count(edit["old"])
            if got != want:
                raise RuntimeError(
                    f"{edit['file']}: anchor occurs {got} times, expected {want}"
                )
            text = text.replace(edit["old"], edit["new"])
            with open(path, "w", encoding="utf-8") as f:
                f.write(text)
            saved[path] = saved[path]  # keep the pre-edit text, not the interim one
    except Exception:
        restore(saved)
        raise
    return saved


def restore(saved):
    for path, text in saved.items():
        with open(path, "w", encoding="utf-8") as f:
            f.write(text)
        _originals.pop(path, None)


def _panic_restore(signum, frame):
    for path, text in list(_originals.items()):
        with open(path, "w", encoding="utf-8") as f:
            f.write(text)
    sys.stderr.write("\ninterrupted: sources restored\n")
    sys.exit(130)


RUN_RE = re.compile(r"^=== RUN\s+(\S+)", re.M)
RESULT_RE = re.compile(r"^\s*--- (PASS|FAIL|SKIP):\s+(\S+)", re.M)
# What go test prints for a package whose test binary was not built: the
# compiler's or vet's complaint, and then one of these in place of a result.
NOBUILD_RE = re.compile(r"\[(build|setup) failed\]")


def named_tests(name):
    """The tests a manifest entry names, each as go test prints it.

    An entry names one test, or several joined by "|" for "these together".
    Each is a path: a test function, then the t.Run labels under it separated
    by "/", written as go test prints them (a space in a label is an
    underscore there). A "^" before an element and a "$" after one are
    accepted and add nothing, because every element is matched whole.

    Nothing else is a pattern, and that is the point. go test takes -run as a
    regular expression for each element and matches it anywhere in a name, so
    "TestFoo/c420/RPCL" also runs TestFooBar and the subtest "c420-tiles30",
    and a name that matches nothing runs nothing and exits 0. This harness
    used to hand the entry to -run and read the exit status: a subtest that
    had been renamed, or never existed, was reported as having survived its
    mutation, which is the claim the manifest exists to make, made by a test
    that did not run. So an entry is a list of exact names, and each has to
    show its own result line."""
    names = []
    for alt in name.split("|"):
        elems = []
        for e in alt.strip().split("/"):
            if e.startswith("^"):
                e = e[1:]
            if e.endswith("$"):
                e = e[:-1]
            elems.append(e)
        if not all(elems):
            raise ValueError(f"test name {name!r} has an empty element")
        names.append("/".join(elems))
    return names


def run_pattern(exact):
    """The -run argument that selects one exact test and nothing else."""
    return "/".join("^" + re.sub(r"([\\.+*?()\[\]{}^$|])", r"\\\1", e) + "$" for e in exact.split("/"))


def go_test(pkg, pattern, timeout, goarch, race):
    """Run go test -v for a -run pattern. Returns (exit status, output)."""
    cmd = ["go", "test", pkg]
    # Some defects are only observable to the race detector. A pooled buffer
    # released before the decode that reads from it is one: the ordering is
    # wrong, but Put does not invalidate the slice, so a plain run usually wins
    # the race and reports nothing. Marking such a test race:true is what makes
    # the mutation for it die rather than survive for want of bad luck.
    if race:
        cmd.append("-race")
    cmd += [
        "-run", pattern,
        "-count=1", "-v",
        f"-timeout={timeout}s",
    ]
    env = None
    if goarch:
        env = dict(os.environ, GOARCH=goarch)
    proc = subprocess.run(
        cmd, cwd=REPO, capture_output=True, text=True, timeout=timeout + 60,
        env=env,
    )
    return proc.returncode, proc.stdout + proc.stderr


def first_failure_line(out):
    for line in out.splitlines():
        if ".go:" in line and ("Error" in line or "FAIL" in line or ":" in line):
            return line.strip()
    return ""


def classify(out, returncode, goarch):
    """What a go test run was, before any one test's result is looked for.

    Returns (status, detail) for a run in which no test ran (unrunnable,
    nobuild, notfound), or (None, "") for one that ran tests."""
    # A GOARCH the host cannot execute is not a missing test, and the two look
    # identical from the outside: `go test` for a foreign architecture builds
    # the binary and then fails to run it, so no test name is ever reported.
    # This machine has an emulator and the amd64 CI runner is native, so the
    # difference only appeared on the Linux arm64 runner, where a mutation
    # pinned to amd64 aborted the harness as "no such test".
    if goarch and re.search(r"exec format error|cannot execute|bad CPU type|"
                            r"Exec format error", out):
        return "unrunnable", f"this host cannot execute {goarch} binaries"
    if RUN_RE.search(out):
        return None, ""
    # No test started. If the package did not build, that is why, and it says
    # nothing about any test: the edit left a mutant the compiler or vet
    # refuses, and go test's exit status of 1 is theirs. This used to be read
    # as the tests having failed, so an entry whose edit named a function that
    # had since been deleted was counted as killed, in both phases, by tests
    # that never ran.
    if NOBUILD_RE.search(out):
        why = next((l.strip() for l in out.splitlines() if ".go:" in l), "")
        return "nobuild", "the mutant does not build" + (f": {why}" if why else "")
    if returncode != 0:
        last = out.strip().splitlines()[-1] if out.strip() else ""
        return "notfound", f"go test exited {returncode} before any test ran" + (f": {last}" if last else "")
    return "notfound", "go test ran no test matching this name"


# What go test prints when its -timeout ends a run.
TIMED_OUT_RE = re.compile(r"^panic: test timed out after ", re.M)

# The -timeout of each test run under a mutation, in seconds.
TIME_LIMIT = 300


def run_one(pkg, exact, timeout, goarch, race):
    """Run one exact test. Returns (status, detail); see run_test."""
    returncode, out = go_test(pkg, run_pattern(exact), timeout, goarch, race)
    status, detail = classify(out, returncode, goarch)
    if status:
        return status, detail
    results = {n: st for st, n in RESULT_RE.findall(out)}
    own = results.get(exact)
    if own == "FAIL":
        return "fail", first_failure_line(out)
    if own == "SKIP":
        return "skip", "the test skipped itself"
    parts = exact.split("/")
    path = ["/".join(parts[:k]) for k in range(1, len(parts) + 1)]
    started = set(RUN_RE.findall(out))
    if (returncode != 0 and TIMED_OUT_RE.search(out) and any(p in started for p in path)
            and not any(results.get(p) == "FAIL" for p in path)):
        return "limit", f"time limit, {timeout} s"
    if own == "PASS":
        # Its own assertions held. A parent that failed in its own right, or
        # a process that died afterwards, still means the mutation was seen.
        if returncode != 0:
            return "fail", first_failure_line(out)
        return "pass", ""
    # No result line of its own. It is a kill if something above it failed,
    # or if the run stopped (a panic, a timeout, an exit) after go test had
    # printed that it started this test or something above it: the mutation
    # was reached and the run did not get through it. Otherwise the test was
    # not there to run, and nothing may be concluded from the exit status.
    if any(results.get(p) == "FAIL" for p in path[:-1]):
        return "fail", first_failure_line(out) or f"a test above {exact} failed before it was reached"
    if returncode != 0 and any(p in started for p in path):
        return "fail", first_failure_line(out) or f"the run stopped inside {exact}"
    return "notrun", f"go test printed no result for {exact}"


def run_test(pkg, name, timeout=TIME_LIMIT, goarch=None, race=False):
    """Run the tests one manifest entry names. Returns (status, detail) where
    status is pass | fail | limit | skip | notrun | notfound | nobuild |
    unrunnable.

    pass means every named test printed its own "--- PASS" line, and fail
    that one of them failed or the run stopped inside it. limit is the last of
    these where it was the timeout that stopped it and no test failed: a kill
    too, and one that no assertion decided. The rest are not
    results: skip, notrun and notfound mean a named test did not run, and
    nobuild that nothing could, because the mutant did not compile. The
    caller reports each of those as an error.

    goarch runs the test under a different GOARCH. Architecture-specific
    code is invisible to a harness that only builds the host's: a mutation
    whose effect needs a 32-bit int changes nothing a 64-bit test run can see,
    and would be reported as survived-by-everything rather than as not-run. A
    test listed with a goarch runs there instead, which on a machine that
    cannot execute that architecture is reported as such and not as a
    result."""
    worst = ("pass", "")
    rank = {"pass": 0, "limit": 1, "fail": 2}
    for exact in named_tests(name):
        status, detail = run_one(pkg, exact, timeout, goarch, race)
        if status not in rank:
            return status, detail
        if rank[status] > rank[worst[0]]:
            worst = (status, detail)
    return worst


def manifest_problems(mutations):
    """What is wrong with the manifest that reading the tree shows: an edit
    whose anchor is not there, and a test function that is not defined.

    A test named in the manifest that does not exist runs nothing, and nothing
    is not killed, so it used to read as "the pre-existing tests survived this
    defect": the exact claim the harness is here to make, asserted from a test
    that never ran. This is how TestDecodeRGBA, which does not exist,
    certified the RGBA reader for one commit."""
    problems = []
    for m in mutations:
        for p in check_edits(m):
            problems.append(f"{m['id']}: {p}")
    sources = {}
    for m in mutations:
        for phase in ("existing", "added"):
            for t in m.get(phase + "_tests", []):
                if t["pkg"] not in sources:
                    found = []
                    for root, _dirs, files in os.walk(os.path.join(REPO, t["pkg"].lstrip("./"))):
                        for fn in files:
                            if fn.endswith("_test.go"):
                                with open(os.path.join(root, fn), "r", encoding="utf-8") as fh:
                                    found.append(fh.read())
                    sources[t["pkg"]] = found
                try:
                    exact_names = named_tests(t["run"])
                except ValueError as e:
                    problems.append(f"{m['id']}: {phase} test: {e}")
                    continue
                for exact in exact_names:
                    # A subtest path names the parent function and then a
                    # t.Run label, which is not a Go declaration; only the
                    # parent can be checked for existence here. The labels
                    # are checked by running them: see check_unmutated.
                    alt = exact.split("/")[0]
                    if not any(("func " + alt + "(") in src for src in sources[t["pkg"]]):
                        problems.append(
                            f"{m['id']}: {phase} test {alt} is not defined in {t['pkg']}")
    return problems


def check_unmutated(mutations, say=print):
    """Every test the manifest names has to pass before anything is mutated.

    Returns a list of problems. A test that fails on the unmutated tree makes
    "killed" mean nothing, and one that does not run there, or skips itself,
    makes "survived" mean nothing. One run per package covers every name in
    it; a test pinned to another GOARCH or to the race detector is run the
    way its mutation will run it."""
    groups = {}
    for m in mutations:
        for phase in ("existing", "added"):
            for t in m.get(phase + "_tests", []):
                key = (t["pkg"], t.get("goarch"), bool(t.get("race")))
                for exact in named_tests(t["run"]):
                    groups.setdefault(key, {}).setdefault(exact, set()).add(m["id"])
    problems = []
    for (pkg, goarch, race), names in sorted(groups.items(), key=lambda kv: (kv[0][0], str(kv[0][1]), kv[0][2])):
        tops = sorted({n.split("/")[0] for n in names})
        returncode, out = go_test(pkg, "^(" + "|".join(tops) + ")$", 900, goarch, race)
        status, detail = classify(out, returncode, goarch)
        if status == "notfound" and goarch:
            # As in the mutation loop: the functions exist, so nothing having
            # run under a foreign GOARCH is a binary this host cannot execute.
            status, detail = "unrunnable", f"this host cannot execute {goarch} binaries"
        if status == "unrunnable":
            say(f"   ARCH    {pkg}: {detail}; {len(names)} test(s) pinned to {goarch} are not checked here")
            continue
        if status:
            who = ", ".join(sorted({i for ids in names.values() for i in ids}))
            problems.append(f"{pkg}: the tests the manifest names do not run on the unmutated tree: {detail} (named by {who})")
            continue
        results = {n: st for st, n in RESULT_RE.findall(out)}
        for exact in sorted(names):
            got = results.get(exact)
            if got == "PASS":
                continue
            who = ", ".join(sorted(names[exact]))
            if got is None:
                problems.append(f"{pkg} {exact}: did not run on the unmutated tree (named by {who})")
            elif got == "SKIP":
                problems.append(f"{pkg} {exact}: skips itself on the unmutated tree (named by {who})")
            else:
                problems.append(f"{pkg} {exact}: fails on the unmutated tree (named by {who})")
    return problems


def run_mutations(mutations, phases, say=print, timeout=TIME_LIMIT):
    """Apply each mutation and run the tests it names, each for up to timeout
    seconds.

    Returns (rows, errors). A row is one named test that ran, with whether it
    killed the mutation. An error is one that did not run, with the entry and
    the reason; it is in no row, so it can be neither a kill nor a survival."""
    rows, errors = [], []
    for m in mutations:
        entries = []
        for phase in phases:
            for t in m.get(phase + "_tests", []):
                entries.append((phase, t))
        if not entries:
            continue
        say(f"\n== {m['id']} ({m['codec']}) -- {m['description']}")
        saved = apply_mutation(m)
        try:
            for phase, t in entries:
                status, detail = run_test(t["pkg"], t["run"], timeout, goarch=t.get("goarch"),
                                          race=bool(t.get("race")))
                # Every test name in the manifest is verified against the
                # source before any mutation is applied, so a name that reports
                # notfound at run time under a foreign GOARCH cannot be a
                # missing test — it is a binary this host cannot execute. That
                # reasoning is used rather than matching an error string,
                # because the string could not be observed from here: this
                # machine has an emulator and the amd64 runner is native, so
                # the case only arises on the Linux arm64 runner.
                if status == "notfound" and t.get("goarch"):
                    status = "unrunnable"
                    detail = f"this host cannot execute {t['goarch']} binaries"
                if status == "unrunnable":
                    # Reported rather than counted, and not silently: the other
                    # architecture's job runs this one natively, and a mutation
                    # that is quietly skipped everywhere is a mutation that
                    # verifies nothing.
                    say(f"   ARCH    {phase:8s} {t['pkg']} {t['run']}: {detail}, "
                        f"verified by the {t.get('goarch')} job")
                    continue
                if status not in ("pass", "fail", "limit"):
                    # Not a result. The mutant did not build, or the test did
                    # not run, or it skipped itself: nothing looked at the
                    # mutation, and either verdict would be a claim about a
                    # test that never ran.
                    say(f"   ERROR   {phase:8s} {t['pkg']} {t['run']}: {detail}")
                    errors.append(f"{m['id']}: {phase} test {t['run']} in {t['pkg']}: {detail}")
                    continue
                killed = status in ("fail", "limit")
                rows.append({
                    "mutation": m["id"],
                    "codec": m["codec"],
                    "phase": phase,
                    "pkg": t["pkg"],
                    "test": t["run"],
                    "status": status,
                    "killed": killed,
                    "detail": detail,
                })
                verdict = f"KILLED ({detail})" if status == "limit" else "KILLED " if killed else "       "
                say(f"   {verdict} {phase:8s} {t['pkg']} {t['run']}")
        finally:
            restore(saved)
    return rows, errors


# ---- the harness's own check ------------------------------------------------
#
# A one-function module and the entries planted against it. The first three
# are results and have to come out as results. So is the fourth, which the time
# limit stops, and its result line has to say so. The last three are the ways a
# named test does not run, and each has to come out as an error that names the
# entry and says why.

SELF_FILES = {
    "go.mod": "module selftest\n\ngo 1.21\n",
    "double.go": "package selftest\n\n// Double is what the planted mutations change.\n"
                 "func Double(x int) int {\n\treturn x * 2\n}\n",
    "double_test.go": "package selftest\n\nimport \"testing\"\n\n"
                      "func TestDouble(t *testing.T) {\n"
                      "\tt.Run(\"small\", func(t *testing.T) {\n"
                      "\t\tif got := Double(2); got != 4 {\n"
                      "\t\t\tt.Fatalf(\"Double(2) = %d\", got)\n"
                      "\t\t}\n"
                      "\t})\n"
                      "}\n\n"
                      "func TestUnrelated(t *testing.T) {}\n",
}

# The time limit of the planted entries, in seconds. The fourth waits it out.
SELF_TIME_LIMIT = 5

# (what the case shows, the text that replaces "return x * 2", the test named,
#  the outcome wanted, and a phrase: for an error one its reason has to carry,
#  for a kill what its result line has to say it was, None for a plain one)
SELF_CASES = [
    ("a mutant its test fails on is killed",
     "return x * 3", "TestDouble/small", "killed", None),
    ("a mutant its test passes on survives",
     "return x * 3", "TestUnrelated", "survived", None),
    ("a mutant that stops the run inside its test is killed",
     "panic(\"planted\")", "TestDouble/small", "killed", None),
    ("a mutant that never returns is killed, by the time limit",
     "for {\n\t}", "TestDouble/small", "killed", f"KILLED (time limit, {SELF_TIME_LIMIT} s) "),
    ("a mutant that does not build is an error",
     "return x * plantedAndUndefined", "TestDouble/small", "error", "does not build"),
    ("a test that does not exist is an error",
     "return x * 3", "TestMissing", "error", "is not defined"),
    ("a subtest that matches nothing is an error",
     "return x * 3", "TestDouble/large", "error", "did not run"),
]


def judge(mutations, phases, say=print, timeout=TIME_LIMIT):
    """The whole of what the harness concludes about some entries: (rows,
    errors). An entry the manifest checks or the unmutated run reject is an
    error before any mutation is applied."""
    errors = manifest_problems(mutations)
    if errors:
        return [], errors
    errors = check_unmutated(mutations, say)
    if errors:
        return [], errors
    return run_mutations(mutations, phases, say, timeout)


# Planted manifest files: (file name, text, the phrase the problem with it has
# to carry, or None for a file that is an entry).
SELF_FILES_MANIFEST = [
    ("a-b.json", '{"id": "a-b"}', None),
    ("a.json", '{"id": "a"}', None),
    ("c.json", '{"id": "c"}', None),
    ("b.json", '{"id": "c"}', "the file's name has to be the id"),
    ("c.json", '{"id": "c"}', "appears twice"),
    ("C.json", '{"id": "C"}', "appears twice"),
    ("notes.txt", "", "not an entry"),
    ("d.json", "{", "not JSON"),
    ("e.json", "[]", "not one entry"),
]


def self_test_manifest(say=print):
    """Check the reading of the manifest directory and --convert against
    planted files. Returns True if each came out as it has to."""
    ok = True
    entries, problems = parse_entries([(n, t) for n, t, _ in SELF_FILES_MANIFEST])
    if [m["id"] for m in entries] != ["a", "a-b", "c"]:
        ok = False
        say(f"self-test: the entries are a, a-b and c, in that order: NOT SO, {[m['id'] for m in entries]}")
    planted = [(n, phrase) for n, _, phrase in SELF_FILES_MANIFEST if phrase]
    if len(problems) != len(planted) or not all(
            p.startswith(n + ":") and phrase in p for (n, phrase), p in zip(planted, problems)):
        ok = False
        say(f"self-test: each planted file is refused with its reason: NOT SO, {problems}")
    quiet = lambda *a, **k: None
    with tempfile.TemporaryDirectory(prefix="mutation-selftest-") as tmp:
        directory = os.path.join(tmp, "entries")
        os.mkdir(directory)
        for mid, x in (("a", 1), ("b", 1)):
            with open(os.path.join(directory, mid + ".json"), "w", encoding="utf-8") as f:
                f.write(entry_text({"id": mid, "x": x}))
        old = os.path.join(tmp, "mutations.json")
        with open(old, "w", encoding="utf-8") as f:
            json.dump({"_comment": [], "mutations": [{"id": "a", "x": 1}, {"id": "b", "x": 2},
                                                     {"id": "c", "x": 3}]}, f)
        lines = []
        first = convert(old, directory, lines.append)
        got = {}
        for mid in ("a", "b", "c"):
            with open(os.path.join(directory, mid + ".json"), encoding="utf-8") as f:
                got[mid] = json.load(f)
        if (first or got != {"a": {"id": "a", "x": 1}, "b": {"id": "b", "x": 1}, "c": {"id": "c", "x": 3}}
                or not any("DIFFERS" in l and "/b.json" in l and "(it differs in x)" in l for l in lines)):
            ok = False
            say(f"self-test: --convert writes c, leaves a and b, and names b as different: NOT SO, {lines}")
        with open(old, "w", encoding="utf-8") as f:
            json.dump({"mutations": [{"id": "d"}, {"id": "d"}]}, f)
        if convert(old, directory, quiet) or os.path.exists(os.path.join(directory, "d.json")):
            ok = False
            say("self-test: --convert refuses an old file with an id in it twice: NOT SO")
    if ok:
        say(f"self-test: the manifest refuses a file that is not an entry or whose id is wrong or twice, "
            f"and --convert writes only what is missing ({len(SELF_FILES_MANIFEST)} planted files)")
    return ok


def self_test_shards(say=print):
    """Check that the shards of the manifest as it stands are a partition of it.
    Returns True if they are.

    An entry in no shard would be one CI never runs, with every job green, so
    this is asked of the entries on disk and not of planted ones."""
    ok = True
    entries, _ = load_manifest()
    want = [m["id"] for m in entries]
    for n in range(1, 9):
        parts = [[m["id"] for m in part] for part in shards(entries, n)]
        got = sorted(mid for part in parts for mid in part)
        if len(parts) != n or got != want:
            ok = False
            missing = sorted(set(want) - set(got))
            twice = sorted({mid for mid in got if got.count(mid) > 1})
            say(f"self-test: {n} shards hold every entry once: NOT SO. {len(parts)} shards, "
                f"missing {missing}, more than once {twice}")
        if parts != [[m["id"] for m in part] for part in shards(entries[::-1], n)]:
            ok = False
            say(f"self-test: {n} shards do not depend on the order the entries are read in: NOT SO")
    for text in ("0/4", "5/4", "0/0", "-1/4", "1/", "1/4/2", "4", "x", ""):
        try:
            shard_arg(text)
        except argparse.ArgumentTypeError:
            continue
        ok = False
        say(f"self-test: --shard {text!r} is refused: NOT SO")
    if shard_arg("1/4") != (1, 4) or shard_arg("4/4") != (4, 4):
        ok = False
        say("self-test: --shard 1/4 and 4/4 are the first and the last of four: NOT SO")
    if ok:
        say(f"self-test: for 1 to 8 shards, each of the {len(want)} entries is in exactly one")
    return ok


def self_test(say=print):
    """Run the planted entries through judge. Returns True if each came out as
    it has to."""
    global REPO
    ok = self_test_manifest(say)
    ok = self_test_shards(say) and ok
    repo = REPO
    with tempfile.TemporaryDirectory(prefix="mutation-selftest-") as tmp:
        for name, text in SELF_FILES.items():
            with open(os.path.join(tmp, name), "w", encoding="utf-8") as f:
                f.write(text)
        REPO = tmp
        try:
            for n, (what, new, test, want, phrase) in enumerate(SELF_CASES):
                entry = {
                    "id": f"self-test-{n}", "codec": "self", "description": what,
                    "edits": [{"file": "double.go", "old": "return x * 2", "new": new}],
                    "existing_tests": [], "added_tests": [{"pkg": "./", "run": test}],
                }
                lines = []
                rows, errors = judge([entry], ["added"], lines.append, SELF_TIME_LIMIT)
                said = [l for l in lines if l.startswith("   KILLED")]
                if want == "error":
                    good = (not rows and len(errors) == 1
                            and entry["id"] in errors[0] and phrase in errors[0])
                else:
                    good = (not errors and len(rows) == 1
                            and rows[0]["killed"] == (want == "killed")
                            and len(said) == (want == "killed")
                            and all((phrase or "KILLED  ") in l for l in said))
                if not good:
                    ok = False
                    say(f"self-test: {what}: NOT SO. It gave "
                        f"{[('killed' if r['killed'] else 'survived') for r in rows]}, the lines {said} "
                        f"and the errors {errors}")
        finally:
            REPO = repo
    if ok:
        say(f"self-test: the harness tells a kill, a survival and a test that did not run apart "
            f"({len(SELF_CASES)} planted entries)")
    return ok


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--phase", choices=["existing", "added", "both"], default="both")
    ap.add_argument("--id", action="append", help="run only these mutation ids")
    ap.add_argument("--shard", type=shard_arg, metavar="K/N",
                    help="run only the K-th of N parts of the manifest, counting from 1")
    ap.add_argument("--check", action="store_true", help="validate the manifest only")
    ap.add_argument("--self-test", action="store_true", help="check the harness itself, and nothing else")
    ap.add_argument("--convert", metavar="OLD",
                    help="write the entries of a manifest in the old single-file form that "
                         "scripts/mutation/entries does not have, and nothing else")
    ap.add_argument("--json", help="write raw results here")
    ap.add_argument("--verify-clean", action="store_true",
                    help="fail if the tree differs from how the run found it")
    args = ap.parse_args()
    if args.shard and args.id:
        ap.error("--shard is a part of the whole manifest and --id names entries: give one of them")

    if args.self_test:
        sys.exit(0 if self_test() else 1)
    if args.convert:
        sys.exit(0 if convert(args.convert, ENTRIES) else 1)

    before_status = git_status()

    signal.signal(signal.SIGINT, _panic_restore)
    signal.signal(signal.SIGTERM, _panic_restore)

    mutations, problems = load_manifest()
    if problems:
        print("MANIFEST PROBLEMS")
        for p in problems:
            print("  " + p)
        sys.exit(1)
    if args.id:
        wanted = set(args.id)
        mutations = [m for m in mutations if m["id"] in wanted]
        missing = wanted - {m["id"] for m in mutations}
        if missing:
            sys.exit(f"unknown mutation id(s): {', '.join(sorted(missing))}")

    problems = manifest_problems(mutations)
    if problems:
        print("MANIFEST PROBLEMS")
        for p in problems:
            print("  " + p)
        sys.exit(1)
    print(f"manifest: {len(mutations)} mutations, all anchor texts and test names found")
    total = len(mutations)
    if args.shard:
        k, n = args.shard
        if n > total:
            # Some shard would be empty, and it would pass by running nothing.
            sys.exit(f"--shard {k}/{n}: there are only {total} entries to divide")
        tests = sum(map(cost, mutations))
        mutations = shards(mutations, n)[k - 1]
        print(f"shard {k}/{n}: {len(mutations)} of {total} entries, "
              f"naming {sum(map(cost, mutations))} of {tests} tests")
    if args.check:
        return

    # A full run is only worth what the harness can tell apart, so it shows
    # that first. A run of chosen entries is someone iterating on those.
    if not args.id and not self_test():
        sys.exit(1)

    phases = ["existing", "added"] if args.phase == "both" else [args.phase]
    started = time.time()

    # Reading the source finds a test function. It does not find a subtest,
    # and it does not show that a test runs to a result. Both are settled by
    # running every named test once before anything is mutated.
    problems = check_unmutated(mutations)
    if problems:
        print("TESTS THE MANIFEST NAMES THAT DO NOT PASS UNMUTATED")
        for p in problems:
            print("  " + p)
        sys.exit(1)
    print("every test the manifest names ran and passed on the unmutated tree")

    rows, errors = run_mutations(mutations, phases)

    # ---- table -------------------------------------------------------------
    print("\n")
    print("| codec | mutation | test | phase | killed? |")
    print("| ----- | -------- | ---- | ----- | ------- |")
    for r in rows:
        print(f"| {r['codec']} | {r['mutation']} | {r['test']} | {r['phase']} | {'yes' if r['killed'] else 'no'} |")

    # ---- per-mutation verdict against the declaration -----------------------
    print("\nper-mutation verdict (a mutation is killed if ANY test covering it fails)")
    bad = 0
    by_id = {m["id"]: m for m in mutations}
    for phase in phases:
        print(f"\n  phase: {phase}")
        for mid, m in by_id.items():
            phase_rows = [r for r in rows if r["mutation"] == mid and r["phase"] == phase]
            if any(e.startswith(f"{mid}: {phase} test ") for e in errors):
                # Counted below, with the reason. An entry one of whose tests
                # did not run has no verdict for this phase.
                print(f"    ERROR     {mid:28s}  a test it names did not run")
                continue
            if not phase_rows:
                continue
            killed = any(r["killed"] for r in phase_rows)
            expect = m.get("expect", {}).get(phase)
            ok = expect is None or (expect == ("killed" if killed else "survived"))
            if not ok:
                bad += 1
            print(f"    {'KILLED  ' if killed else 'SURVIVED'}  {mid:28s}"
                  f"  expected {expect or '(unstated)'}"
                  f"{'' if ok else '   <-- MISMATCH'}")

    # Counted from the results and not from the list, so that an entry nothing
    # was run for is not said to have run.
    part = ""
    if args.shard:
        ran = len({r["mutation"] for r in rows})
        part = f"; shard {args.shard[0]}/{args.shard[1]} ran {ran} of {total} entries"
    print(f"\n{len(rows)} test runs in {time.time() - started:.0f}s{part}")

    if errors:
        print(f"\nTESTS THAT DID NOT RUN ({len(errors)}): none of these is a kill or a survival")
        for e in errors:
            print("  " + e)

    if args.json:
        with open(args.json, "w", encoding="utf-8") as f:
            json.dump(rows, f, indent=2)
        print(f"raw results: {args.json}")

    if args.verify_clean:
        # The question is not whether the tree is clean -- a working tree may
        # legitimately have edits in it -- but whether this run left anything
        # behind. So the comparison is against how the run found it.
        after_status = git_status()
        if after_status != before_status:
            print("\nNOT CLEAN -- this run changed the working tree:")
            for line in sorted(set(after_status) ^ set(before_status)):
                print("  " + line)
            sys.exit(1)
        print("\ngit status is byte-for-byte what it was before the run "
              f"({len(before_status)} pre-existing entries, unchanged)")

    sys.exit(1 if bad or errors else 0)


def under_a_fuse(name):
    """Start this script again under scripts/fused unless a fuse is around it.

    Nothing here runs without one: every build, test binary, helper and oracle
    this starts is one tree of processes, held to a ceiling on what it holds
    and on how long it runs. scripts/fused says what it watches and why that
    is not the resident size. It sets FUSED, to its two ceilings, for what it
    runs, so a fuse that is there already is not doubled."""
    if re.fullmatch(r"[0-9]+:[0-9]+", os.environ.get("FUSED", "")):
        return
    fused = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "fused")
    os.execv(sys.executable, [sys.executable, fused, "--for", name, "--", sys.executable] + sys.argv)


if __name__ == "__main__":
    under_a_fuse("mutation")
    main()
