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

    --json PATH   also write the raw results as JSON

GUARANTEES
----------
* One mutation is live at a time; a mutation may touch several places when the
  defect is by definition symmetric (encoder and decoder together), which is
  the case this harness exists to expose.
* Sources are restored in a `finally`, and again on SIGINT/SIGTERM, so an
  interrupted run does not leave the tree mutated.  `--verify-clean` re-runs
  `git status --porcelain` at the end and fails if anything is left modified.
* A test that does not run is reported as an error, never as "survived":
  `go test -run` exits 0 when its pattern matches nothing. That holds for a
  subtest as much as for a function. Every test and subtest the manifest names
  is run on the unmutated tree first and has to print its own "--- PASS" line,
  and under a mutation a name with no result line of its own is an error
  unless something above it failed. An entry is exact names, not a pattern:
  see named_tests.

EXIT STATUS
-----------
0 if every mutation's outcome matched its declared `expect` field, 1 otherwise.
"""

import argparse
import json
import os
import re
import signal
import subprocess
import sys
import time

REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
MANIFEST = os.path.join(os.path.dirname(os.path.abspath(__file__)), "mutations.json")

_originals = {}  # abs path -> original bytes, for the signal handler


def git_status():
    proc = subprocess.run(["git", "status", "--porcelain"], cwd=REPO,
                          capture_output=True, text=True)
    return proc.stdout.splitlines()


def load_manifest():
    with open(MANIFEST, "r", encoding="utf-8") as f:
        return json.load(f)["mutations"]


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

    Returns (status, detail) for a run that says nothing about a test
    (unrunnable, buildfail, notfound), or (None, "") for one that ran tests."""
    # A GOARCH the host cannot execute is not a missing test, and the two look
    # identical from the outside: `go test` for a foreign architecture builds
    # the binary and then fails to run it, so no test name is ever reported.
    # This machine has an emulator and the amd64 CI runner is native, so the
    # difference only appeared on the Linux arm64 runner, where a mutation
    # pinned to amd64 aborted the harness as "no such test".
    if goarch and re.search(r"exec format error|cannot execute|bad CPU type|"
                            r"Exec format error", out):
        return "unrunnable", f"this host cannot execute {goarch} binaries"
    if "build failed" in out or "cannot use" in out or "[build failed]" in out:
        if not RUN_RE.search(out):
            return "buildfail", out.strip().splitlines()[-1] if out.strip() else ""
    if not RUN_RE.search(out):
        return "notfound", "go test ran no test matching this name"
    return None, ""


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
    if own == "PASS":
        # Its own assertions held. A parent that failed in its own right, or
        # a process that died afterwards, still means the mutation was seen.
        if returncode != 0:
            return "fail", first_failure_line(out)
        return "pass", ""
    # No result line of its own. If something above it failed, or the process
    # died, the mutation stopped the run before this test was reached, and
    # that is a kill. If everything above it passed, the test was not there to
    # run, and nothing may be concluded from the exit status.
    parts = exact.split("/")
    above = [results.get("/".join(parts[:k])) for k in range(1, len(parts))]
    if "FAIL" in above or returncode != 0:
        return "fail", first_failure_line(out) or f"the run stopped before {exact} was reached"
    return "notrun", f"go test printed no result for {exact}"


def run_test(pkg, name, timeout=300, goarch=None, race=False):
    """Run the tests one manifest entry names. Returns (status, detail) where
    status is pass | fail | skip | notrun | notfound | buildfail | unrunnable.

    pass means every named test printed its own "--- PASS" line. notrun means
    one printed no result line while nothing above it failed: it did not run,
    and the caller stops rather than read that as surviving.

    goarch runs the test under a different GOARCH. Architecture-specific
    assembly is invisible to a harness that only builds the host's: a mutation
    applied to b44_amd64.s changes nothing an arm64 test run can see, and would
    be reported as survived-by-everything rather than as not-built. A test
    listed with a goarch runs there instead, which on a machine that cannot
    execute that architecture natively means an emulator, and without one the
    run is reported as a build failure rather than a pass."""
    worst = ("pass", "")
    rank = {"pass": 0, "skip": 1, "fail": 2}
    for exact in named_tests(name):
        status, detail = run_one(pkg, exact, timeout, goarch, race)
        if status not in rank:
            return status, detail
        if rank[status] > rank[worst[0]]:
            worst = (status, detail)
    return worst


