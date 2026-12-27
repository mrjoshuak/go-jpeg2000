#!/usr/bin/env python3
"""Check that the documents say things the repository can back.

    scripts/checkdocs.py [repo]
    scripts/checkdocs.py --self-test    show that rule 6 fails on what is planted for it

A document here once listed a tile-offset case as "Exact" for an option
nothing read, and a README claimed 91 to 100% coverage for packages nobody had
measured. Prose cannot be proved, but the parts of it that point at something
can be checked, and this checks them in every Markdown file git tracks:

  1. a test it names (TestSomething) exists;
  2. a file or directory it names in backticks or links to exists;
  3. a field or method it names on one of the root package's exported types
     (`Options.TileSize`, `Config.ReduceResolution`) exists;
  4. a conformance count it states ("8 of the 23 class 1 conformance
     codestreams") is the one the conformance test holds, and the README
     states one;
  5. every field of Options and Config is read by production code, so that a
     documented option is one that does something or is refused;
  6. a defect named in a section headed as limitations or known issues is one
     whose record under defects/ is open or held. In December 2026 the
     changelog still listed two that were fixed, and work was planned by it.

A file that records a past state is exempt from 1 to 3 if its first lines
carry `<!-- checkdocs: historical -->`: a changelog entry naming a test that
was later renamed is still true as history, and so is from 4, since the count
it gives was true on its day. CHANGELOG.md is treated that way without the
marker, except that its first entry, the release being made, is held to 6.

Exit status 1 and one line per problem if anything does not hold.
"""
import os
import re
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
sys.dont_write_bytecode = True      # the gate expects to find the tree as it was
import defects  # noqa: E402  the register's own reader

LIMITATIONS = re.compile(r"\b(?:limitations?|known issues?)\b", re.I)
PRESENT = {"open", "held"}
NUMBERS = re.compile(r"\bdefects?\s+(\d+(?:(?:\s*,\s*and\s+|\s*,\s*|\s+and\s+|\s+or\s+|\s+to\s+)\d+)*)|\bdefects/(\d+)\.txt", re.I)


def first_entry(text):
    """A changelog as far as the end of its first entry."""
    entries = [m.start() for m in re.finditer(r"^## \[", text, re.M)]
    return text[:entries[1]] if len(entries) > 1 else text


def limitations(doc, text, status):
    """(how many defects the limitations sections of text name, the problems with them).

    status is the status of each record by its number. A section runs to the
    next heading of its own level or above."""
    named, wrong = 0, []
    # A fenced block's lines are blanked, so that a comment in one is no heading.
    text = re.sub(r"^```.*?^```", lambda m: re.sub(r"[^\n]", " ", m.group(0)), text, flags=re.M | re.S)
    heads = [(m.start(), len(m.group(1)), m.group(2)) for m in re.finditer(r"^(#+) (.*)$", text, re.M)]
    sections, end = [], 0
    for k, (at, level, title) in enumerate(heads):
        if at < end or not LIMITATIONS.search(title):
            continue
        end = next((a for a, other, _ in heads[k + 1:] if other <= level), len(text))
        sections.append((at, end))
    for at, end in sections:
        for m in NUMBERS.finditer(text, at, end):
            group = 1 if m.group(1) else 2
            found = [(int(x.group(0)), m.start(group) + x.start()) for x in re.finditer(r"\d+", m.group(group))]
            for a, b in re.findall(r"(\d+)\s+to\s+(\d+)", m.group(group)):
                found += [(n, m.start(group)) for n in range(int(a) + 1, int(b))]
            for number, where in found:
                named += 1
                if status.get(number) in PRESENT:
                    continue
                says = f"its record says {status[number]}" if number in status else "it has no record"
                wrong.append(f"{doc}:{text.count(chr(10), 0, where) + 1}: presents defect {number} as a present limitation, "
                             f"and {says} (defects/{number:03d}.txt)")
    return named, wrong


