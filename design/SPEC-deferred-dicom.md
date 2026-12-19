# Spec: what pull requests #4 and #5 left for later

Pull requests #4 (signed 16-bit samples) and #5 (one tile-part per resolution)
each drew a line around what they would do and asked about the rest. This is
the rest, specified closely enough to build. Each item says what it adds to the
API, what the codestream must contain, and which gate checks make it done. The
rule from `ROADMAP.md` applies to all of them: a reference implementation reads
what we write, we read what it writes, both run in `scripts/validate.sh`, and
each oracle round-trips its own file first.

Items are in the order I would build them: smallest and most useful first.

## 1. Signed samples narrower than 16 bits (built)

Built the day this was written, as specified below except that the depth runs
from 1 to 16, since a one-bit signed component is legal. The gate has the write
and read checks at 12 and 13 bits, and `testdata/int16` holds reference-written
files for `go test`.

**Why.** CT is usually 12 or 13 bits stored, with DICOM BitsStored saying so.
`EncodeInt16` declares every component 16-bit signed, so a 12-bit source
round-trips its values but the codestream claims four bits it does not use, and
`DecodeInt16` returns a 12-bit signed codestream's samples without saying they
were 12-bit. Reading already works: `DecodeInt16` accepts any signed precision
up to 16.

**API.** One field on `Int16Image`:

```go
// BitDepth is the precision of the samples, from 1 to 16. Zero means 16.
// EncodeInt16 declares it in SIZ and refuses a sample outside
// [-2^(BitDepth-1), 2^(BitDepth-1)-1]. DecodeInt16 sets it from SIZ.
BitDepth int
```

Adding a field does not break callers who build the struct with field names,
which is the only way the documentation shows. Zero keeping today's meaning
keeps today's callers' output byte-identical.

**Codestream.** Ssiz = 0x80 | (BitDepth-1) for every component. No DC level
shift, as now. The JP2 `ihdr` BPC is the same byte. Mixed depths across
components stay out of scope; they need a `bpcc` box (I.5.3.2).

**Refusals.** BitDepth outside 1 to 16. A sample out of range for the declared
depth, named by component and index: a codestream whose samples exceed its
declared precision decodes differently in different decoders, so it is not
written.

**Done when.**
- Write: `scripts/int16gen` takes a depth; at 12 and 13 bits, both coders,
  `opj_decompress` and `ojph_expand` return the exact signed samples and
  `opj_dump` reports `prec=12`/`13`, `sgnd=1`.
- Read: `opj_compress -F w,h,1,12,s` and `ojph_compress` with a signed 12-bit
  raw input, each round-tripped by its own decoder first; `DecodeInt16` returns
  the exact samples and `BitDepth == 12`.
- A unit test with the extremes of each depth and one value past each end.
- A mutation that drops the range check, killed by the test above.

## 2. TLM without PLT (built)

Built the same day, as specified.

**Why.** `WritePacketLengths` writes both markers. A reader that only wants the
tile-part map, which is the DICOM use, pays a few bytes per packet for PLT it
never reads. OpenJPH separates them (`-tlm_marker`).

**API.** One field; the existing one keeps its meaning.

```go
// WriteTilePartLengths writes the TLM marker in the main header: every
// tile-part's tile index and length, in order. WritePacketLengths implies it.
WriteTilePartLengths bool
```

**Codestream.** TLM exactly as now (and as fixed for more than 256 tiles and
more than one segment). No PLT in tile-part headers unless
`WritePacketLengths` is also set.

**Done when.**
- Write: with `WriteTilePartLengths` alone, `tp_structure` in the gate finds a
  TLM that matches the SOT segments and no PLT; OpenJPEG and OpenJPH decode
  exactly; `opj_dump` is silent. Crossed with `TilePartsPerResolution`.
- `BuildPacketIndex` on such a file reports that it was not built from PLT and
  still finds the same packets as on the unsplit file.

## 3. The shape of the tile-part option

**Why.** `TilePartsPerResolution` is a `bool` and unreleased. OpenJPH divides by
resolution, by component, or both (`-tileparts R|C|RC`); OpenJPEG adds layers
(`-TP R|L|C`). A second and third `bool` would allow combinations that mean
nothing, and changing a released `bool` to a type breaks every caller.

**API.** Replace the field before it is released.

```go
// TilePartDivision says where a tile is cut into tile-parts.
type TilePartDivision uint8

const (
	TilePartsByResolution TilePartDivision = 1 << iota // OpenJPH -tileparts R
	TilePartsByComponent                               // OpenJPH -tileparts C
	TilePartsByLayer                                   // OpenJPEG -TP L
)

// TileParts divides each tile into tile-parts. Zero writes one per tile.
TileParts TilePartDivision
```

Only `TilePartsByResolution` is accepted at first; the others are refused by
name until built. A caller of the `bool` changes one line.

