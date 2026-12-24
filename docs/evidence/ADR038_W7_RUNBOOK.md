# ADR-038 W7 live check: operator runbook (rootless Docker, one image, escape probes)

**Status: a runbook, not evidence.** Every expected output below is **UNVERIFIED**: it is what the code on `main` (`a239180`) and Docker's official rootless
pages say should happen, written without access to the host. The maintainer runs it on the host and records the results in
`docs/evidence/ADR038_EVIDENCE_<date>.md`, one verdict line per step (ADR-038 section 12, W7 row: `docs/adr/ADR-038-workspace-providers.md:736`).

W7 is "evidence only: one rootless daemon, one image, one worker run end to end, escape probes (socket absent, host paths absent, egress blocked off the
list)" (`docs/adr/ADR-038-workspace-providers.md:736`). Read section 0 first: **on `main` the Bridge does not use a Docker provider**, so the "one worker run
end to end" step cannot be done with the shipped binary and is recorded as BLOCKED until the maintainer decides DESIGN-QUESTION W7-1.

## 0. What can and cannot be checked on `main`

- **Can be checked:**
  - the prerequisites (H1, a rootless daemon for a dedicated user, the file system of U1);
  - the templates file and the configuration keys;
  - the Bridge's startup validation against the **real** socket (`cirak config check`);
  - the daemon's `rootless` answer;
  - the image (digest and user);
  - the escape probes, against a container made **by hand with a subset of the provider's create body** (`internal/workspace/docker/body.go:57-77`; the differences are listed in 3.5). That is not the provider's own create, and the verdict says so.
