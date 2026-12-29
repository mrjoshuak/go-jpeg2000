# Contributing to go-jpeg2000

This project follows the [Contributor Covenant Code of Conduct](CODE_OF_CONDUCT.md).

## Reporting a defect

Check [DEFECTS.md](DEFECTS.md) and the open issues first. Then open an issue
with:

- the file, or the call, that goes wrong, and what you expected;
- what another decoder (OpenJPEG, OpenJPH, Kakadu) returns for it, if you
  know;
- `go version`, the operating system and the architecture.

A failing file or a failing test is the most useful thing you can send. A
security problem goes through [SECURITY.md](SECURITY.md), not an issue.

Feature requests are welcome too: say what you need it for, and name the part
of ISO/IEC 15444 it comes from if you know it.

## Pull requests

1. Fork, and branch from `main`. The module needs Go 1.21 or later.
2. Make the change, with a test that fails without it, or the file that
   shows the problem. That is all a pull request from outside needs. A
   maintainer adds the mutation entry, the capability record, the defect
   record and anything else the project keeps.
3. Run the tests you touched and the cheap checks:
   ```bash
   gofmt -l . && go vet ./...
   go test -count=1 -run '<the tests you touched>' ./<their package>
   python3 scripts/checkdocs.py
   python3 scripts/defects.py --check
   python3 scripts/capabilities.py --check
   python3 scripts/mutation/run.py --check
   ```
   CI runs the full gate, the mutation harness and coverage on the pushed
   branch. That is the one full validation of a change; you do not need to
   run them locally.
