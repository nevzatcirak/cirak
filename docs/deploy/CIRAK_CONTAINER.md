# Cirak as a container: experimental, not supported (ADR-038 A1 CC1)

**Status: experimental, not supported, not shipped.** The two files in `deploy/cirak-container/` (`Containerfile`, `compose.yaml`) are the **definition** of the second deployment option of
ADR-038 A1 section 1.2 (Cirak as a container that manages workspaces through the rootless `cirak-ws` daemon). No workflow builds or publishes an image from them, `cirak upgrade` and the
package channels do not know them, and the host binary stays the default and the only supported way to run Cirak (ADR-038 A1 1.1). **The Cirak container does not ship** until slice CC1's
UNVERIFIED point (below) is shown on a real host and the preconditions of A1 1.2 are met (the migration complete, a transcript source that works without a host path, state on volumes the
operator owns). Using these files before that is your own experiment.

## What the files say

- **One daemon access: the rootless socket.** The compose file mounts exactly one host path, the directory that holds the rootless daemon's socket (`CIRAK_WS_SOCKET_DIR`, required),
  and gives the container the numeric group that owns it (`CIRAK_WS_SOCKET_GID`, required). **The rootful socket (`/var/run/docker.sock`) is never mounted**: a Cirak that held it would hold a
  root-equivalent credential (ADR-038 Q1, D67). No other daemon path, store or API is named.
- **Never root, never widened.** `user` is a numeric non-root uid:gid; `read_only: true` with a `/tmp` tmpfs; `cap_drop: ALL`; `no-new-privileges`; no `privileged`, host PID, IPC or network, no
  devices, no published port, no `cap_add`.
- **No secret anywhere.** Nothing in the image or the compose file is a secret value. A secret is only ever a **path to a file** inside the config volume, as everywhere in Cirak
  (docs/deploy/CREDENTIAL_FILES.md). The environment holds paths and addresses only.
- **The release is verified before it is unpacked**, as `install.sh` and `cirak upgrade` do: the sha256 of the archive against `checksums.txt`, and the cosign bundle of `checksums.txt` against
  `https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/tags/<the tag you build>` and the GitHub Actions issuer. The tag is a required build argument with no default.
- **Every base image is yours and pinned by digest.** `FETCH_IMAGE` (curl, tar, grep, sha256sum and cosign) and `RUNTIME_IMAGE` (a minimal image) have **no default**; the build stops when `FETCH_IMAGE` is not
  `name@sha256:...`. The compose file takes the image you built through `CIRAK_IMAGE` (required). Nothing here names a digest because none was checked.
- **State on volumes.** `cirak-state` (read-write) and `cirak-config` (read-only, `CIRAK_CONFIG=/etc/cirak/config.json`) are named volumes; the build context is empty (`.dockerignore`).

## UNVERIFIED (settled by a live check, not here)

1. **How a container user may use the rootless socket.** This file tries one shape (`group_add` with the numeric group that owns the socket). Whether the container can then connect, and **only** to that
   socket, is not shown. Other shapes (a mapped uid, a socket proxy) are not tried. **If no mount gives the container the rootless socket and no other daemon access, the Cirak container does not ship.**
2. Whether `cirak serve` runs on a read-only root filesystem with `HOME=/var/lib/cirak` and `XDG_STATE_HOME=/var/lib/cirak/state`, and whether the guarded key `workspace.docker.host` is accepted from a
   container's environment (the config file in the config volume is the other way).
3. How the config volume is filled (`cirak init` is interactive; nothing here designs it) and whether the cosign bundle, `curl` and the base images behave as described on your registry mirror.

## Checking the files (no daemon, no build)

`go test ./internal/releasecheck -run 'Container|Compose'` parses both files and lints them: the compose file's plain YAML subset, the mounts (never `docker.sock`), the user, the secret scan, the
Containerfile's verification order, its digest-pinned arguments, and that no workflow mentions them. CI does nothing more: it never builds an image.
