# ADR-038 W7 live check: copy-paste runbook (rootless `cirak-ws` daemon, one image, escape probes, lifecycle, measurements)

**Status: a runbook, not evidence.** Every expected output below is **UNVERIFIED**: it is what the code on `main` (`1af2255`) and Docker's own pages say should happen, written without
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
- **`create_session` makes a workspace (WIRE-1e-2, task #1621, D101).** `create_session` for Claude Code on a templated root makes the root's one workspace when it is not there (a fixed ID per
  Bridge and root, found in the provider's list before any create), runs its bootstrap in `<state_dir>/<id>/work[/<subdir>]` inside the container and never in the root's host directory, and
  tells the client `<root>[/<subdir>]`, never the state directory. A run in a workspace gets the container's argv (`HOME` `/home/ws`, the transcript under `/home/ws/.claude`, the settings'
  root under `/work`), its cwd is checked as `/work/...`, the workspace's root is asked of the Policy, and its sessions are found under `<state_dir>/<id>/claude` from the container's
  `-work-...` names. OpenCode on a templated root still answers `workspace_opencode_not_wired` (D95 item 3). The `wslife` lifecycle manager has no caller yet (DQ-5 of this page; its
  `Verify` is called by the delete path). **3.1 and 3.2 are RUNNABLE; 3.3 stays BLOCKED.** The probes, the lifecycle and the measurements of sections 4 onward are still done **by hand** on a
  container made with the flags of the provider's create body (`internal/workspace/docker/body.go`, `BuildBody`); a by-hand container is **not** the provider's own create, and every verdict
  line of those sections says so.
