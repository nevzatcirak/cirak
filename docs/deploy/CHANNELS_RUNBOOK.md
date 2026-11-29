# Release channels: Homebrew tap and npm (ADR-026 section 4.2, 4.3; slice S3)

`.github/workflows/channels.yml` publishes the two channels. It starts **only** when the maintainer publishes the
draft release (event `release: published`; there is no manual trigger), and its `tap` and `npm` jobs run in the
protected GitHub environment `release` (required reviewer: the maintainer), which holds `HOMEBREW_TAP_TOKEN`
(fine-grained, contents of `nevzatcirak/homebrew-tap` only) and `NPM_TOKEN` (granular, publish-only). A pre-release
or a tag that is not `vMAJOR.MINOR.PATCH` publishes nothing.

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
nothing is printed. The job runs `ruby -c` on the result, commits `Formula/cirak.rb` to the tap, and a `smoke` job then
runs `brew install nevzatcirak/tap/cirak && cirak version` on a Linux and a macOS runner. The `smoke` job has no
secret, so the tap must be **public before** `smoke` runs (a private tap cannot be installed without a token), and
`smoke` covers `ubuntu-24.04` and `macos-14` only: no Intel macOS, no Linux arm64, no other Linux distribution.

The tap token is used only by two steps of the `tap` job. The checkout of the tap uses it with
`persist-credentials: false`, so it is not stored in the checkout's git configuration; the push step receives it
through its own `env:` (never an expression inside `run:`, never echoed), derives the HTTP credential, masks it and
passes it to the one `git push` as a per-command environment.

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
- [ ] The environment `release` exists with the **maintainer as required reviewer** and a **deployment** branch/tag
  policy that allows only `v*` tags.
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
