# go-jpeg2000 Progress

## Cost tests that a busy machine passes, 2026-12-24

Branch `test/steady-cost-tests` opened from `main` at 806eb06 in the
worktree `.worktrees/steady-cost-tests`; it closes when it lands by
fast-forward.

- [x] The resolution count is held to the tiles its refusal says it
      counted, not to a time.
- [x] The POC entries that name nothing, the tile-part scan, the walk past
      the data and the linear tile-part scan are held to a control timed
      in the same run, not to a fixed time.
- [ ] The header sweep's 20 s for each header and the deadlines that stop a
      sweep or a call that does not return are fixed times still.

## No Release page for a beta, 2026-12-23

Branch `docs/no-pages-for-betas` opened from `main` at 4319088 in the
worktree `.worktrees/no-pages`; it closes when it lands by fast-forward.

- [x] `RELEASING.md` says a beta or a candidate gets no GitHub Release page:
      the page is for a release.

## Header sizes, 2026-12-22

Branch `fix/header-sizes` opened from `main` at 690f3e9 in the worktree
`.worktrees/header-sizes`, rebased onto e94ab83. Not merged by the session
that wrote it.

- [x] An audit of what a reader sizes or loops over from a header: the JP2
      box reader, the main-header parser, tile-part headers, the tile-part
      scan, the resolution budget, POC and the packet index.
- [x] Defects 85 to 90, each recorded, fixed with a test under the heap
      guard and a mutation, and marked fixed.
- [x] The header sweep writes main-header marker segments: three headers.
- [ ] `AllAddresses` needs an API decision; a whole-read budget is designed
      and not built.

## Release discipline, 2026-12-22

Branch `ci/release-discipline` opened from `main` at 690f3e9 in the worktree
`.worktrees/release-discipline`. Not merged by the session that wrote it.

- [x] `scripts/release-check.sh` takes `vX.Y.Z-beta.N`, `vX.Y.Z-rc.N` or
      `vX.Y.Z`, and asks that HEAD is the commit `origin/main` holds rather
      than that the branch is named `main`. `--quick` for the cheap half.
      `scripts/defects.py --stamped` for the candidate's register.
- [x] `scripts/apicompat.sh`: gorelease, pinned, against the newest release
      tag, on a copy of the tree. Two gate rows (622 checks).
- [x] Pipelines that decide on a reader that stops early: none left after
      3f16116; a gate row refuses `grep -q` at the end of a pipe (623 checks).
- [x] CI tests the Go `go.mod` declares, 1.21, and the newest. The suite
      builds, vets and passes on 1.21.13, plain and poisoned.
- [x] `TestResultsAreTheSameOnEveryPlatform`: nine cases agree on darwin
      and linux arm64, amd64 (v1 and v3) and 386. A wider search found
      defect 80, a lossy color encode that differs on arm64.
- [x] `RELEASING.md`.

## Fuses, 2026-12-22

Branch `test/fuses` opened from `main` at 87e3006 in the worktree
`.worktrees/test-fuses`. Its commits are made on 704db6d, where `main`
stood when the work was done. Not merged by the session that wrote it. One
commit for each item.

- [x] The runaway of 2026-12-22 at the size the system reported, about 515
      GiB, in the four places that gave its resident size, 36 GB.
- [x] A fuse in every test binary: `internal/testfuse`, armed by a
      `TestMain` in each package, ends the binary past 1,536 MiB of what the
      Go runtime holds, about twice the 735 MiB the suite reached at the
      most, and names the tests that were running. Three mutations, one
      gate row (618 checks), two functions held on the dead-code list.
- [x] The header sweep's on-request mode states its ceiling, 12,800 MiB for
      the 6,423 it reaches, and stops before its first header under any
      other. One test, one mutation.
- [x] `scripts/fused`: a command in its own process group under a ceiling
      on what the group holds and on its time. One gate row (619 checks).
- [x] The gate, the coverage script, the mutation harness and the inventory
      start themselves under `scripts/fused`, at ceilings in one table. One
      gate row (620 checks).
- [x] `CONTRIBUTING.md`: nothing is run on a developer's machine without a
      fuse. The gate compares the table of ceilings it prints with
      `scripts/fused --ceilings`.

## A tool for testing candidates, 2026-12-22

Branch `feat/candidate-tool` opened from `main` (2895168), in the worktree
`.worktrees/candidate-tool`, and rebased onto the head of
`refactor/lazy-code-blocks` (2add792), which lands first. Not merged by the
session that wrote it.

- [x] `cmd/candidate`: run in a user's module, it tests that module against
      each release candidate newer than the version it uses whose release
      is not out, on copies of `go.mod` and `go.sum`. What it picks is
      tested on written lists, with the go command behind one function;
      one mutation; `scripts/coverage.sh` holds `cmd/` to the floor. No
      gate row and no dependency added.
- [x] A README section with a daily GitHub Actions job, and a changelog
      line.

## Code-blocks as their packets include them, 2026-12-22

Branch `refactor/lazy-code-blocks` opened from `main` at 87e3006, in the
worktree `.worktrees/lazy-code-blocks`, and rebased onto 2895168, 3f16116
and bd01e3f as `fix/plt-order-and-sop`, the gate's fix and the defect
register landed. Not merged by the session that wrote it.

- [x] Defect 59: a code-block has its state from the packet that first
      includes it, a tag tree its nodes from the packet that first comes
      down to them, and a packet header is read down the inclusion tree,
      so a packet costs what it includes. One byte cost the index 6,144
      MiB and costs it 7 KB; a kilobyte of packets that include nothing
      kept it 26.6 s, which nothing had measured. The reading it replaced
      is kept in a test and both are held to the same answers; the sweep's
      seven marks are gone; seven mutations and a gate row (617 checks).
- [x] What a reading leaves in a tag tree after its bytes have run out is
      read again by the packet index at a tile-part's end. No test reached
      it: three faults in that step passed the whole suite, and are killed
      now. A decode's walk reads it too where it goes back to an SOP
      segment, by reading; no file was found to show that.

## Four built programs tracked at the root, 2026-12-22

Branch `chore/remove-built-programs` opened from `main` at 0f17661 in
`.worktrees/remove-built`, by the lead. Found by an independent review of the
day's decisions.

- [x] `floatpfm`, `layercmp`, `matrixgen` and `sopgen`, arm64 executables
      built from `scripts/` and committed in August, are removed: 12.9 MB
      that every release's module archive carried. Nothing ran them; the
      gate uses `go run ./scripts/<name>`.
- [x] One gate row fails on a compiled program that is tracked outside the
      fixtures (616 checks). A comment in CI that still spoke of assembly is
      corrected.

## The defect register, 2026-12-22

Branch `docs/defect-register` opened from `main` (2895168), in the worktree
`.worktrees/defect-register`, and rebased onto 3f16116 once the gate's pipe
fix had landed there. Not merged by the session that wrote it.

Merged 0f17661 by the lead on 2026-12-22, closed.

- [x] `defects/`: one record a defect, 72 of them. The 71 rows of the plan's
      table keep their numbers, and 74 is the `ihdr` sign bit of pull
      request 4, which had no row. 13 open, 50 fixed, 8 refused, 1 held;
      every one fixed, refused or held is still unreleased. Each has a
      kind: 52 wrong-data, 10 security, 2 refusal, 8 other.
