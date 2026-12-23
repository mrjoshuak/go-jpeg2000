#!/usr/bin/env bash
# Rebuild the fixtures in this directory: codestreams written by OpenJPEG and
# OpenJPH, cut short at three places each, and each reference decoder's
# partial decode of each cut.
#
#   bash testdata/cut/regen.sh
#
# Needs opj_compress, opj_decompress, ojph_compress, ojph_expand and python3.
# The committed files came from OpenJPEG 2.5.4 and OpenJPH 0.33.0. README.md
# says what each file is. Another version may write other bytes, and then the
# cut offsets below have to be found again (README.md says how).
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)

python3 "$here/../truncated/mksrc.py" "$work"
opj_compress -i "$work/gray8.pgm" -o "$work/p1.j2k" -n 3 -r 20,5,1 >/dev/null
ojph_compress -i "$work/gray8.pgm" -o "$work/ht.j2c" -reversible true -num_decomps 2 >/dev/null

# Control: each encoder's whole file, decoded by the other project's decoder
# where it can and by its own, is the source. p1.j2k is lossy (-r), so its
# control is OpenJPEG reading its own file without complaint.
opj_decompress -i "$work/p1.j2k" -o "$work/p1.pgm" >/dev/null
ojph_expand -i "$work/ht.j2c" -o "$work/ht.pgm" >/dev/null
cmp <(tail -c 6144 "$work/ht.pgm") <(tail -c 6144 "$work/gray8.pgm")
echo "control: OpenJPH decodes ht.j2c to the source exactly"

python3 - "$work" "$here" <<'PY'
import os
import subprocess
import sys

work, here = sys.argv[1], sys.argv[2]
W, H = 96, 64

# (whole file, cut name, length). The packet each cut falls in begins at 517
# in p1.j2k (resolution 1 of layer 1, 248 bytes) and at 502 in ht.j2c
# (resolution 1, 368 bytes): "between" ends where it begins, "header" two
# bytes into its header, "body" half-way through it. The two "l0" cuts are in
# p1.j2k's packet of resolution 1 of layer 0, which begins at 217: two bytes
# into its header, and at 260, inside the last of its code-blocks' bytes.
CUTS = [
    ("p1.j2k", "p1-between.j2k", 517),
    ("p1.j2k", "p1-header.j2k", 519),
    ("p1.j2k", "p1-body.j2k", 517 + 124),
    ("p1.j2k", "p1-l0-header.j2k", 219),
    ("p1.j2k", "p1-l0-body.j2k", 260),
    ("ht.j2c", "ht-between.j2c", 502),
    ("ht.j2c", "ht-header.j2c", 504),
    ("ht.j2c", "ht-body.j2c", 502 + 184),
]


def keep(raster, name):
    """Write the samples of a decoder's PGM as a PGM with no comment line."""
    b = open(raster, "rb").read()
    with open(os.path.join(here, name), "wb") as f:
        f.write(b"P5\n%d %d\n255\n" % (W, H) + b[-W * H:])


for whole, name, n in CUTS:
    data = open(os.path.join(work, whole), "rb").read()[:n]
    path = os.path.join(here, name)
    open(path, "wb").write(data)
    said = []
    out = os.path.join(work, "o.pgm")
    r = subprocess.run(["opj_decompress", "-allow-partial", "-i", path, "-o", out],
                       capture_output=True)
    if r.returncode == 0:
        keep(out, name + ".opj.pgm")
        said.append("opj_decompress -allow-partial")
    if name.endswith(".j2c"):
        out = os.path.join(work, "h.pgm")
        r = subprocess.run(["ojph_expand", "-resilient", "true", "-i", path, "-o", out],
                           capture_output=True)
        if r.returncode == 0:
            keep(out, name + ".ojph.pgm")
            said.append("ojph_expand -resilient true")
    print("%-15s %5d bytes  references: %s" % (name, n, ", ".join(said) or "none"))
PY
opj_compress -h 2>&1 | grep 'openjp2 library' || true
