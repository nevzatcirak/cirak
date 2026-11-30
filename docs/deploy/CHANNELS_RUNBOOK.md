# Release channels: Homebrew tap and npm (ADR-026 section 4.2, 4.3; slice S3)

`.github/workflows/channels.yml` publishes the two channels. It starts **only** when the maintainer publishes the
draft release (event `release: published`; there is no manual trigger), and its `tap` and `npm` jobs run in the
protected GitHub environment `release` (required reviewer: the maintainer), which holds `HOMEBREW_TAP_TOKEN`
(fine-grained, contents of `nevzatcirak/homebrew-tap` only) and `NPM_TOKEN` (granular, publish-only). A pre-release,
a draft or a tag that is not `vMAJOR.MINOR.PATCH` publishes nothing: both channel jobs skip a pre-release, so a
release candidate (`v0.1.0-rc1`) exercises only the GitHub release (build, gates, signature, draft, publication) and
reaches neither the tap nor npm.

**The tap contract is authoritative (maintainer decision D37, 2026-11-30).** The Homebrew channel follows the
contract of the tap repository `nevzatcirak/homebrew-tap`: its `README.md` and `CONTRIBUTING.md` ("Publishing
contract", "Credentials and GitHub configuration"), `AGENTS.md`, `scripts/validate-formulae.sh` and the
`validate.yml` workflow. This repository does not change the tap; if the contract cannot be met from this side the
release stops. The compliance of this workflow with each contract item is listed under "Tap contract" below.

Neither job builds from source. Each downloads the published assets, verifies the Sigstore signature of
`checksums.txt` (`cosign verify-blob`, identity: this repository's `release.yml` at the release tag), and only then
renders or assembles its channel from archives whose sha256 `checksums.txt` covers.

**Order (fail closed).** `npm` publishes irreversibly, so it has `needs: [tap, smoke]`: it runs only after the tap
commit AND the formula install on both runners succeeded. A release whose tap prerequisites are missing (no tap
repository, no tap token) fails in `tap`, `smoke` and `npm` do not run, and nothing reaches npm. After fixing the
prerequisite, re-run the failed jobs: both channels are idempotent (an identical formula is not committed twice, an
already published npm version is skipped). No status function (`always()`, `failure()`) may be added to those jobs.

## Tap

`scripts/render-formula.sh <tag> checksums.txt` fills `packaging/homebrew/cirak.rb.tmpl` (a formula, not a cask;
GoReleaser's deprecated `brews` is not used): the four archive URLs of the tag and their sha256, `bin.install "cirak"`,
and a test that runs `cirak version`. A missing, duplicated or malformed line of `checksums.txt` is an error and
nothing is printed. The job checks the rebuild gate (below), runs `ruby -c` on the result and updates
`Formula/cirak.rb` in the tap with `scripts/tap-update.sh`; a `smoke` job then
runs `brew install nevzatcirak/tap/cirak && cirak version` on a Linux and a macOS runner. The `smoke` job has no
secret, so the tap must be **public before** `smoke` runs (a private tap cannot be installed without a token), and
`smoke` covers `ubuntu-24.04` and `macos-14` only: no Intel macOS, no Linux arm64, no other Linux distribution.

**Tap update (`scripts/tap-update.sh`).** The tap is public, so nothing is checked out from it and no git is used.
The script reads `Formula/cirak.rb` through the Contents API and decides on the version in the release URL
(`/releases/download/vX.Y.Z/`), compared as semver: a tap version greater than the release is **refused** (a delayed
older release never downgrades the formula; nothing is written); the same version with identical content is a
**no-op**; otherwise it writes only that file with a single-file Contents API update that carries the current file
SHA (none for the first creation). A 409 or 422 (the file changed under it) refetches, **re-applies the same
decision** (so a newer release published meanwhile still wins) and retries, at most three times with a short pause,
never forcing; any other error stops. This choice (Contents API, not a git push) follows the contract's own first
option, needs no clone or git credential, and keeps the token in the `Authorization` of `gh api` calls only.

**One tap update at a time.** The `tap` job has the project-wide concurrency group `channels-tap` (not per tag,
`cancel-in-progress: false`), so two publications never race on the tap. GitHub keeps one running and one pending run
per group and cancels older pending ones; the downgrade check makes that safe (a cancelled older release would have
been refused anyway).

**Rebuild gate (`scripts/release-gate.sh`).** Before it touches anything the `tap` job asks the GitHub API, with the
workflow's own `GITHUB_TOKEN` and `actions: read` only (the tap token is not widened and is not used here), for the
`release.yml` run of this exact tag and commit: it must be a completed push run that concluded `success` with its jobs
"Build, gate, sign and draft" and "Independent rebuild" (the `reproduce` job) both `success`. No such run: the channel
fails and nothing is written.

**Token scope.** `HOMEBREW_TAP_TOKEN` is referenced by exactly one step of the `tap` job, the update, as that step's
`GH_TOKEN`; it is never an expression inside `run:` and is never echoed. The tap token is Contents read and write
on `nevzatcirak/homebrew-tap` only, as the contract's "Credentials" section says; a reviewed-publishing mode (pull
requests) would need more and is not used.

**macOS.** The template has a `caveats` block, shown on macOS only, that says macOS support is experimental (core
features only), as the tap README does.

## Tap contract (D37): compliance of this workflow

| Contract item (`CONTRIBUTING.md` of the tap) | Status |
|---|---|
| Build and gates upstream; stable releases only; a draft or pre-release is never published | PASS: `channels.yml` skips a draft and a pre-release (`if:` on both jobs) |
| Generated from the exact tag with HTTPS release URLs and checksums from the signed manifest | PASS: `render-formula.sh` from the cosign-verified `checksums.txt` |
| `desc`, `homepage`, `version`, `license`, per-platform `url`/`sha256`, `bin.install`, a `cirak version` test, macOS caveat | CHANGED: caveat added; the explicit `version` line is **dropped**: `brew audit --strict` reported "`version 0.1.0` is redundant with version scanned from URL" (measured on `ubuntu-24.04` and `macos-15`), and the version stays in every release URL, in `.versions.stable` and in the `cirak version` test |
| Update only the owned file against the latest `main`; single-file Contents API with the current SHA; refetch and retry on conflict, no force | PASS: `tap-update.sh` (tests with a fake `gh`) |
| Serialize releases and prevent a downgrade | PASS: group `channels-tap`; semver downgrade refusal |
| Idempotent: an unchanged formula is a no-op; a tap failure is a failed channel | PASS: no-op test; the job fails and `npm` does not run |
| Rebuild gate verified before the tap update | PASS: `release-gate.sh` (the real API behaviour is UNVERIFIED until a release) |
| Token only in the tap update step; `release` environment | PASS in the workflow; the **required reviewer of `release` is still missing** (maintainer prerequisite below) |
| Inspect the tap CI before marking the package available | maintainer step (the tap README status) |

**PR-only formula audit.** `.github/workflows/formula.yml` renders the template with a fixture `checksums.txt` and runs
`brew style` and `brew audit --strict --formula` on `ubuntu-24.04` and `macos-15`, in a throwaway local tap, without
installing. It exists because the release URL path already carries `v<version>`, and it measured that the audit calls
an explicit `version` line redundant (hence dropped). What needs a real release (the download, the checksum, the installation, `brew test`, the
online audit) stays UNVERIFIED until the tap's own CI has run on a real formula.

## npm (layout A)

`scripts/build-npm.js <tag> <assets-dir> <out-dir>` checks every archive against `checksums.txt`, extracts only the
file `cirak` (a path with `..`, a link or a missing member is an error), and builds five packages: the launcher
`@nevzatcirak/cirak` and `@nevzatcirak/cirak-linux-x64`, `-linux-arm64`, `-darwin-x64`, `-darwin-arm64` (`os` and
`cpu` set, the binary inside, no `bin` entry). The launcher lists the four as `optionalDependencies` at the same
version and carries `binaries.json`, the sha256 of each packaged binary; at run time it verifies the binary against
it, then runs it with the same arguments, stdio, exit code and signals. No package has an install script. With
`--omit=optional` the launcher prints the exact `install.sh` command of its version and exits non-zero; it never
downloads. The job publishes the platform packages first and the launcher last with
`npm publish --provenance --access public --ignore-scripts` (no lifecycle script of any package runs in the publishing
job; a version that is already published is skipped, so a re-run is safe).

Every byte `build-npm.js` reads from an archive is covered by the sha256 in `checksums.txt` first (whose Sigstore
signature the job verified before), so no separate size cap is added; a member that is a symlink or a **hardlink** (tar
type `h`) is refused like any other member that is not a plain file or directory.

**What the launcher's check refuses.** It runs `lstat` on the binary, so a **symlink** in the leaf position is refused;
a **hardlink** to a regular file is a regular file and is *not* refused. The sha256 pin still holds for whatever the
path names. The check is path-based verify-then-exec: a process of the same user that can write the package directory
has a window between the read and the spawn. That is a same-user window: such a process can already run anything as
that user, and the pin protects against a replaced or tampered package, not against that user.

## Dry runs (no token, no network, nothing published)

```sh
# a fixture or a downloaded release in ./assets (the four archives and checksums.txt)
sh scripts/render-formula.sh v0.1.0 assets/checksums.txt            # the formula on stdout
node scripts/build-npm.js v0.1.0 assets /tmp/cirak-npm              # the five packages
( cd /tmp/cirak-npm/cirak && npm pack --dry-run )                   # the file list of one package
```

The Go tests (`go test ./internal/releasecheck/`) do this with a fixture release.

## First-release checklist

**Maintainer steps, not done by an agent. Every item must be verified before the first release** (that is, before the
maintainer publishes the first draft release); `channels.yml` starts on publication and cannot create any of this. The
required reviewer of the environment `release` is the human gate of both channels and stays as ADR-026 states it;
this checklist does not replace it, it records what makes the gate real.

- [ ] The **public** repository `nevzatcirak/homebrew-tap` exists (public, because `smoke` installs from it without a
  token), with a default branch the token may push to.
- [ ] The environment `release` exists with the **maintainer as required reviewer** (**still missing** at D37; the
  maintainer will add it; this workflow does not replace it) and a **deployment** branch/tag policy that allows only
  `v*` tags.
- [ ] The secret `HOMEBREW_TAP_TOKEN` is set **in the environment `release`** (fine-grained, contents read and write of
  `nevzatcirak/homebrew-tap` only).
- [ ] The secret `NPM_TOKEN` is set **in the environment `release`** (granular, publish-only for the five package
  names; the npm account owns the scope `nevzatcirak`).
- [ ] The `v*` tag **ruleset** is active (who may create, update and delete `v*` tags; see `docs/REPOSITORY_RULES.md`).

An agent can read the names and metadata of these settings but never a secret value; a missing item makes the first
release fail closed in `tap` and publishes nothing to npm (see the order above), but it is the maintainer's to fix.

Further notes:

- The npm account must own the scope `nevzatcirak`, and `NPM_TOKEN` must be allowed to publish the five names. The
  first publish of a scoped package needs `--access public` (the workflow passes it).
- Trusted publishing (OIDC) can replace `NPM_TOKEN` after the first publish; a trusted-publisher configuration that
  has not completed a publish within 2 days expires, so configure it immediately before the release that uses it
  (ADR-026 section 4.3).
- A published npm version cannot be replaced: to withdraw a bad release use `npm deprecate` and publish a new
  version. A bad formula is fixed by a new commit to the tap (the tap is a normal repository).

## UNVERIFIED until a real release

The tap commit and `brew install` on a macOS and a Linux runner, `ruby -c` and `brew style` of the rendered formula,
the npm publish with provenance and the scope ownership, and the Sigstore identity of a real release (the workflow
uses the identity `install.sh` also uses; both are untested against a published bundle).
