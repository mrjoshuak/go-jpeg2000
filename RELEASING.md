# Releasing

## Channels

| Channel   | What it is                                                | Where                |
| --------- | --------------------------------------------------------- | -------------------- |
| main      | every change, as it lands                                 | the branch `main`    |
| beta      | offered for testing; later betas still change things      | tags `vX.Y.Z-beta.N` |
| candidate | frozen: what the release will be, unless a fault is found | tags `vX.Y.Z-rc.N`   |
| release   | a candidate, promoted                                     | tags `vX.Y.Z`        |

The branch `beta` sits on the newest beta or candidate. A user can follow it,
or run `cmd/candidate` from their own module to test against each candidate
before it is released (see the README).

## The rules

- **Every release is first a candidate of the same version**, a patch
  included. The release tag goes on the candidate's commit with nothing
  added, so whoever tested the candidate has tested the release.
- **A tag is never moved.** A fault found in a candidate is fixed
  on `main` and becomes the next candidate, `-rc.N+1`.
- **Nothing exported is removed or changed in v1.** The gate compares the
  public API with the last release (`scripts/apicompat.sh`); additions pass.
- A beta or a candidate is tagged when `scripts/release-check.sh` prints
  `READY` for it, and the branch `beta` is then fast-forwarded to it.
- Release notes name no one by `@handle`.
- **A beta or a candidate gets no GitHub Release page.** It is a tag and the
  branch `beta`, and nothing else. A page is for a release, and is published
  only on the owner's word.

## Steps

A beta, from `main`:

```bash
scripts/release-check.sh vX.Y.Z-beta.N    # the gate, the mutation harness, the dead-code check
git tag -a vX.Y.Z-beta.N -m vX.Y.Z-beta.N && git push origin vX.Y.Z-beta.N
git push origin vX.Y.Z-beta.N^{commit}:refs/heads/beta
```

A candidate also carries what the release will say, so it is written first
and lands on `main` like any change:

1. Move the entries under `[Unreleased]` in `CHANGELOG.md` into a section
   `## [X.Y.Z] - YYYY-MM-DD`.
2. `scripts/defects.py --release vX.Y.Z --at HEAD` writes the version into
   every record of the register that the candidate fixes. Commit both.
3. Once that commit is `origin/main`, `scripts/release-check.sh vX.Y.Z-rc.N`
   adds to a beta's checks that the changelog and the register are done
   (`scripts/defects.py --stamped vX.Y.Z`).
4. Tag it and fast-forward `beta`, as for a beta.

A release, on the commit of the newest candidate:

```bash
git checkout vX.Y.Z-rc.N
scripts/release-check.sh vX.Y.Z           # HEAD is that candidate, and the tag is free
git tag -a vX.Y.Z -m vX.Y.Z && git push origin vX.Y.Z
```

`--quick` before a version runs the checks of the tree, the tags, the
changelog and the register alone, to see whether the long run is worth
starting.