**What each needs.** A division is writable when the progression order makes
the divided unit contiguous, and is refused otherwise, as the resolution split
already is.

| Division              | Contiguous under                         |
| --------------------- | ---------------------------------------- |
| By resolution         | RPCL, RLCP; LRCP with one layer          |
| By component          | CPRL; any order with one component       |
| By resolution and component | RPCL or RLCP with one precinct per resolution, one layer |
| By layer              | LRCP; any order with one layer           |

**Done when.** For each division built: the gate's `tp_structure` learns to
predict the tile-part count from the division, OpenJPEG and OpenJPH decode
exactly, and we decode what `ojph_compress -tileparts C` and `RC` and
`opj_compress -TP L` and `C` write. The review of #5 already measured our
decoder exact on all of those; they need to become gate checks.

**This one needs a decision** before the next release, since it changes a field
a contributor is already using from his fork.

## 4. Tile-parts interleaved by resolution across tiles

**Why.** With several tiles the tile-parts are written tile by tile, so a prefix
of the file is whole tiles, not the whole image at a lower resolution. The
standard lets tile-parts of different tiles interleave (A.4.2). Written as
every tile's resolution 0, then every tile's resolution 1, a prefix ending on a
TLM boundary is the whole image at that resolution, for any number of tiles.

**API.** `TilePartsInterleaved bool`, valid only with a division set. It
changes the order of bytes, so it is opt-in: OpenJPH writes tile by tile, and a
reader that assumes that order would be surprised.

**Codestream.** The same tile-parts, TPsot and TNsot unchanged, emitted sorted
by (tile-part index, tile index). TLM lists them in the order written, which is
what makes Ttlm necessary (Stlm ST = 1 or 2; ST = 0 would be wrong here).

**Decoder.** Already reads this: `TestDecodeAcceptsInterleavedTileParts`
rearranges a codestream by hand into exactly this order.

**Done when.**
- For 2x2 and 3x3 tiles: each TLM-indicated prefix, closed with EOC, decodes to
  the same image as the whole file at that reduction, in this library and in
  OpenJPH; OpenJPEG where it accepts a truncated stream.
- OpenJPEG and OpenJPH decode the whole file exactly and `opj_dump` is silent.
- `BuildPacketIndex` finds the same packets as on the tile-by-tile file.

## 5. Lossy coding of signed samples

**Why.** `EncodeInt16` forces lossless. Lossy CT is used (DICOM has lossy
JPEG 2000 and HTJ2K transfer syntaxes), and nothing in the format prevents it:
a signed component simply skips the DC level shift before the 9/7.

**Depends on** the lossy path being right first. As of this writing lossy with
tiles is wrong in both directions and the inverse ICT rounds negatives toward
zero (`design/PLAN-test-rigor.md`, defects 8, 9 and 14).

**API.** `EncodeInt16` stops overriding `Lossless`; `Quality` then means what
it means elsewhere. This changes behavior for a caller who passes default
options, which are lossy, so it ships with a release note, or behind
`Options.Lossless` being read as "lossless unless Quality was set" for this
entry point only. The second is a special case and I would not take it.

**Codestream.** 9/7, quantization from QCD, Ssiz signed, no DC shift. With
three components the ICT applies only if the caller asks: CT is one component,
and signed RGB is not a thing.

**Done when.** At 12 and 16 bits, both coders: both oracles decode our output
inside the bound the file's own QCD implies, with mean signed error within 0.05
of zero (a bias is how the ICT rounding defect showed up); we decode
`opj_compress -I -F w,h,1,16,s` and `ojph_compress -reversible false` output
within one count of each oracle's own decode. `DecodeInt16` saturates at the
ends of the declared depth, not of int16.

## 6. Smaller things the reviews found

Not asked for by either pull request, but found while checking them, and each
is cheap.

- **`BuildPacketIndex` and TPsot.** It never checks TPsot, so a codestream with
  a missing or reordered tile-part is indexed with the right bytes under the
  wrong addresses. `Decode` now refuses such a file; the index should too.
- **`BuildPacketIndex` on hostile input.** It replays a tile's packet walk for
  each tile-part: 131 KB of crafted input takes 10 s. Carry the walk position
  forward instead of replaying.
- **PLT and SOP.** With SOP markers on, the lengths PLT records leave out the
  six bytes of each SOP segment. OpenJPEG's own SOP plus PLT output includes
  them. Read A.7.3 and A.8.1, decide which is right, and gate it against
  `opj_compress -SOP` with PLT.
- **`generatePLT` past 256 segments.** It stops silently. Make it an error, as
  TLM now is.
- **JP2 with components of mixed sign or depth.** `ihdr` BPC must be 255 and a
  `bpcc` box must follow (I.5.3.1, I.5.3.2). No encode entry point can produce
  mixed components today, so this is a refusal to add when one can.
- **`Decode` on signed data.** It clamps negatives to zero. See the decisions
  in `design/PLAN-test-rigor.md`.
