#!/usr/bin/env python3
"""Keep the defect register: one record a defect under defects/, and DEFECTS.md generated from them.

    scripts/defects.py --check                        the records hold together and DEFECTS.md is what they generate
    scripts/defects.py --write                        rewrite DEFECTS.md from the records
    scripts/defects.py --release vX.Y.Z --at COMMIT   write the version into every record that release fixes
    scripts/defects.py --stamped vX.Y.Z               --check, and the register is as --release vX.Y.Z --at HEAD leaves it
    scripts/defects.py --self-test                    show that the check fails on faults planted in a register

The defects the December 2026 audit found were a table inside a plan of 2,300
lines, kept by hand. Nothing held a row to the code: one could say "fixed"
with no test behind it, and a user had nowhere to look. The records here are
the one list, and DEFECTS.md is what a user reads.

A record is defects/NNN.txt, "key: value" lines in this order. A line that
starts with white space continues the value above it.

  id         the number, which is the file's name and is never reused
  title      what a user would see, in plain words: at most 100 characters,
             no clause numbers
  kind       wrong-data: a result that differs from the right one, with no
             error. security: a crafted or small input that crashes, hangs or
             exhausts memory or time. refusal: a valid input refused, or an
             invalid one accepted without harm to samples. other. A defect of
             two kinds takes the first of them in that order
  status     open, fixed, refused (the library now declines the case by name
             where it answered wrongly; the feature is still to be built) or
             held (a limit bounds the cost; the cause is still there)
  embargo    "until-release", on an open security defect whose details are
             not public yet: its title is a general one, and its note and
             tests may be left out until the release that fixes it, when the
             record gets them and loses this line. It has no releases line
             until then. On no other record
  found      the day it was first recorded, YYYY-MM-DD
  fixed-by   the commit that made the status true, seven hex digits or more.
             Not for an open record
  fixed-in   the first release with that commit, or "unreleased". Written by
             --release, not by hand, when a candidate of that release is
             cut: a release is a candidate promoted unchanged, so the tree
             the candidate's tag goes on already says it. Not for an open
             record
  target     the release an open defect is planned for, or "unscheduled".
             Only for an open record
  releases   the tags whose code has the defect, as measured, on one line:
             "v1.4.0 to v1.5.12, v1.6.0-beta.1", or "none" if no tag has it
             (it came and went between tags). In ascending order, a tag or
             "TAG to TAG" at a time. May be left out, but not of one
             security record that is not open while another has it. Not for
             an embargoed record: it follows with the fix
  tests      what holds it: test functions by name and rows of the capability
             inventory by id, separated by commas. Required unless open,
             where it names what shows the defect
  note       the precise statement, the clause, the measurement: at most
             three lines of 100 characters

--check fails if a record is malformed, an id is not its file's number (so
no two share one), a test, an inventory row or a tag it names does not
exist, a record is fixed and no mutation entry (scripts/mutation/entries) names one of
its tests as one that fails under it (one named as surviving shows nothing),
a fixed-by is not a commit behind HEAD (as after a rebase),
DEFECTS.md is not what the records generate, or the README does not link to
it. It reads the tags too. A release's are vX.Y.Z and its candidates'
vX.Y.Z-rc.N; any other, a beta's for one, sets no fixed-in and asks for
nothing. It fails if a record whose fix one of those tags holds is still
unreleased or names another release than the first to hold it, and if a
release, from v1.6.0 on, is not on the very commit of one of its candidates.
A shallow clone has no history to ask: that is a gap, and a failure
under STRICT=1 as in scripts/validate.sh.

--stamped is what scripts/release-check.sh asks before a candidate is
tagged: --check, with no gap allowed, and no record left unreleased or naming
a release after the one being cut.

How a test is found, what the inventory's rows are and how a table is padded
are scripts/capabilities.py's, and how a mutation entry is read and names a test
is scripts/mutation/run.py's, imported here and not written again.

Python 3 standard library only.
"""

import argparse
import datetime
import glob
import os
import re
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(HERE)
DIR = "defects"
DOCUMENT = "DEFECTS.md"
ENTRIES = "scripts/mutation/entries"
FIELDS = ["id", "title", "kind", "status", "embargo", "found", "fixed-by", "fixed-in", "target", "releases",
          "tests", "note"]
KINDS = ["wrong-data", "security", "refusal", "other"]
STATUSES = ["open", "fixed", "refused", "held"]
VERSION = re.compile(r"v\d+\.\d+\.\d+")
CANDIDATE = re.compile(r"(v\d+\.\d+\.\d+)-rc\.\d+")
TAG = re.compile(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-(beta|rc)\.(0|[1-9][0-9]*))?")
PROMOTED_FROM = (1, 6, 0)       # the first release that is a candidate promoted unchanged
COMMIT = re.compile(r"[0-9a-f]{7,40}")
STRICT = os.environ.get("STRICT", "0") == "1"


def capabilities():
    """scripts/capabilities.py. Imported when first needed, since it asks this file for the register,
    and without leaving a __pycache__ in a tree the gate expects to find as it was."""
    if HERE not in sys.path:
        sys.path.insert(0, HERE)
    sys.dont_write_bytecode = True
    import capabilities
    return capabilities


def known():
    """(tests, rows): the test functions and the inventory rows that exist."""
    cap = capabilities()
    return set(cap.go_tests()), {rec["id"] for rec in cap.load_inventory()[0]}


def mutated(root=REPO):
    """The test functions that the mutation entries under root name as failing, a subtest by the function it is in.
    What is wrong with an entry's file is for scripts/mutation/run.py --check to say."""
    harness = os.path.join(HERE, "mutation")
    if harness not in sys.path:
        sys.path.insert(0, harness)
    sys.dont_write_bytecode = True
    import run
    return {name.split("/")[0] for entry in run.load_entries(os.path.join(root, ENTRIES))[0]
            for phase in ("existing", "added") if entry.get("expect", {}).get(phase) == "killed"
            for test in entry.get(phase + "_tests", []) for name in run.named_tests(test["run"])}


