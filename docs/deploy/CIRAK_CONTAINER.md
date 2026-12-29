# Cirak as a container: experimental, not supported (ADR-038 A1 CC1)

**Status: experimental, not supported, not shipped.** The two files in `deploy/cirak-container/` (`Containerfile`, `compose.yaml`) are the **definition** of the second deployment option of
ADR-038 A1 section 1.2 (Cirak as a container that manages workspaces through the rootless `cirak-ws` daemon). No workflow builds or publishes an image from them, `cirak upgrade` and the
package channels do not know them, and the host binary stays the default and the only supported way to run Cirak (ADR-038 A1 1.1). **The Cirak container does not ship** until slice CC1's
UNVERIFIED point (below) is shown on a real host and the preconditions of A1 1.2 are met (the migration complete, a transcript source that works without a host path, state on volumes the
operator owns). Using these files before that is your own experiment.

## What the files say

- **One daemon access: the rootless socket, in a dedicated directory.** The compose file mounts exactly one host path, **a dedicated directory that holds only the socket** of the rootless daemon
  (`CIRAK_WS_SOCKET_DIR`, required), **read-only**, and gives the container the numeric group that owns the socket (`CIRAK_WS_SOCKET_GID`, required). **The rootful socket
  (`/var/run/docker.sock`) is never mounted**: a Cirak that held it would hold a root-equivalent credential (ADR-038 Q1, D67). **Never mount the rootless default directory**
  (`$XDG_RUNTIME_DIR`, that is `/run/user/<uid>`): it also holds the user's D-Bus (a way to run code as the daemon's user), rootlesskit's API and rootless containerd's sockets, which is
  more daemon access than the socket. No other daemon path, store or API is named.
