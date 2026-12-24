# Roadmap

The goal is a complete, interoperable JPEG 2000 codec in pure Go: every
feature of ISO/IEC 15444-1 and 15444-15, and of the reference implementations
OpenJPEG and OpenJPH, read and written, each one measured against another
implementation rather than against this library's own output.

## Where things stand

- [CAPABILITIES.md](CAPABILITIES.md) has a row for every capability of the
  standards and the reference tools, with a measured grade for reading and
  for writing. A row graded refused, not offered or untested is a feature
  still to build.
- [DEFECTS.md](DEFECTS.md) lists every known defect, open or fixed, and the
  release an open one is planned for.
- The README's [Standards Compliance](README.md#standards-compliance) section
  gives how many of the ISO/IEC 15444-4 conformance codestreams decode.

A feature is done when a reference implementation reads what this library
writes, this library reads what the reference writes, and both directions
run in the gate.

## Next

**Read the rest of the conformance suite.** The conformance files this
decoder refuses are refused for a few features, each named in its error.
Besides the region of interest (under Later) they are:

- termination on each coding pass, and selective arithmetic coding bypass;
- coding styles and quantization that differ from one component to the next,
  and scalar derived quantization;
- packed packet headers (PPM and PPT).

**Fix the open defects.** Each is in [DEFECTS.md](DEFECTS.md) with the
release it is planned for, or "unscheduled".

## Later

**HT refinement passes.** The HT encoder writes the cleanup pass only, which
is conformant, and the decoder refuses a code-block with refinement passes by
name. Writing them is held to OpenJPH's decoder. Reading them waits for an
encoder that writes them, since neither reference does.

**Region-of-interest reconstruction.** A code-block that carries bit-planes
below the shift is refused by name. Decoding it waits for an encoder that
applies the shift, so the result has something to be measured against.

## How to help

A failing file or a failing test is the most useful contribution; see
[CONTRIBUTING.md](CONTRIBUTING.md).
