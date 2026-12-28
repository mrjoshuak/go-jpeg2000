#!/usr/bin/env python3
"""Grade this library against the capability inventory, and keep CAPABILITIES.md true.

    scripts/capabilities.py              measure every row and compare with what is recorded
    scripts/capabilities.py --check      the generated documents are what the inventory generates (no oracle needed)
    scripts/capabilities.py --update     measure, then rewrite the recorded grades and the documents
    scripts/capabilities.py --write      rewrite the generated documents from the inventory as recorded
    scripts/capabilities.py --only RE    measure only the rows whose id matches RE
    scripts/capabilities.py --try read|write 'PROBE'   run one probe and print what it found
    scripts/capabilities.py --facts FILE               print what the parser sees in a file
    scripts/capabilities.py --snapshot openjpeg.h      rewrite the list of what OpenJPEG's header declares
    scripts/capabilities.py --fixture NAME FILE        write one of the runner's source rasters to a file

Until December 2026 this project's feature list was written from its own menu.
It said the library matched the reference implementation, and then the
standard's conformance files were run for the first time and 5 of 23 decoded:
the rest carried features that had never been on any list, so nothing could
say they were missing. Parsing a marker had been counted as supporting it.

The inventory under capabilities/ is the outside list: every capability
ISO/IEC 15444-1 and 15444-15 define, every option OpenJPEG and OpenJPH offer,
and everything this package exports, one record each, with a grade for reading
and a grade for writing. This program is what keeps the grades honest. A grade
is not typed in and believed. For every record that names a probe it

  1. builds a fixture that reaches the feature, and checks from the bytes of
     the file that it does (a tiling probe has more than one tile);
  2. runs the control: the oracle has to return its own file to the source
     before anything it says is used;
  3. reads the file with this library, or has the oracle read what this
     library wrote;
  4. compares every sample at its own width and sign, and names the grade.

It fails if a measured grade differs from the recorded one in either
direction, so a fix has to update its record and a regression cannot hide.
Records graded "wrong" are allowed, because they are the truth today, but each
has to carry the number of a defect in the register (defects/, DEFECTS.md).

Two texts are generated from the inventory and held to it by --check:
CAPABILITIES.md, which gives every grade that is wrong today with the probe
that reproduces it, and the status table in the README.

It also checks that the list is still the outside list: every option the
installed opj_compress, opj_decompress, opj_dump, ojph_compress and ojph_expand
print in their help has a record, every field and function of OpenJPEG's
public header has one, and so does every identifier this package exports. A
release of either tool that adds an option then fails here instead of passing
unnoticed.

A missing oracle is reported as a gap and the records that need it are not
measured; under STRICT=1 a gap is a failure, as in scripts/validate.sh.

A grade is a statement about this library made through an oracle, and the
grades are recorded with particular oracles: the pinned releases that
scripts/build-oracles.sh builds and names. A run compares what is installed
with what is pinned. The same versions: every rule above. Another version: that is
itself a gap, said once with both versions, and a grade that then differs or
cannot be measured is a gap naming both versions and not a mismatch, because
it is not yet known whose difference it is. Under STRICT=1 a gap is a failure,
so a strict run is one made with the pinned oracles or it does not pass: the
point of STRICT is that the gate cannot pass having measured with the wrong
instrument any more than having measured nothing. --update refuses to record
grades made with any other oracle.

Versions are not builds. The same OpenJPEG release built without JPIP writes
an unreadable file for -jpip, and its raw reader takes a signed 8-bit sample
through plain char, which is unsigned on Linux arm64. Where a fixture would
depend on such a thing it is made another way: a file committed under
testdata/oracle with its provenance, or a derivation.

Reading grades
  exact                  every sample equals the oracle's own decode
  within N               irreversible coding: no sample further than N from it, in
                         the one file or the set of files the note is of
  within N of the source irreversible coding with every pass kept, over a set of
                         files: no sample further than N from what was coded
  as near the source     irreversible coding, where the oracle's own decode is not
                         near enough to the truth to be held to: over a set of
                         files, no further from the source than the oracle is
  refused by name        an error that names the feature
  refused for another feature   the only fixture is refused, by name, for something
                         else it carries, so this capability is not reached
  refused, not by name   an error that does not say what the file has
  wrong                  decodes without error to different samples: a defect
  crash                  the decoder panics or does not finish: a defect
  no API                 a decode-side control the references have and this has not
  untested: why          no installed tool writes it and no conformance file carries it
Writing grades
  verified               an oracle reads it back exactly, or within the bound
                         the file's own quantization implies
  offered, unverified    the API takes it and no oracle here can check the result
  not offered            there is no way to ask for it
  option does nothing    the API has a field for it and the output does not change
  wrong                  an oracle refuses the file or reads back other samples: a defect
For an API control, either column may hold "equivalent: Name" or "none".
"-" means the direction does not apply.

Python 3 standard library only.
"""

import concurrent.futures
import glob
import hashlib
import json
import os
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import threading
import zlib

REPO = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
INVENTORY = os.path.join(REPO, "capabilities")
DOCUMENT = os.path.join(REPO, "CAPABILITIES.md")
SNAPSHOT = os.path.join(INVENTORY, "openjpeg-api.txt")
README = os.path.join(REPO, "README.md")
NOT_RECORDS = ("openjpeg-api.txt",)
STRICT = os.environ.get("STRICT", "0") == "1"
DEFAULT_SIZE = (61, 43)
TOOL_TIMEOUT = 120

READ_GRADES = ("exact", "within", "as near the source", "refused by name", "refused for another feature", "refused, not by name",
               "wrong", "crash", "no API", "untested", "equivalent", "none", "-")
WRITE_GRADES = ("verified", "offered, unverified", "not offered", "option does nothing", "wrong",
                "untested", "equivalent", "none", "-")
# Worst first: the grade of a record measured on several files is the worst of them.
SEVERITY = ["crash", "wrong", "refused, not by name", "refused for another feature", "refused by name",
            "within", "as near the source", "exact"]


class Gap(Exception):
    """Something could not be measured: an oracle is missing or would not make the fixture."""


class Missing(Gap):
    """A tool or the conformance data is not installed here."""


class Unreached(Gap):
    """The file does not hold what the probe says it must."""


class Broken(Exception):
    """The probe itself is at fault: it did not reach the feature it names."""


# --------------------------------------------------------------------------
# The inventory
# --------------------------------------------------------------------------
#
# capabilities/*.txt, read in name order. A record is a block of "key: value"
# lines ended by a blank line; a line that starts with white space continues
# the value above it; a line that starts with "#" is a comment. One field per
# line is what makes a changed grade a one-line diff.

FIELDS = ["id", "what", "source", "basis", "covers",
          "read-probe", "read", "read-note", "write-probe", "write", "write-note",
          "defect", "evidence", "remark"]
REQUIRED = ["id", "what", "source", "basis", "read", "write"]
BASES = ("source", "tool", "library", "memory")
MEASURED = ("exact", "within", "as near the source", "refused by name", "refused for another feature", "refused, not by name",
            "wrong", "crash", "verified", "option does nothing")
UNMEASURED = ("no API", "equivalent", "none", "-")


class Record(dict):
    """One capability. Missing fields read as ''. Remembers where it was written."""

    def __missing__(self, key):
        return ""

    path = ""
    first = 0      # index of the record's first line in its file
    last = 0       # index one past its last line
    area = ""


class Area:
    def __init__(self, title):
        self.title, self.about, self.records = title, "", []


def load_inventory(directory=INVENTORY):
    """Returns (records, areas, problems). An area is opened by a '#area: Title' line
    and described by the '#about: ...' lines that follow it; the records after it,
    in that file, belong to it."""
    records, areas, problems = [], [], []
    for path in sorted(glob.glob(os.path.join(directory, "*.txt"))):
        if os.path.basename(path) in NOT_RECORDS:
            continue
        with open(path) as fh:
            lines = fh.read().split("\n")
        rec, key, area = None, None, None
        rel = os.path.relpath(path, REPO)
        for n, line in enumerate(lines + [""]):
            if line.startswith("#area:"):
                area = Area(line[6:].strip())
                areas.append(area)
                continue
            if line.startswith("#about:"):
                if area is None:
                    problems.append(f"{rel}:{n + 1}: #about: with no #area: above it")
                else:
                    area.about = (area.about + " " + line[7:].strip()).strip()
                continue
            if line.startswith("#"):
                if rec is not None:
                    problems.append(f"{rel}:{n + 1}: a comment inside a record; put it between records, "
                                    "or in the record's remark")
                continue
            if not line.strip():
                if rec is not None:
                    rec.last = n
                    records.append(rec)
                    if area is None:
                        problems.append(f"{rel}:{rec.first + 1}: record {rec['id']} comes before any #area: line")
                    else:
                        rec.area = area.title
                        area.records.append(rec)
                rec, key = None, None
                continue
            if line[0] in " \t":
                if rec is None or key is None:
                    problems.append(f"{rel}:{n + 1}: a continuation line with nothing to continue")
                    continue
                rec[key] = (rec[key] + " " + line.strip()).strip()
                continue
            m = re.match(r"([a-z-]+):\s*(.*)$", line)
            if not m or m.group(1) not in FIELDS:
                problems.append(f"{rel}:{n + 1}: not a field of a record: {line[:60]!r}")
                continue
            if rec is None:
                rec = Record()
                rec.path, rec.first = path, n
            key = m.group(1)
            if key in rec:
                problems.append(f"{rel}:{n + 1}: {key} is given twice in one record")
            rec[key] = m.group(2).strip()
    seen = {}
    for rec in records:
        where = f"{os.path.relpath(rec.path, REPO)}:{rec.first + 1}"
        for f in REQUIRED:
            if not rec[f]:
                problems.append(f"{where}: record {rec['id'] or '?'} has no {f}")
        if rec["id"] in seen:
            problems.append(f"{where}: id {rec['id']} is also at {seen[rec['id']]}")
        seen[rec["id"]] = where
        if rec["id"] and not re.fullmatch(r"[a-z0-9][a-z0-9.-]*", rec["id"]):
            problems.append(f"{where}: id {rec['id']!r} should be lower-case words joined by dots or hyphens")
        if rec["basis"] and rec["basis"] not in BASES:
            problems.append(f"{where}: basis {rec['basis']!r} is not one of {', '.join(BASES)}")
        for side, allowed in (("read", READ_GRADES), ("write", WRITE_GRADES)):
            g, probe = rec[side], rec[side + "-probe"]
            cls = grade_class(g)
            if g and cls not in allowed:
                problems.append(f"{where}: {rec['id']}: {side} grade {g!r} is not one this program knows")
                continue
            if cls in ("untested", "equivalent") and not g.partition(":")[2].strip():
                problems.append(f"{where}: {rec['id']}: {side} grade {g!r} needs its reason or the name")
            if cls == "within" and not re.fullmatch(r"within \d+( of the source)?", g):
                problems.append(f"{where}: {rec['id']}: {side} grade {g!r} should be 'within N' or 'within N of the source'")
            if probe and cls in UNMEASURED:
                problems.append(f"{where}: {rec['id']}: {side} has a probe and the grade {g!r}, which nothing measures")
            if not probe and cls in MEASURED:
                problems.append(f"{where}: {rec['id']}: {side} is graded {g!r} with no probe to measure it")
            if not probe and cls == "wrong":
                problems.append(f"{where}: {rec['id']}: {side} is graded wrong with no probe to show it")
    return records, areas, problems


def wrap(key, value, width=100):
    """A field as the lines of a record: wrapped at spaces, continuation lines indented."""
    out, line = [], key + ":"
    for word in value.split(" "):
        if len(line) + 1 + len(word) > width and line.strip() and not line.endswith(":"):
            out.append(line)
            line = "   "
        line += " " + word
    out.append(line)
    return out


def rewrite(records):
    """Write back the records whose fields changed, each in the canonical field order."""
    by_path = {}
    for rec in records:
        if getattr(rec, "dirty", False):
            by_path.setdefault(rec.path, []).append(rec)
    for path, recs in by_path.items():
        with open(path) as fh:
            lines = fh.read().split("\n")
        for rec in sorted(recs, key=lambda r: -r.first):
            block = []
            for key in FIELDS:
                if rec[key]:
                    block += wrap(key, rec[key])
            lines[rec.first:rec.last] = block
        with open(path, "w") as fh:
            fh.write("\n".join(lines))


def grade_class(grade):
    """'within 1' -> 'within'; 'untested: no tool' -> 'untested'; 'equivalent: X' -> 'equivalent'."""
    if grade.startswith("within "):
        return "within"
    for prefix in ("untested", "equivalent"):
        if grade.startswith(prefix + ":"):
            return prefix
    return grade


def register_defects():
    """The defect numbers the register holds, with each one's status. The register is
    scripts/defects.py's, imported when asked for because it imports this file too, and
    without leaving a __pycache__ behind."""
    here = os.path.dirname(os.path.abspath(__file__))
    if here not in sys.path:
        sys.path.insert(0, here)
    sys.dont_write_bytecode = True
    import defects
    return {int(rec["id"]): rec["status"] for rec in defects.load()[0] if rec["id"].isdigit()}


def go_tests():
    """{name: directory} for every Test and Fuzz function in the tree. This is how a test a
    record names is found, here and in scripts/defects.py."""
    where = {}
    for path in glob.glob(os.path.join(REPO, "**", "*_test.go"), recursive=True):
        with open(path) as fh:
            for name in re.findall(r"^func (Test\w+|Fuzz\w+)\(", fh.read(), re.M):
                where.setdefault(name, os.path.dirname(path))
    return where


# --------------------------------------------------------------------------
# Fixtures
# --------------------------------------------------------------------------
#
# Every fixture is generated here, from integers, so it is the same on every
# machine. Each one is a gradient, a texture and noise, and is made to touch
# both ends of its range: a 16-bit fixture that stays under 2^15 is how half of
# all 16-bit values once decoded wrong for months with every check green.

class Plane:
    __slots__ = ("w", "h", "dx", "dy", "depth", "signed", "data")

    def __init__(self, w, h, depth, signed, data, dx=1, dy=1):
        self.w, self.h, self.depth, self.signed, self.data, self.dx, self.dy = w, h, depth, signed, data, dx, dy

    def range(self):
        lo = -(1 << (self.depth - 1)) if self.signed else 0
        return lo, lo + (1 << self.depth) - 1


class Raster:
    """An image as the codestream sees it: components on their own grids."""

    def __init__(self, w, h, comps, kind="", isfloat=False):
        self.w, self.h, self.comps, self.kind, self.isfloat = w, h, comps, kind, isfloat


