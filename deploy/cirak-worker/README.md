# Cirak worker image and apps volume (ADR-038 W7)

The first Docker workspace needs two things the repository did not give you: an **image** a template can name, and the **apps volume** (`cirak-ws-run`, `cirak-ws-agent` and your own `claude`) with its
pin. Nothing here contacts a daemon on its own, installs anything on the host or reads a Cirak configuration file.

## What is in the image, and what is not

**A workspace's container does not run this image's own command** (ADR-038 7.3, IDLE-MAIN): the provider names `cirak-ws-run idle` from the parts volume and clears the `ENTRYPOINT`. The image's `CMD ["sleep","infinity"]` is a second line only, for a by-hand `docker run`.

`Containerfile`: a Debian base **pinned by digest**, `git`, `gh`, `ca-certificates`, `ripgrep`, `jq`, `bubblewrap` and `socat` (the wrapper `cirak-ws-run` execs `/usr/bin/bwrap` and `/usr/bin/socat`),
`gcc` and `libc6-dev` (`go test -race` needs cgo), and Go from go.dev, **verified against a sha256 you give**. The user is `10001:10001` (numeric, not root: the provider refuses any other), `HOME` is
`/home/ws`, `GOTOOLCHAIN=local` (a workspace has no route out). It builds for the architecture of the machine it is built on (arm64 or amd64).

