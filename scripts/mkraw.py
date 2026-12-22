#!/usr/bin/env python3
"""Write deterministic sample planes at any depth from 1 to 16 bits.

    mkraw.py <stem> <width> <height> <planes> <depth> [seed]

Writes <stem>.raw, the planes one after another as opj_compress -F takes
them (one byte a sample to 8 bits, two big-endian above), and <stem>_<n>.pgm
for each plane, a PGM whose maxval is the depth's largest value, which is
what opj_decompress -split-pnm writes for a component of that depth and so
what its output is compared with.

A PGM cannot give opj_compress a depth: it reads one as 8 bits, or as 16 when
the maxval is above 255, and nothing between. Raw input with the depth said
is how a file of 3, 5 or 12 bits is made.

Each plane starts with the depth's smallest and largest value and goes on
with a fixed pseudo-random sequence over the whole range, so a scaling that
is wrong anywhere in the range is met.

    mkraw.py --join <out.raw> <plane.pgm>...

Writes the rasters of the PGMs one after another, which makes raw planes of
what a decoder wrote a component at a time. A PGM above 255 is two bytes a
sample, big-endian, as the raw form is.
"""
import random
import struct
import sys


def raster(path):
    """The samples of a binary PGM, past a header that may hold comment lines."""
    d = open(path, "rb").read()
    i, tokens = 0, 0
    while tokens < 4:
        while d[i:i + 1].isspace():
            i += 1
        if d[i:i + 1] == b"#":
            i = d.index(b"\n", i) + 1
            continue
        while not d[i:i + 1].isspace():
            i += 1
        tokens += 1
    return d[i + 1:]


def main():
    if len(sys.argv) >= 4 and sys.argv[1] == "--join":
        with open(sys.argv[2], "wb") as fh:
            for path in sys.argv[3:]:
                fh.write(raster(path))
        return 0
    if len(sys.argv) not in (6, 7):
        print("usage: mkraw.py <stem> <width> <height> <planes> <depth> [seed]", file=sys.stderr)
        return 2
    stem = sys.argv[1]
    w, h, planes, depth = (int(v) for v in sys.argv[2:6])
    seed = int(sys.argv[6]) if len(sys.argv) == 7 else 1
    if not 1 <= depth <= 16 or w * h < 2:
        print("the depth is 1 to 16 bits and a plane holds at least two samples", file=sys.stderr)
        return 2
    top = (1 << depth) - 1
    rng = random.Random(seed * 1000 + depth)

    def pack(px):
        return struct.pack(f">{len(px)}H", *px) if depth > 8 else bytes(px)

    raw = b""
    for n in range(planes):
        px = [0, top] + [rng.randint(0, top) for _ in range(w * h - 2)]
        raw += pack(px)
        with open(f"{stem}_{n}.pgm", "wb") as fh:
            fh.write(b"P5\n%d %d\n%d\n" % (w, h, top) + pack(px))
    with open(stem + ".raw", "wb") as fh:
        fh.write(raw)
    return 0


if __name__ == "__main__":
    sys.exit(main())