- [x] A security defect whose details are not public yet is a record with
      `embargo: until-release`, a general title and no note or tests; the
      check allows that on an open security record and nowhere else. None
      of the 72 is embargoed: their details were public already.
- [x] `scripts/defects.py` generates `DEFECTS.md` from them, checks them
      (`--check`), and writes a release into them (`--release`) when its
      candidate is cut: the check fails once an `-rc.N` tag holds a fix
      whose record is still unreleased, and if a release from v1.6.0 on is
      not on the commit of one of its candidates. Two gate
      rows (615 checks), the second a self-test: the check has to fail on
      each fault planted in a register made for it. CI's gate job fetches
      the whole history, which the check asks.
- [x] The plan's table is a pointer to the register, and the inventory's
      defect numbers are checked against the records.
- [ ] Stage 2: tie each "Fixed" entry of the changelog to a record, and each
      inventory record graded wrong to an open defect.

## A gate row that failed on a passing test, and SECURITY.md, 2026-12-22

Branch `docs/security-no-timeline` opened from `main` at 2895168 in
`.worktrees/security-doc`, by the lead.

- [x] `SECURITY.md` no longer promises response times or lists "0.x" as the
      supported version. The owner makes no public promise about response
      times.
- [x] The gate's `named_tests` piped a test run's output into `grep -q` under
      pipefail. Once the header sweep's verbose output outgrew a pipe, the
      writer was cut off at the first match and the row failed with the test
      passing: on `main` at 2895168 and on this branch's first commit, amd64
      runner both times. The six such pipelines read to the end now (`has`),
      and one gate row plants a long output to hold it (613 checks).

## The order of PLT segments and a packet with no SOP, 2026-12-22

Branch `fix/plt-order-and-sop` opened from the head of
`fix/ht-cleanup-placement` (38c2ccd), in the worktree
`.worktrees/plt-order-sop`, and rebased onto 87e3006 as `ci/race-timeout`
and `fix/position-walk-time` landed there. Not merged by the session that
wrote it. One commit for each item.

Merged 2895168 by the lead on 2026-12-22, closed.

- [x] Defect 72: the packet index joins a header's PLT segments in the
      order of their Zplt, where it joined them as they came. Held to the
      clause (A.7.3), since no reference writes them out of order or reads
      the lengths. One test, one mutation, one gate row (610 checks), one
      inventory record; the inventory's index check now compares each
      packet's place, where it compared lengths as a set.
- [x] The other segments joined by an index: TLM is joined by Ztlm in the
      parser (one test, one mutation; nothing reads the list); PLM is
      noted under defect 37; PPM and PPT are refused. OpenJPEG joins TLM
      as it comes and fails its own single-tile decode on a swapped pair.
- [x] Defect 24, held to a reference at a size that can be reached: at
      65,536 packets in a tile-part this library and OpenJPEG write the
      same two PLT segments. One gate row (611 checks) and one inventory
      record.
- [x] Defect 73: the tile decoder reads a packet with no SOP segment where
      the walk stands, and takes its place for lost only on a segment with
      another packet's number, where it took any packet without a segment
      for a lost place. Four fixtures of OpenJPEG's file with segments on
      some packets, two tests, two mutations, one gate row (612 checks),
      four inventory records. The corruption test recovers as before, with
      one resynchronization.
- [x] The changelog's known limitations say what happens to a file of
      v1.5.9 to v1.5.12 cut short just after a tile-part's first packet.
- [x] Defect 73 for an HT file: one more test, on this library's own HT
      file with the segments taken out, since no reference writes HT with
      SOP; both references return the source from such a file. The plan
      says what a segment with a damaged number costs, which is not
      tested.

## The time of the positional walk, 2026-12-22

Branch `fix/position-walk-time` opened from `main` at d9b1daf, in the
worktree `.worktrees/lazy-code-blocks`. It was cut as
`refactor/lazy-code-blocks` and renamed when the walk's fix was to land
ahead of the code-blocks, which get that name again. Rebased onto 53fd23c
once `fix/ht-cleanup-placement` and `ci/race-timeout` had landed there. Not
merged by the session that wrote it.

Merged 87e3006 by the lead on 2026-12-22, closed.

- [x] Defect 67, measured before anything was written: in PCRL and CPRL
      the walk stepped a lattice that a file can leave almost empty, and
      its time followed the lattice. 87 bytes kept `ExtractPackets` 4.3 s,
      131 KB the index 8.7 s and a reduced decode 11.7, in every release
      from v1.5.1. The walk goes from one precinct's start to the next;
      held to the standard's loops written out and to LRCP's time, with
      two headers in the sweep, which now runs `ExtractPackets` as well,
      four mutations and a gate row (609 checks).

## The test job's race timeout, 2026-12-22

Branch `ci/race-timeout` opened from the head of `fix/ht-cleanup-placement`
(38c2ccd), in the worktree `.worktrees/race-timeout`.

Merged 53fd23c by the lead on 2026-12-22, closed.

- [x] `Test (Go 1.24, ubuntu-latest)` ran `go test -race` under the default
      ten-minute timeout, where the gate's race row has had twenty since
      2026-12-19. The suite takes about seven minutes there; a slow runner took
      it past ten on 38c2ccd, in the middle of a test that was only running,
      while both gate jobs passed on the same commit. The step has the gate's
      timeout, and its comment no longer speaks of `unsafe.Pointer`.
## An HT cleanup pass above the lowest bit-plane, 2026-12-22

Branch `fix/ht-cleanup-placement` opened from `main` (c8872d6), in the
worktree `.worktrees/ht-placement`, and rebased onto d9b1daf as
`refactor/lazy-precincts` landed there. Not merged by the session that
wrote it.

Merged 38c2ccd by the lead on 2026-12-22, closed.

- [x] Defect 62: an HT code-block whose cleanup pass ends above its lowest
      bit-plane is decoded in its place, where it was refused. The decode
      is written from ISO/IEC 15444-15 7.6 and B.3 and held to OpenJPH and
      OpenJPEG on files with the QCD exponents raised by one, two and
      three, reversible and irreversible. The plan, the changelog and the
      inventory said the two references disagree on such a file; they do
      not, and the three places are corrected. That came from comparing
      two PGM files from one offset, which is now among the oracle hazards
      in `scripts/build-oracles.sh`. Two tests, two mutations, two gate rows
      (608 checks), three inventory records. A block left no bit-plane
      (defect 70) and refinement passes are still refused.

## Precincts as their packets arrive, 2026-12-22

Branch `refactor/lazy-precincts` opened from the head of
`fix/position-walk-32bit` (9405cc8), in the worktree
`.worktrees/lazy-precincts`, and rebased onto 7b499f4 and then c8872d6 as
`fix/reduced-geometry` and `fix/plt-and-index` landed there. Not merged by
the session that wrote it.

Merged d9b1daf by the lead on 2026-12-22, closed.

- [x] Defect 64: `Decode` refused a component count an `image.Image` cannot
      hold only after it had decoded the image, 2.2 GiB for one header of
      the sweep. Refused from the header now; a test, a mutation, and the
      header-only gate row runs the test.
