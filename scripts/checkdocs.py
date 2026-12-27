#!/usr/bin/env python3
"""Check that the documents say things the repository can back.

    scripts/checkdocs.py [repo]
    scripts/checkdocs.py --self-test    show that rules 6 to 9 fail on what is planted for them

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
     changelog still listed two that were fixed, and work was planned by it;
  7. README.md names by number only a defect whose record is open or held,
     wherever it names it. What was fixed is the changelog's to tell;
  8. a fenced Go block builds. A whole program is built as it stands. A
     fragment has a comment on the line above its fence that gives the names
     it uses, as Go parameters, and is built as the body of a function of
     them:

         <!-- checkdocs: fragment file io.Reader, codestream []byte -->

     The one thing a fragment may do that a program may not is leave a
     variable unused. Nothing is run. The first example of the README did not
     compile until December 2026;
  9. every bullet of the README's lists of what the library does, takes,
     returns and refuses (LISTS, below) says what holds it:

         <!-- held-by: TestName, internal/entropy.TestName -->
         <!-- printed-by: scripts/validate.sh, .github/workflows/ci.yml -->

     The test exists, in the root package or in the one named, and the script
     or workflow exists. That the test holds what the bullet says is for whoever writes
     either to see to: the comment is how the one finds the other. A bullet in
     a section neither in LISTS nor in OTHER_LISTS is a problem, so that a new
     list is put in one of them.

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
import tempfile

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


def settled(text, at, end, status):
    """(how many defects text[at:end] names, [(line, number, what its record says)] for those not open or held)."""
    named, wrong = 0, []
    for m in NUMBERS.finditer(text, at, end):
        group = 1 if m.group(1) else 2
        found = [(int(x.group(0)), m.start(group) + x.start()) for x in re.finditer(r"\d+", m.group(group))]
        for a, b in re.findall(r"(\d+)\s+to\s+(\d+)", m.group(group)):
            found += [(n, m.start(group)) for n in range(int(a) + 1, int(b))]
        for number, where in found:
            named += 1
            if status.get(number) not in PRESENT:
                says = f"its record says {status[number]}" if number in status else "it has no record"
                wrong.append((text.count("\n", 0, where) + 1, number, says))
    return named, wrong


def without_fences(text):
    """text with the lines of its fenced blocks blanked, so that a comment in one is no heading."""
    return re.sub(r"^```.*?^```", lambda m: re.sub(r"[^\n]", " ", m.group(0)), text, flags=re.M | re.S)


def limitations(doc, text, status):
    """(how many defects the limitations sections of text name, the problems with them).

    status is the status of each record by its number. A section runs to the
    next heading of its own level or above."""
    named, wrong = 0, []
    text = without_fences(text)
    heads = [(m.start(), len(m.group(1)), m.group(2)) for m in re.finditer(r"^(#+) (.*)$", text, re.M)]
    sections, end = [], 0
    for k, (at, level, title) in enumerate(heads):
        if at < end or not LIMITATIONS.search(title):
            continue
        end = next((a for a, other, _ in heads[k + 1:] if other <= level), len(text))
        sections.append((at, end))
    for at, end in sections:
        count, found = settled(text, at, end, status)
        named += count
        wrong += [f"{doc}:{line}: presents defect {number} as a present limitation, and {says} (defects/{number:03d}.txt)"
                  for line, number, says in found]
    return named, wrong


def named_by_number(doc, text, status):
    """Rule 7: (how many defects text names, the problems with them)."""
    named, found = settled(text, 0, len(text), status)
    return named, [f"{doc}:{line}: names defect {number}, and {says} (defects/{number:03d}.txt): say what is so now, "
                   "and leave the history to CHANGELOG.md" for line, number, says in found]


FENCE = re.compile(r"^```(?:go|golang)[ \t]*\n(.*?)^```", re.M | re.S)
FRAGMENT = re.compile(r"<!-- checkdocs: fragment\b\s*(.*?)\s*-->\n\Z")
PACKAGES = {"bytes": "bytes", "color": "image/color", "errors": "errors", "fmt": "fmt", "image": "image", "io": "io", "os": "os"}
MODULE = "github.com/mrjoshuak/go-jpeg2000"


def build_blocks(texts, root, module=MODULE, name="jpeg2000"):
    """Rule 8: (programs, fragments, problems) for the Go blocks of texts, {document: text}.

    root is the module they import, by the path module and the name name. Each
    block is a package of its own in one module made for the run, so that one
    build answers for all of them."""
    blocks, kinds, wrong = [], [0, 0], []
    packages = dict(PACKAGES, **{name: module})
    for doc, text in texts.items():
        for m in FENCE.finditer(text):
            line, body = text.count("\n", 0, m.start(1)) + 1, m.group(1)
            fragment = FRAGMENT.search(text[:m.start()])
            kinds[bool(fragment)] += 1
            head = ""
            if fragment:
                code = fragment.group(1) + "\n" + re.sub(r"//.*", "", body)
                used = [p for p in packages if re.search(rf"\b{p}\.[A-Z]", code)]
                head = "package p\n" + "".join(f'import {p} "{packages[p]}"\n' for p in used)
                head += f"func _({fragment.group(1)}) {{\n"
                body += "}\n"
            blocks.append((doc, line, bool(fragment), head, body))
    if not blocks:
        return kinds[0], kinds[1], wrong
    with tempfile.TemporaryDirectory(prefix="checkdocs-") as tmp:
        with open(os.path.join(tmp, "go.mod"), "w") as fh:
            fh.write(f'module blocks\n\ngo 1.21\n\nrequire {module} v0.0.0\n\nreplace {module} => "{root}"\n')
        for i, (_, _, _, head, body) in enumerate(blocks):
            os.mkdir(os.path.join(tmp, f"b{i}"))
            with open(os.path.join(tmp, f"b{i}", "b.go"), "w") as fh:
                fh.write(head + body)
        # A block that does not parse keeps the rest from being compiled, so what
        # has answered is left out and the rest is built again.
        left = list(range(len(blocks)))
        while left:
            try:
                # -e for every error of a package and not the first ten: an unused variable is let
                # pass in a fragment, and must not be what hides another.
                r = subprocess.run(["go", "build", "-gcflags=-e", "-o", os.devnull] + [f"./b{i}" for i in left], cwd=tmp, text=True,
                                   capture_output=True, env=dict(os.environ, GOWORK="off", GOFLAGS="-mod=mod"))
                out, failed = r.stdout + r.stderr, r.returncode != 0
            except OSError as err:
                out, failed = str(err), True
            if not failed:
                break
            answered = set()
            for i, line, says in re.findall(r"^(?:\./)?b(\d+)/b\.go:(\d+)(?::\d+)?: (.*)$", out, re.M):
                answered.add(int(i))
                doc, start, fragment, head, _ = blocks[int(i)]
                if fragment and says.startswith("declared and not used"):
                    continue
                at = max(start, start + int(line) - 1 - head.count("\n"))
                wrong.append(f"{doc}:{at}: the Go block does not build: {says}")
            if not answered:
                wrong.append(f"the Go blocks could not be built: {' '.join(out.split())[:300]}")
                break
            left = [i for i in left if i not in answered]
    return kinds[0], kinds[1], wrong


# The README's lists whose every bullet is held to something, and those that
# are not about what the library does.
LISTS = ["Features", "Colorspace Handling", "Decoding Output", "Encoding Input", "Known Limitations"]
OTHER_LISTS = ["Conformance", "Contributing", "References"]
ANCHOR = re.compile(r"<!--\s*(held-by|printed-by):\s*(.*?)\s*-->", re.S)


def anchors(doc, text, has_test, has_script, lists=LISTS, others=OTHER_LISTS):
    """Rule 9: (how many bullets are held, the problems).

    has_test(directory, name) and has_script(path) say what exists; the root
    package's directory is ''."""
    held, wrong, section, bullets, seen = 0, [], "", [], set()
    open_bullet = False
    for n, line in enumerate(without_fences(text).split("\n"), 1):
        head = re.match(r"#+ (.*)$", line)
        if head:
            section, open_bullet = head.group(1).strip(), False
            seen.add(section)
        elif re.match(r"\s*[-*+] ", line):
            bullets.append([section, n, line])
            open_bullet = True
        elif open_bullet and line.startswith(" ") and line.strip():
            bullets[-1][2] += "\n" + line
        else:
            open_bullet = False
    for name in lists:
        if name not in seen:
            wrong.append(f"{doc}: has no section {name!r}, which scripts/checkdocs.py holds: correct LISTS")
    for section, n, body in bullets:
        if section in others:
            continue
        if section not in lists:
            wrong.append(f"{doc}:{n}: a list in the section {section!r}, which is neither in LISTS nor in OTHER_LISTS")
            continue
        found = ANCHOR.findall(body)
        names = [(kind, x.strip()) for kind, value in found for x in value.split(",")]
        if not names:
            wrong.append(f"{doc}:{n}: nothing is said to hold this: add <!-- held-by: TestName --> or "
                         "<!-- printed-by: scripts/NAME -->")
            continue
        bad = []
        for kind, x in names:
            if kind == "printed-by":
                if not (x.startswith(("scripts/", ".github/workflows/")) and has_script(x)):
                    bad.append(f"{doc}:{n}: printed-by {x or 'nothing'}, which is no script or workflow here")
                continue
            m = re.fullmatch(r"(?:([\w./-]+)\.)?(Test\w+)", x)
            if not m or not has_test(m.group(1) or "", m.group(2)):
                bad.append(f"{doc}:{n}: held-by {x or 'nothing'}, which is no test of "
                           f"{m.group(1) if m and m.group(1) else 'the root package'}")
        held += not bad
        wrong += bad
    return held, wrong


