# Contributing to go-jpeg2000

Thank you for your interest in contributing to go-jpeg2000! This document provides guidelines and information for contributors.

## Code of Conduct

This project follows the [Contributor Covenant Code of Conduct](CODE_OF_CONDUCT.md). By participating, you are expected to uphold this code.

## How to Contribute

### Reporting Bugs

Before creating a bug report, please check existing issues to avoid duplicates. When creating a bug report, include:

- A clear, descriptive title
- Steps to reproduce the issue
- Expected vs actual behavior
- Go version (`go version`)
- Operating system and architecture
- Sample image files if applicable (or describe the image characteristics)

Known defects are in [DEFECTS.md](DEFECTS.md), generated from one record a
defect in `defects/`; the top of `scripts/defects.py` has the format, and the
gate runs its `--check`. A defect gets its record, with the next free number
and its kind, in the commit that first demonstrates it, before the fix. A
security defect whose details are not public yet is the exception: its record
carries `embargo: until-release` and a general title, and gets the details in
the release that fixes it. No record becomes `fixed`, `refused` or `held`
without the test that holds it and the commit that did it; a commit cannot
name itself, so the one after it does, and again after a rebase. Nobody types
a release: `scripts/defects.py --release vX.Y.Z --at COMMIT` writes it when a
candidate is cut, and the candidate's tag goes on the commit that holds the
result, since the release is that candidate unchanged.

### Suggesting Features

Feature suggestions are welcome! Please include:

- A clear description of the feature
- Use cases and benefits
- Any relevant JPEG 2000 standard references (ISO/IEC 15444)

### Pull Requests

1. **Fork and Clone**: Fork the repository and clone your fork locally.

2. **Branch**: Create a feature branch from `main`:
   ```bash
   git checkout -b feature/your-feature-name
   ```

3. **Develop**: Make your changes following the coding standards below.

4. **Test**: Ensure all tests pass:
   ```bash
   go test ./...
   go test -race ./...
   ```

5. **Coverage**: Every package stays at or above 90%, which the gate checks:
   ```bash
   bash scripts/coverage.sh
   ```
   A new test has to be able to fail to count for anything; see Testing below.

6. **Commit**: Write clear commit messages:
   ```
   Short summary (50 chars or less)

   More detailed explanation if necessary. Wrap at 72 characters.
   Explain the problem and why this change is needed.

   - Bullet points are fine
   - Use imperative mood ("Add feature" not "Added feature")
   ```

7. **Push and PR**: Push to your fork and create a pull request.

   If this is your first pull request here, CI will not start until a
   maintainer approves the run. A run that shows no jobs is waiting for that
   approval; it is not a problem with your change. Say so on the pull request
   if it sits for more than a few days.

### Maintainers: CI on pull requests from forks

GitHub holds the workflow run of a first-time contributor's pull request until a
maintainer approves it, and the hold is silent: the pull request shows no
checks, and nothing is sent to the maintainer beyond the pull request's own
notification. A run left unapproved is failed by GitHub 30 days after it was
created, with no jobs started and the message "This run likely failed because
of a workflow file issue", and it can no longer be re-run.

- Approve the run when the pull request arrives: the "Approve and run" button
  on the pull request, or
  `gh api -X POST repos/mrjoshuak/go-jpeg2000/actions/runs/<run id>/approve`.
  Read the diff of `.github/` and `scripts/` first; an approved run executes
  the contributor's code on the runners.
- `gh run list --status action_required` lists the runs that are waiting.
- If a run has already expired, a new push to the pull request's branch starts
  a fresh one. Without a push, fetch the branch into this repository and run
  the workflow on it by hand:
  `git fetch origin pull/<n>/head:validate/pr-<n> && git push origin validate/pr-<n> && gh workflow run ci.yml --ref validate/pr-<n>`.

## Coding Standards

### Go Style

