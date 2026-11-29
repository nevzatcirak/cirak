# Release channels: Homebrew tap and npm (ADR-026 section 4.2, 4.3; slice S3)

`.github/workflows/channels.yml` publishes the two channels. It starts **only** when the maintainer publishes the
draft release (event `release: published`; there is no manual trigger), and its `tap` and `npm` jobs run in the
protected GitHub environment `release` (required reviewer: the maintainer), which holds `HOMEBREW_TAP_TOKEN`
(fine-grained, contents of `nevzatcirak/homebrew-tap` only) and `NPM_TOKEN` (granular, publish-only). A pre-release
or a tag that is not `vMAJOR.MINOR.PATCH` publishes nothing.

Neither job builds from source. Each downloads the published assets, verifies the Sigstore signature of
`checksums.txt` (`cosign verify-blob`, identity: this repository's `release.yml` at the release tag), and only then
renders or assembles its channel from archives whose sha256 `checksums.txt` covers.

## Tap

`scripts/render-formula.sh <tag> checksums.txt` fills `packaging/homebrew/cirak.rb.tmpl` (a formula, not a cask;
GoReleaser's deprecated `brews` is not used): the four archive URLs of the tag and their sha256, `bin.install "cirak"`,
and a test that runs `cirak version`. A missing, duplicated or malformed line of `checksums.txt` is an error and
nothing is printed. The job runs `ruby -c` on the result, commits `Formula/cirak.rb` to the tap, and a `smoke` job then
runs `brew install nevzatcirak/tap/cirak && cirak version` on a Linux and a macOS runner.

## npm (layout A)

`scripts/build-npm.js <tag> <assets-dir> <out-dir>` checks every archive against `checksums.txt`, extracts only the
file `cirak` (a path with `..`, a link or a missing member is an error), and builds five packages: the launcher
`@nevzatcirak/cirak` and `@nevzatcirak/cirak-linux-x64`, `-linux-arm64`, `-darwin-x64`, `-darwin-arm64` (`os` and
`cpu` set, the binary inside, no `bin` entry). The launcher lists the four as `optionalDependencies` at the same
version and carries `binaries.json`, the sha256 of each packaged binary; at run time it verifies the binary against
it, then runs it with the same arguments, stdio, exit code and signals. No package has an install script. With
`--omit=optional` the launcher prints the exact `install.sh` command of its version and exits non-zero; it never
downloads. The job publishes the platform packages first and the launcher last with
`npm publish --provenance --access public` (a version that is already published is skipped, so a re-run is safe).

## Dry runs (no token, no network, nothing published)

```sh
# a fixture or a downloaded release in ./assets (the four archives and checksums.txt)
sh scripts/render-formula.sh v0.1.0 assets/checksums.txt            # the formula on stdout
node scripts/build-npm.js v0.1.0 assets /tmp/cirak-npm              # the five packages
( cd /tmp/cirak-npm/cirak && npm pack --dry-run )                   # the file list of one package
```

The Go tests (`go test ./internal/releasecheck/`) do this with a fixture release.

## Before the first release (maintainer steps, not done by an agent)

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