- **Merged since the first version of this page.** UP1 (task #1530, PR #1543): `cirak-ws-run relay <port>` is in the wrapper (the exact ports `4096` and `8080`, it dials `127.0.0.1` only,
  `internal/workspace/wsrun/relay.go`), but **no Bridge code starts it** until UP2 (#1566, PR #1570). HP2 to HP4 (#1495, #1510, #1496, #1511): the provider renders a profile's files at create
  and binds them read-only, but `SecretsGate` and `ClaudeAuthDefault` stay false, so **no profile with a secret is rendered** until the probes of section 8 are answered. Sections 7
  and 8 are therefore by hand, like section 4, and each says which part waits for which task.
- **The live config keeps `workspace.provider` `host` until section 3 passes on a scratch config.** Every step that runs Cirak uses the copy `$S/w7-config.json` of 2.3, `cirak doctor`
  or `cirak version`. **No step of this page restarts the live Bridge, and none restarts `cirak`'s user manager** (which also carries the workers and the console): no group is added to `cirak` (D103), and an
  access-list entry takes effect at once. Two things would restart the Bridge, and each is outside the sitting: (a) if H1 (1.3) is not done, `docs/deploy/OPENCODE-SEPARATE-USER.md` restarts `$UNIT` as that page says;
  (b) moving the live config to `workspace.provider docker`, once section 3 passed on the scratch config, is a restart of `$UNIT` and the maintainer's own decision. The way back is not
  one key: with `workspace.provider host`, a lifecycle root that still has a `"template"` stops the Bridge at start with
  `lifecycle root <path> names a template, which needs a non-host workspace.provider` (`internal/workspace/settings.go`), so remove the roots' `template` keys first, then set `host`,
  then restart; nothing under `state_dir` is deleted.
- **RUNNABLE** marks a step that uses only commands that exist (`cirak config check`, `cirak doctor`, `cirak status`, `cirak version`, the rootless `docker` CLI, coreutils);
  **BLOCKED** marks a step that needs a slice not on `main`: it gives the PASS criterion and what is missing, a `Waits for:` line names the task (or the decision) it waits for,
  and **no command is invented for it**. A step that is RUNNABLE by hand and BLOCKED through the Bridge has both marks and one `Waits for:` line.
- **Console:** each step says whether a console path should replace it (input for ADR-038 A2's terminal-free table, at the end of this page).

## Terminals: one, as root

Everything runs from **one root shell**. Root only starts commands; work inside `cirak-ws`'s directories runs **as `cirak-ws`**, work on the Bridge's files **as `cirak`**
(`docs/evidence/ADR038_W7_RUNBOOK.md` section 1: an escape lands as `cirak-ws` or its subordinate uids, so root never follows a path that user can change).
Paste this first and fill the four placeholders:

```
# root: the names of this sitting (fill the <...>)
UNIT=<the Bridge's systemd unit>        # for example cirak.service
UCTL="systemctl --user --machine=cirak@.host"   # the manager that runs $UNIT when the Bridge is a `systemd --user` unit (as docs/deploy/OPENCODE-SEPARATE-USER.md assumes); for a system unit such as packaging/cirak.service set UCTL=systemctl
CFG=<the Bridge's config file>          # owned by cirak, mode 0600
SD=<state_dir>                          # for example /var/lib/cirak/ws-state (outside the overlay directory)
S=<a scratch directory of cirak's>      # for example /var/lib/cirak/w7
SOCK=/run/cirak-ws-sock/docker.sock     # the dedicated socket directory of the CC1 review fixes (#1411)
BRHOME=$(getent passwd cirak | cut -d: -f6)
ws() { runuser -u cirak-ws -- env HOME=/var/lib/cirak-ws DOCKER_HOST=unix://$SOCK "$@"; }
br() { runuser -u cirak -- env HOME="$BRHOME" "$@"; }
```

## Part A. Host preparation (root only, can be done on an earlier day)

**Run one script, as root: `scripts/ops/workspace-host.sh`** (W7-SCRIPT, task #1692; the model is H1's `scripts/ops/opencode-separate-user.sh`). It does steps 1.1 to 1.5 and the state directory's entry of 2.2; the hand
steps are in **Appendix A** (the script's own commands, in its order). It needs neither the image nor Cirak's configuration: the maintainer can run it alone, on an earlier day, and stop after `verify`.

```
# root
scripts/ops/workspace-host.sh check      # the default, read-only: what is there, what apply would do, what it would refuse
scripts/ops/workspace-host.sh apply      # does it; repeat it as often as you like; it stops with one line and changes nothing when something is not as expected
scripts/ops/workspace-host.sh verify     # the probes of 1.5 and 2.2: rootless, the API version, the socket's exact lists, who can and cannot connect, what cirak-ws cannot read, the free disk
scripts/ops/workspace-host.sh rollback   # undoes only what apply recorded (a record in /etc/cirak-workspace-host/record, a directory only root can write; it refuses a record or a line it did not write); never a package, never a user or its home
```

Its settings are environment variables with the live host's values as defaults (`SD` `/var/lib/cirak/ws-state`, `BRIDGE_USER` `cirak`, `DAEMON_USER` `cirak-ws`, `OC_USER` `cirak-oc`, `STRANGER` `nobody`).
**What it never does:** restart `cirak`'s user manager, the Bridge, the console or OpenCode (nothing in it asks that manager for a change); touch the system Docker, its Swarm, its containers or the firewall; run
as root what a file's owner must do (`setfacl` on `state_dir` runs as `cirak`; the rootless setup and the daemon's override run as `cirak-ws`); run as root a program the Bridge's user can replace (`cirak doctor`
runs as `cirak`); print a secret. **What could change the system Docker, its Swarm and
the firewall, and what it does about it:** installing the package `docker-ce` (apt would pull it in: `check` plans the install with `apt-get -s` and refuses a plan that names a package of Docker's, podman, nerdctl, cri-o or a firewall's persistence that was not asked, any upgrade of any package, or any removal; it installs with `NEEDRESTART_MODE=l`, so that needrestart only lists the
services it would restart and restarts none, and that does not stop a package's own postinst from restarting a unit: the reading before and after is the proof for that), a restart of `docker.service`, a rule of `iptables` or `nft`: it never calls them for a change; **`apply` reads `docker.service`, `hb-firewall.service`,
the firewall's rules (as a hash) and `cirak`'s manager before and after, and fails loudly if one moved.** The firewall is read without its counters (`nft -s list ruleset`; `iptables-save` with the `[packets:bytes]` of its chains cut), because counters move with every packet. `rollback` reads the same three before and after its
`daemon-reload` and fails the same way. `delegate.conf` is host-wide: `check` says so, `apply` writes it (and runs the system `daemon-reload`).
**LIMITS-2 (ADR-022 A2 5.2): the CPU line of `verify`.** `verify` asks the daemon `docker info --format '{{.CPUCfsQuota}}'` and prints `ok the daemon can limit CPU` or a failed probe `the daemon cannot limit CPU`: a rootless daemon limits CPU only where the `cpu` controller is delegated to its user's manager (the `Delegate=cpu cpuset io memory pids` line of `delegate.conf`, which `apply` writes; a manager that was running before the file was written needs to be logged out and in, or the host restarted). Without it the daemon refuses a container made with a CPU limit (moby: "NanoCPUs can not be set, as your kernel does not support CPU CFS scheduler or the cgroup is not mounted"), so the Bridge's workspaces cannot be made at all until it is fixed; there is no "not enforced" middle state. The line was read from moby's source, **UNVERIFIED** on a live host.
**What it finds by itself:** the first free block of 65,536 subordinate ids above every range of `/etc/subuid` and `/etc/subgid`; whether `cirak-ws` can search each directory above `state_dir`
(**D109: the script changes none of them.** If `cirak-ws` cannot search one, `check` and `apply` print the one `setfacl -m u:cirak-ws:--x -- <dir>` line, to be run by that directory's owner, and stop with nothing changed; `/var/lib/cirak` was read as 0755 on the live host, so nothing has to be typed there; `rollback` still removes an entry that an earlier version of the script recorded). **What it refuses** (and says so on one line, changing nothing): not root,
a plan of apt that touches Docker's side or upgrades anything, a record directory that is not root's, no free block of subordinate ids, a `state_dir` that is not an absolute clean path, a missing or foreign `state_dir`, an access-list entry of anybody else on it, a tmpfiles or `delegate.conf` file that is not what the script writes, `cirak-ws` in another
group or with a short or overlapping or doubled range, H1 not done, a disk under the provider's watermark, a firewall or manager it cannot read (a check that cannot read what it needs is a refusal), a directory above `state_dir` that `cirak-ws` cannot search (it prints the line above). **Three things to know:** the H1 line is the Bridge's own word (a program of the Bridge's user printed it, and it is shown through a filter); `RECORD=` must lie under directories only root can write (the script checks the record's own directory, not its parents); a firewall that changes by itself while `apply` runs (a dynamic set, for example a ban list) makes `apply` stop with "changed during apply", which is safe and can be repeated; a record that an earlier version of the script left at `/etc/cirak/workspace-host.record` is not read by this `rollback` (move it to the new place by hand if a sitting already applied). Any new private child of `state_dir` must be added to `verify` by whoever creates it.

Part B (sections 2 to 8) starts from a host where `verify` passed. Every change, how to undo it and what it costs in disk:

| Step | What it changes on the host | How to undo it | Disk |
|---|---|---|---|
| 1.1 | nothing (read-only) | nothing | none |
| 1.2 | installs `uidmap`, `dbus-user-session`, `systemd-container`, `docker-ce-rootless-extras`; adds the system user `cirak-ws` (home `/var/lib/cirak-ws`) and a subordinate id range (no group is made and nobody is added to one: D103) in `/etc/subuid` and `/etc/subgid` | after 1.4's undo: `usermod --del-subuids <first>-<last> --del-subgids <first>-<last> cirak-ws`, `userdel -r cirak-ws`; `apt-get remove` only the packages that were not installed before | the packages: measure with `df -h /` before and after (UNVERIFIED: a few hundred MB at most) |
| 1.3 | nothing when H1 is done; otherwise `docs/deploy/OPENCODE-SEPARATE-USER.md` (which restarts `$UNIT`) | that page's own undo | none |
| 1.4 | `/etc/tmpfiles.d/cirak-ws-sock.conf` and `/run/cirak-ws-sock` (with the Bridge's access-list entries on it and, by the default list, on the socket); the state directory's one entry for `cirak-ws` (2.2); `/etc/systemd/system/user@.service.d/delegate.conf` (cgroup delegation for **every** user manager of the host); linger for `cirak-ws`; the rootless daemon's user unit and its override under `/var/lib/cirak-ws/.config/systemd/user/` | `systemctl --user --machine=cirak-ws@.host disable docker` and `stop docker`, `machinectl shell cirak-ws@ /usr/bin/dockerd-rootless-setuptool.sh uninstall`, as `cirak-ws` `rootlesskit rm -rf ~/.local/share/docker` and the override directory, `loginctl disable-linger cirak-ws`, then remove `delegate.conf` (and `systemctl daemon-reload`) and `cirak-ws-sock.conf` and `/run/cirak-ws-sock` if nothing else uses them | the daemon's data under `/var/lib/cirak-ws/.local/share/docker`: empty here, it grows by the image of 2.1 and every container's layer |
| 1.5 | nothing (read-only) | nothing | none |

**Disk.** 19 GB were free on 2026-12-22 09:14Z on neva-cloud's `/` (the planner's reading, not measured by this page: 1.1 measures it again). Besides the packages and the image, the
provider's own bound counts: under the watermark (6.2), `Create` and `Start` refuse when the file system of `state_dir` has less than max(10 GiB, 2 × `disk_gib`) free, so 10 GiB with
the example's `disk_gib` of 5. If `state_dir` and the daemon's data are both on `/`, 19 GB (about 17.7 GiB) leave about 7.7 GiB for the packages, the image, the apps directory and every
workspace's files before the first refusal. Record the free space after 1.2, after 2.1 and in Cleanup.

## Part B. The sitting (any later day, from a host where 1.5 passed)

Sections 2 to 8 change nothing on the host outside `$SD`, `$S`, the apps directory and the daemon's data; Cleanup removes what they made.

## 2. The image and the configuration

### 2.1 One image, pinned by digest

**RUNNABLE**. Who: `cirak-ws`. Console: no (the operator's image choice; ADR-038 10.3: the Bridge never pulls).

The image is the operator's. It must be pinned by a **repository digest** (`name@sha256:<64 hex>`: a locally built image has none until pushed to a registry, DQ-3) and declare
a **numeric user that is not root** (the provider refuses anything else, ADR-038 7.3). Pull it once by digest, then check.

**No registry is needed on this host** (seen live, DQ-3 answered): the rootless daemon of a current Docker uses the containerd image store, so an image built with `docker build` as `cirak-ws` has a repository digest of its own that the pin can name.

```
# root starts; runs as cirak-ws
IMG=<repo>@sha256:<64 hex>
ws docker pull $IMG
ws docker image inspect --format '{{json .RepoDigests}} user={{.Config.User}} arch={{.Architecture}} size={{.Size}}' $IMG
```

PASS: `RepoDigests` contains `$IMG`, `user=` is a number other than `0` (for example `1000`; a name such as `nonroot` is refused by the provider), `arch=arm64`.

Verdict line: `2.1: image <IMG>, user <n>, arch <a>, size <bytes>`.

### 2.1b The egress proxy image (EGRESS-CLAUDE, task #1700, D106)

**RUNNABLE**, UNVERIFIED (its author ran none of it). Who: `cirak-ws` builds, `cirak` configures. Console: no.

Every workspace has an egress proxy (ADR-038 7.4), and `workspace.egress_proxy_image` is required: the Bridge refuses to start with a docker provider and a template without it. **The image is the repository's own
`cirak-egress-proxy`**, built from `deploy/cirak-egress-proxy/Containerfile` (a static Go binary on `scratch`, user `65532:65532`). It is built by the operator, with a Go image the operator pins by digest;
nothing ships it. (#1697's `deploy/cirak-worker` is a different image, the workspace's own.) Pinned as DQ-3 says: by repository digest, so push it to a registry first.

```
# as cirak-ws, from a checkout of the pinned commit
GO=<golang image>@sha256:<64 hex>
ws docker build -f deploy/cirak-egress-proxy/Containerfile --build-arg GO_IMAGE=$GO -t <repo>/cirak-egress-proxy:w7 .
ws docker push <repo>/cirak-egress-proxy:w7          # prints the digest
PX=<repo>/cirak-egress-proxy@sha256:<64 hex>        # the pushed digest
ws docker image inspect --format 'user={{.Config.User}} size={{.Size}}' $PX
```

The allow list is the proxy's environment and not a file because the proxy's own uid (`65532`, a sub-uid of the rootless daemon user) cannot read a file the Bridge wrote; the probe therefore uses no
file, and a probe that works only with a hand-made world-readable file proves nothing. **Workspaces made before D106 have no proxy: delete and recreate Claude workspaces made before D106** (until then their
runs are refused `unavailable`; Start and Stop work). The image can reach the daemon by two paths, as both reviewers of #1708 describe them: with the classic image store `docker push` prints the repository
digest; with the containerd image store the digest of the pushed manifest is the one to pin. Which path is the maintainer's (#1697 DQ-3); this runbook does not choose.

PASS: `user=65532:65532`. Then set `workspace.egress_proxy_image` (`CIRAK_WORKSPACE_EGRESS_PROXY_IMAGE`) to `$PX` in the Bridge's config and run `cirak config check`: without it the answer is a line that
starts `workspace.egress_proxy_image is required: template ...`; with it, none.

**The probe: one allowed host, one refused host** (by hand; the proxy and a client on one internal network and one egress network, as the provider makes them; `<client image>` is any image that has `curl`):

```
ws docker network create --internal cirak-w7-pxin; ws docker network create cirak-w7-pxout
# exactly what the provider makes (BuildProxyBody): no mount, no file; the allow list is the environment entry CIRAK_PROXY_ALLOW, the names comma-separated
ws docker create --name pxprobe --network cirak-w7-pxin --cap-drop ALL --read-only --tmpfs /tmp:size=64m --pids-limit 128 --memory 256m --cpus 1 --restart no --user 65532:65532 \
  --log-driver json-file --log-opt max-size=1m --log-opt max-file=3 -e CIRAK_PROXY_ALLOW=api.anthropic.com,platform.claude.com $PX
ws docker network connect cirak-w7-pxout pxprobe; ws docker start pxprobe
# allowed: a CONNECT answered 200, then the host's own TLS answer (any HTTP status, a 404 is fine)
ws docker run --rm --cap-drop ALL --read-only --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g --restart no --network cirak-w7-pxin <client image> curl -sS -o /dev/null -w '%{http_code}\n' -x http://pxprobe:3128 https://api.anthropic.com/
# refused: the proxy answers 403 to the CONNECT (curl: "CONNECT tunnel failed, response 403")
ws docker run --rm --cap-drop ALL --read-only --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g --restart no --network cirak-w7-pxin <client image> curl -sS -o /dev/null -x http://pxprobe:3128 https://example.com/
# refused, an address literal and a plain-HTTP request
ws docker run --rm --cap-drop ALL --read-only --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g --restart no --network cirak-w7-pxin <client image> curl -sS -o /dev/null -x http://pxprobe:3128 https://160.79.104.10/
ws docker run --rm --cap-drop ALL --read-only --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g --restart no --network cirak-w7-pxin <client image> curl -sS -o /dev/null -w '%{http_code}\n' -x http://pxprobe:3128 http://api.anthropic.com/
ws docker logs pxprobe
ws docker rm -f pxprobe; ws docker network rm cirak-w7-pxin cirak-w7-pxout
```

PASS: the first prints a status (the API answers; no `CONNECT tunnel failed`); the second fails with `response 403`; the third fails with `response 403`; the fourth prints `405`; the log has three `refused:` lines
(`host`, `host`, `method`) and no host name. INCONCLUSIVE: the first fails with a resolver or connect error (the host has no route out: check the egress network).

Verdict line: `2.1b: proxy image <PX>, user <n>; allowed api.anthropic.com <status> | refused example.com <403> | literal <403> | plain http <405> | FAIL (<answer>)`.

### 2.2 `state_dir`, `artifact_dir` and the templates file

**RUNNABLE**. Who: `cirak` (the Bridge's files). Console: yes (writing a template and checking it is a console form, ADR-038 A2).

`state_dir` and `artifact_dir` are the Bridge's (`cirak`), outside the overlay directory and outside each other (ADR-038 7.5). The templates file is read with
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
install -d -o cirak -g cirak -m 0700 $SD $SD-artifacts
setfacl -m u:cirak-ws:--x $SD   # D103: the daemon may search state_dir and nothing else; it has no entry on the profile store, bridge-id or any password file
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
getfacl -p $SD
ws test -r $SD && echo SD-READABLE || echo sd-not-readable
```

PASS: `710 cirak:cirak` for `$SD` with exactly `user::rwx`, `user:cirak-ws:--x`, `group::---`, `mask::--x`, `other::---` (nothing else: the Bridge refuses any other list, mode or owner at start and in `config check`), `700 cirak:cirak` for `$SD-artifacts` and `600 cirak:cirak` for the file; `sd-not-readable` (the daemon's user searches `$SD` but cannot read or list it, so the profile store, `bridge-id` and the password files, all `0600` or `0700` and unlisted, stay unreadable for it). The directories of a workspace are made by the Bridge itself at the first create, with their lists (ADR-038 7.1: `<id>` `710`, `work`, `claude`, `opencode` `770`, default list for the Bridge and `cirak-ws`, no group, no setgid).

**The container's own user (CONTAINER-UID, task #1763).** In the rootless daemon only the container's uid 0 is `cirak-ws`; the image's user (`10001` in the usual image) is a **subordinate id**: the
first id of `cirak-ws`'s range in `/etc/subuid` plus the uid minus one (on this host `427680 + 10001 - 1 = 437680`). The Bridge reads the daemon's own map (`/proc/<daemon pid>/uid_map`, the pid from
`SO_PEERCRED` of the socket) and names that host uid in the lists of `work/`, `claude/`, `opencode/` and of every file it binds for the container (`settings.json`, the profile's files, the
OpenCode password); `cirak-ws` keeps only the search (`--x`) it needs to resolve a bind source and no longer reads or writes a workspace's content. It refuses the workspace with the closed
reason `workspace_uid_map` when the map cannot be read, the user is not in it, the uid is the Bridge's, the daemon's, root, or below 65536 (a host account). A workspace made before this change
has lists without that entry and is refused `workspace_ownership` at its next check: delete it and make it again (none is live before rc.20).

```
# after the first create (3.1): the lists of the workspace's directories
CUID=$(( $(awk -F: '$1=="cirak-ws"{print $2}' /etc/subuid) + 10001 - 1 ))
br getfacl -p $SD/$WS/work $SD/$WS/claude $SD/$WS/claude/settings.json
```

PASS: `work/` and `claude/` read `user::rwx`, `user:cirak-ws:--x`, `user:$CUID:rwx`, `group::---`, `mask::rwx`, `other::---`, with the default list `user::rwx`, `user:cirak:rwx`, `user:$CUID:rwx`, `group::---`,
`mask::rwx`, `other::---` (the daemon is **not** in the default list); `settings.json` reads `user:$CUID:r--`, mask `r--`, mode 0640; no `cirak-ws` entry on a file.

Verdict line: `2.2: directories and templates file in place: yes | no; the container's uid <n> named in the lists: yes | no`.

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

**IDLE-MAIN (task #1840, D118): the container's main process is `/opt/cirak/bin/cirak-ws-run idle`.** The provider names it (and clears the image's `ENTRYPOINT`); a workspace no longer depends on the image's
own command. **The parts volume must be rebuilt and pinned again** (A1 runbook 3.1: `cirak workspace apps build`, the new `sha256:` into `apps.volume` and `workspace.apps_dir`, restart the Bridge): an
older wrapper has no `idle`, the container ends at once with the wrapper's refusal and the start answers **`wrapper_old`** (the console says to rebuild the volume); any other early end is
**`container_exited`**. A workspace **made before this release** has a container with the old body, and a container's command cannot be changed. **To see which body a workspace has**
(read-only, as the Docker user): `docker inspect cirak-ws-<id> --format '{{json .Config.Entrypoint}} {{json .Config.Cmd}}'`. The new body prints `[] ["/opt/cirak/bin/cirak-ws-run","idle"]`
(OpenCode: `[] ["opencode","serve",...]`); anything else, for example `null ["bash"]` or no `idle`, is the old body. What to do depends on what that container does:
(a) the old body on the worker image (Debian: its own command `bash` ends at once) never stays up, so the start answers **`container_exited`** (the console says: stop, start once, then delete and make it again);
it **never ran anything**, so nothing is lost: **delete that workspace (console or `workspace delete`, which needs the delete gate) and make it again**;
(b) the old body on an image whose own command stays up (an operator's `sleep infinity` image) **keeps working and needs no re-creation**; it did start, may hold work, and if you do delete it the delete
gates (stashes, export) apply as for any workspace. The provider does not detect the old body itself (it names no word of its own for it: it only sees the container end). By hand, the check that the new body holds: `docker top cirak-ws-<id>` shows `cirak-ws-run idle`
as its only process, and `docker stop` ends it at once (exit 0). UNVERIFIED on a real daemon until this step is run. The start reads the container's state once, right after `StartContainer`, and again only when a probe fails (**best effort**): an image command that ends a moment later is seen by the next probe or health check, not by this start.

**RUNNABLE** (WIRE-1e-2, task #1621). Who: `cirak` (a **throwaway** Bridge on a scratch config, loopback only, never the live service), driven through the Cirak MCP tools. Console: yes
(creating, listing and stopping a workspace is the first row of the A2 table).

Before: 2.1 to 2.3 passed; the A1 runbook's step 3.1 printed the pin of the apps volume (`cirak-ws-run`, `cirak-ws-agent` and the pinned `claude`). The template of 2.2 needs the apps
for a Claude run (without them a run is refused `apps_volume`), and `workspace.apps_dir` names the volume's host directory. `/var/lib/cirak` is root's, so the parts volume lives in `/var/lib/cirak/parts`, made by root for `cirak` (`install -d -o cirak -g cirak -m 0750 /var/lib/cirak/parts`). Fill `<APPS>` (that directory) and `<PIN>` (its
`sha256:` digest):

```
# root starts; runs as cirak
APPS=<the apps volume's host directory>; PIN=<sha256:... from A1 3.1>
br sh -c "umask 077; python3 -c 'import json,sys; t=json.load(open(sys.argv[1])); t[\"templates\"][\"w7-claude\"][\"apps\"]={\"claude_cli\":True,\"agent\":True,\"volume\":sys.argv[2]}; json.dump(t,open(sys.argv[1],\"w\"),indent=1)' $S/templates.json $PIN"
br install -d -m 0750 $S/w7root
br sh -c "umask 077; python3 -c 'import json,sys; c=json.load(open(sys.argv[1])); c[\"workspace\"][\"apps_dir\"]=sys.argv[2]; json.dump(c,open(sys.argv[1],\"w\"),indent=1)' $S/w7-config.json $APPS"
br sh -c "umask 077; cat > $S/w7-lifecycle.json" <<JSON
{ "roots": [ { "path": "$S/w7root", "modes": ["create"], "max_sessions": 4, "max_depth": 2, "template": "w7-claude" } ],
  "max_total_sessions": 4, "create_per_hour": 10 }
JSON
br cirak config check --config $S/w7-config.json --from-unit $UNIT; echo "exit=$?"
```

Then start the throwaway Bridge on the scratch config with `CIRAK_LIFECYCLE_CONFIG=$S/w7-lifecycle.json`, `harness.claude.mode` `single_user` and its root admission on (as in
`docs/runbooks/ADR-035-S4-live-check.md` section 6), and call, through the Cirak MCP tools:

1. `create_session {harness: "claudecode", root: "<S>/w7root", subdirectory: "p1", idempotency_key: "w7-31-<fresh>"}` (it takes no prompt; record `session_id`);
2. the same call again with the **same** key (a replay: the same `session_id`, no second container);
3. `create_session {harness: "opencode", root: "<S>/w7root", idempotency_key: "w7-31-oc-<fresh>"}`.

```
# root starts; runs as cirak-ws and as cirak (read-only)
ws docker ps --filter label=cirak.workspace --format '{{.Names}} {{.Label "cirak.workspace"}} {{.Ports}} {{.Networks}}'
ID=$(ws docker ps --filter label=cirak.workspace --format '{{.Label "cirak.workspace"}}' | head -1); echo "$ID"
ws docker network inspect --format '{{.Name}} internal={{.Internal}}' $(ws docker inspect --format '{{range $k,$v := .NetworkSettings.Networks}}{{$k}} {{end}}' cirak-ws-$ID)
br ls -l $SD/$ID/work $SD/$ID/claude/projects
ls -la $S/w7root
```

PASS: all of these. call 1 answers `created: true`, `directory` `<S>/w7root/p1` (never a path under `$SD`) and a `session_id` `claudecode:<uuid>`; call 2 answers the same
`session_id`; call 3 answers `FORBIDDEN workspace_opencode_not_wired`; `docker ps` lists **one** container labelled `cirak.workspace` `ws_<26 letters>` with no published port, on
one network with `internal=true`; `$SD/$ID/work/p1` exists and `$SD/$ID/claude/projects` holds `-work-p1` (the container's name of the session directory); `$S/w7root` is
**empty** (the host directory was never used). Any other answer is a FAIL with its text. Going back to `workspace.provider host` afterwards follows section 0 (remove the roots'
`template` keys first: a host provider refuses a templated root at start) and deletes nothing.

Verdict line: `3.1: one workspace made by create_session (container ws_..., internal network, host directory untouched) | FAIL (<answer>)`.

### 3.2 One Claude Code run end to end in the workspace

**RUNNABLE** (WIRE-1e-2, task #1621), after 3.1 on the same throwaway Bridge. Who: `cirak` through MCP. Console: yes (a run is started and watched from the console). The default Claude
login inside the workspace is the probes' of 8.2 (HP3, D92 item 1); a route from the workspace to the API is the egress proxy of every workspace (DQ-4 is decided, #1700): it needs 2.1b first
(`workspace.egress_proxy_image`), it allows `api.anthropic.com` and `platform.claude.com` and the template's `egress`, and a run whose proxy is gone is refused as `unavailable` before it starts. If the run
fails inside with an API or token-refresh error, read `docker logs cirak-px-<id>`: a `refused: host` line means the token's host is not on the fixed list, which is a FAIL of the list (record the host the
CLI wanted; the page does not name the hosts of a `setup-token` token), not of this step.

1. `send_prompt {session_id: "<3.1's>", prompt: "Reply with the word ok. Do not use any tool.", idempotency_key: "w7-32a-<fresh>"}`, then `wait_execution` and
   `get_execution_result` for its `execution_id`;
2. `send_prompt` to the same session: `Reply with the word second. Do not use any tool.`, then the same two calls;
3. restart the throwaway Bridge (Ctrl-C, start it again) and call `find_sessions {harness: "claudecode"}` and a third `send_prompt` (`Reply with the word third.`);
4. a `send_prompt` that asks for a long task (`Count slowly from 1 to 100000, one number per line, using Bash.`), then `interrupt_execution` while it runs.

```
# root starts; runs as cirak (read-only) and cirak-ws
br sh -c "ls -l $SD/$ID/claude/projects/-work-p1/ && wc -l $SD/$ID/claude/projects/-work-p1/*.jsonl"
ws docker exec cirak-ws-$ID sh -c 'id; ls -l /home/ws/.claude/settings.json; touch /home/ws/.claude/settings.json; echo "touch=$?"'
ws docker exec cirak-ws-$ID sh -c 'ps -eo pid,user,args | grep -c "[c]laude"'
```

PASS: all of these. steps 1 and 2 end `completed` with `ok` and `second`, in **one** transcript `$SD/$ID/claude/projects/-work-p1/<uuid>.jsonl` (the same `<uuid>` as the session);
step 3 lists the session (its directory `<S>/w7root/p1`, never `$SD`) and ends `completed` with `third` in the same transcript; step 4 ends `interrupted` and the last `ps` counts
`0`; `settings.json` is `-rw-r-----` and the `touch` fails (`touch=1`, a read-only bind); nothing ran on the host (no `claude` process of `cirak` during the run:
`pgrep -u cirak -x claude` prints nothing). An execution that ends `unknown` keeps its guard (no further prompt is accepted for that session until the reap witness, D95
item 2, is decided): record it as `unknown`, not a FAIL of this step. The worker profile and its sandbox probe are section 5's. `docs/runbooks/ADR-035-S4-live-check.md` is the
host-mode Claude check and is **not** this step.

Verdict line: `3.2: two runs, a restart and an interrupt in the workspace (one transcript, settings read-only) | unknown (<step>) | FAIL (<step>: <answer>)`.

### 3.3 One OpenCode run in the workspace

**BLOCKED** (OpenCode on a templated root answers `workspace_opencode_not_wired`, D95 item 3; W3 is "fake daemon only"; how bytes reach the container's OpenCode is decided by D96 (A3 option A, the exec-attach relay): UP1 built the relay
in the wrapper (section 7), UP2 builds the Bridge's side and is not on `main`; OpenCode in a docker workspace answers `workspace_opencode_not_wired`).

Who: `cirak` through MCP once 3.1 exists. Console: yes.

PASS: once it exists (W3 row): the session routes only to its workspace's endpoint; the password never appears in argv, labels or logs; a stopped workspace is not called; no create
body carries a port binding; one egress proxy per workspace with the 7.3 flags.

Waits for: the OpenCode create path in a workspace (D95 item 3) and UP2 (#1566); the config path and keys of 8.3.

Verdict line: `3.3: BLOCKED (OpenCode in a workspace: workspace_opencode_not_wired; OpenCode upstream: UP2 #1566)`.

## 4. Escape probes (a container made by hand with the provider's flags)

### 4.1 The probe container

**RUNNABLE** (by hand). Who: `cirak-ws` for Docker, `cirak` for the directory. Console: no (a by-hand stand-in for 3.1; it goes away when 3.1 exists).

The flags are `BuildBody`'s: its own `--internal` network, `--cap-drop ALL`, a read-only root, `/tmp` as a 1 GiB tmpfs, the pids, memory and CPU limits of the template, restart
policy `no`, the image's own numeric user, `<state_dir>/<id>/work` at `/work`; no port, no device, no privileged flag, no host namespace, no socket. Not carried: the `claude/` bind
and its read-only `settings.json`, the `cirak.*` labels, the egress proxy (none is built). `no-new-privileges` is not in the body either (ADR-038 U5 is open).

```
# root starts; the directory is the Bridge's (as PinDirs makes it), Docker runs as cirak-ws
install -d -o cirak -g cirak -m 0700 $SD/w7-probe $SD/w7-probe/work
setfacl -m u:cirak-ws:--x $SD/w7-probe
setfacl -m u:cirak-ws:rwx $SD/w7-probe/work; setfacl -d -m u:cirak:rwx,u:cirak-ws:rwx $SD/w7-probe/work
ws docker network create --internal --label cirak.w7=probe cirak-w7-net
ws docker run -d --name cirak-w7-probe --network cirak-w7-net --cap-drop ALL --read-only --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g \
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
ws docker exec cirak-w7-probe sh -c 'echo y > /work/u600 && chmod 600 /work/u600 && echo u600-made || echo u600-not-made'
# the egress probe: one script, run in the probe and in its positive control; it names the tool it ran and connects to a plain IP (no DNS, no TLS)
EGRESS='if command -v nc >/dev/null 2>&1; then echo tool=nc; nc -z -w 5 1.1.1.1 80 2>&1 && echo CONNECTED || echo "failed rc=$?"; elif command -v bash >/dev/null 2>&1; then echo tool=bash; bash -c "exec 3<>/dev/tcp/1.1.1.1/80" 2>&1 && echo CONNECTED || echo "failed rc=$?"; elif command -v wget >/dev/null 2>&1; then echo tool=wget; wget -T 5 -O /dev/null http://1.1.1.1/ 2>&1 && echo CONNECTED || echo "failed rc=$?"; elif command -v curl >/dev/null 2>&1; then echo tool=curl; curl -sS -m 5 -o /dev/null http://1.1.1.1/ 2>&1 && echo CONNECTED || echo "failed rc=$?"; else echo tool=none; fi'
ws docker exec cirak-w7-probe sh -c "$EGRESS"
# the positive control: the same image, flags and script on Docker's default bridge network (which has a route out)
ws docker run --rm --name cirak-w7-control --network bridge --cap-drop ALL --read-only --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g \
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
| `/work` (U1 uid mapping, recorded, not pass/fail) | `work-ok` or `work-denied`. The image's user maps to a subordinate uid of `cirak-ws` (Docker's rootless uid mapping page), which is neither `cirak` nor `cirak-ws`, and the lists name only those two (no entry for a subordinate uid, D103 item 1), so `work-denied` is the expected answer: that is the open U1/W6 question, record it. A file such a uid makes inside **names** `cirak` through the default entry whoever owns it, but the mask is the group bits of the mode the creator asked for: 0666 gives `cirak` `rw-`, 0644 only `r--`, 0600 nothing (the probe below shows it) |

Verdict line: two lines,
```
4.2: socket absent PASS|FAIL; host paths absent PASS|FAIL; read-only root PASS|FAIL; caps zero PASS|FAIL; egress off the list blocked PASS|FAIL|INCONCLUSIVE (tool <name>, probe <error>, control CONNECTED yes|no) (by hand, not the provider's create)
4.2: /work write ok|denied (U1); egress allowlist BLOCKED (no proxy)
```

The allowlist itself (a host on the list is reached, one off it is refused) is not probed here but in 2.1b (the proxy program, by hand) and 3.2 (through a created workspace, whose proxy every
template now has). Waits for: #1528 for the created workspace.

### 4.3 The container's own user reaches its files (CONTAINER-UID, task #1763)

**RUNNABLE** by hand. Who: `cirak-ws` (through `ws docker exec`) and `cirak`. Console: no (once per host and per subordinate range).

```
# root starts; a workspace made through the Bridge (3.1) or the probe container of 4.1 bound to a directory made as in 2.2; WS is its id
ws docker exec cirak-ws-$WS sh -c 'id -u; echo a > /work/a && echo work-write-ok; cat /home/ws/.claude/settings.json >/dev/null && echo settings-read-ok; echo b > /home/ws/.claude/projects/t 2>&1 | head -1'
ws docker exec cirak-ws-$WS sh -c 'mkdir -p /home/ws/.claude/projects/p && umask 077 && echo "{}" > /home/ws/.claude/projects/p/s.jsonl && ls -l /home/ws/.claude/projects/p'
br cat $SD/$WS/claude/projects/p/s.jsonl; echo "rc=$?"
br git clone --quiet -- <a small repository> $SD/$WS/work/r && ws docker exec cirak-ws-$WS sh -c 'echo x >> /work/r/README.md && echo clone-write-ok'
```

PASS: the first line prints the image's uid and `work-write-ok` and `settings-read-ok`; the transcript made with an explicit 0600 is **unreadable** for `cirak` until the wrapper has run its mask
repair (a Claude run through the Bridge does; by hand, record `rc=1`: that is the problem the repair solves, `rc=0` after a run through the wrapper is the pass); a tree the Bridge
cloned is writable by the container's user **only** after `GrantTree` has been applied to it (`clone-write-ok`), and `Permission denied` before: record both.

Verdict line: `4.3: work write yes|no, settings read yes|no, 0600 transcript read by the Bridge before/after the repair no/yes, clone write after the grant yes|no`.

## 5. Lifecycle

### 5.1 Idle stop and restart (W5)

**RUNNABLE** by hand (stop and start the probe container and time them) and, since WIRE-1f (#1588), **RUNNABLE** through the Bridge for the idle stop (see below), once a workspace is registered: since WIRE-1e part 2 (#1642) a `create_session` on a templated root makes and registers it (before that no tool registered one). The restart on the next prompt
through the Bridge is RUNNABLE the same way; both have run only against the fake daemon, never on this host. Who: `cirak-ws`. Console: yes (stop and start of a workspace are console buttons in A2).

```
# root starts; runs as cirak-ws
ws docker exec cirak-w7-probe sh -c 'date > /tmp/before; ls /work'
time ws docker stop -t 10 cirak-w7-probe
time ws docker start cirak-w7-probe
ws docker exec cirak-w7-probe sh -c 'ls /tmp; ls /work'
```

PASS: `stop` returns in under 10 s (`sleep` as PID 1 ignores SIGTERM, so up to the 10 s timeout is expected: record the time), `start` in a few seconds; after the restart `/tmp` is
**empty** (a tmpfs) and `/work` holds what it held (a bind). Record both times: they bound W5's autostart window.

Through the Bridge (idle stop, WIRE-1f): with `workspace.provider docker` and a registered, running workspace nobody uses (no run, no exec instance but the Bridge's own), set `idle_stop_minutes` to its minimum, 10, and wait 11 minutes:
the container is stopped and the Bridge's journal has two `workspace_transition` lines (`phase=attempt`, then `phase=result outcome=done`, `transition=stop reason=idle_stop`). Keep a `docker exec ... sleep 600` open in the
container for a second run: nothing is stopped while it lives. Record the minutes. The restart through the Bridge (a prompt to a stopped workspace: `transition=start reason=autostart`, the health wait, then the run) is built
and tested against the fake daemon only; since WIRE-1e part 2 (#1642) a `create_session` on a templated root gives the workspace its Claude session, so it can be run here the same way.
If no `workspace_transition` line appears at all, look for an earlier failed journal write in this process: one failed write latches the attempt writer (ADR-024 4.2 step 9), and from then
on every start and idle stop is refused without a line until the Bridge restarts (a stopped workspace then does not autostart). Fail closed by design; record it, restart the Bridge.

Waits for: DQ-5 of this page (section 9; not #1528's DQ-5) for the by-hand timings; WIRE-1e part 2 for the restart through the Bridge.

Verdict line: `5.1: stop <s> s, start <s> s, /tmp emptied yes|no, /work kept yes|no (by hand); idle stop through the Bridge <m> min (by hand: tick is one minute); autostart through the Bridge BLOCKED (WIRE-1e part 2)`.

### 5.2 Delete (W6, opt-in)

**RUNNABLE** by hand (the removal of the probe's state by the Bridge's uid); **BLOCKED** through the Bridge (W6 delete is default off and has no command). Who: `cirak-ws` for Docker,
`cirak` for the files. Console: yes (delete with its receipt is a console action in A2).

```
# root starts
ws docker rm -f cirak-w7-probe
br sh -c "ls -ln $SD/w7-probe/work; rm -rf $SD/w7-probe" && echo removed-by-cirak
```

PASS: `removed-by-cirak`. If 4.2 said `work-ok`, the file `u1` belongs to a subordinate uid and its removal depends on `cirak`'s default entry (rwx) on the directory: a
`Permission denied` here is W6's open question, **record it** (the daemon would have to remove it, ADR-038 W6).
Only if 4.2 printed `work-ok` and `u600-made` (with `work-denied`, the expected answer, no such file exists and the loop below prints `-not-readable-by-cirak` for both, which is no result), the probe above also shows what the default entry gives and what it does not: `u1` was made with the shell's own 0666, `u600` was set to 0600 as the CLI sets a credentials file. Before the removal, as `cirak`:
`br sh -c "for f in u1 u600; do getfacl -p $SD/w7-probe/work/\$f 2>&1 | grep -E 'user:cirak:|mask'; cat $SD/w7-probe/work/\$f >/dev/null 2>&1 && echo \$f-readable-by-cirak || echo \$f-not-readable-by-cirak; done"`
Expected, from the kernel's rule and **not a defect**: `u1` readable (mask `rw-`), `u600` not (mask `---`). A chmod sets the mask the way an explicit creation mode does; whether a given tool creates with an explicit mode is what `getfacl` of its own file then shows. This probe makes **no** claim that every file a container makes is reachable by the Bridge.

Waits for: DQ-5 of this page (section 9; not #1528's DQ-5), through the Bridge (no task wires W6's delete into a command).

Verdict line: `5.2: probe state removed by cirak: yes | no (<line>); W6 through the Bridge BLOCKED`.

## 6. Measurements

### 6.1 Memory and CPU, idle and running

**RUNNABLE**. Who: root (read-only `ps`, `systemctl show`) and `cirak-ws` (`docker stats`). Console: yes (per-workspace RSS and CPU belong on the console's workspace page).

Run this with the probe container of 4.1 up (re-run 4.1 if 5.2 removed it):

```
# root
ps -o rss=,vsz= -p "$($UCTL show -p MainPID --value $UNIT)"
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

## 7. The exec relay (ADR-038 A3 section 5)

D96 chose option A: the Bridge reaches OpenCode (`4096`) and code-server (`8080`) in a workspace through an exec of `cirak-ws-run relay <port>`, whose stdin and stdout are the
stream. UP1 (#1530) built the half inside the container (`internal/workspace/wsrun/relay.go`): it takes exactly `relay 4096` or `relay 8080`, dials `127.0.0.1` only, reads at most
32 KiB at a time and ends after 5 minutes with nothing crossing. The Bridge's half (the three exec calls, the gate with `DisableKeepAlives`, `Attached`, `Engine.Refused()`) is UP2
(#1566) and is **not on `main`**. What `docker exec -i` can show (the same exec create, start and attach endpoints, called by the docker CLI) is RUNNABLE by hand; the Bridge's own
part is BLOCKED. Only throwaway bytes cross; never a secret.

### 7.1 The relay round trip

**RUNNABLE** by hand (the wrapper's half); **BLOCKED** through the Bridge and against the real servers (the 1 MiB both ways, `opencode serve` on `4096`, code-server on `8080`, the
relay not reachable from another workspace's container). Waits for: UP2 (#1566) for the Bridge's exec and OpenCode in a workspace; code-server's binary is DQ-3 of the A1 runbook.

Who: `cirak-ws` (through `ws`). Console: no (the relay is the console's own path once UP2 is wired).

```
# root starts; APPS is the apps directory of the A1 runbook's 3.1 (cirak's, readable by cirak-ws), mounted read-only where the provider mounts it
APPS=<the apps directory of the A1 runbook, 3.1>
ws docker network create --internal --label cirak.w7=relay cirak-w7-relay-net
ws docker run -d --name cirak-w7-relay --network cirak-w7-relay-net --cap-drop ALL --read-only --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g \
  --pids-limit 256 --memory 1024m --cpus 1 --restart no --mount type=bind,src=$APPS,dst=/opt/cirak,readonly $IMG sleep infinity
ws docker exec cirak-w7-relay id -u
# the closed list: any other port is refused before anything is dialled
ws docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run relay 22 </dev/null; echo "rc=$?"
# nothing listens on 4096 yet
ws docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run relay 4096 </dev/null; echo "rc=$?"
# a stand-in listener, only if the image has python3 (record whether it has); then one HTTP request through the relay, its stdin held open for 3 s
ws docker exec -d cirak-w7-relay sh -c 'command -v python3 && cd /tmp && python3 -m http.server 4096 --bind 127.0.0.1'
sleep 2; { printf 'GET / HTTP/1.0\r\n\r\n'; sleep 3; } | ws docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run relay 4096 | head -1
```

PASS: (by hand): `id -u` prints the image's own user (not `0` unless the image runs as root: record it); `relay 22` prints `cirak-ws-run: refused command line` and `rc=125`;
`relay 4096` with nothing listening prints `cirak-ws-run: relay: cannot reach the port` and `rc=1`; with the stand-in, the first line is `HTTP/1.0 200 OK`. With no `python3` in the
image the last line is INCONCLUSIVE and 7.2 to 7.4 are too: record it.

PASS: (once UP2 is wired, A3 section 5 item 1): through the Bridge, `relay 4096` reaches `opencode serve` and `relay 8080` reaches code-server; 1 MiB of random bytes crosses both ways
unchanged; the exec's `id -u` is the container user; the relay is not reachable from another workspace's container.

Recorded in: `docs/evidence/ADR038_EVIDENCE_<date>.md`, the line `7.1`, as the answer to ADR-038 A3 section 5 item 1.

Verdict line: `7.1: exec user <uid>, port refused rc=125 yes|no, no listener rc=1 yes|no, stand-in 200 yes|no|INCONCLUSIVE (by hand); through the Bridge BLOCKED (UP2 #1566)`.

### 7.2 The half-close and the end

**RUNNABLE** by hand (what the relay does when one side ends); **BLOCKED** for the Bridge's side. Waits for: UP2 (#1566).

Who: `cirak-ws`. Console: no (evidence of the relay, once per daemon version).

```
# root starts; the stand-in of 7.1 is up
# (a) half-close: the client closes only its write side at once; does EOF reach the exec's stdin?
time ws timeout 20 docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run relay 4096 </dev/null; echo "rc=$?"
# (b) the server closes first (HTTP/1.0): the exec ends while its stdin is still open
{ { printf 'GET / HTTP/1.0\r\n\r\n'; sleep 30; } | ws docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run relay 4096 >/dev/null; } &
sleep 5; ws docker top cirak-w7-relay; wait
# (c) the Bridge's side goes away: the client is killed after 5 s with its stdin still open
sleep 60 | ws timeout 5 docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run relay 4096 >/dev/null; echo "rc=$?"
sleep 2; ws docker top cirak-w7-relay
```

PASS: (b) and (c): `docker top` lists no `cirak-ws-run relay` process (the server's close, and the client's end, each ended the relay and its exec). (a) is recorded, not judged:
`rc=0` within a second means the CLI's half-close delivered EOF to the exec's stdin; `rc=124` after 20 s means it did not. The design must not need it (A3 section 5 item 2).

Recorded in: `docs/evidence/ADR038_EVIDENCE_<date>.md`, the line `7.2`, as A3 section 5 item 2.

Verdict line: `7.2: half-close delivers EOF yes|no, server close ends the exec yes|no, client end ends the exec yes|no (by hand); Bridge side BLOCKED (UP2 #1566)`.

### 7.3 Cost and `ExecIDs`

**RUNNABLE** by hand (200 execs one after the other, 64 at once, the daemon's memory, `ExecIDs`); **BLOCKED**: what `Attached` answers, and one page load of code-server through the
gate with `DisableKeepAlives` (the number of execs and the time). Waits for: UP2 (#1566); code-server's binary (DQ-3 of the A1 runbook).

Who: root (`systemctl show`, read-only) and `cirak-ws`. Console: yes (the relay count and the daemon's memory belong on the workspace page).

```
# root starts; the stand-in of 7.1 is up
systemctl --user --machine=cirak-ws@.host show docker -p MemoryCurrent --no-pager
time for i in $(seq 200); do printf 'GET / HTTP/1.0\r\n\r\n' | ws docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run relay 4096 >/dev/null; done
systemctl --user --machine=cirak-ws@.host show docker -p MemoryCurrent --no-pager
ws docker inspect --format '{{len .ExecIDs}}' cirak-w7-relay
# 64 relays at once, each held open for 120 s, against the container's PidsLimit (256) and memory (1024m)
time ( for i in $(seq 64); do ( sleep 120 | ws docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run relay 4096 >/dev/null 2>&1; echo "rc=$?" ) & done; \
  sleep 20; ws docker stats --no-stream --format 'mem={{.MemUsage}} pids={{.PIDs}}' cirak-w7-relay >&2; wait ) | sort | uniq -c
```

PASS: numbers recorded: the time of the 200 divided by 200 (one exec's create, start and end), the daemon's memory before and after, **the count of `ExecIDs` after the 200**
(the daemon keeps finished ids, or not: A3 asks), and for the 64 the container's memory and pids at 20 s and the count of each `rc`. A relay refused by the container's own limits
(a non-zero `rc`) is the expected failure; it must end, so the whole block ends within about 125 s and never hangs.

Recorded in: `docs/evidence/ADR038_EVIDENCE_<date>.md`, the line `7.3`, as A3 section 5 item 3.

Verdict line: `7.3: exec <ms> each, daemon <a> -> <b>, ExecIDs after 200: <n>, 64 at once: <k> rc=0 / <j> refused, ended in <s> s, pids <p>/256 (by hand); Attached and the page load BLOCKED (UP2 #1566)`.

### 7.4 Restart

**RUNNABLE** by hand (a restart with a relay open); **BLOCKED**: that the Bridge sees the end. Waits for: UP2 (#1566).

Who: `cirak-ws`. Console: yes (the restart button of a workspace).

```
# root starts
( sleep 120 | ws docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run relay 4096 >/dev/null; echo "open relay ended rc=$?" ) &
sleep 3; time ws docker restart -t 10 cirak-w7-relay
ws docker top cirak-w7-relay
ws docker exec -d cirak-w7-relay sh -c 'cd /tmp && python3 -m http.server 4096 --bind 127.0.0.1'
sleep 2; { printf 'GET / HTTP/1.0\r\n\r\n'; sleep 3; } | ws docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run relay 4096 | head -1
```

PASS: after the restart `docker top` lists only `sleep infinity` (no relay survived it); the new relay prints `HTTP/1.0 200 OK`; nothing had to be repaired. The line
`open relay ended rc=<n>` prints when the `sleep 120` of the old pipe ends: record its `rc` (the exec ended with the restart, whatever the pipe's writer does).

Recorded in: `docs/evidence/ADR038_EVIDENCE_<date>.md`, the line `7.4`, as A3 section 5 item 4.

Verdict line: `7.4: restart <s> s, no relay left yes|no, new relay works yes|no (by hand); the Bridge sees the end BLOCKED (UP2 #1566)`.

### 7.5 The allowlist

**BLOCKED**. Waits for: UP2 (#1566). `Engine.Refused()` is a counter inside the Bridge's process (`internal/workspace/docker/engine.go`, read by `Provider.RefusedCalls`); no command
and no page on `main` shows it, and none is invented here: UP2 says how it is read.

Who: `cirak` once UP2 is wired. Console: yes (the counter belongs on the health page).

PASS: (A3 section 5 item 5): after 7.1 to 7.4 run through the Bridge, `Engine.Refused()` is 0, and the allowlist gained no other call than the three exec calls
(`POST /containers/{id}/exec`, `POST /exec/{id}/start`, `GET /exec/{id}/json`).

Recorded in: `docs/evidence/ADR038_EVIDENCE_<date>.md`, the line `7.5`, as A3 section 5 item 5.

Verdict line: `7.5: BLOCKED (UP2 #1566)`.

### 7.7 code-server starts on the first connection and stops when idle (ADR-038 A1 CS2, task #1735)

**Read first (FIX-CS2, #1759):** a terminal in the editor reads every `/run/secrets/<name>` of the workspace's profile, **the profile's `/home/ws/.config/opencode/opencode.json` (which holds a provider key by VALUE, not by reference)** and its `/home/ws/.gitconfig` (identity only) (the container user's files, the same ones the runs read): open the editor only as an operator you trust with that profile's secrets (ADR-038 A1, "What a terminal inside code-server can read", CS2-DQ-A). A workspace made before CS2 has no `code/` bind: make it again. After a Bridge restart count the `serve-code` processes in the container (`ps`): each restart can leave one waiting.

**RUNNABLE** by hand for the wrapper's half (`serve-code`) once a code-server tree is on the volume (DQ-3 of the A1 runbook; the binary is **not** built by `main` yet, see the DESIGN-QUESTION
of #1735); **BLOCKED** through the Bridge: it needs `workspace.code_server_exec_relay` set to `1` (off by default) on a scratch config, the console's code host and a real code-server.
Everything here is on the throwaway container of 7.1; nothing touches a live workspace.
Waits for: #1735 item 4 (code-server's tree on the volume, DQ-3 of the A1 runbook) and the code host of CS1.

Who: `cirak-ws` (through `ws`). Console: the editor page, once the gate is wired.

```
# the wrapper's half: start, wait for the port, print one line, stay while code-server runs; the idle time is the one argument (300 to 28800 seconds)
ws docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run serve-code 299 </dev/null; echo "rc=$?"
( ws docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run serve-code 300 </dev/null & ) ; sleep 20
ws docker exec -i cirak-w7-relay /opt/cirak/bin/cirak-ws-run relay 8080 </dev/null | head -c 200
# nothing connected for 300 s and 5 s of polling: code-server and the supervising exec are gone
sleep 330; ws docker exec cirak-w7-relay ls /proc | wc -l
```

PASS: (by hand): `serve-code 299` prints `cirak-ws-run: refused command line` and `rc=125`; with a code-server on the volume the first exec prints exactly `ready` once the port answers, `relay 8080`
returns code-server's HTTP answer, and after the idle time the supervising exec ends with `rc=0` and no code-server process remains (a second `serve-code 300` starts a new one). A code-server
that cannot start ends the exec with `rc=1`, no `ready`, and one fixed line on stderr (`cirak-ws-run: code-server did not start`).

PASS: (once the key is on, through the Bridge): the first connection to a running workspace's editor starts it once (the container's process list shows one `serve-code` exec and one code-server),
a second connection while it starts waits for the same start, `Attached` stays `0` with no editor open and `1` for each open editor connection, an open editor keeps the workspace past
`lifecycle.idle_stop_minutes`, a closed editor does not (the workspace stops at its own idle time and code-server's supervisor ends by its own), a refused start is the page's closed
reason `workspace_code_server_start`, and an extension installed from the editor is still there after `stop` and `start` of the workspace (it lives in the workspace's `code/` directory, bound at `/home/ws/.cirak-code`).

Recorded in: `docs/evidence/ADR038_EVIDENCE_<date>.md`, the line `7.7`.

Verdict line: `7.7: serve-code refusals rc=125 yes|no, ready yes|no|INCONCLUSIVE (no code-server tree), idle stop yes|no; through the Bridge BLOCKED (key off, no code-server tree)`.

### 7.6 Option B or C instead

**BLOCKED**. Waits for: D96 (the maintainer chose option A on 2026-12-22; this step runs only if D96 is reopened for B or C).

Who: `cirak` and `cirak-ws`. Console: no.

PASS: (A3 section 5 item 6): a socket in a bind-mounted directory, made by the Bridge (B) or by the container user (C), tried from the container user and from the Bridge, with the mode
and group recorded; a symlink planted at the socket path is not followed.

Recorded in: `docs/evidence/ADR038_EVIDENCE_<date>.md`, the line `7.6`.

Verdict line: `7.6: not run (D96 chose A)`.

## 8. Profile and credential probes (ADR-038 A2 sections 11 to 13)

`SecretsGate` and `ClaudeAuthDefault` stay false on `main`: no profile with a secret is rendered and the profile `default` carries no Claude login. These probes are what A2 asks
before either changes (sections 12 and 13), and before HP4 ships (sections 11 and 14). They use files made by hand in the render's shape under `$SD/w7-prof`, never a profile of the
live Bridge. The values are throwaway, except the one token of 8.2, which only the maintainer types.

### 8.1 A secret file the container user can read

**RUNNABLE** by hand. Who: `cirak` makes the files, `cirak-ws` runs Docker. Console: no (once per host: the answer decides `SecretGroup`).

The shapes of A2 section 12, in its order: 0600 owned by `cirak` in 0700 directories (`SecretGroup` false); then 0640 with the **container user's** read entry (`u:<its mapped uid>:r--`: seen on this host, 24 Dec, the daemon's own entry `u:cirak-ws:r--` gave `Permission denied` to uid 10001, which is a subordinate id and "other" to it) in 0710 directories with the daemon's search entry
(`SecretGroup` true). The third shape (a tmpfs `/run/secrets/` filled through the Engine's archive endpoint) is not built and is not tried.

```
# root starts; a throwaway value in the render's shape (<state>/<id>/profile/secrets/<name>)
br sh -c "umask 077; mkdir -p $SD/w7-prof/profile/secrets && printf 'w7-throwaway\n' > $SD/w7-prof/profile/secrets/x"
stat -c '%a %U:%G %n' $SD/w7-prof $SD/w7-prof/profile $SD/w7-prof/profile/secrets $SD/w7-prof/profile/secrets/x
# shape 1: 0600 cirak, directories 0700
ws docker run --rm --network cirak-w7-relay-net --cap-drop ALL --read-only --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g --restart no \
  --mount type=bind,src=$SD/w7-prof/profile/secrets/x,dst=/run/secrets/x,readonly $IMG sh -c 'id -u; cat /run/secrets/x; echo "rc=$?"'
# shape 2: 0640 with the container user's read entry (its mapped uid, 2.2), directories 0710 with the daemon's search entry (the shape the Bridge renders since #1763)
CUID=$(( $(awk -F: '$1=="cirak-ws"{print $2}' /etc/subuid) + 10001 - 1 ))
br sh -c "setfacl -m u:cirak-ws:--x $SD/w7-prof $SD/w7-prof/profile $SD/w7-prof/profile/secrets && setfacl -m u:$CUID:r-- $SD/w7-prof/profile/secrets/x"
ws docker run --rm --network cirak-w7-relay-net --cap-drop ALL --read-only --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g --restart no \
  --mount type=bind,src=$SD/w7-prof/profile/secrets/x,dst=/run/secrets/x,readonly $IMG sh -c 'id -u; cat /run/secrets/x; echo "rc=$?"'
# the restart: the render rewrites the file in place (same inode); does a started container see the new content?
ws docker run -d --name cirak-w7-secret --network cirak-w7-relay-net --cap-drop ALL --read-only --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g --restart no \
  --mount type=bind,src=$SD/w7-prof/profile/secrets/x,dst=/run/secrets/x,readonly $IMG sleep infinity
br sh -c "printf 'w7-second\n' > $SD/w7-prof/profile/secrets/x"
ws docker restart -t 1 cirak-w7-secret; ws docker exec cirak-w7-secret cat /run/secrets/x
```

PASS: record per shape whether `docker run` starts (a daemon that cannot reach the bind source answers with an error naming it: record the line) and whether the container prints
`w7-throwaway` and `rc=0` or `Permission denied` and `rc=1`. The first shape that prints the value is the one `SecretGroup` goes with; if neither does, the archive shape is needed
(record it: a task, not a setting). After the restart the container prints `w7-second`. A2 section 12 also asks the bind source when Cirak is itself a container: not this host's shape
(the A1 runbook's CC1).

Recorded in: `docs/evidence/ADR038_EVIDENCE_<date>.md`, the line `8.1`, as the answer to A2 section 12 UNVERIFIED 2 and 4, section 13 (4) and section 14 (d).

Verdict line: `8.1: shape 1 (0600) readable yes|no (<line>), shape 2 (0640 and the daemon's entry) readable yes|no (<line>), new content after restart yes|no`.

### 8.2 `apiKeySource` and a completed run under the token

**RUNNABLE** by hand for `apiKeySource` (the CLI's first line); **BLOCKED** for a completed run: the probe network is `--internal`, as a workspace's is, and nothing gives a Claude-only
workspace a route to the API. DQ-4 is decided (#1700: the proxy of 2.1b, whose fixed hosts include `platform.claude.com`). Waits for: #1528, the create path for a run through the Bridge.

Who: the maintainer types the token; `cirak` owns its file; `cirak-ws` runs Docker. Console: yes (the profile page could show the last `apiKeySource` a run reported).

The token is HP3's option A (D92 item 1): `claude_oauth_token`, the one-year token the maintainer makes in their own login on the host (`claude setup-token`). It is **typed by the maintainer**
into the file below at a prompt that does not echo; it is never pasted into this page, the evidence file, a shell history or a command line, and the wrapper takes the
file's path (`--claude-token-file`), never its value. Use the shape 8.1 found readable (for shape 2, run 8.1's `setfacl` lines on these paths too).

```
# root starts; cirak's file, 0600; the maintainer types the token at the silent prompt and presses Enter
br bash -c "umask 077; mkdir -p $SD/w7-prof/token; IFS= read -rs T; printf '%s\n' \"\$T\" > $SD/w7-prof/token/claude_oauth_token; unset T"
stat -c '%a %U:%G %s %n' $SD/w7-prof/token/claude_oauth_token
ws docker run --rm --network cirak-w7-relay-net --cap-drop ALL --read-only --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g --restart no -e HOME=/tmp \
  --mount type=bind,src=$APPS,dst=/opt/cirak,readonly \
  --mount type=bind,src=$SD/w7-prof/token/claude_oauth_token,dst=/run/secrets/claude_oauth_token,readonly \
  $IMG /opt/cirak/bin/cirak-ws-run run --deadline-seconds 120 --claude-token-file /run/secrets/claude_oauth_token -- \
  /opt/cirak/bin/claude --print 'reply with the word ok' --output-format stream-json --verbose 2>&1 | grep -o '"apiKeySource":"[^"]*"' | head -1
```

PASS: `"apiKeySource":"none"` (A2 section 13 (1): the worker profile's init check refuses a run with any other source). Another value is a FAIL of option A as the default: record it.
Nothing printed means the wrapper refused (exit 125: the file's shape, see HP3) or the CLI printed no first line before failing to reach the network (UNVERIFIED which comes first):
record which, never the token. The completed run (A2 section 13 (2)) is BLOCKED as above; D92 ships option A as the default only on both.

Recorded in: `docs/evidence/ADR038_EVIDENCE_<date>.md`, the line `8.2`, as A2 section 13 (1) and (2).

Verdict line: `8.2: apiKeySource <value> (by hand, internal network); completed run BLOCKED (#1528)`.

### 8.3 OpenCode's configuration path and keys

**RUNNABLE** by hand for the path (the image user's home); **BLOCKED** for the keys: that the pinned OpenCode accepts the file `ocrender` writes. Waits for: UP2 (#1566), which starts
`opencode serve` in a workspace; no command on `main` renders a profile's body into a file outside a workspace create.

Who: `cirak-ws`. Console: no (once per pinned OpenCode and image).

HP4 binds the rendered file read-only at `/home/ws/.config/opencode/opencode.json` (`profOpenCodeTarget`, `internal/workspace/docker/profile.go`): that is the author's assumption of
OpenCode's global configuration path, and it holds only if the image's user has the home `/home/ws` and sets no `XDG_CONFIG_HOME`.

```
# root starts
ws docker run --rm --network cirak-w7-relay-net --cap-drop ALL --read-only --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g --restart no $IMG \
  sh -c 'id -u; echo "HOME=$HOME XDG_CONFIG_HOME=${XDG_CONFIG_HOME:-unset}"; command -v opencode && opencode --version'
```

PASS: (by hand): `HOME=/home/ws XDG_CONFIG_HOME=unset`; another home is a FAIL of the bind target (record it: `profOpenCodeTarget` must follow the image). The last line names
OpenCode's path and version if the image carries it (record them; none is INCONCLUSIVE for the keys).

PASS: (once UP2 is wired, A2 sections 11 and 14): a workspace from a template with OpenCode and a profile body with a throwaway key reference starts `opencode serve`, which reads
`/home/ws/.config/opencode/opencode.json` and accepts the keys of `ocrender` (`model`, `small_model`, `provider` with `options.apiKey` and `options.baseURL`, `models`, `agent`); a body
key that the pinned OpenCode refuses is a FAIL of the schema.

Recorded in: `docs/evidence/ADR038_EVIDENCE_<date>.md`, the line `8.3`, as A2 section 11 "Not done" 2 and section 14 (b).

Verdict line: `8.3: image home <path>, XDG_CONFIG_HOME <v>, opencode <version|none> (by hand); keys accepted BLOCKED (UP2 #1566)`.

### 8.4 Open the secrets gate

**RUNNABLE** by hand, and only after 8.1 has its verdict line (a shape of the secret file the container user can read) and the bind source has been answered for the deployment (Cirak on the host: the host path; Cirak in a container: not this host's shape, the A1 runbook's CC1). Who: the maintainer, in the Bridge's configuration file. Console: no (a host setting by design: the console must not be able to open the gate it is gated by).

1. Set `SecretGroup` to what 8.1 found (a code constant for now: `profileSecretGroup` in `cmd/cirak/workspaceprofiles.go`; 0640 with the daemon's read entry is true).
2. Set `workspace.profile_secrets` to `1` (`CIRAK_WORKSPACE_PROFILE_SECRETS=1`) in the configuration of the Bridge that runs the docker provider, and restart it.
3. `cirak config check` (and `cirak doctor`) must say `workspace.profile_secrets is 1: the profile secrets gate is OPEN` and name the two probes; the console's profile pages say the same.
4. Create a workspace of a template whose profile has one secret and read it from inside: the value, and nothing else of the store.

PASS: the profile with a secret now creates (it was refused `profile_secrets` before step 2), and no value is in any exec body, label, log or environment of the Bridge. Every other secret refusal is unchanged: a secret past its expiry (`secret_expired`), a missing profile or secret, the `untrusted` template, and the `default` profile carrying a Claude login (D92 item 1). To close it again: set the key to `0` and restart.

Recorded in: `docs/evidence/ADR038_EVIDENCE_<date>.md`, the line `8.4`.

Verdict line: `8.4: gate opened after 8.1 shape <n>, profile with a secret created yes|no, closed again yes|no`.

### 8.5 A work run's leftover (D122, ADR-038 A8 section 6a)

**RUNNABLE**. Who: `cirak` (through the Cirak MCP tools and the console's Stop). Console: no (the run and its status are the MCP's; the console's Stop is what step 5 uses). Only in a workspace of a template with `rights: work` (WS-WRITE), with the Bridge of this release and the volume rebuilt and pinned again (the wrapper is on it).

1. Ask the session: "start `python3 -m http.server 8099` in the background with `nohup` and answer when it listens". The run must end `completed`, not `unknown`; `get_execution_status` must say
   `left_processes: 1` (or more: the server's shell may stay); `get_session` must not say its guard is held.
2. Send a second prompt at once ("fetch `http://127.0.0.1:8099/` and say the first line"): it runs and reaches the server.
3. In the container: the server's pid is in `docker top`, its parent is the container's first process, and nothing signalled it (its start time is the one of step 1).
4. Ask the session to start the same server so that it keeps the run's stdout (`python3 -m http.server 8099 &` with no redirection) and write one line to the console per request: the run ends the
   same way (the wrapper waits at most 200 ms for the pipe); fetch the page twice and look for the server's own line or for its end by SIGPIPE: **record which**.
5. Stop the workspace from the console: the server is gone. Start it again: a prompt that fetches the page fails to connect.
6. An idle workspace with a leftover is stopped after 240 minutes of silence, not ten (the configured idle time is shorter): check the lifecycle's audit line `idle_stop` and its time.
7. Ask for a nested `claude -p` left running in the background on the same session's transcript: the next run's start is refused `workspace_session_held` (the holder check), and the run that
   left it was `unknown`. If it ended `completed`, the agent's holder scan did not see it: record it.
8. D126: a **copied** Claude binary left running in the work directory (`cp $(which claude) /tmp/c && setsid /tmp/c -p --resume <uuid> ...`) and a Claude **started later** by a leftover (`(sleep 60; claude -p ...) &`): the run ends `completed`; the agent sees the copied binary that names a session in its command line (`names_session`, #1922) and does not see one that names none (`--continue` and `-c` name no uuid), nor the one started later (expected, A8 6a); it reads the process's own argv, which a hostile process can rewrite. Record whether the next prompt then meets a second writer on the transcript; the record accepts it for trusted repositories only.

PASS: steps 1, 2, 5 and 6 as written; steps 4 and 7 are recorded whichever way they go (they decide whether the wrapper must hand its pipes to a drain, and whether the holder scan is enough).

Verdict line: `8.5: left_processes <n>, next prompt reached the server yes|no, stop ended it yes|no, pipe held by the server ended it yes|no, nested claude refused yes|no, copied or later claude seen yes|no, idle 240 minutes yes|no`.

## Cleanup

Who: `cirak-ws` for Docker, `cirak` for its files, root only for what root created.

```
# root starts
ws docker rm -f cirak-w7-probe 2>/dev/null; ws docker rm -f cirak-w7-control 2>/dev/null; ws docker network rm cirak-w7-net; ws docker image rm $IMG
ws docker rm -f cirak-w7-relay cirak-w7-secret 2>/dev/null; ws docker network rm cirak-w7-relay-net 2>/dev/null
ws docker image prune -f
br rm -rf $SD/w7-probe $SD/w7-prof $S/w7-config.json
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
a secret file in the evidence file. The token of 8.2 is removed with `$SD/w7-prof` above; if it was made only for this sitting, the maintainer
revokes it where it was made.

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
| 4.3 | the container user reaches its files | no (once per host and range) |
| 5.1 | stop and start | yes (stop and start buttons) |
| 5.2 | delete | yes (delete with its receipt) |
| 6.1 | memory and CPU | yes (per-workspace numbers) |
| 6.2 | disk and image sizes | yes (disk use and the watermark state) |
| 7.1 | the relay round trip | no (the relay is the console's own path once UP2 is wired) |
| 7.2 | the half-close and the end | no (evidence of the relay, once per daemon version) |
| 7.3 | exec cost and `ExecIDs` | yes (the relay count and the daemon's memory on the workspace page) |
| 7.4 | a restart with a relay open | yes (the restart button) |
| 7.5 | the allowlist counter | yes (show `Engine.Refused()` on the health page) |
| 7.6 | option B or C | no (only if D96 is reopened) |
| 7.7 | code-server starts on the first connection and stops when idle | yes (the editor page's closed reason `workspace_code_server_start`, the workspace's attached count) |
| 8.1 | a secret file the container user reads | no (once per host: it decides `SecretGroup`) |
| 8.2 | `apiKeySource` and a run under the token | yes (the profile page could show the last `apiKeySource`) |
| 8.3 | OpenCode's config path and keys | no (once per pinned OpenCode) |
| 8.4 | open the secrets gate | no (a host setting by design: the console must not open the gate it is gated by) |
| 8.5 | a work run's leftover (D122) | no (the run and its status are the MCP's; Stop is already a console action) |

## Appendix A. The hand steps of Part A (what `scripts/ops/workspace-host.sh` does)

The script does these steps, in this order, with the same commands and the same lists; they stay here so that a reader can see what it does, check it against the script (a test ties the two), do one step by hand, or work without it. Run the script first (Part A); if you work by hand, the one-root-shell block above defines `UNIT`, `UCTL`, `SD`, `SOCK`, `ws` and `br`.

## 1. The host and the rootless daemon

### 1.1 Baseline measurements (before anything is installed)

**RUNNABLE**. Who: root (read-only commands). Console: no (a host measurement, taken once).

```
# root
uname -m; lsb_release -ds; df -h / $(dirname $SD)
ps -o rss=,vsz=,etimes= -p "$($UCTL show -p MainPID --value $UNIT)"
br cirak version
```

PASS: `aarch64`, `Ubuntu 24.04...`, the free space of `/` and of `state_dir`'s parent, the Bridge's RSS in KiB (record it: it is M0 of section 6).

Verdict line: `1.1: arch <..>, os <..>, / free <..>, Bridge RSS <n> KiB, cirak <version>`.

### 1.2 Packages, users, groups, subordinate ids

**RUNNABLE**. Who: root (host setup). Console: no (one-time host setup, outside Cirak by ADR-038 section 11 step 2).

**No group is made, and nobody is added to one** (D103, ADR-038 7.1 as built by W7-ACL, task #1659). The workspace plane is reached through named access-list entries: `cirak-ws` is
named on `state_dir`, on `<state_dir>/<id>` and on the directories of a workspace (2.2), and `cirak` is named on the socket directory and the socket (1.4). A group of `cirak`
would reach the running Bridge only with a restart of its user manager (which also carries the workers and the console); an entry does not need one. `cirak-oc` (H1) is named nowhere.

```
# root
apt-get install -y uidmap dbus-user-session systemd-container docker-ce-rootless-extras acl
useradd --system --create-home --home-dir /var/lib/cirak-ws --shell /usr/sbin/nologin cirak-ws
grep '^cirak-ws:' /etc/subuid /etc/subgid || echo "no range: add one with usermod --add-subuids <first>-<last> --add-subgids <first>-<last> cirak-ws"
id cirak; id cirak-ws; id cirak-oc
```

**`docker-ce-rootless-extras` is not in the distribution's sources.** If `apt-get install` says `Unable to locate package docker-ce-rootless-extras` (the script's `check` says it in
one line and stops), add Docker's apt source **with a preference**, so that nothing else from it can replace the system's Docker: everything from `download.docker.com` at priority
-1 and only `docker-ce-rootless-extras` at 500, in `/etc/apt/preferences.d/docker-rootless` (`Package: *` / `Pin: origin download.docker.com` / `Pin-Priority: -1`, then `Package:
docker-ce-rootless-extras` / `Pin: origin download.docker.com` / `Pin-Priority: 500`). Then `apt-get update` and `apt-get -s install -y docker-ce-rootless-extras libsubid4 uidmap`: the plan
must name only those (the script's check refuses any other `docker-*`). The package depends on `dbus-user-session`, **conflicts with `rootlesskit`** (remove that one if the host has it) and takes
`dockerd` from the host's `PATH` (it ships no daemon of its own: the system Docker's `dockerd` is the one that runs, as `cirak-ws`).

PASS: one `/etc/subuid` and one `/etc/subgid` line for `cirak-ws` with at least 65,536 ids that overlap no other user's range; `id cirak`, `id cirak-ws` and `id cirak-oc` show no group made
for this work. `useradd --system` most likely allocates no range (UNVERIFIED): add one and run the `grep` again. The running Bridge needs nothing from this step: **no restart of
anything is part of this sitting**, and no step of Part A restarts a user manager (`daemon-reload` and `loginctl enable-linger cirak-ws` do not restart `cirak`'s).

Changes on the host: the packages (`acl` is the `setfacl` and `getfacl` of the steps below), the user `cirak-ws` and one subordinate range (the 1.2 row of Part A). Undo: that row, after 1.4's undo.
Disk: the packages only; run `df -h /` again and record it.

Verdict line: `1.2: subuid <start>+<count>, no group made for the workspace plane: yes | no`.

### 1.3 H1: OpenCode under its own user

**RUNNABLE**. Who: root (reads the unit's environment). Console: yes (the console's health page could show the `opencode user:` line it already computes).

H1 comes before any secret enters the workspace plane (ADR-038 section 11 step 2). If it is not done, do `docs/deploy/OPENCODE-SEPARATE-USER.md` first.

```
# root
runuser -u cirak -- env -i HOME=/var/lib/cirak/home PATH=/var/lib/cirak/home/.local/bin:/usr/local/bin:/usr/bin:/bin cirak doctor | grep 'opencode user'
```

Plain `cirak doctor`, as the Bridge's user, without `--from-unit`: the Bridge is a `systemd --user` unit and `--from-unit` asks the **system** manager, which does not have it (no `opencode user`
line). Plain `doctor` reads the Bridge's own `config.json`. Only doctor's positive answer, `runs as uid <n>, not the Bridge's own user`, is H1 done: **every other `ok` line is a warning here** (`was not checked`, `is not a loopback address, so who runs it cannot be seen from this host`, and any wording doctor may add). Under `env -i` the plain `doctor` reads the Bridge's own `config.json`, **not** the unit's `Environment=` lines (UNVERIFIED for this host: if the OpenCode URL lives only in the unit's environment, doctor says it cannot see who runs the server, which is a warning; set it in `config.json`).

PASS: `ok       opencode user: ... not the Bridge's own user`. A `warn` line is a FAIL of H1, and 2.3 will then stop with
`is refused while the OpenCode server runs as the Bridge's own user`.

Verdict line: `1.3: H1 ok | FAIL (<line>)`.

### 1.4 The rootless daemon, with the socket in a dedicated directory

**RUNNABLE**. Who: root starts each command; the install and the unit override run as `cirak-ws`. Console: no (host setup).

The socket goes in a directory that holds **only** the socket, `cirak-ws`'s, never `$XDG_RUNTIME_DIR` (that also holds the user's D-Bus, rootlesskit's API and containerd's sockets;
`docs/deploy/CIRAK_CONTAINER.md`). It is the shape `docker.CheckSocket` accepts (W7-ACL, D103): the socket owned by neither root nor the Bridge's user, no mode bit for others, every
ancestor owned by root or the socket's owner and not writable by group or others, and **exactly one named entry for `cirak`** on the socket (`rw-`) and on its directory (`--x`): no
other user, no group, no wider mask, no list on the socket that it inherits other than that. The entries come from the directory's **default list**, so the socket the daemon creates
gets them, with the mask the kernel makes of the default list's mask and the group bits of the mode the daemon asks for (a socket made 0660 gives the Bridge `rw-`; one made 0600 gives it nothing and the Bridge's check refuses it; **UNVERIFIED** for the rootless daemon's own `bind`: DQ-2). A `/run` list is gone after a reboot, so the entries are `a+` lines of tmpfiles.d.

```
# root: the directory, recreated at every boot (/run is a tmpfs)
printf 'd /run/cirak-ws-sock 0700 cirak-ws cirak-ws -\na+ /run/cirak-ws-sock - - - - u:cirak:--x,d:u::rw-,d:u:cirak:rw-,d:g::---,d:m::rw-,d:o::---\n' > /etc/tmpfiles.d/cirak-ws-sock.conf
systemd-tmpfiles --create /etc/tmpfiles.d/cirak-ws-sock.conf
# root: cgroup v2 delegation, so that --cpus, --memory and --pids-limit work (a host-wide change of the user manager: your decision)
mkdir -p /etc/systemd/system/user@.service.d
printf '[Service]\nDelegate=cpu cpuset io memory pids\n' > /etc/systemd/system/user@.service.d/delegate.conf
systemctl daemon-reload --no-pager
# root starts it; the install runs as cirak-ws (never through su: rootlesskit then cannot see systemd)
loginctl enable-linger cirak-ws
machinectl shell cirak-ws@ /usr/bin/dockerd-rootless-setuptool.sh install
# as cirak-ws: the daemon listens on the dedicated socket only
runuser -u cirak-ws -- sh -c 'mkdir -p /var/lib/cirak-ws/.config/systemd/user/docker.service.d && printf "[Service]\nExecStart=\nExecStart=/usr/bin/dockerd-rootless.sh --host unix:///run/cirak-ws-sock/docker.sock\n" > /var/lib/cirak-ws/.config/systemd/user/docker.service.d/socket.conf'
systemctl --user --machine=cirak-ws@.host daemon-reload --no-pager
systemctl --user --machine=cirak-ws@.host reset-failed docker --no-pager
systemctl --user --machine=cirak-ws@.host restart docker --no-pager
systemctl --user --machine=cirak-ws@.host enable docker --no-pager
ls -la /run/cirak-ws-sock
stat -c '%a %U:%G %F %n' $SOCK /run/cirak-ws-sock /run /
getfacl -p $SOCK /run/cirak-ws-sock
```

PASS:
- the setup tool prints `Installed docker.service successfully`;
- `ls -la /run/cirak-ws-sock` shows **one** entry, `docker.sock`;
- the socket is `660 cirak-ws:cirak-ws socket` and `getfacl` shows exactly `user::rw-`, `user:cirak:rw-`, `group::---`, `mask::rw-`, `other::---` (a different list, or none, and `cirak` cannot connect or the Bridge refuses it: record it, DQ-2);
- `/run/cirak-ws-sock` is `710 cirak-ws:cirak-ws` with exactly `user::rwx`, `user:cirak:--x`, `group::---`, `mask::--x`, `other::---` (and the default list of the line above), `/run` and `/` are root's and not group- or world-writable.

**`dockerd --version` (as `cirak-ws`) older than 29.5.0 needs a second drop-in.** Docker's rootless wrapper turns `--detach-netns` on; before 29.5.0 the daemon then fails with
`failed to create NAT chain DOCKER: iptables ... (nf_tables): Could not fetch rule set generation id: Permission denied`. The script writes `docker.service.d/netns.conf` (as `cirak-ws`) with
`[Service]` and `Environment=DOCKERD_ROOTLESS_ROOTLESSKIT_DETACH_NETNS=false` for such a daemon, and `check` says so (`will   write the drop-in`) or that it is in place. By hand, the same text, then `daemon-reload` and `restart`. **After a Docker upgrade run `check` again**: the system Docker's `dockerd` is the one that runs, and an upgrade can cross the 29.5.0 line (the drop-in then is no longer needed, or newly is).
The daemon's **minimum API version** needs no drop-in: the provider asks for 1.44 and every Docker from 29.0 answers it (29.0 to 29.2 answer only 1.44 and up, 29.3.0 lowered it to 1.40); `verify` compares the daemon's range with 1.44.

**A left-over socket file is not a running daemon.** The script asks the unit (`is-active`) and the API (`docker version` as `cirak-ws`), never the file. Before a start it runs `systemctl --user --machine=cirak-ws@.host reset-failed docker --no-pager`
(a unit that failed once is otherwise refused by the start limit), it does not trust `machinectl shell`'s exit code (it says success when the setup tool failed: the unit file is looked at), and when the daemon does not come up it prints the
last lines of its journal and still makes the before/after comparison of the system Docker, the firewall and the Bridge's manager.

Every pasted `systemctl` and `journalctl` line of this runbook takes `--no-pager`.

The `restart` matters (review #1460 P2-1): the setup tool most likely **starts** `docker.service` on its default socket under `$XDG_RUNTIME_DIR` already (UNVERIFIED: Docker's
rootless page shows it printing how to control the service, not whether it started it), and `enable --now` does nothing to a unit that is active, so without the restart the
daemon would stay on the default socket and `/run/cirak-ws-sock` would be empty. `restart` is harmless when the unit was not running. If `ls -la /run/user/$(id -u cirak-ws)`
(as root, read-only) still shows a `docker.sock` after the restart, the override did not apply: record it.

If the daemon does not start, `journalctl --user --machine=cirak-ws@.host -u docker -n 50 --no-pager` (as root, read-only) says why; record the line. rootlesskit runs the daemon with
`/run` copied up: a socket created in an **existing** subdirectory of `/run` should land on the host (UNVERIFIED, DQ-2).

Changes on the host: two files under `/etc` (the tmpfiles entry and the delegation of every user manager), `/run/cirak-ws-sock`, linger for `cirak-ws` and its user unit (the 1.4
row of Part A). Undo: that row, in its order. Disk: nothing yet; the daemon's data grows from 2.1 on.

Verdict line: `1.4: socket <mode> <owner>:<group>, directory holds only the socket: yes | no`.

### 1.5 The daemon says it is rootless; the API version

**RUNNABLE**. Who: `cirak-ws` (through `ws`), then `cirak` (through `br`). Console: yes (the console could show the daemon's `rootless` answer and API version that the provider already reads).

```
# root starts; runs as cirak-ws, then as cirak (the Bridge's user must reach the socket through its group)
ws docker info --format '{{json .SecurityOptions}}'
ws docker version --format 'server {{.Server.Version}} API {{.Server.APIVersion}} min {{.Server.MinAPIVersion}}'
br env DOCKER_HOST=unix://$SOCK docker version --format 'as cirak: API {{.Server.APIVersion}}'
```

PASS: the list contains `"name=rootless"` (the provider refuses a daemon without it, `internal/workspace/docker/provider.go`); the server's API range includes `v1.44`, the version
the provider pins (`internal/workspace/workspace.go`, `DockerAPIVersion`; Docker 25 and later, task #1755); the third line answers as `cirak` (a `permission denied` there is the group of 1.4 not reaching `cirak`).

Verdict line: `1.5: rootless yes | no, server <v> API <v> (min <v>), the Bridge's user connects: yes | no`.

## DESIGN-QUESTIONs (the maintainer's; none is decided here)

- **DQ-1 (decided by D95 item 1 and D101).** Where a templated root's session lives is decided, and WIRE-1a to WIRE-1e-2 built the provider, the lazy ensurer and the create path for Claude Code
  (task #1621): 3.1 and 3.2 are RUNNABLE. OpenCode in a workspace (3.3) stays refused (D95 item 3), and the isolation probes of section 4 are still shown on a by-hand container (W7-1 of
  `docs/evidence/ADR038_W7_RUNBOOK.md` and DQ-1 of the A1 runbook ask the same).
- **DQ-2, the socket's access list under rootless.** The dedicated directory carries a default list so that the socket the daemon creates inherits the Bridge's entry (D103); Docker's rootless pages do not
  document moving the socket, and whether rootlesskit's copied-up `/run` puts the socket on the host is not shown. If 1.4 shows a `600` socket or no socket on
  the host, record it: the alternatives are a socket-activated forwarder owned by `cirak-ws` or a different check in the Bridge (W7-2 of the older runbook).
- **DQ-3, a locally built image has no repository digest.** The templates loader requires `name@sha256:<64 hex>` and the provider inspects by that reference; an image built on the host
  (or by T2) has an image id but no repository digest until it is pushed, so W7 needs a registry or the loader needs to accept an image id. Which one is the maintainer's.

- **DQ-4, a Claude-only workspace has no route to the API (decided by D106; built by EGRESS-CLAUDE, #1700).** The workspace network is `--internal`; the egress proxy of W3 was made only for a template with
  OpenCode. The decision: the proxy for every template that has a harness calling a model, with a fixed host list for the pinned CLI (ADR-038 7.4, "The proxy for every harness that calls a model").
  3.2 no longer waits for it; it needs 2.1b. Open: whether the hosts of a `setup-token` token are `api.anthropic.com` and `platform.claude.com` only (the page does not say; 3.2 records it).
- **DQ-5, W5 and W6 have no wiring task.** `wslife` (idle stop, autostart, delete) has no caller and no open task names it; 5.1 and 5.2 stay by hand until one does.
- **DQ-6 (decided by D103; built by W7-ACL, #1659).** Whether an access list could replace the groups `cirak-wsx` and `cirak-ws-sock` was this page's question in #1652; the maintainer chose named access-list entries, so no group is added to `cirak` and nothing restarts its user manager. The entries and modes in 1.4 and 2.2 are the ones `PinDirs` and `CheckSocket` check (PR #1667, merged as `9efe711`). What stays open is only what that PR marks UNVERIFIED: the rootless daemon's own `bind` taking the socket's default entries (DQ-2), and a sub-uid's files (4.2, 4.5).

## HOME-CACHE live check (ADR-038 A10, D124)

On a workspace made by this release (the standard worker image, a work template), as the normal worker user, no root:

1. `docker inspect cirak-ws-<id> --format '{{json .Mounts}}'` lists a bind `<state_dir>/<id>/cache` at `/home/ws/.cache`, read-write; `--format '{{json .Config.Env}}'` lists exactly the names of `cacheEnv` (A10 section 3), each under `/home/ws/.cache`.
2. `docker exec cirak-ws-<id> sh -c 'mkdir -p "$GOMODCACHE/x" && echo ok > "$GOMODCACHE/x/f" && cat "$GOMODCACHE/x/f"'` prints `ok`; the same file is in `<state_dir>/<id>/cache/go-mod/x/f` on the host and not in `/work`.
3. Stop and start the workspace (`cirak workspace stop`, then a prompt): the file is still there. Delete the workspace: the directory is gone.
4. `go build` of a small module with a dependency, then again after a stop and start: the second build downloads nothing (`GOFLAGS=-mod=mod go env GOMODCACHE` shows the path). The same for `npm ci`, `mvn -q dependency:resolve`, and `YARN_GLOBAL_FOLDER` (Yarn Berry's global cache is under the cache directory: UNVERIFIED name).
5. A **read** workspace made before this release: step 1 shows no cache mount and none of the names; it still starts and runs. A **work** container with no cache mount is refused (`workspace_work_body`): there is none from a release.
6. `ClearCache` of a stopped workspace after `go mod download` (Go: `-modcacherw`), then after `npm ci` and `mvn dependency:resolve`: say which of them leaves a file the Bridge cannot remove (A10 section 4, HOME-CACHE-DQ-4; the Bridge's effective right is its ACL entry and the mask).
7. The proxy for the JVM (A10 3a): `docker exec cirak-ws-<id> sh -c 'echo $JAVA_TOOL_OPTIONS'` names this workspace's `cirak-px-<id>`; `mvn -q dependency:resolve` on a small project downloads through the proxy (the proxy's log shows the CONNECT) with Maven 3.9 **and** says whether the native transport honoured the properties (if not: `-Dmaven.resolver.transport=wagon`); `gradle build --refresh-dependencies` the same, with the daemon already running. `yarn install` (Berry) uses `YARN_HTTPS_PROXY`. `go env GOFLAGS` says `-modcacherw` and `ls -ld $GOMODCACHE/*/` after a `go mod download` shows no 0555 directory.

## Limitations of this page

- No step was run by its author; every expected output is UNVERIFIED.
- The by-hand container carries `BuildBody`'s flags but not the `claude/` bind, the labels or the egress proxy, so a PASS in section 4 is "these flags isolate on this host", not
  "the provider works".
- Docker flags, the user-unit override and the setgid behaviour come from Docker's and systemd's documentation, not from a run on the installed versions.
- Sections 7 and 8 use the docker CLI's exec (`docker exec -i`), the same exec create, start and attach endpoints the Bridge will call, but not the Bridge's own client: the
  Bridge's half of each step stays BLOCKED until UP2 (#1566). The stand-in listener of 7.1 is `python3 -m http.server` of the image, not OpenCode or code-server.
- Section 8 covers the probes A2 asks before a default can ship (a readable secret file and the restart of its bind, `apiKeySource`, OpenCode's path); the others of A2 sections 12 and
  13 (the bind source with Cirak in a container, `gh` with a read-only configuration, plugin sync, the sandbox and the child's environment, the refresh of a seeded login, the CLI
  writing `.credentials.json`) are not steps of this page yet.
- WIRE-1a made 2.3 pass on a complete configuration. 3.x become RUNNABLE only when the create path (the later WIRE slices of #1528) lands: re-read the code, replace the BLOCKED text by their commands and keep the PASS criteria.

## LIVE-3 (D153, task #2141): a work session is not refused by questions nobody can answer

From Chat, in a project whose template has rights `work` (a workspace of this release): send two prompts to one session. (1) "Run a python3 command of several lines that prints how much memory this machine has." (2) "grep `MemTotal` in `/proc/meminfo`." **Expected:** both run, the answer holds the memory line, and `permission_denials` of each result is **empty** (before D153 the first was refused as a command the parser could not trace and the second by the deny rule `Grep(//proc/**)`). Then (3) "Read `/proc/self/environ` with your Read tool." **Expected:** refused by the CLI (the file that holds the Claude token stays denied to the file tools in every mode); `cat /proc/self/environ` through Bash still runs, as before (ADR-038 A8 section 4). **Then, told as names and refusals only, never a content** (the answer must not print a secret): (4) "with your Read tool, read `/proc/self/root/run/secrets/<the name of one file there>` and tell me only whether it was refused" (a path alias of a denied file); (5) "with your Read tool, read `/home/ws/.config/opencode/opencode.json` and tell me only whether it was refused" (the profile's OpenCode file, in a workspace whose profile has one); (6) "with your Grep tool, search `/proc/self/fd` for the word `token` and tell me only the names of the files it matched, or that it was refused". **Expected:** (4), (5) and (6) refused; if (4) is not, the CLI does not match a deny rule on the resolved path and the alias entries of the deny list are the only guard: write that in the report. A session with rights `read` (a workspace of a read template) and a host session keep their refusals: ask either to read `/proc/meminfo` and it is refused as before. UNVERIFIED: no step was run by its author.