4. Write each commit message as one short line in the imperative ("Read PPT
   markers"), and do not edit `CHANGELOG.md`, `DEFECTS.md` or `defects/`.
5. Push to your fork and open the pull request. If your GitHub account is
   new, CI does not start until a maintainer approves the run; a pull request
   that shows no checks is waiting for that.

## How a change is recorded

A change is recorded in two stages, so that change branches do not collide
on the same documents.

1. **The change branch** holds code, tests, capability records, mutation
   entries and gate rows. It does not touch `CHANGELOG.md`, `DEFECTS.md` or
   `defects/`.
2. **When the branch's head has passed CI**, a maintainer adds one
   documentation-only commit on top: the defect record's new status, its
   `fixed-by` naming the commit CI validated, the tests it names, for a
   security defect the `releases` that were measured to have it,
   `DEFECTS.md` regenerated with `scripts/defects.py --write`, and a
   changelog line only if a user must read it. A branch that is rebased is
   validated again, and the record names its new head. A record cannot be
   marked fixed unless a mutation entry shows one of its tests failing
   (`scripts/defects.py --check`), so the entry is on the change branch.

A maintainer hands out defect numbers. A record is open until the commit that
fixes it is validated; an open record needs only that the tests it names
exist. An open security defect with no fix yet may keep its details private:
its record carries `embargo: until-release` and a general title. The details
go in, and the embargo line comes out, in the commit that records the fix. The top of `scripts/defects.py` has the record format.

A fix is described once, in its defect record. The changelog carries only
what a user must read: what was added and what behaves differently, written
short. A release's list of fixes is its section of the register, which
`scripts/defects.py --release` writes when a candidate is cut
([RELEASING.md](RELEASING.md)).

## Maintainers: CI on pull requests from forks

GitHub holds the workflow run of a pull request from an account that is new
to GitHub until a maintainer approves it, and says nothing: the pull request
shows no checks. A run left unapproved for 30 days is failed with no jobs started
("This run likely failed because of a workflow file issue") and cannot be
re-run.

- Read the diff of `.github/` and `scripts/` first: an approved run executes
  the contributor's code on the runners. Then use "Approve and run", or
  `gh api -X POST repos/mrjoshuak/go-jpeg2000/actions/runs/<run id>/approve`.
- `gh run list --status action_required` lists the runs that are waiting.
- A new push to the pull request's branch starts a fresh run. Without one,
  run it from a branch here:
  `git fetch origin pull/<n>/head:validate/pr-<n> && git push origin validate/pr-<n> && gh workflow run ci.yml --ref validate/pr-<n>`.

## Coding standards

- Follow [Effective Go](https://go.dev/doc/effective_go); run `gofmt` and
  `go vet`.
- Public API is in the root package; the implementation is under
  `internal/`.
- Every exported identifier has a doc comment that starts with its name.

## Testing

### The gate

`scripts/validate.sh` builds, vets, runs the suite under the race detector,
and checks the codestreams this library writes and reads against OpenJPH and
OpenJPEG. CI builds both at pinned releases with `scripts/build-oracles.sh`,
since packaged builds differ from one system to the next. To run the gate
locally, build the same pair into a scratch directory first:

```bash
bash scripts/build-oracles.sh /tmp/oracles
PATH=/tmp/oracles/bin:$PATH bash scripts/validate.sh
```

The gate also runs the ISO/IEC 15444-4 conformance codestreams, fetched once
with `scripts/fetch-conformance.sh`. `conformance_iso_test.go` lists the files
that fail; a change that makes one pass takes it off the list.

### What a test has to show

A round trip is not evidence here. Every codec defect found in v1.4.0 was
self-inverse: the encoder and the decoder deviated from the standard in the
same way, so the round trip passed while no other implementation could read
the output. So:

- **Assert against the specification**, or against a codestream another
  implementation wrote, not against this library's own output. Say where
  every expected value came from: a clause of the standard, a tool with its
  version and command, or this library (which makes the test a round trip).
- **Run a control before every external measurement**: the reference tool
  round-trips its own output first, or a broken oracle looks like a defect.
  An oracle that fails its own round trip is a gap, never a result.
- **A control does not pass through the code under test.** The positional
  walk of PCRL and CPRL is held to LRCP, which has no position in it, and not
  to RPCL, which shares the walk.
- **A time is held to a control timed in the same run**, never to a fixed
  limit, and each is run until it is well past the clock's tick (half a
  millisecond on Windows). The helper in `header_sizes_test.go` does both. A
  count of the work is better still where the code gives one.
- **A test that shows a resource bound runs under a cap of its own**, since
  on the day the bound is wrong the call does not come back. Run it inside
  `underHeapGuard` (`heapguard_test.go`), which ends the test binary and names
  the case once the heap passes a figure the test chooses.
  `TestTheHeapGuardStopsARunaway` holds the guard to that.
- **Prove a new test can fail.** A fix comes with an entry that puts the
  defect back, with the existing test that survives it and the new one that
  does not: one file, `scripts/mutation/entries/<id>.json`, named for the
  entry's id. `scripts/defects.py --check` holds every fixed defect to this: a
  test its record names must be one an entry kills, and a test named only as
  surviving does not count. A test that needs a 32-bit `int` to fail is listed with
  `"goarch": "386"`. A test that
  ran and failed is a kill, one that ran and passed a survival; a mutant that
  does not build, or a test that did not run, is an error.
- **Do not narrow a fixture to make a test pass.** A discrepancy you cannot
  explain is a defect until shown otherwise: leave a failing test at full
  range.
- **Name a test for what it asserts.** A test called a round trip compares
  the decoded samples with the input, not only the dimensions.
- **Name the gate check, in each direction**, for any setting a change adds
  or claims.
- **Widen the matrix rather than narrowing the claim.** `scripts/matrixgen`
  covers pixel types, component counts, resolution levels, tilings and both
  transforms.
- **Arithmetic on a coordinate or a length from the file does not wrap a
  32-bit `int`.** CI runs the suite for linux/386. Round with
  `codestream.CeilShift` and `codestream.CeilDiv`, and hold a length against
  what is left (`n > len(b)-pos`), not the sum against the end.
- **A header field that sizes something a reader builds gets a case in
  `header_extremes_test.go`**, at the most the header checks admit and in the
  pairs it multiplies with.
- **A gate row that runs a test proves the test ran.** `go test -run` of a
  name that matches nothing exits 0; rows in `scripts/validate.sh` use
  `named_tests`, which requires each test's own pass line.

Coverage is a floor of 90% for every package (`scripts/coverage.sh`), and
nothing more: it was 88% while seven of eight planted defects passed the
suite.

### What the gate holds besides the tests

- **No dead code.** A change removes what it supersedes. `scripts/deadcode.sh`
  fails on a function the public API cannot reach, on one no file of the
  library refers to, and, through `scripts/unreadfields`, on a struct field
  nothing in the library reads. Each check is one level deep and misses what
  the others catch, so all three run. A helper only tests use belongs in a
  `_test.go` file. A method called only through an interface (`Error`,
  `Read`), a field only a test reads, or a field kept for a feature not built
  yet goes on `scripts/deadcode-known.txt` as held, with its reason.
- **Capabilities.** `capabilities/` lists everything the standards define and
  the reference tools offer, and [CAPABILITIES.md](CAPABILITIES.md) is
  generated from it. A change that adds, fixes or removes a capability runs
  `scripts/capabilities.py --update` and commits what it rewrites; the gate
  fails on a grade that no longer matches, better or worse. A record graded
  wrong names its defect.
- **Documents.** `scripts/checkdocs.py` fails on a test, file or API member a
  document names that does not exist, and on a conformance count other than
  the test's. A document that records a past state says so with
  `<!-- checkdocs: historical -->`.

## Nothing runs without a fuse

This library allocates what a file tells it to, and on the day a bound is
wrong the run that would show it does not come back. A test run once with
nothing around it took about 515 GiB, by the system's own report, before it
was stopped; its resident size read 36 GB, because compressed pages are not
resident. So nothing is run on a developer's machine without a fuse, and
neither fuse reads the resident size.

**Every test binary has one.** Each package's `TestMain` (its
`fuse_test.go`) arms `internal/testfuse`, which reads the Go runtime's own
account of the memory it holds from the system and, past the ceiling, ends
the binary with status 3 and names the tests that were running. The ceiling
is 1,536 MiB; `J2K_TEST_FUSE_MIB` sets another. A new package gets a
`fuse_test.go`, and the gate fails for one that has none. The fuse does not
see a child process or the race detector's shadow of the heap.