class Record(dict):
    """One defect. A missing field reads as ''; a value of several lines keeps its newlines."""

    path = ""

    def __missing__(self, key):
        return ""

    @property
    def rel(self):
        return f"{DIR}/{os.path.basename(self.path)}"

    def names(self):
        return [t for t in re.split(r"[,\s]+", self["tests"]) if t]


def load(root=REPO):
    """(records, problems): every defects/*.txt under root, in name order."""
    records, problems = [], []
    for path in sorted(glob.glob(os.path.join(root, DIR, "*.txt"))):
        rec, key = Record(), None
        rec.path = path
        with open(path) as fh:
            lines = fh.read().split("\n")
        for n, line in enumerate(lines, 1):
            if not line.strip():
                continue
            if line[0] in " \t":
                if key is None:
                    problems.append(f"{rec.rel}:{n}: a continuation line with nothing to continue")
                else:
                    rec[key] += "\n" + line.strip()
                continue
            m = re.match(r"([a-z-]+): (\S.*)$", line)
            if not m or m.group(1) not in FIELDS:
                problems.append(f"{rec.rel}:{n}: not a field of a record: {line[:60]!r}")
                key = None
                continue
            key = m.group(1)
            if key in rec:
                problems.append(f"{rec.rel}:{n}: {key} is given twice")
            rec[key] = m.group(2).strip()
        records.append(rec)
    return records, problems


def version_key(version):
    """The one order of versions and tags: a release comes after its own candidates, and those after its betas."""
    core, _, before = version[1:].partition("-")
    stage, _, n = before.partition(".")
    return tuple(int(part) for part in core.split(".")) + (("beta", "rc", "").index(stage), int(n or 0))


def read_releases(value):
    """(items, malformed) of a releases line: each item is the one tag or the two it is made of, as written,
    and malformed holds the text of what is neither. "none" has no items."""
    items, malformed = [], []
    for text in [] if value in ("", "none") else value.split(", "):
        tags = text.split(" to ")
        if len(tags) <= 2 and all(TAG.fullmatch(tag) for tag in tags):
            items.append(tags)
        else:
            malformed.append(text)
    return items, malformed


def check_releases(rec):
    """What is wrong with a record's releases line by itself. That its tags exist is check_history's to ask."""
    if "\n" in rec["releases"]:
        return ["its releases is more than one line: write it on one"]
    items, malformed = read_releases(rec["releases"])
    problems = [f"its releases has {text!r}, which is neither a tag nor TAG to TAG: write none, or tags (vX.Y.Z, "
                "vX.Y.Z-beta.N or vX.Y.Z-rc.N) and ranges of them with ', ' between" for text in malformed]
    for tags in items:
        right = sorted(set(tags), key=version_key)
        if tags != right:
            problems.append(f"its releases has '{' to '.join(tags)}', whose first tag is not before its second: "
                            f"write '{' to '.join(right)}'")
    for one, two in zip(items, items[1:]):
        if min(map(version_key, two)) <= max(map(version_key, one)):
            problems.append(f"its releases has '{' to '.join(two)}' after '{' to '.join(one)}': write the items in "
                            "ascending order, with no tag in two of them")
    if VERSION.fullmatch(rec["fixed-in"]):
        problems += [f"its releases names {tag}, and it is fixed in {rec['fixed-in']}: write only tags before that one"
                     for tags in items for tag in tags if version_key(tag) >= version_key(rec["fixed-in"])]
    return problems


def check_records(records, tests, rows, mutants):
    """Problems with the records themselves. tests and rows are the names that exist, and mutants the
    tests that fail under a mutation entry."""
    problems = []
    # All or none: from the first security record that has a releases line, every one that is
    # not open needs it. None had it when this was written, so until one does this asks for nothing.
    measured = any(rec["releases"] for rec in records if rec["kind"] == "security" and not rec["embargo"])
    for rec in records:
        def bad(text):
            problems.append(f"{rec.rel}: {text}")

        ident, status, title = rec["id"], rec["status"], rec["title"]
        if not re.fullmatch(r"[1-9]\d*", ident) or os.path.basename(rec.path) != f"{int(ident):03d}.txt":
            bad(f"id {ident or 'missing'} is not its file's number")
        if list(rec) != [f for f in FIELDS if f in rec]:
            bad(f"its fields are not in the order {', '.join(FIELDS)}")
        # An embargo is the one thing that lets a record go without its note and its tests, and
        # it is allowed on one kind of record in one state.
        embargo = rec["embargo"]
        if embargo and embargo != "until-release":
            bad(f"embargo {embargo!r} is not until-release")
        if embargo and rec["kind"] != "security":
            bad("is embargoed and not a security defect")
        if embargo and status != "open":
            bad(f"is embargoed and {status or 'has no status'}: an embargo ends with the release that fixes "
                "it, so give the record its details and take the line out")
        if embargo and rec["releases"]:
            bad("is embargoed and has a releases line: which releases have the defect is a detail that follows with "
                "the fix, so take the line out until then")
        for field in ("title", "kind", "status", "found") + (() if embargo else ("note",)):
            if not rec[field]:
                bad(f"has no {field}")
        if len(title) > 100 or "\n" in title:
            bad(f"its title is {len(title)} characters, or more than one line; at most 100 on one")
        if "|" in title:
            bad("a '|' in its title, which goes into a table cell")
        if re.search(r"\b[A-Z]\.\d", title):
            bad("a clause number in its title; say what a user sees, and put the clause in the note")
        if rec["kind"] and rec["kind"] not in KINDS:
            bad(f"kind {rec['kind']!r} is not one of {', '.join(KINDS)}")
        if status and status not in STATUSES:
            bad(f"status {status!r} is not one of {', '.join(STATUSES)}")
        try:
            datetime.date.fromisoformat(rec["found"])
        except ValueError:
            if rec["found"]:
                bad(f"found {rec['found']!r} is not a date, YYYY-MM-DD")
        note = rec["note"].split("\n")
        if len(note) > 3 or any(len(line) > 100 for line in note):
            bad("its note is more than three lines of 100 characters")
        if status == "open":
            for field in ("fixed-by", "fixed-in"):
                if rec[field]:
                    bad(f"is open and has a {field}")
            if rec["target"] != "unscheduled" and not VERSION.fullmatch(rec["target"]):
                bad(f"is open, and its target {rec['target']!r} is neither a version nor unscheduled")
        elif status in STATUSES:
            if rec["target"]:
                bad(f"is {status} and has a target, which is for an open record")
            if not COMMIT.fullmatch(rec["fixed-by"]):
                bad(f"is {status}, and its fixed-by {rec['fixed-by']!r} is not a commit's seven hex digits or more")
            if rec["fixed-in"] != "unreleased" and not VERSION.fullmatch(rec["fixed-in"]):
                bad(f"is {status}, and its fixed-in {rec['fixed-in']!r} is neither a version nor unreleased")
            if not rec.names():
                bad(f"is {status} and names no test: nothing is {status} without one")
        for text in check_releases(rec):
            bad(text)
        if measured and rec["kind"] == "security" and status in STATUSES and status != "open" and not rec["releases"]:
            bad(f"is a security defect and {status}, and has no releases, which another security record has: "
                "write the tags measured to have it, or none")
        if status == "fixed" and rec.names() and not mutants.intersection(rec.names()):
            bad(f"is fixed, and no entry in {ENTRIES}/ has one of its tests fail "
                f"({', '.join(rec.names())}): add one that undoes the fix and names the test that then fails")
        for name in rec.names():
            if re.fullmatch(r"(Test|Fuzz)\w*", name):
                if name not in tests:
                    bad(f"names {name}, which does not exist")
            elif name not in rows:
                bad(f"names {name}, which is neither a test nor a row of the capability inventory")
    return problems