**Not in it:** no secret, no login, no git credential or identity, no `claude`, no OpenCode, no npm. Claude Code is **not redistributed by Cirak**: its terms
(<https://code.claude.com/docs/en/legal-and-compliance>: "All rights reserved", use subject to Anthropic's terms) do not let a third party publish the binary, so no release asset and no image of Cirak holds it.
You copy the binary **you are licensed to use** into the volume; `cirak workspace apps build` takes it from a path you name and never downloads it.

## The five commands

Run them on the machine of the rootless daemon (`cirak-ws`) and, for the volume, as `cirak`. `TAG` is a release that ships `cirak-ws-parts_linux_<arch>.tar.gz` (the first one after this change).

```
# 1. cirak-ws: the image (BASE: a Debian image pinned by digest; GO_SHA256: the sha256 of the go.dev tarball of this architecture)
docker build -f deploy/cirak-worker/Containerfile --build-arg BASE=debian:trixie-slim@sha256:<64 hex> --build-arg GO_VERSION=go1.27.5 --build-arg GO_SHA256=<64 hex> -t cirak-worker:1 deploy/cirak-worker
# 2. cirak-ws: the digest the template names (see DQ-3 below: it must be a non-empty RepoDigests entry)
docker image inspect --format '{{json .RepoDigests}} user={{.Config.User}}' cirak-worker:1
# 3. cirak: the apps volume, from the signed release and your own Claude Code binary (--claude-sha256 is optional: name it if you know it)
cirak workspace apps build --out /var/lib/cirak/apps --claude /path/to/your/claude --from-release TAG
# 4. cirak: the pin of that directory, whenever you want it again
cirak workspace apps pin /var/lib/cirak/apps
# 5. put the image (`cirak-worker@sha256:...`) and the pin (`apps.volume`) into the template, then follow docs/runbooks/ADR-038-A1-docker-live-check.md 2.2 and 3.1
```

Without network on the host: download `cirak-ws-parts_linux_<arch>.tar.gz` and `checksums.txt` of the release yourself, verify the signature of `checksums.txt` (`cosign verify-blob`, the release notes
show the command), then `cirak workspace apps build --out ... --claude ... --archive FILE --checksums FILE`; that mode checks the archive against `checksums.txt` and **says it did not check the signature**.

## Reproducibility of the image

The base is pinned by digest and the Go toolchain by a sha256 you give; **the Debian packages are not**: `apt-get install` takes what the mirror serves on the day of the build (no snapshot date, no package versions), so two
builds of one Containerfile are not byte-identical. Treat the image as "this base, this Go, that day's packages", and pin the result by its own digest (DQ-3 below).

## Release follow-up

**NOT changed by the pull request (task #1693): the provenance attestation, the draft's required-asset list, the independent rebuild and the clean-binary gate do not cover `cirak-ws-parts_linux_<arch>.tar.gz` yet.**
What is true today: the archive is listed in `checksums.txt`, so the cosign signature over `checksums.txt` covers it, and `cirak workspace apps build --from-release` verifies exactly that. What is missing needs a person
with `workflow` scope (the worker's token has none, and a change to `.github/workflows/release.yml` is not the worker's to make). The exact edits:

1. `.github/workflows/release.yml`, step "Attest build provenance": add `dist/cirak-ws-parts_*.tar.gz` to `subject-path`, after `dist/cirak_*_*.tar.gz`.
2. The same file, step "Keep the archives for the independent rebuild" (`upload-artifact`): add `dist/cirak-ws-parts_*.tar.gz` to `path`.
3. The same file, the draft's required-asset list (the `for name in cirak_linux_amd64.tar.gz ... checksums.txt checksums.txt.sigstore.json install.sh` loop): add `cirak-ws-parts_linux_amd64.tar.gz cirak-ws-parts_linux_arm64.tar.gz` before `checksums.txt checksums.txt.sigstore.json install.sh`.
4. `scripts/release/check-archives.sh` (its loop over `cirak_*_*.tar.gz` and the `check-binary.sh` call) and `scripts/release/reproduce.sh` (the same loop and `plain-build.sh`): add a second loop over `cirak-ws-parts_linux_*.tar.gz` that extracts `cirak-ws-run` and `cirak-ws-agent`, runs `scripts/release/check-binary.sh` on each against the revision, and for the rebuild runs `plain-build.sh linux <arch> <out>` with `CIRAK_MAIN=./cmd/cirak-ws-run` (and `./cmd/cirak-ws-agent`), the override `plain-build.sh` already has. `internal/releasecheck` pins both scripts and will need the new cases.

`internal/releasecheck/wsparts_test.go` pins this section and fails the day `release.yml` names the archive, as a reminder to delete the section.

## Disk cost

Measured: `cirak-ws-run` 4.1 MB and `cirak-ws-agent` 4.8 MB (linux/amd64, 3.9 and 4.6 MB arm64), the release archive about 5 MB. **Estimates, not measured here (no daemon on this host):** the image
about 1 GB (Debian slim, `gcc`, `git`, `gh`, the Go toolchain of about 250 to 300 MB), its build leaves the same again in build cache until `docker builder prune`; the volume is the two programs plus the size of
your `claude` binary (a native Claude Code binary is hundreds of MB; ask `ls -l` of yours). Each workspace's own clone and caches come on top, and the provider's disk watermark is 10 GiB free.

## DQ-3: does a locally built image have a digest the template can name?

A template names `image` as `name@sha256:<64 hex>` and the provider reads it with `GET /images/<ref>/json` (`InspectImage`, `internal/workspace/docker/engine.go`); it never pulls. Whether a **locally built**
image has such a name depends on the daemon's image store: with the **classic** store a local build has an empty `RepoDigests` and `name@sha256:...` is not found (`workspace_image`); with the **containerd
image store** every named image, built or loaded, lists `name@<image id>` in `RepoDigests`, and that reference is accepted. Docker Engine 29 uses the containerd store by default on fresh installs; an
upgraded daemon keeps the classic store unless `"features": {"containerd-snapshotter": true}` is set in its daemon.json (for the rootless daemon `~/.config/docker/daemon.json`, then restart it). **No
registry is needed if that holds**; step 2 above is the check (a non-empty `RepoDigests`). This was read in Docker's documentation and in reports of the behaviour, **not run**: the rootless daemon with the
containerd store is UNVERIFIED here. If it does not hold, the smallest safe change is to accept an image **id** `sha256:<64 hex>` in a template's `image`; that is a DESIGN-QUESTION of the pull request, not made here.