**Everything else runs under `scripts/fused`:**

```bash
scripts/fused --memory 2G --time 10m -- go run ./scripts/j2kbench image.pgm 5 ht
```

It adds up what every process in the command's group holds (the physical
footprint on macOS, resident plus swap on Linux) and kills the group past the
memory ceiling (status 125) or the time (status 124, after asking first). It
runs nothing on Windows. `scripts/validate.sh`, `scripts/coverage.sh`,
`scripts/mutation/run.py` and `scripts/capabilities.py` start themselves
under it, at ceilings kept in one table in `scripts/fused`:

<!-- ceilings: the output of scripts/fused --ceilings -->
```
gate            6G   75m
mutation        5G  180m
coverage        3G   10m
inventory       3G   10m
test binary  1536M
```

To run one of those under other ceilings, run it under `scripts/fused` with
them; a script that finds a fuse around it does not start another. A
container with a memory limit is the fuse for anything run in a container.

A fuse looks fifty or two hundred times a second, and a runaway was ended up
to 422 MiB past the ceiling. `underHeapGuard` is the finer instrument for one
call.

**A ceiling comes from a measurement of what the thing reaches when nothing
is wrong**, over many runs and on a busy machine, and is made again whenever
a ceiling changes. `J2K_TEST_FUSE_REPORT=file` has every test binary add a
line with what it reached (run with `-count=1`), and `FUSED_REPORT=1` has
`scripts/fused` report the tree. A test binary's ceiling is about twice the
most the largest reached; the scripts' about four times, since they were
measured on macOS and run in CI on Linux, whose `FUSED_REPORT` line is the
figure to bring them down with. Their times are about four times the longest
CI has taken.

On 2026-12-22, on the 16 processors of an Apple M-series machine with Go
1.27:

