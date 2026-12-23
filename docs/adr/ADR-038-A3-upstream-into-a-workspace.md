# ADR-038 Amendment A3: the Upstream into a workspace (how the Bridge reaches OpenCode and code-server in a container)

Date: 2026-12-22. Status: **ACCEPTED (D96, 2026-12-22)**: option A, the exec-attach relay, no port published; the three DESIGN-QUESTIONs of section 6 are answered there. The slice UP1 is built (section 9, task #1530); UP2 and UP3 are not. This amendment answers, as a proposal, the open question that ADR-038 W3 (DESIGN-QUESTION 1) and A1 CS1 (DESIGN-QUESTION 1) left: how bytes get from the Bridge to a
port inside a workspace's container on a rootless daemon. As written (task #1509) it wrote no code, changed no default and changed no D-item; the maintainer accepted it as D96.

**Why now.** Two surfaces wait for it: OpenCode runs in a workspace (W3: `OpenCode` answers `provider_not_built` without an `Upstream`) and "Open in VS Code" (CS1: `CodeServer` answers
`provider_not_built` without one). Both providers already open a Bridge-owned Unix socket per workspace; what is missing is the other half of the pipe.

**Evidence base.** Facts about Cirak are read from the code of `main` `f9e832b` (2026-12-22), cited by file. Nothing was run against a Docker daemon, a container, a live Bridge, OpenCode or
code-server. Every claim about the daemon, the kernel or the two servers that no code in the repository shows is marked **UNVERIFIED**, and each has a step in section 5.

## 1. What exists

- **The seam.** `OpenCodeConfig.Upstream` and `CodeServerConfig.Upstream` are `func(ctx, id) (net.Conn, error)` (`internal/workspace/docker/codeserver.go:30`, `internal/workspace/docker/provider.go`).
  Nil means `provider_not_built` and no forwarder opens.
- **The forwarder** (`internal/workspace/docker/forwarder_linux.go`): a Bridge-owned 0600 socket in the workspace's 0700 directory, every connection checked with `SO_PEERCRED` (the Bridge's uid
  only), at most 64 at once, one `Upstream` dial per accepted connection, and when either side ends both are closed (`serve`, line 137: **no half-close**).
- **The targets.** OpenCode runs as `opencode serve --hostname 0.0.0.0 --port 4096` (`internal/workspace/docker/opencode.go:131`; the flags are UNVERIFIED, ADR-038 W3 DESIGN-QUESTION 3); code-server
  binds `127.0.0.1:8080` inside the container (`CodeServerCommand`, `internal/workspace/docker/codeserver.go`).
- **No port, ever.** `CheckNoPorts` (`internal/workspace/docker/opencode.go:85`) refuses any create body with a port binding, loopback included (ADR-038 7.4: a published loopback port is reachable by
  every local uid). The workspace network is internal and the Bridge joins no container network. On a rootless daemon a container's address is not reachable from the host (ADR-038 7.4 quotes Docker's
  rootless page; not re-checked here).
- **The consumers differ.** The OpenCode client clones the default transport (`internal/adapters/opencode/client.go:237`, keep-alive on). The code gate sets `DisableKeepAlives` (true)
  (`internal/console/codegate.go:96`: nothing idle is kept for a workspace that may stop), so **every HTTP request is a new forwarded connection, so a new `Upstream` dial**.
- **Exec is already an allowed call.** `internal/workspace/docker/engine.go` allows exactly three exec calls for a workspace's own harness container: `reExecNew` (`POST /containers/cirak-ws-{id}/exec`),
  `reExecStart` and `reExecJSON`. `ExecBody` has no field for a user or a privilege (its `Tty` is never set), so an exec runs as the container's own user. `StartExec` upgrades the connection to a raw
  stream whose output is multiplexed in 8-byte-header frames (`demux`, `internal/workspace/docker/claude.go`, frames up to 1 MiB). Three users of it exist: the Claude spawner
  (`internal/workspace/docker/claude.go:101`), the sandbox probe, and the agent's holder question (`internal/workspace/docker/agent.go`).
- **This supersedes the older remark.** ADR-038 W3 (DESIGN-QUESTION 1) and A1 CS1 (DESIGN-QUESTION 1) say that an exec-attach stream needs "an allowlist change". That was written before the exec calls existed in the allowlist: W4 added the three (and AG1 uses them), so A3 supersedes the older remark and option A needs none.
- **The wrapper is in every apps workspace.** `cirak-ws-run` (`cmd/cirak-ws-run/main.go`, `internal/workspace/wsrun/run.go`) comes from the pinned read-only volume mounted at `/opt/cirak` for any
  template that enables an app, and its `version` is run at start (`internal/workspace/docker/apps.go:202`). A template with **no** app has no volume and no wrapper.
