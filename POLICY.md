# Policy

What this library holds itself to, and where to check that it does.

## What a result means

A call returns the right result or an error that names why not.

Right is what ISO/IEC 15444 says. It is measured against two independent
implementations, OpenJPEG and OpenJPH, in both directions (their files
through this decoder, this encoder's files through theirs), and against the
standard's conformance codestreams, each of which decodes within the
standard's limits or is refused by name. Where a reference departs from the
standard, the default follows the standard.

Every case known to fall short is a record in [DEFECTS.md](DEFECTS.md), open
or settled.

## How to check

| Claim                                          | Where to look                                      |
| ---------------------------------------------- | -------------------------------------------------- |
| What is read, written and refused, as measured | [CAPABILITIES.md](CAPABILITIES.md)                 |
| Every known defect and its state               | [DEFECTS.md](DEFECTS.md)                           |
| The checks behind both                         | `scripts/validate.sh`, in CI on `main` and each PR |
| That the tests would notice a fault            | `scripts/mutation/`: faults planted on purpose     |
| That a release keeps the public API            | `scripts/apicompat.sh`                             |
| That a document says what the code does        | `scripts/checkdocs.py`                             |

CI runs the tests on Linux, macOS and Windows, and on amd64, arm64 and 386. A
result that differs between them is a defect.

## Input that breaks the standard

- The default is strict. A file that is damaged, cut short or outside the
  standard is an error that says which.
- A feature of the standard that is not implemented is refused by name, with
  an error that wraps `ErrUnsupportedFeature`.
- What a cut or damaged file still holds is returned when asked for, for one
  decode (`Config.Tolerance`) or for the program (`SetDefaultTolerance`).
  `Config.Report` lists what was passed over.
- What the encoder writes is held to the references' decoders.

## Limits

What a decode costs in memory and time is bounded by the bytes it is given
and by a stated limit on the samples of one decode, whatever a header claims.
A panic, a hang or exhaustion on any input is a security defect.

The library uses no `unsafe`, no cgo and no assembly. The gate holds all
three.

## Defects and security

A defect is reported as an issue, with the file or the call and what another
decoder returns. A file that cannot be published need not be sent: what
`opj_dump` prints for it is enough to start.

A security problem is reported privately, as [SECURITY.md](SECURITY.md)
says. Its fix is published when it exists. Until then the defect is in the
register by its title alone.

## Versions

[RELEASING.md](RELEASING.md) has the rules. In short:

- Nothing exported is removed or changed in v1.
- A patch can be taken unread. It never makes a call that returned an image
  return an error, except to close a critical security defect.
- A minor release may change a default, or refuse input that used to decode
  wrong. Read its notes first.
- Only the newest release gets fixes.
- Every release is first a candidate of the same version, and the release
  tag goes on the candidate's commit with nothing added.

## Scope

The aim is to match the reference implementations feature for feature.
CAPABILITIES.md is the measured inventory of how far that has got. Nothing is
offered that an independent implementation cannot be used to check.

## Use where it matters

This library is not a medical device, and validating it for a clinical or
other critical use is the integrator's work. What it offers toward that is
above: results held to independent implementations, and every known defect
public with the release that fixed it.
