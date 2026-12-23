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
- **A test built to show a resource bound runs under a cap of its own.** It
  is a test of code that allocates without limit on the day the bound is
  wrong, and a test that measures afterwards and then fails has nothing to
  say on that day, because the call does not come back. The header sweep was
  once run with no cap after a bound had been loosened, and a 96-byte header
  took about 515 GiB of the machine, by the system's own report, before it
  was stopped by hand. Run the call inside `underHeapGuard`
  (`heapguard_test.go`), which ends the test binary, naming what was
  running, once the heap grows past a figure the test chooses; and run
  anything new of this kind in a container with a memory
  limit before it is ever run on a machine that matters. The same goes for a
  measurement made by hand. The guard is itself held to this by
  `TestTheHeapGuardStopsARunaway`, which starts the test binary again as a
  child that allocates without end and requires the guard to have ended it.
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
go test -fuzz=FuzzDecode -fuzztime=60s
go test -fuzz=FuzzHTDecode ./internal/entropy/ -fuzztime=60s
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
    └── tcd/             # Tile coding
```

## JPEG 2000 Standards Reference

When implementing features, refer to:

- **ISO/IEC 15444-1** - Core coding system
- **ISO/IEC 15444-15** - HTJ2K (High-Throughput JPEG 2000)
- **ITU-T Rec. T.800** - Equivalent to Part 1
- **OpenJPEG source** - Reference implementation

## Release Process

Releases are managed by maintainers. Version numbers follow [Semantic Versioning](https://semver.org/):

- MAJOR: Incompatible API changes
- MINOR: New functionality, backward compatible
- PATCH: Bug fixes, backward compatible

Before a version is tagged, `scripts/release-check.sh vX.Y.Z` has to print
`READY`. It runs the gate in strict mode and the mutation harness, and adds
what only a release needs: the tree is clean and is what `origin/main` holds,
`go mod tidy` changes nothing, the changelog has a dated section for the
version with nothing left under Unreleased, and no function is still marked
for deletion in `scripts/deadcode-known.txt`. Code may be staged for removal
between releases; it does not ship in one.

## Getting Help

- Open an issue for questions
- Check existing issues and documentation
- Reference the JPEG 2000 standards for codec behavior questions

## License

By contributing, you agree that your contributions will be licensed under the Apache License 2.0.