- **Exec counts as a human.** `Attached` (`internal/workspace/docker/attached.go`) counts the exec instances of the container that the runner did not start and that still run as an attached human; an
  instance it cannot inspect counts too; more than `maxExecInspects` (64) foreign instance ids are not inspected and all counted. The agent's holder question keeps its exec in the runner's own set (`ownAdd`, `ownDrop`) only while it runs.
- **What is mounted.** `BuildBody` mounts `work`, `claude` (and its read-only `settings.json`), the OpenCode password file and the apps volume (`internal/workspace/docker/body.go:67`). The directory
  `opencode/` is made by `PinDirs` (`internal/workspace/docker/dirs.go:15`, mode 2770, group `cirak-wsx`) but is **not mounted** today.

## 2. The three options

All three sit behind the `Upstream` seam: the forwarder, the gate and the routing do not change. The comparison is on the six criteria the task names.

### A. An exec-attach relay (a subcommand of the wrapper)

`Upstream` creates an exec in the workspace's container whose command is fixed to `cirak-ws-run relay <port>` (the port from the closed list 4096 and 8080, never from a caller), starts it, and wraps the
upgraded stream as a `net.Conn` (stdout frames de-multiplexed, writes sent raw). The relay, in the container, dials that port on the container's own network and copies both ways, bounded.

### B. The workspace agent dials back (AG1)

A long-lived `cirak-ws-agent` in the container dials a Bridge endpoint and carries the streams (ADR-038 A1 1.3 plans this for Kubernetes: one authenticated, TLS-pinned connection to the Cirak Service,
bound to a workspace id by a per-workspace credential). On Docker the only endpoint a container can reach is a Bridge-owned Unix socket in a bind-mounted directory, because the workspace network is
internal and a published port is refused.

### C. A per-workspace Unix socket on a bind mount

The server in the container listens on a socket file in a directory bind-mounted from `<state_dir>/<id>/`; the Bridge dials that path. code-server has a socket option and OpenCode is only known to take
`--hostname` and `--port` (both UNVERIFIED), so OpenCode would need a small in-container bridge from the socket to its port, which is a long-lived process like B's.

| Criterion | A. Exec-attach relay | B. Agent dials back | C. Unix socket on a bind mount |
|---|---|---|---|
| The engine allowlist | **No change.** The three exec calls exist (`reExecNew`, `reExecStart`, `reExecJSON`). The wrapper gains one closed-argv subcommand; `Engine.Refused()` stays 0. | **No engine change** (create is allowed), but the create body gains a read-write bind mount of a directory that holds the Bridge's socket, and a long-lived process must be started (by an exec, so A's channel is needed anyway). | **No engine change**, but the create body gains a read-write bind mount of the socket directory (the `opencode/` directory exists and is not mounted today). |
| Who can reach it | **Only the Bridge**, through the Engine socket: the relay is an exec of the Bridge's own, with no listening socket in the container for the workspace's code to connect to. | **Any process of the container** that can open the socket, and the group `cirak-wsx`. Every byte is hostile, so a per-connection credential (like the OpenCode password file) and one socket per workspace are needed. | **Any process of the container** that can write the directory: it can replace the socket with its own listener, or plant a symlink so that the Bridge's `connect` follows it to another workspace's forwarder socket (which accepts the Bridge's uid): the Bridge must connect through an opened directory descriptor, never a path. |
| Reachability from a container-user sub-uid | **No file permission is involved**: the exec runs as the container's own user in the container's network namespace and dials its own `127.0.0.1` port (the relay dials that one address only; a server bound to `0.0.0.0` is reachable there too). UNVERIFIED on a live daemon (W7 step 1). | The container user is a sub-uid whose supplementary groups are not the host group `cirak-wsx` (UNVERIFIED, follows from user namespaces), so a socket the Bridge makes is "other" to it and would need mode 0666, open to every host uid; the 2770 group scheme of ADR-038 7.1 does not apply. | The socket is made by the sub-uid, so the Bridge reaches it only through the group (setgid directory) and a group-writable socket mode (server option or umask, UNVERIFIED for both servers). |
| Behaviour at restart | The container's stop ends its execs, so a live connection ends; the forwarder stays open and the next connection creates a fresh exec; a stopped container makes the exec refuse and the connection closes. No state to repair. | The agent dies with the container and must be started again by the Bridge at every start; a reconnect and a liveness rule are needed; a stale connection must not be reused. | The socket file stays in the directory after a stop (the Bridge may remove it, the directory is its group's); a start must replace it; a dial to a stale one fails fast. |
| Idle cost | **None** while nobody is connected. Per connection: an exec create, start and (at the end) inspect, and one short process. With the code gate's `DisableKeepAlives` that is **one exec per HTTP request**: UNVERIFIED how many and how fast a page load makes (W7 step 3). | One standing process and one standing connection per running workspace, idle or not. | None beyond the server itself, plus the in-container bridge for OpenCode. |
| Carries over to Kubernetes | The `Upstream` signature does; the mechanism does not: Kubernetes exec is another transport and needs `pods/exec`, which the Kubernetes Role of ADR-038 section 8 deliberately leaves out ("no `pods/exec`", and `pods/exec` from the Bridge "is not recommended"). | **Best**: it is A1's own design for the cluster (dial back to the Cirak Service, per-workspace credential); only the transport differs (TLS there, a Unix socket here). | **No**: a pod's volume is not shared with the Cirak pod. |