def git(root, *args):
    """A git command's output, or None if it failed."""
    p = subprocess.run(["git", "-C", root] + list(args), capture_output=True, text=True)
    return p.stdout.strip() if p.returncode == 0 else None


def has_history(root):
    return git(root, "rev-parse", "--is-shallow-repository") == "false"


def commits_behind(root, ref):
    """The commit ref names and every one behind it; empty if ref names none."""
    return set((git(root, "rev-list", "--end-of-options", ref) or "").split())


def commit_in(commits, prefix):
    """The one commit of the set that prefix names, or None."""
    found = [c for c in commits if c.startswith(prefix)]
    return found[0] if len(found) == 1 else None


def check_history(records, root):
    """(problems, gaps): each fixed-by is a commit behind HEAD, each fixed-in is what the tags say, each tag
    in a releases line exists, and each release is one of its candidates, promoted."""
    if not has_history(root):
        return [], ["this is a shallow clone or no clone, so whether each fixed-by is a commit behind HEAD "
                    "and each fixed-in is what the release tags say, and whether each tag in a releases line "
                    "exists, was not checked"]
    behind = commits_behind(root, "HEAD")
    # holds[version] is every commit behind that release's tag or behind one of its candidates';
    # final[version] is the commit its own tag is on, and candidates[version] those its candidates' are on.
    holds, final, candidates = {}, {}, {}
    tags = (git(root, "tag", "--list", "v*") or "").split()
    for tag in tags:
        m = CANDIDATE.fullmatch(tag)
        version = m.group(1) if m else tag
        if not VERSION.fullmatch(version):
            continue
        holds.setdefault(version, set()).update(commits_behind(root, tag))
        at = git(root, "rev-parse", "--verify", "--end-of-options", tag + "^{commit}")
        if m:
            candidates.setdefault(version, set()).add(at)
        else:
            final[version] = at
    problems = []
    for version in sorted(final, key=version_key):
        if version_key(version) >= PROMOTED_FROM and final[version] not in candidates.get(version, ()):
            problems.append(f"the tag {version} is not on the commit of a candidate of its own, a {version}-rc.N: "
                            "a release is a candidate promoted unchanged")
    for rec in records:
        for tag in sum(read_releases(rec["releases"])[0], []):
            if tag not in tags:
                problems.append(f"{rec.rel}: its releases names {tag}, and there is no such tag here: write one that "
                                "git tag lists, after git fetch --tags if this clone has not got them")
        sha, said = rec["fixed-by"], rec["fixed-in"]
        if not COMMIT.fullmatch(sha):
            continue
        full = commit_in(behind, sha)
        if full is None:
            problems.append(f"{rec.rel}: fixed-by {sha} is not one commit behind HEAD: the fix was rebased, "
                            "is on another branch, or the digits are wrong")
            continue
        # The first release to hold the fix, by its own tag or a candidate's. A release that is
        # not made yet may get another candidate, so a record that names it is taken at its word.
        first = min((v for v in holds if full in holds[v]), key=version_key, default=None)
        if said == "unreleased" and first:
            problems.append(f"{rec.rel}: fixed-in is unreleased, and a tag of {first} holds its fix. The register is "
                            f"stamped before a candidate is cut: run scripts/defects.py --release {first} --at HEAD, "
                            "and put the next candidate on the commit that holds the result")
        elif said != "unreleased" and first and first != said:
            problems.append(f"{rec.rel}: fixed-in is {said}, and the first release to hold {sha} is {first}")
        elif said in final and not first:
            problems.append(f"{rec.rel}: fixed-in is {said}, and the tag {said} does not hold {sha}")
    return problems, []


def by_kind(records):
    """In the order of KINDS, then by number."""
    return sorted(records, key=lambda r: (KINDS.index(r["kind"]) if r["kind"] in KINDS else len(KINDS),
                                          int(r["id"]) if r["id"].isdigit() else 0))


def by_releases(rec):
    """Where a record goes among those with a releases line: one that a release has, one that only betas or
    candidates have, one that no tag has; then by number."""
    items = read_releases(rec["releases"])[0]
    # A range from a beta to a tag after its release has that release in it, though neither end is one.
    release = any(version_key(tags[0].split("-")[0]) <= version_key(tags[-1]) for tags in items)
    return (0 if release else 1 if items else 2), int(rec["id"])