def check_unmutated(mutations):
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
            print(f"   ARCH    {pkg}: {detail}; {len(names)} test(s) pinned to {goarch} are not checked here")
            continue
        if status:
            problems.append(f"{pkg}: the tests the manifest names do not run on the unmutated tree: {detail}")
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


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--phase", choices=["existing", "added", "both"], default="both")
    ap.add_argument("--id", action="append", help="run only these mutation ids")
    ap.add_argument("--check", action="store_true", help="validate the manifest only")
    ap.add_argument("--json", help="write raw results here")
    ap.add_argument("--verify-clean", action="store_true",
                    help="fail if the tree differs from how the run found it")
    args = ap.parse_args()

    before_status = git_status()

    signal.signal(signal.SIGINT, _panic_restore)
    signal.signal(signal.SIGTERM, _panic_restore)

    mutations = load_manifest()
    if args.id:
        wanted = set(args.id)
        mutations = [m for m in mutations if m["id"] in wanted]
        missing = wanted - {m["id"] for m in mutations}
        if missing:
            sys.exit(f"unknown mutation id(s): {', '.join(sorted(missing))}")

    problems = []
    for m in mutations:
        for p in check_edits(m):
            problems.append(f"{m['id']}: {p}")
    if problems:
        print("MANIFEST PROBLEMS")
        for p in problems:
            print("  " + p)
        sys.exit(1)
    # A test named in the manifest that does not exist reports notfound, and
    # notfound is not killed, so it reads as "the pre-existing tests survived
    # this defect" — the exact claim the harness is here to make, asserted from
    # a test that never ran. This is how TestDecodeRGBA, which does not exist,
    # certified the RGBA reader for one commit. Names are checked up front now.
    missing = []
    for m in mutations:
        for phase in ("existing", "added"):
            for t in m.get(phase + "_tests", []):
                # A name may be a -run pattern: alternation for "these two
                # together", a trailing $ to stop a prefix from dragging in
                # TestFooBar alongside TestFoo. Every alternative must exist.
                sources = []
                for root, _dirs, files in os.walk(os.path.join(REPO, t["pkg"].lstrip("./"))):
                    for fn in files:
                        if fn.endswith("_test.go"):
                            with open(os.path.join(root, fn), "r", encoding="utf-8") as fh:
                                sources.append(fh.read())
                try:
                    exact_names = named_tests(t["run"])
                except ValueError as e:
                    missing.append(f"{m['id']}: {phase} test: {e}")
                    continue
                for exact in exact_names:
                    # A subtest path names the parent function and then a
                    # t.Run label, which is not a Go declaration; only the
                    # parent can be checked for existence here. The labels
                    # are checked by running them: see check_unmutated.
                    alt = exact.split("/")[0]
                    if not any(("func " + alt + "(") in src for src in sources):
                        missing.append(
                            f"{m['id']}: {phase} test {alt} is not defined in {t['pkg']}")
    if missing:
        print("manifest problems:")
        for x in missing:
            print("  " + x)
        sys.exit(1)
    print(f"manifest: {len(mutations)} mutations, all anchor texts and test names found")
    if args.check:
        return

    phases = ["existing", "added"] if args.phase == "both" else [args.phase]
    rows = []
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

    for m in mutations:
        entries = []
        for phase in phases:
            for t in m.get(phase + "_tests", []):
                entries.append((phase, t))
        if not entries:
            continue
        print(f"\n== {m['id']} ({m['codec']}) -- {m['description']}")
        saved = apply_mutation(m)
        try:
            for phase, t in entries:
                status, detail = run_test(t["pkg"], t["run"], goarch=t.get("goarch"),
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
                    print(f"   ARCH    {phase:8s} {t['pkg']} {t['run']}: {detail}, "
                          f"verified by the {t.get('goarch')} job")
                    continue
                if status == "notfound":
                    print(f"   ERROR   {phase:8s} {t['pkg']} {t['run']}: no such test")
                    restore(saved)
                    sys.exit(1)
                if status in ("notrun", "skip"):
                    # Neither is a result. A test that printed no line of its
                    # own, or skipped itself, with nothing above it failing,
                    # did not look at the mutation, and "survived" would be
                    # a claim about a test that never ran.
                    print(f"   ERROR   {phase:8s} {t['pkg']} {t['run']}: {detail}; "
                          "a test that does not run cannot survive or kill a mutation")
                    restore(saved)
                    sys.exit(1)
                killed = status in ("fail", "buildfail")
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
                mark = "KILLED " if killed else ("       " if status == "pass" else status.upper())
                print(f"   {mark} {phase:8s} {t['pkg']} {t['run']}"
                      + (f"   [{status}]" if status not in ("pass", "fail") else ""))
        finally:
            restore(saved)

    # ---- table -------------------------------------------------------------
    print("\n")
    print("| codec | mutation | test | phase | killed? |")
    print("| ----- | -------- | ---- | ----- | ------- |")
    for r in rows:
        verdict = "yes" if r["killed"] else ("no" if r["status"] == "pass" else r["status"])
        print(f"| {r['codec']} | {r['mutation']} | {r['test']} | {r['phase']} | {verdict} |")

    # ---- per-mutation verdict against the declaration -----------------------
    print("\nper-mutation verdict (a mutation is killed if ANY test covering it fails)")
    bad = 0
    by_id = {m["id"]: m for m in mutations}
    for phase in phases:
        print(f"\n  phase: {phase}")
        for mid, m in by_id.items():
            phase_rows = [r for r in rows if r["mutation"] == mid and r["phase"] == phase]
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

    print(f"\n{len(rows)} test runs in {time.time() - started:.0f}s")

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

    sys.exit(1 if bad else 0)


if __name__ == "__main__":
    main()