Findings that are not in the table:

- **A and the container's own limits.** A relay exec is a process in the workspace's cgroup, so it counts against the template's `PidsLimit` and its memory limit (`internal/workspace/docker/body.go`): 64 concurrent relays next to a busy workspace could be refused by the container's own limits, and the page's own processes could starve the relays. UNVERIFIED (W7 step 3).
- **A and `Attached`.** A relay exec is a foreign exec to `Attached` unless it is in the runner's own set, and a finished one leaves the set (`ownDrop`) and becomes a foreign id: with many relays
  `len(foreign) > maxExecInspects` would make the human count unreliable (the idle stop and the Claude start read it). Whether the daemon keeps finished exec ids in the container's `ExecIDs` is
  UNVERIFIED (W7 step 3); the existing agent question has the same shape and was never measured at volume. A needs a bounded set of relay ids that stays out of the count after they finish.
- **A and the half-close.** The forwarder closes both sides when one ends, so nothing needs a half-close from the Bridge to the relay; whether closing the Bridge's write side delivers EOF to the exec's
  stdin is UNVERIFIED and not needed by the design (W7 step 2 shows it so that nobody relies on it by mistake).
- **A and the wrapper.** The relay needs the wrapper, so the volume, so a template that names the `opencode` harness must also enable an app (any) and pin `apps.volume`: a template change for OpenCode
  workspaces (DESIGN-QUESTION 3).
- **B needs A.** B's agent is started by an exec, so B contains A's channel and adds a second one.

## 3. Recommendation

**Recommendation:** option A, the exec-attach relay, as the Docker mechanism behind the `Upstream` seam.

It is the only option that does not change the engine allowlist **and** does not change the container body **and** adds no listening endpoint to the container: only the Bridge can reach it, nothing
the workspace's code writes can redirect it, and no file permission has to line up across the sub-uid. It uses a channel that the Claude runs, the probe and the agent question already use, so the
review surface is one subcommand with a closed argv. The cost is real and named: one exec per connection, which the code gate multiplies (DESIGN-QUESTION 1). B stays the Kubernetes design (A1 1.3,
not scheduled) and shares the seam; C is not recommended (the widest in-container surface for the least gain, and no Kubernetes path).

Kubernetes is not decided here (D64: not built until the proven-need threshold): the `Upstream` signature is the one place a Kubernetes provider plugs in, by dial-back or by a direct pod dial.

## 4. Slices

New slices are named `UP` so they do not collide with W, H, K, U, TW, T, RG, VP, CS, AG, CC, KS and HP. Each is built against the **fake daemon** first (the exec of the fake runs the real wrapper in-process),
RED first, and ships only behind the W7 gate of section 5.