def tally(records):
    return {s: sum(1 for r in records if r["status"] == s) for s in STATUSES}


def generate(records):
    """DEFECTS.md, from the records."""
    with open(os.path.join(REPO, "go.mod")) as fh:
        site = "https://" + re.search(r"^module (\S+)", fh.read(), re.M).group(1)
    table = capabilities().md_table

    def number(rec):
        return f"[{rec['id']}]({rec.rel})"

    def held(rec):
        return ", ".join(f"`{name}`" for name in rec.names())

    def seen(rec):
        return rec["title"] + (" (details follow with the fix)" if rec["embargo"] else "")

    def fixed(recs):
        if not recs:
            return ["None."]
        return table(["#", "Kind", "What was wrong", "Fixed by", "Held by"],
                     [[number(r), r["kind"], r["title"], f"[{r['fixed-by']}]", held(r)] for r in by_kind(recs)])

    count = tally(records)
    is_open = [r for r in records if r["status"] == "open"]
    is_fixed = [r for r in records if r["status"] == "fixed"]
    other = [r for r in records if r["status"] in ("refused", "held")]
    waiting = sum(1 for r in records if r["fixed-in"] == "unreleased")
    out = ["# Defects", "",
           "<!-- Generated by scripts/defects.py from the records in defects/. Do not edit this file:",
           "     edit a record, run scripts/defects.py --write, and commit both. -->", "",
           "Every defect recorded in this library since its audit of December 2026, one line each; what was",
           "fixed before that is in [CHANGELOG.md](CHANGELOG.md). A number links to its record in",
           f"`{DIR}/`, which has the precise statement and the measurement, and the gate fails if this file",
           "is not what the records generate or if a test one of them names is gone. To report a defect,",
           f"[open an issue]({site}/issues) with the file or the call",
           "and what another decoder returns; a security problem goes through [SECURITY.md](SECURITY.md).", "",
           f"**{len(records)} defects: {count['open']} open, {count['fixed']} fixed, {count['refused']} refused, "
           f"{count['held']} held. {waiting} of those fixed, refused or held are on `main` and in no release or "
           "candidate yet.**", "",
           "Kind: **wrong-data** is a result that differs from the right one, with no error; **security** is a",
           "crafted or small input that crashes, hangs or exhausts memory or time; **refusal** is a valid",
           "input refused, or an invalid one accepted without harm to samples; **other** is the rest. A",
           "security defect found from now on is listed without its details until the release that fixes it.", "",
           "## Open", ""]
    if is_open:
        out += table(["#", "Kind", "What you would see", "Known since", "Planned for"],
                     [[number(r), r["kind"], seen(r), r["found"], r["target"]] for r in by_kind(is_open)])
    else:
        out += ["None."]
    out += ["", "## Fixed, not yet released", "",
            "On `main`. \"Held by\" is the test, or the row of [CAPABILITIES.md](CAPABILITIES.md), that fails",
            "without the fix.", ""]
    out += fixed([r for r in is_fixed if r["fixed-in"] == "unreleased"])
    out += ["", "## Fixed, by release", "",
            "A version is the release a fix is in. Until that release is made it means fixed in its candidate,",
            "which becomes the release unchanged.", ""]
    released = sorted({r["fixed-in"] for r in is_fixed if VERSION.fullmatch(r["fixed-in"])}, key=version_key, reverse=True)
    for version in released:
        out += [f"### {version}", ""] + fixed([r for r in is_fixed if r["fixed-in"] == version]) + [""]
    if not released:
        out += ["None.", ""]
    measured = [r for r in records if r["kind"] == "security" and r["releases"] and not r["embargo"]]
    if measured:
        out += ["## Security defects, by the releases that have them", "",
                "The releases are measured: they are the tags whose code has the defect. `none` means that it came",
                "and went between tags.", ""]
        out += table(["#", "What was wrong", "Releases that have it", "Fixed in"],
                     [[number(r), r["title"], r["releases"], r["fixed-in"] if r["status"] == "fixed" else r["status"]]
                      for r in sorted(measured, key=by_releases)]) + [""]
    out += ["## Refused or held", "",
            "**Refused**: the library returns an error that names the case, where it returned a wrong result;",
            "the feature is still to be built. **Held**: a limit bounds what the case costs; the cause is",
            "still there.", ""]
    if other:
        out += table(["#", "Kind", "State", "What was wrong", "Since", "In", "Held by"],
                     [[number(r), r["kind"], r["status"], r["title"], f"[{r['fixed-by']}]", r["fixed-in"], held(r)]
                      for r in by_kind(other)])
    else:
        out += ["None."]
    out += [""] + [f"[{sha}]: {site}/commit/{sha}" for sha in sorted({r["fixed-by"] for r in records if r["fixed-by"]})]
    return "\n".join(out) + "\n"


def check(root=REPO, names=None):
    """(records, problems, gaps) for the register under root. names is known(), unless given."""
    records, problems = load(root)
    if not records:
        problems.append(f"{DIR}/ holds no record")
    problems += check_records(records, *(names or known()), mutated(root))
    more, gaps = check_history(records, root)
    problems += more
    if not problems:
        # The document is compared only when the records hold together: a table made of broken
        # ones would be a second complaint about the first fault.
        current = ""
        if os.path.exists(os.path.join(root, DOCUMENT)):
            with open(os.path.join(root, DOCUMENT)) as fh:
                current = fh.read()
        if current != generate(records):
            problems.append(f"{DOCUMENT} is not what the records generate: run scripts/defects.py --write")
    with open(os.path.join(root, "README.md")) as fh:
        if f"]({DOCUMENT})" not in fh.read():
            problems.append(f"README.md does not link to {DOCUMENT}")
    return records, problems, gaps