- **The dedicated socket directory (host side, yours to create).** Start the rootless daemon with `--host unix:///run/cirak-ws-sock/docker.sock` and make `/run/cirak-ws-sock` a directory of
  **only that socket**, owned by the daemon's user (`cirak-ws`), **mode `0750`**, group a dedicated group (the one in `CIRAK_WS_SOCKET_GID`), for example the systemd tmpfiles line
  `d /run/cirak-ws-sock 0750 cirak-ws cirak-ws-sock -` (or `2750`, see `docs/runbooks/ADR-038-W7-live-check.md` 1.4: the setgid bit gives the socket the directory's group). This is the shape the Bridge's own socket check accepts (`CheckSocket`: the socket owned by neither root nor the Bridge's user and with no
  access for others; every ancestor directory owned by root or the socket's owner and not writable by group or others). The container's group reaches the socket through that directory and nothing else. **Since W7-ACL (task #1659, D103) the Bridge's own socket check accepts only access-list entries for the user it runs as (`u:<uid>:--x` on this directory, `u:<uid>:rw-` on the socket) and no group,** so for a Cirak in a container the numeric uid it runs as is the one to name, and the group of `CIRAK_WS_SOCKET_GID` reaches nothing of that check; `deploy/cirak-container` is not changed here (DESIGN-QUESTION DQ-8 of #1659).
- **Never root, never widened.** `user` is a numeric non-root uid:gid; `read_only: true` with a `/tmp` tmpfs; `cap_drop: ALL`; `no-new-privileges`; no `privileged`, host PID, IPC or network, no
  devices, no published port, no `cap_add`.
- **No secret anywhere.** Nothing in the image or the compose file is a secret value. A secret is only ever a **path to a file** inside the config volume, as everywhere in Cirak
  (docs/deploy/CREDENTIAL_FILES.md). The environment holds paths and addresses only.
- **The release is verified before it is unpacked**, as `install.sh` and `cirak upgrade` do: the sha256 of the archive against `checksums.txt`, and the cosign bundle of `checksums.txt` against
  `https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/tags/<the tag you build>` and the GitHub Actions issuer. The tag is a required build argument with no default.
- **Every base image is yours and pinned by digest.** `FETCH_IMAGE` (curl, tar, grep, sha256sum and cosign) and `RUNTIME_IMAGE` (a minimal image) have **no default**; the build stops when **either** is not
  `name@sha256:...`. The compose file takes the image you built through `CIRAK_IMAGE` (required; the message says "an image you pinned by digest": compose cannot check it). Nothing here names a digest because none was checked.
- **A state directory the numeric user can write.** A named volume on a path that is absent from the image is created root-owned, so the image creates `/var/lib/cirak` **owned by 65532:65532** (the numeric user), and the
  state volume takes that ownership when it is first created empty.
- **State on volumes.** `cirak-state` (read-write) and `cirak-config` (read-only, `CIRAK_CONFIG=/etc/cirak/config.json`) are named volumes; the build context is empty (`.dockerignore`).

## UNVERIFIED (settled by a live check, not here)

1. **How a container user may use the rootless socket.** This file tries one shape (`group_add` with the numeric group that owns the socket). Whether the container can then connect, and **only** to that
   socket, is not shown. Other shapes (a mapped uid, a socket proxy) are not tried. **If no mount gives the container the rootless socket and no other daemon access, the Cirak container does not ship.**
2. **That the directory holds only the socket**: the directory holds only the socket, which is `ls -la` as root showing one entry, and that a **read-only bind mount** of that directory still lets the container connect (a read-only mount does not stop the use of a socket in
   Docker's documentation; connecting through this mount is not shown here).
3. That the **pre-created state directory** is what makes the state volume writable by 65532 on first use (the ownership of an empty named volume is copied from the image; not shown here).
4. Whether `cirak serve` runs on a read-only root filesystem with `HOME=/var/lib/cirak` and `XDG_STATE_HOME=/var/lib/cirak/state`, and whether the guarded key `workspace.docker.host` is accepted from a
   container's environment (the config file in the config volume is the other way).
5. How the config volume is filled (`cirak init` is interactive; nothing here designs it) and whether the cosign bundle, `curl` and the base images behave as described on your registry mirror.

## Checking the files (no daemon, no build)

`go test ./internal/releasecheck -run 'Container|Compose'` parses both files and lints them: the compose file's plain YAML subset, the mounts (never `docker.sock`), the user, the secret scan, the
Containerfile's verification order, its digest-pinned arguments, and that no workflow mentions them. CI does nothing more: it never builds an image.

## The filter in front of the daemon's socket (DOCKER-1, ADR-038 A17; experimental)

`cirak docker-filter --listen SOCKET --upstream SOCKET --state-dir DIR` is the one process that holds the daemon's socket when Cirak runs in a container: it forwards only the calls the Docker
provider makes, with the closed shapes of their bodies, and looks at every bind source again when a container starts. `compose.filtered.yaml` is the shape of the two services (the filter
with no network, `cirak` with only the filter's volume). **It cannot start Cirak yet.** The Bridge's side exists (DF-2: `CIRAK_WORKSPACE_DOCKER_MODE=filtered` accepts the filter's socket by its owner and its identity answer, and takes the daemon's uid from the filter), but the first start is DF-4's: the filter's own uid, the socket's group (`--socket-gid`), the volume's owner and the entrypoint. The file is for reading and for the lint. `go test ./internal/workspace/docker` tests the filter without a
daemon; on a GitHub-hosted runner `TestRealDockerTheWholePathOfAWorkspaceThroughTheFilter` runs a workspace's whole path through it against a real daemon.

## The first start (DOCKER-3)

What a person downloads is **one compose file** (`compose.filtered.yaml`) and **one settings example** (`.env.example`: copy it to `.env`, change the values; no secret belongs in it). `docker compose up -d` then does three things in order: the filter starts (it alone holds the Docker socket); **`cirak container-init`** runs once and exits; the Bridge starts when it has finished.

- **`cirak container-init`** writes the minimal configuration (`config.json`: remote TLS mode on the private address you chose, your named principal, the token's end a week from the start, the writer's lock directory), a **connector token in a 0600 file that is never printed**, and a self-signed certificate for the private address (`config.json` itself is 0600, the only mode the loader accepts; it also names one empty directory, `/var/lib/cirak/roots`, as the allowed root the start requires, because no session is under it). It never overwrites a file (if one is in the way it writes nothing and says which), and the second time it changes nothing. Its log says what to do next: `docker compose exec cirak cirak connect` shows the connector's values; the page to open is your proxy's. It does not write the workspace part unless you give it the flags: that needs the templates file you make (it names the images, which only you choose), then **`compose.workspaces.yaml`** as a second `-f` file (`docker compose -f compose.filtered.yaml -f compose.workspaces.yaml up -d`): it gives `cirak-init` the workspace flags (`--with-workspaces`, the templates file, the state tree, the artifact directory, the filter's socket and `--daemon-uid`: the uid of your rootless daemon is yours to say, D189), and it mounts the **state tree `${CIRAK_DATA}` into `cirak` read-write at the same absolute path the filter holds it read-only and the daemon looks for it** (before it, the Bridge had no such path in its container). Prepare `${CIRAK_DATA}` first: owned by uid 65532, mode 0710, with an execute entry for your daemon's user (`setfacl -m u:<uid>:x`). The compose files set **no** workspace variable of their own, so the configuration and the environment cannot disagree. A test reads both files and fails if a path the first start writes is under no mount of `cirak`; a real-Docker test proves the same-path mount, who can write it and what the filter sees. **What CI does not prove:** that a workspace starts (the runner's daemon is not rootless, and the filter refuses a root daemon in this mode).
- **The token ends in seven days, and renewing it is one command**: `docker compose run --rm --no-deps cirak-init token rotate --config /etc/cirak/config.json && docker compose restart cirak` (`cirak-init` holds the config volume writable; the Bridge holds it read-only and cannot rotate). The init's log prints the day it ends and this command. The certificate lasts a year (the health check pins it): renew it, with the token and the configuration unchanged, by `docker compose run --rm --no-deps cirak-init container-init --config /etc/cirak/config.json --renew-cert && docker compose restart cirak`. `cirak` restarts with the host (`restart: unless-stopped`). Leave `CIRAK_FILTER_UID` at 65533: the image gives the filter's socket directory to that uid.
- **`cirak container-health`** is the Bridge's health check: a TLS handshake with the certificate `container-init` made, pinned (the image has no shell and no curl).
- **No port is published.** The Bridge listens on a private address of a compose network (`CIRAK_SUBNET`, `CIRAK_IP`, `CIRAK_LISTEN`); you put your own proxy in front (`docs/deploy/Caddyfile.example`), published on `127.0.0.1` only. **UNVERIFIED:** whether the console accepts a loopback origin; use a name you own for `CIRAK_PUBLIC_ORIGIN`.

**What a person with ordinary Docker or Docker Desktop must know, before choosing.** There are two ways, and the first is the safer one. **(1) A rootless daemon** (`docker info` says `rootless` under Security Options; the runbook of ADR-038 A1): the wall is the operating system's, the filter a second one. **(2) Volume mode** (EXPERIMENTAL; ADR-038 A17 2.2a, slice DF-1b; the section at the end of this page), the only way with ordinary Docker (a daemon that runs as root) or Docker Desktop: no path of the host is bound, but the daemon runs as root, so **the filter in front of it is the one wall and is root-equivalent if it has a bug**. Without the two volume settings the Bridge **refuses workspaces** with `daemon_not_rootless` on such a daemon; Cirak itself still starts and answers, only the workspace part is missing.

**Not built here:** the image's build and its publishing are not in this repository (they need workflow files, which the desk adds: the text and its SHA-256 are in the task's report); the console's sign-in (DQ-DOCKER-6) is the proxy's, as today; the CI proof of the first start runs `container-init` in a real container, not the release image and not a whole Bridge.

## Ordinary Docker and Docker Desktop: volume mode

With a daemon that runs as root the filter cannot make a bind of the host's directories safe, so the state is not a directory of the host: it is **one named volume**, and the files of a workspace are a path inside it. Set `CIRAK_WORKSPACE_DOCKER_STATE_VOLUME` (and `CIRAK_WORKSPACE_DOCKER_APPS_VOLUME` for Cirak's parts), mount those volumes in the Bridge's container at `workspace.state_dir` and `workspace.apps_dir`, and start the filter with `--state-volume` (and `--apps-volume`). It needs **Docker Engine 26 or later** (the first with volume subpaths; Docker Desktop's version is the Engine's; whether Docker Desktop's file sharing changes anything is not checked). **Before you choose, what it means:**
- **No path of the host is ever named**, so a broken Cirak cannot reach the host's files, the Docker socket or another volume.
- **The daemon runs as root**: the filter is the only wall between a broken Cirak and the daemon, and it is root-equivalent if it has a bug. **A rootless daemon is the safer way** where you have one.
- A broken Cirak still holds every workspace's files, because the Bridge mounts the whole state volume and writes it.
- **One workspace's agent cannot reach another's, even with a link it plants.** The daemon follows a link inside a volume, so the filter admits only mounts of a workspace's own directories and files, **never a path inside a directory an agent writes** (`work/`, `claude/`, `opencode/`, `code/`, `cache/`); the helpers that need one of those paths are given the whole directory and the name as an argument, and the two pinned files the container gets read-only are files of the workspace's own directory, which only the Bridge writes. A link an agent plants shows the container nothing outside its mount (a real-Docker test asserts the refusal and the whole-directory mount).
- A template's user must be a uid from 65536.
- **Not in this release:** a compose file for this mode (you start the filter and mount the volumes yourself) and a run of the whole provider flow against a root daemon (the mechanism is proved, not the workspace flow). `cirak config check` says whether the settings are understood.