| Slice | Content | Acceptance | Does not ship |
|---|---|---|---|
| **UP1** | the `relay` subcommand of `cirak-ws-run`: argv `relay <port>` with the port in the closed list `{4096, 8080}`; dials only `127.0.0.1` in the container's own network namespace; copies both ways until either side ends; bounded frame and idle time | a fake-daemon test with a real child: bytes cross both ways including 1 MiB of binary; any other argv, port, host or extra argument is refused with exit 125 and nothing dialled; the relay never reads or prints the environment; a mutant that widens the port list or dials a name is killed | unchanged: nothing is selected for a workspace until UP2 |
| **UP2** | `Upstream` for OpenCode and for code-server: the fixed `ExecBody`, `StartExec`, a `net.Conn` over the de-multiplexed stream, the relay ids kept in a bounded own set that outlives the exec, closed reasons instead of `provider_not_built`, a template rule that an `opencode` or `code_server` workspace pins the volume | the allowlist table of `engine.go` is **unchanged** (a test pins the three exec patterns and a mutant adding a fourth is killed); a relay exec never counts in `Attached` while it runs, and after it finished only **within the last 512 ended relays** (the bounded set of section 10; beyond that a daemon that still lists a forgotten instance makes the workspace look busy, which is the safe side; the number of execs per page load and what the daemon lists are W7 7.3, `ExecIDs`); a stopped container answers a closed reason; `Engine.Refused()` stays 0; 64 concurrent connections and the 65th refused | UNVERIFIED: the daemon's exec behaviour (section 5); until W7 shows it, OpenCode and code-server stay `provider_not_built` in production |
| **UP3** | the measurement and the keep-alive decision: a counter of relay execs and their latency in the Bridge's log line, and (after DESIGN-QUESTION 1) a short idle keep-alive on the gate's hop to the forwarder | the numbers of W7 step 3 are in the report; if the maintainer allows keep-alive, a test shows one forwarded connection serving several requests and closing at the idle limit | the keep-alive is off until the maintainer decides |

## 5. What W7 must show live

Steps to add to `docs/runbooks/ADR-038-W7-live-check.md` (**not edited here**: that file belongs to its own change), each with throwaway content and never a real secret:

1. **The relay round trip.** In a probe workspace with the wrapper from the volume, `cirak-ws-run relay 4096` reaches `opencode serve` and `relay 8080` reaches code-server; 1 MiB of random bytes crosses both ways unchanged; the exec's `id -u` is the container user; the relay is not reachable from another workspace's container.
2. **The half-close and the end.** Closing the Bridge's side ends the relay and the exec; a server that closes first ends the Bridge's side; record whether closing only the Bridge's write side delivers EOF to the exec's stdin (the design must not need it).
3. **Cost and `ExecIDs`.** Open 200 relay connections one after the other: record the exec create, start and end latency, the daemon's memory, **whether the container's `ExecIDs` keeps the finished ids** and what `Attached` then answers; one page load of code-server through the gate with `DisableKeepAlives`: the number of execs and the time; the pids and memory used by 64 concurrent relays against the template's `PidsLimit` and memory limit (a relay refused by the container's own limits is the expected failure, and it must end as a closed connection, not a hang).
4. **Restart.** On a restart (stop, then start) of the workspace with a connection open: the Bridge sees the end, a new connection works, nothing is left to repair.
5. **The allowlist.** After steps 1 to 4, `Engine.Refused()` is 0 and no other call than the three exec calls was added.
6. **If the maintainer picks B or C instead:** a socket in a bind-mounted directory, made by the Bridge (for B) or by the container user (for C), tried from the container user and from the Bridge, with the mode and group recorded; and a planted symlink at the socket path.

## 6. DESIGN-QUESTIONs and their answers (D96, 2026-12-22)

1. **One exec per request through the console gate, or keep-alive on that hop?** *D96:* decided after the W7 step 3 measurement; **off until then** (UP3 carries the counter and, if the maintainer allows it, a short idle keep-alive).
2. **Does Kubernetes take the dial-back (A1 1.3) or a direct pod dial?** *D96:* left to KS1, which is not scheduled; this record only fixes the `Upstream` signature as the seam.
3. **Must a template that names the `opencode` harness enable an app and pin `apps.volume`?** *D96:* **yes**: the wrapper only comes from the volume (UP2 refuses a template that names the harness without it).

## 7. Facts and their sources

- **Repository facts** (main `f9e832b`): the files named in section 1 and the lines cited there; ADR-038 7.1 (the directories and the group `cirak-wsx`), 7.4 (no port, the internal network, the rootless reachability quote) and its W3 note; ADR-038 A1 1.3 (the dial-back of the Kubernetes design), CS1 and AG1;
  ADR-038 D67 Q3 (Engine exec in Docker mode, the agent later).