- [x] Set a precinct up when its first packet that is not empty is read,
      and not from the header (`design/PLAN-test-rigor.md`, defects 56, 57
      and 59), in the tile decoder, the progressive decoder and the packet
      index, which also stops storing the packets a codestream does not
      reach. Every codestream in the test data is read both ways, whole and
      cut, and held to the same samples, errors and index; the case the
      equivalence turns on, a precinct whose first packet is in a late
      layer, no encoder here writes, so the test builds one and OpenJPEG is
      its control. The precinct budget and the index's ceiling on packet
      records are gone. What is still set up from a header is the tile, and
      an incomplete codestream is held to 2^19 resolutions of tile-components
      (defect 65). A precinct of three one-block bands went from 1,690 bytes
      to 876.
- [x] Defect 66: a tile-part that runs to the end of the codestream was
      given the EOC marker as its last two bytes of data, which read as a
      packet that is not empty. It ends at the marker (A.4.2).
- [x] Under POC the walk asked its budget after looking at a progression's
      precincts, which for a header with 2^60 of them never came. It asks
      first.
- [x] Defect 59, what is left of it: the code-blocks of a precinct that a
      packet has named are all set up, and every packet that is not empty
      walks all of them. Needs block state and tag-tree nodes on first
      touch and a packet header read that skips what a tag tree has ruled
      out. Done on `refactor/lazy-code-blocks`, the first section above.
- [ ] Defect 65: set a tile's components up as their packets arrive
      (`internal/tcd`), which is what would let the resolution budget go.
## PLT lengths and the packet index, 2026-12-22

Branch `fix/plt-and-index` opened from the head of `fix/reduced-geometry`
(7b499f4), in the worktree `.worktrees/plt-index`. Not merged by the session
that wrote it. One commit for each defect, and two for defect 25: the
writer first, and last the reading of files of the old form, which goes
through the packet index and is kept apart so that it can be made again on
the index as `refactor/lazy-precincts` leaves it.

Merged c8872d6 by the lead on 2026-12-22, closed.

- [x] Defect 25: PLT lengths left out the SOP segment in front of each
      packet, so they did not add up to where the packets are. The writer
      counts it, as OpenJPEG does. Files of v1.5.9 to v1.5.12 are told apart
      by their bytes and still read, and nothing to the standard is taken
      for one of them at any cut. Five tests, three of them on reference
      and release files; four mutations; one gate row (602 checks); an
      inventory record with two new facts about a file's PLT. The two audit
      tests that stepped around the SOP and PLT case are back on it.
- [x] Defect 24: the PLT writer stopped at the 256th segment and left off
      the lengths that did not fit. It returns an error, which reaches
      `Encode`. Held where the segments are written, at 256 full segments
      and one length more; one gate row (603 checks) and a mutation. No
      encode here builds a tile-part that large.
- [x] Defect 23: the packet index never looked at TPsot. It refuses
      tile-parts out of order with the decoder's error. "Slow" measured
      again: the slow input was a repeated tile-part, 2.9 s for 131,068
      bytes, refused now; the worst file in order found at that size takes
      0.7 s, and allocates a gigabyte, which is the precinct budget of
      defects 56 and 57 and not this branch's. One gate row (604 checks), a
      mutation, two inventory records and a derive that swaps tile-parts.
- [ ] Defect 72, found here and open: the packet index joins a header's PLT
      segments in the order written, where the list is in the order of
      Zplt. A fix and a test are drafted for after the index's rewrite.
- [ ] Defect 73, found here and open: a decode takes a packet with no SOP,
      after one with, for a lost position, and returns other samples for a
      file with SOP on some packets. The decoder's packet walk, not this
      branch's ground. Both are in the plan with what was measured and in
      the changelog's known limitations.

## Reduced-resolution geometry and an empty code-block, 2026-12-22

Branch `fix/reduced-geometry` opened from the head of
`fix/nlt-and-leftovers` (6800631), in the worktree
`.worktrees/reduced-geometry`. Not merged by the session that wrote it. One
commit for each defect.

Rebased onto 9405cc8 once `fix/position-walk-32bit` had landed there; the
check counts below are on that base. The reduced decode's tool takes a
reduction, a rectangle or both; the inventory reads a subsampled component
out of an area and out of a reduced decode; and the progressive decoder's
resolution choice calls that branch's tile bounds and precinct count.

Merged 7b499f4 by the lead on 2026-12-22, closed.

- [x] Defect 19: a reduced decode of an image with an offset was a column
      or a row too large. Both corners of the image area reduce now, each to
      its ceiling. Held to `opj_decompress -r` by a test on a file OpenJPEG
      wrote, three gate rows (589 checks), a mutation, and the inventory,
      which reads subsampled components out of a reduced decode as well.
- [x] Defect 31: a reduced decode failed where a tile reduces to no samples
      ("empty bounds"). The tile decoder initializes such a tile-component
      with no data. Three more gate rows (592 checks), a mutation, a test on
      a file OpenJPEG wrote and one worked by hand from the tile grid. The
      conformance codestream b2_mono.j2c, refused at full resolution for the
      same reason, decodes as OpenJPEG decodes it. Such a tile-component
      gets no planes; it had two empty ones, one of them on the 64-bit
      path, which no test reached and an OpenJPH float file now does.
- [x] Defect 44: `ProgressiveDecoder` waited for the first packet of a
      resolution that has no precinct, and so reconstructed an image with a
      narrow tile at its lowest resolution or failed there. It passes over
      such a resolution. One more gate row (593 checks), a mutation, two
      tests on reference files, and the lossy fixture that was left out of
      the progressive decoder for this is read by it again. Defects 31 and
      44 are two faults, not one: the plan says how each test needs each.
- [x] The inventory gives a reduction on a conformance file to OpenJPEG as
      well as to this library, and holds three such files under reduction:
      an image and tiles far from the origin, a component subsampled 5x3,
      and three components at (1, 1). All exact; all wrong or refused on the
      base.
- [x] Defect 70: a code-block the packet header leaves no bit-plane was
      skipped with no error by both block coders. The standards were
      fetched and read (T.800 B.10.5, D.3, E.1; T.814 B.3, 7.6) and both
      references run on edited files of their own. Part 1: zeros, as
      OpenJPEG decodes it; no change, now held by a test, a mutation and an
      inventory record. HT: the references disagree (OpenJPEG stops,
      OpenJPH decodes at half scale), so the block is refused by name, with
      a test, a mutation and two inventory records. The inventory's
      exponent edit takes one subband and is judged by the file's writer.
- [x] Defect 22, investigated first: the count is lost in one expression
      of the encoder, the truncating scale back down under
      `Options.Precision`. Measured at each depth from 1 to 16 with
      OpenJPEG at both ends; `Decode`'s scaling up is OpenJPEG's. The plan
      has the measurement and the proposal, a shift as the reference does.
- [x] Defect 22, fixed once the proposal was approved: the encoder scales
      down by the shift. Four gate rows (601 checks) make the round trip at
      every depth on one component and three with OpenJPEG at both ends; a
      test over every value of every depth and one on two OpenJPEG files; a
      mutation; the inventory's model of the option brought in line. The
      changelog says under Changed that a file written at a reduced
      precision now holds other samples than before.