def self_test():
    """Plant each kind of text rule 6 is about, and what it leaves alone."""
    status = {1: "open", 2: "held", 3: "fixed", 4: "refused"}
    cases = [
        ("open and held", "## Known limitations\n- a (defect 1)\n- b, defects 1 and 2\n", []),
        ("fixed", "## Known limitations\n\n- a (defect 3)\n", [(3, 3)]),
        ("refused, over a line's end", "## Known Issues\na (defect\n4)\n", [(3, 4)]),
        ("one of a list", "## Limitations\ndefects 1, 3 and 2\n", [(2, 3)]),
        ("inside a range", "## Limitations\ndefects 2 to 4\n", [(2, 3), (2, 4)]),
        ("a link to the record", "## Limitations\n[it](defects/003.txt)\n", [(2, 3)]),
        ("no record", "## Limitations\ndefect 9\n", [(2, 9)]),
        ("a section below", "## Limitations\n### Reading\ndefect 3\n", [(3, 3)]),
        ("another section", "## Limitations\ndefect 1\n## Fixed\ndefect 3\n", []),
        ("a comment in a fenced block", "## Limitations\n```\n# Fixed\n```\ndefect 3\n", [(5, 3)]),
        ("an entry already released", first_entry("## [Unreleased]\n### Known limitations\ndefect 1\n"
                                                   "## [1.0.0]\n### Known limitations\ndefect 3\n"), []),
    ]
    failed = 0
    for name, text, want in cases:
        got = sorted(tuple(map(int, re.match(r"T:(\d+): presents defect (\d+) ", w).groups()))
                     for w in limitations("T", text, status)[1])
        if got != want:
            failed += 1
            print(f"FAIL: {name}: (line, defect) {got}, want {want}")
    if failed:
        print(f"checkdocs: rule 6 is wrong on {failed} of {len(cases)} planted texts")
        return 1
    print(f"checkdocs: rule 6 reports a settled defect among the limitations, and no other, in {len(cases)} planted texts")
    return 0


if sys.argv[1:] == ["--self-test"]:
    sys.exit(self_test())

repo = os.path.abspath(sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(__file__), ".."))
HISTORICAL = {"CHANGELOG.md"}
problems = []


def read(path):
    with open(os.path.join(repo, path), errors="replace") as fh:
        return fh.read()


tracked = subprocess.run(["git", "-C", repo, "ls-files"], capture_output=True, text=True).stdout.split("\n")
docs = [p for p in tracked if p.endswith(".md")]
gofiles = [p for p in tracked if p.endswith(".go")]

# What exists.
tests = set()
for p in gofiles:
    if p.endswith("_test.go"):
        tests.update(re.findall(r"^func (Test\w+|Fuzz\w+|Benchmark\w+|Example\w*)\(", read(p), re.M))

# Fields and methods of the root package's exported types.
members = {}
for p in gofiles:
    if "/" in p or p.endswith("_test.go"):
        continue
    src = read(p)
    for name, body in re.findall(r"^type ([A-Z]\w*) struct \{\n(.*?)^\}", src, re.M | re.S):
        fields = members.setdefault(name, set())
        for ln in body.split("\n"):
            m = re.match(r"\t([A-Z]\w*(?:, [A-Z]\w*)*)\s", ln)
            if m:
                fields.update(x.strip() for x in m.group(1).split(","))
    for recv, meth in re.findall(r"^func \(\w+ \*?([A-Z]\w*)\) ([A-Z]\w*)\(", src, re.M):
        members.setdefault(recv, set()).add(meth)
    for name in re.findall(r"^type ([A-Z]\w*) ", src, re.M):
        members.setdefault(name, set())

PATH_PREFIX = r"(?:scripts|design|internal|testdata|reference|\.github)/"
ROOT_FILE = r"[A-Za-z0-9][A-Za-z0-9_.-]*\.(?:go|md|sh|py|json|yml|mod)"


def exists(rel):
    rel = rel.rstrip("/.,;:")
    return os.path.exists(os.path.join(repo, rel))


for doc in docs:
    text = read(doc)
    historical = os.path.basename(doc) in HISTORICAL or "<!-- checkdocs: historical -->" in text[:600]
    if historical:
        continue
    # Fenced blocks are examples and shell transcripts; they are checked for
    # test names and paths like the prose, but not for type members.
    lines = text.split("\n")
    for n, ln in enumerate(lines, 1):
        where = f"{doc}:{n}"
        # 1. tests
        for t in re.findall(r"\b((?:Test|Fuzz)[A-Z]\w*)\b", ln):
            if t in tests:
                continue
            # A prefix the document uses to mean a family of tests is fine if
            # any test starts with it and the text marks it as a pattern.
            if any(x.startswith(t) for x in tests) and re.search(re.escape(t) + r"(\*|\.\.\.|\w*\$|_)", ln):
                continue
            problems.append(f"{where}: names test {t}, which does not exist")
        # 2. paths in backticks and link targets
        cands = re.findall(r"`([^`\s]+)`", ln) + re.findall(r"\]\(([^)\s#]+)(?:#[^)]*)?\)", ln)
        for c in cands:
            if re.match(r"[a-z]+://", c) or c.startswith("mailto:"):
                continue
            c0 = re.sub(r":\d+(?:-\d+)?$", "", c)          # file.go:123
            if any(ch in c0 for ch in "<>*{}$|=,") or "..." in c0:
                continue
            if re.fullmatch(PATH_PREFIX + r"[\w./-]*", c0) or re.fullmatch(ROOT_FILE, c0):
                if c0.startswith("reference/"):
                    continue                                 # fetched, not tracked
                if not exists(c0):
                    problems.append(f"{where}: names {c0}, which does not exist")
        # 3. members of exported types, in backticks
        for typ, mem in re.findall(r"`(?:jpeg2000\.)?([A-Z]\w*)\.([A-Z]\w*)(?:\(\))?`", ln):
            if typ in members and members[typ] and mem not in members[typ]:
                problems.append(f"{where}: names {typ}.{mem}, and {typ} has no such field or method")

