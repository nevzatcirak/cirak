# Cirak worker image and apps volume (ADR-038 W7)

The first Docker workspace needs two things the repository did not give you: an **image** a template can name, and the **apps volume** (`cirak-ws-run`, `cirak-ws-agent` and your own `claude`) with its
pin. Nothing here contacts a daemon on its own, installs anything on the host or reads a Cirak configuration file.

## What is in the image, and what is not

**A workspace's container does not run this image's own command** (ADR-038 7.3, IDLE-MAIN): the provider names `cirak-ws-run idle` from the parts volume and clears the `ENTRYPOINT`. The image's `CMD ["sleep","infinity"]` is a second line only, for a by-hand `docker run`.

`Containerfile`: a Debian base **pinned by digest**, `git`, `gh`, `ca-certificates`, `ripgrep`, `jq`, `bubblewrap` and `socat` (the wrapper `cirak-ws-run` execs `/usr/bin/bwrap` and `/usr/bin/socat`),
`gcc` and `libc6-dev` (`go test -race` needs cgo), and Go from go.dev, **verified against a sha256 you give**. The user is `10001:10001` (numeric, not root: the provider refuses any other), `HOME` is
`/home/ws`, `GOTOOLCHAIN=local` (a workspace has no route out). It builds for the architecture of the machine it is built on (arm64 or amd64).

