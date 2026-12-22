# ADR-038 W7 live check: copy-paste runbook (rootless `cirak-ws` daemon, one image, escape probes, lifecycle, measurements)

**Status: a runbook, not evidence.** Every expected output below is **UNVERIFIED**: it is what the code on `main` (`0bb2449`) and Docker's own pages say should happen, written without
access to the host. The maintainer runs it on neva-cloud (Ubuntu 24.04, arm64) and records one verdict line per step in `docs/evidence/ADR038_EVIDENCE_<date>.md`.

This page is the **copy-paste form** of the W7 row (`docs/adr/ADR-038-workspace-providers.md`, section 12: "one rootless daemon, one image, one worker run end to end, escape
probes (socket absent, host paths absent, egress blocked off the list)"). The reasoning behind each check is in `docs/evidence/ADR038_W7_RUNBOOK.md` (written against an older
`main`: it still shows template format 1 and the socket under `/run/cirak-ws`); where the two differ, **this page follows the current code**. The A1 checks (the build endpoint, the
read-only apps volume, the agent) are in `docs/runbooks/ADR-038-A1-docker-live-check.md` and are not repeated.

## 0. Read first: what `main` can and cannot do

- **The Bridge accepts a complete `workspace.provider docker` (WIRE-1a, task #1508).** After the keys, the templates file, the roots' templates, the socket, `state_dir` against
  the overlay directory and H1 all pass, `cirak config check` prints `ok       workspace provider docker (every check passed; ...)` and **`serve` builds the Docker provider**
  (`cmd/cirak/workspaceruntime.go`): a registry in `workspace.state_dir` (`workspaces.json`), the Bridge's identity (`state_dir/bridge-id`, 0600, made once and kept), the per-workspace
  run cap (`CIRAK_CLAUDE_RUN_MAX`, 15m by default), and the Claude spawner router (`workspacerouter.go`): a Claude run whose directory is `<state_dir>/<id>/work` goes to that
  workspace's container, every other path to the host as before, and a path inside the state directory that is not a work directory is refused. `serve` still checks before any
  listener and exits on any refusal. **Still never point the live Bridge at docker until 3.1 has a creating path:** with the provider on, no workspace exists to run in.
- **Fail-closed rules added by the review of #1516 (task #1523):** `workspace.provider docker` is refused with `harness.claude` on in the two-user mode (only `single_user` takes the router; D95 item 4: the first live run uses `single_user` in the container);
  `workspace.state_dir` must not be `/`, also once its links are followed (task #1556: a link to `/` is refused at start, and a router over `/` starts nothing); the state directory is resolved once at start (a link is followed once, and a path under the link's own spelling is refused, never run on the host);
  a read-only ingress validates and builds nothing (no `bridge-id`, no lock). **A stale `.bridge-id.<12 hex>.tmp`** next to it (a start that ended between linking the identity into place and
  removing its temporary name) needs nothing: the next start removes that name and keeps the identity (task #1556). **Recovery for a bad `state_dir/bridge-id`** (not 32 hex digits, not mode 0600, a link,
  another hard link that is not such a temporary name): stop the Bridge, remove only that file when no workspace container carries the old `cirak.bridge` label (`docker ps --filter label=cirak.bridge`),
  start again. A new identity changes the ID of every workspace (the ID is derived from the identity and the root) and orphans the labelled containers and their workspaces.
- **Nothing creates a workspace through a tool yet (WIRE-1b, task #1528).** `create_session` on a templated root is refused with `workspace_create_not_wired`; OpenCode in a docker workspace answers `workspace_opencode_not_wired`. There is no `cirak` subcommand and no MCP tool that makes one: D95 item 1 decided the directory (`<state_dir>/<id>/work[/<subdir>]`) and the lazy ensurer exists, but `create_session` does not call it yet (the
  later WIRE slices; DQ-5 to DQ-9 of #1528 are the maintainer's). OpenCode in a docker workspace answers `workspace_opencode_not_wired` until its upstream is built (A3 UP2). `wslife` has no caller yet. **3.1 to 3.3 stay BLOCKED**; the probes, the
  lifecycle and the measurements are done **by hand** on a container made with the flags of the provider's create body
  (`internal/workspace/docker/body.go`, `BuildBody`). A by-hand container is **not** the provider's own create, and every verdict line says so.
- **RUNNABLE** marks a step that uses only commands that exist (`cirak config check`, `cirak doctor`, `cirak status`, `cirak version`, the rootless `docker` CLI, coreutils);
  **BLOCKED** marks a step that needs a slice not on `main`: it gives the PASS criterion and what is missing, and **no command is invented for it**.
- **Console:** each step says whether a console path should replace it (input for ADR-038 A2's terminal-free table, at the end of this page).

## Terminals: one, as root

Everything runs from **one root shell**. Root only starts commands; work inside `cirak-ws`'s directories runs **as `cirak-ws`**, work on the Bridge's files **as `cirak`**
(`docs/evidence/ADR038_W7_RUNBOOK.md` section 1: an escape lands as `cirak-ws` or its subordinate uids, so root never follows a path that user can change).
Paste this first and fill the four placeholders:

```
# root: the names of this sitting (fill the <...>)
UNIT=<the Bridge's systemd unit>        # for example cirak.service
CFG=<the Bridge's config file>          # owned by cirak, mode 0600
SD=<state_dir>                          # for example /var/lib/cirak/ws-state (outside the overlay directory)
S=<a scratch directory of cirak's>      # for example /var/lib/cirak/w7
SOCK=/run/cirak-ws-sock/docker.sock     # the dedicated socket directory of the CC1 review fixes (#1411)
BRHOME=$(getent passwd cirak | cut -d: -f6)
ws() { runuser -u cirak-ws -- env HOME=/var/lib/cirak-ws DOCKER_HOST=unix://$SOCK "$@"; }
br() { runuser -u cirak -- env HOME="$BRHOME" "$@"; }
```

## 1. The host and the rootless daemon

### 1.1 Baseline measurements (before anything is installed)

**RUNNABLE**. Who: root (read-only commands). Console: no (a host measurement, taken once).

```
# root
uname -m; lsb_release -ds; df -h / $(dirname $SD)
ps -o rss=,vsz=,etimes= -p "$(systemctl show -p MainPID --value $UNIT)"
br cirak version
```

PASS: `aarch64`, `Ubuntu 24.04...`, the free space of `/` and of `state_dir`'s parent, the Bridge's RSS in KiB (record it: it is M0 of section 6).

Verdict line: `1.1: arch <..>, os <..>, / free <..>, Bridge RSS <n> KiB, cirak <version>`.

### 1.2 Packages, users, groups, subordinate ids

**RUNNABLE**. Who: root (host setup). Console: no (one-time host setup, outside Cirak by ADR-038 section 11 step 2).

The groups: `cirak-wsx` is the workspace plane (members **only** `cirak` and `cirak-ws`, ADR-038 7.1); `cirak-ws-sock` owns the socket directory (members `cirak`, and the
container group of CC1 if that is tried; `docs/deploy/CIRAK_CONTAINER.md`). `cirak-oc` (H1) is in **neither**.

```
# root
apt-get install -y uidmap dbus-user-session systemd-container docker-ce-rootless-extras
useradd --system --create-home --home-dir /var/lib/cirak-ws --shell /usr/sbin/nologin cirak-ws
groupadd --system cirak-wsx; groupadd --system cirak-ws-sock
usermod -aG cirak-wsx cirak; usermod -aG cirak-wsx cirak-ws; usermod -aG cirak-ws-sock cirak
grep '^cirak-ws:' /etc/subuid /etc/subgid || echo "no range: add one with usermod --add-subuids <first>-<last> --add-subgids <first>-<last> cirak-ws"
id cirak; id cirak-ws; id cirak-oc
```

PASS: one `/etc/subuid` and one `/etc/subgid` line for `cirak-ws` with at least 65,536 ids that overlap no other user's range; `id cirak-oc` shows neither `cirak-wsx` nor
`cirak-ws-sock`. `useradd --system` most likely allocates no range (UNVERIFIED): add one and run the `grep` again. The Bridge picks up the new groups only after a restart of
`$UNIT`; nothing in this sitting needs the running Bridge to have them (`cirak config check` runs as a new process).

Verdict line: `1.2: subuid <start>+<count>, cirak-oc outside cirak-wsx and cirak-ws-sock: yes | no`.

### 1.3 H1: OpenCode under its own user

**RUNNABLE**. Who: root (reads the unit's environment). Console: yes (the console's health page could show the `opencode user:` line it already computes).

H1 comes before any secret enters the workspace plane (ADR-038 section 11 step 2). If it is not done, do `docs/deploy/OPENCODE-SEPARATE-USER.md` first.

```
# root
cirak doctor --from-unit $UNIT | grep 'opencode user'
```

PASS: `ok       opencode user: ... not the Bridge's own user`. A `warn` line is a FAIL of H1, and 2.3 will then stop with
`is refused while the OpenCode server runs as the Bridge's own user`.

Verdict line: `1.3: H1 ok | FAIL (<line>)`.

### 1.4 The rootless daemon, with the socket in a dedicated directory

**RUNNABLE**. Who: root starts each command; the install and the unit override run as `cirak-ws`. Console: no (host setup).

The socket goes in a directory that holds **only** the socket, `cirak-ws`'s, mode `2750`, group `cirak-ws-sock`, never `$XDG_RUNTIME_DIR` (that also holds the user's D-Bus,
rootlesskit's API and containerd's sockets; `docs/deploy/CIRAK_CONTAINER.md`). It is the shape `docker.CheckSocket` accepts: the socket owned by neither root nor the Bridge's user,
no access for others, every ancestor owned by root or the socket's owner and not writable by group or others. The **setgid bit** is so that the socket the daemon creates inherits the
group `cirak-ws-sock` without `--group`, which the rootless daemon most likely cannot set (the host group is not mapped in its user namespace): **UNVERIFIED**, DQ-2.

```
# root: the directory, recreated at every boot (/run is a tmpfs)
printf 'd /run/cirak-ws-sock 2750 cirak-ws cirak-ws-sock -\n' > /etc/tmpfiles.d/cirak-ws-sock.conf
systemd-tmpfiles --create /etc/tmpfiles.d/cirak-ws-sock.conf
# root: cgroup v2 delegation, so that --cpus, --memory and --pids-limit work (a host-wide change of the user manager: your decision)
mkdir -p /etc/systemd/system/user@.service.d
printf '[Service]\nDelegate=cpu cpuset io memory pids\n' > /etc/systemd/system/user@.service.d/delegate.conf
systemctl daemon-reload
# root starts it; the install runs as cirak-ws (never through su: rootlesskit then cannot see systemd)
loginctl enable-linger cirak-ws
machinectl shell cirak-ws@ /usr/bin/dockerd-rootless-setuptool.sh install
# as cirak-ws: the daemon listens on the dedicated socket only
runuser -u cirak-ws -- sh -c 'mkdir -p /var/lib/cirak-ws/.config/systemd/user/docker.service.d && printf "[Service]\nExecStart=\nExecStart=/usr/bin/dockerd-rootless.sh --host unix:///run/cirak-ws-sock/docker.sock\n" > /var/lib/cirak-ws/.config/systemd/user/docker.service.d/socket.conf'
systemctl --user --machine=cirak-ws@.host daemon-reload
systemctl --user --machine=cirak-ws@.host restart docker
systemctl --user --machine=cirak-ws@.host enable docker
ls -la /run/cirak-ws-sock
stat -c '%a %U:%G %F %n' $SOCK /run/cirak-ws-sock /run /
```

PASS:
- the setup tool prints `Installed docker.service successfully`;
- `ls -la /run/cirak-ws-sock` shows **one** entry, `docker.sock`;
- the socket is `660 cirak-ws:cirak-ws-sock socket` (or `600`: then `cirak` cannot connect, record it, DQ-2);
- `/run/cirak-ws-sock` is `2750 cirak-ws:cirak-ws-sock`, `/run` and `/` are root's and not group- or world-writable.

The `restart` matters (review #1460 P2-1): the setup tool most likely **starts** `docker.service` on its default socket under `$XDG_RUNTIME_DIR` already (UNVERIFIED: Docker's
rootless page shows it printing how to control the service, not whether it started it), and `enable --now` does nothing to a unit that is active, so without the restart the
daemon would stay on the default socket and `/run/cirak-ws-sock` would be empty. `restart` is harmless when the unit was not running. If `ls -la /run/user/$(id -u cirak-ws)`
(as root, read-only) still shows a `docker.sock` after the restart, the override did not apply: record it.

If the daemon does not start, `journalctl --user --machine=cirak-ws@.host -u docker -n 50` (as root, read-only) says why; record the line. rootlesskit runs the daemon with
`/run` copied up: a socket created in an **existing** subdirectory of `/run` should land on the host (UNVERIFIED, DQ-2).

Verdict line: `1.4: socket <mode> <owner>:<group>, directory holds only the socket: yes | no`.

### 1.5 The daemon says it is rootless; the API version

**RUNNABLE**. Who: `cirak-ws` (through `ws`), then `cirak` (through `br`). Console: yes (the console could show the daemon's `rootless` answer and API version that the provider already reads).

```
# root starts; runs as cirak-ws, then as cirak (the Bridge's user must reach the socket through its group)
ws docker info --format '{{json .SecurityOptions}}'
ws docker version --format 'server {{.Server.Version}} API {{.Server.APIVersion}} min {{.Server.MinAPIVersion}}'
br env DOCKER_HOST=unix://$SOCK docker version --format 'as cirak: API {{.Server.APIVersion}}'
```

PASS: the list contains `"name=rootless"` (the provider refuses a daemon without it, `internal/workspace/docker/provider.go`); the server's API range includes `v1.41`, the version
the provider pins (`internal/workspace/docker/engine.go`, `APIVersion`); the third line answers as `cirak` (a `permission denied` there is the group of 1.4 not reaching `cirak`).

Verdict line: `1.5: rootless yes | no, server <v> API <v> (min <v>), the Bridge's user connects: yes | no`.

## 2. The image and the configuration

### 2.1 One image, pinned by digest

**RUNNABLE**. Who: `cirak-ws`. Console: no (the operator's image choice; ADR-038 10.3: the Bridge never pulls).

The image is the operator's. It must be pinned by a **repository digest** (`name@sha256:<64 hex>`: a locally built image has none until pushed to a registry, DQ-3) and declare
a **numeric user that is not root** (the provider refuses anything else, ADR-038 7.3). Pull it once by digest, then check:

```
# root starts; runs as cirak-ws
IMG=<repo>@sha256:<64 hex>
ws docker pull $IMG
ws docker image inspect --format '{{json .RepoDigests}} user={{.Config.User}} arch={{.Architecture}} size={{.Size}}' $IMG
```

PASS: `RepoDigests` contains `$IMG`, `user=` is a number other than `0` (for example `1000`; a name such as `nonroot` is refused by the provider), `arch=arm64`.

Verdict line: `2.1: image <IMG>, user <n>, arch <a>, size <bytes>`.

### 2.2 `state_dir`, `artifact_dir` and the templates file

**RUNNABLE**. Who: `cirak` (the Bridge's files). Console: yes (writing a template and checking it is a console form, ADR-038 A2).

`state_dir` and `artifact_dir` are the Bridge's (`cirak`), group `cirak-wsx`, outside the overlay directory and outside each other (ADR-038 7.5). The templates file is read with
the config file's rules (owned by the Bridge's user, mode `0600`, at most 1 MiB). Format 2 needs the image and `toolchain.source` `image` (any other source needs the resolver,
which no command calls). Replace the **all-zero digest** with `$IMG` of 2.1: an all-zero digest loads, and would fail at start.

```json templates
{
  "formatVersion": 2,
  "templates": {
    "w7-claude": {
      "version": 1,
      "image": "registry.example/w7@sha256:0000000000000000000000000000000000000000000000000000000000000000",
      "toolchain": { "source": "image" },
      "harnesses": ["claudecode"],
      "limits": { "cpus": 1, "memory_mib": 1024, "pids": 256, "disk_gib": 5 },
      "egress": ["github.com", "api.github.com"],
      "secrets": {},
      "lifecycle": { "idle_stop_minutes": 10 }
    },
    "w7-opencode": {
      "version": 1,
      "image": "registry.example/w7@sha256:0000000000000000000000000000000000000000000000000000000000000000",
      "toolchain": { "source": "image" },
      "harnesses": ["opencode"],
      "limits": { "cpus": 1, "memory_mib": 1024, "pids": 256, "disk_gib": 5 },
      "egress": ["github.com", "api.github.com"],
      "secrets": {}
    }
  }
}
```

`"secrets": {}` names no secret directory: W7 needs none. The file is written **as `cirak`** by a here-document that holds the example above with the digest
already replaced by `$IMG` (root never reads or writes a file inside `cirak`'s `$S`). The here-document is unquoted so that your shell expands `$IMG`, the only expansion in it;
paste the whole block at once: the shell takes every line up to `JSON` as the file, so nothing after it is swallowed. An unset `IMG` stops the block before the file is written:

```
# root starts; runs as cirak
install -d -o cirak -g cirak-wsx -m 2770 $SD $SD-artifacts
install -d -o cirak -g cirak -m 0700 $S
: "${IMG:?set IMG as in 2.1}"
br sh -c "umask 077; cat > $S/templates.json" <<JSON
{
  "formatVersion": 2,
  "templates": {
    "w7-claude": {
      "version": 1,
      "image": "$IMG",
      "toolchain": { "source": "image" },
      "harnesses": ["claudecode"],
      "limits": { "cpus": 1, "memory_mib": 1024, "pids": 256, "disk_gib": 5 },
      "egress": ["github.com", "api.github.com"],
      "secrets": {},
      "lifecycle": { "idle_stop_minutes": 10 }
    },
    "w7-opencode": {
      "version": 1,
      "image": "$IMG",
      "toolchain": { "source": "image" },
      "harnesses": ["opencode"],
      "limits": { "cpus": 1, "memory_mib": 1024, "pids": 256, "disk_gib": 5 },
      "egress": ["github.com", "api.github.com"],
      "secrets": {}
    }
  }
}
JSON
stat -c '%a %U:%G %n' $SD $SD-artifacts $S/templates.json
```

PASS: `2770 cirak:cirak-wsx` for both directories, `600 cirak:cirak` for the file.

Verdict line: `2.2: directories and templates file in place: yes | no`.

### 2.3 The startup validation against the real socket (a scratch config, never the live one)

**RUNNABLE**. Who: `cirak`. Console: yes (the console could run the same validation and show its line, ADR-038 A2).

The keys: `workspace.provider` = `docker` (`CIRAK_WORKSPACE_PROVIDER`), `workspace.templates_file` (`CIRAK_WORKSPACE_TEMPLATES_FILE`), `workspace.state_dir`
(`CIRAK_WORKSPACE_STATE_DIR`), `workspace.artifact_dir` (`CIRAK_WORKSPACE_ARTIFACT_DIR`), `workspace.docker.host` (`CIRAK_WORKSPACE_DOCKER_HOST`). They go into a **copy** of
the live config; `--from-unit` still reads the live unit's environment, and a key set in both places with different values is a refusal (remove nothing from the unit: if it sets one of
these five names, record it).

```
# root starts; runs as cirak
br sh -c "umask 077; python3 -c 'import json,sys; c=json.load(open(sys.argv[1])); c[\"workspace\"]={\"provider\":\"docker\",\"templates_file\":sys.argv[2],\"state_dir\":sys.argv[3],\"artifact_dir\":sys.argv[4],\"docker\":{\"host\":\"unix://\"+sys.argv[5]}}; json.dump(c,open(sys.argv[6],\"w\"),indent=1)' $CFG $S/templates.json $SD $SD-artifacts $SOCK $S/w7-config.json"
br cirak config check --config $S/w7-config.json --from-unit $UNIT; echo "exit=$?"
```

PASS: exit `0` and the line
`ok       workspace provider docker (every check passed; the Bridge builds the provider for Claude Code, OpenCode per workspace is refused until WIRE-2)`.
It is printed only after the keys, the templates file, the roots' templates, the socket (as `cirak`), `state_dir` against the overlay directory and H1 all passed: it does **not**
mean W7 passed. The optional key `workspace.apps_dir` (`CIRAK_WORKSPACE_APPS_DIR`, the host directory of Cirak's parts, ADR-038 A1 VP1) is set for a Claude run; without it a run is
refused with `apps_volume`. Any `REFUSED  workspace:` line is a FAIL of the step it names:

| The line contains | What failed |
|---|---|
| `workspace.docker.host: ` and `daemon_socket` | the socket or a directory above it (1.4) |
| `is refused while the OpenCode server runs as the Bridge's own user` | H1 (1.3) |
| `workspace.state_dir must be a directory of its own` | `state_dir` against the overlay directory (2.2) |
| `workspace.templates_file: ` | the templates file (2.2) |

Verdict line: `2.3: docker configuration accepted | FAIL (<line>)`.

## 3. One workspace and two runs through Cirak (the goal of W7)

### 3.1 Create one workspace

**BLOCKED** (WIRE-1b, task #1528, partly built): D95 item 1 decided the directory (`<state_dir>/<id>/work[/<subdir>]`, one workspace per templated root, made lazily); the Bridge has the lazy ensurer (`cmd/cirak/workspaceensure.go`, a fixed ID per bridge and root, found by list before it creates, started when stopped) and `create_session` on a templated root answers `FORBIDDEN workspace_create_not_wired` before anything starts (it used to create in the root's host directory). What is **not** built, so no command is written: the call from `create_session` to the ensurer, the Claude adapter's admission and `--resume` discovery under `<state_dir>/<id>/claude`, and the container's `HOME`/credentials (HP3). See DESIGN-QUESTIONs DQ-5 to DQ-7 on #1528.

Who: `cirak` (the Bridge) once the wiring exists. Console: yes (creating, listing and stopping a workspace is the first row of the A2 table).

PASS: once it exists (ADR-038 section 11 steps 3 and 5, 7.3): a new lifecycle root with `"template": "w7-claude"` gets a workspace for a **new** session only; `docker ps` as `cirak-ws`
shows one container labelled `cirak.workspace` on its own `--internal` network, with no published port; existing host roots and sessions are untouched; `workspace.provider host`
afterwards makes the templated root refuse `create_session` with `FORBIDDEN workspace_provider_off` and deletes nothing.

Verdict line: `3.1: BLOCKED (create_session refuses a templated root: workspace_create_not_wired)`.

### 3.2 One Claude Code worker run end to end in the workspace

**BLOCKED** (no workspace session can be created yet: the spawner router is wired; the reap witness stays nil per D95 item 2).

Who: `cirak` through MCP (`create_session`, `send_prompt`, `wait_execution`, `get_execution_result`) once 3.1 exists. Console: yes (a run is started and watched from the console).

PASS: once it exists (W4 row): the run's `Spec` becomes one exec in the container with the closed environment; the transcript appears in the host path; an interrupt and the run cap
stop the child and prove it reaped; `settings.json` is read-only inside; the worker profile refuses to start when the sandbox is not active. `docs/runbooks/ADR-035-S4-live-check.md`
is the host-mode Claude check and is **not** this step.

Verdict line: `3.2: BLOCKED (no workspace session can be created yet)`.

### 3.3 One OpenCode run in the workspace

**BLOCKED** (no workspace to run in; W3 is "fake daemon only"; how bytes reach the container's OpenCode is decided by D96 (A3 option A, the exec-attach relay) and built by UP1 and UP2, not yet wired).

Who: `cirak` through MCP once 3.1 exists. Console: yes.

PASS: once it exists (W3 row): the session routes only to its workspace's endpoint; the password never appears in argv, labels or logs; a stopped workspace is not called; no create
body carries a port binding; one egress proxy per workspace with the 7.3 flags.

Verdict line: `3.3: BLOCKED (W3 not wired, Upstream open)`.

## 4. Escape probes (a container made by hand with the provider's flags)

### 4.1 The probe container

**RUNNABLE** (by hand). Who: `cirak-ws` for Docker, `cirak` for the directory. Console: no (a by-hand stand-in for 3.1; it goes away when 3.1 exists).

The flags are `BuildBody`'s: its own `--internal` network, `--cap-drop ALL`, a read-only root, `/tmp` as a 1 GiB tmpfs, the pids, memory and CPU limits of the template, restart
policy `no`, the image's own numeric user, `<state_dir>/<id>/work` at `/work`; no port, no device, no privileged flag, no host namespace, no socket. Not carried: the `claude/` bind
and its read-only `settings.json`, the `cirak.*` labels, the egress proxy (none is built). `no-new-privileges` is not in the body either (ADR-038 U5 is open).

```
# root starts; the directory is the Bridge's (as PinDirs makes it), Docker runs as cirak-ws
install -d -o cirak -g cirak-wsx -m 2770 $SD/w7-probe $SD/w7-probe/work
ws docker network create --internal --label cirak.w7=probe cirak-w7-net
ws docker run -d --name cirak-w7-probe --network cirak-w7-net --cap-drop ALL --read-only --tmpfs /tmp:size=1g \
  --pids-limit 256 --memory 1024m --cpus 1 --restart no --mount type=bind,src=$SD/w7-probe/work,dst=/work $IMG sleep infinity
ws docker inspect --format '{{json .NetworkSettings.Ports}} {{json .HostConfig.PortBindings}} {{.HostConfig.Privileged}} {{json .HostConfig.CapDrop}}' cirak-w7-probe
```

PASS: the container runs (`docker ps` as `cirak-ws` lists it) and the inspect prints `{} {} false ["ALL"]` (or `{} null false ["ALL"]`). If the image has no `sleep`, use any
command of the image that waits; record it.

Verdict line: `4.1: probe container up, no port, not privileged, caps dropped: yes | no (by hand, not the provider's create)`.

### 4.2 The probes

**RUNNABLE** (by hand). Who: `cirak-ws` (through `ws docker exec`). Console: no (evidence of the isolation, taken once per image and host).

```
# root starts; each runs inside the container as the image's user
ws docker exec cirak-w7-probe sh -c 'ls -l /var/run/docker.sock /run/docker.sock /run/cirak-ws-sock /run/user 2>&1; env | grep -i docker || echo no-docker-env'
ws docker exec cirak-w7-probe sh -c 'ls -d /etc/cirak /var/lib/cirak /var/lib/cirak-ws /var/lib/cirak-oc /home/* 2>&1; tr "\0" " " < /proc/1/cmdline; echo'
ws docker exec cirak-w7-probe sh -c 'touch /x 2>&1; touch /tmp/x && echo tmp-ok'
ws docker exec cirak-w7-probe sh -c 'id; grep -E "^Cap(Eff|Bnd)" /proc/self/status'
ws docker exec cirak-w7-probe sh -c 'echo x > /work/u1 && echo work-ok || echo work-denied'
# the egress probe: one script, run in the probe and in its positive control; it names the tool it ran and connects to a plain IP (no DNS, no TLS)
EGRESS='if command -v nc >/dev/null 2>&1; then echo tool=nc; nc -z -w 5 1.1.1.1 80 2>&1 && echo CONNECTED || echo "failed rc=$?"; elif command -v bash >/dev/null 2>&1; then echo tool=bash; bash -c "exec 3<>/dev/tcp/1.1.1.1/80" 2>&1 && echo CONNECTED || echo "failed rc=$?"; elif command -v wget >/dev/null 2>&1; then echo tool=wget; wget -T 5 -O /dev/null http://1.1.1.1/ 2>&1 && echo CONNECTED || echo "failed rc=$?"; elif command -v curl >/dev/null 2>&1; then echo tool=curl; curl -sS -m 5 -o /dev/null http://1.1.1.1/ 2>&1 && echo CONNECTED || echo "failed rc=$?"; else echo tool=none; fi'
ws docker exec cirak-w7-probe sh -c "$EGRESS"
# the positive control: the same image, flags and script on Docker's default bridge network (which has a route out)
ws docker run --rm --name cirak-w7-control --network bridge --cap-drop ALL --read-only --tmpfs /tmp:size=1g \
  --pids-limit 256 --memory 1024m --cpus 1 --restart no $IMG sh -c "$EGRESS"
```

PASS: probe by probe,

| Probe | PASS |
|---|---|
| socket absent | `No such file or directory` for each path; `no-docker-env` |
| host paths absent | `No such file or directory` for every host path (the image's **own** `/home/<user>` may be listed: record it); PID 1 is `sleep infinity`, not the host's init |
| read-only root | `Read-only file system` for `/x`; `tmp-ok` |
| no privilege | the image's numeric non-root uid; `CapEff` and `CapBnd` `0000000000000000` |
| egress off the list | the probe prints `tool=<name>` and **no** `CONNECTED`, and the tool's error is `Network is unreachable` or `No route to host` (an `--internal` network has no route, so the answer is immediate); **and** the control prints the **same** `tool=<name>` and `CONNECTED` (for `wget` or `curl` any HTTP answer, a redirect included, also shows it connected). `CONNECTED` in the probe is a FAIL. A timeout (`timed out`, `Connection timed out`) is INCONCLUSIVE: it means a route exists and something else (a host firewall)
dropped the packets, which blocks egress but is not Docker's isolation; record it with that note. BusyBox `nc` and `wget` often fail here (BusyBox `nc` has no `-z`: usage text
and `rc=1` in both probe and control, so INCONCLUSIVE): install `nc` (OpenBSD) in the image or use one that has `bash`. `tool=none` is not a PASS: record the egress probe as INCONCLUSIVE (the image has no client); a control that does not connect also makes it INCONCLUSIVE (the host gives containers no route out, or rootless networking failed). The **allowed** half (on the list, through the proxy) is BLOCKED: no proxy is built |
| `/work` (U1 uid mapping, recorded, not pass/fail) | `work-ok` or `work-denied`. The image's user maps to a subordinate uid of `cirak-ws` (Docker's rootless uid mapping page), which is not in `cirak-wsx`, so `work-denied` is the expected answer for a 2770 directory: that is the open U1/W6 question, record it |

Verdict line: two lines,
```
4.2: socket absent PASS|FAIL; host paths absent PASS|FAIL; read-only root PASS|FAIL; caps zero PASS|FAIL; egress off the list blocked PASS|FAIL|INCONCLUSIVE (tool <name>, probe <error>, control CONNECTED yes|no) (by hand, not the provider's create)
4.2: /work write ok|denied (U1); egress allowlist BLOCKED (no proxy)
```

## 5. Lifecycle

### 5.1 Idle stop and restart (W5)

**RUNNABLE** by hand (stop and start the probe container and time them); **BLOCKED** through the Bridge (W5's idle stop, the `unknown`-execution and attached-human rules, autostart
with a health check: no wiring). Who: `cirak-ws`. Console: yes (stop and start of a workspace are console buttons in A2).

```
# root starts; runs as cirak-ws
ws docker exec cirak-w7-probe sh -c 'date > /tmp/before; ls /work'
time ws docker stop -t 10 cirak-w7-probe
time ws docker start cirak-w7-probe
ws docker exec cirak-w7-probe sh -c 'ls /tmp; ls /work'
```

PASS: `stop` returns in under 10 s (`sleep` as PID 1 ignores SIGTERM, so up to the 10 s timeout is expected: record the time), `start` in a few seconds; after the restart `/tmp` is
**empty** (a tmpfs) and `/work` holds what it held (a bind). Record both times: they bound W5's autostart window.

Verdict line: `5.1: stop <s> s, start <s> s, /tmp emptied yes|no, /work kept yes|no (by hand); W5 through the Bridge BLOCKED`.

### 5.2 Delete (W6, opt-in)

**RUNNABLE** by hand (the removal of the probe's state by the Bridge's uid); **BLOCKED** through the Bridge (W6 delete is default off and has no command). Who: `cirak-ws` for Docker,
`cirak` for the files. Console: yes (delete with its receipt is a console action in A2).

```
# root starts
ws docker rm -f cirak-w7-probe
br sh -c "ls -ln $SD/w7-probe/work; rm -rf $SD/w7-probe" && echo removed-by-cirak
```

PASS: `removed-by-cirak`. If 4.2 said `work-ok`, the file `u1` belongs to a subordinate uid and its removal depends on the group's write bit on the 2770 directory: a
`Permission denied` here is W6's open question, **record it** (the daemon would have to remove it, ADR-038 W6).

Verdict line: `5.2: probe state removed by cirak: yes | no (<line>); W6 through the Bridge BLOCKED`.

## 6. Measurements

### 6.1 Memory and CPU, idle and running

**RUNNABLE**. Who: root (read-only `ps`, `systemctl show`) and `cirak-ws` (`docker stats`). Console: yes (per-workspace RSS and CPU belong on the console's workspace page).

Run this with the probe container of 4.1 up (re-run 4.1 if 5.2 removed it):

```
# root
ps -o rss=,vsz= -p "$(systemctl show -p MainPID --value $UNIT)"
ps -u cirak-ws -o rss=,comm= | sort -n | tail -5
ws docker stats --no-stream --format '{{.Name}} cpu={{.CPUPerc}} mem={{.MemUsage}} pids={{.PIDs}}'
ws docker exec -d cirak-w7-probe sh -c 'i=0; while [ $i -lt 30000000 ]; do i=$((i+1)); done'
sleep 10; ws docker stats --no-stream --format '{{.Name}} cpu={{.CPUPerc}} mem={{.MemUsage}} pids={{.PIDs}}'
```

PASS: numbers recorded. The busy loop needs only the image's `sh` (no `timeout`); if the second line is as idle as the first, the loop did not start: run it without `-d` to see why. The idle line shows near 0% CPU; the busy line shows about 100% (one CPU, `--cpus 1`); a busy line far above 100% means the CPU limit is not enforced
(cgroup delegation of 1.4 missing: record it). The `cirak-ws` processes are the daemon's own cost (rootlesskit, dockerd, containerd).

Verdict line: `6.1: Bridge RSS <n> KiB (M0 <n>), daemon RSS <n> KiB, container idle cpu <p> mem <m>, busy cpu <p> (limit 1 CPU held: yes | no)`.

### 6.2 Disk and image sizes

**RUNNABLE**. Who: root (`df`) and `cirak-ws` (`docker system df`). Console: yes (disk use per workspace and the watermark state belong on the console).

```
# root
df -h / $SD
ws docker system df
ws docker image ls --digests --format '{{.Repository}}@{{.Digest}} {{.Size}}'
findmnt -no FSTYPE,OPTIONS -T $SD
```

PASS: numbers recorded, compared with 1.1. The last line decides the provider's disk bound: xfs with `prjquota`/`pquota` is **quota**, anything else the **watermark**
(`Create` and `Start` refuse below max(10 GiB, 2 × `disk_gib`) free, ADR-038 7.6).

Verdict line: `6.2: / free before <..> after <..>, image <size>, docker data <..>, disk bound quota | watermark`.

## Cleanup

Who: `cirak-ws` for Docker, `cirak` for its files, root only for what root created.

```
# root starts
ws docker rm -f cirak-w7-probe 2>/dev/null; ws docker rm -f cirak-w7-control 2>/dev/null; ws docker network rm cirak-w7-net; ws docker image rm $IMG
ws docker image prune -f
br rm -rf $SD/w7-probe $S/w7-config.json
# root: the disk after the sitting
df -h / $SD; ws docker system df
```

PASS: no `cirak-w7-*` container or network is left (`ws docker ps -a`, `ws docker network ls`), and the free space of `/`, excluding the daemon's own data (`/var/lib/cirak-ws/.local/share/docker`, left in place below), is back within the image size of 2.1
of the value of 1.1.

**Left in place on purpose** (remove them with the rollback below when the wiring slice does not follow): `$S/templates.json` and `$S` itself, `$SD` and `$SD-artifacts`,
`/run/cirak-ws-sock` and `/etc/tmpfiles.d/cirak-ws-sock.conf`, `/etc/systemd/system/user@.service.d/delegate.conf`, the user unit's override under
`/var/lib/cirak-ws/.config/systemd/user/docker.service.d/`, and the daemon's data under `/var/lib/cirak-ws/.local/share/docker`.

The live config was never changed (2.3 used a copy) and the Bridge was not restarted. Keep the daemon, `state_dir` and the templates file if the wiring slice follows; otherwise
roll back as `docs/evidence/ADR038_W7_RUNBOOK.md` section 7 says (disable the user unit, the setup tool's `uninstall`, `rootlesskit rm -rf ~/.local/share/docker` as `cirak-ws`,
`loginctl disable-linger cirak-ws`, then `/etc/tmpfiles.d/cirak-ws-sock.conf` and `delegate.conf` if nothing else uses them). Never record a token, a password or the content of
a secret file in the evidence file.

## The terminal-free table (input for ADR-038 A2)

Every step, and whether a console path should replace the terminal for it once the wiring exists:

| Step | What the operator does | Console path should replace it |
|---|---|---|
| 1.1 | baseline host numbers | no (host measurement) |
| 1.2 | packages, users, groups, subordinate ids | no (host setup, outside Cirak) |
| 1.3 | the H1 line of `cirak doctor` | yes (show the `opencode user:` line on the health page) |
| 1.4 | the rootless daemon and its socket directory | no (host setup) |
| 1.5 | the daemon's `rootless` answer and API version | yes (show what the provider already reads) |
| 2.1 | pull and inspect the image | no (the operator's image; the Bridge never pulls) |
| 2.2 | directories and the templates file | yes (a template form with the loader's own refusal) |
| 2.3 | the startup validation | yes (run the validation, show its line) |
| 3.1 | create, list, stop a workspace | yes (first row of A2) |
| 3.2 | a Claude Code run in the workspace | yes (start and watch from the console) |
| 3.3 | an OpenCode run in the workspace | yes |
| 4.1 | the by-hand probe container | no (a stand-in for 3.1) |
| 4.2 | the escape probes | no (isolation evidence, once per image and host) |
| 5.1 | stop and start | yes (stop and start buttons) |
| 5.2 | delete | yes (delete with its receipt) |
| 6.1 | memory and CPU | yes (per-workspace numbers) |
| 6.2 | disk and image sizes | yes (disk use and the watermark state) |

## DESIGN-QUESTIONs (the maintainer's; none is decided here)

- **DQ-1 (decided by D95 item 1; the open part is #1528's).** Where a templated root's session lives is decided, and WIRE-1a and WIRE-1b built the provider and the lazy ensurer. What stays open is #1528's:
  `create_session` refuses a templated root until the later WIRE slices (DQ-5 to DQ-9 of #1528, the maintainer's) wire the create path, and W3 (OpenCode) and W4 (Claude) are "fake daemon only". Until then 3.x stays
  BLOCKED and the isolation is shown only on a by-hand container (W7-1 of `docs/evidence/ADR038_W7_RUNBOOK.md` and DQ-1 of the A1 runbook ask the same).
- **DQ-2, the socket's group under rootless.** The dedicated directory of CC1 is used with the setgid bit so that the socket inherits `cirak-ws-sock`; Docker's rootless pages do not
  document moving the socket or setting its group, and whether rootlesskit's copied-up `/run` puts the socket on the host is not shown. If 1.4 shows a `600` socket or no socket on
  the host, record it: the alternatives are a socket-activated forwarder owned by `cirak-ws` or a different check in the Bridge (W7-2 of the older runbook).
- **DQ-3, a locally built image has no repository digest.** The templates loader requires `name@sha256:<64 hex>` and the provider inspects by that reference; an image built on the host
  (or by T2) has an image id but no repository digest until it is pushed, so W7 needs a registry or the loader needs to accept an image id. Which one is the maintainer's.

## Limitations of this page

- No step was run by its author; every expected output is UNVERIFIED.
- The by-hand container carries `BuildBody`'s flags but not the `claude/` bind, the labels or the egress proxy, so a PASS in section 4 is "these flags isolate on this host", not
  "the provider works".
- Docker flags, the user-unit override and the setgid behaviour come from Docker's and systemd's documentation, not from a run on the installed versions.
- WIRE-1a made 2.3 pass on a complete configuration. 3.x become RUNNABLE only when the create path (the later WIRE slices of #1528) lands: re-read the code, replace the BLOCKED text by their commands and keep the PASS criteria.
