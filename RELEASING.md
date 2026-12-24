# Releasing

## Channels

| Channel   | What it is                                                | Where                |
| --------- | --------------------------------------------------------- | -------------------- |
| main      | every change, as it lands                                 | the branch `main`    |
| beta      | offered for testing; later betas still change things      | tags `vX.Y.Z-beta.N` |
| candidate | frozen: what the release will be, unless a fault is found | tags `vX.Y.Z-rc.N`   |
| release   | a candidate, promoted                                     | tags `vX.Y.Z`        |

The branch `beta` sits on the newest beta or candidate. Follow it, or run
`cmd/candidate` to test your module against each candidate (see the README).

## Versions

Nothing exported is removed or changed in v1; the gate compares the public
API with the last release (`scripts/apicompat.sh`). A patch may add API that
changes nothing unless a caller uses it, which is the one departure from
Semantic Versioning. A fix for a critical security defect may change or
remove what an existing function does, without changing its name or
signature. A default that changes, or a new refusal of input that used to
decode, waits for a minor release. Only the newest release gets fixes.

## The rules

- **Every release is first a candidate of the same version**, a patch
  included, and the release tag goes on the candidate's commit with nothing
  added. A tag is never moved: a fault found in a candidate is fixed on
  `main` and becomes `-rc.N+1`.
- A maintainer tags a beta or a candidate once `scripts/release-check.sh`
  prints `READY` for it and CI is green on that commit. The owner tags a
  release and publishes its GitHub Release page; a beta or a candidate gets
  none. Release notes name no one by `@handle`.

## Steps

A beta, from `main`:

```bash
scripts/release-check.sh vX.Y.Z-beta.N    # --quick first runs only the cheap checks
git tag -a vX.Y.Z-beta.N -m "go-jpeg2000 vX.Y.Z-beta.N" && git push origin vX.Y.Z-beta.N
git push origin vX.Y.Z-beta.N^{commit}:refs/heads/beta
```

A candidate first lands one documentation-only commit on `main`:

1. Move the entries under `[Unreleased]` in `CHANGELOG.md` into
   `## [X.Y.Z] - YYYY-MM-DD`: Added and Changed, short, and a line pointing
   to the section for vX.Y.Z under "Fixed, by release" in `DEFECTS.md`.
2. `scripts/defects.py --release vX.Y.Z --at HEAD` writes the version into
   each record the candidate fixes. Commit both.
3. Once that commit is `origin/main` and CI is green on it, the release
   check for `vX.Y.Z-rc.N` also checks the changelog and the register.
4. Tag it with `-m "go-jpeg2000 vX.Y.Z-rc.N"` and move `beta`, as for a beta.

A release, on the commit of the newest candidate:

```bash
git checkout vX.Y.Z-rc.N
scripts/release-check.sh vX.Y.Z           # HEAD is that candidate, and the tag is free
git tag -a vX.Y.Z -m "go-jpeg2000 vX.Y.Z" && git push origin vX.Y.Z
```