- [x] The reduced corners at the top of the grid, on a 32-bit target: the
      ceiling is the one that does not add first, a test with a far corner
      at 2^31 - 1 and 33 resolutions works its expected sizes in 64 bits,
      and a mutation pinned to 386 puts the sum back. Run here as a 32-bit
      binary in a container, where the mutant returns a negative size.
- [x] Defect 71, found while checking each way a reduction is taken: a
      decode area with a reduction, in an image with an offset, was the
      wrong rectangle. Fixed once defect 55's fix had landed, in
      `decodeRegion` alone: the area's corners are reduced on the reference
      grid. Four gate rows (597 checks), all failing on 6800631 and on
      9405cc8; a test on OpenJPEG's decodes of three rectangles; a
      mutation; three inventory records, one subsampled.

## The NLT type, ignored parameters and the field check, 2026-12-22

Branch `fix/nlt-and-leftovers` opened from the head of
`refactor/decoder-leftovers` (5a406ff), in the worktree
`.worktrees/nlt-leftovers`. Not merged by the session that wrote it.

Merged 6800631 by the lead on 2026-12-22, closed.

- [x] Defect 61: the decoder applied the type 3 transform to a component with
      an NLT segment of any type, at BDnlt's width whatever Ssiz said.
      Measured on OpenJPH's float files with one field changed, at every
      entry point; every type but 3 and a BDnlt that is not Ssiz are refused
      by name. A test, two mutations, five gate rows (572 checks) and four
      inventory records hold it.
- [ ] Type 0 of NLT, "no non-linearity for this component", is refused and
      not decoded. OpenJPH decodes it; nothing installed writes it.
- [x] Parameters a function accepts and never reads, by a sweep over the
      type-checked library: seven. One commit for each kind:
  - three that were dead, removed: the bit-plane in the run-length test,
    the input length in the sample limit, and the configuration in a check
    that returned nil;
  - the subband type the HT block coder took at four entry points and did
    not code by, removed;
  - the number of bit-planes the HT block decoder took and did not read,
    which was a defect, 62: a block that stops above its lowest bit-plane
    decoded as if it did not. Refused by name now; placing it is proposed
    in the plan and not built;
  - whether a component is signed, in the function that builds an image:
    defect 15, open, left with a comment.
- [x] The unread-field check is in the gate: `scripts/unreadfields`, the
      third pass of `scripts/deadcode.sh`. A positional literal is a write
      to every field, and a struct compared, used as a map key or converted
      to an interface is a read of every field. Fifteen fields are held on
      the list with reasons (twelve parser fields, two test counters, one
      aliased slice). On the tree before the field deletions it reports the
      64 it should and nothing else; a planted field fails it.
- [x] The concurrency audit's tests no longer leave out precinct cases or
      16-bit cases, whose defects (32, 1) were fixed, and no longer name
      tests that do not exist. Row 25 of the plan has the measurement that
      the SOP and PLT case gives.
- [ ] `ProgressiveDecoder` on an HT file this library wrote with SOP and
      PLT together: refused since defect 62's check, where it reconstructed
      garbage. The cause is defect 25, which is open.

## Decoder leftovers, 2026-12-22

Branch `refactor/decoder-leftovers` opened from the head of
`refactor/delete-unreachable` (f84ec57), in the worktree
`.worktrees/decoder-leftovers`, and rebased onto 73c89d8 the same day, once
`fix/written-wrong` had landed. Not merged by the session that wrote it. Each
item is a commit of its own and can be dropped alone.

Merged 5a406ff by the lead on 2026-12-22, closed.

- [x] The tree of resolutions, bands and code-blocks `InitTile` built for
      every tile, which nothing on the decode path read, is deleted. The part
      of defect 9 that was left was in it. 146 fewer allocations for a
      512x512 gray decode; both corpora unchanged.
- [x] `NewT1` and the pool no longer give a block coder the MQ encoder's
      8 KB output buffer; the first `Encode` allocates it. The decode
      benchmark does not move: the compiler already kept that buffer on the
      stack in the decoder, where it was cleared for every code-block.
- [x] Struct fields nothing reads, one commit for each group:
  - the six JP2 box types nothing filled or read, with their sixteen fields
    and the four fields of the JP2 header that pointed at them;
  - nine in the root package that were set and never read: the layout's
    band list for a resolution, five on each entry of the subband list, and
    three of the tag tree;
  - the codestream parser's state, with its type and seven constants;
  - the MQ decoder's end counter and the tile's index;
  - two transform constants in `internal/dwt` nothing used, whose values
    were the reverse of Table A.20's. The 33 other unused constants mirror
    the standard's tables and stay;
  - the column of the MQ state table that repeated whether a row's index
    is odd;
  - the four SOT fields of the tile-part header, which only a reader in a
    test file filled.
- [x] The MQ output buffer overrun fixed on `refactor/one-block-encoder` is
      row 53 of the plan's defects table, with what was measured, what was
      read from the code, and that reachability through the public API was
      not established.
- [x] What the field sweep found is in the plan: 55 fields with no read, of
      which 37 are deleted, 2 are counters a test reads, and 3 are in use
      and show what the sweep cannot see; 34 constants with no reference, of
      which 29 are lines of the standard's tables. The sweep is not a gate.
- [ ] Thirteen fields the codestream parser stores from a marker and only
      tests read are left as they are (CAP, TLM, PLM, PPM, PPT, COM, NLT, and
      the component index of a COC and a QCC). Each needs a reader or to go
      with its parse; the plan lists them under B4.

## Delete what nothing reaches, 2026-12-22

Branch `refactor/delete-unreachable` opened from the head of
`refactor/one-block-encoder` (d1370da), in the worktree
`.worktrees/delete-unreachable`. Not merged by the session that wrote it.

Merged f84ec57 by the lead on 2026-12-22, closed.

- [x] Every function `scripts/deadcode-known.txt` marked for deletion is
      deleted: 125 entries, in the groups of `design/PLAN-test-rigor.md`.
      internal/bio is gone as a package, and internal/tcd no longer holds a
      packet layer, a tag tree or a tile encoder. With them went four
      functions the deletion left unreachable or pointless, and the types,
      fields and constants only the deleted code used.
- [x] 197 tests and 19 benchmarks that existed to execute that code went with
      it. What a test asserted from the standard through a deleted function
      is asserted on the live one: bit stuffing and the progression orders on
      the packet layer in use, the box type codes on the constants, the
      hand-worked cases of Equations B-14 and B-15 on `ForEachSubbandAt`.
      A mutation records that nothing else in `go test` catches two of the
      orders walked wrongly, and another that round trips pass with bit
      stuffing taken out of writer and reader together.
- [x] No behavior changed: the 4394-case corpus and the reads of the 98
      files under `testdata/` and the ISO conformance directory hash the same
      as before, after each group.
- [x] Coverage holds without a test added for it: every package is at or
      above 90% (root 92.8, box 97.4, codestream 95.4, tcd 96.9, dwt 98.0,
      entropy 93.6, mct 100).