- **Not read and not run:** nothing was run against a Docker daemon; the claims about exec streaming, `ExecIDs`, user namespaces and the two servers' options are UNVERIFIED and each has a step in section 5. No provider or harness configuration file was read.

## 8. Consequences and limitations

- A adds one subcommand to a binary that already runs in every apps workspace and no new endpoint to the container; its price is one exec per connection and the template rule of DESIGN-QUESTION 3.
- The recommendation rests on the cost measurement of W7 step 3; if that shows the exec rate is unacceptable, B (with its credential and its supervision) is the fallback, and C only with the symlink rule of its row.
- This record does not edit the W7 runbook, the templates schema or the ADR-031 gate; the only code it describes is UP1 (section 9).

## 9. As built: UP1 (task #1530)

**What exists.** `cirak-ws-run relay <port>` (`internal/workspace/wsrun/relay.go`, dispatched from `Run`): the argv is exactly `relay` and one port, and the port is the exact decimal text `4096` or `8080` (`RelayPorts`); anything else (no port, another port, a leading zero, a sign, a space, a host, a name, a flag, an extra argument) is refused with the existing "refused command line" line and exit **125**, before anything is dialled. It dials `tcp` `127.0.0.1:<port>` only (`RelayHost`: the container's own loopback; OpenCode's `0.0.0.0` and code-server's `127.0.0.1` both answer there), never a name; when the dial fails it prints one fixed line (`relay: cannot reach the port`, nothing of the error or the address) and exits **1**. Then it copies stdin to the connection and the connection to stdout until either side ends, in reads of at most `RelayChunk` (32 KiB, far under the 1 MiB frame the engine accepts), closes both, and exits **0**. It also ends, closing the connection, when nothing crossed either way for the idle time (`DefaultRelayIdle`, 5 minutes: a first value for W7 step 3 to measure, not a decision). It reads no file and never reads or prints the environment; stdout carries only relayed bytes, stderr only the two fixed lines. `Options.Dial` and `Options.RelayIdle` are the seams of the tests; the real binary sets neither.

**Tests.** Unit tests in `wsrun` give the wrapper a dialer of their own that records every address and answers the two permitted ones with a local listener: 27 refused command lines dial nothing, 1 MiB of random bytes crosses both ways unchanged to each port (no write above the bound), either side ending ends the relay and closes the other, the idle end and its reset by traffic, a failed dial's closed text, a canary in the environment never reaching a stream. Through the fake daemon (`docker`, the exec of the fake runs the real wrapper in-process on the upgraded, multiplexed stream) 1 MiB crosses both ways in a relay exec of the fixed body shape, the exec ends with 0 when the client closes, and five other command lines end with 125 and nothing dialled. Mutants killed: a widened port list, a name or `0.0.0.0` instead of `127.0.0.1`, the environment printed, no idle limit, an unbounded read, extra arguments accepted, leading zeros accepted, the dial error printed, the connection left open at an idle end, the idle time not reset by traffic.

**Not done (the slices after it, and what is UNVERIFIED).** Nothing selects the relay for a workspace: no `Upstream`, no `ExecBody` of the Bridge's, no change to the engine allowlist, no published port, no change to the container body, keep-alive off (UP2, UP3). Whether a real daemon streams an exec's stdin and stdout this way, delivers the end of the Bridge's side, and how many relay execs a page load makes stay the probes of section 5.

## 10. As built: UP2 (task #1566)

**What exists.** `OpenCodeConfig.ExecRelay` and `CodeServerConfig.ExecRelay` (both off; refused together with an `Upstream` of the caller's own) make `New` set the `Upstream` to `Provider.relayUpstream(port)` (`internal/workspace/docker/upstream.go`), with the port from the closed list `{OpenCodePort 4096, CodeServerPort 8080}` (any other port makes an `Upstream` that answers `provider_not_built` and makes no exec). One connection is: the workspace is known, its template has an app (so the volume is pinned and the wrapper exists: D96 item 3) and `checkApps` passes, the rootless daemon is asserted, the container runs (else `workspace_unavailable`), a slot of the workspace's 64 is free (else `workspace_relay_busy`, a new closed reason), then **one exec** with the fixed body `{AttachStdin, AttachStdout, AttachStderr: true, Tty: false, Env: [], WorkingDir: "/", Cmd: [cirak-ws-run, relay, <port>]}` through the three exec calls the engine already allows (the allowlist is unchanged and `Engine.Refused()` stays 0). The returned `net.Conn` reads the relay's stdout frames (de-multiplexed; the relay's stderr is never passed on; a stream that is not understood ends it), writes the relay's stdin as it is, honours read and write deadlines, and a `Close` ends the stream so the relay sees its stdin end. When the stream ends by itself the daemon connection is closed and the slot freed at once, and bytes already taken off the stream stay readable to their end.

**The relay ids.** The exec's id is in the runner's own set (`ownAdd`) from its creation until the connection ends, and then in a **bounded set of 512** (`relayKeep`, oldest out first) that `Attached` reads too: a relay exec never counts as an attached human while it runs, and after it ended **within the last 512 ended relays**, even when the daemon forgets a finished instance (an instance it cannot inspect counts as a human, 6.1). **Beyond 512 ended relays** the claim does not hold: an older id that the daemon still lists and cannot inspect counts as a human, so the workspace looks busy (fail-safe: it is not stopped for idleness, never the other way); the 512 is this slice's choice (DESIGN-QUESTION (a) of #1566, the maintainer's) and the real number of relay execs per page load and what the daemon keeps listed are the measurement of `docs/runbooks/ADR-038-W7-live-check.md` 7.3 (`ExecIDs`). The id moves from the one set to the other with no moment in neither. **Template rule:** `Create` refuses a template that names the `opencode` harness without an app when `ExecRelay` is on (`apps_volume`), and the connection refuses any template without an app.