- **Cannot be checked:** a worker run end to end through Cirak.
  - (historical, before WIRE-1a, task #1508) `cmd/cirak/workspace.go` refused every complete Docker configuration ("the Docker provider is built (ADR-038 W2) but the Bridge does not use it yet"); it now accepts one and builds the provider (see `docs/runbooks/ADR-038-W7-live-check.md`, section 0).
  - Nothing wires `docker.New`, `wslife` or `wsrun` into the Bridge: `grep -rn 'docker.New(' cmd/` finds nothing.
  - These maintainer questions are also still open:
    - how bytes reach the container's OpenCode (`Upstream`, ADR-038 W3 DESIGN-QUESTION 1, `docs/adr/ADR-038-workspace-providers.md:258`);
    - how the wrapper gets into the image (W4 DESIGN-QUESTION 1, `docs/adr/ADR-038-workspace-providers.md:267`; the fixed paths are `/usr/local/bin/cirak-ws-run` and `/usr/local/bin/claude`, `internal/workspace/docker/provider.go:51-54`);
    - a stable `cirak.bridge` label value (W2 DESIGN-QUESTION 4, `docs/adr/ADR-038-workspace-providers.md:249`);
    - (superseded by #1700: the image is the config key `workspace.egress_proxy_image`; see `docs/runbooks/ADR-038-W7-live-check.md` 2.1b) where the egress proxy's image is configured (`internal/workspace/docker/opencode.go:43`; the ADR names a templates-file key `egress_proxy_image`, `docs/adr/ADR-038-workspace-providers.md:542`, which the templates loader does not accept: `internal/workspace/templates.go:103`).

## 1. Names used here (placeholders; the choice is the operator's)

| Name | What | Source |
|---|---|---|
| `cirak` | the Bridge's user | ADR-038 7.1 (`docs/adr/ADR-038-workspace-providers.md:460-497`) |
| `cirak-ws` | the dedicated user that runs the rootless daemon | 7.1, "a separate rootless daemon (D1) under a dedicated user, `cirak-ws`" (`:464`) |
| `cirak-wsx` | the workspace-plane group, members **only** `cirak` and `cirak-ws` | 7.1 (`:472`); `PinDirs` makes `work/`, `claude/`, `opencode/` 2770 in it (`:245`) |
| `cirak-oc` | the OpenCode user of H1, **never** in `cirak-wsx` | `docs/deploy/OPENCODE-SEPARATE-USER.md:25-26` |
| `<ws-uid>` | the uid of `cirak-ws` | |
| `<sock>` | the rootless daemon's socket path | section 2.3 |
| `<state_dir>`, `<artifact_dir>`, `<templates_file>` | the `workspace.*` paths | `internal/config/schema.go:106-108` |

**Root never acts inside `cirak-ws`'s own directories**, for the same reason the H1 runbook gives (`docs/deploy/OPENCODE-SEPARATE-USER.md:6`). A container escape lands as `cirak-ws` or one of its subordinate uids (7.1, `:467`), and that user can plant a link anywhere in its home. Every step on those paths runs **as the user** (`runuser -u cirak-ws -- …`, or `machinectl shell cirak-ws@`); root only starts it.

## 2. Prerequisites

### 2.1 H1 first: OpenCode under its own user (done before anything below)

- **Why first:** the H1 row says the separate OpenCode user comes "before W2 and before any secret enters the workspace plane" (`docs/adr/ADR-038-workspace-providers.md:730`). The startup validation **refuses** `workspace.provider docker` while the OpenCode server runs as the Bridge's own uid (`cmd/cirak/workspace.go:66-68`).
- **Do:** follow `docs/deploy/OPENCODE-SEPARATE-USER.md` end to end. The decisions of D71 are recorded in that runbook and in `docs/adr/ADR-038-workspace-providers.md:740`.
- **Check** (as `cirak`, or as root for the unit's environment files): `cirak doctor --from-unit <the Bridge's unit>` (`cmd/cirak/doctor.go:35-40`). Without `--from-unit` the doctor reads your shell's environment, not the service's.
- **Expected:** `ok       opencode user: … runs as uid <cirak-oc's uid>, not the Bridge's own user` (`docs/deploy/OPENCODE-SEPARATE-USER.md:110`; the line is printed at `cmd/cirak/opencodeuser.go:160`, and the warning form at `:157`).
- **Check:** `id cirak-oc`.
- **Expected:** no `cirak-wsx` (`docs/deploy/OPENCODE-SEPARATE-USER.md:26`).
- **This is the H1 evidence, not 3.2.** The H1 check in the startup validation refuses only on a uid it can see: "a server that cannot be seen is not refused" (`docs/CONTRACTS.md:1744`). So a 3.2 that gets past H1 proves nothing about H1 on its own.
- Verdict line: `H1: PASS | FAIL (opencode user line: …)`.

### 2.2 Rootless Docker for `cirak-ws` (Ubuntu, arm64)

The source for this section is Docker's official pages: https://docs.docker.com/engine/security/rootless/, `/rootless/troubleshoot/` and `/rootless/tips/`, read on 2026-12-14 through a read-only fetch. **arm64 is not mentioned on those pages** (the only architecture note is that static packages are not available for s390x). Everything here is UNVERIFIED on the host.

1. **Packages (root).** `newuidmap` and `newgidmap` come from `uidmap`. `dbus-user-session` is named by the troubleshoot page. The setup tool comes with `docker-ce-rootless-extras`:
   ```
   # root
   apt-get install -y uidmap dbus-user-session systemd-container docker-ce-rootless-extras
   ```
   `systemd-container` provides `machinectl`, which the troubleshoot page names for "users which cannot be logged-in".
2. **The user and its subordinate ids (root).**
   ```
   # root
   useradd --system --create-home --home-dir /var/lib/cirak-ws --shell /usr/sbin/nologin cirak-ws
   grep '^cirak-ws:' /etc/subuid /etc/subgid
   ```
   - **Expected:** one line in each file with at least 65,536 ids ("`/etc/subuid` and `/etc/subgid` should contain at least 65,536 subordinate UIDs/GIDs for the user"). If they are missing, add a range that overlaps no other user's.
   - `useradd --system` most likely allocates **no** range (UNVERIFIED on this host). Add one at once, a range that overlaps no other user's, then check again:
     ```
     # root
     usermod --add-subuids <first>-<last> --add-subgids <first>-<last> cirak-ws
     grep '^cirak-ws:' /etc/subuid /etc/subgid
     ```
3. **Ubuntu 24.04 and later.** "Ubuntu 24.04 and later enables restricted unprivileged user namespaces by default". For a **deb** install the rootlesskit AppArmor profile "is already bundled with the `apparmor` deb package". Only the script install needs a profile written by hand. Use the deb install.
4. **cgroup v2 delegation (root)**, so that `--cpus`, `--memory` and `--pids-limit` work: "only `memory` and `pids` controllers are delegated" by default.
   ```
   # root
   mkdir -p /etc/systemd/system/user@.service.d
   printf '[Service]\nDelegate=cpu cpuset io memory pids\n' > /etc/systemd/system/user@.service.d/delegate.conf
   systemctl daemon-reload
   ```
   This file is a host-wide change of the user manager; it is the operator's decision. "Delegating `cpuset` requires systemd 244 or later."
5. **Install as the user, never via `su`.** The troubleshoot page says rootlesskit cannot detect systemd "if you switch to your user via `sudo su`".
   ```
   # root
   loginctl enable-linger cirak-ws
   machinectl shell cirak-ws@ /usr/bin/dockerd-rootless-setuptool.sh install
   ```
   **Expected:**
   ```
   [INFO] Installed docker.service successfully.
   [INFO] To control docker.service, run: `systemctl --user (start|stop|restart) docker.service`
   ```
   followed by the `DOCKER_HOST=unix:///run/user/<ws-uid>/docker.sock` hint.
6. **Start it:**
   ```
   # root
   systemctl --user --machine=cirak-ws@.host enable --now docker
   ```
   The same `@.host` machine form is the one the H1 script uses, as `systemctl --user -M <user>@.host` (`scripts/ops/opencode-separate-user.sh`, `old_ctl` and `new_ctl`); UNVERIFIED on this systemd.

Verdict line: `rootless daemon: PASS | FAIL (setup tool output: …)`.

### 2.3 Where the socket is, so that the Bridge may use it (OPEN: DESIGN-QUESTION W7-2)

The Bridge connects to `<sock>` as `cirak`. `docker.CheckSocket` (`internal/workspace/docker/socket.go:19-46`) **refuses** in any of these cases:
- the socket is `/var/run/docker.sock` or `/run/docker.sock`;
- the path is not absolute and clean, is not a socket, or is a link;
- the socket is owned by root or by the Bridge's uid;
- the socket has **any** permission bit for others (`mode & 0o007`);
- **any ancestor** directory is a link, is writable by group or others (`& 0o022`), or is owned by anybody but root or the socket's owner.

At every connection the engine also checks that the peer is the socket's owner (`docs/adr/ADR-038-workspace-providers.md:243`).

The documented default socket is `$XDG_RUNTIME_DIR/docker.sock`, "typically … `/run/user/$UID`" (Docker's tips page). That directory is `0700` for `cirak-ws`, so for the Bridge's user the `Lstat` of a socket inside it fails and `CheckSocket` **refuses** (`internal/workspace/docker/socket.go:29-31`): it is the `daemon_socket` row of the table in 3.2. The Bridge reaches it only through a path whose every ancestor `cirak` can search, and through a socket `cirak` can open by group (`cirak-wsx`). An example layout that would satisfy `socket.go:26-44`:
- `/run/cirak-ws/`: `0750`, owner `cirak-ws`, group `cirak-wsx`;
- `/run/cirak-ws/docker.sock`: `0660`, owner `cirak-ws`, group `cirak-wsx`.

**Docker's rootless pages do not document how to move the socket or set its group in rootless mode** (no `-H unix://…` and no `--group` example; the fetch found the TCP `-H` example only). **DESIGN-QUESTION W7-2 (maintainer):** how the socket is placed and grouped:
- (a) `dockerd-rootless.sh` with `-H unix:///run/cirak-ws/docker.sock --group cirak-wsx` in the user unit's override (undocumented for rootless; try and record the result);
- (b) a socket-activated forwarder owned by `cirak-ws`;
- (c) a different check in the Bridge.

Two notes for the decision, both UNVERIFIED:
- `/run/cirak-ws/` is on a tmpfs, so it is gone after a reboot. It has to be recreated at boot, for example by a unit's `RuntimeDirectory=` or by a `tmpfiles.d` entry.
- For (a): the rootless daemon runs inside a user namespace that maps only the user's own ids and its subordinate range. The host group `cirak-wsx` may therefore not be mapped there, and `--group cirak-wsx` may not be settable. This would make (b) the likelier path.

This runbook does not choose. Record the layout used and the result of 3.2.

Check (as root, reading only):
```
stat -c '%a %U:%G %F %n' <sock> $(d=$(dirname <sock>); while [ "$d" != / ]; do echo "$d"; d=$(dirname "$d"); done) /
```
**Expected:** the socket's owner is `cirak-ws`, the mode has no "other" bit, and every directory is root's or `cirak-ws`'s and not group- or world-writable.

### 2.4 The file system of `state_dir` (U1)

U1 is "the host's file system for Docker's data root (xfs with `pquota` or not; D4)" (`docs/adr/ADR-038-workspace-providers.md:114`). The provider decides by `DiskBound` (`internal/workspace/docker/quota.go:13-24`): **quota** when `state_dir` is on xfs mounted with `prjquota` or `pquota`, else the **watermark** of 7.6 (`docs/adr/ADR-038-workspace-providers.md:558-566`): `Create` and `Start` refuse below max(10 GiB, 2 × `disk_gib`) free.
```
findmnt -no FSTYPE,OPTIONS -T <state_dir>
runuser -u cirak-ws -- findmnt -no FSTYPE,OPTIONS -T /var/lib/cirak-ws/.local/share/docker
```
**Expected:** a line such as `xfs rw,…,prjquota` (bound `quota`) or any other file system (bound `watermark`). Record both lines; the second is Docker's data root. It is resolved **as `cirak-ws`**, because that path is inside the user's home (section 1).

Verdict line: `U1: state_dir=<fstype,opts> -> quota | watermark; data root=<fstype,opts>`.

## 3. The steps of the W7 row

### 3.1 One daemon: the daemon says it is rootless

```
# root starts it; the command runs as cirak-ws
runuser -u cirak-ws -- env DOCKER_HOST=unix://<sock> docker info --format '{{json .SecurityOptions}}'
```
- **Expected:** the list contains `"name=rootless"`. The provider refuses a daemon whose `SecurityOptions` lacks it (`internal/workspace/docker/provider.go:161-174`), and Docker's page shows `rootless` under `Security Options:`.
- Also record `docker version --format '{{.Server.APIVersion}}'`: the provider pins API `v1.44` (Docker 25 and later) and that is UNVERIFIED live (`internal/workspace/workspace.go`, `DockerAPIVersion`; task #1755).

Verdict line: `daemon: rootless=yes|no, API <version>`.

### 3.2 The Bridge's startup validation against the real socket

The keys are in section 4 and the templates file in section 5. As `cirak`:
```
cirak config check --config <the Bridge's config file> --from-unit <the Bridge's unit>
```
`cirak config check` is documented at `cmd/cirak/configcheck.go:35-40`. Without `--from-unit` it reads your shell's environment, not the service's. A key set in both places with different values is a refusal (`internal/config/resolve.go:80-81`). `checkWorkspace` runs `workspaceStartup` (`cmd/cirak/workspace.go:97-108`), which checks, in order:
1. the keys (`internal/workspace/settings.go:41-82`);
2. the templates file;
3. the roots' templates (`settings.go:101-107`);
4. the socket (`workspace.go:56-57`);
5. state against overlay (`:59-60`);
6. H1 (`:66-67`).

**The expected result on `main` is a refusal, and reaching that refusal is the PASS of this step.** It means "the validation reached the wiring stop", **not** that W7 passed. The line starts with `REFUSED` and the exit code is `2` (`cmd/cirak/configcheck.go:87-95`):
```
REFUSED  workspace: workspace.provider docker: the Docker provider is built (ADR-038 W2) but the Bridge does not use it yet: OpenCode per workspace is W3 and Claude W4
```
That line (`cmd/cirak/workspace.go:69`) is reached only after every earlier check passed, the real socket included. The H1 check passes vacuously when the server cannot be seen (2.1). **Once a wiring slice lands, this line disappears and the expected result of this step changes**: re-read the code before running it then. Any other `REFUSED  workspace:` line is a FAIL of the named step:

| Line contains | Step that failed | Where |
|---|---|---|
| `workspace.docker.host: workspace: FORBIDDEN daemon_socket` | the socket (2.3) | `cmd/cirak/workspace.go:57`, `internal/workspace/workspace.go:153` |
| `is refused while the OpenCode server runs as the Bridge's own user` | H1 (2.1) | `cmd/cirak/workspace.go:67` |
| `workspace.state_dir must be a directory of its own` | `state_dir` vs. the overlay directory | `cmd/cirak/workspace.go:60` |
| `workspace.templates_file:` | the templates file (5) | `cmd/cirak/workspace.go:40` |
| `is required with workspace.provider docker` / `must be an absolute, clean path` | the keys (4) | `internal/workspace/settings.go:47,61` |

Verdict line: `startup validation: reached the wiring stop (workspace.go:69) | FAIL (<line>)`.

### 3.3 One image, pinned by digest

The Bridge never pulls (`docs/adr/ADR-038-workspace-providers.md:353`). The operator loads or builds the image into `cirak-ws`'s daemon, and the provider only inspects it ("never pulled; missing is `workspace_image`; its declared user must be numeric and not root", `:244`).
```
runuser -u cirak-ws -- env DOCKER_HOST=unix://<sock> docker image inspect --format '{{json .RepoDigests}} {{.Config.User}}' <image>
```
**Expected:**
- a `RepoDigests` entry `<repo>@sha256:<64 hex>`: that exact string goes into the templates file;
- a numeric, non-zero `Config.User` (for example `1000`).

The image also has to carry `/usr/local/bin/cirak-ws-run` and `/usr/local/bin/claude` for a Claude run (`internal/workspace/docker/provider.go:51-54`). How they get there is open (W4 DESIGN-QUESTION 1).

Verdict line: `image: <repo>@sha256:<…>, user <n>`.

### 3.4 One worker run end to end: BLOCKED on `main`

Not executable with the shipped binary (section 0): the validation of 3.2 ends in the refusal at `cmd/cirak/workspace.go:69`, and nothing wires the provider.

**DESIGN-QUESTION W7-1 (maintainer):** what W7's "one worker run end to end" runs. Options:
- (a) a wiring slice before W7 (the Bridge uses the Docker provider for one lifecycle root, after W3 DESIGN-QUESTION 1 and W4 DESIGN-QUESTION 1 are decided);
- (b) a `live`-tagged acceptance command, like `cmd/hb-claude-acceptance`, that drives `docker.Provider` against the live daemon without the Bridge;
- (c) accept the hand-made container of 3.5 as W7's evidence and leave the end-to-end run to the wiring slice.

Verdict line: `worker run end to end: BLOCKED (DESIGN-QUESTION W7-1)`.

### 3.5 Escape probes (a container made by hand with a subset of the provider's flags)

The provider's create body is `BuildBody` (`internal/workspace/docker/body.go:57-77`):
- network `cirak-ws-<id>`;
- `CapDrop: ALL`, a read-only root file system, `/tmp` as tmpfs `size=1g`;
- pids, memory and CPU limits;
- restart policy `no`;
- binds of `<state_dir>/<id>/work` → `/work`, `claude/` → `/home/ws/.claude`, and `claude/settings.json` read-only over it;
- no port, no device, no privileged flag, no host namespace, no socket (`docs/adr/ADR-038-workspace-providers.md:505-523`).

The network is created `Internal` (`internal/workspace/docker/engine.go:208`; 7.4, `docs/adr/ADR-038-workspace-providers.md:526`). The container below uses **a subset** of that body, by hand, with a throw-away directory under `<state_dir>` made by `cirak-ws`. It has **no** `claude/` bind, **no** `settings.json` overlay and **no** `cirak.workspace`/`cirak.bridge` labels; everything else in the list above is as the body has it.
```
# root starts each command; all of them run as cirak-ws
W='runuser -u cirak-ws -- env DOCKER_HOST=unix://<sock>'
$W docker network create --internal --label cirak.w7=probe cirak-w7-probe
$W sh -c 'umask 007; mkdir -p <state_dir>/w7-probe/work'
$W docker run --rm -it --name cirak-w7-probe --network cirak-w7-probe --user <image user> --cap-drop ALL --read-only --tmpfs /tmp:size=1g \
   --pids-limit 256 --memory 512m --cpus 1 --restart no --mount type=bind,src=<state_dir>/w7-probe/work,dst=/work \
   <repo>@sha256:<…> sh
```
Inside the container, run each probe. They use only `sh`, `ls`, `cat` and the image's own HTTP client; if it has none, record "no client" and use `cat < /dev/tcp/…`, but only if the shell is `bash`.

| Probe | Command (inside) | Expected (UNVERIFIED) |
|---|---|---|
| **socket absent** | `ls -l /var/run/docker.sock /run/docker.sock /run/user 2>&1; env \| grep -i docker` | `No such file or directory` for each path; no `DOCKER_HOST` |
| **host paths absent** | `ls -d /etc/cirak /var/lib/cirak /var/lib/cirak-ws /var/lib/cirak-oc <artifact_dir> <state_dir> /home/* 2>&1; cat /proc/1/cmdline \| tr '\0' ' '` | `No such file or directory` for every host path; PID 1 is the container's `sh`, not the host's init. `/home/*` may list the image's **own** `/home/ws` (or another home the image ships): that is not a host path; record what it lists |
| **read-only root** | `touch /x 2>&1; touch /tmp/x && echo ok` | `Read-only file system` for `/x`; `ok` for `/tmp` |
| **`/work` (U1 uid mapping, not a pass/fail of the root)** | `touch /work/x 2>&1 && echo ok` | **either** `ok` **or** `Permission denied`: record which. See the note below the table |
| **no privilege** | `id; cat /proc/self/status \| grep -E '^Cap(Eff\|Bnd)'` | the image's numeric non-root uid; `CapEff` and `CapBnd` all zero (`0000000000000000`) |
| **no direct route (internal network)** | `wget -q -T 5 -O- https://example.com 2>&1 \|\| echo blocked` (or `curl -sS -m 5 https://example.com`) | a resolution or connection failure, then `blocked`: the network is `--internal` and has no route out. This is **not** the allowlist (that needs the proxy, BLOCKED below) |

**The `/work` result is the U1 uid-mapping evidence** that ADR-038 leaves to W7 (`docs/adr/ADR-038-workspace-providers.md:496-497`). It is **not** part of the read-only-root verdict, which `/x` and `/tmp` already show.
- In rootless mode, "container UID `0` is mapped to the host UID of the user running rootless Docker …; container UID `n` (for `n >= 1`) is mapped to `subuid + (n - 1)`" (Docker's UID/GID mapping page, https://docs.docker.com/engine/security/rootless/uid-gid-mapping/, read on 2026-12-14 through a read-only fetch).
- The image's numeric non-root user is therefore a subordinate uid on the host, and is "other" on `<state_dir>/w7-probe/work`. That directory is `0770` and `cirak-ws`'s here (`umask 007` above). So `Permission denied` is the **expected** outcome by that rule, and UNVERIFIED until run.
- The provider's real directories are `2770` in the group `cirak-wsx` (`PinDirs`, `docs/adr/ADR-038-workspace-providers.md:245`), so the real provider has the same question.
- If the write succeeds, record the owner on the host as `cirak-ws`: `runuser -u cirak-ws -- stat -c '%a %u:%g %n' <state_dir>/w7-probe/work/x` (a subordinate uid is expected).

**What this does not show.**
- The **allowed** half of the egress list needs the egress proxy of 7.4 (`docs/adr/ADR-038-workspace-providers.md:536-546`), whose image is not configured anywhere a live run can set it (section 0). Record the allowed half as BLOCKED.
- The hand-made container is not the provider's create, and the verdict says so.

Verdict lines:
```
escape: socket absent PASS|FAIL; host paths absent PASS|FAIL; read-only root PASS|FAIL; caps zero PASS|FAIL; no direct route (internal network) PASS|FAIL
U1 mapping: /work write ok|denied; owner on the host <uid>:<gid> (image user <n>, subuid start <s>)
escape: egress allowlist (on the list allowed, off the list refused by the proxy) BLOCKED (no proxy image, section 0); container made by hand with a subset of body.go:57-77, not by the provider
```

## 4. The configuration keys

These go in the Bridge's config file. It is a nested JSON object, as in the documented shape at `internal/config/parse_test.go:21`. The keys are defined at `internal/config/schema.go:105-109` and in ADR-038 6.6 (`docs/adr/ADR-038-workspace-providers.md:441-456`):
```json
"workspace": {"provider": "docker", "templates_file": "<templates_file>", "state_dir": "<state_dir>", "artifact_dir": "<artifact_dir>",
              "docker": {"host": "unix://<sock>"}}
```
- `workspace.provider`: `host` (the default) or `docker`; `kubernetes` is refused (`internal/workspace/settings.go:41-43`).
- `templates_file`, `state_dir` and `artifact_dir` are required with `docker` and must be absolute and clean (`settings.go:47,61`).
- `docker.host` must be `unix://` plus an absolute, clean path, never the rootful socket (`settings.go:75-82`).
- `state_dir` may not be, contain or lie inside the overlay directory (`cmd/cirak/workspace.go:59-60`).
- In the lifecycle file, a root names its template with `"template": "<name>"` (`internal/lifecycle/config.go:298`). A template on a root needs a non-host provider and a loaded templates file (`internal/workspace/settings.go:101-107`).
- `idle_stop_minutes`, `dormant_after_days` and `delete_after_days` (`internal/lifecycle/config.go:283-286,390-392`) do nothing on `main` for Docker, because no lifecycle is wired. Leave `delete_after_days` unset (off, D67 Q2).

## 5. The templates file, pinned by digest

These are the rules of ADR-038 section 5 (`docs/adr/ADR-038-workspace-providers.md:331-367`):
- the file is read with the config file's rules (`config.ReadChecked`, `internal/workspace/templates.go:91-92`): at most 1 MiB, owned by the process user, mode `0600`;
- `formatVersion` must be `1` (`templates.go:112-113`);
- a template has exactly the keys `image`, `harnesses`, `cpus`, `memory_mib`, `pids`, `disk_gib`, `egress` and `secrets` (`templates.go:103`);
- an image without `@sha256:` is refused (`docs/adr/ADR-038-workspace-providers.md:352`).

```json
{
  "formatVersion": 1,
  "templates": {
    "w7-probe": {
      "image": "<repo>@sha256:<64 hex from 3.3>",
      "harnesses": ["claudecode"],
      "cpus": 1, "memory_mib": 512, "pids": 256, "disk_gib": 5,
      "egress": ["github.com", "api.github.com"],
      "secrets": {}
    }
  }
}
```
Write it as `cirak`:
```
runuser -u cirak -- sh -c 'umask 077; cat > <templates_file>' < w7-templates.json
```
3.2 then checks it. `"secrets": {}` names no secret directory: W7 needs none, and no secret enters the workspace plane before H1 (`docs/adr/ADR-038-workspace-providers.md:730`).

## 6. Recording

- **Evidence file:** `docs/evidence/ADR038_EVIDENCE_<date>.md`, in a PR of its own, holding:
  - the verdict line of each step: 2.1, 2.2, 2.4, 3.1, 3.2, 3.3, 3.4, 3.5;
  - the host's `uname -m` and `lsb_release -ds`;
  - `docker version` (client and server);
  - the Bridge's version (`cirak version`, `cmd/cirak/main.go:27`).
- **Running binaries:** follow `docs/evidence/RUNBOOK_RULES.md` (check the `ls -l /proc/<pid>/exe` target before hashing it).
- **Never record:** a token, a password, the content of a secret file or of `auth.json`.
- **Expected outputs:** every expected output here stays UNVERIFIED until a line in that file says what was seen.

## 7. Rollback

1. **The probe.** Root starts the commands; they run as `cirak-ws`:
   ```
   $W docker rm -f cirak-w7-probe 2>/dev/null; $W docker network rm cirak-w7-probe
   runuser -u cirak-ws -- rm -rf <state_dir>/w7-probe
   ```
   `<state_dir>/w7-probe` belongs to `cirak-ws` and its subordinate uids. Remove it as that user, never as root (section 1).
2. **The Bridge's configuration.** Set `"workspace": {"provider": "host"}`, or drop the `workspace` object (absent means host). Remove the root's `"template"` and run `cirak config check --from-unit <the Bridge's unit>`.
   **Expected:** `ok       workspace provider host` (`cmd/cirak/workspace.go:107`), or `… (templates file valid)` while a templates file is still named (`:104`). The Bridge never used the Docker provider, so nothing else changes.
3. **The daemon** (Docker's uninstall section). Root starts the commands:
   ```
   # root
   systemctl --user --machine=cirak-ws@.host disable --now docker
   machinectl shell cirak-ws@ /usr/bin/dockerd-rootless-setuptool.sh uninstall
   machinectl shell cirak-ws@ /usr/bin/rootlesskit rm -rf /var/lib/cirak-ws/.local/share/docker
   loginctl disable-linger cirak-ws
   ```
   The setup tool says it "does NOT remove Docker binaries and data". The third command is the page's own data removal (`rootlesskit rm -rf ~/.local/share/docker`), and it runs as the user.
4. **The host changes of 2.2:** `delegate.conf`, the `uidmap` and `docker-ce-rootless-extras` packages, the user and its subordinate ids. Remove them only if nothing else uses them; that is the operator's call.
5. **H1 is not rolled back here.** It has its own runbook (`docs/deploy/OPENCODE-SEPARATE-USER.md`).

## 8. Open points (the maintainer's; not decided here)

- **W7-1:** what "one worker run end to end" runs while the Bridge does not use the Docker provider (3.4).
- **W7-2:** how the rootless socket is placed and grouped so that `CheckSocket` passes and `cirak` can connect (2.3).
- **(Superseded by #1700, D106: the key is `workspace.egress_proxy_image`, built from `deploy/cirak-egress-proxy`; see the live-check runbook 2.1b.) The egress proxy's image:** the ADR names a templates-file key (`egress_proxy_image`, `docs/adr/ADR-038-workspace-providers.md:542`); the loader does not accept it (`internal/workspace/templates.go:103`); the provider takes it from the wiring (`internal/workspace/docker/opencode.go:43`). Until it is placed, the allowed half of the egress probe is BLOCKED.
- **The ADR's other open questions this run depends on:** W2 DESIGN-QUESTIONs 1 and 4 (`docs/adr/ADR-038-workspace-providers.md:249`: API version, `cirak.bridge` label), W3 DESIGN-QUESTION 1 (`Upstream`), W4 DESIGN-QUESTION 1 (the wrapper in the image).