**The usual small tools (LIVE-5, task #2121).** Both images also hold what an agent uses all day, as Debian packages of a second `apt-get install` line: `curl`, `procps` (`ps`, `pgrep`, `free`), `iproute2` (`ss`), `lsof`, `unzip`, `less`, `make`, `patch` and `file`; `jq` was already there. Before this change the Go-only image had none of them except `jq`, and the polyglot one the same plus Python. The build lists the setuid and setgid files before and after that line and **stops if the line added one** (none of these packages ships one in Debian; the check is the guard, and `internal/workspace/docker` runs its comparison on fake lists). `curl` follows the network rule that was already there: a workspace reaches only what its egress proxy allows; nothing about the proxy or the templates changed. Nothing is downloaded by that line while building except the packages themselves, and the base stays pinned by digest; the packages, as before, are the mirror's of the day of the build (see Reproducibility below).

**What it costs (an estimate; not built, there is no daemon and no Debian trixie here):** the packages' own installed sizes in the Ubuntu 24.04 package metadata add up to about 18 MB (`libmagic-mgc` 8.3 MB of it, `iproute2` 3.6 MB, `procps` 2.4 MB, `libcurl4` 0.9 MB, `curl` 0.6 MB, the others under 0.5 MB each), so **about 20 MB with their small libraries** in the unpacked image on either architecture; trixie's figures differ a little. Measure it with `docker image ls` on the first build.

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

The parts without Claude Code (the wrapper and the agent only, `--without-claude` in place of `--claude FILE`) are what removing a workspace, exporting it, publishing a branch and clearing its cache need; a template with `agent` and no `claude_cli` runs from them, and Cirak never brings Claude Code along: a run of Claude needs the build with your own binary.

Without network on the host: download `cirak-ws-parts_linux_<arch>.tar.gz` and `checksums.txt` of the release yourself, verify the signature of `checksums.txt` (`cosign verify-blob`, the release notes
show the command), then `cirak workspace apps build --out ... --claude ... --archive FILE --checksums FILE`; that mode checks the archive against `checksums.txt` and **says it did not check the signature**.

## Reproducibility of the image

The base is pinned by digest and the Go toolchain by a sha256 you give; **the Debian packages are not**: `apt-get install` takes what the mirror serves on the day of the build (no snapshot date, no package versions), so two
builds of one Containerfile are not byte-identical. Treat the image as "this base, this Go, that day's packages", and pin the result by its own digest (DQ-3 below).

## The polyglot variant (ADR-038 A11, task #1891)

`Containerfile.polyglot` is the Go-only image plus **Java** (Eclipse Temurin 21), **Node** 24 (with npm and corepack), **Maven** 3.9.16 and **Python** (Debian's own `python3` 3.13, `python3-venv`,
`python3-pip`). That is the default (D125, the planner's answer under the delegation): Go, Java 21, Node 24, Maven, Python. The Go-only image above stays; a template names whichever image it wants by digest.

```
docker build -f deploy/cirak-worker/Containerfile.polyglot --build-arg BASE=debian:trixie-slim@sha256:<64 hex> -t cirak-worker-polyglot:1 deploy/cirak-worker
```

**Adding the others is naming them.** `TOOLCHAINS` is a build argument, default `go temurin/21 node/24 maven/3.9.16`. For Java 17 and 25 and Node 22 name them as well (all three are pinned in
`toolchains.tsv`, both architectures):

```
--build-arg TOOLCHAINS="go temurin/17 temurin/21 temurin/25 node/22 node/24 maven/3.9.16"
```

`PATH` and `JAVA_HOME` of the image name Java 21, Node 24, Maven and Go. If `TOOLCHAINS` lacks one of them the build **stops** with a line that says which one and what to do (add it, or edit `ENV PATH`
and `JAVA_HOME` in the Containerfile); an added JDK or Node is reached by its path (`/opt/toolchains/temurin/25/bin/java`, `/opt/toolchains/node/22/bin/node`).

**Every download is pinned.** `toolchains.tsv` holds, for each toolchain and each architecture, the URL and **the hash the vendor publishes** (Adoptium's API, nodejs.org `SHASUMS256.txt`, go.dev's JSON,
the `.sha512` file of archive.apache.org), read on 2026-12-25 and checked against the downloaded file. `install-toolchains.sh` refuses to unpack anything whose hash does not match, a row that is not exactly
eight columns, a URL that is not https (a redirect must stay on https too), a destination that could leave the target directory, and a selection that is not exactly one row; the build stops. What it unpacks
is not owned by the vendor's uid and is not writable by group or others. **Nothing is downloaded when a workspace runs**: a version the repository names that is not here is the first-open installer's
(A11 section 4), not the image's.

**Sizes, measured on 2026-12-25** (the archive as downloaded and unpacked, in bytes; arm64 and amd64 are within 1 percent of each other):

| Part | Download | Unpacked (arm64) | Unpacked (amd64) |
|---|---|---|---|
| Go 1.27.5 (default) | 67 MB | 239 110 793 | 244 595 927 |
| Temurin 21.0.13.1 (default) | 206 MB | 362 372 577 | 361 808 918 |
| Node 24.24.0 (default) | 31 MB | 198 413 525 | 201 911 937 |
| Maven 3.9.16 (default) | 9 MB | 10 869 833 | 10 869 833 |
| Temurin 17.0.21.1 (added by naming) | 192 MB | 334 656 931 | 332 698 638 |
| Temurin 25.0.5.1 (added by naming) | 140 MB | 316 869 362 | 316 681 319 |
| Node 22.24.0 (added by naming) | 30 MB | 193 679 142 | 196 212 586 |

The **default set unpacks to 810 766 728 bytes (773 MiB) on arm64 and 819 186 615 bytes (781 MiB) on amd64** (the sum of the four default rows above; the same sums for the earlier, larger set matched a run of the
real installer on the real downloads, 1 260 MiB). Go is already in the Go-only image, so the polyglot image adds about **0.5 GiB** of toolchains to it, plus Debian's Python (**not measured**: no Debian trixie on
the measuring host; about 50 to 70 MB is an estimate), so the image is **about 1.7 GB** against about 1 GB for the Go-only one (an **estimate**: the image was not built, there is no daemon here). The build leaves
the same again in build cache until `docker builder prune`. Each added JDK is about 0.33 GiB and Node 22 about 0.18 GiB. **Disk:** the host has about 18 GB free and **workspaces stop at 10 GiB free** (D125),
so a polyglot image with its cache is a modest part of what is left above that line.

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