**Cost of a connection (review #1575 P2-1, task #1578).** The first version called `checkApps` on every connection, which walks and hashes the whole apps volume, and the code gate makes one connection per HTTP request. **Chosen: check once, keep the answer for 60 s** (`checkAppsOncePerMinute`, `appsRecheck`): `Create`, `Start` and the Claude spawner check the pin as before, once per workspace or run; a relay connection reuses the answer, a success and a refusal alike (a refusal is never turned into an acceptance without a new check; a clock that went back is a new check; the lock is held during the check, so connections that arrive meanwhile wait for the one walk). What the cache cannot see is a volume that changes within the minute: the directory was checked when the Bridge started (`checkAppsDir`, once, in `New`: the Bridge's own, read-only, not group-writable, no link in its path), and nothing re-checks the directory's owner and mode at a connection or a Start, so for the minute the protection is that start-time property; the cache key is the directory, the pin and the enabled apps, so templates that ask different things of the volume never share an answer (review #1580 P3-2, P3-5); a changed volume is refused when the minute is over. `TestTheAppsVolumeIsHashedOncePerMinuteNotPerConnection` counts the volume's opens (30 connections: one walk; none more within the minute; a changed volume refused after it; 20 refused connections: no walk) and makes "the check removed" a killed mutant. **Reads** take bytes from one queue under one lock (bounded at 256 KiB; the stream is not read further until the reader catches up), so several readers lose none.

**Tests.** Through the fake daemon (the exec runs the real wrapper in-process): 256 KiB both ways to each port with the exact exec body and the one dial; `Attached` is 0 while a relay runs and after it ended, with and without the daemon forgetting finished relay execs (and 1 for an exec nobody here started); the set of ended ids is bounded; a stopped or unknown workspace answers a closed reason and makes no exec; 64 connections and the 65th refused, a freed slot reusable; a connection the remote ended frees its slot without `Close`; a stream that is not understood ends the connection; deadlines and use after `Close`; any other port refuses; the relay's stderr never part of the bytes; a template with no app refused at create and at the connection; `ExecRelay` off by default and not combinable with an own `Upstream`; and `TestNoProductionCodeSelectsTheExecRelay` in `cmd/cirak`. Mutants killed: the cap off, an ended id not kept, a running id not in the own set, the template rule off (at the connection and at create), a stopped container not refused, the port list widened, stderr passed on, an environment or a terminal in the body, a stream end that leaks the slot, both upstreams allowed.

**Not done (UNVERIFIED, section 5).** OpenCode and code-server stay refused in production: **nothing in the Bridge sets `ExecRelay`** (`workspace_opencode_not_wired` and `provider_not_built` are unchanged), `DefaultRelayIdle` stays 5 minutes, keep-alive stays off (UP3). Whether a real daemon ends an exec's stdin when its stream is closed, keeps or forgets a finished instance, and how many relay execs a page load makes are the probes of W7 step 3; the bound of 512 ended ids and the cap of 64 per workspace are this slice's choices, not measurements. `create_session` admission and the Claude spawn spec are not touched.