def release(version, at, root=REPO, names=None, say=print):
    """Write version into every record that is unreleased and whose fix is the commit at or behind it.
    For when a candidate of that release is cut: its tag goes on the commit that holds the result."""
    records, problems = load(root)
    problems += check_records(records, *(names or known()), mutated(root))
    if not VERSION.fullmatch(version):
        problems.append(f"{version!r} is not a version, vX.Y.Z")
    commits = commits_behind(root, at)
    if not has_history(root) or not commits:
        problems.append(f"{at!r} is not a commit here, or the clone is shallow")
    for p in problems:
        say("FAIL: " + p)
    if problems:
        say("defects: nothing written")
        return 1
    done = []
    for rec in records:
        if rec["fixed-in"] != "unreleased" or commit_in(commits, rec["fixed-by"]) is None:
            continue
        with open(rec.path) as fh:
            text = fh.read()
        with open(rec.path, "w") as fh:
            fh.write(re.sub(r"^fixed-in: unreleased$", f"fixed-in: {version}", text, count=1, flags=re.M))
        done.append(rec["id"])
    records, _ = load(root)
    with open(os.path.join(root, DOCUMENT), "w") as fh:
        fh.write(generate(records))
    left = sum(1 for rec in records if rec["fixed-in"] == "unreleased")
    say(f"defects: fixed-in is {version} on {len(done)} record(s) fixed at or behind {at}"
        f"{': ' + ', '.join(done) if done else ''}; {left} still unreleased; {DOCUMENT} rewritten. Commit both, "
        "and put the candidate's tag on that commit")
    return 0


def unstamped(records, version):
    """What keeps the register from being as --release version --at HEAD leaves it. Every fixed-by is a
    commit behind HEAD (check_history), so no record may be unreleased, and none may name a later release."""
    problems = []
    for rec in records:
        said = rec["fixed-in"]
        if said == "unreleased":
            problems.append(f"{rec.rel}: fixed-in is unreleased: run scripts/defects.py --release {version} --at HEAD "
                            "and commit what it writes before the candidate is tagged")
        elif VERSION.fullmatch(said) and version_key(said) > version_key(version):
            problems.append(f"{rec.rel}: fixed-in is {said}, a release after {version}")
    return problems


# --------------------------------------------------------------------------
# The check, checked
# --------------------------------------------------------------------------
#
# A register of four records in a repository of its own, made in a temporary
# directory. The check has to pass it as made, and fail in the stated words on
# each fault planted in a copy of it, one at a time; --release is run on a
# copy too. Nothing here reads the real records, so the self-test says the
# same thing whatever they hold.

def self_record(ident, **fields):
    """A record's text. A field given as None is left out."""
    fields = {"id": str(ident), "title": f"A sample comes back wrong, case {ident}", "kind": "wrong-data",
              "found": "2026-12-22", "note": "Planted by the self-test.", **fields}
    return "".join(f"{key}: {fields[key]}\n" for key in FIELDS if fields.get(key) is not None)