- [x] `scripts/deadcode.sh --release` passes with nothing marked for
      deletion. No assembly is left, and the gate's list of assembly files
      is empty.
- [x] The standalone MQ encoder, which nothing in the library drove once the
      plain passes were gone, is out of `T1` and in a test file; `T1.Reset`
      and `T1.Resize`, which only tests called, are deleted. A Part 1 decode
      allocates 16% less for it. `deadcode` did not ask for this, and could
      not have.
- [x] A second pass in `scripts/deadcode.sh`, `scripts/unreferenced`, for
      what `deadcode` cannot see: it keeps every exported method of a type
      that reaches an interface, and the block coder goes through a pool, so
      a second block encoder sat there unreported. The pass reports every
      function and method no file of the library refers to. On `main` before
      this work it finds 11 the list of 131 could not hold: seven dead (five
      already gone by then, and `Marker.IsDelimiter` and
      `MQDecoder.ResetContext`, deleted here) and four called only through an
      interface, held with the interface as the reason. The list holds nine
      functions. Shown to fail on a planted method that the one-pass script
      passes.
- [x] Three mutation entries planted a call to `Header.IsHTJ2K`, deleted
      above; they spell the same condition out now, and all three behave as
      they did. With the helper gone the mutant did not build, which the
      harness reads as killed.

## One block encoder, no `unsafe`, 2026-12-19

Branch `refactor/one-block-encoder` opened from `main` (b22e0e6), in the
worktree `.worktrees/one-encoder`, and rebased onto f8872c4 on 2026-12-22 by
the session that took it over from the one that opened it. Not merged by
either.

Merged d1370da by the lead on 2026-12-22, closed.

- [x] A byte-identity corpus taken from `main` before any change: 4394 cases
      through the public API (4351 encodes, 43 refusals), each with the
      SHA-256 of its codestream and of five decodes of it. Every step below
      left all of them unchanged.
- [x] `EncodeFast5` indexes its slices; `unsafe` is gone from the module.
- [x] The MQ coder's output buffer grows. It was allocated at an estimate and
      never grown, and a code-block that coded to more panicked the encoder;
      the block coder's own tests reach that with noise in 30 bit-planes and
      with a built block in 24. Whether an image can reach it through the
      public API is not settled. The coding loops are in `encodePlanes`, which
      never replaces the buffer; `EncodeFast5` checks before each bit-plane
      for the most one can write (`mqPlaneRoom`, proved) and grows it.
      Mutation `t1-mq-buffer-never-grows`.
- [x] The `purego` build tag is gone, and with it `EncodeSafe`, the second
      block encoder it chose, the eleven functions only that called, and the
      seven tests that existed to execute them. `scripts/deadcode.sh` analyses
      three configurations where it had six. The one encoder left is held to
      OpenJPEG's bytes in `go test` (`TestT1EncodeOpenJPEGBlock`,
      `TestT1EncodeOpenJPEGBands`; mutation
      `t1-encode-run-length-ignores-north`).
- [x] Two gate rows: no `unsafe`, `//go:linkname` or cgo in any Go file that
      is not a test, and the assembly files held to an exact list. Each was
      shown to fail on a copy of the tree with the thing planted.
- [x] Documents: the README says what the gate holds (no cgo, no `unsafe`,
      no `//go:linkname`) and which platforms CI runs, where it had said
      "works on all Go-supported platforms"; the roadmap's speed table was
      measured again beside the August one.
- [x] The flag array is cleared with the builtin `clear`, and the assembly
      that did it is deleted. Measured on arm64 (Apple M3 Max): a block
      encode is the same either way. This is the last commit of the branch so
      that it can be dropped if amd64, which only CI can measure, disagrees;
      the commit before it holds the benchmark that compares the two
      (`BenchmarkClearFlags`, `BenchmarkBlockClearEncode`).

## Capability inventory, 2026-12-19

Branch `docs/capability-inventory` opened from `main` (c5587fd), in the
worktree `.worktrees/capabilities`, and rebased onto 5d5142b once the
refusals had landed, then onto each branch that landed ahead of it. Merged
b22e0e6, closed.

