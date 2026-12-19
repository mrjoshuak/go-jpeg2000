#!/usr/bin/env python3
"""Write the source rasters the fixtures in this directory were encoded from.

    mksrc.py <output directory>

Integer arithmetic only, so the files are the same on every platform:

    grey8.pgm   96x64 8-bit    40 + (3x + 2y) mod 160, a diagonal sawtooth
    rgb8.ppm    48x32 8-bit    three sawtooths of different slope and range
    grey16.pgm  48x32 16-bit   a sawtooth over the whole range, 0..65535
    s12.raw     48x40 signed 12-bit, big-endian, -2048..2047

Smooth ramps with sharp edges give every subband something to code at several
bit-planes, which is what a rate limit then has to cut into.
"""
import os
import sys


def main():
    out = sys.argv[1]
    os.makedirs(out, exist_ok=True)

    w, h = 96, 64
    px = bytes(40 + (3 * x + 2 * y) % 160 for y in range(h) for x in range(w))
    with open(os.path.join(out, "grey8.pgm"), "wb") as fh:
        fh.write(b"P5\n%d %d\n255\n" % (w, h) + px)

    w, h = 48, 32
    px = bytearray()
    for y in range(h):
        for x in range(w):
            px.append(40 + (3 * x + 2 * y) % 160)
            px.append(20 + (5 * y + 2 * x) % 210)
            px.append(60 + (7 * x + 251 - 3 * y) % 150)
    with open(os.path.join(out, "rgb8.ppm"), "wb") as fh:
        fh.write(b"P6\n%d %d\n255\n" % (w, h) + bytes(px))

    px = bytearray()
    for y in range(h):
        for x in range(w):
            px += ((1365 * x + 911 * y) % 65536).to_bytes(2, "big")
    with open(os.path.join(out, "grey16.pgm"), "wb") as fh:
        fh.write(b"P5\n%d %d\n65535\n" % (w, h) + bytes(px))

    w, h = 48, 40
    px = bytearray()
    for y in range(h):
        for x in range(w):
            v = (85 * x + 57 * y) % 4096 - 2048
            px += (v & 0xFFFF).to_bytes(2, "big")
    with open(os.path.join(out, "s12.raw"), "wb") as fh:
        fh.write(bytes(px))


main()