| What                                                           | Reached                                         | Ceiling                |
| -------------------------------------------------------------- | ----------------------------------------------- | ---------------------- |
| The largest test binary, the root package's, plain or poisoned | 277 to 735 MiB by its own account               | 1,536 MiB              |
| The same under the race detector                               | 283 to 367 MiB, and the suite's processes 1,108 | 1,536 MiB              |
| The same with the heavy headers                                | 6,423 MiB in each of three runs                 | 12,800 MiB             |
| A fuzz run's coordinating process, with 4 workers and with 16  | 425 MiB and 1,762 MiB                           | 1,536 MiB, or as given |
| `scripts/validate.sh` with `STRICT=1`                          | 1,383 MiB and 755 seconds at the most           | 6 GiB and 75 minutes   |
| `scripts/mutation/run.py`                                      | 1,335 MiB and 347 seconds at the most           | 5 GiB and 3 hours      |
| `scripts/coverage.sh`                                          | 758 MiB and 50 seconds at the most              | 3 GiB and 10 minutes   |
| `scripts/capabilities.py`                                      | 704 MiB in 15 seconds                           | 3 GiB and 10 minutes   |

A mode that needs more says how much and takes exactly that. The headers the
sweep marks heavy run only so, and stop before the first under any other
ceiling:

```bash
J2K_TEST_FUSE_MIB=12800 J2K_HEADER_EXTREMES=all go test -count=1 -run '^TestHeaderExtremesCostNoMoreThanTheyDeclare$' .
```

The mutation run takes longer with every entry: with 392 of them, on
2026-12-28, it took 2,552 seconds in CI, and its ceiling is four times that.
CI now runs it as four shards on each architecture
(`scripts/mutation/run.py --shard K/4`), and the ceiling is to be set again
from the longest shard.

The gate plants a runaway under each fuse and requires it to be ended at its
ceiling.

## Running tests, benchmarks and fuzzing

```bash
go test ./...                       # all tests
go test -race ./...                 # with the race detector
go test ./internal/entropy/         # one package
go test -bench=. -benchmem ./...    # benchmarks
```

A test that sweeps many files, cuts or encodes reads a part of them under the
race detector (`underRaceDetector`) and all of them without it, and says in its
comment what the race build still holds there: a decode runs on one goroutine,
and an encode shares its work among goroutines in the same way for every image.
The gate and CI run both.

A fuzz run is a tree of processes, so it goes under `scripts/fused`:

```bash
scripts/fused --memory 2G --time 10m -- go test -fuzz=FuzzDecode -fuzztime=60s -parallel 4
scripts/fused --memory 2G --time 10m -- go test -fuzz=FuzzHTDecode ./internal/entropy/ -fuzztime=60s -parallel 4
```

Each worker is a test binary under its own fuse, so an input that makes one
allocate without end ends that worker, and Go records the input as a failure.
The coordinating process keeps about 110 MiB a worker; for more than eight,
give the run its ceilings:

```bash
J2K_TEST_FUSE_MIB=3600 scripts/fused --memory 5G --time 10m -- go test -fuzz=FuzzDecode -fuzztime=60s
```

## Project structure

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

## Standards

- **ISO/IEC 15444-1** (ITU-T T.800): the core coding system
- **ISO/IEC 15444-15** (ITU-T T.814): HTJ2K
- **ISO/IEC 15444-4**: conformance testing
- [OpenJPEG](https://github.com/uclouvain/openjpeg) and
  [OpenJPH](https://github.com/aous72/OpenJPH): the reference implementations

## Releases

Maintainers make releases as [RELEASING.md](RELEASING.md) describes, and
versions follow the rules in its [Versions](RELEASING.md#versions) section.
Before a beta or a candidate is tagged, `scripts/release-check.sh` prints
`READY` for it, which also requires that no function is marked for deletion
in `scripts/deadcode-known.txt`.

## License

By contributing, you agree that your contributions will be licensed under the
Apache License 2.0.