- [x] `capabilities/`: 333 records from four sources (the two standards
      against OpenJPEG's source, OpenJPEG as shipped, OpenJPH as shipped, this
      package's exports), each graded for reading and for writing.
- [x] `scripts/capabilities.py` and `scripts/capprobe`: 392 grades measured
      against OpenJPEG 2.5.4 and OpenJPH 0.33 in about eight seconds, with a
      control before every measurement; `--update` rewrites the recorded
      grades, `--check` holds `CAPABILITIES.md` to the records.
- [x] Parity as a check: every option the five installed tools print, every
      declaration of `openjpeg.h` (snapshot in `capabilities/openjpeg-api.txt`)
      and every export of this package has to be covered by a record.
- [x] In the gate (`scripts/validate.sh`, "capability inventory"), linked from
      the README and the roadmap.
- [x] Seven new defects, 45 to 51 in `design/PLAN-test-rigor.md`; the last was fixed with defect 9.
- [x] Re-measured on the base that refuses what it does not decode: every
      grade that came from a run was run again. 36 grades moved: 17 from
      wrong to refused by name, 12 from wrong to exact, 2 from wrong to
      refused for another feature, and 5 refusals that had named nothing now
      name the feature, name another, or are gone. A refusal is "by name" only where the error names the row's
      own feature.
- [x] The documents the inventory contradicted are corrected: the README's
      overview, colorspace, precision, profile and decoding-output claims,
      its status table (now generated), and four entries of the roadmap.
- [x] Grades are recorded with pinned oracles. With another version
      installed that is a gap, a differing grade is a gap naming both
      versions, and `--update` refuses; under `STRICT` a gap fails.
- [x] First Linux run (d911fa2): everything matched on amd64 and on arm64
      but two things, both the oracle's build and not its version. `-jpip`
      needs a JPIP build (now a committed fixture), and signed 8-bit raw
      input is read as unsigned where plain `char` is unsigned (now a
      derived fixture).
- [x] Re-measured on eadf696, where irreversible tiles and the inverse
      color transform are fixed: ten grades moved, all to within a bound or
      verified (irreversible tiles in both directions and on both coders,
      the color transform on both coders, the two cinema profiles, and the
      odd image offset, which shared defect 9's cause).
- [x] Re-measured on 7562f05, where lossless bit-planes are counted and not
      assumed: no grade moved, because no fixture here had reached defect 27.
      Seven rows now do, with the arrangement the plan found, and one of
      them records that `opj_compress` itself writes that image wrong in
      three components.
- [x] Rebased onto dcbbffb, where CI builds both oracles at pinned
      releases. The runner reads the pins from `scripts/build-oracles.sh
      --versions`, and the pinned build writes the committed JPIP fixture
      byte for byte.

## Contributor pull requests and the test-gap audit, 2026-12-19

Four pull requests from glebmoisseyev (#3, #4, #5, #6) had waited six weeks
with no reply and no CI result.

### CI on pull requests from forks

- [x] Cause found. The workflow file was never at fault. The repository
      requires a maintainer's approval before a first-time contributor's run
      starts, nobody approved, and GitHub failed each of the six runs exactly
      30 days after it was created (created 2026-11-05 and 2026-11-12, failed
      2026-12-05 and 2026-12-12), with zero jobs.
- [x] Branch `ci/fork-pr-runs` opened: adds `workflow_dispatch` so a maintainer
      can run the workflow on any ref, and documents the approval step in
      CONTRIBUTING.md. Merged to `main` (a8ac179) and closed.
- [x] CI on `main` green on all eight jobs, the first run since August.
- [x] His later runs start without approval: once #6 merged he was no longer a
      first-time contributor.

### The four pull requests

Each was merged with `main`, run through `go vet`, the suite, the suite under
`-race`, the mutation harness and the STRICT gate here, then through CI on
three operating systems and both architectures, and the tree that landed was
compared with the tree that was validated. Each also had a review that did not
start from the contributor's description.

- [x] **#6** pooled HT decoder, merged 461659d. Reproduced on `main`: its test
      fails there without `-race`.
- [x] **#3** 16-bit samples one count low, merged baed434. Reproduced with
      fixtures holding every 16-bit value, written by OpenJPEG and by OpenJPH:
      32,767 of 65,536 wrong before, none after.
- [x] **#5** tile-parts per resolution, merged 91963f5, followed at once by
      e943d2c (branch `fix/tile-part-scan`, closed). The review found the new
      tile-part scan quadratic, able to allocate 256 times its input, and
      wrong on a legal file whose COM segment reads as an SOT. The follow-up
      fixes those, refuses tile-parts out of TPsot order, and writes an empty
      tile-part for an empty resolution so tile-part k is resolution k.
- [x] **#4** signed 16-bit samples, merged a669933. The change itself checked
      out against both oracles. Follow-up on branch `feat/int16-bitdepth`,
      merged ccb845c and closed: `Int16Image.BitDepth`, saturation at the
      declared depth, and the read direction gated, which it was not at any
      depth.

### What the reviews and audits found beyond them

`design/PLAN-test-rigor.md` has the measurements, the causes and the order of
work; `design/SPEC-deferred-dicom.md` specifies what #4 and #5 left for later.

- [x] The ISO/IEC 15444-4 class 1 conformance codestreams, run for the first
      time: 4 of 23 inside the standard's limits, 5 after #5; OpenJPEG 23 of
      23. `TestISOConformanceClass1` holds the failures as a ratchet, in the
      gate and in CI. Branch `test/iso-conformance`, merged 93b2658, closed.
- [x] TLM wrote a one-byte tile index for any tile count, and was dropped
      silently above 13,106 tile-parts. Branch `fix/tlm-tile-index-width`,
      merged 5647447, closed.
- [x] Pooled buffers poisoned on Put, `EncodeFloat` no longer writing the
      caller's `Options`, and concurrent decode tests. Branch `fix/pool-audit`,
      merged aa8b126, closed.
- [x] Lossy coding with tiles, wrong in both directions: a tiled image was
      quantized with steps its QCD did not carry, and a tiled file from
      another encoder was dequantized as if every tile began at the origin.
      Both are fixed, with the inverse color transform's double rounding and
      the rounding between the forward transform and the wavelet. OpenJPEG
      and OpenJPH decode this library's tiled lossy files inside the bound
      each file's QCD implies, and theirs decode here to within one count of
      their own decode. Branch `fix/lossy-tiles`, merged, closed.
- [x] The lossless encoder under-declared bit-planes in QCD and could write
      full-range data that no decoder reads back, at 8 bits as at 16, signed
      and unsigned (defect 27 in the plan). The exponents are the standard's
      and the guard bits are measured, to seven and then an error. OpenJPEG
      decodes 1,080 full-range lossless files exactly and OpenJPH the 540 HT
      ones; 132 of them decoded wrong or were refused before. Branch
      `fix/lossless-bit-planes`, cut from `fix/lossy-tiles` while that was
      landing and rebased onto `main` once it had, merged 7562f05, closed.
- [x] Code-blocks with fewer coding passes than bit-planes, which is every
      rate-controlled lossy file, decoded as if complete; and
      `ProgressiveDecoder` reading every layer's packet as a first layer. Both
      now decode to what OpenJPEG decodes, whole and at every prefix of the
      quality layers. Branch `fix/truncated-passes`, merged, closed.
- [x] Features the decoder parsed and did not apply (code-block styles, POC,
      COC, QCC, RGN, PPM, PPT, everything in a tile-part header) returned wrong
      samples with a nil error. Each is now decoded or refused by name with
      `ErrUnsupportedFeature`. Decoded: the reset, causal and
      segmentation-symbol code-block styles, POC, QCD and QCC in a tile-part
      header, a COC or QCC in force for every component, RPCL across
      components on different grids, and a Part 1 codestream that carries CAP.
      Refused: bypass, termination on each pass, components that differ in
      coding style or quantization, derived quantization, real regions of
      interest, PPM, PPT, HT refinement passes. 8 of 23 conformance files are
      inside the limits, the other 15 are refused, and none decodes wrong.
      Branch `fix/refuse-undecoded`, merged, closed.
- [x] Tests for the internal packages anchored to the standard: every package
      is back above 90% (`internal/codestream` 74.2% to 94.5%), and
      `scripts/coverage.sh` holds the floor in the gate. Branch
      `test/internal-coverage`, merged 0b50e60, closed.
- [x] Unreachable code and stale document references fail the gate
      (`scripts/deadcode.sh`, `scripts/checkdocs.py`), and
      `scripts/release-check.sh` is what has to pass before a tag. Branch
      `gate/dead-code-and-docs`.
- [x] `Options.WriteTilePartLengths`, TLM without PLT. Branch
      `feat/tlm-without-plt`.
- [x] CI builds OpenJPEG 2.5.4 and OpenJPH 0.33.0 from pinned commits
      (`scripts/build-oracles.sh`). The first CI run of the capability
      inventory showed the gate had been running against three different
      OpenJPEG builds: Homebrew's 2.5.4 here, apt's 2.5.4 on the amd64 runner
      and apt's 2.5.0 on the arm64 runner. Its two failures were neither a
      release difference: Homebrew builds without JPIP, and OpenJPEG reads
      signed 8-bit raw input through plain `char`, which is unsigned on Linux
      arm64. Branch `ci/pin-oracles`, merged dcbbffb, closed.
- [x] Seven gate rows ran a named test and trusted the exit status, which is 0
      when the name matches nothing; they now require the test's own pass
      line. `go vet` for linux/386 is in the gate, after a test file that had
      never compiled there. The README's count of gate checks is compared
      with the gate's own on a strict run. Branch `gate/named-tests-and-386`,
      merged f8872c4, closed.
- [x] Three defects in which a file came out or went in wrong with no error
      (46, 50 and 52 in the plan). RPCL, PCRL and CPRL over subsampled
      components were written in an order no other decoder reads; CPRL too,
      which the plan and the inventory had as exact. A precinct at a tile's
      corner could be walked twice with subsampled components, reading and
      writing, found while fixing the first. And `ColorSpaceSYCC` wrote
      enumerated colorspace 1 where sYCC is 18. Each has a test anchored to
      the standard or to an OpenJPEG file, gate rows in both directions (95
      in all) and a mutation; the inventory records the three writing grades
      as verified and has rows that reach CPRL and the tile corner. Branch
      `fix/written-wrong`, opened 2026-12-19 from f8872c4 and rebased onto
      f84ec57 on 2026-12-22, open. Merged 73c89d8 by the lead on
      2026-12-22, closed.
- [x] The suite runs for linux/386 in CI, and three defects found on the way
      to it are fixed (54, 55 and 56 in the plan). A codestream's geometry
      did not fit a 32-bit `int`: a positional-order codestream of 18
      resolutions stopped the reader with a divide by zero on 386, and eleven
      more sums, shifts and ceilings went wrong for 33 resolutions, for an
      image ending near 2^31-1 or for a length near 2^31 in the file. A
      decode area was compared with code-blocks on the wrong grid, and
      returned other samples for subsampled components and for an image with
      an offset, on every platform. And the packet index could be made to
      allocate without limit by a small file. The mutation harness now
      requires each test it names to have run and reads a mutant that does
      not build as an error; nothing on `main` had been passing for want of
      either. LRCP and RLCP with a precinct partition over subsampled
      components have gate rows. Four more came from what a header alone
      can make a reader build (57 to 60 in the plan). A decode sets up every
      precinct a header describes, so a 210-byte file declaring 4096x4096
      under the smallest precincts cost every decode entry point 10.5 GiB;
      a codestream that cannot be complete is now held to 2^19 precincts,
      and building precincts as packets arrive is still to do. The
      progressive decoder built a resolution's precincts again for each
      precinct (20.9 s for a valid 128x128 image, now 0.01). The tile
      decoder walked every packet a header describes after the data ended.
      Open: nothing bounds the code-blocks set up by a reduced decode or by
      the packet index (59), and a codestream cut inside a packet is read on
      from inside that packet's body (63). A test writes 55 headers field by
      field and holds every entry point to what each declares. Branch
      `fix/position-walk-32bit`,
      opened 2026-12-22 from the head of `fix/written-wrong` and rebased with
      it onto f84ec57, then onto 5a406ff and onto 6800631, the same day,
      open. Merged 9405cc8 by the lead on
      2026-12-22, closed.
- [x] Delete the functions no production path reaches, and the tests that
      exist only to cover them. Each was traced through the history first
      (`design/PLAN-test-rigor.md`, "Where the unreachable code came from"):
      114 of 124 were never reachable at any commit. Done on
      `refactor/delete-unreachable`; see the section at the top.

## Interoperability audit, 2026-08-18

Branch: `feature/codec-validation`

### Summary

This library does not produce or consume interoperable JPEG 2000. It writes a
correct-looking codestream header followed by a **private tile payload**, and it
reads only that private payload. Every codec test in the repository passes
because encoder and decoder share the same private conventions; no test compared
output against another implementation.

Established with OpenJPH (`ojph_compress`/`ojph_expand`) as an external oracle,
after confirming the oracle round-trips its own output bit-exactly.

### Fixed and verified against OpenJPH

- [x] `Rsiz` did not set bit 14 in HTJ2K mode. OpenJPH reported our files as
      "not a JPH file". Now `0x4000`, byte-identical to OpenJPH's SIZ.
- [x] `CapPcapHTJ2K` was `0x00008000`. Pcap bit *i* has value `1<<(32-i)`, so
      Part 15 is `1<<17 = 0x00020000` — the constant was two bit positions off.
- [x] The CAP marker omitted the mandatory `Ccap` field, declaring length 6.
      Part 15 requires one 16-bit `Ccap` per Pcap bit set. Now length 8 with
      `Ccap = 0x0022`, matching OpenJPH.
- [x] The multiple component transform was signalled unconditionally, including
      for 1- and 2-component images, contradicting its own comment. OpenJPH
      rejected the tile. Now gated on `numComponents >= 3`.
- [x] The MEL encoder buffer was allocated with `make([]byte, n)` while both
      writers append, prefixing the MEL stream with `n` zero bytes.
- [x] `Encode`/`Decode` never invoked the HT block coder at all. `HighThroughput`
      set the COD HT flag, wrote CAP and set Rsiz bit 14, then emitted Part 1
      MQ-coded data. Both directions used MQ, so round-trips passed and no
      conforming decoder could read the result. Now routed through
      `encodeCodeBlock`, which selects the coder the markers declare.

### Progress since (same day)

- [x] HT block **decoder** now decodes an OpenJPH-written code-block exactly
      (`TestHTDecodeOpenJPHBlock`, 64/64). Five ported defects: Scup packing,
      the VLC length mask, quad geometry, sample placement, and the complete
      absence of MEL run decoding.
- [x] HT block **encoder** ported from OpenJPH with the standard VLC tables
      generated from its `table0.h`/`table1.h`. Round-trips exactly at every
      block size (`TestHTCleanupIsExact`).
- [x] Standard **T2 packet decoding** with real multi-level tag trees. A
      single-resolution OpenJPH HTJ2K codestream now decodes exactly, 0/64
      samples different — the first conforming decode this library has managed.
- [x] Standard **T2 packet encoding** written. OpenJPH parses the resulting
      markers and packet headers and reaches block decoding.

### Interoperability achieved (verified against OpenJPH and OpenJPEG)

- [x] **OpenJPH decodes our HTJ2K output exactly** at 32, 64, 128 and 200 px
      square, at 1, 2, 3 and 4 resolutions — 0 samples different. Conforming T2
      packets are emitted for the HighThroughput path.
- [x] **We decode OpenJPH's HTJ2K output exactly**, at zero through three
      decomposition levels.
- [x] **We decode OpenJPEG's Part 1 MQ output exactly**, at one, two and three
      resolutions. The MQ block decoder had four independent defects, the first
      being that only the uniform context was seeded (Table D.7 requires
      UNIFORM=46, RUN-LENGTH=3, ZC context 0=4), so the arithmetic decoder
      desynchronised on the first decision of nearly every code-block.
- [x] The DWT multi-level drivers passed the shrunken level width as the row
      stride, so from the second decomposition level they walked the wrong
      memory. A round trip could not see it because both directions made the
      same mistake.
- [x] **The 2D DWT ran its two passes in the wrong order.** The forward filtered
      rows then columns and the inverse undid columns then rows. ISO/IEC 15444-1
      F.3.8.1 defines the inverse 2D_SR as HOR_SR then VER_SR, so the forward
      2D_SD must be VER_SD then HOR_SD. The 5/3 lifting steps floor their
      intermediates, so the orders are not interchangeable — but they are exact
      inverses of each other, which is why every round-trip test passed while no
      conforming decoder could read the output. OpenJPH now decodes our output
      exactly at 1, 2, 3 and 4 resolutions at 32, 64, 128 and 200 px, we decode
      OpenJPH's streams exactly at 0-3 decompositions, and we decode OpenJPEG's
      Part 1 MQ streams exactly at 1-3 resolutions.
- [x] `internal/dwt/conformance_test.go` is the test that could catch it:
      `TestForward53MatchesSpec` compares against a literal transcription of
      Annex F written from the equations, and `TestForward53MatchesOpenJPHCoefs`
      compares against the coefficient arrays carried in codestreams OpenJPH
      produced (`internal/dwt/testdata/ojph_*.coef`). Both fail on the old code.
- [x] **The NLT marker segment was written one byte short.** `generateNLT`
      emitted Lnlt = 5 with a one-byte Cnlt. ISO/IEC 15444-2 A.3.10 (and
      15444-15 Annex A) fix the segment at Lnlt(2) + Cnlt(2) + BDnlt(1) +
      Tnlt(1), so Lnlt is 6 and Cnlt is sixteen bits wide. OpenJPH rejects
      anything else outright — `param_nlt::read` requires `length == 6` and
      reports "Unsupported NLT type" (ojph_params.cpp:2256). This repository's
      own parser already required 6, so `EncodeFloat`/`EncodeHalf` output could
      not be read back by anything, including this decoder. Measured: with the
      fix, OpenEXR/OpenJPH reads go-openexr's HALF, FLOAT and UINT HTJ2K
      scanline chunks bit-identically to their uncompressed twins; without it,
      every one fails with "Unsupported NLT type 255".
- [x] The HT encoder applied initial-stripe u-coding rules to every stripe,
      emitting a MEL event and the "u > 2" UVLC modes where a conforming
      decoder expects neither. `TestHTEncodeMatchesOpenJPH` is now byte-exact.
- [x] Guard bits were 0, making Mb one or two short of the U_q the detail bands
      produce, so conforming decoders rejected the code-blocks outright.
- [x] The tag-tree encoder lacked a `known` flag and set leaf values during
      coding rather than before it, corrupting every packet with more than one
      code-block per band.
- [x] `scripts/validate.sh` gates all of the above, including `go test -race`.

### Open — remaining gaps

- [x] The HT block coder was 99.5-100% wrong in both directions; it is now
      correct, verified against OpenJPH rather than by round-trip. The
      pre-existing `TestHTEncoderDecoder` had passed throughout because it
      asserts only that signs match, excused by a comment claiming the cleanup
      pass is lossy. It is not: the cleanup pass codes every magnitude bit down
      to the coded bitplane, so decode(encode(x)) must equal x. That test
      remains in the false-assurance backlog.
- [x] T2 packet decoding now exists (`t2_packets.go`) and is wired into
      `decodeTileData`. The encoder side is written but not yet enabled.
      Previously:
- [ ] **There was no T2 packet coding on the live path.** `buildTileData` writes
      a 2-byte code-block count, a 5-byte-per-block table, then raw block data.
      Real tile data is packets with tag-tree-coded headers. `decodeTileData`
      checks that count and, on any real file, does `return nil` — yielding a
      blank image with no error. This is why `opj_decompress` parses our
      codestreams and recovers nothing, and why OpenJPH decodes our files to
      flat mid-grey.
- [ ] **Precincts are never constructed.** `InitTile` builds no `Precinct`,
      no `InclusionTree` and no `IMSBTree`, so there is nothing to feed T2.
- [ ] `internal/tcd`'s `PacketEncoder`/`PacketDecoder` and `TileEncoder`/
      `TileDecoder.EncodeCodeBlock` are referenced only by their own tests —
      dead code with respect to the public API.
- [ ] `PacketDecoder.decodeTagTreeValue` is a unary decode labelled "Simplified".
      It is correct only for a 1x1 tree (a single code-block per precinct).
      (`t2_packets.go` has a correct tag tree; `internal/tcd/t2.go` remains dead.)
- [ ] **Subbands with an odd width are not conformant.** Not the wavelet: the
      forward transform now matches Annex F and the OpenJPH coefficient
      fixtures at 17x17, 23x17, 33x33 and 45x31 up to five levels. But a
      17 px or 25 px image at two resolutions, whose LL band comes out 9 or 13
      wide, differs on 76/289 and 135/625 samples through OpenJPH, and reading
      OpenJPH's own 45x31 stream at one decomposition is 719/1395 wrong with a
      max delta of 234 — a gross mis-assignment, not a rounding error. Present
      before the DWT pass-order fix and unchanged by it. Recorded as the two
      remaining known gaps in `scripts/validate.sh`.
- [ ] **Conforming T2 output is enabled only for HighThroughput.** The Part 1
      MQ path still writes the private container, because its packet headers
      need a length per coding pass and only a single length is emitted.
- [ ] SUPERSEDED: multi-resolution decoding was broken. Isolated with a 2x2 matrix:
      HT at one resolution is exact, MQ at one resolution is 63/64 wrong, HT at
      two resolutions is 63/64 wrong. So T2 and the HT block coder are correct,
      and there are two further defects — in the MQ block decoder and in the
      wavelet path — that are unrelated to the HT work.
- [ ] **Our own decoder cannot read our (now conforming) multi-resolution
      output.** Enabling the T2 encoder turned five previously passing tests
      red, all of them multi-resolution round-trips. The files themselves are
      correct — OpenJPH reads them exactly — so this is a decoder defect that
      writing a private format had been hiding.

      Localised: for an 8x8 image at two resolutions the LL band is recovered
      exactly and the HL band comes back holding a copy of LL's values, so
      packet bodies are mis-assigned across bands at res > 0. The wavelet is
      not at fault: `TestInverse53IsInverseOfForward` passes, and the forward
      transform is confirmed correct from outside by OpenJPH.
- [x] **OpenJPH decodes our HTJ2K output to the exact source samples**, at one
      and at two resolution levels (0/64 samples different in both). The T2
      packet encoder is wired into both the sequential and parallel paths. The
      remaining piece was the signalled bit-plane count: a conforming decoder
      reconstructs (v_n + 2) << (numbps - 1), and since `encodeCleanupHT` emits
      v_n = 2*mu - 2 + s with no shift of its own, numbps must be 2. At 1 the
      decoded samples come back exactly halved, which is how it was found.
- [ ] SUPERSEDED, kept for the record: **the `p = 0` convention is self-inverse.** `encodeCleanupHT` encodes with
      no bitplane shift and the decoder inverts with `(v_n + 2) >> 1`, ignoring
      p entirely. The two agree, which is why the round-trip is exact, but the
      reference positions magnitudes by `p = numbps` and signals that count in
      the packet header. OpenJPH reads our header, then fails in
      `ojph_codeblock.cpp:221` decoding the block. `TestHTEncodeMatchesOpenJPH`
      is at 69/70 bytes, the one difference being the MEL terminate byte.
      Note the U_q values our encoder computes match the decoder's ground truth
      exactly, so the significance and magnitude coding is right; it is the
      bitplane positioning that is not.

### Consequence for go-openexr

`CompressionHTJ2K256` and `CompressionHTJ2K32` produce EXR files no other tool
can read. The earlier result "all 65536 half bit patterns survive exactly" was a
round-trip measurement on the MQ path and is not evidence of HTJ2K support.

### Method note

Two near-misses worth recording. A first comparison against OpenJPH used its
default lossy settings, so the control failed and the measurement would have
been meaningless; `-reversible true` was required before the oracle was sound.
An 8x8 fixture whose first sample was 0 tripped an OpenJPH edge case and failed
its own round-trip control. In both cases the control, not the measurement,
caught the problem.
