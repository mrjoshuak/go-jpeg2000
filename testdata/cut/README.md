# Codestreams cut short

Fixtures for `tolerance_test.go`. Each `.j2k` and `.j2c` here is the first
bytes of a file another implementation wrote, with nothing added: no EOC
marker, and a tile-part length (Psot) that says more than is there. Each
`.pgm` is a reference decoder's partial decode of the file it is named after.
Nothing here was written by this library.

## Rebuilding

    bash testdata/cut/regen.sh

It writes `gray8.pgm` with `testdata/truncated/mksrc.py` (96x64, 8-bit,
`40 + (3x + 2y) mod 160`), encodes it twice, cuts each file at the offsets
listed in the script and decodes each cut. Run twice with OpenJPEG 2.5.4 and
OpenJPH 0.33.0 it writes the same bytes. Another version may write other
bytes; find the packet offsets again with `BuildPacketIndex` of the whole file
and update the script.

## The files

| whole file | written by                                                          |
| ---------- | ------------------------------------------------------------------- |
| `p1.j2k`   | `opj_compress -n 3 -r 20,5,1`: Part 1, 5/3, three layers, 9 packets |
| `ht.j2c`   | `ojph_compress -reversible true -num_decomps 2`: HT, 3 packets      |

Each is cut in the packet that begins at 517 in `p1.j2k` (resolution 1 of
layer 1, 248 bytes) and at 502 in `ht.j2c` (resolution 1, 368 bytes):

| cut                | bytes | ends                                           | references                                                     |
| ------------------ | ----- | ---------------------------------------------- | -------------------------------------------------------------- |
| `p1-between.j2k`   | 517   | where the packet begins                        | `opj_decompress -allow-partial`                                |
| `p1-header.j2k`    | 519   | two bytes into its header                      | `opj_decompress -allow-partial`                                |
| `p1-body.j2k`      | 641   | half-way through its body                      | `opj_decompress -allow-partial`                                |
| `p1-l0-header.j2k` | 219   | two bytes into the header of the packet at 217 | `opj_decompress -allow-partial`                                |
| `p1-l0-body.j2k`   | 260   | in the last code-block of the packet at 217    | `opj_decompress -allow-partial`                                |
| `ht-between.j2c`   | 502   | where the packet begins                        | `opj_decompress -allow-partial`, `ojph_expand -resilient true` |
| `ht-header.j2c`    | 504   | two bytes into its header                      | `ojph_expand -resilient true`                                  |
| `ht-body.j2c`      | 686   | half-way through its body                      | `opj_decompress -allow-partial`, `ojph_expand -resilient true` |

The packet at 217 is resolution 1 of layer 0 (58 bytes). `opj_decompress
-allow-partial` refuses `ht-header.j2c`, so it has no OpenJPEG reference. In
their default modes both decoders refuse each of these cuts. That is not so of
every cut: for most that fall inside packet data OpenJPH returns a picture by
default and says the file ended early.

A reference is named `<cut>.opj.pgm` or `<cut>.ojph.pgm` and is the decoder's
samples in a PGM with no comment line. The control in the script is OpenJPH
decoding `ht.j2c` to the source exactly.