# 4. the conformance count
src = read("conformance_iso_test.go")
total = len(re.findall(r'^\t\{"p[01]_\d\d\.j2k"', src, re.M))
block = re.search(r"var isoKnownFailures = map\[string\]string\{(.*?)^\}", src, re.M | re.S)
failing = len(re.findall(r'^\t"p[01]_\d\d\.j2k":', block.group(1), re.M)) if block else -1
if total == 0 or failing < 0:
    problems.append("conformance_iso_test.go: could not count the conformance cases; update scripts/checkdocs.py")
else:
    conform = total - failing
    # Any document that states the count is held to it; a historical one
    # records the count of its day.
    count = re.compile(r"\b(\d+) of (?:the\s+)?(\d+)\s+class\s+1\s+(?:conformance\s+)?codestreams\b")
    stated = False
    for doc in docs:
        text = read(doc)
        if os.path.basename(doc) in HISTORICAL or "<!-- checkdocs: historical -->" in text[:600]:
            continue
        for m in count.finditer(text):
            stated = stated or doc == "README.md"
            if (int(m.group(1)), int(m.group(2))) != (conform, total):
                n = text.count("\n", 0, m.start()) + 1
                problems.append(f"{doc}:{n}: says {m.group(1)} of {m.group(2)} conformance codestreams; "
                                f"conformance_iso_test.go holds {conform} of {total}")
    if not stated:
        problems.append("README.md: no longer states the conformance count where scripts/checkdocs.py looks for it")

# 5. every documented option does something, or is refused
#
# A field of Options or Config that no production code reads is documentation
# for a feature that is not there: setting it changes nothing. Five were found
# that way in December 2026, one of them recorded in the roadmap as measured
# "Exact". Encode refuses them by name now, in checkUnimplementedOptions. They
# are listed here until each is implemented or removed, and the list is held to
# the code in both directions. encode_options.go reads every field, to check
# it, and is therefore not where a read counts.
UNREAD_KNOWN = {
    "Options.TileOffset", "Options.ImageOffset", "Options.ICCProfile",
    "Options.CompressionRatio", "Options.PrecinctSize",
}
OPTION_CHECKS = "encode_options.go"
production = "\n".join(read(p) for p in gofiles
                       if "/" not in p and not p.endswith("_test.go") and p not in (OPTION_CHECKS, "encode_profile.go"))
unread = set()
for typ in ("Options", "Config"):
    m = re.search(rf"^type {typ} struct \{{\n(.*?)^\}}", production, re.M | re.S)
    if not m:
        problems.append(f"jpeg2000.go: could not find type {typ}; update scripts/checkdocs.py")
        continue
    for ln in m.group(1).split("\n"):
        fm = re.match(r"\t([A-Z]\w*)\s", ln)
        # A read is the field selected from a value of this type. Without
        # type information that is recognised by the names this package gives
        # such values, which keeps Metadata.ICCProfile from counting as a read
        # of Options.ICCProfile.
        holders = r"(?:options|opts|o)" if typ == "Options" else r"(?:cfg|config)"
        if fm and not re.search(rf"\b{holders}\.{fm.group(1)}\b", production):
            unread.add(f"{typ}.{fm.group(1)}")
for f in sorted(unread - UNREAD_KNOWN):
    problems.append(f"{f} is read by no production code: setting it changes nothing")
for f in sorted(UNREAD_KNOWN - unread):
    problems.append(f"{f} is listed in scripts/checkdocs.py as unread, and is read now or is gone: take it off the list")

for f in sorted(UNREAD_KNOWN):
    name = f.split(".")[1]
    if f'{{"{name}", ' not in read(OPTION_CHECKS):
        problems.append(f"{f} does nothing, and checkUnimplementedOptions in {OPTION_CHECKS} does not refuse it")

# 6. what a document calls a limitation is one still
register = {int(rec["id"]): rec["status"] for rec in defects.load(repo)[0] if rec["id"].isdigit()}
limits = 0
for doc in docs:
    text = read(doc)
    if doc == "CHANGELOG.md":
        text = first_entry(text)
    elif os.path.basename(doc) in HISTORICAL or "<!-- checkdocs: historical -->" in text[:600]:
        continue
    named, wrong = limitations(doc, text, register)
    limits += named
    problems += wrong

for p in problems:
    print(p)
if problems:
    print(f"checkdocs: {len(problems)} statement(s) the repository does not back")
    sys.exit(1)
print(f"checkdocs: {len(docs)} documents; every test, path and API member they name exists, "
      f"the conformance count matches the test, {len(UNREAD_KNOWN)} options are not implemented and refused, "
      f"and each of the {limits} defects named among the limitations is open or held")