def ceildiv(a, b):
    return -(-a // b)


def gen_plane(w, h, depth, signed, seed):
    lo = -(1 << (depth - 1)) if signed else 0
    hi = lo + (1 << depth) - 1
    s = (seed * 2654435761 + 12345) & 0x7FFFFFFF
    out = []
    for y in range(h):
        gy = y * 1000 // max(h - 1, 1)
        for x in range(w):
            s = (s * 1103515245 + 12345) & 0x7FFFFFFF
            g = (x * 1000 // max(w - 1, 1) + gy) // 2
            t = ((x * 5 + y * 3 + seed * 11) % 64) * 1000 // 63
            r = (s >> 8) % 1001
            v = (5 * g + 2 * t + 3 * r) // 10
            out.append(lo + v * (hi - lo) // 1000)
    if w * h >= 4:
        out[0], out[w - 1], out[(h - 1) * w], out[-1] = lo, hi, hi, lo
    return out


FLOAT_SPECIAL = [0x00000000, 0x80000000, 0x7f800000, 0xff800000, 0x7fc00000, 0xffc00000,
                 0x7fffffff, 0xffffffff, 0x00000001, 0x80000001, 0x007fffff, 0x807fffff,
                 0x7f7fffff, 0xff7fffff, 0x3f800000, 0xbf800000]


def gen_float_bits(w, h, c):
    """binary32 bit patterns: both zeros, both infinities, NaNs with payloads, the
    smallest and largest denormals, FLT_MAX, then a spread of everything else.
    Small positive values are what hid a 32-bit overflow on this path."""
    out = []
    for i in range(w * h):
        if i < len(FLOAT_SPECIAL):
            out.append(FLOAT_SPECIAL[i])
            continue
        s = (i * 1664525 + c * 1013904223 + 22695477) & 0xFFFFFFFF
        s = (s * 1664525 + 1013904223) & 0xFFFFFFFF
        out.append(s ^ (s >> 15))
    return out


# capart is three components on three grids, which is no luma and chroma: a
# codestream of them with no label stays red, green and blue (defect 190).
SUBSAMPLED = {"c420": [(1, 1), (2, 2), (2, 2)], "c422": [(1, 1), (2, 1), (2, 1)],
              "c411": [(1, 1), (4, 1), (4, 1)], "c440": [(1, 1), (1, 2), (1, 2)],
              "capart": [(1, 1), (2, 2), (2, 1)],
              "mix420": [(1, 1), (2, 2), (2, 2)]}
# mix420 is c420 with color differences two bits deeper than the luma: a luma
# and chroma by their grids that no image type holds, and of which
# opj_decompress writes the components apart (defect 193).
SUBSAMPLED_DEPTHS = {"mix420": [8, 10, 10]}


# The kinds of image a set of files is made from (see measure_set): noise over
# the whole range, noise of its two ends alone, a gradient over the whole
# range, one value everywhere, and a photograph. The photograph is the one 16-bit image of the ISO/IEC 15444-4
# suite, file7.jp2, whose codestream is lossless: photograph() has OpenJPEG
# decode it, and a shallower depth is its upper bits.
PHOTOGRAPH_FILE = "file7.jp2"
PHOTOGRAPH = {}
PHOTOGRAPH_LOCK = threading.Lock()


def photograph(tools):
    """Read the photograph the "photo" fixtures are cut from, once."""
    with PHOTOGRAPH_LOCK:
        if PHOTOGRAPH:
            return
        if not tools.conf:
            raise Missing("the photograph is a file of the ISO/IEC 15444-4 suite, which is not here; "
                          "run scripts/fetch-conformance.sh")
        with open(os.path.join(tools.conf, "input", "conformance", PHOTOGRAPH_FILE), "rb") as fh:
            data = fh.read()
        # The codestream without its boxes, so that nothing converts its colors.
        data = data[data.index(b"jp2c") + 4:]
        facts = facts_of(data)
        if facts.get("cod.xform") != 1 or facts.get("siz.depth") != 16:
            raise Broken(f"{PHOTOGRAPH_FILE} is not the lossless 16-bit file the photograph is taken from")
        path = os.path.join(tools.work, "photograph.j2k")
        with open(path, "wb") as fh:
            fh.write(data)
        try:
            PHOTOGRAPH["planes"] = opj_decode(tools, path, os.path.join(tools.work, "photograph"), (), facts)[0]
        except Refused as e:
            raise Gap(f"OpenJPEG does not read {PHOTOGRAPH_FILE}: {e}")


def gen_set_plane(kind, w, h, depth, c):
    """Component c of a "photo", "noise", "ends", "ramp" or "flat" fixture."""
    hi = (1 << depth) - 1
    if kind == "photo":
        src = PHOTOGRAPH["planes"][(c + 1) % 3]
        x0, y0 = (src.w - w) // 2, (src.h - h) // 2
        if x0 < 0 or y0 < 0:
            raise Broken(f"the photograph is {src.w}x{src.h}, smaller than {w}x{h}")
        return [src.data[(y0 + y) * src.w + x0 + x] >> (16 - depth) for y in range(h) for x in range(w)]
    if kind == "ramp":
        # Each component runs its own way: across, down, and back across.
        at = [lambda x, y: x * h + y, lambda x, y: y * w + x, lambda x, y: w * h - 1 - x * h - y][c]
        return [at(x, y) * hi // (w * h - 1) for y in range(h) for x in range(w)]
    if kind == "flat":
        return [hi * (3 + 2 * c) // 10] * (w * h)
    s = (depth * 2654435761 + c * 1013904223 + 12345) & 0x7FFFFFFF
    out = []
    for _ in range(w * h):
        s = (s * 1103515245 + 12345) & 0x7FFFFFFF
        out.append((s >> 8) & hi if kind == "noise" else hi * (s >> 8 & 1))
    return out


def make_fixture(spec):
    """'gray8', 'rgb16@96x64', 'sgray12', 'c420', 'mix', 'mix420', 'float3', 'n5x8', 'half1', 'pal'."""
    name, _, size = spec.partition("@")
    w, h = DEFAULT_SIZE
    if size:
        w, h = (int(v) for v in size.split("x"))
    if name in SUBSAMPLED:
        comps = []
        for c, (dx, dy) in enumerate(SUBSAMPLED[name]):
            cw, ch = ceildiv(w, dx), ceildiv(h, dy)
            depth = SUBSAMPLED_DEPTHS.get(name, [8, 8, 8])[c]
            comps.append(Plane(cw, ch, depth, False, gen_plane(cw, ch, depth, False, 7 + c), dx, dy))
        return Raster(w, h, comps, name)
    if name == "mix":
        # Depths that differ between components. Component 0 is the shallow
        # one on purpose: a decoder that scales everything by component 0's
        # depth then has something to get wrong. All unsigned, because the
        # only installed tool that writes mixed depths reads them from a .yuv
        # file, which it takes as unsigned.
        layout = [(8, False), (12, False), (10, False)]
        return Raster(w, h, [Plane(w, h, d, s, gen_plane(w, h, d, s, 31 + c)) for c, (d, s) in enumerate(layout)], name)
    m = re.fullmatch(r"(float|half)([13])", name)
    if m:
        n = int(m.group(2))
        if m.group(1) == "float":
            comps = [Plane(w, h, 32, True, gen_float_bits(w, h, c)) for c in range(n)]
        else:
            comps = [Plane(w, h, 16, True, [b >> 16 for b in gen_float_bits(w, h, c)]) for c in range(n)]
        return Raster(w, h, comps, name, isfloat=True)
    m = re.fullmatch(r"(s?)adv(?:(\d)x)?(\d+)", name)
    if m:
        # An arrangement found by search (defect 27): with the
        # two ends of the range where it is true and false, the lowpass of a
        # 5/3 highpass band grows a bit past the band's nominal range, which
        # is what a lossless encoder's guard bits have to hold. One
        # component, or three as p, not-p, p, where the reversible color
        # transform's differences span twice the range; a fourth is opaque.
        signed, n, depth = m.group(1) == "s", int(m.group(2) or 1), int(m.group(3))
        lo = -(1 << (depth - 1)) if signed else 0
        hi = lo + (1 << depth) - 1
        hx, vy = "------+--+++--+-", "--+--+++++++--+-"
        on = [2 <= y % 16 <= 14 and (hx[x % 16] == "+") == (vy[y % 16] == "+") for y in range(h) for x in range(w)]
        planes = []
        for c in range(n):
            if c == 3:
                planes.append(Plane(w, h, depth, signed, [hi] * (w * h)))
            else:
                planes.append(Plane(w, h, depth, signed, [hi if v != (c == 1) else lo for v in on]))
        return Raster(w, h, planes, name)
    m = re.fullmatch(r"check3x(\d+)", name)
    if m:
        # Three components at the ends of the range, each out of step with
        # the others: the largest chroma differences a color transform can
        # be asked to carry.
        depth = int(m.group(1))
        hi = (1 << depth) - 1
        return Raster(w, h, [Plane(w, h, depth, False, [hi if (x + y + (c == 1)) & 1 else 0
                                                        for y in range(h) for x in range(w)])
                             for c in range(3)], name)
    m = re.fullmatch(r"check(\d+)", name)
    if m:
        # The two ends of the range, alternating: the largest high-pass
        # coefficients a depth can produce, which is what finds a bit-plane
        # budget that is one short.
        depth = int(m.group(1))
        hi = (1 << depth) - 1
        return Raster(w, h, [Plane(w, h, depth, False, [hi if (x + y) & 1 else 0 for y in range(h) for x in range(w)])], name)
    m = re.fullmatch(r"(photo|noise|ends|ramp|flat)(rgb)?(\d+)", name)
    if m:
        depth = int(m.group(3))
        return Raster(w, h, [Plane(w, h, depth, False, gen_set_plane(m.group(1), w, h, depth, c))
                             for c in range(3 if m.group(2) else 1)], name)
    if name == "pal":
        return Raster(w, h, [Plane(w, h, 8, False, gen_plane(w, h, 8, False, 3))], name)
    m = re.fullmatch(r"(s?)(gray|ya|rgb|rgba|n(\d+)x)(\d+)", name)
    if not m:
        raise Broken(f"unknown fixture {spec!r}")
    signed, depth = m.group(1) == "s", int(m.group(4))
    n = {"gray": 1, "ya": 2, "rgb": 3, "rgba": 4}.get(m.group(2)) or int(m.group(3))
    comps = [Plane(w, h, depth, signed, gen_plane(w, h, depth, signed, 1 + c)) for c in range(n)]
    for p in comps:
        lo, hi = p.range()
        if w * h >= 4 and (min(p.data) != lo or max(p.data) != hi):
            raise Broken(f"fixture {spec} does not reach both ends of its range")
    return Raster(w, h, comps, name)


def pack_samples(data, nbytes, signed, little):
    fmt = {1: "b" if signed else "B", 2: "h" if signed else "H", 4: "i" if signed else "I"}[nbytes]
    return struct.pack(("<" if little else ">") + str(len(data)) + fmt, *data)


def pack_wide(data, nbytes, signed):
    """Little-endian samples of one to four bytes; three is what a 24-bit raw file uses."""
    if nbytes != 3:
        return pack_samples(data, nbytes, signed, True)
    return b"".join((v & 0xFFFFFF).to_bytes(3, "little") for v in data)


def unpack_wide(raw, count, nbytes, signed):
    if nbytes != 3:
        return unpack_samples(raw, count, nbytes, signed, True)
    out = [int.from_bytes(raw[3 * i:3 * i + 3], "little") for i in range(count)]
    return [v - (1 << 24) if signed and v & 0x800000 else v for v in out]


def unpack_samples(raw, count, nbytes, signed, little):
    fmt = {1: "b" if signed else "B", 2: "h" if signed else "H", 4: "i" if signed else "I"}[nbytes]
    return list(struct.unpack(("<" if little else ">") + str(count) + fmt, raw[:count * nbytes]))


def write_pnm(path, r):
    """P5 or P6. One or three components of one depth, unsigned, on one grid."""
    n, p0 = len(r.comps), r.comps[0]
    maxval = (1 << p0.depth) - 1
    if n == 1:
        inter = p0.data
    else:
        inter = [v for px in zip(*(c.data for c in r.comps)) for v in px]
    body = pack_samples(inter, 1 if maxval < 256 else 2, False, False)
    with open(path, "wb") as fh:
        fh.write(b"P%d\n%d %d\n%d\n" % (5 if n == 1 else 6, r.w, r.h, maxval) + body)


def write_pam(path, r):
    """P7, which is the one raster opj_compress takes an alpha channel from."""
    n, p0 = len(r.comps), r.comps[0]
    maxval = (1 << p0.depth) - 1
    tupl = {1: b"GRAYSCALE", 2: b"GRAYSCALE_ALPHA", 3: b"RGB", 4: b"RGB_ALPHA"}[n]
    inter = [v for px in zip(*(c.data for c in r.comps)) for v in px]
    head = b"P7\nWIDTH %d\nHEIGHT %d\nDEPTH %d\nMAXVAL %d\nTUPLTYPE %s\nENDHDR\n" % (r.w, r.h, n, maxval, tupl)
    with open(path, "wb") as fh:
        fh.write(head + pack_samples(inter, 1 if maxval < 256 else 2, False, False))


def write_raw(path, r):
    """Planar, little-endian, each component at its own size and in one byte a
    sample or two as its own depth needs. Measured, not assumed: ojph_compress
    reads a .yuv of mixed depths this way, and ojph_expand writes one with two
    bytes for every sample if any component needs them (see ojph_decode)."""
    with open(path, "wb") as fh:
        for p in r.comps:
            fh.write(pack_wide(p.data, (p.depth + 7) // 8, p.signed))


def write_pfm(path, r):
    """Pf or PF, little-endian, rows bottom to top, samples as their bit patterns."""
    n = len(r.comps)
    out = [b"PF\n" if n == 3 else b"Pf\n", b"%d %d\n-1.0\n" % (r.w, r.h)]
    for row in range(r.h - 1, -1, -1):
        for x in range(r.w):
            for c in r.comps:
                out.append(struct.pack("<I", c.data[row * r.w + x] & 0xFFFFFFFF))
    with open(path, "wb") as fh:
        fh.write(b"".join(out))


def read_pfm(path):
    with open(path, "rb") as fh:
        d = fh.read()
    tok, i = [], 0
    while len(tok) < 4:
        while d[i:i + 1] in b" \n\t\r":
            i += 1
        s = i
        while d[i:i + 1] not in b" \n\t\r":
            i += 1
        tok.append(d[s:i])
    n = 3 if tok[0] == b"PF" else 1
    w, h = int(tok[1]), int(tok[2])
    little = float(tok[3]) < 0
    vals = struct.unpack(("<" if little else ">") + str(w * h * n) + "I", d[i + 1:i + 1 + 4 * w * h * n])
    comps = [[0] * (w * h) for _ in range(n)]
    for row in range(h):
        y = h - 1 - row
        for x in range(w):
            for c in range(n):
                comps[c][y * w + x] = vals[(row * w + x) * n + c]
    return [Plane(w, h, 32, True, c) for c in comps]


def read_pgx(path):
    """One component as opj_decompress writes it: 'PG ML|LM [+|-] depth w h', then samples."""
    with open(path, "rb") as fh:
        raw = fh.read()
    nl = raw.index(b"\n")
    f = raw[:nl].decode().split()
    if len(f) == 6 and f[2] in "+-":
        f = f[:2] + [f[2] + f[3]] + f[4:]
    if len(f) != 5 or f[0] != "PG" or f[1] not in ("ML", "LM"):
        raise ValueError(f"{path}: unrecognized PGX header {raw[:nl]!r}")
    signed = f[2].startswith("-")
    depth, w, h = int(f[2].lstrip("+-")), int(f[3]), int(f[4])
    size = 1 if depth <= 8 else 2 if depth <= 16 else 4
    body = raw[nl + 1:]
    if len(body) < w * h * size:
        raise ValueError(f"{path}: {len(body)} bytes of samples, want {w * h * size}")
    return Plane(w, h, depth, signed, unpack_samples(body, w * h, size, signed, f[1] == "LM"))


def read_i32(path, count):
    with open(path, "rb") as fh:
        raw = fh.read()
    if len(raw) != 4 * count:
        raise ValueError(f"{path}: {len(raw) // 4} samples, want {count}")
    return list(struct.unpack("<%di" % count, raw))


def write_i32(path, data):
    with open(path, "wb") as fh:
        fh.write(struct.pack("<%di" % len(data), *[((v + 0x80000000) & 0xFFFFFFFF) - 0x80000000 for v in data]))


# --------------------------------------------------------------------------
# What a file holds, read from its bytes
# --------------------------------------------------------------------------
#
# A probe says what its fixture has to contain ("expect tiles>1 n.POC>=1"), and
# that is checked against the file, not against the flags that were meant to
# produce it. opj_compress accepts -ROI and writes a file in which nothing is
# shifted; a check that trusted the flag would have graded region-of-interest
# decoding on a file with no region of interest in it.

MARKERS = {0xFF4F: "SOC", 0xFF90: "SOT", 0xFF93: "SOD", 0xFFD9: "EOC", 0xFF50: "CAP", 0xFF51: "SIZ",
           0xFF52: "COD", 0xFF53: "COC", 0xFF55: "TLM", 0xFF57: "PLM", 0xFF58: "PLT", 0xFF59: "CPF",
           0xFF5C: "QCD", 0xFF5D: "QCC", 0xFF5E: "RGN", 0xFF5F: "POC", 0xFF60: "PPM", 0xFF61: "PPT",
           0xFF63: "CRG", 0xFF64: "COM", 0xFF74: "MCT", 0xFF75: "MCC", 0xFF76: "NLT", 0xFF77: "MCO",
           0xFF78: "CBD", 0xFF79: "ATK", 0xFF72: "DFS", 0xFF73: "ADS", 0xFF70: "DCO", 0xFF71: "VMS",
           0xFF7A: "CDT", 0xFF7B: "MRC", 0xFF7C: "MIC", 0xFF5A: "QPD", 0xFF5B: "QPC",
           0xFF91: "SOP", 0xFF92: "EPH"}
SUPERBOXES = {b"jp2h", b"res ", b"uinf", b"jpch", b"jplh", b"cgrp", b"ftbl", b"asoc"}


def walk_boxes(data, start, end, prefix, out):
    i = start
    while i + 8 <= end:
        length, typ = struct.unpack(">I4s", data[i:i + 8])
        head = 8
        if length == 1:
            length = struct.unpack(">Q", data[i + 8:i + 16])[0]
            head = 16
        elif length == 0:
            length = end - i
        if length < head or i + length > end:
            break
        name = prefix + typ.decode("latin-1")
        out.append((name, i + head, i + length, head))
        if typ in SUPERBOXES:
            walk_boxes(data, i + head, i + length, name + "/", out)
        i += length


class Segment:
    __slots__ = ("name", "code", "start", "end", "body")

    def __init__(self, name, code, start, end, body):
        self.name, self.code, self.start, self.end, self.body = name, code, start, end, body


class Codestream:
    """The marker segments of a codestream, as far as they can be walked without decoding."""

    def __init__(self, data):
        self.data = data
        self.main = []          # Segment, in order, SOC to the first SOT
        self.tileparts = []     # dicts: isot, psot, tpsot, tnsot, start, end, header [Segment], sod
        self.eoc = False
        self._walk()

    def _segments(self, i, stop):
        """Marker segments from i until a marker in stop; returns (segments, position of that marker)."""
        d, segs = self.data, []
        while i + 2 <= len(d):
            code = struct.unpack(">H", d[i:i + 2])[0]
            if code in stop or code >> 8 != 0xFF:
                break
            name = MARKERS.get(code, "0x%04X" % code)
            if code == 0xFF4F or 0xFF30 <= code <= 0xFF3F:
                segs.append(Segment(name, code, i, i + 2, b""))
                i += 2
                continue
            if i + 4 > len(d):
                break
            length = struct.unpack(">H", d[i + 2:i + 4])[0]
            segs.append(Segment(name, code, i, i + 2 + length, d[i + 4:i + 2 + length]))
            i += 2 + length
        return segs, i

    def _walk(self):
        d = self.data
        self.main, i = self._segments(0, {0xFF90, 0xFFD9})
        while i + 12 <= len(d) and d[i:i + 2] == b"\xff\x90":
            isot, psot, tpsot, tnsot = struct.unpack(">HIBB", d[i + 4:i + 12])
            header, j = self._segments(i + 12, {0xFF93})
            end = i + psot if psot else len(d) - (2 if d[-2:] == b"\xff\xd9" else 0)
            self.tileparts.append({"isot": isot, "psot": psot, "tpsot": tpsot, "tnsot": tnsot,
                                   "start": i, "end": end, "header": header, "sod": j})
            i = end
        self.eoc = d[i:i + 2] == b"\xff\xd9"

    def segment(self, name):
        for s in self.main:
            if s.name == name:
                return s
        return None


def printable(raw):
    return "".join(chr(b) if 32 <= b < 127 else "?" for b in raw).strip()


def facts_of(data):
    """A flat dictionary of what the file declares, for 'expect' and for --facts."""
    f, cs = {}, data
    if data[4:8] == b"jP  ":
        boxes = []
        walk_boxes(data, 0, len(data), "", boxes)
        f["container"] = "jp2"
        names = [b[0] for b in boxes]
        f["boxes"] = ",".join(names)
        for n in set(names):
            f["box." + n.split("/")[-1].strip()] = names.count(n)
        for name, s, e, _ in boxes:
            body = data[s:e]
            leaf = name.split("/")[-1]
            if leaf == "jp2c" and cs is data:
                cs = body
            elif leaf == "ftyp":
                f["ftyp.brand"] = printable(body[0:4])
                f["ftyp.compat"] = ",".join(printable(body[i:i + 4]) for i in range(8, len(body), 4))
            elif leaf == "ihdr":
                f["ihdr.h"], f["ihdr.w"], f["ihdr.nc"], f["ihdr.bpc"], f["ihdr.c"], f["ihdr.unkc"], f["ihdr.ipr"] = \
                    struct.unpack(">IIHBBBB", body[:14])
            elif leaf == "colr" and "colr.meth" not in f:
                f["colr.meth"], f["colr.prec"], f["colr.approx"] = body[0], body[1], body[2]
                if body[0] == 1:
                    f["colr.enumcs"] = struct.unpack(">I", body[3:7])[0]
                else:
                    f["colr.icc"] = len(body) - 3
            elif leaf == "bpcc":
                f["bpcc"] = ",".join(str(b) for b in body)
            elif leaf == "pclr":
                f["pclr.entries"], f["pclr.columns"] = struct.unpack(">HB", body[:3])
            elif leaf == "cdef":
                n = struct.unpack(">H", body[:2])[0]
                f["cdef"] = ",".join("%d:%d:%d" % struct.unpack(">HHH", body[2 + 6 * i:8 + 6 * i]) for i in range(n))
            elif leaf == "cmap":
                f["cmap"] = ",".join("%d:%d:%d" % struct.unpack(">HBB", body[4 * i:4 * i + 4]) for i in range(len(body) // 4))
    else:
        f["container"] = "j2k"
    c = Codestream(cs)
    f["_cs"] = c
    names = [s.name for s in c.main]
    f["main"] = ",".join(names)
    tph = [s.name for tp in c.tileparts for s in tp["header"]]
    for n in set(names):
        f["main." + n] = names.count(n)
    for n in set(tph):
        f["tph." + n] = tph.count(n)
    for n in set(names + tph):
        f["n." + n] = names.count(n) + tph.count(n)
    f["tileparts"] = len(c.tileparts)
    f["tiles.present"] = len({tp["isot"] for tp in c.tileparts})
    f["eoc"] = int(c.eoc)
    # SOP and EPH sit in the packet data. Bit stuffing keeps both byte pairs
    # out of packet headers and out of code-block data, so counting them is
    # counting markers.
    sop = eph = 0
    for tp in c.tileparts:
        body = cs[tp["sod"] + 2:tp["end"]]
        sop += body.count(b"\xff\x91\x00\x04")
        eph += body.count(b"\xff\x92")
    f["n.SOP"], f["n.EPH"] = sop, eph
    # What the PLT lengths of a tile-part add up to, against the packet data
    # it holds, and how many of the places they lead to are not the first
    # byte of an SOP segment. A list of lengths is how a reader finds a packet
    # without reading the ones before it (A.7), so it has to add up to where
    # the packets are: both numbers are zero in a file that has an SOP in
    # front of every packet and counts it. A writer that leaves the segment
    # out of each length is six bytes short for every packet.
    short = offsop = 0
    for tp in c.tileparts:
        lens = []
        for s in sorted((s for s in tp["header"] if s.name == "PLT"), key=lambda s: s.body[0]):
            v = 0
            for b in s.body[1:]:
                v = (v << 7) | (b & 0x7F)
                if not b & 0x80:
                    lens.append(v)
                    v = 0
        if not lens:
            continue
        body = cs[tp["sod"] + 2:tp["end"]]
        short += len(body) - sum(lens)
        pos = 0
        for n in lens:
            if body[pos:pos + 4] != b"\xff\x91\x00\x04":
                offsop += 1
            pos += n
    f["plt.short"], f["plt.offsop"] = short, offsop
    siz = c.segment("SIZ")
    if siz and len(siz.body) >= 36:
        b = siz.body
        (f["siz.rsiz"], x1, y1, x0, y0, tw, th, tx0, ty0, nc) = struct.unpack(">HIIIIIIIIH", b[:36])
        f.update({"siz.x1": x1, "siz.y1": y1, "siz.x0": x0, "siz.y0": y0, "siz.tw": tw, "siz.th": th,
                  "siz.tx0": tx0, "siz.ty0": ty0, "siz.ncomp": nc, "siz.w": x1 - x0, "siz.h": y1 - y0})
        comps = [struct.unpack(">BBB", b[36 + 3 * k:39 + 3 * k]) for k in range(min(nc, (len(b) - 36) // 3))]
        f["_comps"] = [((s & 0x7F) + 1, bool(s & 0x80), dx, dy) for s, dx, dy in comps]
        f["siz.depths"] = ",".join(str(d) for d, _, _, _ in f["_comps"][:8])
        f["siz.signs"] = ",".join("s" if s else "u" for _, s, _, _ in f["_comps"][:8])
        f["siz.sub"] = ",".join("%dx%d" % (dx, dy) for _, _, dx, dy in f["_comps"][:8])
        f["siz.depth"] = f["_comps"][0][0] if comps else 0
        f["siz.signed"] = int(f["_comps"][0][1]) if comps else 0
        if tw and th:
            f["tiles"] = ceildiv(x1 - tx0, tw) * ceildiv(y1 - ty0, th)
    cod = c.segment("COD")
    if cod and len(cod.body) >= 10:
        b = cod.body
        f["cod.scod"], f["cod.prog"], f["cod.layers"], f["cod.mct"], f["cod.levels"] = struct.unpack(">BBHBB", b[:6])
        f["cod.cbw"], f["cod.cbh"], f["cod.sty"], f["cod.xform"] = 1 << (b[6] + 2), 1 << (b[7] + 2), b[8], b[9]
        f["cod.precincts"] = ",".join("%dx%d" % (p & 15, p >> 4) for p in b[10:])
    qcd = c.segment("QCD")
    if qcd and qcd.body:
        f["qcd.style"], f["qcd.guard"] = qcd.body[0] & 0x1F, qcd.body[0] >> 5
    cap = c.segment("CAP")
    if cap and len(cap.body) >= 4:
        f["cap.pcap"] = struct.unpack(">I", cap.body[:4])[0]
        if len(cap.body) >= 6:
            f["cap.ccap15"] = struct.unpack(">H", cap.body[4:6])[0]
    tlm = c.segment("TLM")
    if tlm and len(tlm.body) >= 2:
        f["tlm.st"], f["tlm.sp"] = (tlm.body[1] >> 4) & 3, (tlm.body[1] >> 6) & 1
    com = c.segment("COM")
    if com and len(com.body) >= 2:
        f["com.rcom"] = struct.unpack(">H", com.body[:2])[0]
        f["com.text"] = printable(com.body[2:])
    return f


def to_number(text):
    try:
        return int(text, 0)
    except (TypeError, ValueError):
        return None


def check_expect(preds, facts, what):
    """Each predicate is key=value, key!=value, key>=n, key>n, key<=n or key<n. A missing key is 0."""
    for pred in preds:
        m = re.fullmatch(r"([\w./ ]+?)(>=|<=|!=|=|>|<)(.*)", pred)
        if not m:
            raise Broken(f"cannot read the expectation {pred!r}")
        key, op, want = m.groups()
        have = facts.get(key, 0)
        a, b = to_number(str(have)), to_number(want)
        if a is None or b is None:
            a, b = str(have), want
            if op not in ("=", "!="):
                raise Broken(f"expectation {pred!r} compares text with {op}")
        ok = {"=": a == b, "!=": a != b, ">=": a >= b, "<=": a <= b, ">": a > b, "<": a < b}[op]
        if not ok:
            raise Unreached(f"{what} does not reach the feature: expected {pred}, the file has {key}={have}")


# --------------------------------------------------------------------------
# The tools
# --------------------------------------------------------------------------

ORACLES = ("opj_compress", "opj_decompress", "opj_dump", "ojph_compress", "ojph_expand")


class Tools:
    def __init__(self, work):
        self.work = work
        self.path = {name: shutil.which(name) for name in ORACLES}
        self.probe = None
        self.conf = None
        for cand in (os.environ.get("J2K_CONFORMANCE_DIR"), os.path.join(REPO, "reference", "openjpeg-data")):
            if cand and os.path.exists(os.path.join(cand, "input", "conformance", "p0_01.j2k")):
                self.conf = cand
                break

    def need(self, *names):
        for n in names:
            if not self.path.get(n):
                raise Missing(f"{n} is not installed")

    def build_probe(self):
        out = os.path.join(self.work, "capprobe")
        p = subprocess.run(["go", "build", "-o", out, "./scripts/capprobe"], cwd=REPO, capture_output=True, text=True)
        if p.returncode != 0:
            sys.exit("capabilities: could not build scripts/capprobe:\n" + p.stderr)
        self.probe = out


def built_record(binary, name):
    """What scripts/build-oracles.sh says it built, if this tool came from it.

    The script leaves PREFIX/oracle-versions beside PREFIX/bin: a line for
    each oracle, "openjph 0.33.0 <commit>". Its build is static and its
    openjph.pc is where pkg-config does not look, so for OpenJPH this record
    is the only statement of the release there is."""
    for path in (binary, os.path.realpath(binary)):
        record = os.path.join(os.path.dirname(os.path.dirname(path)), "oracle-versions")
        if not os.path.exists(record):
            continue
        with open(record) as fh:
            for line in fh:
                f = line.split()
                if len(f) >= 2 and f[0].lower() == name:
                    return f[1].lstrip("v")
    return None


def openjph_version(binary):
    """OpenJPH's release, which its tools do not print.

    First the record scripts/build-oracles.sh leaves beside what it builds.
    For a packaged install, the Version line of the openjph.pc beside the
    tool (PREFIX/lib/pkgconfig/openjph.pc for PREFIX/bin/ojph_compress), then
    the name of the shared library the tool is linked against, then
    pkg-config, which may answer for another installation. "unknown" if none
    of them says."""
    built = built_record(binary, "openjph")
    if built:
        return built
    prefix = os.path.dirname(os.path.dirname(os.path.realpath(binary)))
    for sub in ("lib", "lib64", os.path.join("lib", "x86_64-linux-gnu"), os.path.join("lib", "aarch64-linux-gnu")):
        pc = os.path.join(prefix, sub, "pkgconfig", "openjph.pc")
        if os.path.exists(pc):
            with open(pc) as fh:
                m = re.search(r"^Version:\s*(\S+)", fh.read(), re.M)
            if m:
                return m.group(1)
    for cmd in (["otool", "-L", binary], ["ldd", binary]):
        try:
            text = subprocess.run(cmd, capture_output=True, text=True).stdout
        except OSError:
            continue
        for line in text.split("\n"):
            if "openjph" not in line:
                continue
            m = re.search(r"current version (\d+(?:\.\d+)+)", line)
            if m:
                return m.group(1)
            m = re.search(r"=>\s*(\S+)", line)
            name = os.path.basename(os.path.realpath(m.group(1))) if m else line
            m = re.search(r"(\d+\.\d+(?:\.\d+)*)", name.split("openjph", 1)[-1])
            if m:
                return m.group(1)
    try:
        out = subprocess.run(["pkg-config", "--modversion", "openjph"], capture_output=True, text=True).stdout.strip()
        if out:
            return out
    except OSError:
        pass
    return "unknown"


def oracle_versions(tools):
    """{'OpenJPEG': '2.5.4', 'OpenJPH': '0.33.0'} for the oracles installed here."""
    out = {}
    if tools.path["opj_compress"]:
        m = re.search(r"openjp2 library v([\w.]+?)\.?\s", run(["opj_compress", "-h"])[1] + " ")
        out["OpenJPEG"] = m.group(1) if m else "unknown"
    if tools.path["ojph_compress"]:
        out["OpenJPH"] = openjph_version(tools.path["ojph_compress"])
    return out


def same_version(a, b):
    """0.33 and 0.33.0 are one version; so are two spellings with trailing zeros."""
    def norm(v):
        parts = v.split(".")
        while len(parts) > 1 and parts[-1] == "0":
            parts.pop()
        return parts
    return norm(a) == norm(b)


def pinned_oracles():
    """The oracle releases the grades are recorded with: what
    scripts/build-oracles.sh --versions prints, "openjpeg 2.5.4" and
    "openjph 0.33.0", a line each. That script is the one place they are
    written down, and it is what CI builds its oracles with."""
    names = {"openjpeg": "OpenJPEG", "openjph": "OpenJPH"}
    script = os.path.join(REPO, "scripts", "build-oracles.sh")
    text = subprocess.run(["bash", script, "--versions"], capture_output=True, text=True, cwd=REPO).stdout
    out = {}
    for line in text.split("\n"):
        f = line.split()
        if len(f) >= 2 and f[0].lower() in names:
            out[names[f[0].lower()]] = f[1].lstrip("v")
    return out


def probe_oracles(text, side):
    """Which oracles a probe's measurement goes through."""
    head = text.split()[0] if text.split() else ""
    if side == "read":
        if head in ("opj", "file", "fixture"):
            return {"OpenJPEG"}
        if head == "ojph":
            return {"OpenJPH", "OpenJPEG"} if re.search(" derive | over |ref opj", text) else {"OpenJPH"}
        return set()
    m = re.search(r" ; via (\w+)", text)
    via = m.group(1) if m else "opj"
    return {"opj": {"OpenJPEG"}, "ojph": {"OpenJPH"}, "both": {"OpenJPEG", "OpenJPH"}}.get(via, set())


def run(cmd):
    """Run a tool. Returns (exit status, its output on both streams)."""
    try:
        p = subprocess.run(cmd, capture_output=True, timeout=TOOL_TIMEOUT)
    except subprocess.TimeoutExpired:
        return 124, f"did not finish in {TOOL_TIMEOUT} s"
    return p.returncode, (p.stdout + p.stderr).decode("utf-8", "replace")


def first_line(text, pattern=None):
    """The line of a tool's output worth quoting: the first error, or the first line."""
    lines = [" ".join(ln.split()) for ln in text.split("\n") if ln.strip()]
    for ln in lines:
        if re.search(pattern or r"error|cannot|fail|invalid|unsupported", ln, re.I):
            return ln
    return lines[0] if lines else "no output"


def capprobe(tools, *args):
    """Call the Go half. A refusal comes back as data; so does a crash or a hang."""
    try:
        p = subprocess.run([tools.probe, *args], capture_output=True, text=True, timeout=TOOL_TIMEOUT, cwd=REPO)
    except subprocess.TimeoutExpired:
        return {"ok": False, "crash": True, "error": f"did not finish in {TOOL_TIMEOUT} s"}
    out = p.stdout.strip().split("\n")[-1] if p.stdout.strip() else ""
    try:
        res = json.loads(out)
    except ValueError:
        err = [ln for ln in p.stderr.split("\n") if ln.strip()]
        return {"ok": False, "crash": True, "error": (err[0] if err else f"exit status {p.returncode}")[:160]}
    if res.get("panic"):
        res["crash"] = True
        res["error"] = "panic: " + res.get("error", "")
    return res


# --------------------------------------------------------------------------
# Probes
# --------------------------------------------------------------------------
#
# A probe is the text in a record's read-probe or write-probe field:
#
#   opj gray8 -M 1 ; expect cod.sty=0x01
#   ojph rgb8 -reversible false -qstep 0.01 ; lossy
#   opj gray8 -t 16,16 -n 3 ; decode reduce=1 ; expect tiles>1
#   opj gray8 -SOP -EPH ; derive ppt ; expect tph.PPT>=1
#   conf p0_05.j2k
#   file a6_mono_colr.j2c
#   go gray8 Lossless=true *EnableSOP=true ; via opj ; expect n.SOP>=1
#
# The first part says who writes the file. "opj" and "ojph" are the two
# encoders, followed by a fixture (see make_fixture) and the encoder's own
# options. "conf" names class 1 codestreams of the ISO/IEC 15444-4 suite, held
# to the standard's reference images and limits; "file" names any other file
# of that suite, held to OpenJPEG's decode of it (reduced where the probe
# reduces, and with no layer limit or decode area); "fixture" names a file
# committed under testdata and the source raster it was made from, for what
# an oracle writes only in some builds. "go" is this library
# writing: an image kind (see GO_KINDS) and Options fields by name, where a
# leading "*" marks the fields under test, so that the same encode without
# them shows whether they do anything.
#
# The parts after " ; " are:
#
#   expect K=V ...   what the file must hold (see facts_of). On an oracle's
#                    file a miss means the probe does not test what it claims;
#                    on this library's file it means the file is wrong
#   decode K=V ...   how this library is asked to read: api=planes (the
#                    default), image, int16, progressive, meta or index;
#                    reduce=N, layers=N, area=x0,y0,x1,y1; openjpeg=1 sets
#                    Config.MatchOpenJPEG. The oracle is given the same
#                    request, openjpeg=1 aside, which is for it alone. An
#                    area is counted from the image's corner, as
#                    Config.DecodeArea takes it; opj_decompress -d takes it on
#                    the reference grid, so it is given the area moved by the
#                    image's offset (see area_of)
#   meta K=V ...     with api=meta, what DecodeMetadata has to report
#   derive NAME ...  rewrite the oracle's file (see DERIVE); OpenJPEG must
#                    still decode the result to the same samples
#   over A | B ...   measure a set of files and not one (see measure_set): the
#                    options before it, followed by each of these lists in
#                    turn ("-" is none), on each fixture of a comma list and at
#                    each depth: "opj photo,noise:15,16@96x72 -I ; over - | -r 4"
#                    is eight files
#   held source      over a set: hold this library to the source, no further
#                    from it than the oracle is, and not to the oracle's decode;
#                    with "tol N", to within N of it, for files no rate cuts
#   lossy            the coding is not reversible end to end: the control is a
#                    sanity bound, not equality, and 9/7 is held to one count
#   tol N            the bound, if not the default
#   ref opj          hold an OpenJPH file to OpenJPEG's decode of it
#   names REGEX      what an error has to say to count as naming the feature
#   out jp2          have opj_compress write a JP2 file
#   out converted    the oracle's decode of a derived JP2 file is meant to
#                    differ from the codestream's: it applies a palette, a
#                    channel definition or a colorspace. On a read probe of
#                    a codestream: OpenJPEG's image of it, which it converts
#                    from YCbCr where the second of three components is
#                    subsampled, and not its components. On a write probe:
#                    OpenJPEG converts the file's colorspace on the way out,
#                    so its decode is held to its decode of a file of its own
#                    that names the same one (see measure_converted)
#   via opj|ojph|both|none   which oracle reads what this library wrote
#   baseline K=V ... options the unstarred comparison encode uses instead

def parse_probe(text):
    segs = [s.strip() for s in text.split(" ; ")]
    head = segs[0].split()
    if not head:
        raise Broken("empty probe")
    p = {"text": text, "kind": head[0], "args": head[1:], "expect": [], "decode": {}, "derive": [],
         "lossy": False, "tol": None, "names": None, "out": None, "via": None, "baseline": [],
         "ref": None, "meta": [], "over": [], "held": None}
    for seg in segs[1:]:
        word, _, rest = seg.partition(" ")
        rest = rest.strip()
        if word == "expect":
            p["expect"] += rest.split()
        elif word == "decode":
            for kv in rest.split():
                k, _, v = kv.partition("=")
                p["decode"][k] = v
        elif word == "derive":
            p["derive"].append(rest.split())
        elif word == "over":
            p["over"] = [[] if v.strip() == "-" else v.split() for v in rest.split(" | ")]
        elif word == "held":
            if rest != "source":
                raise Broken(f"a set is held to the source or to the oracle, not to {rest!r}")
            p["held"] = rest
        elif word == "lossy":
            p["lossy"] = True
        elif word == "tol":
            p["tol"] = int(rest)
        elif word == "names":
            p["names"] = rest
        elif word == "out":
            p["out"] = rest
        elif word == "via":
            p["via"] = rest
        elif word == "baseline":
            p["baseline"] = rest.split()
        elif word == "ref":
            p["ref"] = rest
        elif word == "meta":
            p["meta"] += rest.split()
        else:
            raise Broken(f"probe part {seg!r} is not understood")
    return p


def comp_geometry(facts, reduce=0):
    """Each component's own width and height, as SIZ and a reduction give them (B.2, B.5)."""
    out = []
    x0, y0, x1, y1 = facts["siz.x0"], facts["siz.y0"], facts["siz.x1"], facts["siz.y1"]
    for depth, signed, dx, dy in facts["_comps"]:
        cx0, cy0, cx1, cy1 = ceildiv(x0, dx), ceildiv(y0, dy), ceildiv(x1, dx), ceildiv(y1, dy)
        if reduce:
            cx0, cy0, cx1, cy1 = (ceildiv(v, 1 << reduce) for v in (cx0, cy0, cx1, cy1))
        out.append((cx1 - cx0, cy1 - cy0, depth, signed, dx, dy))
    return out


def oracle_input(tools, kind, raster, stem):
    """Write the fixture in a form the oracle's encoder reads. Returns (path, extra flags)."""
    comps = raster.comps
    uniform = len({(p.depth, p.signed) for p in comps}) == 1
    flat = all((p.dx, p.dy) == (1, 1) for p in comps)
    unsigned = not any(p.signed for p in comps)
    if kind == "opj":
        if raster.isfloat:
            raise Gap("opj_compress has no floating-point input")
        # A PNM of fewer than 8 bits is read by opj_compress as 8-bit, so
        # shallow samples go in raw, where the depth is stated.
        if unsigned and flat and uniform and len(comps) in (1, 3) and 8 <= comps[0].depth <= 16:
            path = stem + (".pgm" if len(comps) == 1 else ".ppm")
            write_pnm(path, raster)
            return path, []
        if unsigned and flat and uniform and len(comps) in (2, 4) and 8 <= comps[0].depth <= 16:
            path = stem + ".pam"
            write_pam(path, raster)
            return path, []
        if not uniform:
            raise Gap("opj_compress reads components of one depth and sign only")
        if comps[0].signed and comps[0].depth <= 8:
            # convert.c takes such a sample as (char)value, in its raw reader
            # and its PGX reader alike. Plain char is unsigned on Linux arm64,
            # so the tool encodes other samples there than here and fails its
            # own round trip. A probe that passed on this machine and not on
            # that one is worse than no probe: use "derive signed".
            raise Broken("opj_compress reads a signed sample of 8 bits or fewer through plain char, which is "
                         "unsigned on Linux arm64; make the fixture with 'derive signed' instead")
        if comps[0].depth > 16:
            raise Gap("opj_compress reads raw samples of at most 16 bits")
        path = stem + ".rawl"
        write_raw(path, raster)
        spec = "%d,%d,%d,%d,%s" % (raster.w, raster.h, len(comps), comps[0].depth, "s" if comps[0].signed else "u")
        if not flat:
            spec += "@" + ":".join("%dx%d" % (p.dx, p.dy) for p in comps)
        return path, ["-F", spec]
    if raster.isfloat:
        path = stem + ".pfm"
        write_pfm(path, raster)
        return path, []
    if unsigned and flat and uniform and len(comps) in (1, 3) and comps[0].depth <= 16:
        path = stem + (".pgm" if len(comps) == 1 else ".ppm")
        write_pnm(path, raster)
        return path, []
    # ojph_compress reads one signed component from .raw, and several unsigned
    # ones, each on its own grid and at its own depth, from .yuv.
    if len(comps) == 1:
        path = stem + ".raw"
    elif unsigned:
        path = stem + ".yuv"
    else:
        raise Gap("ojph_compress reads signed samples for a single component only")
    write_raw(path, raster)
    return path, ["-dims", "{%d,%d}" % (raster.w, raster.h), "-num_comps", str(len(comps)),
                  "-signed", ",".join("true" if p.signed else "false" for p in comps),
                  "-bit_depth", ",".join(str(p.depth) for p in comps),
                  "-downsamp", ",".join("{%d,%d}" % (p.dx, p.dy) for p in comps)]


# Files an oracle's option can point at, written on demand: "-m @mct3" becomes
# "-m <path>". The array-based transform is OpenJPEG's own example: an integer
# matrix that is its own kind of color transform, and three DC offsets.
AUX = {"mct3": "1,0,0,0,1,0,0,0,1,0,0,0\n"}


def oracle_encode(tools, probe, stem):
    """Have the oracle write the probe's file. Returns (path, the source raster)."""
    kind = probe["kind"]
    raster = make_fixture(probe["args"][0])
    flags = []
    for a in probe["args"][1:]:
        if a.startswith("@"):
            if a[1:] not in AUX:
                raise Broken(f"no auxiliary file called {a[1:]!r}")
            with open(f"{stem}.{a[1:]}", "w") as fh:
                fh.write(AUX[a[1:]])
            a = f"{stem}.{a[1:]}"
        flags.append(a)
    tools.need("opj_compress" if kind == "opj" else "ojph_compress")
    src, extra = oracle_input(tools, kind, raster, stem + ".src")
    if kind == "opj":
        out = stem + (".jp2" if probe["out"] == "jp2" else ".j2k")
        cmd = ["opj_compress", "-i", src, "-o", out] + extra + flags
    else:
        out = stem + ".j2c"
        cmd = ["ojph_compress", "-i", src, "-o", out] + extra + flags
    rc, text = run(cmd)
    if rc != 0 or not os.path.exists(out) or os.path.getsize(out) == 0:
        raise Gap(f"{cmd[0]} would not write the fixture ({' '.join(flags) or 'defaults'}): {first_line(text)}")
    return out, raster


class Refused(Exception):
    """An oracle would not read a file."""


def opj_decode(tools, path, stem, extra=(), facts=None):
    """opj_decompress to PGX: one file per component, at its own size, depth and sign.

    A codestream of three components whose second is subsampled is taken by
    opj_decompress for YCbCr and converted to RGB on the way out, which is a
    statement about its command-line tool and not about the codec; compared
    with that, a component decoded exactly reads as wrong. Asking for one
    component at a time (-c) leaves nothing to convert."""
    tools.need("opj_decompress")
    geometry = (facts or {}).get("_comps") or []
    if (facts or {}).get("container") == "j2k" and len(geometry) == 3 and geometry[1][2] != 1:
        if facts.get("cod.mct"):
            raise Gap("opj_decompress converts this file as YCbCr, and its components cannot be had one at a "
                      "time because a component transform joins them; write it with -mct 0")
        planes, text = [], ""
        for c in range(3):
            got, text = opj_decode(tools, path, f"{stem}.c{c}", [*extra, "-c", str(c)])
            planes += got[:1]
        return planes, text
    for old in glob.glob(stem + "*.pgx"):
        os.remove(old)
    rc, text = run(["opj_decompress", "-i", path, "-o", stem + ".pgx", *extra])
    planes, k = [], 0
    while os.path.exists(f"{stem}_{k}.pgx"):
        planes.append(read_pgx(f"{stem}_{k}.pgx"))
        k += 1
    if not planes and os.path.exists(stem + ".pgx"):
        planes = [read_pgx(stem + ".pgx")]
    if rc != 0 or not planes:
        raise Refused(first_line(text))
    return planes, text


def ojph_decode(tools, path, stem, facts, reduce=0):
    """ojph_expand, to whichever raster it will write these components to.

    It writes floats to PFM, one component of any sign to .raw, three unsigned
    components on one grid to PPM, and several unsigned components on their
    own grids to .yuv, and refuses the combinations in between."""
    tools.need("ojph_expand")
    flags = ["-skip_res", str(reduce)] if reduce else []
    geometry = comp_geometry(facts, reduce)
    isfloat = bool(facts.get("n.NLT")) and facts.get("siz.depth") == 32
    flat = all(g[4:] == (1, 1) for g in geometry) and len({g[2:4] for g in geometry}) == 1
    if isfloat:
        ext = ".pfm"
    elif len(geometry) == 1 and (geometry[0][3] or geometry[0][2] > 16):
        ext = ".raw"
    elif len(geometry) in (1, 3) and flat and not geometry[0][3] and geometry[0][2] <= 16:
        # Not .raw for an unsigned component: measured on a lossy 16-bit file,
        # ojph_expand writes a sample that overshoots to 65536 as 0 in a .raw
        # file and as 65535 in a PGM. The wrapped value is the tool's, not
        # the codec's.
        ext = ".ppm" if len(geometry) == 3 else ".pgm"
    else:
        ext = ".yuv"
    out = stem + ext
    if os.path.exists(out):
        os.remove(out)
    rc, text = run(["ojph_expand", "-i", path, "-o", out, *flags])
    if rc != 0 or not os.path.exists(out) or os.path.getsize(out) == 0:
        raise Refused(first_line(text, r"ojph error|error"))
    if isfloat:
        return read_pfm(out), text
    with open(out, "rb") as fh:
        raw = fh.read()
    if ext in (".ppm", ".pgm"):
        n = len(geometry)
        w, h, depth = geometry[0][0], geometry[0][1], geometry[0][2]
        nb = 1 if depth <= 8 else 2
        body = raw[len(raw) - n * w * h * nb:]
        vals = unpack_samples(body, n * w * h, nb, False, False)
        return [Plane(w, h, depth, False, vals[c::n]) for c in range(n)], text
    planes, pos = [], 0
    nb = (max(g[2] for g in geometry) + 7) // 8
    for w, h, depth, signed, _, _ in geometry:
        if pos + w * h * nb > len(raw):
            raise Refused(f"ojph_expand wrote {len(raw)} bytes, fewer than the components need")
        planes.append(Plane(w, h, depth, signed, unpack_wide(raw[pos:], w * h, nb, signed)))
        pos += w * h * nb
    return planes, text


def area_of(decode, facts):
    """The decode area a probe asks for, on the reference grid: (x0, y0, x1, y1), or None.

    A probe states it as Config.DecodeArea takes it, counted from the image's
    corner. The reference grid has the image's corner at (XOsiz, YOsiz), and
    that is where opj_decompress -d counts from. For an image at the origin
    the two are the same numbers, which is every image the probes had until
    the day a region decode of an image with an offset was found to be wrong."""
    if not (decode or {}).get("area"):
        return None
    x0, y0, x1, y1 = (int(v) for v in decode["area"].split(","))
    ox, oy = (facts or {}).get("siz.x0", 0), (facts or {}).get("siz.y0", 0)
    return x0 + ox, y0 + oy, x1 + ox, y1 + oy


def oracle_decode(tools, kind, path, stem, facts, decode=None):
    """The oracle's own decode of a file, with the reduction, layer limit or area asked for."""
    decode = decode or {}
    if kind == "ojph":
        if decode.get("layers") or decode.get("area"):
            raise Gap("ojph_expand has no layer limit and no decode area to compare with")
        return ojph_decode(tools, path, stem, facts, int(decode.get("reduce") or 0))[0]
    extra = []
    if decode.get("reduce"):
        extra += ["-r", decode["reduce"]]
    if decode.get("layers"):
        extra += ["-l", decode["layers"]]
    if decode.get("area"):
        extra += ["-d", ",".join(str(v) for v in area_of(decode, facts))]
    return opj_decode(tools, path, stem, extra, facts)[0]


def control(raster, decoded, lossy, who):
    """The oracle has to give back its own file before it is believed about anything."""
    if len(decoded) != len(raster.comps):
        raise Gap(f"control: {who} returns {len(decoded)} components of the {len(raster.comps)} it was given")
    for c, (src, got) in enumerate(zip(raster.comps, decoded)):
        if (src.w, src.h) != (got.w, got.h):
            raise Gap(f"control: {who} returns component {c} as {got.w}x{got.h}, the source is {src.w}x{src.h}")
        want = src.data
        if raster.isfloat:
            want = [v & 0xFFFFFFFF for v in want]
        if not lossy:
            if got.data != want:
                n = sum(1 for a, b in zip(got.data, want) if a != b)
                raise Gap(f"control: {who} does not return its own file to the source "
                          f"({n} of {len(want)} samples differ in component {c}); mark the probe lossy if it is")
            continue
        lo, hi = src.range()
        mae = sum(abs(a - b) for a, b in zip(got.data, want)) / max(len(want), 1)
        if mae > (hi - lo) / 4 or (len(set(got.data)) < 2 and len(set(want)) > 1):
            raise Gap(f"control: {who}'s decode of its own lossy file is not the image (mean error {mae:.0f})")


def our_decode(tools, path, stem, opts):
    res = capprobe(tools, "decode", path, stem, *[f"{k}={v}" for k, v in sorted(opts.items())])
    if not res.get("ok"):
        return res, None
    n = res["width"] * res["height"]
    return res, [read_i32(f"{stem}.{c}.i32", n) for c in range(res["components"])]


def own_samples(plane, w, h, facts, c, area=None, reduce=0):
    """Component c's own samples out of a plane on the reference grid.

    The decoder returns every component on the reference grid, each sample of a
    subsampled component repeated across the XRsiz by YRsiz samples it covers
    (A.5.1). The oracle writes the component as it was coded: sample (i, j)
    sits at reference position ((cx0+i)*dx, (cy0+j)*dy).

    area is the rectangle of the reference grid the plane covers when it is a
    decode area and not the image: the oracle then writes the component's
    samples that lie in it.

    At a reduced resolution every corner is its ceiling over 2^reduce (B-14):
    the component's, taken from its own grid, and the plane's origin, taken
    from the reference grid. The two do not always line up, and the decoder
    puts sample (i, j) at ((cx0+i)*dx, (cy0+j)*dy) less that origin."""
    _, _, dx, dy = facts["_comps"][c]
    scale = 1 << reduce
    x0, y0, x1, y1 = area or (facts["siz.x0"], facts["siz.y0"], facts["siz.x1"], facts["siz.y1"])
    cx0, cy0 = ceildiv(ceildiv(x0, dx), scale), ceildiv(ceildiv(y0, dy), scale)
    cw = ceildiv(ceildiv(x1, dx), scale) - cx0
    ch = ceildiv(ceildiv(y1, dy), scale) - cy0
    x0, y0 = ceildiv(x0, scale), ceildiv(y0, scale)
    out = []
    for j in range(ch):
        py = max((cy0 + j) * dy - y0, 0)
        row = py * w
        for i in range(cw):
            px = max((cx0 + i) * dx - x0, 0)
            out.append(plane[row + px] if px < w and py < h else 0)
    return out, cw, ch


def planes_of_sycc(facts, opts, straight):
    """Whether Decode returns the file as the image.YCbCr or image.NYCbCrA of its samples.

    An sYCC file of three 8-bit unsigned components, the luma at 1x1 and the
    two chroma on one grid, with or without a fourth that the channel
    definition box calls a straight opacity, and no palette. With
    Config.MatchOpenJPEG it is RGB, as from OpenJPEG.

    A codestream with no file around it names no colorspace, and is read as
    sYCC where it is three components and the second is subsampled (defect
    190): the same shape then decides, less 4:4:4, which stays RGB."""
    comps = facts.get("_comps") or []
    labeled = facts.get("colr.enumcs") == 18
    unlabeled = facts.get("container") == "j2k" and len(comps) == 3 and comps[1][2:] != (1, 1)
    if not (labeled or unlabeled) or opts.get("openjpeg") == "1" or "pclr.entries" in facts:
        return False
    if len(comps) != 3 and not (len(comps) == 4 and straight):
        return False
    if any(depth != 8 or signed for depth, signed, _, _ in comps):
        return False
    return comps[0][2:] == (1, 1) and comps[1][2:] == comps[2][2:]


def expected_image(ref, facts, opts):
    """What Decode should return for these components, as a Go type and its stored channels.

    image.Image has no signed sample and no depth but 8 and 16, so a decision
    is involved and this is the one OpenJPEG's own raster writers make: a
    signed sample is offset into the unsigned range, and a sample of another
    depth is scaled to the full range of the 8 or 16 bits that hold it."""
    n = len(ref)
    deep = max(p.depth for p in ref) > 8
    target = 16 if deep else 8
    w, h = ref[0].w, ref[0].h
    planes = []
    for p in ref:
        full = (1 << p.depth) - 1
        off = (1 << (p.depth - 1)) if p.signed else 0
        data = [min(max(v + off, 0), full) * ((1 << target) - 1) // full for v in p.data]
        if (p.w, p.h) != (w, h):
            # A subsampled component covers the reference grid by repetition.
            dx, dy = ceildiv(w, p.w), ceildiv(h, p.h)
            data = [data[min(y // dy, p.h - 1) * p.w + min(x // dx, p.w - 1)] for y in range(h) for x in range(w)]
        planes.append(data)
    if n == 1:
        return ("*image.Gray16" if deep else "*image.Gray"), planes, w, h
    if n in (3, 4):
        if n == 3:
            planes.append([(1 << target) - 1] * (w * h))
        # A CMYK file is RGB from OpenJPEG (color_cmyk_to_rgb) and an
        # image.CMYK from Decode, read back through its color model. An opacity
        # the channel definition box calls straight (type 1, T.800 Table I.16)
        # is an NRGBA type.
        if facts.get("colr.enumcs") == 12:
            return "*image.CMYK", planes, w, h
        straight = any(row.split(":")[1] == "1" for row in str(facts.get("cdef", "")).split(",") if row)
        # An sYCC file is RGB from OpenJPEG (color_sycc_to_rgb) and an
        # image.YCbCr of its samples from Decode, read back through its color
        # model as the CMYK is. The stored samples are the file's, which
        # TestOpenJPEGReturnsThePlanesOfAnSYCCFile holds.
        if planes_of_sycc(facts, opts, straight):
            return ("*image.NYCbCrA" if straight else "*image.YCbCr"), planes, w, h
        if straight:
            return ("*image.NRGBA64" if deep else "*image.NRGBA"), planes, w, h
        return ("*image.RGBA64" if deep else "*image.RGBA"), planes, w, h
    return None, planes, w, h


def compare(res, ours, ref, facts, opts, tol):
    """Our decode against the oracle's. Returns (class, note)."""
    api = opts.get("api", "planes")
    gw, gh = res["width"], res["height"]
    geometry = facts.get("_comps") or []
    if api == "image":
        want_type, want, w, h = expected_image(ref, facts, opts)
        if want_type is None:
            return "wrong", f"Decode returned {res.get('type')} for {len(ref)} components"
        if res.get("type") != want_type:
            return "wrong", f"Decode returned {res.get('type')}, and the components call for {want_type}"
        if (gw, gh) != (w, h):
            return "wrong", f"decoded as {gw}x{gh}, the oracle's is {w}x{h}"
        ref = [Plane(w, h, 16, False, d) for d in want]
        clip = False
    else:
        clip = True
        if len(ours) != len(ref):
            return "wrong", f"{len(ours)} components returned, the oracle decodes {len(ref)}"
    total = differ = beyond = peak = 0
    for c, want in enumerate(ref):
        got, w, h = ours[c], gw, gh
        if (w, h) != (want.w, want.h) and api != "image" and c < len(geometry) and geometry[c][2:] != (1, 1):
            got, w, h = own_samples(got, gw, gh, facts, c, area_of(opts, facts), int(opts.get("reduce") or 0))
        if (w, h) != (want.w, want.h):
            return "wrong", f"component {c} decoded as {w}x{h}, the oracle's is {want.w}x{want.h}"
        ref_data = want.data
        if opts.get("bits") == "1":
            # Float samples are compared as bit patterns.
            got = [v & 0xFFFFFFFF for v in got]
            ref_data = [v & 0xFFFFFFFF for v in ref_data]
        elif clip and want.depth < 32:
            # The reference decoder clips to the component's range before it
            # writes a file that can hold nothing else; so does this.
            lo, hi = want.range()
            got = [min(max(v, lo), hi) for v in got]
        total += len(got)
        if got == ref_data:
            continue
        for a, b in zip(got, ref_data):
            d = abs(a - b)
            if d:
                differ += 1
                if d > tol:
                    beyond += 1
                if d > peak:
                    peak = d
    if beyond:
        return "wrong", f"{differ} of {total} samples differ from the oracle's decode, the largest by {peak}"
    if tol:
        what = "samples"
        if facts.get("cod.xform") == 0:
            # How far two decoders of the 9/7 are apart grows with the range of
            # the samples, so the note says the depth, and that it is one file.
            depths = sorted({("signed " if comp[1] else "") + f"{comp[0]}-bit" for comp in geometry})
            what = f"{' and '.join(depths)} samples of one file"
        return "within", f"{differ} of {total} {what} differ from the oracle's decode, none by more than {peak}" \
            if differ else f"all {total} {what} equal the oracle's decode"
    return "exact", f"{total} samples"


def refusal(res, probe):
    """Grade an error from this library.

    "By name" has to be earned twice over: the error has to be one the library
    makes on purpose, and it has to name this record's feature, which the
    record states as a pattern (names ...). A file that carries several
    features is refused for the first one met; a record about one of the
    others then learns nothing about its own, and says so."""
    err = res.get("error", "")
    if res.get("crash"):
        return "crash", err
    named = bool(probe["names"]) and re.search(probe["names"], err) is not None
    if named:
        return "refused by name", err
    if res.get("unsupported") and probe["names"]:
        return "refused for another feature", err
    return "refused, not by name", err


# ISO/IEC 15444-4 class 1 limits, read from the test that holds them so there
# is one copy: {file: (reference stem, reduce, peak limits, MSE limits)}.
def conformance_cases():
    with open(os.path.join(REPO, "conformance_iso_test.go")) as fh:
        src = fh.read()
    out = {}
    for m in re.finditer(r'\{"(p[01]_\d\d\.j2k)", "(\w+)", (\d+), \[\]int\{([^}]*)\}, \[\]float64\{([^}]*)\}\}', src):
        out[m.group(1)] = (m.group(2), int(m.group(3)), [int(v) for v in m.group(4).split(",")],
                           [float(v) for v in m.group(5).split(",")])
    return out


def measure_conf(tools, probe, stem):
    """Decode conformance codestreams and hold each to the standard's own reference image and limits."""
    if not tools.conf:
        raise Missing("the ISO/IEC 15444-4 conformance codestreams are not here; run scripts/fetch-conformance.sh")
    cases = conformance_cases()
    outcomes = []
    for name in probe["args"]:
        if name not in cases:
            raise Broken(f"{name} is not a class 1 conformance case in conformance_iso_test.go")
        refstem, reduce, peaks, mses = cases[name]
        path = os.path.join(tools.conf, "input", "conformance", name)
        with open(path, "rb") as fh:
            facts = facts_of(fh.read())
        check_expect(probe["expect"], facts, name)
        opts = dict(probe["decode"])
        if reduce:
            opts["reduce"] = str(reduce)
        res, ours = our_decode(tools, path, stem + "." + name, opts)
        if not res.get("ok"):
            cls, note = refusal(res, probe)
            outcomes.append((cls, f"{name}: {note}", 0))
            continue
        worst, cls, limit = "", "exact", 0
        for c in range(len(peaks)):
            want = read_pgx(os.path.join(tools.conf, "baseline", "conformance", f"{refstem}_{c}.pgx"))
            if c >= len(ours):
                cls, worst = "wrong", f"component {c} not decoded"
                break
            got, w, h = ours[c], res["width"], res["height"]
            if (w, h) != (want.w, want.h) and not reduce:
                got, w, h = own_samples(got, w, h, facts, c)
            if (w, h) != (want.w, want.h):
                cls, worst = "wrong", f"component {c} decoded as {w}x{h}, the reference is {want.w}x{want.h}"
                break
            lo, hi = want.range()
            diffs = [abs(min(max(a, lo), hi) - b) for a, b in zip(got, want.data)]
            peak, mse = max(diffs), sum(d * d for d in diffs) / len(diffs)
            limit = max(limit, peaks[c])
            if peak > peaks[c] or mse > mses[c]:
                cls = "wrong"
                worst = (f"component {c}: {sum(1 for d in diffs if d)} of {len(diffs)} samples differ from the "
                         f"standard's reference image, peak {peak} against a limit of {peaks[c]}")
                break
        if cls != "wrong" and limit:
            cls = "within"
        outcomes.append((cls, f"{name}: {worst}" if worst else name, limit))
    cls = min((o[0] for o in outcomes), key=SEVERITY.index)
    notes = [o[1] for o in outcomes if o[0] == cls]
    if cls == "within":
        return f"within {max(o[2] for o in outcomes)}", "the class 1 limit of ISO/IEC 15444-4: " + ", ".join(notes)
    if cls == "exact":
        return "exact", "the standard's reference image: " + ", ".join(notes)
    return cls, "; ".join(notes)


def check_index(tools, path, facts, probe):
    """BuildPacketIndex against the oracle's own account of where the packets are.

    The oracle's account is its PLT segments: the length of every packet, in
    order. The index has to list the same number of packets with the same
    lengths, and they have to add up to the packet data the tile-parts hold."""
    res = capprobe(tools, "index", path)
    if not res.get("ok"):
        return refusal(res, probe)
    idx = res["index"]
    cs = facts["_cs"]
    want = []
    for tp in Parts(cs.data).tileparts:
        want += packet_lengths(tp)
    if not want:
        raise Broken("an index probe needs a codestream with PLT segments to compare with")
    have = idx["lengths"]
    if len(have) != len(want):
        return "wrong", f"the index lists {len(have)} packets, the file's PLT segments list {len(want)}"
    if sorted(have) != sorted(want):
        n = sum(1 for a, b in zip(sorted(have), sorted(want)) if a != b)
        return "wrong", f"{n} of {len(want)} packet lengths differ from the file's PLT segments"
    # Where each packet is, and not only how long. The lengths compared as a
    # set are satisfied by an index that gives every packet a length from the
    # list and the wrong one, which is what joining two PLT segments in the
    # wrong order does. So the index's packets, in the order of their offsets,
    # are held to the places the file's lengths add up to.
    offsets = idx.get("offsets")
    if offsets is not None:
        got = sorted(zip(offsets, have))
        exp = []
        for at, tp in zip(cs.tileparts, Parts(cs.data).tileparts):
            pos = at["sod"] + 2
            for n in packet_lengths(tp):
                exp.append((pos, n))
                pos += n
        shift = exp[0][0] - got[0][0]
        n = sum(1 for (o, l), e in zip(got, exp) if (o + shift, l) != e)
        if n:
            return "wrong", f"{n} of {len(want)} packets are not where the file's PLT segments put them"
    return "exact", f"{len(want)} packets, each the length the file's PLT segments give"


def check_meta(tools, path, probe):
    """DecodeMetadata against what the probe says the file holds. Returns (grade, note)."""
    res = capprobe(tools, "meta", path)
    if not res.get("ok"):
        return refusal(res, probe)
    meta = res.get("meta", {})
    for pred in probe["meta"]:
        key, _, want = pred.partition("=")
        have = meta.get(key)
        text = json.dumps(have, separators=(",", ":")) if isinstance(have, (list, dict, bool)) else str(have)
        if text != want:
            return "wrong", f"DecodeMetadata reports {key} = {text}, and the file holds {want}"
    return "exact", "DecodeMetadata reports " + ", ".join(probe["meta"])


def measure_file(tools, probe, stem):
    """A file of the conformance suite outside its class 1 table, held to OpenJPEG's decode of it.

    A reduction is given to both. It used to be given to this library alone,
    which held a reduced decode to the oracle's full one and could only call it
    wrong; a layer limit or a decode area would be, and is refused as a probe."""
    if not tools.conf:
        raise Missing("the ISO/IEC 15444-4 conformance codestreams are not here; run scripts/fetch-conformance.sh")
    path = os.path.join(tools.conf, "input", "conformance", probe["args"][0])
    if not os.path.exists(path):
        raise Gap(f"{probe['args'][0]} is not in the conformance data")
    with open(path, "rb") as fh:
        facts = facts_of(fh.read())
    check_expect(probe["expect"], facts, probe["args"][0])
    opts = dict(probe["decode"])
    if opts.get("api") == "meta":
        return check_meta(tools, path, probe)
    if opts.get("layers") or opts.get("area"):
        raise Broken("a file probe takes a reduction and no layer limit or decode area")
    try:
        ref = opj_decode(tools, path, stem + ".ref", ["-r", opts["reduce"]] if opts.get("reduce") else (),
                         facts if facts["container"] == "j2k" else None)[0]
    except Refused as e:
        raise Gap(f"OpenJPEG does not read {probe['args'][0]}: {e}")
    res, ours = our_decode(tools, path, stem + ".ours", opts)
    if not res.get("ok"):
        return refusal(res, probe)
    tol = probe["tol"] or 0
    cls, note = compare(res, ours, ref, facts, opts, tol)
    return (f"within {tol}" if cls == "within" else cls), note


def measure_fixture(tools, probe, stem):
    """A file committed to this repository, with the source raster it was made from.

    For what an oracle writes only in some builds. The file was written once,
    by a build that can, and testdata/README says by which and how. Here the
    installed opj_decompress has to return the source from it exactly, which
    is the control and holds on every build that reads the file at all; then
    this library has to return what that decode returned."""
    path = os.path.join(REPO, probe["args"][0])
    if not os.path.exists(path):
        raise Broken(f"{probe['args'][0]} is not in the repository")
    raster = make_fixture(probe["args"][1])
    with open(path, "rb") as fh:
        facts = facts_of(fh.read())
    check_expect(probe["expect"], facts, probe["args"][0])
    try:
        ref = opj_decode(tools, path, stem + ".ref", (), facts if facts["container"] == "j2k" else None)[0]
    except Refused as e:
        raise Gap(f"control: the installed OpenJPEG does not read {probe['args'][0]}: {e}")
    control(raster, ref, probe["lossy"], "OpenJPEG, reading the committed file,")
    opts = dict(probe["decode"])
    res, ours = our_decode(tools, path, stem + ".ours", opts)
    if not res.get("ok"):
        return refusal(res, probe)
    cls, note = compare(res, ours, ref, facts, opts, probe["tol"] or 0)
    return cls, note


def oracle_file(tools, probe, stem):
    """Have an oracle write a probe's file, run its controls and apply its derivations.

    Returns (path, facts, raster, full, kind): the file, what the parser sees
    in it, the raster it was coded from, the oracle's decode of the whole file,
    and which oracle that decode is."""
    kind = probe["kind"]
    path, raster = oracle_encode(tools, probe, stem)
    with open(path, "rb") as fh:
        data = fh.read()
    facts = facts_of(data)
    try:
        full = oracle_decode(tools, kind, path, stem + ".ctl", facts)
    except Refused as e:
        raise Gap(f"control: the oracle does not read its own file: {e}")
    control(raster, full, probe["lossy"], "the oracle")
    if probe["ref"] == "opj" and kind == "ojph":
        # Hold this library to the other reference's decode of the same file.
        try:
            full = opj_decode(tools, path, stem + ".xctl", (), facts)[0]
        except Refused as e:
            raise Gap(f"OpenJPEG does not read OpenJPH's file: {e}")
        control(raster, full, probe["lossy"], "OpenJPEG")
        kind = "opj"
    if probe["derive"]:
        def encode_other(args):
            """A second file from the same oracle, for a derivation that joins two."""
            other = dict(probe, args=list(args), out=None)
            opath, oraster = oracle_encode(tools, other, stem + ".second")
            with open(opath, "rb") as fh:
                odata = fh.read()
            try:
                oplanes = oracle_decode(tools, kind, opath, stem + ".sctl", facts_of(odata))
            except Refused as e:
                raise Gap(f"control: the oracle does not read its own second file: {e}")
            control(oraster, oplanes, probe["lossy"], "the oracle")
            return odata, oplanes
        ctx = {"encode": encode_other, "first": full, "expect": None}
        for step in probe["derive"]:
            if step[0] not in DERIVE:
                raise Broken(f"no derivation called {step[0]!r}")
            data = DERIVE[step[0]](data, step[1:], ctx)
        path = stem + (".derived.jp2" if data[4:8] == b"jP  " else ".derived" + os.path.splitext(path)[1])
        with open(path, "wb") as fh:
            fh.write(data)
        facts = facts_of(data)
        if ctx.get("judge") == "text":
            # Nothing installed reads the feature (see derive_other), so there
            # is no reference, and a decode is graded wrong as one of a file
            # its oracle refuses is.
            return path, facts, raster, None, kind
        if ctx.get("judge") == "ojph":
            # An edit to a marker segment OpenJPEG does not read tells OpenJPEG
            # nothing, so OpenJPH, which wrote the file, is the judge of what
            # the edited file means. If it still reads the file, its decode is
            # the reference. If it refuses the file there is no reference, and
            # the only thing this library can rightly do with it is refuse it
            # too: full is None, and measure_read grades a decode as wrong.
            if kind != "ojph":
                raise Broken("this derivation is judged by OpenJPH and needs a file OpenJPH wrote")
            try:
                full = ojph_decode(tools, path, stem + ".dctl", facts)[0]
            except Refused:
                full = None
            return path, facts, raster, full, kind
        if ctx.get("judge") == "writer":
            # An edit that changes what the coded data means, and so the image.
            # There is no source to hold the result to: the file's own writer
            # says what it now is, by decoding it, or says nothing by refusing
            # it. An edit both decoders read as the image it was is no edit,
            # and the probe does not test what it claims.
            try:
                again = oracle_decode(tools, kind, path, stem + ".dctl", facts)
            except Refused:
                again = None
            if again is not None and [p.data for p in again] == [p.data for p in full]:
                raise Broken("the derived file decodes to the image it came from, so the edit reached nothing")
            return path, facts, raster, again, kind
        # The rewritten file is evidence only if the reference still reads it
        # as the same image. OpenJPEG is the judge whoever wrote the original.
        try:
            again, _ = opj_decode(tools, path, stem + ".dctl", (), facts if facts["container"] == "j2k" else None)
        except Refused as e:
            raise Gap(f"control: OpenJPEG does not read the derived file: {e}")
        want = ctx["expect"] or full
        if probe["out"] != "converted" and [p.data for p in again] != [p.data for p in want]:
            raise Gap("control: OpenJPEG decodes the derived file to different samples than the file it came from")
        full = again
        kind = "opj"
    return path, facts, raster, full, kind


def set_specs(spec):
    """The fixtures "photo,noise:15,16@96x72" names: [(fixture, its depth)]."""
    m = re.fullmatch(r"([a-z,]+):([\d,]+)(@\d+x\d+)", spec)
    if not m:
        raise Broken(f"{spec!r} is not a set of fixtures, which is KIND,KIND:DEPTH,DEPTH@WxH")
    return [(kind + depth + m.group(3), int(depth)) for kind in m.group(1).split(",") for depth in m.group(2).split(",")]


# How much further from the source than the oracle a decode in a set may be. A
# decoder with less error in it is not nearer the source in every file: where
# the coding threw away far more than either decoder adds, which of two
# decodes a count apart lands nearer is chance. So the mean error may be above
# the oracle's by a hundredth of a count and a ten-thousandth of it, and the
# largest by two counts. A decode a count off, or truncated and not rounded,
# is far outside the first on every file coded finely.
def no_further(ours, theirs):
    """Whether errors() of our decode is no worse than errors() of the oracle's."""
    return ours[1] <= theirs[1] + 0.01 + theirs[1] / 10000 and ours[0] <= theirs[0] + 2


def errors(a, b):
    """(the largest difference, the mean one) between two lists of planes."""
    diffs = [abs(x - y) for p, q in zip(a, b) for x, y in zip(p, q)]
    return max(diffs), sum(diffs) / len(diffs)


def measure_set(tools, probe, stem):
    """Grade a read over a set of files: every fixture named, coded with every list of options.

    An OpenJPH file is held to ojph_expand's decode, and OpenJPEG's decode of it is
    measured beside it. An OpenJPEG file, which nothing else here reads, is held to
    OpenJPEG's decode, or to the source under "held source"; how far the two decoders
    are apart goes in the note either way."""
    if probe["decode"] or probe["derive"] or probe["ref"] or probe["out"] or not probe["lossy"]:
        raise Broken("a set is measured on lossy files as their encoder wrote them, by their planes")
    if probe["held"] and probe["kind"] != "opj":
        raise Broken("'held source' is for files only OpenJPEG reads")
    bounded = probe["held"] and probe["tol"] is not None
    if bounded and any(o in ("-r", "-q") for options in [probe["args"], *probe["over"]] for o in options):
        raise Broken("a file whose passes a rate or a quality cuts has no bound from its source")
    specs = set_specs(probe["args"][0])
    if any(spec.startswith("photo") for spec, _ in specs):
        photograph(tools)
    tol = 1 if probe["tol"] is None else probe["tol"]
    files = apart = oracles_apart = peak = nearer = own_peak = its_peak = 0
    beyond = []
    for spec, depth in specs:
        for options in probe["over"]:
            name = " ".join([spec, *options])
            one = dict(probe, args=[spec, *probe["args"][1:], *options])
            path, facts, raster, full, _ = oracle_file(tools, one, f"{stem}.{files}")
            check_expect(probe["expect"], facts, f"the oracle's file of {name}")
            if any(comp[0] != depth for comp in facts["_comps"]):
                raise Unreached(f"the oracle's file of {name} is not of {depth} bits")
            res, planes = our_decode(tools, path, f"{stem}.{files}.ours", {})
            if not res.get("ok"):
                cls, note = refusal(res, probe)
                return cls, f"{name}: {note}"
            if len(planes) != len(full) or any((res["width"], res["height"]) != (p.w, p.h) for p in full):
                return "wrong", f"{name}: decoded to other planes than the oracle's"
            top = (1 << depth) - 1
            ours = [[min(max(v, 0), top) for v in plane] for plane in planes]
            theirs, source = [p.data for p in full], [p.data for p in raster.comps]
            far = errors(ours, theirs)[0]
            if probe["kind"] == "ojph":
                try:
                    other = opj_decode(tools, path, f"{stem}.{files}.opj", (), facts)[0]
                except Refused as e:
                    raise Gap(f"OpenJPEG does not read OpenJPH's file of {name}: {e}")
                control(raster, other, True, "OpenJPEG")
                other = [p.data for p in other]
                apart = max(apart, errors(ours, other)[0])
                oracles_apart = max(oracles_apart, errors(theirs, other)[0])
            else:
                apart = max(apart, far)
            if probe["held"]:
                own, its = errors(ours, source), errors(theirs, source)
                nearer += own[1] < its[1]
                own_peak, its_peak = max(own_peak, own[0]), max(its_peak, its[0])
                if own[0] > tol if bounded else not no_further(own, its):
                    beyond.append(f"{name}: {own[0]} from the source at most and {own[1]:.3f} on average, and the "
                                  f"oracle {its[0]} and {its[1]:.3f}")
            elif far > tol:
                beyond.append(f"{name}: up to {far} from the oracle's decode")
            peak = max(peak, far)
            files += 1
    if beyond:
        return "wrong", f"{len(beyond)} of {files} files, the first {beyond[0]}"
    if bounded:
        return f"within {tol} of the source", (f"{files} files, no sample further than {own_peak} from the source, and "
                                               f"on these files OpenJPEG's decode is up to {its_peak} from it")
    if probe["held"]:
        return "as near the source", (f"{files} files, none further from the source than OpenJPEG's decode by more than "
                                      f"chance allows (no_further in the runner) and {nearer} nearer on average; "
                                      f"on these files the two decoders are up to {apart} apart")
    note = f"{files} files, no sample further than {peak} from the oracle's decode"
    if probe["kind"] == "ojph":
        note += (f"; on these files OpenJPEG's decode is up to {oracles_apart} from OpenJPH's and up to {apart} "
                 "from this library's")
    return f"within {tol}", note


def measure_read(tools, probe, stem):
    """Grade this library reading a file someone else wrote. Returns (grade, note)."""
    kind = probe["kind"]
    if kind == "conf":
        return measure_conf(tools, probe, stem)
    opts = dict(probe["decode"])
    if kind == "file":
        return measure_file(tools, probe, stem)
    if kind == "fixture":
        return measure_fixture(tools, probe, stem)
    if kind not in ("opj", "ojph"):
        raise Broken(f"a read probe starts with opj, ojph, conf, file or fixture, not {kind!r}")
    if probe["over"]:
        return measure_set(tools, probe, stem)
    path, facts, raster, full, kind = oracle_file(tools, probe, stem)
    check_expect(probe["expect"], facts, "the oracle's file")
    if opts.get("api") == "meta":
        return check_meta(tools, path, probe)
    if opts.get("api") == "index":
        if full is None:
            # A derived file its own writer refuses (see oracle_file). There
            # is nothing to hold an index of it to, and the only thing the
            # index can rightly do is refuse it too.
            res = capprobe(tools, "index", path)
            if res.get("ok"):
                return "wrong", "indexed, with no error, a file the oracle refuses"
            return refusal(res, probe)
        return check_index(tools, path, facts, probe)
    try:
        if probe["out"] == "converted" and facts["container"] == "j2k":
            # The image opj_decompress makes of a codestream it takes for
            # YCbCr, which is what Decode is held to here; its components one
            # at a time, which opj_decode asks for of such a file, were the
            # control. Without facts opj_decode asks for the image.
            if kind != "opj" or opts.get("layers") or opts.get("area"):
                raise Broken("'out converted' on a codestream is for OpenJPEG's whole image of it")
            ref = opj_decode(tools, path, stem + ".conv", ["-r", opts["reduce"]] if opts.get("reduce") else ())[0]
        else:
            ref = full if full is None or not (opts.get("reduce") or opts.get("layers") or opts.get("area")) \
                else oracle_decode(tools, kind, path, stem + ".ref", facts, opts)
    except Refused as e:
        # A probe that names a refusal asks for something the file does not
        # have, and the oracle refusing it too is the reference: a decode is
        # then wrong whatever its samples.
        if not probe["names"]:
            raise Gap(f"the oracle would not make the reference decode: {e}")
        ref = None
    if raster.isfloat:
        opts["bits"] = "1"
    res, ours = our_decode(tools, path, stem + ".ours", opts)
    if not res.get("ok"):
        return refusal(res, probe)
    if ref is None:
        # A derived file its own writer refuses (see oracle_file), or a request.
        return "wrong", "decoded, with no error, what the oracle refuses or no oracle reads as it is meant"
    tol = probe["tol"]
    if tol is None:
        tol = 1 if probe["lossy"] and facts.get("cod.xform") == 0 else 0
    cls, note = compare(res, ours, ref, facts, opts, tol)
    return (f"within {tol}" if cls == "within" else cls), note


# What each Go image kind is built from, and what an oracle should decode from it.
GO_KINDS = {"gray8": "gray8", "gray16": "gray16", "check8": "check8", "check16": "check16",
            "adv8": "adv8", "adv16": "adv16", "advrgba8": "adv4x8", "advint16": "sadv16", "rgba8": "rgba8", "nrgba8": "rgba8",
            "rgba64": "rgba16", "nrgba64": "rgba16", "ycbcr444": "rgb8", "ycbcr420": "c420",
            "owngray16": "gray16", "ownrgb16": "rgb16", "alpha16": "gray16", "cmyk": "rgba8",
            "paletted": "pal", "palettedalpha": "pal", "paletted16": "pal", "float1": "float1", "float3": "float3", "half1": "half1", "half3": "half3",
            "int16x1": "sgray16", "int16x3": "srgb16"}


def ycbcr_to_rgb(y, cb, cr):
    """image/color.YCbCrToRGB, which is what Encode sees through the color model."""
    yy1 = y * 0x10101
    cb1, cr1 = cb - 128, cr - 128

    def clamp(v):
        return v >> 16 if 0 <= v <= 0xFFFFFF else (0 if v < 0 else 255)
    return clamp(yy1 + 91881 * cr1), clamp(yy1 - 22554 * cb1 - 46802 * cr1), clamp(yy1 + 116130 * cb1)


def written_planes(kind, raster, options):
    """The components an exact reader should find in what Encode wrote from this fixture."""
    comps = raster.comps
    w, h = raster.w, raster.h
    if kind.startswith("ycbcr"):
        ys, cbs, crs = comps
        out = [[], [], []]
        for y in range(h):
            for x in range(w):
                ci = (y // cbs.dy) * cbs.w + (x // cbs.dx) if kind == "ycbcr420" else y * w + x
                for k, v in enumerate(ycbcr_to_rgb(ys.data[y * w + x], cbs.data[ci], crs.data[ci])):
                    out[k].append(v)
        planes = [Plane(w, h, 8, False, d) for d in out]
    elif kind == "alpha16":
        # White premultiplied by the alpha, which is the alpha four times.
        planes = [Plane(w, h, 16, False, list(comps[0].data)) for _ in range(4)]
    elif kind == "paletted16":
        idx = comps[0].data
        planes = [Plane(w, h, 16, False, [i * 251 for i in idx]),
                  Plane(w, h, 16, False, [i * 13 for i in idx]),
                  Plane(w, h, 16, False, [65535 - i for i in idx])]
    elif kind in ("paletted", "palettedalpha"):
        idx = comps[0].data
        planes = [Plane(w, h, 8, False, [(i * 7) & 255 for i in idx]),
                  Plane(w, h, 8, False, [(i * 13) & 255 for i in idx]),
                  Plane(w, h, 8, False, [255 - i for i in idx])]
        if kind == "palettedalpha":
            planes.append(Plane(w, h, 8, False, [255 if i & 1 else i // 2 + 1 for i in idx]))
    else:
        planes = [Plane(p.w, p.h, p.depth, p.signed, list(p.data)) for p in comps]
    prec = int(options.get("Precision", 0) or 0)
    if prec and not raster.isfloat and not kind.startswith("int16"):
        # Options.Precision takes each sample to the depth asked for: down by
        # a shift, which is the inverse of the scaling up that Decode and
        # OpenJPEG apply to a file of fewer bits, and up by that scaling.
        for p in planes:
            if p.depth > prec:
                p.data = [v >> (p.depth - prec) for v in p.data]
            elif p.depth < prec:
                src = (1 << p.depth) - 1
                p.data = [v * ((1 << prec) - 1) // src for v in p.data]
            p.depth = prec
    sub = options.get("ComponentSubsampling")
    if sub:
        # Decimation: every XRsiz-th column of every YRsiz-th row.
        for p, spec in zip(planes, sub.split("/")):
            dx, dy = (max(int(v), 1) for v in spec.split(","))
            if (dx, dy) != (1, 1):
                cw, ch = ceildiv(p.w, dx), ceildiv(p.h, dy)
                p.data = [p.data[(j * dy) * p.w + i * dx] for j in range(ch) for i in range(cw)]
                p.w, p.h, p.dx, p.dy = cw, ch, dx, dy
    if kind.startswith("float") or kind.startswith("half"):
        for p in planes:
            p.data = [v & (0xFFFFFFFF if p.depth == 32 else 0xFFFF) for v in p.data]
    return planes


def quantization_bound(facts):
    """The largest error a conforming decoder can make on this file, from its own QCD.

    The sum over subbands of step size times the peak synthesis gain of the
    band: the step is Equation E-3 read from the marker and the gain belongs to
    the 9/7 filter bank, so nothing about the encoder under test enters it.
    With the irreversible color transform the bound grows by the largest row
    sum of the inverse matrix (G.3)."""
    cs = facts["_cs"]
    qcd, cod = cs.segment("QCD"), cs.segment("COD")
    if not qcd or not cod or facts.get("qcd.style") != 2:
        return None
    steps = [struct.unpack(">H", qcd.body[1 + 2 * k:3 + 2 * k])[0] for k in range((len(qcd.body) - 1) // 2)]
    numres = facts["cod.levels"] + 1
    prec = max(d for d, _, _, _ in facts["_comps"])

    def lo(n):
        return 1.0 if n <= 0 else 2.0 * 1.4 * 2.0 ** n

    def hi(n):
        return 1.0 if n <= 0 else 2.0 * 0.7 * 2.0 ** n
    bound = 0.0
    for res in range(numres):
        for detail in range(1 if res == 0 else 3):
            idx = 0 if res == 0 else 1 + (res - 1) * 3 + detail
            if idx >= len(steps):
                return None
            v = steps[idx]
            g = 0 if res == 0 else (2 if detail == 2 else 1)
            delta = (1 + (v & 0x7FF) / 2048.0) * 2.0 ** (prec + g - (v >> 11))
            d = numres - res
            gain = lo(numres - 1) ** 2 if res == 0 else (hi(d) * lo(d) if detail in (0, 1) else hi(d) * hi(d))
            bound += delta * gain
    if facts.get("cod.mct"):
        bound *= 2.772
    return bound


def quality_budget(facts, options):
    """The largest error Options.Quality allows: half a count at 8 bits and quality 100, doubling
    every ten points down, in proportion at other depths but never under half a count.

    The bound the file's own QCD implies grows with its steps, so it cannot say they are too large."""
    prec = max(d for d, _, _, _ in facts["_comps"])
    quality = int(options.get("Quality", 0)) or 100
    return max(0.5, 0.5 * 2.0 ** (prec - 8) * 2.0 ** ((100 - quality) / 10.0))


def measure_converted(tools, out, stem, facts, fixture):
    """Grade a JP2 file this library wrote whose colorspace OpenJPEG converts on the way out.

    What opj_decompress returns from such a file is not what is stored in it,
    so the source is nothing to compare its decode with. The file is held to
    one OpenJPEG coded from the same planes, wrapped as a JP2 file that names
    the same enumerated colorspace: opj_decompress has to return the same
    samples from both.

    Two controls. OpenJPEG returns the planes from its own codestream before it
    is wrapped (oracle_file). And what it returns from the wrapped file is not
    those planes: that it converts them is what shows it knows the colorspace.
    Without the second, two files it did not understand would come back alike,
    unconverted, and read as verified."""
    enumcs = facts.get("colr.enumcs")
    if enumcs is None:
        raise Broken("'out converted' on a write probe is for a JP2 file with an enumerated colorspace")
    ref = parse_probe(f"opj {fixture} -mct 0 ; derive jp2 enumcs={enumcs} ; out converted")
    _, _, raster, want, _ = oracle_file(tools, ref, stem + ".ref")
    if [p.data for p in want] == [p.data for p in raster.comps]:
        raise Gap(f"OpenJPEG returns the stored samples of its own file with EnumCS {enumcs}: it converts nothing, "
                  "so nothing shows what it takes this library's file for")
    try:
        got, text = opj_decode(tools, out, stem + ".opj")
    except Refused as e:
        return "wrong", f"OpenJPEG refuses it: {e}"
    diag = [ln.strip() for ln in text.split("\n") if re.search(r"WARNING|ERROR", ln)]
    if diag:
        return "wrong", f"OpenJPEG reads it with a diagnostic: {diag[0][:140]}"
    if [(p.w, p.h, p.depth, p.signed) for p in got] != [(p.w, p.h, p.depth, p.signed) for p in want]:
        return "wrong", (f"OpenJPEG decodes {len(got)} components and {len(want)} from its own file "
                         f"with EnumCS {enumcs}, or not of the same size and depth")
    peak = differ = total = 0
    for g, w in zip(got, want):
        total += len(w.data)
        for a, b in zip(g.data, w.data):
            if a != b:
                differ += 1
                peak = max(peak, abs(a - b))
    if differ:
        return "wrong", (f"OpenJPEG decodes {differ} of {total} samples differently from its own file of the same "
                         f"planes with EnumCS {enumcs}, the largest by {peak}")
    return "verified", f"OpenJPEG converts it exactly as it converts its own file with EnumCS {enumcs}"


def measure_write(tools, probe, stem):
    """Grade an oracle reading a file this library wrote. Returns (grade, note)."""
    if probe["kind"] != "go":
        raise Broken(f"a write probe starts with go, not {probe['kind']!r}")
    kind, _, size = probe["args"][0].partition("@")
    if kind not in GO_KINDS:
        raise Broken(f"unknown image kind {kind!r}")
    tested = [a[1:] for a in probe["args"][1:] if a.startswith("*")]
    always = [a for a in probe["args"][1:] if not a.startswith("*")]
    options = dict(a.split("=", 1) for a in always + tested)
    fixture = GO_KINDS[kind]
    if "Int16Image.BitDepth" in options:
        fixture = fixture.replace("16", options["Int16Image.BitDepth"])
    raster = make_fixture(fixture + ("@" + size if size else ""))
    for c, p in enumerate(raster.comps):
        write_i32(f"{stem}.src.{c}.i32", p.data)
    if kind in ("rgba8", "nrgba8", "rgba64", "nrgba64") and len(raster.comps) == 3:
        raise Broken("an RGBA kind needs four planes")
    jp2 = options.get("Format") in ("FormatJP2", "FormatJPX")
    out = stem + (".jp2" if jp2 else ".j2k")

    def encode(path, opts):
        gokind = {"check8": "gray8", "check16": "gray16", "adv8": "gray8", "adv16": "gray16",
                  "advrgba8": "rgba8", "advint16": "int16x1"}.get(kind, kind)
        return capprobe(tools, "encode", path, gokind, str(raster.w), str(raster.h), stem + ".src", *opts)
    res = encode(out, always + tested)
    if res.get("nofield"):
        return "not offered", f"Options has no field {res['nofield']}"
    if res.get("crash"):
        return "wrong", "the encoder crashed: " + res.get("error", "")
    if not res.get("ok"):
        return "not offered", "refused: " + res.get("error", "")
    with open(out, "rb") as fh:
        data = fh.read()
    if tested:
        base = encode(stem + ".base" + (".jp2" if jp2 else ".j2k"), always + probe["baseline"])
        if not base.get("ok"):
            raise Broken("the comparison encode without the option under test failed: " + base.get("error", ""))
        with open(stem + ".base" + (".jp2" if jp2 else ".j2k"), "rb") as fh:
            if fh.read() == data:
                return "option does nothing", (f"{len(data)} bytes, identical with and without "
                                               + ", ".join(t.split("=")[0] for t in tested))
    facts = facts_of(data)
    try:
        check_expect(probe["expect"], facts, "the file this library wrote")
    except Unreached as e:
        # The encoder took the setting and the file does not hold what was
        # asked for. That is not a probe that missed: it is a wrong file.
        return "wrong", str(e).replace(" does not reach the feature", " does not hold it")
    via = probe["via"] or "opj"
    if via == "none":
        return "offered, unverified", f"{len(data)} bytes written; no oracle here reads it"
    if probe["out"] == "converted":
        return measure_converted(tools, out, stem, facts, fixture + ("@" + size if size else ""))
    want = written_planes(kind, raster, options)
    lossless = options.get("Lossless") == "true" or raster.isfloat or kind.startswith("int16") or kind == "advint16"
    bound = 0
    if not lossless:
        bound = quantization_bound(facts)
        if bound is None:
            raise Broken("the lossy file has no scalar-expounded QCD to derive a bound from")
        budget = quality_budget(facts, options)
        limit = f"the {budget:.1f} its Quality allows" if budget <= bound else f"the {bound:.1f} its QCD implies"
        limit += " and half a count of rounding"
        bound = min(bound, budget)
    if probe["tol"] is not None:
        bound = probe["tol"]
    notes = []
    for oracle in (["opj", "ojph"] if via == "both" else [via]):
        name = "OpenJPEG" if oracle == "opj" else "OpenJPH"
        try:
            if oracle == "opj":
                got, text = opj_decode(tools, out, stem + ".opj", (), facts if facts["container"] == "j2k" else None)
                diag = [ln.strip() for ln in text.split("\n") if re.search(r"WARNING|ERROR", ln)]
                if tools.path["opj_dump"]:
                    _, dump = run(["opj_dump", "-i", out])
                    diag += [ln.strip() for ln in dump.split("\n") if re.search(r"WARNING|ERROR", ln)]
                if diag:
                    return "wrong", f"{name} reads it with a diagnostic: {diag[0][:140]}"
            else:
                if not facts.get("siz.rsiz", 0) & 0x4000:
                    raise Broken("via ojph on a codestream that is not HT: OpenJPH reads nothing else")
                got, _ = ojph_decode(tools, out, stem + ".ojph", facts)
        except Refused as e:
            return "wrong", f"{name} refuses it: {e}"
        if len(got) != len(want):
            return "wrong", f"{name} decodes {len(got)} components, {len(want)} were written"
        peak = differ = total = 0
        for c, (g, w) in enumerate(zip(got, want)):
            if (g.w, g.h) != (w.w, w.h):
                return "wrong", f"{name} decodes component {c} as {g.w}x{g.h}, {w.w}x{w.h} was written"
            if (g.depth, g.signed) != (w.depth, w.signed) and oracle == "opj":
                return "wrong", (f"{name} reads component {c} as {g.depth}-bit {'signed' if g.signed else 'unsigned'}, "
                                 f"and {w.depth}-bit {'signed' if w.signed else 'unsigned'} was written")
            gd = g.data if w.depth < 32 else [v & 0xFFFFFFFF for v in g.data]
            if kind.startswith("half"):
                gd = [v & 0xFFFF for v in gd]
            total += len(gd)
            for a, b in zip(gd, w.data):
                if a != b:
                    differ += 1
                    peak = max(peak, abs(a - b))
        if peak > bound + 0.5:
            return "wrong", (f"{name} decodes {differ} of {total} samples differently from the source, the largest by {peak}"
                             + (f", outside {limit}" if not lossless else ""))
        notes.append(f"{name} decodes it exactly" if lossless or not differ else
                     f"{name} decodes it within {peak} of the source, inside {limit}")
    return "verified", "; ".join(notes)


# --------------------------------------------------------------------------
# Derived fixtures
# --------------------------------------------------------------------------
#
# Some of what the standard defines no installed tool will write: packet
# headers packed into PPM or PPT, a COC that says something the COD does not,
# coding parameters in a tile-part header, most of the JP2 boxes. The
# conformance suite carries them, several to a file, so a file that decodes
# wrong does not say which of its features did it.
#
# A derivation takes a file an oracle wrote and rewrites its syntax without
# touching a coded bit: the same packets and the same samples, said another
# way the standard allows. The result is evidence only because of its control:
# OpenJPEG has to decode the rewritten file to exactly the samples it decodes
# from the original. A derivation that produced something illegal would fail
# there, and the record would be a gap, not a grade.

def marker_segment(code, body):
    return struct.pack(">HH", code, len(body) + 2) + body


class Parts:
    """A codestream taken apart so it can be put back together with its lengths right."""

    def __init__(self, data):
        if data[4:8] == b"jP  ":
            raise Broken("this derivation works on a raw codestream, not on a JP2 file")
        cs = Codestream(data)
        self.main = [data[s.start:s.end] for s in cs.main]
        self.names = [s.name for s in cs.main]
        self.tileparts = []
        for tp in cs.tileparts:
            self.tileparts.append({"isot": tp["isot"], "tpsot": tp["tpsot"], "tnsot": tp["tnsot"],
                                   "header": [data[s.start:s.end] for s in tp["header"]],
                                   "names": [s.name for s in tp["header"]],
                                   "body": data[tp["sod"] + 2:tp["end"]], "psot0": False})

    def main_index(self, name):
        if name not in self.names:
            raise Broken(f"the codestream has no {name} in its main header")
        return self.names.index(name)

    def insert_main(self, after, name, segment):
        i = self.main_index(after) + 1
        self.main.insert(i, segment)
        self.names.insert(i, name)

    def build(self):
        out = [b"".join(self.main)]
        for tp in self.tileparts:
            header = b"".join(tp["header"])
            psot = 0 if tp["psot0"] else 12 + len(header) + 2 + len(tp["body"])
            out.append(b"\xff\x90\x00\x0a" + struct.pack(">HIBB", tp["isot"], psot, tp["tpsot"], tp["tnsot"]))
            out.append(header + b"\xff\x93" + tp["body"])
        return b"".join(out) + b"\xff\xd9"

    def first_parts(self):
        """The first tile-part of each tile, which is where a tile's own parameters go."""
        seen, out = set(), []
        for tp in self.tileparts:
            if tp["isot"] not in seen:
                seen.add(tp["isot"])
                out.append(tp)
        return out


def decoy_cod(cod, field="cblk"):
    """The COD segment with one parameter changed to something the file was not coded with.

    field names which, joined by "+" for several: cblk (code-block width),
    levels (decomposition levels), xform (the wavelet), style (termination on
    each coding pass), prog (the progression order) or mct (the component
    transform)."""
    body = bytearray(cod[4:])
    for name in field.split("+"):
        if name == "cblk":
            body[6] = body[6] - 1 if body[6] > 0 else body[6] + 1
        elif name == "levels":
            # One fewer: with one more the QCD would be short of steps for it,
            # and the main header malformed in itself (A.6.4).
            if body[5] == 0:
                raise Broken("the COD has no decomposition level to take away")
            body[5] -= 1
            if body[0] & 1:
                body.pop()
        elif name == "xform":
            body[9] ^= 1
        elif name == "style":
            body[8] ^= 0x04
        elif name == "prog":
            body[1] = (body[1] + 1) % 5
        elif name == "mct":
            body[4] ^= 1
        else:
            raise Broken(f"no COD field called {name!r} to make a decoy of")
    return marker_segment(0xFF52, bytes(body))


def decoy_qcd(qcd, field="guard"):
    """The QCD segment with one more guard bit than the file was coded with."""
    body = bytearray(qcd[4:])
    guard = body[0] >> 5
    body[0] = (body[0] & 0x1F) | (((guard + 1) if guard < 7 else guard - 1) << 5)
    return marker_segment(0xFF5C, bytes(body))


def coc_segments(parts):
    """One COC per component, carrying what the file's COD says."""
    cod = parts.main[parts.main_index("COD")][4:]
    siz = parts.main[parts.main_index("SIZ")][4:]
    ncomp = struct.unpack(">H", siz[34:36])[0]
    out = []
    for c in range(ncomp):
        comp = struct.pack(">B", c) if ncomp < 257 else struct.pack(">H", c)
        out.append(marker_segment(0xFF53, comp + bytes([cod[0] & 1]) + cod[5:]))
    return out


def qcc_segments(parts):
    qcd = parts.main[parts.main_index("QCD")][4:]
    siz = parts.main[parts.main_index("SIZ")][4:]
    ncomp = struct.unpack(">H", siz[34:36])[0]
    return [marker_segment(0xFF5D, (struct.pack(">B", c) if ncomp < 257 else struct.pack(">H", c)) + qcd)
            for c in range(ncomp)]


def derive_coc(data, args, ctx=None):
    """A COD that is wrong for every component, and a COC for each that is right (A.6.2).
    The argument names the COD parameter that is made wrong (see decoy_cod)."""
    parts = Parts(data)
    i = parts.main_index("COD")
    segs = coc_segments(parts)
    parts.main[i] = decoy_cod(parts.main[i], args[0] if args else "cblk")
    for seg in reversed(segs):
        parts.insert_main("QCD", "COC", seg)
    return parts.build()


def derive_qcc(data, args, ctx=None):
    """A QCD that is wrong for every component, and a QCC for each that is right (A.6.5)."""
    parts = Parts(data)
    i = parts.main_index("QCD")
    segs = qcc_segments(parts)
    parts.main[i] = decoy_qcd(parts.main[i])
    for seg in reversed(segs):
        parts.insert_main("QCD", "QCC", seg)
    return parts.build()


def derive_tph(data, args, ctx=None):
    """Coding parameters in the tile-part header, overriding a main header that is wrong.

    The first argument names what moves: cod, qcd, coc, qcc, poc or com. With
    cod or qcd the first tile-part of every tile carries the real segment;
    with coc or qcc it carries one per component. A second argument names the
    COD parameter the main header gets wrong (see decoy_cod)."""
    parts = Parts(data)
    what = args[0] if args else "cod"
    if what in ("cod", "coc"):
        i = parts.main_index("COD")
        real = [parts.main[i]] if what == "cod" else coc_segments(parts)
        parts.main[i] = decoy_cod(parts.main[i], args[1] if len(args) > 1 else "cblk")
        name = what.upper()
    elif what in ("qcd", "qcc"):
        i = parts.main_index("QCD")
        real = [parts.main[i]] if what == "qcd" else qcc_segments(parts)
        parts.main[i] = decoy_qcd(parts.main[i])
        name = what.upper()
    elif what == "poc":
        i = parts.main_index("POC")
        real = [parts.main.pop(i)]
        parts.names.pop(i)
        name = "POC"
    elif what == "com":
        real, name = [marker_segment(0xFF64, b"\x00\x01" + b"a comment in a tile-part header")], "COM"
    else:
        raise Broken(f"derive tph: {what!r} is not cod, qcd, coc, qcc, poc or com")
    targets = parts.tileparts if what == "com" else parts.first_parts()
    for tp in targets:
        tp["header"] = real + tp["header"]
        tp["names"] = [name] * len(real) + tp["names"]
    return parts.build()


def derive_crg(data, args, ctx=None):
    """A CRG segment: each component registered half a sample right and down (A.9.1)."""
    parts = Parts(data)
    siz = parts.main[parts.main_index("SIZ")][4:]
    ncomp = struct.unpack(">H", siz[34:36])[0]
    parts.insert_main("QCD", "CRG", marker_segment(0xFF63, struct.pack(">HH", 0x8000, 0x8000) * ncomp))
    return parts.build()


def derive_reserved(data, args, ctx=None):
    """A marker from the range 0xFF30 to 0xFF3F, which has no length and no parameters (A.1)."""
    parts = Parts(data)
    code = int(args[0], 0) if args else 0xFF30
    parts.insert_main("QCD", "0x%04X" % code, struct.pack(">H", code))
    return parts.build()


def packet_lengths(tp):
    """The packet lengths a tile-part's PLT segments list (A.7.3).

    The segments of a header are one list "concatenated, in the order of
    increasing Zplt", which need not be the order they are written in."""
    out = []
    segs = [seg for seg, name in zip(tp["header"], tp["names"]) if name == "PLT"]
    for seg in sorted(segs, key=lambda seg: seg[4]):
        v = 0
        for b in seg[5:]:
            v = (v << 7) | (b & 0x7F)
            if not b & 0x80:
                out.append(v)
                v = 0
    return out


def encode_lengths(lengths):
    out = bytearray()
    for v in lengths:
        groups = [v & 0x7F]
        v >>= 7
        while v:
            groups.append(v & 0x7F)
            v >>= 7
        for k, g in enumerate(reversed(groups)):
            out.append(g | (0x80 if k < len(groups) - 1 else 0))
    return bytes(out)


def derive_plm(data, args, ctx=None):
    """The packet lengths of every tile-part gathered into a PLM in the main header (A.7.2).

    The lengths are the ones the file's own PLT segments give, which stay in
    place. One Nplm and its Iplm bytes per tile-part, in codestream order."""
    parts = Parts(data)
    body = bytearray([0])
    for tp in parts.tileparts:
        info = encode_lengths(packet_lengths(tp))
        if not info:
            raise Broken("derive plm needs a codestream with PLT segments (opj_compress -PLT)")
        if len(info) > 255:
            raise Broken("derive plm: a tile-part needs more than the 255 bytes one Nplm can count")
        body += bytes([len(info)]) + info
    parts.insert_main("QCD", "PLM", marker_segment(0xFF57, bytes(body)))
    return parts.build()


def split_packets(body):
    """A tile-part body cut at its SOP markers into (SOP segment, packet header, packet body).

    This needs SOP before every packet and EPH after every packet header,
    which is what makes the boundaries findable without decoding one: bit
    stuffing keeps 0xFF91 and 0xFF92 out of everything else."""
    out, i = [], 0
    while i < len(body):
        if body[i:i + 4] != b"\xff\x91\x00\x04":
            raise Broken("derive ppt/ppm needs SOP before every packet (opj_compress -SOP -EPH)")
        j = body.find(b"\xff\x91\x00\x04", i + 6)
        if j < 0:
            j = len(body)
        e = body.find(b"\xff\x92", i + 6, j)
        if e < 0:
            raise Broken("derive ppt/ppm needs EPH after every packet header (opj_compress -SOP -EPH)")
        out.append((body[i:i + 6], body[i + 6:e + 2], body[e + 2:j]))
        i = j
    return out


def derive_sopsome(data, args, ctx=None):
    """An SOP segment in front of some packets only.

    "If SOP marker segments are allowed (by signalling in the COD marker
    segment, see A.6.1), each packet in any given tile-part may or may not be
    appended with an SOP marker segment. However, whether or not the SOP
    marker segment is used, the count in the Nsop is incremented for each
    packet" (A.8.1). So the segments that stay keep their numbers and the
    file says what it said. The argument is 2 or 3 for the segment of every
    second or third packet of a tile-part, first for that of its first packet
    alone, none for no segment at all."""
    rule = args[0] if args else "2"
    if rule == "first":
        keep = lambda k: k == 0
    elif rule == "none":
        keep = lambda k: False
    else:
        keep = lambda k, n=int(rule): k % n == 0
    parts = Parts(data)
    if "TLM" in parts.names or any("PLT" in tp["names"] for tp in parts.tileparts):
        raise Broken("derive sopsome: a TLM or PLT would go stale; write the file without")
    for tp in parts.tileparts:
        packets = split_packets(tp["body"])
        tp["body"] = b"".join((sop if keep(k) else b"") + head + rest for k, (sop, head, rest) in enumerate(packets))
    return parts.build()


def derive_ppt(data, args, ctx=None):
    """Every packet header moved out of the packet stream into PPT segments (A.7.5).

    The headers of a tile-part, each with its EPH, go into its tile-part
    header in order; what stays behind is each packet's SOP and its body."""
    parts = Parts(data)
    for tp in parts.tileparts:
        packets = split_packets(tp["body"])
        headers = b"".join(h for _, h, _ in packets)
        tp["body"] = b"".join(sop + rest for sop, _, rest in packets)
        segs = [marker_segment(0xFF61, bytes([z]) + headers[k:k + 65000])
                for z, k in enumerate(range(0, max(len(headers), 1), 65000))]
        tp["header"] += segs
        tp["names"] += ["PPT"] * len(segs)
    return parts.build()


def derive_ppm(data, args, ctx=None):
    """Every packet header moved into PPM segments in the main header (A.7.4).

    For each tile-part, in codestream order: Nppm, the number of bytes of
    packet headers it has, and then those bytes."""
    parts = Parts(data)
    blob = bytearray()
    for tp in parts.tileparts:
        packets = split_packets(tp["body"])
        headers = b"".join(h for _, h, _ in packets)
        tp["body"] = b"".join(sop + rest for sop, _, rest in packets)
        blob += struct.pack(">I", len(headers)) + headers
    if len(blob) > 65000:
        raise Broken("derive ppm: the headers need more than one PPM segment, which this does not write")
    parts.insert_main("QCD", "PPM", marker_segment(0xFF60, b"\x00" + bytes(blob)))
    return parts.build()


def derive_interleave(data, args, ctx=None):
    """The tile-parts of different tiles interleaved: every tile's first part, then every tile's second."""
    parts = Parts(data)
    if len({tp["isot"] for tp in parts.tileparts}) < 2 or len({tp["tpsot"] for tp in parts.tileparts}) < 2:
        raise Broken("derive interleave needs several tiles of several tile-parts each")
    parts.tileparts.sort(key=lambda tp: (tp["tpsot"], tp["isot"]))
    # TLM lists tile-parts in codestream order, so a file that has one would
    # now describe another file. Drop it; nothing requires it.
    for name in ("TLM",):
        while name in parts.names:
            i = parts.names.index(name)
            parts.main.pop(i)
            parts.names.pop(i)
    return parts.build()


def derive_tporder(data, args, ctx=None):
    """The first two tile-parts of the first tile, written in the other order.

    A tile's tile-parts "shall appear in the codestream in this order", the
    order of TPsot from zero (A.4.2), so the result is not a codestream a
    decoder has to read. The file's writer says what it is (see oracle_file):
    both references refuse it."""
    if ctx is not None:
        ctx["judge"] = "writer"
    parts = Parts(data)
    tile = parts.tileparts[0]["isot"]
    mine = [i for i, tp in enumerate(parts.tileparts) if tp["isot"] == tile]
    if len(mine) < 2:
        raise Broken("derive tporder needs a tile of two tile-parts or more")
    a, b = mine[0], mine[1]
    parts.tileparts[a], parts.tileparts[b] = parts.tileparts[b], parts.tileparts[a]
    return parts.build()


def derive_pltswap(data, args, ctx=None):
    """Every tile-part's PLT cut into two segments, the second written first.

    The segments of a header are one list, "concatenated, in the order of
    increasing Zplt" (A.7.3), so the file says what it said: the segment with
    Zplt 1, which has the later lengths, comes before the one with Zplt 0 in
    the header and after it in the list. Each is cut after a completed
    length, as the same clause requires."""
    parts = Parts(data)
    if "TLM" in parts.names:
        raise Broken("derive pltswap: the tile-parts grow by a segment header, and a TLM would go stale")
    for tp in parts.tileparts:
        at = [i for i, name in enumerate(tp["names"]) if name == "PLT"]
        if len(at) != 1:
            raise Broken("derive pltswap needs one PLT segment in every tile-part header (opj_compress -PLT)")
        body = tp["header"][at[0]][5:]
        ends = [i + 1 for i, b in enumerate(body) if not b & 0x80]
        if len(ends) < 2:
            raise Broken("derive pltswap: a PLT segment of one length cannot be cut in two")
        cut = ends[len(ends) // 2 - 1]
        tp["header"][at[0]:at[0] + 1] = [marker_segment(0xFF58, b"\x01" + body[cut:]),
                                         marker_segment(0xFF58, b"\x00" + body[:cut])]
        tp["names"][at[0]:at[0] + 1] = ["PLT", "PLT"]
    return parts.build()


def derive_psot0(data, args, ctx=None):
    """Psot = 0 in the last tile-part, meaning it runs to the EOC marker (A.4.2)."""
    parts = Parts(data)
    parts.tileparts[-1]["psot0"] = True
    return parts.build()


def derive_tnsot0(data, args, ctx=None):
    """TNsot = 0 in every tile-part: the number of tile-parts of the tile is not given (A.4.2)."""
    parts = Parts(data)
    for tp in parts.tileparts:
        tp["tnsot"] = 0
    return parts.build()


def box(typ, body, form=""):
    """One box. form 'xl' writes the 64-bit length, 'zero' the length that means to end of file."""
    typ = typ.encode("latin-1")
    if form == "xl":
        return struct.pack(">I4sQ", 1, typ, len(body) + 16) + body
    if form == "zero":
        return struct.pack(">I4s", 0, typ) + body
    return struct.pack(">I4s", len(body) + 8, typ) + body


def tiny_icc(gray):
    """A minimal ICC profile of the kind I.5.3.3 calls restricted: a monochrome or
    three-component matrix input profile. The tags hold plausible values; what is
    under test is whether the profile arrives, byte for byte."""
    def tag_xyz(x, y, z):
        return b"XYZ \x00\x00\x00\x00" + struct.pack(">iii", int(x * 65536), int(y * 65536), int(z * 65536))

    def tag_curve(gamma):
        return b"curv\x00\x00\x00\x00" + struct.pack(">IH", 1, int(gamma * 256)) + b"\x00\x00"

    def tag_text(text):
        return b"desc\x00\x00\x00\x00" + struct.pack(">I", len(text) + 1) + text.encode() + b"\x00" + b"\x00" * 79
    tags = [(b"desc", tag_text("go-jpeg2000 capability probe")), (b"wtpt", tag_xyz(0.9642, 1.0, 0.8249))]
    if gray:
        tags.append((b"kTRC", tag_curve(2.2)))
    else:
        tags += [(b"rXYZ", tag_xyz(0.4361, 0.2225, 0.0139)), (b"gXYZ", tag_xyz(0.3851, 0.7169, 0.0971)),
                 (b"bXYZ", tag_xyz(0.1431, 0.0606, 0.7141)), (b"rTRC", tag_curve(2.2)),
                 (b"gTRC", tag_curve(2.2)), (b"bTRC", tag_curve(2.2))]
    table, blob, offset = b"", b"", 128 + 4 + 12 * len(tags)
    for sig, body in tags:
        body += b"\x00" * (-len(body) % 4)
        table += sig + struct.pack(">II", offset, len(body))
        blob += body
        offset += len(body)
    header = bytearray(128)
    header[4:8] = b"gJ2K"
    header[8:12] = b"\x02\x20\x00\x00"
    header[12:16] = b"scnr"
    header[16:20] = b"GRAY" if gray else b"RGB "
    header[20:24] = b"XYZ "
    header[36:40] = b"acsp"
    header[68:80] = struct.pack(">iii", int(0.9642 * 65536), 65536, int(0.8249 * 65536))
    profile = bytes(header) + struct.pack(">I", len(tags)) + table + blob
    return struct.pack(">I", len(profile)) + profile[4:]


def derive_jp2(data, args, ctx=None):
    """Wrap a codestream in a JP2 file whose boxes are chosen by the arguments (Annex I).

      enumcs=N     the enumerated colorspace of the colr box (default 17 or 16)
      icc=1        a restricted ICC profile in place of an enumeration (method 2)
      colr2=N      a second colr box, naming EnumCS N, which a reader is to ignore (I.5.3.3)
      bpcc=1       ihdr BPC = 255 and a bpcc box giving each component's depth
      unkc=1       ihdr UnkC = 1: the colorspace is not known
      ipr=1        ihdr IPR = 1 and a jp2i box
      cdef=a:b:c,...  a channel definition box: channel, type, association
      pclr=1       a palette of 256 RGB entries and the cmap that applies it
      pclr=N       the same of the first N of them, so that a sample of N or more is no index of it
      res=1        a resolution superbox with capture and display resolutions
      xml=1 uuid=1 uinf=1   those boxes, between the header and the codestream
      unknown=1    a box of a type no part of the standard defines
      jp2c=xl      the codestream box with a 64-bit length; jp2c=zero, with length 0
      trailer=1    a box after the codestream
      brand=jpx    the ftyp brand, with jp2 kept in the compatibility list
    """
    if data[4:8] == b"jP  ":
        raise Broken("derive jp2 wraps a raw codestream")
    opt = dict(a.split("=", 1) for a in args)
    cs = Codestream(data)
    siz = cs.segment("SIZ").body
    x1, y1, x0, y0 = struct.unpack(">IIII", siz[2:18])
    ncomp = struct.unpack(">H", siz[34:36])[0]
    ssiz = [siz[36 + 3 * c] for c in range(ncomp)]
    mixed = len(set(ssiz)) > 1 or opt.get("bpcc") == "1"
    ihdr = struct.pack(">IIHBBBB", y1 - y0, x1 - x0, ncomp, 255 if mixed else ssiz[0], 7,
                       int(opt.get("unkc", 0)), int(opt.get("ipr", 0)))
    inner = box("ihdr", ihdr)
    if mixed:
        inner += box("bpcc", bytes(ssiz))
    entries = {"1": 256}.get(opt.get("pclr"), int(opt.get("pclr", 0)))
    channels = 3 if entries else ncomp
    if opt.get("icc") == "1":
        inner += box("colr", b"\x02\x00\x00" + tiny_icc(channels < 3))
    else:
        enumcs = int(opt.get("enumcs", 17 if channels < 3 else 16))
        inner += box("colr", b"\x01\x00\x00" + struct.pack(">I", enumcs))
    if opt.get("colr2"):
        inner += box("colr", b"\x01\x00\x00" + struct.pack(">I", int(opt["colr2"])))
    if entries:
        rows = b"".join(bytes([(i * 7) & 255, (i * 13) & 255, 255 - i]) for i in range(entries))
        inner += box("pclr", struct.pack(">HB", entries, 3) + b"\x07\x07\x07" + rows)
        inner += box("cmap", b"".join(struct.pack(">HBB", 0, 1, col) for col in range(3)))
    if opt.get("cdef"):
        rows = [tuple(int(v) for v in row.split(":")) for row in opt["cdef"].split(",")]
        inner += box("cdef", struct.pack(">H", len(rows)) + b"".join(struct.pack(">HHH", *row) for row in rows))
    if opt.get("res") == "1":
        resc = box("resc", struct.pack(">HHHHbb", 300, 1, 300, 1, 2, 2))
        resd = box("resd", struct.pack(">HHHHbb", 72, 1, 72, 1, 2, 2))
        inner += box("res ", resc + resd)
    brand = opt.get("brand", "jp2").ljust(4).encode()
    compat = brand + (b"jp2 " if brand != b"jp2 " else b"")
    out = box("jP  ", b"\r\n\x87\n") + box("ftyp", brand + b"\x00\x00\x00\x00" + compat) + box("jp2h", inner)
    if opt.get("ipr") == "1":
        out += box("jp2i", b"rights: none asserted, this is a probe")
    if opt.get("xml") == "1":
        out += box("xml ", b'<?xml version="1.0"?><probe>go-jpeg2000</probe>')
    if opt.get("uuid") == "1":
        out += box("uuid", bytes(range(16)) + b"payload of a uuid box")
    if opt.get("uinf") == "1":
        ulst = box("ulst", struct.pack(">H", 1) + bytes(range(16)))
        url = box("url ", b"\x00\x00\x00\x00" + b"https://example.invalid/probe\x00")
        out += box("uinf", ulst + url)
    if opt.get("unknown") == "1":
        out += box("zzzz", b"a box of no defined type")
    if opt.get("trailer") == "1" and opt.get("jp2c") != "zero":
        return out + box("jp2c", data, opt.get("jp2c", "")) + box("xml ", b"<after/>")
    return out + box("jp2c", data, opt.get("jp2c", ""))


def derive_merge(data, args, ctx=None):
    """Two one-component codestreams joined into one of two components that are coded differently.

    Both have to be in CPRL order with one tile: the component is then the
    outermost loop of the progression (B.12.1.5), so the packets of the joined
    image are the first file's followed by the second's, untouched. The first
    file's COD and QCD stay as the defaults and the second's become a COC and
    a QCC for component 1, which is the only way the standard has of saying
    that two components differ in decomposition levels, code-block size or
    style, wavelet, precincts or quantization (A.6.2, A.6.5).

    The arguments are the second file's probe: a fixture and the writer's
    options, for the same tool that wrote the first."""
    other, planes = ctx["encode"](args)
    a, b = Parts(data), Parts(other)
    for parts in (a, b):
        siz = parts.main[parts.main_index("SIZ")][4:]
        cod = parts.main[parts.main_index("COD")][4:]
        if struct.unpack(">H", siz[34:36])[0] != 1 or len(parts.tileparts) != 1:
            raise Broken("derive merge joins codestreams of one component and one tile-part")
        if cod[1] != 4:
            raise Broken("derive merge needs both codestreams in CPRL order (-p CPRL, -prog_order CPRL)")
        if cod[0] & 6:
            raise Broken("derive merge cannot renumber SOP markers; write the files without them")
    siz_a = bytearray(a.main[a.main_index("SIZ")][4:])
    siz_b = b.main[b.main_index("SIZ")][4:]
    cod_a, cod_b = a.main[a.main_index("COD")][4:], b.main[b.main_index("COD")][4:]
    if siz_a[2:34] != siz_b[2:34] or cod_a[2:4] != cod_b[2:4]:
        raise Broken("derive merge needs the two codestreams to agree on image size, tiling and layer count")
    siz_a[34:36] = struct.pack(">H", 2)
    a.main[a.main_index("SIZ")] = marker_segment(0xFF51, bytes(siz_a) + siz_b[36:39])
    cod = bytearray(cod_a)
    cod[4] = 0   # no component transform across two components
    a.main[a.main_index("COD")] = marker_segment(0xFF52, bytes(cod))
    qcd_b = b.main[b.main_index("QCD")][4:]
    a.insert_main("QCD", "QCC", marker_segment(0xFF5D, b"\x01" + qcd_b))
    a.insert_main("QCD", "COC", marker_segment(0xFF53, b"\x01" + bytes([cod_b[0] & 1]) + cod_b[5:]))
    a.tileparts[0]["body"] += b.tileparts[0]["body"]
    ctx["expect"] = ctx["first"] + planes
    return a.build()


def derive_unknown(data, args, ctx=None):
    """A marker segment of a type no part of the standard defines, with a length, in the main header."""
    parts = Parts(data)
    code = int(args[0], 0) if args else 0xFF6F
    parts.insert_main("QCD", "0x%04X" % code, marker_segment(code, b"not a known marker segment"))
    return parts.build()


def derive_combinary(data, args, ctx=None):
    """A COM segment with Rcom = 0: binary data, here bytes that are not text (A.9.2)."""
    parts = Parts(data)
    parts.insert_main("QCD", "COM", marker_segment(0xFF64, b"\x00\x00" + bytes([0xFF, 0x90, 0x00, 0x0A, 0x80, 0x01])))
    return parts.build()


def derive_nlt(data, args, ctx=None):
    """One field of the NLT marker segment changed (ISO/IEC 15444-2 A.3.10).

    The arguments are type=N for Tnlt, bd=N for BDnlt and comp=N for Cnlt.
    ojph_compress writes one form of the segment: type 3, for every component,
    with BDnlt equal to Ssiz. Every other value is reached by this. OpenJPEG
    does not read the marker, and does not read a 32-bit component at all, so
    it cannot judge the result: OpenJPH does (see oracle_file)."""
    if ctx is not None:
        ctx["judge"] = "ojph"
    parts = Parts(data)
    i = parts.main_index("NLT")
    seg = bytearray(parts.main[i])
    if len(seg) != 8:
        raise Broken(f"derive nlt: the NLT segment is {len(seg)} bytes with its marker, not the 8 of a segment without parameters")
    for arg in args:
        key, _, value = arg.partition("=")
        try:
            v = int(value, 0)
        except ValueError:
            raise Broken(f"derive nlt: {arg!r} is not type=N, bd=N or comp=N")
        if key == "type":
            seg[7] = v
        elif key == "bd":
            seg[6] = v
        elif key == "comp":
            seg[4:6] = struct.pack(">H", v)
        else:
            raise Broken(f"derive nlt: {arg!r} is not type=N, bd=N or comp=N")
    parts.main[i] = bytes(seg)
    return parts.build()


def derive_qcdexp(data, args, ctx=None):
    """Every exponent of the main header's QCD raised by the argument (T.800 A.6.4).

    That raises every subband's M_b by as much (Equation E-2) and changes
    nothing else. In an HT codestream it moves the end of every cleanup pass
    up by that many bit-planes, which no installed encoder does by itself:
    ojph_compress codes every block down to the lowest. The file's writer
    judges the result (see oracle_file): OpenJPH for the file this was first
    used on, which OpenJPEG decodes to something else again.

    A second argument names one subband, in the QCD's own order (LL, then HL,
    LH and HH of each resolution from the lowest), and only its exponent is
    changed. Lowering an exponent takes bit-planes away: a code-block keeps
    the number of missing ones its packet header gives it, and M_b less that
    is what it has left (B.10.5), down to none and below. What the file is
    then is for whoever wrote it to say."""
    if ctx is not None:
        ctx["judge"] = "writer"
    try:
        delta = int(args[0], 0)
        only = int(args[1], 0) if len(args) > 1 else None
    except (IndexError, ValueError):
        raise Broken("derive qcdexp takes the amount to add to each exponent, and optionally the one subband to add it to")
    parts = Parts(data)
    i = parts.main_index("QCD")
    body = bytearray(parts.main[i][4:])
    style = body[0] & 0x1F
    if style == 0:
        fields = [(k, 1) for k in range(1, len(body))]
    elif style == 2:
        fields = [(k, 2) for k in range(1, len(body) - 1, 2)]
    else:
        raise Broken(f"derive qcdexp: QCD style {style} holds one exponent, not one a subband")
    if only is not None:
        if not 0 <= only < len(fields):
            raise Broken(f"derive qcdexp: the QCD has {len(fields)} subbands, not one numbered {only}")
        fields = [fields[only]]
    for k, size in fields:
        e = (body[k] >> 3) + delta
        if not 0 <= e < 32:
            raise Broken("derive qcdexp: an exponent would leave its five bits")
        body[k] = (e << 3) | (body[k] & 7)
    parts.main[i] = marker_segment(0xFF5C, bytes(body))
    return parts.build()


def derive_codsty(data, args, ctx=None):
    """Bits set in the COD's code-block style that the coded data does not depend on.

    The argument is the mask to set. 0x80 on an HT codestream declares that HT
    and Part 1 code-blocks may be mixed (ISO/IEC 15444-15 A.4) in a file where
    every block is in fact HT, which is a legal thing to declare."""
    parts = Parts(data)
    i = parts.main_index("COD")
    body = bytearray(parts.main[i][4:])
    body[8] |= int(args[0], 0)
    parts.main[i] = marker_segment(0xFF52, bytes(body))
    return parts.build()


def derive_qderived(data, args, ctx=None):
    """An expounded QCD rewritten as a derived one (Sqcd style 1).

    With no decomposition there is one subband and so one step size, and
    "derived from the LL band's" and "given for every band" are the same
    statement (E.1, Equation E-5). The file is then the same image.

    With the argument "steps" the file has decompositions, and the subbands
    above LL are read with other steps than they were quantized with. That is
    a codestream of another image, near the first one, and OpenJPEG's decode
    of it is what this library is held to."""
    parts = Parts(data)
    cod = parts.main[parts.main_index("COD")][4:]
    i = parts.main_index("QCD")
    body = bytearray(parts.main[i][4:])
    steps = args == ["steps"]
    if body[0] & 0x1F != 2 or (cod[5] != 0) != steps:
        raise Broken("derive qderived needs an irreversible codestream with no decomposition levels (-I -n 1), and derive qderived steps one with some")
    if steps:
        ctx["judge"] = "writer"
    body[0] = (body[0] & 0xE0) | 1
    parts.main[i] = marker_segment(0xFF5C, bytes(body[:3]))
    return parts.build()


def derive_cap(data, args, ctx=None):
    """A CAP segment in a codestream whose code-blocks are all Part 1.

    Pcap announces Part 15 and Ccap15 says that HT code-blocks may be there
    (T.814 Table A.2). A decoder has to take the block coder from each COD and
    COC, not from the presence of CAP."""
    parts = Parts(data)
    parts.insert_main("SIZ", "CAP", marker_segment(0xFF50, struct.pack(">IH", 0x00020000, 0x8000)))
    return parts.build()


def derive_tilesize(data, args, ctx=None):
    """XTsiz and YTsiz set to a number that still makes one tile of the image (Table A.9)."""
    parts = Parts(data)
    i = parts.main_index("SIZ")
    seg = bytearray(parts.main[i])
    seg[22:30] = struct.pack(">II", int(args[0]), int(args[0]))
    parts.main[i] = bytes(seg)
    return parts.build()


def derive_signed(data, args, ctx=None):
    """One component declared signed: the sign bit of its Ssiz set, and nothing else.

    A signed component differs from an unsigned one only in that no DC level
    shift is undone (G.1), so the same coded data now stands for each sample
    less half the range, and that is what the control expects OpenJPEG to
    decode. It is how a signed 8-bit file is had without opj_compress's raw
    reader, which takes a signed 8-bit sample through plain char and so reads
    it as unsigned on Linux arm64. The argument is the component, 0 if absent."""
    parts = Parts(data)
    comp = int(args[0]) if args else 0
    i = parts.main_index("SIZ")
    body = bytearray(parts.main[i][4:])
    ncomp = struct.unpack(">H", body[34:36])[0]
    if comp >= ncomp or body[36 + 3 * comp] & 0x80:
        raise Broken("derive signed needs an unsigned component to declare signed")
    depth = (body[36 + 3 * comp] & 0x7F) + 1
    body[36 + 3 * comp] |= 0x80
    parts.main[i] = marker_segment(0xFF51, bytes(body))
    planes = list(ctx["expect"] or ctx["first"])
    src = planes[comp]
    planes[comp] = Plane(src.w, src.h, depth, True, [v - (1 << (depth - 1)) for v in src.data], src.dx, src.dy)
    ctx["expect"] = planes
    return parts.build()


def derive_pocmain(data, args, ctx=None):
    """The POC segment moved from the first tile-part header into the main header (A.6.6).
    For an image of one tile the two places say the same thing."""
    parts = Parts(data)
    if len({tp["isot"] for tp in parts.tileparts}) != 1:
        raise Broken("derive pocmain needs a codestream of one tile")
    moved = False
    for tp in parts.tileparts:
        while "POC" in tp["names"]:
            i = tp["names"].index("POC")
            seg = tp["header"].pop(i)
            tp["names"].pop(i)
            if not moved:
                parts.insert_main("QCD", "POC", seg)
                moved = True
    if not moved:
        raise Broken("derive pocmain: no POC in a tile-part header to move")
    return parts.build()


def derive_other(data, args, ctx=None):
    """A codestream that uses a part of the standard no installed tool writes, built from its text.

    The arguments are the edits, in order: rsiz=N; seg=CODE:HEX, a marker
    segment behind the QCD, and sizseg=CODE:HEX, one behind the SIZ, HEX being
    what follows its length; cod=I:V and qcd=I:V, byte I of what follows the
    length set to V; codtail=HEX, bytes added to the COD.

    No decoder here reads these features, and one that decodes the file has
    read it as if they were not there, so the text is the only judge: the file
    is to be refused, by name."""
    if ctx is not None:
        ctx["judge"] = "text"
    parts = Parts(data)

    def patch(name, code, f):
        i = parts.main_index(name)
        body = bytearray(parts.main[i][4:])
        f(body)
        parts.main[i] = marker_segment(code, bytes(body))
    for arg in args:
        key, _, value = arg.partition("=")
        first, _, rest = value.partition(":")
        if key == "rsiz":
            patch("SIZ", 0xFF51, lambda b: b.__setitem__(slice(0, 2), struct.pack(">H", int(value, 0))))
        elif key in ("seg", "sizseg"):
            code = int(first, 16)
            parts.insert_main("QCD" if key == "seg" else "SIZ", MARKERS.get(code, "0x%04X" % code),
                              marker_segment(code, bytes.fromhex(rest)))
        elif key in ("cod", "qcd"):
            patch(key.upper(), 0xFF52 if key == "cod" else 0xFF5C, lambda b: b.__setitem__(int(first), int(rest, 0)))
        elif key == "codtail":
            patch("COD", 0xFF52, lambda b: b.extend(bytes.fromhex(value)))
        else:
            raise Broken(f"derive other: {arg!r} is not an edit it makes")
    return parts.build()


def derive_deep(data, args, ctx=None):
    """The image times 2^k: M_b and the depth of an 8-bit file with one subband both raised by k.

    The argument is k. Every coefficient stands k bit-planes higher and no
    coded byte changes (T.800 E.1), in each component the file has. At depths
    opj_decompress reads it agrees; past those no tool here is a judge, and
    the file is to be refused."""
    if ctx is not None:
        ctx["judge"] = "text"
    k = int(args[0])
    parts = Parts(data)
    i, q = parts.main_index("SIZ"), parts.main_index("QCD")
    siz, qcd = bytearray(parts.main[i][4:]), parts.main[q][4:]
    if len(qcd) != 2 or qcd[0] & 0x1F:
        raise Broken("derive deep needs a reversible codestream with no decomposition levels (-n 1)")
    mb = (qcd[0] >> 5) + (qcd[1] >> 3) - 1 + k
    guard = max(2, mb - 30)
    for c in range(struct.unpack(">H", siz[34:36])[0]):
        siz[36 + 3 * c] += k
    parts.main[i] = marker_segment(0xFF51, bytes(siz))
    parts.main[q] = marker_segment(0xFF5C, bytes([guard << 5, (mb + 1 - guard) << 3]))
    return parts.build()


def derive_family(data, args, ctx=None):
    """A codestream in a file of the JP2 family other than JP2, laid out from its text.

    two: a JPX file of two codestreams (T.801 Annex M); comp: a JPX file with
    a composition; jpm: a JPM page (15444-6); mj2: a Motion JPEG 2000 file
    (T.802). None lists jp2 as compatible, so none says a JP2 reader reads it
    rightly, and each is to be refused. jph is a JPH file (T.814 Annex D),
    which is one image and is judged as any other derived file is."""
    what = args[0]
    if ctx is not None and what != "jph":
        ctx["judge"] = "text"
    wrapped = derive_jp2(data, ["brand=" + {"mj2": "mjp2", "jpm": "jpm", "jph": "jph"}.get(what, "jpx")])
    # derive_jp2 keeps jp2 in the list; take it out.
    end = 12 + struct.unpack(">I", wrapped[12:16])[0]
    ftyp = box("ftyp", wrapped[20:end].replace(b"jp2 ", b""))
    head, tail = wrapped[:12] + ftyp, wrapped[end:]
    if what == "two":
        return head + tail + box("jp2c", data)
    if what == "comp":
        return head + box("comp", b"") + tail
    if what == "mj2":
        return head + box("mdat", box("jp2c", data) * 2)
    if what in ("jpm", "jph"):
        return head + tail
    raise Broken(f"derive family: no file called {what!r}")


DERIVE = {"other": derive_other, "deep": derive_deep, "family": derive_family,
          "signed": derive_signed, "codsty": derive_codsty, "qderived": derive_qderived, "cap": derive_cap, "tilesize": derive_tilesize, "unknown": derive_unknown, "combinary": derive_combinary, "pocmain": derive_pocmain, "merge": derive_merge, "coc": derive_coc, "qcc": derive_qcc, "tph": derive_tph, "crg": derive_crg,
          "reserved": derive_reserved, "plm": derive_plm, "ppt": derive_ppt, "ppm": derive_ppm,
          "interleave": derive_interleave, "psot0": derive_psot0, "tnsot0": derive_tnsot0, "jp2": derive_jp2,
          "tporder": derive_tporder, "pltswap": derive_pltswap, "sopsome": derive_sopsome,
          "nlt": derive_nlt, "qcdexp": derive_qcdexp}




# --------------------------------------------------------------------------
# Is the list still the outside list?
# --------------------------------------------------------------------------
#
# Three things have to stay covered: the options the installed tools print,
# OpenJPEG's public header, and everything this package exports. A record
# names what it covers in its "covers" field, as a comma-separated list:
#
#   opj_compress -M                 an option of a command-line tool
#   opj_cparameters_t.mode          a field of a struct in openjpeg.h
#   opj_set_decode_area()           a function in openjpeg.h
#   OPJ_PROFILE_IMF_2K              a constant in openjpeg.h
#   Options.TileSize, DecodeFloat   an identifier this package exports
#
# "*" stands for any run of characters, so one record can cover a group
# (opj_cparameters_t.jpwl_*).

def covers_of(records):
    out = {}
    for rec in records:
        for tok in rec["covers"].split(","):
            tok = tok.strip()
            if tok:
                out.setdefault(tok, []).append(rec["id"])
    return out


def covered(token, patterns):
    if token in patterns:
        return True
    for p in patterns:
        if "*" in p and re.fullmatch(".*".join(re.escape(part) for part in p.split("*")), token):
            return True
    return False


def tool_options(name):
    """The options a tool prints in its help, as it is installed here."""
    if name.startswith("opj"):
        _, text = run([name, "-h"])
        return sorted(set(re.findall(r"^ {0,2}-([A-Za-z][\w-]*)", text, re.M))), text
    _, text = run([name])
    return sorted(set(re.findall(r"^ -(\w+)", text, re.M))), text


def go_exports():
    """Every identifier the root package exports: functions, types, their fields and
    methods, constants and variables."""
    names = set()
    for path in sorted(glob.glob(os.path.join(REPO, "*.go"))):
        if path.endswith("_test.go"):
            continue
        with open(path) as fh:
            src = fh.read()
        if re.search(r"^//go:build ignore", src, re.M):
            continue
        names.update(re.findall(r"^func ([A-Z]\w*)\(", src, re.M))
        for recv, meth in re.findall(r"^func \(\w+ \*?([A-Z]\w*)\) ([A-Z]\w*)\(", src, re.M):
            names.add(f"{recv}.{meth}")
        for name, body in re.findall(r"^type ([A-Z]\w*) struct \{\n(.*?)^\}", src, re.M | re.S):
            for ln in body.split("\n"):
                m = re.match(r"\t([A-Z]\w*(?:, [A-Z]\w*)*)\s", ln)
                if m:
                    names.update(f"{name}.{x.strip()}" for x in m.group(1).split(","))
        names.update(re.findall(r"^type ([A-Z]\w*) ", src, re.M))
        for block in re.findall(r"^(?:const|var) \(\n(.*?)^\)", src, re.M | re.S):
            names.update(re.findall(r"^\t([A-Z]\w*)\b", block, re.M))
        names.update(re.findall(r"^(?:const|var) ([A-Z]\w*)\b", src, re.M))
    return names


def header_tokens(text):
    """What openjpeg.h declares to a caller: struct fields, functions, enumerators and constants."""
    text = re.sub(r"/\*.*?\*/", " ", text, flags=re.S)
    text = re.sub(r"//[^\n]*", " ", text)
    tokens = set()
    for body, name in re.findall(r"typedef\s+struct\s+\w*\s*\{(.*?)\}\s*(\w+)\s*;", text, re.S):
        for stmt in body.split(";"):
            stmt = " ".join(stmt.split())
            if not stmt or "(" in stmt or stmt.startswith("#"):
                continue
            for decl in stmt.split(","):
                m = re.search(r"(\w+)\s*(?:\[[^\]]*\])*\s*$", decl.strip())
                if m:
                    tokens.add(f"{name}.{m.group(1)}")
    for body, name in re.findall(r"typedef\s+enum\s+\w*\s*\{(.*?)\}\s*(\w+)\s*;", text, re.S):
        tokens.update(re.findall(r"\b([A-Z][A-Z0-9_]+)\b\s*(?:=[^,}]*)?(?:,|$)", body.strip() + ","))
    tokens.update(f"{f}()" for f in re.findall(r"OPJ_API\s+[\w\s\*]+?OPJ_CALLCONV\s+(\w+)\s*\(", text))
    for name in re.findall(r"^#\s*define\s+((?:OPJ|JPWL)_\w+)", text, re.M):
        if not re.fullmatch(r"OPJ_(API|LOCAL|CALLCONV|DEPRECATED\w*|ARG_NOT_USED|TRUE|FALSE|STATIC|EXPORTS|HAVE_\w+"
                            r"|UINT32_SEMANTICALLY_BUT_INT32|\w*_H|IS_DEFINED\w*)", name):
            tokens.add(name)
    tokens.update(re.findall(r"typedef\s+[\w\s\*]+\(\s*\*\s*(\w+)\s*\)", text))
    return tokens


def find_header():
    cands = [os.environ.get("OPENJPEG_H")]
    try:
        inc = subprocess.run(["pkg-config", "--variable=includedir", "libopenjp2"], capture_output=True, text=True).stdout.strip()
        cands.append(os.path.join(inc, "openjpeg.h") if inc else None)
    except OSError:
        pass
    for pat in ("/usr/include/openjpeg-*/openjpeg.h", "/usr/local/include/openjpeg-*/openjpeg.h",
                "/opt/homebrew/include/openjpeg-*/openjpeg.h"):
        cands += sorted(glob.glob(pat), reverse=True)
    cands.append(os.path.join(REPO, "reference", "openjpeg", "src", "lib", "openjp2", "openjpeg.h"))
    for c in cands:
        if c and os.path.exists(c):
            return c
    return None


def read_snapshot():
    if not os.path.exists(SNAPSHOT):
        return set()
    with open(SNAPSHOT) as fh:
        return {ln.strip() for ln in fh if ln.strip() and not ln.startswith("#")}


def write_snapshot(header):
    with open(header) as fh:
        tokens = header_tokens(fh.read())
    with open(SNAPSHOT, "w") as fh:
        fh.write("# What OpenJPEG's public header, openjpeg.h, declares to a caller: every struct\n"
                 "# field, function, enumerator and constant. Written by\n"
                 "#\n"
                 "#     scripts/capabilities.py --snapshot <path to openjpeg.h>\n"
                 "#\n"
                 "# and checked by every run: each line needs a record in the inventory whose\n"
                 "# \"covers\" field names it, and a header found on the machine may not declare\n"
                 "# anything this list lacks. It is kept here because the gate's machines have\n"
                 "# the tools and not always the header.\n")
        fh.write("\n".join(sorted(tokens)) + "\n")
    print(f"capabilities: {len(tokens)} declarations written to {os.path.relpath(SNAPSHOT, REPO)}")


def static_checks(records, areas, problems):
    """Everything that can be checked without an oracle. Returns the list of problems."""
    problems = list(problems)
    defects = register_defects()
    exports = go_exports()
    tests = go_tests()
    for rec in records:
        rid = rec["id"]
        nums = [int(n) for n in re.findall(r"\d+", rec["defect"])]
        for n in nums:
            if n not in defects:
                problems.append(f"{rid}: names defect {n}, which the register does not hold: there is no "
                                f"defects/{n:03d}.txt")
        for side in ("read", "write"):
            cls = grade_class(rec[side])
            if cls in ("wrong", "crash") and not nums:
                problems.append(f"{rid}: {side} is graded {cls} and carries no defect number; every wrong "
                                "result is a defect, so give it a record in defects/ and name its number")
            if cls == "equivalent":
                for name in re.findall(r"`?([A-Z]\w*(?:\.[A-Z]\w*)?)`?", rec[side].partition(":")[2]):
                    if name not in exports and name.split(".")[0] in {e.split(".")[0] for e in exports}:
                        problems.append(f"{rid}: {side} says equivalent: {name}, which this package does not export")
            for text in (rec[side], rec[side + "-note"], rec["what"], rec["source"], rec["remark"]):
                if "|" in text:
                    problems.append(f"{rid}: a '|' in text that goes into a table cell; reword it")
                    break
        for t in re.findall(r"\b((?:Test|Fuzz)[A-Z]\w*)\b", rec["evidence"]):
            if t not in tests:
                problems.append(f"{rid}: evidence names {t}, which does not exist")
    patterns = covers_of(records)
    for name in sorted(exports):
        if not covered(name, patterns):
            problems.append(f"this package exports {name} and no record covers it; add it to a record's covers")
    for tok in sorted(patterns):
        if re.fullmatch(r"[A-Z]\w*(\.[A-Z]\w*)?", tok) and not tok.startswith(("OPJ_", "JPWL_")) and tok not in exports:
            problems.append(f"{', '.join(patterns[tok])}: covers {tok}, which this package does not export")
    if set(pinned_oracles()) != {"OpenJPEG", "OpenJPH"}:
        problems.append("scripts/build-oracles.sh --versions did not name the two pinned oracles; "
                        "the runner cannot tell which releases the grades were recorded with")
    snapshot = read_snapshot()
    if not snapshot:
        problems.append(f"{os.path.relpath(SNAPSHOT, REPO)} is missing or empty; write it with --snapshot")
    for tok in sorted(snapshot):
        if not covered(tok, patterns):
            problems.append(f"openjpeg.h declares {tok} and no record covers it")
    return problems


def tool_checks(tools, records, gaps):
    """The checks that need the tools installed: every option each one prints has a record."""
    problems, notes = [], []
    patterns = covers_of(records)
    for tool in ORACLES:
        if not tools.path[tool]:
            gaps.append(f"{tool} is not installed, so whether the inventory covers its options is unchecked")
            continue
        options, _ = tool_options(tool)
        if len(options) < 2:
            gaps.append(f"{tool} printed no options this program could read; its help has changed shape")
            continue
        missing = [o for o in options if not covered(f"{tool} -{o}", patterns)]
        for o in missing:
            problems.append(f"{tool} offers -{o} and no record covers it: add a record with 'covers: {tool} -{o}'")
        if not missing:
            notes.append(f"{tool}: {len(options)} options")
    header = find_header()
    if header:
        with open(header) as fh:
            grown = sorted(header_tokens(fh.read()) - read_snapshot())
        for tok in grown:
            problems.append(f"{header} declares {tok}, which the snapshot lacks: run --snapshot and add a record")
        if not grown:
            notes.append("openjpeg.h matches the snapshot")
    else:
        notes.append("no openjpeg.h on this machine; the snapshot stands in for it")
    return problems, notes


# --------------------------------------------------------------------------
# Evidence
# --------------------------------------------------------------------------
#
# A record may cite a test as further evidence. "go test -run Name" exits 0
# when Name matches nothing, so a cited test that was renamed or deleted would
# go on looking like evidence. Each one is found in the source, run by its
# exact name, and has to print its own PASS line.

def evidence_tests(records):
    """{test name: [record ids]} for every test a record's evidence names."""
    out = {}
    for rec in records:
        for t in re.findall(r"\b((?:Test|Fuzz)[A-Z]\w*)\b", rec["evidence"]):
            out.setdefault(t, []).append(rec["id"])
    return out


def run_evidence(records, gaps):
    """Run every cited test. Returns the list of problems."""
    cited = evidence_tests(records)
    if not cited:
        return []
    where = go_tests()
    problems, by_dir = [], {}
    for name, ids in cited.items():
        if name not in where:
            problems.append(f"{', '.join(ids)}: evidence names {name}, which does not exist")
        else:
            by_dir.setdefault(where[name], []).append(name)
    for directory, names in sorted(by_dir.items()):
        pattern = "^(" + "|".join(sorted(names)) + ")$"
        p = subprocess.run(["go", "test", "-count=1", "-run", pattern, "-v", "."], cwd=directory,
                           capture_output=True, text=True)
        out = p.stdout + p.stderr
        for name in sorted(names):
            ids = ", ".join(cited[name])
            if re.search(rf"^--- PASS: {name} ", out, re.M):
                continue
            if re.search(rf"^--- SKIP: {name} ", out, re.M):
                gaps.append(f"{ids}: the evidence test {name} was skipped, so it is evidence of nothing here")
            elif re.search(rf"^--- FAIL: {name} ", out, re.M):
                problems.append(f"{ids}: the evidence test {name} fails")
            else:
                problems.append(f"{ids}: the evidence test {name} did not run (go test matched nothing or did not build)")
    return problems


# --------------------------------------------------------------------------
# Measuring
# --------------------------------------------------------------------------

def measure(tools, records, only=None, jobs=None):
    """Run every probe. Returns {(id, side): ('ok'|'gap'|'broken', grade, note)}."""
    tasks = []
    for rec in records:
        if only and not re.search(only, rec["id"]):
            continue
        for side in ("read", "write"):
            if rec[side + "-probe"]:
                tasks.append((rec, side))

    def one(task):
        rec, side = task
        stem = os.path.join(tools.work, re.sub(r"[^a-z0-9]+", "_", rec["id"]) + "." + side[0])
        try:
            probe = parse_probe(rec[side + "-probe"])
            grade, note = (measure_read if side == "read" else measure_write)(tools, probe, stem)
            return (rec["id"], side), ("ok", grade, " ".join(note.split()))
        except Missing as e:
            return (rec["id"], side), ("missing", "", str(e))
        except Unreached as e:
            # For a record that says "untested" this is its reason holding;
            # for any other it is a probe that does not test what it claims.
            kind = "gap" if grade_class(rec[side]) == "untested" else "unreached"
            return (rec["id"], side), (kind, "", str(e))
        except Gap as e:
            return (rec["id"], side), ("gap", "", str(e))
        except Broken as e:
            return (rec["id"], side), ("broken", "", str(e))
        except Exception as e:  # a probe must not take the run down with it
            return (rec["id"], side), ("broken", "", f"{type(e).__name__}: {e}")

    with concurrent.futures.ThreadPoolExecutor(max_workers=jobs or min(8, os.cpu_count() or 2)) as pool:
        return dict(pool.map(one, tasks))


# --------------------------------------------------------------------------
# The document
# --------------------------------------------------------------------------

def md_table(header, rows):
    """A pipe table padded the way this repository's tables are, so that formatting
    the file again changes nothing."""
    rows = [[c.replace("|", "/") for c in r] for r in rows]
    widths = [max(3, len(h), *(len(r[i]) for r in rows)) if rows else max(3, len(h)) for i, h in enumerate(header)]
    out = ["| " + " | ".join(h.ljust(w) for h, w in zip(header, widths)) + " |",
           "| " + " | ".join("-" * w for w in widths) + " |"]
    for r in rows:
        out.append("| " + " | ".join(c.ljust(w) for c, w in zip(r, widths)) + " |")
    return out


READ_COLUMNS = [("exact", "exact"), ("within", "within a bound"),
                ("as near the source", "as near the source"), ("refused by name", "refused by name"),
                ("refused for another feature", "refused for another"), ("refused, not by name", "refused, unnamed"),
                ("wrong", "wrong"), ("crash", "crash"),
                ("no API", "no API"), ("untested", "untested"), ("equivalent", "equivalent"), ("none", "none")]
WRITE_COLUMNS = [("verified", "verified"), ("offered, unverified", "unverified"), ("not offered", "not offered"),
                 ("option does nothing", "does nothing"), ("wrong", "wrong"), ("untested", "untested"),
                 ("equivalent", "equivalent"), ("none", "none")]


def tally(records, side):
    counts = {}
    for rec in records:
        cls = grade_class(rec[side])
        if cls != "-":
            counts[cls] = counts.get(cls, 0) + 1
    return counts


def cell(rec, side):
    g = rec[side]
    cls = grade_class(g)
    if cls == "-":
        return ""
    if cls in ("wrong", "crash"):
        nums = re.findall(r"\d+", rec["defect"])
        return f"**{g}** (defect {', '.join(nums)})" if nums else f"**{g}**"
    if cls == "equivalent":
        return "equivalent: " + ", ".join(f"`{n.strip().strip('`')}`" for n in g.partition(":")[2].split(","))
    return g


def are(n):
    return f"{n} is" if n == 1 else f"{n} are"


def status_table(areas):
    """The table the README carries under Implementation Status: the scoreboard by area."""
    rows = []
    for area in areas:
        r, w = tally(area.records, "read"), tally(area.records, "write")
        def n(t, *keys):
            v = sum(t.get(k, 0) for k in keys)
            return str(v) if v else ""
        cells = [n(r, "exact", "within", "as near the source"),
                 n(r, "refused by name", "refused for another feature", "refused, not by name"),
                 n(r, "wrong", "crash"), n(r, "untested", "no API"), n(w, "verified"), n(w, "wrong"),
                 n(w, "not offered", "option does nothing")]
        if any(cells):
            rows.append([area.title] + cells)
    return md_table(["Area", "Read exactly or within a bound", "Refused", "Read wrong", "Untested or no API",
                     "Written and verified", "Written wrong", "Not offered"], rows)


# A block this program keeps in a document it does not otherwise write:
# (path, name, what goes between the markers).
def blocks(records, areas):
    return [(README, "status", status_table(areas))]


def markers(name):
    return (f"<!-- capabilities:{name}, generated by scripts/capabilities.py; do not edit -->",
            f"<!-- /capabilities:{name} -->")


def with_block(path, name, lines):
    """(the file with its generated block brought up to date, the file as it is); the first is
    None if the file has no such block."""
    begin, end = markers(name)
    with open(path) as fh:
        text = fh.read()
    if begin not in text or end not in text:
        return None, text
    a = text.index(begin) + len(begin)
    b = text.index(end)
    return text[:a] + "\n" + "\n".join(lines) + "\n" + text[b:], text


def generate(records, areas):
    versions = pinned_oracles()
    made_with = " and ".join(f"{k} {versions[k]}" for k in sorted(versions)) or "oracles whose versions were not recorded"
    r, w = tally(records, "read"), tally(records, "write")
    nr, nw = sum(r.values()), sum(w.values())
    g = r.get
    out = ["# Capabilities", "",
           "<!-- Generated by scripts/capabilities.py from the records in capabilities/. Do not edit this file:",
           "     edit a record, run scripts/capabilities.py --update, and commit both. -->", "",
           "What JPEG 2000 defines, what the reference implementations offer, and what this library does",
           "with each: one row per capability, graded for reading and for writing. Someone moving to Go from",
           "a C or C++ codebase built on OpenJPEG, OpenJPH or Kakadu can look up a feature by the name they",
           "know it by and see whether they keep it.", "",
           "The rows come from four places: ISO/IEC 15444-1 (Annexes A to I) and 15444-15, checked against",
           "OpenJPEG's source; every option, parameter field and function OpenJPEG 2.5 ships; every option",
           "of OpenJPH's two tools; and everything this package exports. A grade is measured, not asserted.",
           "`scripts/capabilities.py` builds a fixture that reaches the feature, has the oracle prove it can",
           "return its own file, and then compares every sample at its own depth and sign. It runs in",
           "`scripts/validate.sh` and fails if any measured grade differs from the one recorded here, in",
           "either direction, or if a tool has grown an option this list does not have.", "",
           "## Scoreboard", ""]
    nr = sum(r.get(k, 0) for k in ("exact", "within", "as near the source", "refused by name",
                                   "refused for another feature",
                                   "refused, not by name", "wrong", "crash", "no API", "untested"))
    nw = sum(w.get(k, 0) for k in ("verified", "offered, unverified", "not offered", "option does nothing", "wrong",
                                   "untested"))
    out += [f"**Reading: of {nr} capabilities, {are(g('exact', 0))} read exactly and {g('within', 0)} within a stated "
            f"bound of the oracle, and {are(g('as near the source', 0))} held to the source, no further from it than "
            f"the oracle; {are(g('refused by name', 0))} refused by name, "
            f"{g('refused for another feature', 0)} sit behind a refusal of something else in the only file that "
            f"carries them, and {are(g('refused, not by name', 0))} refused without naming a feature; "
            f"{are(g('wrong', 0) + g('crash', 0))} read wrong; "
            f"{are(g('no API', 0))} decode controls with no API here; {are(g('untested', 0))} untested.**", ""]
    g = w.get
    out += [f"**Writing: of {nw} capabilities, {are(g('verified', 0))} verified by an oracle reading the file back; "
            f"{are(g('offered, unverified', 0))} offered and unverified; {are(g('not offered', 0))} not offered; "
            f"{are(g('option does nothing', 0))} options that do nothing; {are(g('wrong', 0))} written wrong; "
            f"{are(g('untested', 0))} untested.**", ""]
    out += ["Every row graded wrong carries the number of a defect in [DEFECTS.md](DEFECTS.md); several rows "
            "often share one. Beside these, "
            f"{r.get('equivalent', 0) + w.get('equivalent', 0)} controls that are about the API and not the file have "
            f"an equivalent here and {r.get('none', 0) + w.get('none', 0)} have none. A capability that applies in one "
            "direction only is counted in that direction only.", "",
            "Clause numbers are cited from memory of the standards, whose text is not in this repository. Each "
            "definition was checked against OpenJPEG's source or against what an installed tool does, except "
            "where a row says \"from memory\". The grades and the numbers in the notes are those of the last "
            f"`scripts/capabilities.py --update`, made with {made_with}, the pinned oracles. A run checks the "
            "grades, not the counts, and a run with any other version of an oracle reports what differs as a gap "
            "with both versions named.", ""]
    for side, columns, label in (("read", READ_COLUMNS, "Reading"), ("write", WRITE_COLUMNS, "Writing")):
        rows = []
        for area in areas:
            t = tally(area.records, side)
            if t:
                rows.append([area.title] + [str(t.get(k, 0) or "") for k, _ in columns] + [str(sum(t.values()))])
        t = tally(records, side)
        rows.append(["**All**"] + [str(t.get(k, 0) or "") for k, _ in columns] + [str(sum(t.values()))])
        out += [f"### {label}, by area", ""] + md_table(["Area"] + [c for _, c in columns] + ["rows"], rows) + [""]
    out += ["## How to read a row", "",
            "*Reading* is this library decoding a file someone else wrote.", "",
            "- **exact**: every sample equals the oracle's own decode of the same file.",
            "- **within N**: irreversible coding; no sample is further than N from the oracle's decode, in the",
            "  one file, or the set of files, the row's note is of and at the depth it gives. It is not a bound",
            "  over every file unless the row's remark says what holds one.",
            "- **within N of the source**: irreversible coding with every pass kept: over a set of files, no",
            "  sample is further than N from the image that was coded.",
            "- **as near the source**: irreversible coding at a depth where the oracle's own decode is further",
            "  from the truth than this library's: over a set of files, this library's decode is no further",
            "  from the source than the oracle's is, by mean and by largest error, beyond what chance allows",
            "  between two decodes a count apart. The note says how far apart the two decoders are.",
            "- **refused by name**: an error that names the feature. The row's note quotes it.",
            "- **refused for another feature**: the only file that carries the capability is refused, by",
            "  name, for something else in it. Nothing is learned about this capability.",
            "- **refused, not by name**: an error that does not say what the file has that this cannot read.",
            "- **wrong**: decodes without an error to samples that differ. Each is a defect, numbered in",
            "  [DEFECTS.md](DEFECTS.md).",
            "- **no API**: a decode-side control the references have and this library does not.",
            "- **untested**: no installed tool writes it and no conformance file carries it. Not known good.", "",
            "The counts in a measured note are of the build of the reference they were recorded with, a clang",
            "build for macOS on arm64: Homebrew's, or the one `scripts/build-oracles.sh` makes. Another build can",
            "differ by a count where the reference's arithmetic is floating point. The gate holds the grade on CI's",
            "builds, and not the counts.", "",
            "*Writing* is this library producing the feature.", "",
            "- **verified**: an oracle reads the file back exactly, or within the bound the file's own",
            "  quantization implies, and the file's bytes hold the feature.",
            "- **offered, unverified**: the API takes it and no oracle here can check the result.",
            "- **not offered**: there is no way to ask for it.",
            "- **option does nothing**: the API has a field for it and the output is the same with and without.",
            "- **wrong**: an oracle refuses the file or reads back different samples. A defect.", "",
            "Where the capability is a control and not something in the file, a column holds",
            "**equivalent** with this package's name for it, or **none**. An empty cell means the direction",
            "does not apply. The last column is the record's id in `capabilities/`; the notes under each",
            "table give the measurement, the probe that made it, and how to run it again.", ""]
    for area in areas:
        if not area.records:
            continue
        out += [f"## {area.title}", ""]
        if area.about:
            out += [area.about, ""]
        rows = [[rec["what"], rec["source"] + (" (from memory)" if rec["basis"] == "memory" else ""),
                 cell(rec, "read"), cell(rec, "write"), f"`{rec['id']}`"] for rec in area.records]
        out += md_table(["Capability", "From", "Reading", "Writing", "Id"], rows) + [""]
        notes = []
        for rec in area.records:
            parts = []
            for side, label in (("read", "reading"), ("write", "writing")):
                cls = grade_class(rec[side])
                note = rec[side + "-note"]
                if rec[side + "-probe"] and (cls not in ("exact", "verified") or rec["remark"]):
                    quoted = f'"{note}"' if cls.startswith("refused") else note
                    found = f"{label}, {rec[side]}" + (f": {quoted}" if note else "")
                    parts.append(f"{found}. Probe: `{rec[side + '-probe']}`")
            if rec["remark"]:
                parts.append(rec["remark"])
            if rec["evidence"]:
                parts.append("See " + rec["evidence"])
            if parts:
                notes.append(f"- `{rec['id']}`: " + ". ".join(p.rstrip(".") for p in parts) + ".")
        if notes:
            out += notes + [""]
    out += ["## Running it", "",
            "```", "python3 scripts/capabilities.py            # measure every row against what is recorded",
            "python3 scripts/capabilities.py --update   # measure, rewrite the grades and this file",
            "python3 scripts/capabilities.py --check    # this file is what the records generate",
            "python3 scripts/capabilities.py --try read 'opj gray8 -M 1'   # one probe, by hand", "```", "",
            "A probe is the text after \"Probe:\" in a note. `opj` and `ojph` name the tool that writes the",
            "file; `conf` names a codestream of the ISO/IEC 15444-4 conformance suite; `go` is this library",
            "writing, with the fields of the options struct it sets.", ""]
    return "\n".join(out)


# --------------------------------------------------------------------------
# Command line
# --------------------------------------------------------------------------

def show_facts(path):
    with open(path, "rb") as fh:
        f = facts_of(fh.read())
    cs = f.pop("_cs")
    f.pop("_comps", None)
    for k in sorted(f):
        print(f"{k:16} {f[k]}")
    for n, tp in enumerate(cs.tileparts[:12]):
        print(f"tile-part {n}: tile {tp['isot']} part {tp['tpsot']} of {tp['tnsot']}, Psot {tp['psot']}, "
              f"header {','.join(s.name for s in tp['header']) or '-'}")


def try_probe(side, text):
    work = tempfile.mkdtemp(prefix="go-jpeg2000-cap.")
    tools = Tools(work)
    tools.build_probe()
    try:
        probe = parse_probe(text)
        grade, note = (measure_read if side == "read" else measure_write)(tools, probe, os.path.join(work, "try"))
        print(f"{grade}\n  {note}")
    except Unreached as e:
        print(f"broken probe: {e}")
    except Gap as e:
        print(f"gap: {e}")
    except Broken as e:
        print(f"broken probe: {e}")
    print(f"  files left in {work}")


def write_documents(records, areas):
    with open(DOCUMENT, "w") as fh:
        fh.write(generate(records, areas))
    for path, name, lines in blocks(records, areas):
        updated, current = with_block(path, name, lines)
        if updated is not None and updated != current:
            with open(path, "w") as fh:
                fh.write(updated)


def stale_documents(records, areas):
    """Problems with the two generated texts: CAPABILITIES.md, and the status table in the README."""
    out, current = [], ""
    if os.path.exists(DOCUMENT):
        with open(DOCUMENT) as fh:
            current = fh.read()
    if current != generate(records, areas):
        out.append("CAPABILITIES.md is not what the inventory generates: run scripts/capabilities.py --write")
    for path, name, lines in blocks(records, areas):
        updated, current = with_block(path, name, lines)
        rel = os.path.relpath(path, REPO)
        if updated is None:
            out.append(f"{rel} has lost the markers around its generated block '{name}'")
        elif updated != current:
            out.append(f"the generated block '{name}' in {rel} is not what the inventory generates: "
                       "run scripts/capabilities.py --write")
    return out


def main(argv):
    if len(argv) >= 2 and argv[0] == "--facts":
        show_facts(argv[1])
        return 0
    if len(argv) >= 3 and argv[0] == "--try":
        try_probe(argv[1], argv[2])
        return 0
    if len(argv) >= 2 and argv[0] == "--snapshot":
        write_snapshot(argv[1])
        return 0
    if len(argv) >= 3 and argv[0] == "--fixture":
        # The source raster of a committed fixture, for whoever rebuilds it.
        raster = make_fixture(argv[1])
        (write_pfm if raster.isfloat else write_pnm)(argv[2], raster)
        return 0
    mode, only = "measure", None
    args = list(argv)
    while args:
        a = args.pop(0)
        if a in ("--check", "--update", "--write"):
            mode = a[2:]
        elif a == "--only" and args:
            only = args.pop(0)
        else:
            print(__doc__)
            return 2

    records, areas, problems = load_inventory()
    problems = static_checks(records, areas, problems)
    if mode == "write":
        write_documents(records, areas)
        print(f"capabilities: wrote {os.path.relpath(DOCUMENT, REPO)} and the README's status table "
              f"from {len(records)} records")
        for p in problems:
            print("FAIL: " + p)
        return 1 if problems else 0
    if mode == "check":
        problems += stale_documents(records, areas)
        for p in problems:
            print("FAIL: " + p)
        if problems:
            print(f"capabilities: {len(problems)} problem(s)")
            return 1
        print(f"capabilities: {len(records)} records in {len(areas)} areas; CAPABILITIES.md and the README's status "
              "table are what they generate, every wrong grade carries a "
              "defect number, and the public API and OpenJPEG's header are covered")
        return 0

    work = tempfile.mkdtemp(prefix="go-jpeg2000-cap.")
    try:
        tools = Tools(work)
        tools.build_probe()
        gaps = []
        installed = oracle_versions(tools)
        if not only:
            more, notes = tool_checks(tools, records, gaps)
            problems += more
            problems += run_evidence(records, gaps)
        results = measure(tools, records, only)
    finally:
        if not os.environ.get("CAPABILITIES_KEEP"):
            shutil.rmtree(work, ignore_errors=True)
    pinned = pinned_oracles()
    # An oracle whose release cannot be read is not known to differ. It is
    # said in the summary line, and is not a gap: OpenJPH's tools print no
    # version, and a correct build without its openjph.pc must not fail for it.
    other = {k for k in installed
             if pinned.get(k) and installed[k] != "unknown" and not same_version(installed[k], pinned[k])}

    def versions(names):
        return ", ".join(f"{k} {installed[k]} here and {pinned[k]} pinned" for k in sorted(names))

    if other and mode == "update":
        print(f"FAIL: the grades are recorded with the pinned oracles, and what is installed is not them "
              f"({versions(other)}); --update would mix two instruments in one record. Install the pinned ones "
              "(scripts/build-oracles.sh) and run it again")
        return 1
    if other:
        gaps.append(f"the oracles installed are not the pinned ones: {versions(other)}. Grades that differ, or "
                    "that cannot be measured, with them are listed as gaps below and not as mismatches")

    by_id = {rec["id"]: rec for rec in records}
    mismatches, measured = [], 0
    for (rid, side), (kind, grade, note) in sorted(results.items()):
        rec = by_id[rid]
        if kind == "missing":
            gaps.append(f"{rid} ({side}): {note}")
            continue
        if kind == "broken":
            problems.append(f"{rid} ({side}): the probe is broken: {note}")
            continue
        recorded, recorded_note = rec[side], rec[side + "-note"]
        untested = grade_class(recorded) == "untested"
        changed = other & probe_oracles(rec[side + "-probe"], side)
        # Measured through an oracle that is not the pinned one, a difference
        # is not yet anybody's: it is a gap, with both versions in it.
        via = f" [{versions(changed)}]" if changed else ""
        if kind == "unreached":
            # The oracle's file does not hold what the probe needs. With the
            # pinned oracle that is a probe that tests something else.
            if changed:
                gaps.append(f"{rid} ({side}): {note}{via}")
            else:
                problems.append(f"{rid} ({side}): the probe is broken: {note}")
            continue
        if kind == "gap":
            # A record graded untested keeps a probe to show why: the oracle
            # cannot make or read the fixture. That gap is the record holding.
            if untested:
                measured += 1
            else:
                gaps.append(f"{rid} ({side}): {note}{via}")
            continue
        measured += 1
        if untested and mode != "update":
            line = (f"{rid} ({side}): recorded as untested, and the probe now measures {grade!r}: an oracle "
                    f"exists, so grade it ({note})")
            (gaps if changed else mismatches).append(line + via)
            continue
        quote_moved = grade.startswith("refused") and recorded_note != note
        if grade != recorded or quote_moved:
            if mode == "update":
                rec[side], rec[side + "-note"] = grade, note
                rec.dirty = True
                print(f"updated: {rid} ({side}): {recorded or 'ungraded'} -> {grade}: {note}")
            elif changed:
                gaps.append(f"{rid} ({side}): recorded {recorded!r}, measured {grade!r}: {note}{via}")
            elif grade != recorded:
                mismatches.append(f"{rid} ({side}): recorded {recorded!r}, measured {grade!r}: {note}")
            else:
                mismatches.append(f"{rid} ({side}): the error it quotes has changed to: {note}")
        elif mode == "update" and recorded_note != note:
            rec[side + "-note"] = note
            rec.dirty = True
    if mode == "update":
        rewrite(records)
        records, areas, reload_problems = load_inventory()
        problems = static_checks(records, areas, reload_problems) + [p for p in problems if "probe is broken" in p]
        write_documents(records, areas)
    elif not only:
        problems += stale_documents(records, areas)
    for line in gaps:
        print("gap: " + line)
    for line in mismatches:
        print("MISMATCH: " + line)
    for line in problems:
        print("FAIL: " + line)
    failed = bool(mismatches or problems or (STRICT and gaps))
    r, w = tally(records, "read"), tally(records, "write")
    oracles = ", ".join(f"{k} {installed[k]}" if installed[k] != "unknown" else
                        f"{k} of a release its tools do not state (taken as the pinned {pinned.get(k, '?')})"
                        for k in sorted(installed)) or "no oracle"
    summary = (f"capabilities: {len(records)} records, {measured} grades measured with {oracles}, "
               f"{len(mismatches)} differ from the record, {len(problems)} problem(s), {len(gaps)} gap(s); reads {r.get('exact', 0)} exactly, "
               f"{r.get('within', 0) + r.get('as near the source', 0)} within a bound, refuses {r.get('refused by name', 0)} by name and "
               f"{r.get('refused for another feature', 0) + r.get('refused, not by name', 0)} otherwise, "
               f"gets {r.get('wrong', 0) + r.get('crash', 0)} wrong; "
               f"writes {w.get('verified', 0)} verified, {w.get('wrong', 0)} wrong")
    print(summary)
    return 1 if failed else 0


def under_a_fuse(name):
    """Start this script again under scripts/fused unless a fuse is around it.

    Nothing here runs without one: every build, test binary, helper and oracle
    this starts is one tree of processes, held to a ceiling on what it holds
    and on how long it runs. scripts/fused says what it watches and why that
    is not the resident size. It sets FUSED, to its two ceilings, for what it
    runs, so a fuse that is there already is not doubled."""
    if re.fullmatch(r"[0-9]+:[0-9]+", os.environ.get("FUSED", "")):
        return
    fused = os.path.join(os.path.dirname(os.path.abspath(__file__)), "fused")
    os.execv(sys.executable, [sys.executable, fused, "--for", name, "--", sys.executable] + sys.argv)


if __name__ == "__main__":
    under_a_fuse("inventory")
    sys.exit(main(sys.argv[1:]))