- Follow [Effective Go](https://golang.org/doc/effective_go.html)
- Run `go fmt` before committing
- Run `go vet` to check for issues
- Use `golint` or `staticcheck` for additional linting

### Code Organization

- Public API belongs in the root package
- Internal implementation goes in `internal/` subdirectories
- Keep packages focused and cohesive
- Prefer composition over inheritance

### Documentation

- All exported functions, types, and constants must have doc comments
- Use complete sentences starting with the item name
- Include examples for complex functionality

```go
// Decode reads a JPEG 2000 image from r and returns it as an image.Image.
// The returned image type depends on the source colorspace and precision.
func Decode(r io.Reader) (image.Image, error) {
```

### Testing

Run the validation gate before opening a pull request:

```bash
bash scripts/validate.sh
```

It builds, vets, runs the suite under the race detector, and then checks the
codestreams this library writes and reads against OpenJPH and OpenJPEG. Install
those first (`brew install openjph openjpeg` on macOS); the gate reports their
absence as a skipped check rather than failing.

CI does not use a package manager's build. It builds both at pinned releases
with `scripts/build-oracles.sh`, because the packaged builds differ from one
system to the next and the gate's results are statements about what a particular
oracle did. The gate prints the OpenJPEG release it found and the one CI runs.
When a result on your machine differs from CI's, build the pinned pair into a
scratch directory and put it first on `PATH` before looking anywhere else:

```bash
bash scripts/build-oracles.sh /tmp/oracles
PATH=/tmp/oracles/bin:$PATH bash scripts/validate.sh
```

**A round-trip test is not sufficient evidence in this codebase, and historically
was not sufficient in practice.** Every codec defect found in v1.4.0 was
self-inverse: the encoder and the decoder deviated from the standard in exactly
the same way, so each was the other's only witness and the round trip passed
while no other implementation could read the output and no other
implementation's output could be read. Among them the 2D wavelet ran its two
separable passes in the wrong order — an exact inverse of itself — and the float
path wrapped in int32, invertibly. Both were invisible to a round trip at every
image size and every resolution count.

So when you touch the codec:

- Assert against the specification, or against a codestream another
  implementation wrote, rather than against this library's own output.
- Run a control before every external measurement — confirm the reference tool
  round-trips its own output first. Two failures this project spent real time on
  were a broken oracle and a fixture with no signal, both of which look exactly
  like a genuine defect.
- A control must not pass through the code under test. Two tests held the
  positional walk of PCRL and CPRL to the time RPCL takes for the same
  packets, which was right while RPCL was walked by other code and stopped
  being a control when the fix gave all three one walk: a mutation that
  slowed the walk slowed the control with it, 1.4 s against 0.7, and both
  tests passed. The control is LRCP, which has no position in it.
- A time is held to a control timed in the same run, never to a fixed limit,
  and each is run until it adds up to well past the clock's tick. Limits of
  2 s and 300 ms were passed on a machine at a load of 100 with nothing
  wrong in the code, and a control of a third of a millisecond read as 0s on
  Windows, whose clock ticks every half millisecond. The helper in
  `header_sizes_test.go` does both. A count of the work is better still,
  where the code gives one: no machine changes it.
- **A test built to show a resource bound runs under a cap of its own.** It
  is a test of code that allocates without limit on the day the bound is
  wrong, and a test that measures afterwards and then fails has nothing to
  say on that day, because the call does not come back. The header sweep was
  once run with no cap after a bound had been loosened, and a 96-byte header
  took about 515 GiB of the machine, by the system's own report, before it
  was stopped by hand. Run the call inside `underHeapGuard`
  (`heapguard_test.go`), which ends the test binary, naming what was
  running, once the heap grows past a figure the test chooses. The guard is
  itself held to this by `TestTheHeapGuardStopsARunaway`, which starts the
  test binary again as a child that allocates without end and requires the
  guard to have ended it. Behind the guard is the fuse every test binary
  runs under, which no test has to ask for, and which names the test where
  the guard names the case. And nothing is run with no fuse at all, a
  measurement made by hand included: see "Nothing runs without a fuse"
  under Development Setup.
- Prove a new test can fail. `scripts/mutation/` in the sibling go-openexr
  repository shows the pattern: break the subject deliberately and confirm the
  test dies. A test that cannot fail is not coverage.
- Widen the matrix rather than narrowing the claim. `scripts/matrixgen` covers
  pixel types, component counts, resolution levels, tilings and both transforms;
  three whole capabilities were found broken the day it was widened past 8-bit
  greyscale.

Five rules came out of the December 2026 audit (`design/PLAN-test-rigor.md`),
each from something that happened here:

- **Do not narrow a fixture to make a test pass.** A measured discrepancy you
  cannot explain is a defect until someone shows otherwise: open an issue and
  leave a failing test at full range. A 16-bit test here was once kept under 15
  bits because "the block coder loses the least significant bit". It was not
  the block coder, and half of all 16-bit values decoded wrong for months.
- **Say where every expected value came from**: a clause of the standard, a
  tool with its version and the command that ran it, or this library. The last
  makes the test a round trip, which is allowed and is not evidence.
- **Name a test for what it asserts.** A test called a round trip compares the
  decoded samples with the input. Seven here compared only the dimensions.
- **Name the gate check, in each direction, for any setting a change adds or
  claims.** Writing was checked at 16 bits long before reading was.
- **A fix adds an entry to `scripts/mutation/mutations.json`** that puts the
  defect back, with the existing test that survives it and the new one that
  does not. A test that needs a 32-bit `int` to fail is listed with
  `"goarch": "386"`. The harness counts a test that ran and failed as a
  kill and one that ran and passed as a survival; a mutant that does not
  build, or a test or subtest that did not run, is an error.
- **Arithmetic on a coordinate or a length from the file must not wrap a
  32-bit `int`.** CI runs the suite for linux/386. Round with
  `codestream.CeilShift` and `codestream.CeilDiv`, which do not add first;
  hold a length against what is left (`n > len(b)-pos`), not the sum against
  the end.
- **A header field that sizes something a reader builds gets a case in
  `header_extremes_test.go`**, at the most the header checks admit and in the
  pairs it multiplies with. A header is a few dozen bytes of the file's
  choosing; what it costs has to follow from what it declares.
- **A change removes what it supersedes, in the same change.** The gate runs
  `scripts/deadcode.sh`, which fails on any function the public API cannot
  reach, and on any function or method no file of the library refers to. A
  third of the functions in the first release had no caller, and still had
  none eleven months later; about 230 tests existed only to cover them. A
  helper only tests use belongs in a `_test.go` file. The second check is
  there because the first follows calls and has to take every exported
  method of a type that reaches an interface as called: a value put in a
  `sync.Pool` is enough. A second block encoder was an exported method of
  such a type, superseded and never removed, and the gate passed. The two
  checks are complementary and neither is enough alone: reachability from
  the public API misses an exported method of a type that reaches an
  interface, and counting references is one level deep, so it misses dead
  code that only other dead code refers to. A method that really is called
  only through an interface, an `Error` or a `Read`, goes on
  `scripts/deadcode-known.txt` as held, with the interface as its reason.

  A third check in the same script, `scripts/unreadfields`, is for what the
  first two cannot hold: a struct field nothing in the library reads. A field
  that is filled and never read is the same thing as a function that is
  never called, and it costs more to find. One was a tree of records built
  for every tile of every decode; one was a marker segment's type, stored
  and not read, so that the decoder applied one transform to a file that
  asked for another. So a field has to have a reader in the same change that
  adds it. What the check sees and does not:
  - It counts every use of a field in the library, without its tests, as a
    write or a read. An assignment, an increment, an element stored through
    the field, an `append` back into it and a composite literal, by name or
    by position, are writes. Everything else is a read. A struct compared
    with `==`, used as a map key or converted to an interface (handed to
    `fmt`, `reflect`, `encoding/binary`) is a read of every field it has.
    Putting a value in a `sync.Pool` is the one conversion that is not, or
    the block coders would be out of its sight.
  - An exported field of an exported type of the root package is the public
    API and is never reported.
  - It is one level deep, like the second check: a field read only by dead
    code, or copied only into another field nothing reads, counts as read.
    So does a read with no effect.
  - A field only a test reads is reported, since the tests are not the
    library, and so is a slice that is another's memory, where storing
    through it is the point. Either can be held on the list, with the test
    or the memory it shares as the reason. A field the parser stores for a
    feature not built yet is held with the plan step that will read it.
- **A capability has a record, and the record has a measured grade.**
  `capabilities/` lists everything the standards define and the reference
  tools offer, and [CAPABILITIES.md](CAPABILITIES.md) is generated from it. A
  change that adds, fixes or removes a capability runs
  `scripts/capabilities.py --update` and commits what it rewrites; the gate
  fails on a grade that no longer matches, better or worse. A new option gets
  a record whose probe reaches it, and a record graded wrong names its defect.
- **A document that points at something is checked.** `scripts/checkdocs.py`
  fails on a test, file or API member that does not exist, and on a
  conformance count other than the test's. A document that records a past
  state says so with `<!-- checkdocs: historical -->`.
- **A gate check that runs a test proves the test ran.** `go test -run` of a
  name that matches nothing exits 0, so a row in `scripts/validate.sh` that
  trusted the exit status kept passing after its test was renamed or deleted.
  Seven rows did. Use `named_tests` there, which requires each test's own
  pass line. The same goes for an oracle: one that fails its own round trip is
  a gap and is never read as a result.

Coverage is a floor and nothing more. Root-package coverage was 88% while
seven of eight planted defects passed the suite, every one of them on a line
the suite executes.

The gate also runs the ISO/IEC 15444-4 conformance codestreams. Fetch them once
with `scripts/fetch-conformance.sh`; without them that section is reported as a
gap. `conformance_iso_test.go` keeps a list of the files that fail, and a change
that makes one pass has to take it off the list.

- Write table-driven tests where applicable
- Include both positive and negative test cases
- Test edge cases and error conditions
- Use meaningful test names

```go
func TestDecodeRefusesTilePartsOutOfOrder(t *testing.T) {
    // ...
}
```

### Performance

- Avoid premature optimization
- Use benchmarks to measure performance changes
- Document any performance-critical code
- Prefer clarity over micro-optimizations

## Development Setup

### Prerequisites

- Go 1.21 or later
- Git

### Building

```bash
git clone https://github.com/mrjoshuak/go-jpeg2000.git
cd go-jpeg2000
go build ./...
```

### Nothing runs without a fuse

**Nothing is run on a developer's machine without a fuse.** This library
allocates what a file tells it to, and much of the work here is finding the
files for which that is too much. On the day a bound is wrong, the run that
would have shown it does not come back: it goes on until the machine has
nothing left.

On 2026-12-22 a test was run on a developer's machine with nothing around
it, and ran away. The system's own report
(`JetsamEvent-2026-12-22-063419.ips`) has the test binary at about 515 GiB,
most of it compressed, with the compressor at 70 GiB, 0.1 GiB free, swap
exhausted, and 757 other processes killed to make room. What was read at the
time was its resident size, 36 GB, and that was taken for the size of it.
**Resident size is not the thing to watch**: pages a program has only zeroed
compress to almost nothing, a compressed page is not resident, and so the
resident size understated what the process held fourteen times over.

There are two fuses, and neither reads the resident size.

**Every test binary has one, and a test does not ask for it.** Each
package's `TestMain` (its `fuse_test.go`) arms `internal/testfuse` before any
test runs. Two hundred times a second it reads the Go runtime's own account
of what the binary holds from the system, everything the runtime has mapped
less what it has given back, which counts a page the same whether the system
has compressed it or not. Past the ceiling it ends the binary with status 3
and a line that names the tests that were running. The ceiling is 1,536 MiB,
and `J2K_TEST_FUSE_MIB` sets another. A package that gets tests gets a
`fuse_test.go` like the others, and the gate fails for one that has none.
The fuse has two limits. It counts memory the runtime has mapped and nothing
has written to, so it errs toward ending a binary early. And it does not see
what the runtime did not map: a child process, and the race detector's shadow
of the heap, with which the suite's processes held 1,094 MiB where the
largest binary's own account was 323.

**Everything else is run under `scripts/fused`:**

```bash
scripts/fused --memory 2G --time 10m -- go run ./scripts/j2kbench image.pgm 5 ht
```

It runs the command in a process group of its own and, fifty times a second,
adds up what every process in the group holds. Past the memory ceiling, or
the time, it kills the whole group and says which, with status 125 for
memory and 124 for time; otherwise the command's own status comes through.
What it adds up is the physical footprint on macOS, which counts compressed
pages and is what Activity Monitor shows as memory, and the resident set
plus swap on Linux. A command past its time, or one whose fuse is
interrupted, is asked to end first and killed five seconds later, so that
the mutation harness puts back the source it has changed; past the memory
ceiling there is no asking. A fuse that is itself killed takes its command
with it. It has no way to read a process on Windows and runs nothing there.
`scripts/validate.sh`, `scripts/coverage.sh`, `scripts/mutation/run.py` and
`scripts/capabilities.py` start themselves under it, at ceilings kept in one
table in `scripts/fused`, which `scripts/fused --ceilings` prints with the
test binaries' own:

<!-- ceilings: the output of scripts/fused --ceilings -->
```
gate            6G   75m
mutation        5G   45m
coverage        3G   10m
inventory       3G   10m
test binary  1536M
```

To run one of those under other ceilings, run it under `scripts/fused` with
them: a script that finds a fuse around it does not start another.

A container with a memory limit (`docker run --memory`) is one way to have a
fuse, and not the only one. It is the one for a program neither fuse above
can hold, and it is needed for whatever runs in a container anyway, since
that has left the group `scripts/fused` watches.

What a fuse leaves open is what happens between two looks. A program that
does nothing but take memory was ended 5 to 422 MiB past its ceiling by
`scripts/fused`, and a test that does nothing else 3 to 93 MiB past by the
test binary's. Each ceiling is that far and much more below what a machine
has. `underHeapGuard` (under Testing, above) is the finer instrument, for one
call, with the name of the case; the fuse is the one that cannot be
forgotten.

**A ceiling comes from a measurement of what the thing reaches when nothing
is wrong.** It is made again when a ceiling is changed:
`J2K_TEST_FUSE_REPORT=file` has every test binary add a line to the file with
what it reached and in which tests, and `FUSED_REPORT=1` has `scripts/fused`
say what the tree reached and how long it took. Run the tests with
`-count=1` for it, since a result the go command has kept runs no binary
and adds no line. One run is not the measurement. The root package's binary
reached anything from 277 to 735 MiB over 39 runs of the suite on one tree,
by when the collector ran while the concurrency audit had 48 decodes going,
and the most while the machine was busy with other work: 540 MiB was the
most in the first 33 runs. A quiet machine is not the measurement either.

A test binary's ceiling is about twice the most the largest reaches. The
scripts' are about four times the most their trees reached over four runs,
because they were measured on macOS and run in CI on Linux. Their times are
a fuse against a hang, and are about four times the longest CI has taken,
943 seconds for the gate and 667 for the mutation harness, with ten minutes
at the least. The plain suite's processes are charged alike on the two,
306 to 375 MiB in a Linux container where the root binary's own account was
298 to 381, but the race detector's shadow and the processes of a build could
not be measured there. CI runs the gate and the mutation harness with
`FUSED_REPORT` set, and the last line of each step's log is the figure to
bring those ceilings down to twice with.

On 2026-12-22, on the 16 processors of an Apple M-series machine with Go
1.27:

| What                                                           | Reached                                         | Ceiling                |
| -------------------------------------------------------------- | ----------------------------------------------- | ---------------------- |
| The largest test binary, the root package's, plain or poisoned | 277 to 735 MiB by its own account               | 1,536 MiB              |
| The same under the race detector                               | 283 to 367 MiB, and the suite's processes 1,108 | 1,536 MiB              |
| The same with the heavy headers                                | 6,423 MiB in each of three runs                 | 12,800 MiB             |
| A fuzz run's coordinating process, with 4 workers and with 16  | 425 MiB and 1,762 MiB                           | 1,536 MiB, or as given |
| `scripts/validate.sh` with `STRICT=1`                          | 1,383 MiB and 755 seconds at the most           | 6 GiB and 75 minutes   |
| `scripts/mutation/run.py`                                      | 1,335 MiB and 347 seconds at the most           | 5 GiB and 45 minutes   |
| `scripts/coverage.sh`                                          | 758 MiB and 50 seconds at the most              | 3 GiB and 10 minutes   |
| `scripts/capabilities.py`                                      | 704 MiB in 15 seconds                           | 3 GiB and 10 minutes   |

**A mode that needs more by right says how much and takes exactly that.**
The headers the sweep marks heavy cost gigabytes by right, and run only so:

```bash
J2K_TEST_FUSE_MIB=12800 J2K_HEADER_EXTREMES=all go test -count=1 -run '^TestHeaderExtremesCostNoMoreThanTheyDeclare$' .
```

Under any other ceiling, the default included, the mode stops before its
first header and says this.

The gate holds both fuses every time it runs. A planted runaway in a test
binary and one under `scripts/fused` each have to be ended at their ceiling,
as child processes, and every package's test binary has to be under the
first.

### Running Tests

```bash
# All tests
go test ./...

# With coverage
go test -cover ./...

# With race detection
go test -race ./...

# Specific package
go test ./internal/entropy/

# Verbose
go test -v ./...
```

### Running Benchmarks

```bash
go test -bench=. ./...
go test -bench=. -benchmem ./...
```

### Fuzz Testing

```bash
scripts/fused --memory 2G --time 10m -- go test -fuzz=FuzzDecode -fuzztime=60s -parallel 4
scripts/fused --memory 2G --time 10m -- go test -fuzz=FuzzHTDecode ./internal/entropy/ -fuzztime=60s -parallel 4
```

A fuzz run is a tree of processes, the one that coordinates and a worker for
each of `-parallel`, so it goes under `scripts/fused`. Each of them is the
test binary and under its own fuse as well, and that is what makes fuzzing
safe to leave: an input that makes a worker allocate without end gets the
worker ended at its ceiling, and Go's fuzzing records the input as a failure.

Go's fuzzing keeps about 110 MiB in the coordinating process for each
worker, by the runtime's account. With four workers that process reached 425
MiB and the tree 711; with eight, 881 and 1,112; with sixteen, 1,762 MiB and
2,233 in one run, which is past the default ceiling of a test binary. For
more than eight workers, give the run its ceilings:

```bash
J2K_TEST_FUSE_MIB=3600 scripts/fused --memory 5G --time 10m -- go test -fuzz=FuzzDecode -fuzztime=60s
```

## Project Structure

```
go-jpeg2000/
├── jpeg2000.go          # Public API
├── decoder.go           # Decoding implementation
├── encoder.go           # Encoding implementation
├── colorspace.go        # Color conversion
└── internal/
    ├── box/             # JP2 box parsing
    ├── codestream/      # J2K markers
    ├── dwt/             # Wavelet transform
    ├── entropy/         # MQ coder, EBCOT, HTJ2K
    ├── mct/             # Color transform
    ├── tcd/             # Tile coding
    └── testfuse/        # The fuse every test binary runs under (tests only)
```

## JPEG 2000 Standards Reference

When implementing features, refer to:

- **ISO/IEC 15444-1** - Core coding system
- **ISO/IEC 15444-15** - HTJ2K (High-Throughput JPEG 2000)
- **ITU-T Rec. T.800** - Equivalent to Part 1
- **OpenJPEG source** - Reference implementation

## Release Process

Releases are managed by maintainers, and [RELEASING.md](RELEASING.md) says
how: betas, candidates and the release each candidate becomes. Versions
follow [Semantic Versioning](https://semver.org/) and there is no v2: nothing
exported is removed or changed, and the gate holds the public API to the last
release.

Before a beta or a candidate is tagged, `scripts/release-check.sh` has to
print `READY` for it. Besides the gate in strict mode and the mutation
harness, it asks that no function is still marked for deletion in
`scripts/deadcode-known.txt`: code may be staged for removal between
releases; it does not ship in one.

## Getting Help

- Open an issue for questions
- Check existing issues and documentation
- Reference the JPEG 2000 standards for codec behavior questions

## License

By contributing, you agree that your contributions will be licensed under the Apache License 2.0.