def self_test(say=print):
    """True if the check passes the register made here and fails on each fault put into it."""
    def sh(root, *args):
        subprocess.run(["git", "-C", root, "-c", "user.name=self-test", "-c", "user.email=self-test@example.invalid",
                        "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"] + list(args),
                       check=True, capture_output=True)

    def write(root, name, text):
        with open(os.path.join(root, name), "w") as fh:
            fh.write(text)

    def edit(name, old, new):
        def plant(copy):
            with open(os.path.join(copy, name)) as fh:
                text = fh.read()
            if old not in text:
                raise RuntimeError(f"the self-test's own edit of {name} found nothing to change")
            write(copy, name, text.replace(old, new))
        return plant

    def second_file(copy):
        shutil.copy(os.path.join(copy, DIR, "001.txt"), os.path.join(copy, DIR, "005.txt"))

    planted = f"{ENTRIES}/planted.json"

    def no_entry(copy):
        os.remove(os.path.join(copy, planted))

    def tag(*args):
        """A fault that is a tag: git tag NAME [COMMIT], made in the copy."""
        return lambda copy: sh(copy, "tag", *args)

    def both(*plants):
        return lambda copy: [plant(copy) for plant in plants]

    names = ({"TestPlanted"}, {"planted.row"})
    ok = True
    with tempfile.TemporaryDirectory(prefix="defects-selftest-") as base:
        # History: a first fix, in v9.0.0, which is its candidate promoted: both tags are on one
        # commit. A second, which was rebased, so that the commit it was first made as is on a
        # branch aside and the one that landed is at the head, where a beta is tagged. A beta
        # sets nothing and asks for nothing: record 3, whose fix it holds, is unreleased, and
        # the register as made has to pass like that.
        root = os.path.join(base, "made")
        os.makedirs(os.path.join(root, DIR))
        os.makedirs(os.path.join(root, ENTRIES))
        sh(root, "init", "-q")
        # Before either fix, the tags that the releases lines below name.
        sh(root, "commit", "-q", "--allow-empty", "-m", "before any fix")
        for name in ("v1.0.0 v1.1.0 v1.2.0 v1.3.0 v1.4.0 v1.5.1 v1.5.9 v1.5.12 v1.6.0-beta.1 v1.6.0-beta.3 "
                     "v1.6.0-beta.4").split():
            sh(root, "tag", name)
        sh(root, "commit", "-q", "--allow-empty", "-m", "first fix")
        first = git(root, "rev-parse", "HEAD")
        sh(root, "tag", "v9.0.0-rc.1")
        sh(root, "tag", "v9.0.0")
        sh(root, "commit", "-q", "--allow-empty", "-m", "second fix")
        rebased_away = git(root, "rev-parse", "HEAD")
        sh(root, "branch", "aside")
        sh(root, "reset", "-q", "--hard", first)
        sh(root, "commit", "-q", "--allow-empty", "-m", "second fix, as landed")
        landed = git(root, "rev-parse", "HEAD")
        sh(root, "tag", "v9.1.0-beta.1")
        write(root, "README.md", f"The defects are in [{DOCUMENT}]({DOCUMENT}).\n")
        # Record 1 is fixed, and this entry is what lets it pass: a subtest of its test fails under it.
        write(root, planted, '{"id": "planted", "added_tests": [{"pkg": "./", "run": "TestPlanted/a"}], '
                             '"expect": {"added": "killed", "existing": "survived"}}')
        write(root, f"{DIR}/001.txt", self_record(1, status="fixed", tests="TestPlanted",
                                                  **{"fixed-by": first[:9], "fixed-in": "v9.0.0"}))
        write(root, f"{DIR}/002.txt", self_record(2, status="open", target="unscheduled"))
        write(root, f"{DIR}/003.txt", self_record(3, status="refused", tests="TestPlanted, planted.row",
                                                  **{"fixed-by": landed[:9], "fixed-in": "unreleased"}))
        # A security defect under embargo: a general title, and neither a note nor a test.
        write(root, f"{DIR}/004.txt", self_record(4, title="A crafted input can exhaust memory, case 4", kind="security",
                                                  status="open", embargo="until-release", target="v9.1.0", note=None))
        document = generate(load(root)[0])
        write(root, DOCUMENT, document)
        if "case 4 (details follow with the fix)" not in document:
            say(f"self-test: {DOCUMENT} says of an embargoed record that its details follow: NOT SO")
            ok = False
        section = "## Security defects, by the releases that have them"
        if section in document:
            say(f"self-test: {DOCUMENT} has no section on releases when no record has the field: NOT SO")
            ok = False
        stamped = edit(f"{DIR}/003.txt", "unreleased", "v9.1.0")

        def releases(value):
            """Record 1, fixed in v9.0.0, as a security defect with this releases line."""
            return both(edit(f"{DIR}/001.txt", "kind: wrong-data", "kind: security"),
                        edit(f"{DIR}/001.txt", "fixed-in: v9.0.0\n", f"fixed-in: v9.0.0\nreleases: {value}\n"))

        embargoed = edit(f"{DIR}/004.txt", "target: v9.1.0\n", "target: v9.1.0\nreleases: v1.0.0\n")
        cases = [
            ("a record names a test that does not exist", edit(f"{DIR}/001.txt", "TestPlanted", "TestGone"),
             "names TestGone, which does not exist"),
            ("a record names an inventory row that does not exist", edit(f"{DIR}/003.txt", "planted.row", "gone.row"),
             "names gone.row, which is neither a test nor a row"),
            (f"a record changed and {DOCUMENT} not written again", edit(f"{DIR}/002.txt", "case 2", "case two"),
             "is not what the records generate"),
            (f"{DOCUMENT} edited by hand", edit(DOCUMENT, "case 2", "case two"), "is not what the records generate"),
            ("an id that is not its file's number", edit(f"{DIR}/002.txt", "id: 2", "id: 7"), "id 7 is not its file's number"),
            ("a second file for one defect", second_file, "id 1 is not its file's number"),
            ("a record fixed with no test named", edit(f"{DIR}/001.txt", "tests: TestPlanted\n", ""), "names no test"),
            ("a fixed record none of whose tests a mutation entry names", no_entry,
             f"001.txt: is fixed, and no entry in {ENTRIES}/ has one of its tests fail (TestPlanted)"),
            ("a fixed record whose test is named only as one that survives", edit(planted, "added_tests", "existing_tests"),
             f"001.txt: is fixed, and no entry in {ENTRIES}/ has one of its tests fail (TestPlanted)"),
            ("an open record with a fixed-by", edit(f"{DIR}/002.txt", "target: unscheduled", "fixed-by: abcdef0"),
             "is open and has a fixed-by"),
            ("a status the register does not have", edit(f"{DIR}/001.txt", "status: fixed", "status: done"),
             "status 'done' is not one of"),
            ("a kind the register does not have", edit(f"{DIR}/002.txt", "kind: wrong-data", "kind: bad"),
             "kind 'bad' is not one of"),
            ("a record with no note and no embargo", edit(f"{DIR}/004.txt", "embargo: until-release\n", ""), "has no note"),
            ("an embargoed record that is not open", edit(f"{DIR}/004.txt", "status: open", "status: held"),
             "is embargoed and held"),
            ("an embargo on a defect that is not a security one", edit(f"{DIR}/004.txt", "kind: security", "kind: other"),
             "is embargoed and not a security defect"),
            ("an embargo that is not until the release", edit(f"{DIR}/004.txt", "until-release", "forever"),
             "embargo 'forever' is not until-release"),
            ("a field a record does not have", edit(f"{DIR}/002.txt", "note:", "owner: nobody\nnote:"),
             "not a field of a record"),
            ("a clause number in a title", edit(f"{DIR}/002.txt", "case 2", "case B.12.1.3"), "a clause number in its title"),
            ("a note of four lines", edit(f"{DIR}/002.txt", "self-test.", "self-test.\n    two\n    three\n    four"),
             "more than three lines"),
            ("a fix that was rebased away", edit(f"{DIR}/003.txt", landed[:9], rebased_away[:9]),
             "is not one commit behind HEAD"),
            ("a release typed in by hand that does not hold the fix", edit(f"{DIR}/003.txt", "unreleased", "v9.0.0"),
             "the tag v9.0.0 does not hold"),
            ("a release typed in by hand that is later than the one with the fix", edit(f"{DIR}/001.txt", "v9.0.0", "v9.5.0"),
             "the first release to hold"),
            ("a fix that a release holds and its record calls unreleased", edit(f"{DIR}/001.txt", "v9.0.0", "unreleased"),
             "a tag of v9.0.0 holds its fix"),
            ("a candidate cut before the register was stamped", tag("v9.1.0-rc.1"), "a tag of v9.1.0 holds its fix"),
            ("a release that was never a candidate", both(stamped, tag("v9.1.0")),
             "v9.1.0 is not on the commit of a candidate"),
            ("a release on another commit than its candidate", both(stamped, tag("v9.1.0-rc.1", first), tag("v9.1.0")),
             "v9.1.0 is not on the commit of a candidate"),
            ("a releases line with a tag cut short", releases("v1.5"), "001.txt: its releases has 'v1.5', which is neither"),
            ("a releases line with a tag that has a leading zero", releases("v1.05.1"), "001.txt: its releases has 'v1.05.1'"),
            ("a releases line with a kind of tag there is not", releases("v1.6.0-alpha.1"),
             "001.txt: its releases has 'v1.6.0-alpha.1'"),
            ("a releases line with a dash for a range", releases("v1.5.1-v1.5.12"), "001.txt: its releases has 'v1.5.1-v1.5.12'"),
            ("a releases line with a range of three", releases("v1.0.0 to v1.1.0 to v1.2.0"),
             "001.txt: its releases has 'v1.0.0 to v1.1.0 to v1.2.0'"),
            ("a releases line with no space after a comma", releases("v1.0.0,v1.1.0"), "001.txt: its releases has 'v1.0.0,v1.1.0'"),
            ("a releases line with none and a tag", releases("none, v1.0.0"), "001.txt: its releases has 'none'"),
            ("a releases line that goes on to a second", releases("v1.0.0,\n    v1.1.0"), "001.txt: its releases is more than one"),
            ("a releases line with a range that descends", releases("v1.5.12 to v1.5.9"), "write 'v1.5.9 to v1.5.12'"),
            ("a releases line with a range from a tag to itself", releases("v1.5.9 to v1.5.9"), "write 'v1.5.9'"),
            ("a releases line whose items overlap", releases("v1.0.0 to v1.2.0, v1.1.0 to v1.3.0"),
             "001.txt: its releases has 'v1.1.0 to v1.3.0' after 'v1.0.0 to v1.2.0'"),
            ("a releases line whose items descend", releases("v1.6.0-beta.1, v1.5.12"),
             "001.txt: its releases has 'v1.5.12' after 'v1.6.0-beta.1'"),
            ("a releases line with a tag that does not exist", releases("v1.0.0 to v1.0.7"),
             "001.txt: its releases names v1.0.7, and there is no such tag"),
            ("a releases line with the release that has the fix", releases("v1.0.0 to v9.0.0"),
             "001.txt: its releases names v9.0.0, and it is fixed in v9.0.0"),
            ("a releases line with a tag after the release that has the fix", releases("v9.1.0-beta.1"),
             "001.txt: its releases names v9.1.0-beta.1, and it is fixed in v9.0.0"),
            ("a security record with a releases line and another without",
             both(releases("v1.0.0"), edit(f"{DIR}/003.txt", "kind: wrong-data", "kind: security")),
             "003.txt: is a security defect and refused, and has no releases"),
            ("an embargoed record with a releases line", embargoed, "004.txt: is embargoed and has a releases line"),
            ("a README with no link", edit("README.md", f"]({DOCUMENT})", "](elsewhere.md)"), "does not link to"),
        ]
        _, problems, gaps = check(root, names)
        if problems or gaps:
            say(f"self-test: the register as made: NOT SO. The check gave {problems + gaps}")
            ok = False
        for n, (what, plant, expect) in enumerate(cases):
            copy = os.path.join(base, f"case{n}")
            shutil.copytree(root, copy)
            plant(copy)
            _, problems, _ = check(copy, names)
            if not any(expect in p for p in problems):
                say(f"self-test: {what}: NOT SO. The check gave {problems or 'no problem'}, and should say {expect!r}")
                ok = False
        # What a releases line may say. Record 4, a security defect too, is open and may go without.
        # The last is in a shallow clone, which has no tags to ask: a gap there, and no problem.
        def rewritten(name, plant):
            copy = os.path.join(base, name)
            shutil.copytree(root, copy)
            plant(copy)
            text = generate(load(copy)[0])
            write(copy, DOCUMENT, text)
            return copy, text

        def shallow(copy):
            write(copy, ".git/shallow", landed + "\n")

        order = ["v1.5.9", "v1.5.12", "v1.6.0-beta.2", "v1.6.0-beta.10", "v1.6.0-rc.1", "v1.6.0", "v1.6.1-beta.1"]
        if sorted(reversed(order), key=version_key) != order:
            say(f"self-test: the order of versions is {order}: NOT SO")
            ok = False
        forms = ["v1.5.1 to v1.5.12", "v1.0.0 to v1.1.0, v1.2.0 to v1.3.0", "v1.6.0-beta.1", "v1.6.0-beta.3, v1.6.0-beta.4",
                 "v1.4.0 to v1.5.12, v1.6.0-beta.1", "none"]
        for n, (value, plant, due) in enumerate([(form, releases(form), 0) for form in forms]
                                                + [("v7.7.7", both(releases("v7.7.7"), shallow), 1)]):
            copy, _ = rewritten(f"form{n}", plant)
            _, problems, gaps = check(copy, names)
            if problems or len(gaps) != due:
                say(f"self-test: 'releases: {value}' passes with {due} gap(s): NOT SO. The check gave {problems + gaps}")
                ok = False

        if section in rewritten("embargoed", embargoed)[1]:
            say(f"self-test: {DOCUMENT} lists no embargoed record by its releases, whatever the check says: NOT SO")
            ok = False

        # The section: where it stands, who is in it and in what order. Record 12's range holds
        # a release that neither of its ends is; record 13 is no security defect.
        def seven(copy):
            for ident, status, kind, value in ((7, "fixed", "security", "none"), (8, "held", "security", "v1.6.0-beta.1"),
                                               (9, "refused", "security", "v1.6.0-beta.3, v1.6.0-beta.4"),
                                               (10, "fixed", "security", "v1.4.0 to v1.5.12, v1.6.0-beta.1"),
                                               (11, "fixed", "security", "v1.5.12"),
                                               (12, "fixed", "security", "v1.6.0-beta.1 to v9.1.0-beta.1"),
                                               (13, "fixed", "other", "v1.0.0")):
                write(copy, f"{DIR}/{ident:03d}.txt", self_record(ident, status=status, kind=kind, releases=value,
                      tests="TestPlanted", **{"fixed-by": landed[:9], "fixed-in": "unreleased"}))
        copy, text = rewritten("section", seven)
        _, problems, _ = check(copy, names)
        headings = [line for line in text.split("\n") if line.startswith("## ")]
        rows = [[cell.strip() for cell in line.split("|")[1:-1]]
                for line in text.partition(section)[2].partition("\n## ")[0].split("\n") if line.startswith("| [")]
        due = [[f"[{n}]({DIR}/{n:03d}.txt)", f"A sample comes back wrong, case {n}", value, where] for n, value, where in (
            (10, "v1.4.0 to v1.5.12, v1.6.0-beta.1", "unreleased"), (11, "v1.5.12", "unreleased"),
            (12, "v1.6.0-beta.1 to v9.1.0-beta.1", "unreleased"), (8, "v1.6.0-beta.1", "held"),
            (9, "v1.6.0-beta.3, v1.6.0-beta.4", "refused"), (7, "none", "unreleased"))]
        if problems or rows != due or headings[-3:] != ["## Fixed, by release", section, "## Refused or held"]:
            say(f"self-test: the section on releases, its place and its order: NOT SO. The check gave {problems}, the "
                f"headings are {headings} and the rows {rows}")
            ok = False
        # The release step, as it is run when a candidate is cut. A candidate's name is not a
        # release's and is refused. At the first commit nothing changes: record 1 has its
        # release, and record 3's fix is not behind that commit. At the head record 3 is stamped
        # and no other. The stamped register then has to pass three times: before any tag of
        # v9.1.0 exists, with the candidate's tag on the commit that holds the stamp, and with
        # the release's tag on that same commit.
        if not any("003.txt: fixed-in is unreleased" in p for p in unstamped(load(root)[0], "v9.1.0")):
            say("self-test: a register with a record unreleased passes as stamped: NOT SO")
            ok = False
        copy = os.path.join(base, "release")
        shutil.copytree(root, copy)
        for version, at, rc_due, third in (("v9.1.0-rc.1", landed, 1, "unreleased"), ("v9.1.0", first, 0, "unreleased"),
                                           ("v9.1.0", landed, 0, "v9.1.0")):
            rc = release(version, at, copy, names, say=lambda line: None)
            got = {r["id"]: r["fixed-in"] for r in load(copy)[0]}
            if rc != rc_due or got != {"1": "v9.0.0", "2": "", "3": third, "4": ""}:
                say(f"self-test: --release {version} --at {at[:9]}: NOT SO. It returned {rc} and left {got}")
                ok = False
        for version, expect in (("v9.1.0", []), ("v9.0.0", ["003.txt: fixed-in is v9.1.0, a release after v9.0.0"])):
            got = unstamped(load(copy)[0], version)
            if [p.split("/", 1)[1] for p in got] != expect:
                say(f"self-test: the register --release v9.1.0 stamped, as stamped for {version}: NOT SO. It gave {got}")
                ok = False
        for what, commands in (("before its candidate is tagged", []),
                               ("as the candidate", [("add", "-A"), ("commit", "-q", "-m", "stamp"), ("tag", "v9.1.0-rc.1")]),
                               ("as the release, on its candidate's commit", [("tag", "v9.1.0")])):
            for command in commands:
                sh(copy, *command)
            _, problems, _ = check(copy, names)
            if problems:
                say(f"self-test: the stamped register {what}: NOT SO. The check gave {problems}")
                ok = False
    if ok:
        say(f"defects: the check passes a register made for it, an embargoed record and a beta's tag in it, and fails "
            f"on each of {len(cases)} faults planted in it, a test that does not exist and a stale document among "
            f"them; it takes each of {len(forms)} forms of a releases line, and {DOCUMENT} lists those in order; "
            "--release stamps the records a commit holds and no other, --stamped tells a stamped register "
            "from one that is not, and the stamped register passes as the candidate and as the release on the "
            "same commit")
    return ok