def self_test():
    """Plant each kind of text rules 6 to 9 are about, and what they leave alone."""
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
    total = len(cases)

    def expect(name, got, want):
        """got is problems, and want a piece of each, in order."""
        nonlocal failed, total
        total += 1
        if len(got) != len(want) or any(w not in g for g, w in zip(got, want)):
            failed += 1
            print(f"FAIL: {name}: {got}, want {want}")

    # 7
    for name, text, want in [
        ("README, an open one", "defect 1, and defects 1 and 2\n", []),
        ("README, history", "wrong\nuntil defects 1 and 3 were fixed\n", ["T:2: names defect 3, and its record says fixed"]),
        ("README, refused, in any section", "## Reading\na (defect 4)\n", ["T:2: names defect 4, and its record says refused"]),
    ]:
        expect(name, named_by_number("T", text, status)[1], want)

    # 8, against a module of one function
    program = "```go\npackage main\n\nimport \"example.invalid/lib\"\n\nfunc main() {\n%s}\n```\n"
    marker = "<!-- checkdocs: fragment %s -->\n```go\n%s```\n"
    with tempfile.TemporaryDirectory(prefix="checkdocs-lib-") as lib:
        for name, text in (("go.mod", "module example.invalid/lib\n\ngo 1.21\n"),
                           ("lib.go", "package lib\n\nfunc Twice(n int) int { return 2 * n }\n")):
            with open(os.path.join(lib, name), "w") as fh:
                fh.write(text)
        texts = {
            "good": program % "\tprintln(lib.Twice(2))\n",
            "unused": "one\n\n" + program % "\tn := lib.Twice(2)\n",
            "unmarked": "```go\nn := lib.Twice(2)\n```\n",
            "fragment": marker % ("n int", "m := lib.Twice(n)\n"),
            "bare": marker % ("", "// io.Reader\nm := lib.Twice(1)\n"),
            "undefined": marker % ("n int", "m := lib.Twice(n)\nk := lib.Thrice(n)\n"),
            "undeclared": marker % ("n int", "m := lib.Twice(other)\n"),
            "not Go": "```bash\ngo build\n```\n",
        }
        programs, fragments, wrong = build_blocks(texts, lib, "example.invalid/lib", "lib")
        expect("Go blocks", sorted(wrong), ["undeclared:3: the Go block does not build: undefined: other",
                                            "undefined:4: the Go block does not build: undefined: lib.Thrice",
                                            "unmarked:2: the Go block does not build: ",
                                            "unused:9: the Go block does not build: declared and not used"])
        expect("Go blocks, counted", [f"{programs} {fragments}"], ["3 4"])
        expect("Go blocks, all good", build_blocks({k: texts[k] for k in ("good", "fragment", "bare", "not Go")},
                                                   lib, "example.invalid/lib", "lib")[2], [])
        expect("Go blocks, no module", build_blocks({"good": texts["good"]}, os.path.join(lib, "none"),
                                                    "example.invalid/lib", "lib")[2], ["does not exist"])

    # 9
    FILES = {"scripts/x.sh", ".github/workflows/x.yml", "x.go"}

    def has_test(where, name):
        return (where, name) in {("", "TestRoot"), ("internal/x", "TestInner")}

    for name, text, want in [
        ("held", "- a <!-- held-by: TestRoot, internal/x.TestInner -->\n- b\n  c <!-- printed-by: scripts/x.sh -->\n", []),
        ("bare", "- a <!-- held-by: TestRoot -->\n- b\n", ["T:3: nothing is said to hold this"]),
        ("a bullet in a bullet", "- a <!-- held-by: TestRoot -->\n  - b\n    c\n", ["T:3: nothing is said"]),
        ("a comment below the list", "- a\n\n<!-- held-by: TestRoot -->\n", ["T:2: nothing is said"]),
        ("no such test", "- a <!-- held-by: TestRoot, TestGone -->\n", ["held-by TestGone, which is no test of the root"]),
        ("another package's test", "- a <!-- held-by: TestInner -->\n", ["held-by TestInner, which is no test of the root"]),
        ("the wrong package", "- a <!-- held-by: internal/x.TestRoot -->\n", ["which is no test of internal/x"]),
        ("no such script", "- a <!-- printed-by: scripts/gone.sh -->\n", ["scripts/gone.sh, which is no script"]),
        ("a workflow", "- a <!-- printed-by: scripts/x.sh, .github/workflows/x.yml -->\n", []),
        ("no such workflow", "- a <!-- printed-by: .github/workflows/gone.yml -->\n", ["gone.yml, which is no script or workflow"]),
        ("a file that is neither", "- a <!-- printed-by: x.go -->\n", ["x.go, which is no script or workflow"]),
        ("an empty one", "- a <!-- held-by: -->\n", ["held-by nothing"]),
        ("a list not known", "- a <!-- held-by: TestRoot -->\n## New\n- b\n", ["T:4: a list in the section 'New'"]),
        ("a list that is not held", "- a <!-- held-by: TestRoot -->\n## Other\n- b\n", []),
        ("a fenced list", "- a <!-- held-by: TestRoot -->\n```\n- b\n```\n", []),
    ]:
        expect(name, anchors("T", "## List\n" + text, has_test, FILES.__contains__, ["List"], ["Other"])[1], want)
    expect("a section gone", anchors("T", "## Else\n", has_test, bool, ["List"], [])[1], ["has no section 'List'"])

    if failed:
        print(f"checkdocs: the rules are wrong on {failed} of {total} planted cases")
        return 1
    print(f"checkdocs: rules 6 to 9 report a settled defect, a Go block that does not build and a bullet nothing holds, "
          f"and nothing else, in {total} planted cases")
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
    # In the README rule 7 covers these sections with the rest.
    named, wrong = (named_by_number if doc == "README.md" else limitations)(doc, text, register)
    limits += named
    problems += wrong

# 8. the Go blocks build
programs, fragments, wrong = build_blocks(
    {doc: read(doc) for doc in docs
     if os.path.basename(doc) not in HISTORICAL and "<!-- checkdocs: historical -->" not in read(doc)[:600]}, repo)
problems += wrong

# 9. every bullet of the README's lists says what holds it
where = {}
for p in gofiles:
    if p.endswith("_test.go"):
        where.setdefault(os.path.dirname(p), set()).update(re.findall(r"^func (Test\w+)\(", read(p), re.M))
held, wrong = anchors("README.md", read("README.md"), lambda d, name: name in where.get(d, ()),
                      lambda p: p in tracked)
problems += wrong

for p in problems:
    print(p)
if problems:
    print(f"checkdocs: {len(problems)} statement(s) the repository does not back")
    sys.exit(1)
print(f"checkdocs: {len(docs)} documents; every test, path and API member they name exists, "
      f"the conformance count matches the test, {len(UNREAD_KNOWN)} options are not implemented and refused, "
      f"each of the {limits} defects named as a limitation or in the README is open or held, "
      f"{programs} Go programs and {fragments} fragments build, and {held} bullets of the README name what holds them")