def main(argv):
    ap = argparse.ArgumentParser(description="Keep the defect register. The top of this file says how.")
    mode = ap.add_mutually_exclusive_group()
    mode.add_argument("--check", action="store_true", help="the default")
    mode.add_argument("--write", action="store_true", help=f"rewrite {DOCUMENT} from the records")
    mode.add_argument("--release", metavar="vX.Y.Z", help="set fixed-in on the records fixed at or behind --at")
    mode.add_argument("--stamped", metavar="vX.Y.Z", help="--check, and the register is stamped for that release")
    mode.add_argument("--self-test", action="store_true", help="check the check, and nothing else")
    ap.add_argument("--at", metavar="COMMIT", help="with --release: the commit the release is cut from")
    args = ap.parse_args(argv)
    if bool(args.release) != bool(args.at):
        ap.error("--release vX.Y.Z and --at COMMIT go together")
    if args.self_test:
        return 0 if self_test() else 1
    if args.release:
        return release(args.release, args.at)
    if args.write:
        records, problems = load()
        if not problems + check_records(records, *known(), mutated()):
            with open(os.path.join(REPO, DOCUMENT), "w") as fh:
                fh.write(generate(records))
            print(f"defects: wrote {DOCUMENT} from {len(records)} records")
    records, problems, gaps = check()
    if args.stamped:
        problems += [f"{g}: a candidate is not cut from such a clone" for g in gaps]
        problems += unstamped(records, args.stamped) if VERSION.fullmatch(args.stamped) else [
            f"{args.stamped!r} is not a version, vX.Y.Z"]
    for line in gaps:
        print("gap: " + line)
    for line in problems:
        print("FAIL: " + line)
    if problems:
        print(f"defects: {len(problems)} problem(s)")
        return 1
    count = tally(records)
    print(f"defects: {len(records)} records, {count['open']} open, {count['fixed']} fixed, {count['refused']} refused "
          f"and {count['held']} held; every test and inventory row they name exists, "
          "a test of each fixed one fails under a mutation entry, "
          + ("the history could not be asked, " if gaps else
             "every fix is a commit behind HEAD and in the release its record says, ")
          + f"and {DOCUMENT} is what they generate"
          + (f"; each names a release, none after {args.stamped}" if args.stamped else ""))
    return 1 if STRICT and gaps else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
