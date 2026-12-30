# ADR-038: Workspace providers (host today, Docker, Kubernetes), chosen by configuration

> **Amended by [ADR-038 A1](ADR-038-A1-deployment-and-toolchain.md) (D83, D84, 2026-12-18):** where Cirak itself runs (the host binary stays the default; Cirak as a Docker container after the migration of section 11; Cirak in a Kubernetes cluster with Agent Sandbox workspaces, replacing section 8's "the Bridge stays on the host"; Agent Substrate not planned), versioned templates, and the toolchain from the repository (sections 3, 5, 8, 11). The 9.2 threshold is unchanged.
>
> **Amended by [ADR-038 A2](ADR-038-A2-container-primary-and-harness-profiles.md) (D89, D90, 2026-12-20):** container mode becomes the primary deployment target (the A1 1.2 preconditions stay the gate), harness profiles configured once in the console, and the terminal-free rule. Docs only.
>
> **Amended by [ADR-038 A5](ADR-038-A5-a-host-per-workspace.md) (D110, D111, task #1734, PROPOSED):** a host per workspace for VS Code and for opened ports (`<port>--<label>.<ws domain>`), a signed-ticket login with a host-only cookie, one forwarder socket per opened port, the relay's closed list replaced by the ports of a Bridge record, and public ports that end. Docs only; it answers DESIGN-QUESTION 3 of ADR-031 section 12 and amends that section (ADR-031 section 13).

Date: 2026-12-09. Status: **ACCEPTED (D67, 2026-12-10)** (research-based; Kubernetes stays designed, not built). This record writes no code and changes no default. Host mode stays the
default and the only mode until its slices are merged; the maintainer answered section 13 in D67 (2026-12-10, issue #117, comment 7580092611). It was written for
maintainer decision **D64** (2026-12-09, issue #117). D64's words:

> Keep today's mode (harnesses run as the service user on the host) as the default; add a **Docker mode** (one container +
> volume per workspace) and later a **Kubernetes mode** (one pod + PVC per workspace in a dedicated namespace), chosen in
> config (e.g. `workspace.provider: host|docker|kubernetes`). Lifecycle per workspace: idle → stop → dormant (session
> archived, artifacts — reports, transcripts, diffs — persisted to host storage) → delete after N days (ties to ADR-036
> retention). Inspiration only from Coder (templates, autostop, dormancy, auto-delete); Coder is AGPL — no code copied.
> Design as ADR-038 (research, rc.8+ lane); no Kubernetes code before the ADR states the proven-need threshold.

**Revision 1 (task #1040, after reviews #1035 A and #1036 C).** Status stays PROPOSED; the D64 scope and Q1 to Q5 are unchanged. The
changes are:
- **Host-mode harnesses hold the Bridge's key.** The workspace plane's isolation depends on the end of the migration. Until then, the
  socket and directories are denied to every host-mode harness, and OpenCode cannot enforce that (section 7.1, 9.1, 10.4, 10.5, 11,
  new Q6).
- **Stopping a Claude child inside a container** is part of U4, with a "does not ship" outcome and the candidates (section 4.3, W4).
- **New U6:** whether the ADR-035 sandbox runs inside the container.
- **Text and safeguards:**
  - no loopback `-p`;
  - a dedicated group;
  - the pinned `settings.json` mounted read-only;
  - the auto-archive conflict added to Q2;
  - an "attached human" signal;
  - the export receipt names what is not kept;
  - egress proxy hardening;
  - the Kubernetes Role's real reach.
- **C's three nits:** the evidence commit, the interface types as a sketch, and the in-container `CLAUDE_CONFIG_DIR`.

It changes no D-item. Where D64 meets an earlier record that says otherwise (ADR-036 section 7: "No timer deletes anything"),
this record named the conflict and asked (Q2); D67 resolved it (see the decision below).

**Decision (D67, 2026-12-10, task #1049).** The maintainer accepted **the recommendations of Q1 to Q5** and chose **Q6 option (c)**, not the recommended (b). The answers are
written under each question in section 13. What they change:
- **Q6 (c) adds slice H1** (section 12): during the migration the host OpenCode server runs under a separate OS user that is not in `cirak-wsx` and cannot read the
  Bridge's state, **before any secret enters the workspace plane**. Sections 7.1, 10.4, 10.5 and 11 say so.
- **Q2** allows a timed delete only for provider-created workspaces, after a verified export receipt, default off (30 days when on); the one-paragraph amendment is in ADR-036 section 7, so **W6 may now be built**, with the default off.
- **Q1, Q3, Q4, Q5** are as recommended: a rootless daemon under `cirak-ws`; Engine API exec for Claude in Docker mode (the workspace agent later); one OpenCode server per workspace; plain containers with `--restart=no`.
- The proven-need threshold for Kubernetes (D64, section 9.2) is unchanged; K1 stays not scheduled.

**Evidence base.** Facts about Cirak cite `main` at `4871bf5` (revision 1 merge); the code facts R1 to R8 are unchanged since `72a525c`,
where the first draft read them. ADR-037 is cited from the same base. Facts about Docker, Kubernetes and Coder are static reading of
public documentation on 2026-12-09 through a read-only fetch; nothing was run against a Docker daemon, a cluster, a live Bridge
or a harness. Section 2 lists each fact with its source. A fact not settled by a source is marked **UNVERIFIED**, and every
UNVERIFIED item that a slice depends on has a "does not ship" outcome in that slice.

**Coder.** Only ideas are taken: templates, autostop with an activity bump, dormancy, dormant auto-delete, a workspace agent.
Coder is licensed AGPL-3.0 (X6). No Coder code, schema, Terraform module or text is copied, and no slice may vendor or port
any.

## 1. Problem

Today every harness runs on the host as the one `cirak` user (ARCHITECTURE "Components"; ADR-035 Q10):
- **one OpenCode server** for every project, at `harness.opencode.url` (R1);
- the **Claude CLI** spawned by the Bridge as a child process in the session directory (R2);
- every worker, the Bridge, the console and code-server **share one uid** (ADR-031 section 1 (b), ADR-035 5.3).

That model is simple and it stays. It has three costs that D64 targets:
1. **No isolation between workspaces.** An injected worker can read and write every other workspace and every credential of
   the `cirak` user, unless a harness sandbox stops it. Claude Code has a sandbox (ADR-035 3.4). OpenCode has none: an
   OpenCode tool call runs with the full rights of the `cirak` user. ADR-035's accepted residual (Q10) is exactly this.
2. **No resource bound per workspace.** One runaway build can fill the disk or starve the host. Recent worker reports show the
   host at 6.7 to 8.1 GiB free after clean-up (R7).
3. **No lifecycle for compute.** Sessions can be archived (ADR-022) and, once ADR-036 ships, deleted. But a workspace's
   directory, caches and processes live forever unless someone removes them by hand.

## 2. Verified facts

### 2.1 Cirak (repo, `main` `4871bf5`; unchanged since `72a525c`)

| # | Fact | Where |
|---|---|---|
| R1 | The OpenCode adapter talks to **one** server: `harness.opencode.url` (default `http://127.0.0.1:4096`), basic auth with `harness.opencode.username` and `harness.opencode.password_file` or `password_credential` | `internal/config/schema.go` lines 73 to 76 |
| R2 | The Claude runner starts a child through a `Spawner` interface: `Start(Spec) (Child, error)` with `Spec{Path, Argv, Env, Dir}`. The production `ExecSpawner` runs `exec.Command(Path, Argv...)` with `Dir`, a closed `Env` and its own process group | `internal/adapters/claudecode/runner/spawn.go`, `spawn_linux.go` |
| R3 | Lifecycle roots live in a separate strict file (`lifecycle.config_file`): `roots[]` with `path`, `modes`, `max_sessions`, `max_depth`, `existing_tools`, plus `create_per_hour`, `archive_per_hour`, `max_total_sessions` | `internal/lifecycle/config.go` lines 224 to 235 |
| R4 | The Claude adapter reads transcripts and its own history store **from the host file system** (discovery, admission, `read_session_history`) | `internal/adapters/claudecode/discovery.go`, `history.go` |
| R5 | ADR-033 clones with **Cirak's own `git` subprocess on the host**, with a credential helper scoped to `https://github.com/<org>/`; the token never enters a harness | ADR-033 section 4 |
| R6 | ADR-036 section 7: "**Deletion is always an explicit `delete_session` call.** … No timer deletes anything." Section 3.3: the Bridge never deletes a directory, a repository, a worktree or a branch | ADR-036 (merged as PROPOSED) |
| R7 | The deployment host is a **single-node Swarm** with Traefik; the Bridge listens on the Docker gateway address | `docs/deploy/TRAEFIK_PRIVATE_BACKEND.md` "Agreed configuration contract" |
| R8 | The overlay decoder is strict (`DisallowUnknownFields`, `formatVersion = 1`); ADR-036 therefore keeps new records in a **separate** file (`deleted.json`) so a rollback still reads the overlay | `internal/overlay/overlay.go`; ADR-036 3.1 |

### 2.2 External sources (read-only fetch, 2026-12-09)

Quotes are verbatim unless marked **(summary)**: those Kubernetes pages were longer than the fetch window, and the quote comes
from the fetch tool's summary of the page, not from the page text. A slice that relies on a (summary) fact re-reads the page
first.

| # | Fact | Source | Quote | Status |
|---|---|---|---|---|
| X1 | Autostop: a workspace without activity is stopped; activity extends the deadline | https://coder.com/docs/admin/templates/managing-templates/schedule | "How long a workspace runs without user activity before Coder automatically stops it." / "The duration by which to extend a workspace's deadline when activity is detected (default: 1 hour)." | VERIFIED |
| X2 | Dormancy: an inactive workspace becomes dormant and must be re-activated by hand | same | "Dormancy Threshold defines how long Coder allows a workspace to remain inactive before being moved into a dormant state." / "is not eligible for autostart and must be manually activated by the user" | VERIFIED |
| X3 | Dormant auto-delete | same | "how long a workspace is permitted to remain dormant before it is automatically deleted." | VERIFIED (no default day count on the page) |
| X4 | Failure cleanup stops (not deletes) a failed workspace | same | "how long a workspace is permitted to remain in the failed state prior to being automatically stopped." | VERIFIED |
| X5 | The workspace agent runs inside the workspace | https://coder.com/docs/admin/infrastructure/architecture | "A workspace agent is the Coder process that runs within a user's remote workspace." | VERIFIED |
| X6 | Coder's license | https://github.com/coder/coder/blob/main/LICENSE | "GNU AFFERO GENERAL PUBLIC LICENSE" / "Version 3, 19 November 2007" | VERIFIED |
| D1 | Rootless Docker runs the daemon **and** containers as a non-root user | https://docs.docker.com/engine/security/rootless/ | "Rootless mode lets you run the Docker daemon and containers as a non-root user" | VERIFIED |
| D2 | `userns-remap` remaps container root, but the daemon stays root | https://docs.docker.com/engine/security/userns-remap/ | "you can re-map this user to a less-privileged user on the Docker host." / "With `userns-remap`, the Docker daemon still runs as root." | VERIFIED |
| D3 | Control of the daemon is root-equivalent | https://docs.docker.com/engine/security/ | "only trusted users should be allowed to control your Docker daemon." / "This daemon requires `root` privileges unless you opt-in to" | VERIFIED |
| D4 | A per-container disk quota needs xfs with `pquota` | https://docs.docker.com/reference/cli/docker/container/run/ | "the size option is only available if the backing filesystem is `xfs` and mounted with the `pquota` mount option." | VERIFIED |
| D5 | A Swarm service runs tasks, each one container | https://docs.docker.com/engine/swarm/how-swarm-mode-works/services/ | "A container is an isolated process. In the Swarm mode model, each task invokes exactly one container." | VERIFIED |
| D6 | Run-time limits and hardening flags | https://docs.docker.com/reference/cli/docker/container/run/ | `--cap-drop` "Drop Linux capabilities"; `--read-only` "Mount the container's root filesystem as read only"; `--pids-limit` "Tune container pids limit (set -1 for unlimited)"; `--memory` "Memory limit"; `--cpus` "Number of CPUs" | VERIFIED. `--security-opt no-new-privileges`: only the row "Security Options" was seen; the value is **UNVERIFIED** on that page |
| D7 | An internal network has no external access | https://docs.docker.com/reference/cli/docker/network/create/ | `--internal` "Restrict external access to the network" | VERIFIED |
| K1 | Pods are non-isolated by default; NetworkPolicy needs a supporting network plugin | https://kubernetes.io/docs/concepts/services-networking/network-policies/ | "By default, a pod is non-isolated for ingress; all inbound connections are allowed." / "Your cluster must use a network plugin that supports NetworkPolicy enforcement." | VERIFIED (summary) |
| K2 | A Role is namespaced; a ClusterRole is not | https://kubernetes.io/docs/reference/access-authn-authz/rbac/ | "A Role always sets permissions within a particular namespace" / "ClusterRole, by contrast, is a non-namespaced resource." | VERIFIED (summary) |
| K3 | Permission to create workloads is an escalation path | https://kubernetes.io/docs/concepts/security/rbac-good-practices/ | creating workloads "implicitly grants access to many other resources in that namespace." | VERIFIED (summary). What the page says about `pods/exec`: **NOT FOUND** |
| K4 | Pod Security "restricted" profile | https://kubernetes.io/docs/concepts/security/pod-security-standards/ | "The _Restricted_ policy is aimed at enforcing current Pod hardening best practices, at the expense of some compatibility." | VERIFIED (summary) |
| K5 | The ServiceAccount token mount can be turned off | https://kubernetes.io/docs/concepts/security/service-accounts/ | "set the `automountServiceAccountToken` field in your Pod specification to `false`." | VERIFIED (summary) |
| K6 | PVC; reclaim policy Delete vs Retain | https://kubernetes.io/docs/concepts/storage/persistent-volumes/ | "A _PersistentVolumeClaim_ (PVC) is a request for storage by a user." / "The `Retain` reclaim policy allows for manual reclamation of the resource." | VERIFIED (summary) |
| K7 | ResourceQuota bounds a namespace | https://kubernetes.io/docs/concepts/policy/resource-quotas/ | "provides constraints that limit aggregate resource consumption per namespace." | VERIFIED (summary) |

**UNVERIFIED** and settled by a slice:
- U1: the host's file system for Docker's data root (xfs with `pquota` or not; D4). W2 checks it and, if absent, uses the
  fallback of section 7.6.
- U2: whether OpenCode 1.19.x runs headless in a container with its data directory on a volume, and which data directory it
  uses. W3 pins it against the pinned image.
- U3: whether the Claude CLI's transcripts land under `CLAUDE_CONFIG_DIR` when that variable is set inside a container (the
  host fact is ADR-037 C3). W4 pins it.
- U4: the Engine API exec call shape, its stdin/stdout streaming for the runner's stream-json protocol, **and the stop path**
  (review #1035 A P2-2).
  - **The problem.** The runner's `Spawner` contract (R2) is a child the Bridge can interrupt and kill: its own process group,
    SIGINT then SIGTERM, the run cap, then the guard release. The Engine API's exec has create, start, resize and inspect, but
    A's read-only fetch of the API index found **no endpoint that signals or kills an exec instance**.
    `POST /containers/{id}/kill` kills the whole container. The exec'd process lives in the rootless daemon's namespaces, where
    `cirak` cannot signal it.
  - **The candidates, in order of preference:**
    - (a) an **in-container wrapper**, a small static binary in the image, exec'd instead of `claude`. It owns the child's pid,
      forwards a stop request (a line on its stdin, or closing stdin) as SIGINT then SIGTERM, enforces the run deadline itself,
      and exits only after the child is reaped. Its exit then proves the child is gone;
    - (b) a **container-level stop** (`kill`/`stop` of the workspace container). It stops every other session of that workspace
      too, so it is acceptable only for a template with **one** session per workspace (`max_sessions: 1` on the root);
    - (c) the **workspace agent** of Q3.
  - **Outcome.** If none of (a) to (c) is shown in W4 to stop the child and prove it reaped, within the run cap plus the
    existing grace, **Claude in Docker mode does not ship**: the single-writer rule (ADR-010, ADR-035 section 4) and the run
    cap (`limits.claude_run_max`) cannot be kept otherwise. An interrupt or cap that cannot be proved leaves the execution
    `unknown` and the guard held, as today. It never releases the guard on a guess.
- U6: whether the ADR-035 worker sandbox (bubblewrap with the seccomp socket filter) runs inside a `--cap-drop ALL --read-only`
  container on a rootless daemon (review #1035 A P3-3). Docker's default seccomp profile does not block `CLONE_NEWUSER`, so
  seccomp alone does not decide it. Capabilities, the read-only root and the host's restricted unprivileged user namespaces
  (Ubuntu 24.04, named on Docker's rootless page) may. **Outcome:** if W4 cannot show the sandbox active inside the container
  (the ADR-035 S4 probe), the **Claude worker profile does not ship in Docker mode** (ADR-035 Q2: no sandbox, no worker
  profile). The container alone is not accepted as a replacement without a new maintainer decision.
- U5: `--security-opt no-new-privileges` (D6).

## 3. Decision summary

| # | Topic | Recommendation |
|---|---|---|
| 1 | Selection | One global key `workspace.provider: host|docker|kubernetes`, default **`host`**. A lifecycle root opts in with a `template` name; a root without one stays host mode even when the provider is `docker`, so both run side by side during migration (section 11). |
| 2 | Interface | A Go `Provider` interface (section 4): create, start, stop, archive (export, then dormant), delete, status, list; it gives the harness **endpoint** (OpenCode URL and credential) and the Claude **Spawner** for a workspace. The host provider is today's behaviour behind the interface. |
| 3 | What stays on the host | The Bridge, the console and gate, oauth2-proxy, code-server, the audit journal, the overlay, `deleted.json`, the new `workspaces.json`, the artifact store, and ADR-033's clone step. **Only harness processes move into workspaces.** |
| 4 | Templates | A strict `workspace.templates_file`: image pinned **by digest**, harnesses, CPU, memory, pids, disk, egress allowlist, the secrets the template may mount (file references only). |
| 5 | Lifecycle | running → idle → **stopped** (after `idle_stop_minutes`, default 60) → **dormant** (after `dormant_after_days`, default 14: sessions overlay-archived, artifacts exported, container removed, volume kept) → **deleted** (after `delete_after_days`, **default off**). Delete needs a verified export receipt and conflicts with ADR-036 section 7 (Q2). |
| 6 | Docker mode | **Plain containers, not Swarm services**, on a **rootless** daemon under a dedicated user, never the rootful Swarm daemon (Q1). One container, one bind-mounted host directory and one internal network per workspace; an egress proxy for the allowlist. |
| 7 | Kubernetes mode | Designed here, **not built**: one pod and PVC per workspace in one namespace, a ServiceAccount per worker with no token mount, default-deny NetworkPolicy, a workspace agent instead of `pods/exec`, a namespaced Role for the Bridge. No code before the threshold of section 9 is met. |
| 8 | Threshold | Docker mode is justified **now** by isolation (section 9.1). Kubernetes needs **one** demand trigger (more than one host, multi-user, or an existing cluster) **and** all preconditions (Docker mode in production for 30 days, etc.). |

## 4. The provider interface

### 4.1 Go interface (S-W0)

```go
// Package workspace: a workspace is the unit of compute and storage one or more sessions run in.
type Provider interface {
	Kind() string // "host", "docker" or "kubernetes"

	// Create makes the workspace for a lifecycle root and a template. Idempotent by ID: a second call with the same ID and
	// spec returns the existing workspace; with a different spec it refuses. It never starts a harness.
	Create(ctx context.Context, spec Spec) (Workspace, error)
	Start(ctx context.Context, id ID) error
	Stop(ctx context.Context, id ID) error // compute stops; storage stays

	// Archive exports the workspace's artifacts into sink (section 6.3), verifies the export, then removes compute and
	// leaves storage. It returns a receipt; Delete accepts only a receipt that Archive returned for this ID.
	Archive(ctx context.Context, id ID, sink ArtifactSink) (Receipt, error)
	Delete(ctx context.Context, id ID, r Receipt) error // storage removed; never a host-mode directory

	Status(ctx context.Context, id ID) (Status, error)        // creating|running|stopped|dormant|deleted|failed|unknown
	List(ctx context.Context) ([]Workspace, error)            // only workspaces this Bridge labelled (reconcile)

	// Harness access.
	OpenCode(ctx context.Context, id ID) (Endpoint, error)   // URL + credential reference for this workspace's server
	ClaudeSpawner(id ID) (runner.Spawner, error)             // R2: Start(Spec) inside the workspace
}

type Spec struct {
	ID       ID     // "ws_" + 26 base32 characters, random, chosen by the Bridge
	Root     string // the lifecycle root path the sessions live under (host path)
	Template string // a name from workspace.templates_file
	Worker   string // optional: the ADR-035 worker the secrets belong to
}
```

The types other than `Spec` (`ID`, `Workspace`, `Status`, `Endpoint`, `Receipt`, `ArtifactSink`) are a sketch: W0 defines them,
and the shape above is the intent, not a contract.

Every method takes the caller's context and is bounded by a per-call deadline, like every native call today. A provider error is
`UPSTREAM_FAILURE` with a closed reason (`workspace_unavailable`, `workspace_quota`, `workspace_image`), never the daemon's text.

### 4.2 The host provider (today, behind the interface)

- `Create` checks that the root exists and is admitted (ADR-022). It creates nothing new; the directory is the workspace.
- `Start`, `Stop` and `Archive`'s compute step are no-ops: the shared OpenCode server is not the Bridge's to stop (ADR-002:
  "Never start a new OpenCode process implicitly").
- `Archive` still exports artifacts when the maintainer enables the export for host roots (section 6.3); it removes nothing.
- `Delete` always refuses (`FORBIDDEN host_workspace`). ADR-036 3.3 stays exactly as written for host mode.
- `OpenCode` returns `harness.opencode.url` and its credential (R1). `ClaudeSpawner` returns today's `ExecSpawner` (R2).

S-W0 is a refactor with **no behaviour change**: the existing tests and goldens pass unchanged, and a test pins that the host
provider is selected when `workspace.provider` is absent.

**As built (W0, task #1138).** Package `internal/workspace`; fakes only, no Docker, no daemon, nothing live.
- **Not wired.** No other package imports it (a test pins that), so no behaviour and no golden can change; W1 wires it. **No configuration key is added**:
  the key `workspace.provider` arrives with W1's config keys (adding it to the strict schema now would change `config check` output). `workspace.New(kind, HostConfig)`
  takes the word: `""` and `host` select the host provider (`DefaultKind` is `host`); `docker` and `kubernetes` are refused (`FORBIDDEN provider_not_built`); any
  other word is `INVALID_INPUT`.
- **The host provider is today behind the interface.** `Create` checks the spec (an ID of `ws_` and 26 base32 characters, an absolute clean root, **no template**, an optional
  worker) and asks the injected `CheckRoot` (the wiring supplies ADR-022 admission and existence; **no check means refuse**); it is idempotent by ID (same spec returns the
  workspace, another spec is `FORBIDDEN spec_conflict`) and its table is bounded (4096, `UPSTREAM_FAILURE workspace_quota`). `Start` and `Stop` validate only the ID shape and do
  nothing (the shared OpenCode server is not the Bridge's to stop). `Archive` exports and removes nothing and returns a receipt with `Exported: false`. **`Delete` always
  refuses: `FORBIDDEN host_workspace`**, whatever the receipt and even for an unknown ID; the directory is untouched. `OpenCode` returns the URL and a credential **reference**
  (never the secret); `ClaudeSpawner` returns the configured spawner, else today's `runner.ExecSpawner`. Both only for a workspace this provider created.
- **Errors** are `workspace.Error{Code, Reason}` with closed reasons and never a check's or a daemon's text; mapping them into the tool envelope is W1's wiring.
- **Left open (DESIGN-QUESTIONs of task #1138).** (1) `Archive` on a host root exports nothing: section 4.2 says it exports "when the maintainer enables the export for host roots", and
  section 6.3 defines no such switch yet. (2) `ArtifactSink` (one `Put` method), `Receipt` and `Endpoint` are sketches, as section 4.1 says; W1 to W5 may reshape them.
  (3) Whether a host provider should remember workspaces across a restart is W1's `workspaces.json`; W0's table is in memory.

**As built (W1, task #1142).** Still the host provider only; no Docker client code (W2), and no provider is constructed or consulted yet.
- **Keys.** The five `config` rows of section 6.6 are in the schema (78 keys): `workspace.provider`, `workspace.templates_file`, `workspace.state_dir`, `workspace.artifact_dir`, `workspace.docker.host`.
  `workspace.SettingsFromEnv` validates them (`cmd/cirak` runs it at startup and in `cirak config check`, through one function). A complete `docker` configuration is **refused as not built (W2)**, after its keys,
  its templates file and its roots' templates were checked; `kubernetes` is refused until K1. The rootless-socket ownership check of section 7.1 is W2's (it needs the daemon's socket).
- **Templates file** (section 5): `workspace.LoadTemplates`, strict as CONTRACTS lists; the image must be `name@sha256:<64 hex>`; resources are required with the upper bounds of the ADR and a lower bound of 1;
  the egress default is ADR-035 Q8's list; secrets are the two keys with the one value `worker` (a path is refused).
- **`workspaces.json`** (section 6.4): `overlay.Store.WorkspaceRecords/PutWorkspace/RemoveWorkspace` in `internal/overlay`, opened on `workspace.state_dir`, so it has the overlay's lock and write discipline (a state
  directory gets an `overlay.lock`, and an `overlay.json` only if something archives there). `workspace.Registry` fails closed over it: a host root (no template) never reads it.
- **Lifecycle file:** a root's `template` (name shape only; the cross-check is in `cmd/cirak`) and the seven keys of section 6.6, parsed and bounded, read by nothing yet.
- **Left open (DESIGN-QUESTIONs of task #1142).** (1) The lower bounds of the resources are 1 (the ADR names only upper bounds) and `cpus` is a whole number. (2) `delete_after_days` is accepted without
  `dormant_after_days` (the ADR does not say they depend on each other; with no dormancy nothing is ever deleted). (3) The state store is not opened by the Bridge yet: the first provider that creates a workspace (W2) opens it.
  (4) `workspace.artifact_dir` is validated as a path and nothing else until W5's export. (5) The templates file is loaded at startup even with the host provider (an invalid file refuses to start); the ADR says "required unless host".

**As built (W2, task #1160).** Package `internal/workspace/docker`, tested against a **fake daemon** only (a fake Engine API over a Unix socket); no live daemon and no host change (W7), **no Docker SDK** (stdlib HTTP over the socket, API `v1.41` as W2 built it, `v1.44` since task #1755, pinned and UNVERIFIED live). The provider **never deletes**: the client has no `DELETE`, no image pull, no exec and no kill: an **allowlist** in the engine refuses every call but nine before a request exists (`GET /info`, `GET /images/{ref}/json`, `POST /networks/create`, `POST /containers/create`, `POST /containers/{name}/start` and `/stop`, `GET /containers/json`, `GET /containers/{name}/json`, `GET /networks/{name}`; review #1162 F1), the fake daemon fails any test that saw another call, a counter proves the provider asked for none that is refused, and a guard test reads the sources, and an **orphan** (a container with this Bridge's labels that `workspaces.json` does not know) is reported and left alone.
- **The socket (7.1).** `CheckSocket` refuses the rootful socket by name (`/var/run/docker.sock`, `/run/docker.sock`), a missing one, a link, a file that is not a socket, one owned by root or by the Bridge's own uid (an escape would land as the Bridge), one reachable by any other user, and one with **any ancestor** directory that is a link, is writable by its group or by others (a sticky bit does not help) or is owned by anybody but root or the socket's owner. **The peer is checked at every new connection** (review #1162 F2): the engine reads the peer's uid (`SO_PEERCRED`) and refuses unless it is the socket's owner (never root, never the Bridge), keep-alives are off, so a socket swapped for a link to the rootful one after the start is refused. The first call also asks the daemon (`/info`) and refuses one that does not report `name=rootless`.
- **Create** (never starts a harness): spec and template, `CheckRoot`, the registry (fail closed), the cap (`max_workspaces`), the daemon, the disk bound, the image inspected (**never pulled**; missing is `workspace_image`; its declared user must be numeric and not root), the directories pinned, a `creating` record, one internal network (an existing one of that name is used only if it is internal and labelled for this Bridge and this workspace, F4; otherwise refused and nothing is deleted), one container with the body of 7.3, a `stopped` record. A secret mount source must be `SecretInside` `<state_dir>/<id>/` (F3) or the create is refused. A failure after the record leaves a `failed` record and deletes nothing. `BuildBody` has no field for a port, a device, an added capability, a privileged flag, another network mode, a namespace or a bind list: the body is exactly 7.3's.
- **Directories (7.1).** `PinDirs` (as W2 built it; **replaced by access lists in W7-ACL, D103, see the end of this page**): `<state_dir>/<id>` is 0700 and the Bridge's; `work/`, `claude/` and `opencode/` are made 2770 in the dedicated group `cirak-wsx`, **never the Bridge's primary group**; an existing directory is only verified, never repaired.
- **Disk (7.6, U1).** `DiskBound`: **quota** when `state_dir` is on xfs mounted with project quotas, else the **watermark**: `Create` refuses below max(10 GiB, 2 x `disk_gib`) free and a `Start` below `workspace.start_min_free_gib` (2 GiB unless set; START-SPACE) (`workspace_quota`); a soft bound.
- **Start, Stop, Status, List.** Start and Stop refuse an unknown ID (`workspace_unknown`, review #1140 P3-3) and treat "not modified" as success; Status reads the container (a missing one is `failed`, an unknown state word `unknown`); `List` asks the daemon with the `cirak.bridge` label and joins the records; a container with this Bridge's label and an unusable workspace label is reported as an orphan by its (sanitized) name, never skipped (F5). `Archive`, `Delete`, `OpenCode` and `ClaudeSpawner` are W3 to W6 and answer `provider_not_built`.
- **The startup validation (cmd/cirak).** For `docker`, after the keys, the templates and the roots: the socket check; **`workspace.state_dir` must not be `CIRAK_OVERLAY_DIR`, and neither may be inside the other** (compared after the links of the existing part of each path are resolved, F6) (review #1146 P3-2: both take `overlay.lock`); and **H1's "proposed check" is built: a non-host provider is refused while the OpenCode server runs as the Bridge's own uid** (the doctor's finding, read from `/proc/net`; a server that cannot be seen is not refused, the check was not made). What is left is that the Bridge does not use a Docker provider yet (not used by the Bridge yet: W3 and W4).
- **DESIGN-QUESTIONs (task #1160).** (1) The API version is a pinned constant: `v1.41` as W2 built it, **`v1.44` since task #1755** (see below). (2) `no-new-privileges` is not in the body until U5 is settled, as 7.3 says. (3) The secret mount is added only when W3's `SecretPath` supplies a file, and `opencode/` is not mounted (U2, W3). (4) The `cirak.bridge` label value is a `BridgeID` the wiring must make stable across restarts; nothing generates it yet. (5) The group `cirak-wsx` is a fixed name; its membership ("only `cirak` and `cirak-ws`") cannot be read here, only its not being the primary group is enforced. (6) Refusing the same or a nested state and overlay directory is this slice's choice (reversible). (7) H1 refuses only on a known uid. (8) "A running workspace whose directory exceeds `disk_gib` is stopped with reason `disk_quota`" needs a periodic monitor (W5) and is not built; the bound is not recorded in `workspaces.json` (no field). (9) The container's user is the image's own numeric user (the template has no `user` field).
- **As built (task #1755): Engine API `v1.44`.** Docker 29.0 to 29.2 refuse every API version below v1.44, so both Docker clients (the provider and the image build) speak `v1.44`, one constant `workspace.DockerAPIVersion` (Docker 25.0 and every later release answer it; 29.3 and later lowered their minimum to 1.40 again). No negotiation: the bodies the tests pin are the bodies of this version. What changes between v1.41 and v1.44 for the calls the provider makes (Docker's API version history, <https://docs.docker.com/reference/api/engine/version-history/>, read 2026-12-24; the page carries no date of its own): `POST /networks/create` refuses a duplicate name whatever `CheckDuplicate` says (deprecated, so the body no longer carries it); read-only bind mounts are recursively read-only on a 5.12 or newer kernel (stricter for the apps volume, the secret files and the OpenCode password, nothing to send; UNVERIFIED on the rootless daemon); `POST /containers/create` accepts several `EndpointsConfig` entries (not used: the egress network is still joined by `connect`); the container-wide `MacAddress` is deprecated (never sent); `VirtualSize`, `Container` and `ContainerConfig` leave the image inspect (the provider reads `Config.User`, the build reads `Id` and `Size`); `NetworkSettings` fields are deprecated (never read); exec gains an optional `ConsoleSize` and a stream `Content-Type` (neither is sent or checked); events are not used. **A daemon outside the range is refused by name:** it answers the versioned call 400, the provider then asks the unversioned `GET /version` (the one call without the prefix, added to the allowlist) and answers `FORBIDDEN daemon_api_too_old` (its newest version is older: Docker 24 and older) or `daemon_api_too_new` (its oldest is newer); a healthy daemon costs no extra call. `cirak config check --daemon-socket <path>` opens that socket with the provider's checks, asks only `GET /version` and says the range (without the flag the check stays static, ADR-027 1.5). The fake daemon answers a version outside its range 400, as a daemon does.

**As built (W3, task #1165).** OpenCode per workspace, against a **fake daemon** only (the Docker side in `internal/workspace/docker`, the adapter side in `internal/workspace/ocroute`); nothing is run live (W7) and the Bridge does not use it yet (**not used by the Bridge yet**: the wiring and the production client are W3's follow-up, see the questions). It is on only when the provider is given an `OpenCodeConfig` and the template names the `opencode` harness; without it the provider is W2 exactly.
- **The password.** `Create` makes a fresh 32-byte random password (hex) and writes it once to the file `opencode.password` in `<state_dir>/<id>/`, **0600**, the Bridge's, never through a link (`O_EXCL|O_NOFOLLOW`); one that exists must be exactly that kind of file and is kept, any other is refused (`workspace_ownership`). It reaches the container only as the read-only mount `/run/secrets/opencode`: **never in an argument, a label, an environment variable or a log** (tests scan every request, label, record and error of every step, failures included). `Endpoint.Credential` is the file's path, a reference.
- **No port, ever.** `CheckNoPorts` refuses any create body with `PortBindings`, `ExposedPorts`, `PublishAllPorts`, `HostPort` or `HostIp`, at any depth, in any ASCII letter case, empty or not, **loopback included** (a published loopback port is reachable by every local uid), **and refuses every object key that is not ASCII**: the daemon's `encoding/json` folds keys with Unicode simple folding (U+017F matches `s`, U+212A matches `k`), so `ExpoſedPorts` would read as `ExposedPorts`; refusing all non-ASCII keys (the provider builds none) does not depend on the decoder's fold table (review #1169 F1). The engine runs it on the marshalled body of every `POST /containers/create`, whoever built it, and counts a refusal like an allowlist refusal.
- **The proxy (7.4).** **one proxy per workspace** (never shared), named with the prefix `cirak-px-`: a container `cirak-px-<id>` (label `cirak.role=egress-proxy`) with 7.3's hardening (every capability dropped, read-only root, limits, no restart, no port, non-root user from its digest-pinned image), started on the workspace's internal network, then joined to its own non-internal egress network `cirak-eg-<id>` (an existing network of that name is used only if it is not internal and this Bridge's own for this workspace, as F4). Its only mount is `proxy.conf`, the template's `egress` list one exact host name per line, read-only, 0600. The harness gets `HTTPS_PROXY`/`https_proxy` pointing at it and nothing else out; it is never on the egress network. `Start` starts the proxy, then the harness, then opens the forwarder; `Stop` closes the forwarder, stops the harness, then the proxy. `List` leaves a proxy to its workspace's record (one without a record is an orphan by its name).
- **The way in (7.4, chosen here).** `ListenForwarder`: a Unix socket `<state_dir>/<id>/opencode.sock` (the directory must be a clean path, not a link, 0700 and the Bridge's; the socket 0600; a non-socket at the path is never replaced), every connection checked with **`SO_PEERCRED`** (only the Bridge's uid, else closed before anything is dialled), at most 64 at once, closed with the workspace. `OpenCode(id)` asks the daemon (a record that says running is not enough) and returns `unix://<socket>` plus the credential reference for a running workspace only; a stopped one has none. How the forwarder reaches the container's port is `OpenCodeConfig.Upstream`, **not built**: without it `OpenCode` answers `provider_not_built` and no forwarder opens.
- **Routing (`ocroute`).** A **client per endpoint**, built once and rebuilt when the endpoint changes. `Router.Discover` is the union of the workspaces' sessions under a deadline per endpoint and caps (64 workspaces, 1000 sessions each, said by `Truncated`); a workspace that cannot be read is `unavailable` and the others are still listed; a **stopped workspace is listed from the last snapshot** with state `stopped` and **never called natively**. `Router.For` takes a session and returns the owning workspace's client, **never from a tool argument** (the request's `ToolArgs` are not read), asking the provider for the endpoint at every call; an unknown session is `session_unknown`, one listed by two workspaces is `session_ambiguous` and routed to neither, a malformed id is refused before any client exists, an orphan is never routed.
- **The allowlist** gains `POST /networks/{name}/connect` for a workspace's own `cirak-eg-` network (the v1.41 create took one network; v1.44 accepts several, but the second is still joined after, task #1755), and the proxy's container and network names; **the connect body is bound too**: exactly `{"Container":"cirak-px-<the network's own id>"}`, one key spelled exactly, else refused with no request (review #1169 F2); nothing else changed, the mutants of #1163 are re-run. A forwarder's `Close` removes its socket path only while the path is still its own file (a newer forwarder's socket in the same directory stays, F3), `Stop` closes the forwarder again after the container stopped (an `OpenCode` call that landed in between does not leave a way in open), and an existing `opencode.password` must have exactly one hard link (`Nlink`, F6).
- **DESIGN-QUESTIONs (task #1165).** *Question 1 (`Upstream`) is answered by [ADR-038 A3](ADR-038-A3-upstream-into-a-workspace.md) (**ACCEPTED, D96**: option A, the exec-attach relay; task #1509; its slice UP1, the `relay` subcommand, is built in task #1530). A3 supersedes the allowlist remark below: the three exec calls exist since W4.* (1) **`Upstream`**: how bytes get from the forwarder to the container's OpenCode port on a rootless daemon is open and UNVERIFIED (an exec-attach stream needs U4 and an allowlist change; a relay in the proxy container needs a new image contract); until it is chosen the endpoint is not built. (2) **The password file and the daemon's uid**: 0600 in a 0700 directory of the Bridge is what 4.3 says, but the rootless daemon runs as another user and must read the file to bind-mount it; whether it can is UNVERIFIED (W7) and may need a group-readable secret directory, which weakens 4.3; the same holds for `proxy.conf` (0600, the Bridge's), which the daemon must also read to bind-mount it, and for the proxy image's non-root user, which must be able to read the file once mounted (asked here, not decided). (3) The command `opencode serve --hostname 0.0.0.0 --port 4096` and its reading the password from `/run/secrets/opencode` are UNVERIFIED (U2); the image's entrypoint is assumed to read the file. (4) `egress_proxy_image` is, in 7.4, a templates-file key; here it is `OpenCodeConfig.ProxyImage` because adding it changes the templates schema (W1). (5) `workspaces.json` has no session field, so the owner of a session is learned from the discovery, not stored; a stored mapping is a state-file change. (6) The proxy's limits (128 pids, 256 MiB, 1 cpu) are fixed constants. (7) The production `Native` client over a Unix socket and its wiring into the adapter and `cmd/cirak` are not built (`opencode.New` is loopback-only). (8) A proxy configuration that already exists refuses the create (nothing is overwritten); a password that exists is kept. (9) Two closed reasons are added, `session_unknown` and `session_ambiguous`. (10) The `SecretPath` hook of W2 still serves a template without OpenCode and is ignored for one with it. (11) **First claim wins in `ocroute` (open question, owner: the maintainer; review #1169 F4, not fixed in this slice).** A session's owner is the workspace that listed it; if the real owner is not in the current view (its OpenCode unreachable and no snapshot yet, beyond the 64 workspace or 1000 session caps), another workspace that lists the same `ses_` id becomes its owner and `For` sends prompts there. The host's sessions are not in the conflict check (Discover walks `Source.List` only), and an unknown owner is not handled specially. This touches DQ5 (no session field in `workspaces.json`) and is a decision for the wiring, not for this slice.

**As built (W4, task #1166).** The Docker provider's `ClaudeSpawner` and the in-container wrapper of U4 (a), tested against the **fake daemon** only (its exec runs the real wrapper in-process, with real child processes); no live daemon, no image, nothing on a host (W7). **The Bridge does not use the spawner yet**: nothing selects it for a session (the wiring to the executor is a later slice's).
- **The wrapper (U4 (a)).** Package `internal/workspace/wsrun`, binary `cmd/cirak-ws-run` (static, at the image's `/usr/local/bin/cirak-ws-run`). It starts `claude` in a process group of its own, enforces the **run cap itself** (`--deadline-seconds`, SIGINT, then SIGTERM after a grace), forwards the Bridge's stop requests to the whole group (SIGINT and SIGTERM, **never a kill**, ADR-021 section 4), stops the child when the Bridge goes away (the stream ends or carries garbage), is the **subreaper** of the child's orphans and reaps them, waits a bounded time for the **group to be empty**, and only then writes its **marker** (`\x1ecirak-ws-run reaped exit=N signal=N group=empty|busy`) as the last line of stderr and exits **0** (the child's code is in the marker; any other end of the wrapper, a signal or a kill, is not 0). Every `0x1e` the child writes to **its own** stderr is removed, but the marker is **not unforgeable**: a same-uid child can write the wrapper's own stderr (`/proc/<wrapper>/fd/2`) and kill the wrapper (review #1171 F1), so the marker is **advisory** (next point). "Group" is the child's process group: a descendant that leaves it (`setsid`) is outside what the marker can say (F2); one that still holds the child's pipes no longer hangs the wrapper (the copies are waited for a bounded time, then the marker says `busy`, F3). The Bridge-to-wrapper direction is **framed** (type, length, payload: data, end of stdin, interrupt, terminate), because the runner closes the child's stdin right after the prompt and the stream must stay open for the stop requests.
- **The exec calls.** The engine's allowlist grows by exactly three: `POST /containers/cirak-ws-{id}/exec` (the workspace's own harness container; never its egress proxy `cirak-px-`, which W3 added to the start, stop and inspect calls only), `POST /exec/{id}/start` and `GET /exec/{id}/json` ({id} is 64 hex digits); never resize, never kill (there is no such call), never another container. The start is the same dial and peer check as every call, upgraded (101) to the raw stream, with no deadline (the cap is the wrapper's). The guard test allows `/exec` in `engine.go` only, as those three.
- **The Spec mapping (closed).** The exec body is exactly `AttachStdin/Stdout/Stderr`, `Tty: false`, `Env`, `WorkingDir`, `Cmd`. `Env` is the Spec's own, in order, nothing added; `CLAUDE_CONFIG_DIR` must be the workspace's `<state_dir>/<id>/claude` and becomes `/home/ws/.claude` (U3); a duplicate key, an entry without `=`, a NUL or a line break is refused. `Dir` must be a clean path inside `<state_dir>/<id>/work` and becomes `/work/...` (anything else is refused before an exec exists). `Cmd` is `[cirak-ws-run, run, --deadline-seconds, N, --, /usr/local/bin/claude, <the Spec's argv unchanged>]`: the host's `Path` is never used in the container. The cap `N` is `Config.ClaudeRunMax` rounded up; without it the spawner is refused.
- **The proof of reap (U4), fail-closed (review #1171 F1, task #1173).** `Wait` is known, and `GroupEmpty` true, only when **all** of these hold: the stream ended without error with exactly one marker as its last line (newline included, nothing after it), the marker says `group=empty`, the daemon's inspect says the instance no longer runs **with exit code 0** (the wrapper's normal end), and **`Config.ClaudeReapWitness`**, a check from **outside the container** (the daemon, never the container), says no process of the run is left. Anything less is `Exit{Unknown: true}` and a group that is not empty: the runner keeps the guard held. **The witness is not built** (W4 DESIGN-QUESTION 9 (task #1166/#1173)). Of the conditions, **only the witness is independent**: a same-uid child that may `ptrace` its parent can force both the marker and the wrapper's exit 0 (review #1174 N1, reproduced outside a container, UNVERIFIED inside one), so the marker and the exit code are necessary and never a substitute for the witness: without it no run in a container is ever proven reaped, so every run ends `unknown` with the guard held, which is U4's "does not ship" outcome made explicit rather than an overclaim. After a proven reap a signal is refused. `ClaudeSpawner` asserts the rootless daemon (`/info`) before the first exec (F7). The exec target is the workspace's own container **by construction** (the name is built from the known ID; the allowlist checks only the shape, F6).
- **The sandbox check (U6).** Every Spec whose argv does not say `--permission-mode default` exactly once (the single-user profile) is the worker profile or its create: before it starts, the wrapper's `probe-sandbox` runs in the container (bubblewrap must build its namespaces with `--unshare-all` and `socat` must be there) and the run starts only if the probe printed exactly `cirak-ws-run: sandbox active` and exited 0; otherwise `FORBIDDEN workspace_sandbox`, and the probe is the only exec.
- **settings.json (7.3).** `<state_dir>/<id>/claude/settings.json` is bind-mounted **read-only** over the config directory's own; `PinDirs` makes it (the Bridge's, the group `cirak-wsx`, 0640, a regular file, never through a link) and only verifies one that exists.
- **DESIGN-QUESTIONs (task #1166).** (1) **Getting the wrapper into the image**: a fixed path (`/usr/local/bin/cirak-ws-run`, and `claude` at `/usr/local/bin/claude`) the image's builder must provide; nothing checks the image for it (W7, or an image-inspect check). (2) **The framed stream refines U4 (a)'s "stop request on its stdin"**: frames instead of a line, so the child's own stdin and the stop requests share the one stream. (3) **The image's `ENV` and `HOSTNAME`**: the daemon adds them to an exec's environment, so the child's environment is the Spec's plus the image's (UNVERIFIED live; the wrapper could clear them). (4) **`Pid()`** is the exec inspect's pid, a pid of the daemon's namespace: the runner's single-writer scan (which excludes the Bridge's own children by pid) does not see processes in the container at all, and a scan of the container is not built. (5) **Rewriting settings.json**: a bind mount of a file pins its inode, so the Bridge must rewrite the pinned file **in place**; a write by rename would leave the container on the old file (the runner's `PinConfig` writes the worker's file today; Docker mode must not rename). (6) **The probe is a subset of ADR-035 S4**: bubblewrap's namespaces and socat; seccomp and the symlink-escape probes in the container are W7's live evidence. (7) **The single-user test** (`--permission-mode default`) decides who is probed; a new profile must be added to it explicitly. (8) **The start has no deadline** on the Bridge's side: a daemon that never ends the stream leaves `Wait` waiting (the runner's escalation still ends with the guard held, never released). (9) **The reap witness (review #1171 F1 and F2, review #1174 N1: it must be the only independent condition, nothing inside the container can replace it; owner: the maintainer).** What may witness, from outside the container, that nothing of a run is left: (a) the container stop of U4 (b) with `max_sessions: 1` (a stopped container has no process at all, `setsid` descendants included, F2); (b) the daemon's process list of the container (`GET /containers/{name}/top`, a new allowlist entry), attributing processes to the run; (c) the workspace agent of U4 (c). Until one is chosen and built, `ClaudeReapWitness` is nil and the guard of every Docker run stays held. Opinion of the reviewer (A, #1171), quoted, not decided: an independent exec or the container stop. (10) **Host paths in the Spec (review #1171 F4, owner: the maintainer).** `mapSpec` maps only `CLAUDE_CONFIG_DIR` and `Dir`; the runner's closed environment and argv also carry host paths that do not exist in the container: `HOME`, `TMPDIR`, `GOTMPDIR`, `GH_CONFIG_DIR`, `GIT_CONFIG_GLOBAL`, `GOCACHE`, `GOMODCACHE`, the `--resume` transcript path, the `--settings` allow directories, and a single-user Spec without `CLAUDE_CONFIG_DIR` leaves the CLI on its default directory, not `/home/ws/.claude`. It fails closed (a wrong path grants nothing), but a real worker run needs a mapping rule (or a container-side profile), which is not decided here. A's opinions on DQ3 (it matters more than UNVERIFIED suggests), DQ5 and DQ8 (real) are noted, not decided. (11) **The probe's bubblewrap** is ended by os/exec's `WaitDelay` (a kill) if it hangs past the probe's 30 s and the SIGTERM; the run's child is never killed (F8).

**As built (W5, task #1175).** The workspace lifecycle of sections 6.1 to 6.3, package `internal/workspace/wslife`, plus `Provider.Attached` in the Docker provider and the `workspace_transition` tool of the attempt writer (`internal/audit`). Tested against **fakes only** (a fake provider, fake evidence, a fake source of the export; the Docker side against the fake daemon); **wired in the Bridge by WIRE-1f (task #1588) for idle stop and autostart only: dormancy and delete stay off, since the manager is given no Source, Sessions or Deleter**. It **never deletes**: the interface it drives has no delete and no record is removed, and a test reads the package's own sources (type-checked) and fails on any removal, truncation, rename or raw system call other than the export's two, on an `os.OpenFile` whose flag is not written from the named flags, and on any import outside an allowlist, so a removal cannot be reached through another package (reviews #1179 F3, #1182 G3, #1184 H3; it does not see a function value that a package outside `wslife` hands in at run time: the package's `Deps` are interfaces with no delete).
- **Idle stop (`idle_stop_minutes`).** `Manager.Tick` stops a running workspace when nothing of Cirak's own evidence holds it for the configured minutes since the later of its record's last change and the last activity. It is held by an execution `running`, `submitting` or `waiting_for_permission`, **an `unknown` execution**, **a held guard**, **an attached human**, and by evidence that cannot be read: a missing `Evidence` or `Humans` source means no stop, never "idle". The daemon is asked (a record that says running is not enough). An attached human is any exec instance of the container that the runner did not start: `Provider.Attached` lists the container's `ExecIDs` (container inspect), drops the runner's own (the spawner records the ids it starts and forgets them when the stream ends), and counts each other instance that still runs (an instance it cannot inspect counts; more than 64 block uninspected). A daemon whose inspect has no `ExecIDs` key is **unreliable**: `reliable` is false and nothing is stopped automatically. The same evidence blocks every later transition. The evidence is read again after the intent line, just before the stop: a workspace that became busy in between is not stopped (the outcome line is `failed` with the reason `became_busy`). More than 64 foreign exec instances block without being inspected, finished ones included (fail closed: a workspace that ran that many stays up until the daemon forgets them). The own-exec set is per `Provider` instance: a spawner and a lifecycle built on two `Provider`s count the runner's execs as humans (fail closed).
- **Autostart (`workspace_start_per_hour`).** `Manager.Prompt(ctx, id, send)`: a stopped workspace is started (an in-memory sliding hour, capped; over the cap is `UPSTREAM workspace_quota` with no start), must pass the injected health check within 60 s, and only then is `send` called; otherwise `UPSTREAM workspace_unavailable`, **the compute is stopped first** (6.1: a failed workspace's compute is down), the record is then written `failed`, and **no prompt is sent** (also when no health check is configured); the outcome line's reason is `health_failed_busy` when the workspace was already running and something holds it (an attached human, an execution, a guard, unreadable evidence: **nothing is stopped and nothing is sent**, review #1182 G2), `health_failed_compute_up` when that stop failed too, `record_failed` when the record could not be written, else `health_failed`. A workspace that is not proven healthy (its record says stopped while the daemon says running, or a failed health check left the compute up or the record unwritten) is health-checked before any prompt: no path reaches `send` without a passed check or a record that says running (review #1179 F1); the mark is in memory (DESIGN-QUESTION 14). Prompts to one workspace are serialised, so concurrent prompts start it once. A dormant workspace answers `FORBIDDEN` with the reason `workspace_dormant` (a constant of `wslife`: the reason is not in `internal/workspace`); a failed, creating, unknown or deleted one `workspace_unavailable`. `Manager.Wake` is the manual activation of a dormant workspace (sessions unarchived, started, healthy), not counted against the cap.
- **Dormant and the export.** A workspace stopped for `dormant_after_days` (off at 0) whose evidence is idle goes dormant only through `Export`: the files go to `<artifact_dir>/<id>/<UTC timestamp>/` (0700, files 0600, **owned by the Bridge**: the artifact directory and every ancestor up to `/` must be real directories of the Bridge or root that neither the group nor others can write (a sticky one like `/tmp` is accepted), and `Verify` checks the modes and the owner too, review #1179 F4; made in `<timestamp>`+`.partial` (a `.partial` directory) and renamed when complete; a failed one is removed, a finished one is never touched again), with a `manifest.json` listing every file's size and **SHA-256** and a **`not_kept`** list (ignored files, stashes with their count, the reflog, local git configuration and hooks, caches and build outputs). The **receipt** is the manifest's SHA-256, recorded as `<timestamp>:<sha>`. The bound `artifact_max_bytes` counts the items and the manifest and cuts an item off while it streams; **an export over the bound fails and the workspace stays stopped, never dormant**. `Verify` re-reads the export (the manifest against the receipt, every file's size and hash, nothing else in the directory, no link) and runs **before** the sessions are archived. Order: export, verify, archive the sessions (ADR-022), record `dormant`. A dormant attempt that fails after a verified export leaves **one pending export** per workspace (in memory): the next attempt re-verifies it and reuses it instead of exporting again, one that no longer verifies is never trusted or reused (it is not deleted), and an export that did not verify is not made again in this process (review #1179 F2). **A pending export is valid for one stopped period only (review #1182 G1):** it is bound to the record's last change and the manager forgets it (and the "did not verify" mark) at every start (autostart, a health recheck, `Wake`), so **a pending export is never reused after a start the manager makes or a change its record shows**: a workspace that ran again gets a new export, and the receipt of a later dormant names an export that holds what the workspace did, **except when the workspace was started and stopped behind the manager's back with its record untouched** (on the daemon: a `docker start`, an attach): the manager does not see that, and the pending export is then reused (review #1184 H1; DESIGN-QUESTION 13). A failure at any step is one outcome line with a closed reason (`export_over_bound`, `export_failed`, `export_unverified`, `archive_failed`, `record_failed`) and leaves the workspace stopped.
- **Candidates for delete (W6's input).** `Manager.Candidates` reports, writes nothing and deletes nothing: only a dormant workspace older than `delete_after_days` (off at 0), eligible only with a receipt, an export that re-verifies now, **no stashes (a workspace with stashes is never deleted automatically, it is reported with the reason `stashes`)** and every session archived.
- **Audit (`workspace_transition`).** Every transition writes **one intent line** (phase `attempt`, before the transition, **fail closed**: if it cannot be written nothing runs) and one outcome line (`result`, `done` or `failed`, with a closed reason and, for an export, file and byte counts); a refused start is one `refused` line: **only a refused start writes a `refused` line**, a prompt refused for a dormant workspace and a refused `Wake` write none (review #1179 F7). Wiring rule (F5): every execution start on a workspace **must go through `Manager.Prompt`** (or hold the same per-workspace lock), because the idle stop reads its evidence under that lock. Same writer, journal and latch as the permission and delete lines; no path, title or error text can reach a line.
- **DESIGN-QUESTIONs (task #1175).** (1) **Dormant here leaves the container stopped: compute is not removed** (the engine has no delete; removal is W6); the record, the export, the archived sessions and the audit say dormant. (2) The sources are interfaces: `Evidence` (executions, guard, last activity), `Sessions` (ADR-022 archive and unarchive with `archive_per_hour` and one audit line per session) and the health check have **no production adapter** yet. (3) The real `Source` of the export (git bundle, diff, tar of untracked files, transcripts, OpenCode sessions through `read_session_history`, `export_paths`) runs in the workspace through the provider's exec and is **not built**; only the directory, manifest, bound and verification are. (4) Whether the daemon's container inspect lists exec instances reliably is UNVERIFIED (U4, W7); "idle stop is off for templates that allow attach" is not a separate switch here. (5) The receipt format `<timestamp>:<sha>` in the record's `Receipt` field is this slice's choice. (6) A failed dormant attempt is tried again at the next `Tick` (no back-off), so an export over the bound is re-made each time. (7) One intent line and one outcome line per transition is a reading of "one audit line" through ADR-036's phases. (8) The disk monitor of W2's DESIGN-QUESTION 8 (`disk_quota`) is not in the W5 row and is not built. (9) The start cap is memory-only (a Bridge restart resets it). (10) The manual `cirak admin workspace wake` command is not added; `Manager.Wake` is the function it will call. (11) **The pending export is kept in memory and is valid for one stopped period (a start or a change of the record ends it) (review #1179 F2, task #1181; the alternative is a back-off, and DESIGN-QUESTION 6 is not decided).** A Bridge restart forgets it (one more export per restart), an export that did not verify blocks the automatic dormant attempts of that workspace until a restart, and finding a pending export by scanning the artifact directory is not possible without its receipt: which of these, or a back-off, is the maintainer's. (12) A failed workspace whose compute could not be stopped (`health_failed_compute_up`) is not retried by `Tick` (it looks at running and stopped records only): an operator stops it. (13) **The pending export is tied to the record and to the manager's own starts, not to the daemon** (review #1184 H1): a workspace that is started, worked in and stopped on the daemon with the record untouched keeps its pending export, and the next dormant takes it, so its receipt names an export that lacks that work. Tying it to the container's own start and finish times (container inspect) would close it and needs the daemon; or the limit stays and is documented here: which of these is the maintainer's. (14) **The not-proven-healthy mark is memory-only** (review #1182, nit): after a failed health check, a failed stop and a record that could not be written, a Bridge restart forgets the mark and the record may still say running, so the first prompt after the restart is not health-checked first; which of a persisted mark or a health check at the first prompt after a restart is the maintainer's.

**As built (W6, task #1187).** Delete of a provider-created workspace, **default off** (D67 Q2), against a **fake daemon** only; **not used by the Bridge yet** (nothing wires a `Deleter` or a `DeleteConfig`). Three parts: the Docker provider's `Delete` and the engine's two removals (`internal/workspace/docker`), the lifecycle's explicit and timed delete (`internal/workspace/wslife`), and `delete` as a transition of the `workspace_transition` audit tool.
- **Off.** `docker.Config.Delete` (a `DeleteConfig`) is nil by default: `Delete` answers `FORBIDDEN` with the reason `workspace_delete_off` and sends and removes nothing. In `wslife`, a Manager without a `Deleter` refuses the same way and its timed delete does nothing; the timed delete also needs `delete_after_days` (off at 0). **The provider never deletes a host workspace** (the host provider's `Delete` refuses `host_workspace` as before, and the Manager refuses a host or unset kind with that reason before it asks anyone): **the Manager never deletes a host workspace** either. There is no path from the assistant or a worker: no MCP tool names a workspace delete, and a guard test asks the go tool for the **whole import graph** (`go list -deps`, for linux and darwin, each with and without the `live` tag) of `internal/mcp`, `mcpclient`, `adapters`, `execution`, `console`, `dashboard`, `admin`, `permissioncore` and `overlay`, and fails if any of them depends, **directly or through any other package** (a shim imported from one of them is found: the test shows it with virtual files, one shim at a time, for every guarded package that can host an import, a shim that exists only for darwin or only under `live` included), on `internal/workspace/docker`, `wslife`, `ocroute` or `wsrun` (reviews #1190 P2-2, #1192 P3-1 and P3-2). `adapters` and `execution` cannot host such an import (the stack is built on them, so it would be a cycle); the test fails if that stops being true. What it does **not** see is a function value handed over at run time by `cmd/cirak` (a `Deleter` passed into a guarded package): no wiring exists, and the operator's switch for it is DESIGN-QUESTION 2. **Wiring rule:** when a wiring is built, a test in `cmd/cirak` must pin that a `Deleter` is handed over only by the operator's explicit configuration (review #1190 P2-2).
- **The receipt.** `Receipt.Ref` is `<timestamp>:<manifest SHA-256>`, which must be exactly the record's own `Receipt` (made by the W5 export); a receipt of another ID or kind, not exported, with no or another ref, or a record with no receipt is `FORBIDDEN` with the reason `workspace_receipt`. Only a `dormant` workspace whose containers the daemon does not run is deleted (`workspace_not_dormant`).
- **It re-verifies at delete time.** `wslife.Verify` runs on the export in `DeleteConfig.ArtifactDir` (the manifest against the receipt, every file's hash, size, mode and owner, nothing else in the directory): a change is `workspace_export_unverified`; an export that lists stashes is `workspace_has_stashes` (a workspace with stashes is never deleted). The Manager adds what the provider cannot see: every session archived, and the same evidence as an idle stop (an `unknown` execution, a held guard, an attached human, unreadable evidence: `workspace_busy`).
- **The removal.** Checks first (the workspace directory is a real directory of the Bridge, else `workspace_ownership`; a directory that cannot be looked at, any `Lstat` error other than "does not exist", is `workspace_storage`; all before anything is removed, review #1190 P2-1), then, with **no query at all (never forced, no volume)**: `DELETE /containers/{name}` for the proxy and then the harness container, `DELETE /networks/{name}` for the egress and then the workspace network (the allowlist admits exactly these two, for a workspace's own names), then `<state_dir>/<id>` through `FS.RemoveAll`, then the record `deleted`. A 404 is not an error and neither is a storage directory that is already gone ("does not exist"), so a half-done delete is repeated by the same call; a daemon error is `workspace_unavailable`, a storage error `workspace_storage`, neither with the cause, and the record stays dormant. In every case **the export is never deleted**: `ArtifactDir` is only read, and it may not be, lie inside or contain the state directory.
- **A deleted record is a tombstone**: it stays in `workspaces.json` with its receipt and takes no slot of `max_workspaces`.
- **Audit.** One intent line before the removal and one outcome line after it (`delete_manual` or `delete_after_days`; `delete_failed` on a failure), and one `refused` line per refused explicit delete with its closed reason; the timed sweep writes nothing for a workspace it does not delete. The intent line is fail closed.
- **DESIGN-QUESTIONs (task #1187).** (1) **Removing `<state_dir>/<id>` is UNVERIFIED on a real host:** the files of `work/`, `claude/` and `opencode/` are made by the container's user (a rootless subuid), and the Bridge can remove them only through the group's write bit on the 2770 directories and the modes of what is nested; a failure is `workspace_storage`, leaves the compute removed and the record dormant, and the call is repeatable. Removing through the daemon instead is a different design. (2) **The operator's switch** for the explicit delete is only that the wiring gives a `Deleter` (and the provider a `DeleteConfig`); no configuration key is added, and which key that is is the maintainer's. (3) Tombstones are never pruned. (4) The Docker `Archive` is not built, so the receipt is the record's own export reference (W5), carried in `Receipt.Ref`. (5) The artifact directory's nesting check is lexical (links are not resolved). (6) The timed delete runs inside `Tick` after the idle and dormant pass and has no rate cap of its own (ADR-036's `delete_per_hour` is for native sessions). (7) The overlay's archived-session records of a deleted workspace are not removed. (8) The provider has no lock of its own: a direct `Delete` racing a `Start` is the wiring's to serialise (the Manager does, per workspace).

**Review roll-up (task #1149).** Contract points the reviews of W0 and W1 left open, recorded here as they are today (none is decided by this note):
- **An unknown ID on the host provider** (#1140 P3-3). `Start` and `Stop` check only the shape of the ID and do nothing, and `Status` of a never-created ID reads `unknown` from `Status`; `Archive`, `OpenCode` and
  `ClaudeSpawner` refuse it (`FORBIDDEN workspace_unknown`). That is harmless for no-ops. A provider that acts (W2) must refuse an unknown ID: an open point of its contract.
- **No deadline inside the provider** (#1140 P3-4). Every call uses the caller's context and passes it to the injected `CheckRoot`; the per-call deadline of section 4.1 is the wiring's to set.
- **The credential is a reference** (#1140 P3-1). `HostConfig.OpenCodeCredential` and `Endpoint.Credential` hold a reference and nothing else, with no check of its form (an absolute file path or a narrow name is the
  open choice); a test refuses any field of these types that is named for a secret itself.
- **State directory and overlay directory** (#1146 P3-2). `workspace.state_dir` and `CIRAK_OVERLAY_DIR` are not checked to differ, and both take `overlay.lock`: W2 refuses or allows the same directory explicitly.
- **Key matching of the overlay state files** (#1146 P3-1). `workspaces.json`, `deleted.json` and `unarchived.json` are read with `encoding/json`, which matches keys case-insensitively: a miscased key is accepted, and
  a record that holds both `id` and `ID` is accepted and the last one wins (the exact duplicate check does not see it). The templates file is stricter (it refuses both). A fix for the three files is a behaviour change and is a maintainer question.

**Review roll-up 2 (task #1176).** What the reviews of W2 (#1161: #1162, #1164), W3 (#1167: #1169, #1172) and W4 (#1168: #1171, #1174) left open, each as fixed, dropped (with the reason) or an open DESIGN-QUESTION for the maintainer. Nothing here changes a behaviour, a contract or a security boundary; those are questions, not fixes.
- **W2 (#1161).** #1162 F1 to F6: fixed in the PR (`a4e26cf`, re-reviewed in #1164). **#1164 G1 (P3) → DESIGN-QUESTION:** `SecretInside` accepts a path under the container-writable `work/` and `claude/` directories, where a planted link could make the daemon bind another file. For a template with OpenCode, W3 mounts only `<state_dir>/<id>/opencode.password` (made by the Bridge, `Nlink` 1), so it is closed there; for a template without OpenCode the W2 `SecretPath` hook still takes any path `SecretInside` accepts. Narrowing it (only `<id>/opencode.password`, never through a link) tightens a security boundary and is the maintainer's call. **Decided D72 item 3 and built (task #1202): `SecretInside` refuses a path at or inside `work/` and `claude/`** (a path whose first component under `<state_dir>/<id>/` is exactly `work` or `claude`; a name that only starts with them, like `work.password`, is not refused), so `Create` answers `FORBIDDEN workspace_ownership` before anything is made. **#1164 G2 (P3) → DESIGN-QUESTION:** a nameless orphan is reported with its container name as `ID`, which can look like a valid workspace ID (two entries with one ID in `List`); a distinct prefix or a separate name field changes the `Workspace` contract. **Decided D72 item 3 and built (task #1202): the orphan's name is validated against the workspace ID format**: a name that has that shape is reported as `container:<name>` (`OrphanPrefix`; the sanitized name never has a colon, so the result is never a workspace ID and never another orphan's name); any other name is reported as before.
- **W3 (#1167).** #1169 F1, F2, F3, F5 and F6: fixed in the PR (`199004b`, re-reviewed in #1172); #1169 F4 is W3 DESIGN-QUESTION 11 (task #1165). **#1172 R1 (P3) → DESIGN-QUESTION:** between `OpenCode`'s inspect and `ensureForwarder` a `Stop` can stop the container and close the forwarder, and the late `ensureForwarder` then opens a new one for a stopped workspace; it is fail-closed (its upstream dial fails, nothing leaks), and re-checking the state under the forwarder lock would change the provider's behaviour. **Decided D72 item 3 and built as a pin (task #1202): it stays fail-closed.** A test makes the race (a whole `Stop` between the inspect and `ensureForwarder`) and pins the outcome: `OpenCode` answers with an endpoint, the late forwarder's dial goes to the stopped workspace's upstream and fails (nothing passes; this rests on the production `Upstream` failing for a stopped container, W3 DESIGN-QUESTION 1), and the next `Stop` closes the stray forwarder. **#1172 A3 → dropped:** the "close outside the lock" mutant is an equivalent mutant once `Close` is inode-aware and `Stop` closes a second time (both reviewers agree).
- **W4 (#1168).** #1171 F1: fixed (`bc1c49b`, the advisory marker and the witness); F2: documented (the proof is group-only, covered by option (a) of W4 DESIGN-QUESTION 9); F3, F5 and F7: fixed (`bc1c49b`, `fd276cf`); F4: W4 DESIGN-QUESTION 10; F6: documented (the "by construction" sentence of the proof point above); F8: W4 DESIGN-QUESTION 11. **#1174 N1 (P3) → fixed here (wording):** the marker and the wrapper's exit 0 can both be forced by a same-uid child that may `ptrace` its parent, so **only the witness is independent** (the proof point, W4 DESIGN-QUESTION 9, the contract and the code comment say so). **#1174 N2 → dropped: already pinned:** the "a witness that sees something left is ignored" mutant is killed by the busy witness case of `TestWithoutAWitnessTheGuardIsNeverReleased` (re-run on `205e5ce` for this roll-up). **#1174 N3 (nit) → DESIGN-QUESTION:** `Wait` holds the child's lock while it asks the witness (one 60 s context with the inspect), so `Signal` and `GroupEmpty` wait meanwhile; fail-closed, and moving the call out of the lock changes the child's behaviour, for whoever builds the witness to settle. **Decided D72 item 3 and built (task #1202): `Wait` releases the child's lock before it asks the daemon and the witness**, so `Signal` and `GroupEmpty` do not wait for a slow witness; `GroupEmpty` stays false and the exit `Unknown` until the whole proof is in, and a second `Wait` waits for the first one's proof and returns its answer (a `-race` test with a witness that blocks). **#1174 N4 (nit) → fixed here:** the W3 and W4 lists both number their questions (9) to (11); the W4 ones are named W4 DESIGN-QUESTION 9 (task #1166/#1173) and so on. **#1174 N5 (nit) → recorded:** the exit code on release is the marker's text, which the child could write; the runner uses it for the audit only, and the release itself rests on the witness.

### 4.3 How the adapters run inside a workspace

**OpenCode: one server per workspace** (Q4).
- The workspace's container runs `opencode serve` (exact command pinned in W3, U2) on the workspace network only, never on a
  host port.
- The Bridge generates a random password per workspace and stores it in `workspace.state_dir/<id>/opencode.password` (mode
  0600, owned by the Bridge user). It is given to the container as a mounted secret file, never as an argument or a label.
- The adapter today holds one client (R1). W3 changes it to a **client per endpoint**, keyed by workspace. A session's
  workspace comes from `workspaces.json` (section 6.4), never from a tool argument.
- Session IDs keep their shape (`opencode:ses_…`). Discovery is the union of the host server (host roots) and every running
  workspace's server, under the existing discovery deadline and caps. A stopped workspace's sessions are listed from the last
  catalog snapshot with `state: "stopped"` and are not read natively until the workspace starts.

**Claude: the runner's Spawner runs inside the workspace.**
- R2 already isolates the spawn behind `Spawner`. The Docker provider's `ClaudeSpawner` starts the same `Spec` through the
  Engine API's exec (U4) in the workspace container, with the same closed environment, `Dir` mapped to the in-container path,
  and the stdin/stdout stream the runner already speaks.
- The Claude config directory and the Bridge's history store for that workspace are **host directories bind-mounted** into
  the container (`<state_dir>/<id>/claude`). The adapter's discovery, admission and history (R4) keep reading the host
  path, unchanged. U3 pins that the transcripts land there.
- **Stopping the child** is U4's stop path: the in-container wrapper (U4 (a)), a one-session container stop (U4 (b)) or the
  agent (U4 (c)). Without one of them, Claude does not run in Docker mode.
- **Inside the container,** `CLAUDE_CONFIG_DIR` is set to `/home/ws/.claude`, the bind target of `<state_dir>/<id>/claude`
  (7.3). The Bridge's host-side readers use the host path. U3 pins that the CLI honours the variable there.
- The ADR-035 worker profile and sandbox are **intended** to apply inside the container as the inner bound, with the container
  as the outer one. That is not established: U6 decides it, and the worker profile does not ship in Docker mode without it.

**What a workspace never gets:** the Bridge's token, the console gate secret, the Docker socket, the host network, another
workspace's directory, or ADR-033's read token (the clone stays on the host, R5).

## 5. Template model (S-W1)

A template is a named, strict JSON object in `workspace.templates_file`. It has the same file rules as the config file
(CONTRACTS "Strict file": at most 1 MiB, no unknown or duplicate key, absolute clean paths, owned by the process user, mode
0600).

```json
{
  "formatVersion": 1,
  "templates": {
    "go-worker": {
      "image": "registry.example/cirak-ws-go@sha256:<64 hex>",
      "harnesses": ["claudecode", "opencode"],
      "cpus": 2, "memory_mib": 4096, "pids": 1024, "disk_gib": 20,
      "egress": ["github.com", "api.github.com", "codeload.github.com", "proxy.golang.org", "sum.golang.org"],
      "secrets": { "gh_dir": "worker", "claude_config_dir": "worker" }
    }
  }
}
```

- **Image pinned by digest.** A reference without `@sha256:` is refused at load. The image contains the pinned harness
  versions (OpenCode 1.19.x, Claude CLI 2.1.333 or the then-pinned version, the Go toolchain). The Bridge never pulls a tag.
  How images are built and recorded is section 10.3.
- **Resources.** `cpus`, `memory_mib`, `pids` and `disk_gib` are required, with upper bounds in code (8 CPUs, 32 GiB,
  4096 pids, 200 GiB). There are no defaults: an operator states them.
- **Egress allowlist.** The default is ADR-035 Q8's list (D61 took that recommendation). Section 7.4 says how it is enforced.
- **Secrets are file references, per worker.** `"worker"` means "the directory ADR-035 assigns to this workspace's worker":
  - `gh_dir`: `<lifecycle root>/.gh/<w>` (ADR-035 Q3), mounted read-only;
  - `claude_config_dir`: the per-worker `CLAUDE_CONFIG_DIR` (ADR-035 Q7 (a), D61), mounted read-write because the CLI
    writes its transcripts and settings there.

  A template can name only these keys. A template naming a path outside the operator's secret directories is refused.
- **Git credentials.** ADR-033's clone stays a host subprocess and writes into the workspace's host directory before the
  first start. The read token never enters a workspace. A worker's push credential is `gh_dir` above, only for templates
  that name it.

## 6. Lifecycle and retention

### 6.1 States

| State | Compute | Storage | Sessions | Entered when |
|---|---|---|---|---|
| running | up | kept | live | create, or a `send_prompt` to a stopped workspace (autostart, section 6.2) |
| stopped | down | kept | listed, native reads wait for start | no execution and no attached human for `idle_stop_minutes` |
| dormant | removed | kept (volume or PVC) | **overlay-archived** (ADR-022) | stopped for `dormant_after_days`, after a verified artifact export |
| deleted | removed | **removed** | gone natively (their store was in the volume) | dormant for `delete_after_days` **and** the operator turned it on (D67 Q2) |
| failed | down | kept | listed | a start or health check failed; never auto-deleted (X4: Coder stops, it does not delete) |

"Idle" uses Cirak's own evidence: no Bridge execution `running`, `submitting`, `waiting_for_permission` or `unknown` in any
session of the workspace, no held guard, and **no attached human**.
- **The signal for an attached human** (review #1035 A P3-7): any exec instance in the workspace container that the runner did
  not start. The provider lists the container's exec instances (container inspect) and compares them with the runner's own.
- Any other running exec means "a human is attached", for example ADR-037's attach once it is extended to workspaces (section
  14). It blocks stop and every later transition.
- Whether the inspect call lists exec instances reliably on the pinned daemon is part of U4. If it does not, the workspace is
  never stopped automatically while the console reports an open attach, and idle stop is off for templates that allow attach. An `unknown` execution blocks every transition, as it blocks archive today. The
activity bump of X1 is "any new execution resets the idle clock".

### 6.2 Transitions

- **Stop** is automatic and reversible. **Start** is automatic on `send_prompt` to a stopped workspace's session. It is
  counted against a new `workspace_start_per_hour` cap, and the start must report healthy within 60 s before the prompt is
  sent; otherwise the call answers `UPSTREAM_FAILURE workspace_unavailable` and **no prompt is sent**.
- **Dormant** is automatic and reversible only by hand: `cirak admin workspace wake <id>` unarchives and starts it (X2:
  "must be manually activated"). A `send_prompt` to a dormant workspace answers `FORBIDDEN workspace_dormant`.
- **Delete** is never automatic unless the operator turns it on (D67 Q2, default off). When on, it runs only for a workspace whose Archive receipt exists,
  whose export re-verifies (hashes) at delete time, and which has no session that is not archived.
- Every transition writes one audit line through the attempt writer (ADR-036 guard 11 generalisation), with a closed reason.

### 6.3 Artifact export ("persisted to host storage")

Archive writes to `workspace.artifact_dir/<id>/<UTC timestamp>/`, owned by the Bridge user, mode 0700:
- **diffs:** `git bundle` of every branch and a `git diff` of the working tree. These run **in the workspace** (its own git, its
  own config) through the provider's exec, never as a Bridge-host git over the workspace's files (ADR-023 F1: the Bridge runs
  no git over agent-writable content);
- **transcripts:** the Claude transcripts (already on the host, R4) are copied; OpenCode sessions are exported through the
  Bridge's existing read path (`read_session_history`, all pages, bounded), written as JSON;
- **reports:** files the template lists under `export_paths` (for example `docs/evidence/`), copied from the volume, bounded
  by size and count, no symlink followed;
- **untracked work:** a bounded tar of the untracked, non-ignored files of the working tree (`git ls-files --others
  --exclude-standard`, run in the workspace);
- **manifest:** `manifest.json` with every file's size and SHA-256, **and a `not_kept` list** naming what the export does not
  contain: ignored files, stashes (`git stash list` count), the reflog, local git configuration and hooks, caches and build
  outputs (review #1035 A P3-8). The receipt is the manifest's hash, so a later delete is always against a known list of what
  is lost. A workspace with stashes is never deleted automatically; it is reported instead.

The export is bounded (`artifact_max_bytes`, default 2 GiB per workspace). An export over the bound fails the Archive, and the
workspace stays stopped, never dormant. Exports are **never deleted by a timer**: they are the record of the work.

### 6.4 State file

`workspace.state_dir/workspaces.json`: workspace ID, template, root, worker, state, timestamps, receipt. It follows ADR-036's
rule for `deleted.json` (R8): a **separate** strict file, version 1, with the overlay's lock, atomic rename, fsync and bounds. An
older binary ignores it, so a rollback keeps host mode working. A file that is unreadable or corrupt refuses every workspace
operation (fail closed) and leaves host roots unaffected.

### 6.5 Mapping to ADR-022 and ADR-036

| D64 step | Cirak mechanism |
|---|---|
| idle → stop | new; compute only, sessions untouched |
| dormant: "session archived" | ADR-022 `archive_session` semantics through the same overlay and `archive_per_hour`; one audit line per session |
| dormant: "artifacts persisted" | section 6.3 |
| delete after N days | **storage removal of a provider-created workspace**. The native sessions disappear with the volume, **without** an ADR-036 `delete_session` call per session. This is the conflict of Q2 |

ADR-036's guards (archive-first window, typed confirmation, `delete_per_hour`) protect **one** explicit native delete. A
workspace delete is a different operation: it removes a container-owned volume after a verified export. D67 Q2 allows it for provider-created workspaces,
and ADR-036 section 7 carries the amendment that says which rule governs which.

### 6.6 Configuration keys and defaults

| Key | Where | Default | Range |
|---|---|---|---|
| `workspace.provider` | config | `host` | `host`, `docker`, `kubernetes` (`kubernetes` opened by K8S-6, ADR-038 A16 section 7) |
| `workspace.templates_file` | config | none | absolute path; required unless `host` |
| `workspace.state_dir` | config | none | absolute path; required unless `host` |
| `workspace.artifact_dir` | config | none | absolute path; required unless `host` |
| `workspace.docker.host` | config | none | `unix://` path of the **rootless** daemon's socket (section 7.1) |
| `template` | lifecycle root | none | a template name; only with a non-host provider |
| `idle_stop_minutes` | lifecycle file; a format 2 template's own `lifecycle.idle_stop_minutes` wins for its workspaces (task #2193) | 60 | 10 to 1440 |
| `dormant_after_days` | lifecycle file | 14 when set (**off** unless the operator sets it, per D67 Q2 and ADR-036 section 7's opt-in rule) | 1 to 365 (14 matches ADR-036's recommended auto-archive) |
| `delete_after_days` | lifecycle file | **off** | 7 to 365; allowed by D67 Q2 for provider-created workspaces only; 30 when on |
| `max_workspaces` | lifecycle file | 8 | 1 to 64 (running plus stopped) |
| `workspace_create_per_hour` / `workspace_start_per_hour` | lifecycle file | 5 / 20 | 1 to 100 |
| `artifact_max_bytes` | lifecycle file | 2 GiB | 1 MiB to 50 GiB |

## 7. Docker mode

### 7.1 Which daemon (Q1)

- The host's Docker daemon runs the **Swarm** and Traefik (R7). It is a rootful daemon. Access to its socket is
  root-equivalent (D3), and `userns-remap` does not change that: "the Docker daemon still runs as root" (D2).
- **Recommendation: a separate rootless daemon** (D1) under a dedicated user, `cirak-ws`, for workspaces only. The Bridge is
  given that daemon's socket and **never** the rootful one. `workspace.docker.host` is refused at startup when the socket is
  owned by root or is `/var/run/docker.sock`.
- Consequence: a container escape lands as `cirak-ws` (or a subordinate uid of it), not as root and not as `cirak`. This is
  stronger than today's host mode, where a harness *is* `cirak`. The ADR-035 follow-up "a dedicated OS user per worker" is
  then one `cirak-ws` daemon per worker, if the maintainer wants that later.
- **Files across the boundary.** The Bridge (`cirak`) must read the bind-mounted Claude directory (4.3) and write the
  initial clone. W2 pins the ownership:
  - a **dedicated** group, `cirak-wsx`, whose only members are `cirak` and `cirak-ws`, with mode 2770 directories (or an ACL); **superseded by D103 (task #1659, "As built (W7-ACL)" at the end of this page): named access-list entries, no group**;
  - never `cirak`'s primary group, because an escape would then read every group-readable file of the Bridge's account;
  - never world-readable.

  The per-worker `claude/` directory is writable (the CLI writes transcripts there). The Cirak-pinned user-scope
  `settings.json` of ADR-035 Q7 (a) is therefore **bind-mounted read-only over** `claude/settings.json`, so the worker
  cannot rewrite its own settings. The pinned file itself lives outside `claude/` in a 0700 directory of the Bridge user,
  keeping ADR-032's private-chain rule.
- **Host-mode harnesses hold the same key** (review #1035 A P2-1). The Bridge's uid can reach everything the workspace plane
  needs:
  - the daemon socket;
  - `state_dir`, `artifact_dir` and `templates_file`;
  - every worker's `gh_dir` and `claude/` directory.

  Every harness that still runs in **host mode** has that same uid: the Claude children and the shared OpenCode server. An
  injected host-mode harness can therefore drive the daemon (create a container mounting any path `cirak-ws` can read) and read
  every workspace's tokens, logins and exports.
  - **The isolation of Docker mode holds against a container.** It holds against another worker only once **no
    write-capable harness runs as the Bridge's uid**: the end of the migration (section 11, ADR-035 Q10).
  - **Until then,** the socket path, `state_dir`, `artifact_dir`, `templates_file` and every secret directory are added to
    the deny list of every host-mode Claude worker (ADR-035 3.4: permission rules **and** sandbox).
  - **OpenCode in host mode has no sandbox** to enforce such a list. D67 Q6 (c) closes it by moving the host OpenCode server to a **separate OS user** that is not in
    `cirak-wsx` and cannot read the Bridge's state (slice H1, **before any secret enters the workspace plane**); until H1 is merged it is the residual of 10.5.

  U1 and this mapping are verified in W2 against a fake daemon first, and in W7
  live.

### 7.2 Plain containers, not Swarm services (Q5)

A Swarm service is a desired state that the orchestrator keeps running: tasks are rescheduled and restarted (D5). That fights
the lifecycle: a "stopped" workspace would be restarted by the orchestrator. A single node gains nothing from scheduling.
**Recommendation: plain containers** on the rootless daemon with `--restart=no`; the Bridge alone decides start and stop.

### 7.3 The container

```
docker create --name cirak-ws-<id> --label cirak.workspace=<id> --label cirak.bridge=<incarnation>
  --user <uid inside the image> --cap-drop ALL --read-only --tmpfs /tmp:size=1g
  --pids-limit <pids> --memory <memory_mib>m --cpus <cpus>
  --network cirak-ws-<id> --mount type=bind,src=<state_dir>/<id>/work,dst=/work
  --mount type=bind,src=<state_dir>/<id>/claude,dst=/home/ws/.claude
  --mount type=bind,src=<state_dir>/<id>/claude/settings.json,dst=/home/ws/.claude/settings.json,readonly
  --mount type=bind,src=<secret file>,dst=/run/secrets/opencode,readonly
  <image@sha256:…>
```

- **The main process is the provider's (IDLE-MAIN, task #1840, D118; found live on rc.20).** The create body names the container's command: `--entrypoint '' ... <image> /opt/cirak/bin/cirak-ws-run idle`
  for every template with Cirak parts (a Claude template), and OpenCode's `opencode serve ...` with the same empty entrypoint for an OpenCode one; **no image has to have a long-lived command, and an
  image's own `ENTRYPOINT` never wraps it** (the wire body carries `"Entrypoint":[]`; that a daemon reads the empty list as "none" is UNVERIFIED until the live check). Before this, a body with no command
  ran the image's own, which for the worker image (Debian) is `bash`, which ends at once without a terminal: the start's probes raced the exit and answered `app_cannot_run`, then `workspace_unavailable`;
  the runbooks' by-hand containers all passed `sleep infinity`, which hid it. **`cirak-ws-run idle`** is a fixed command of the wrapper on the read-only volume: no argument, no shell, no output, nothing
  run; it is PID 1, **reaps every child reparented to it** (wait4 on SIGCHLD and once a second as a backstop; it also asks to be the subreaper where a daemon runs its own init) and **ends at once with 0 on
  SIGTERM and SIGINT**; every other signal is ignored, as PID 1 does. After `StartContainer` the provider **reads the container's state before any probe**: one that has ended is refused with
  **`container_exited`**, and one that ended with the wrapper's own refusal of a command line (exit 125) is refused **`wrapper_old`** (the volume's wrapper has no `idle`); a probe that meets an end is told
  the same way, never as `app_cannot_run` or an unavailable daemon; the workspace is stopped again. A template with **no part of ours and no OpenCode** has no main process the provider can name: it is
  not guessed. The container runs its image's own command, and if that ends, the start is `container_exited` (fail closed, **best effort**: the state is read once right after `StartContainer` and again only when a probe fails, so an image command that ends a moment later is seen by the next probe or health check); a template that wants to run needs apps (or an image whose own command stays).
  **The volume must be rebuilt and pinned again** for this release (the wrapper is on it); a workspace made with the old body has a container that cannot be changed. The provider does not name that case with a word of its own (it sees only that the container ended, `container_exited`); the operator sees it with `docker inspect ... {{json .Config.Cmd}}` (no `idle`) and, for one that ends, deletes it and makes it again; one whose image command stays up keeps working (W7 runbook 3.1). The reap witness (A7) is unchanged: its first process is now `idle`, a zombie of a run is gone at once instead of a `Z` row, and a descendant that still runs is still a leftover.
- Flags from D6. `no-new-privileges` is added once U5 is settled.
- The default seccomp profile stays on; no `--privileged`, no added capability, no device, no host network or PID
  namespace, and never the Docker socket.
- `List` matches only containers with this Bridge's labels. A container with the label but unknown to `workspaces.json` is
  reported as orphaned and is never deleted automatically.

### 7.4 Network and egress

- **One internal network per workspace** (`--internal`, D7): no route out, and workspaces cannot reach each other.
- **The Bridge reaches the harness** through that network. The Bridge joins no container network. A small forwarding
  endpoint owned by the provider (a Unix socket under `state_dir/<id>/` bound to the container's OpenCode port) is the only
  path in. The exact mechanism is chosen in W3 and recorded.
  - On a rootless daemon a container's address "is not reachable from the host without `nsenter`-ing" (Docker's rootless
    page, as quoted by review #1035 A), and the page points to `-p`.
  - A published port, **even on loopback** (`-p 127.0.0.1:…`), is **not acceptable**: every local process of every uid could
    then try the password, every host-mode harness included.
  - The Unix-socket forwarder, in a 0700 directory of the Bridge user, is the only path. W3 refuses a create body with any
    port binding.
- **Egress allowlist.** Docker networks filter by IP, not by domain. Egress therefore goes through an **egress proxy**
  container on the workspace network, which allows `CONNECT` only to the template's domains, gives no plain HTTP and resolves
  DNS itself. The harness gets `HTTPS_PROXY`. Domain fronting remains the accepted residual of ADR-035 Q8.
- **The proxy is the single egress control**, and it sits on two networks: the workspace's internal one and an egress network.
  It gets the same hardening as the workspace (7.3): `--cap-drop ALL`, `--read-only`, limits, no socket, no host network, its
  own non-root user.
  - Its image is pinned by digest and built like the workspace images (10.3). It is not a templates-file key: it is the config key `workspace.egress_proxy_image`
    (`CIRAK_WORKSPACE_EGRESS_PROXY_IMAGE`, EGRESS-CLAUDE, task #1700, D106; see "The proxy for every harness that calls a model" below).
  - The provider runs one proxy container per workspace, created and removed with it, so a proxy never serves two
    workspaces.
  - The proxy's configuration (the allowed domains) is generated by the Bridge from the template and mounted read-only.

#### The proxy for every harness that calls a model (EGRESS-CLAUDE, task #1700, D106; DQ-4 decided)

- **Who has a proxy.** Every template whose harnesses include `claudecode` or `opencode` (the two names the loader accepts, so every template): the proxy container, the internal and the
  egress network, the start order (proxy first), the stop order (harness first), the delete and the orphan report of W3 follow the harness that calls a model, not OpenCode alone
  (`Provider.proxyFor`). A template with both harnesses has **one** proxy. OpenCode's password file, its forwarder and its secret mount stay OpenCode's (`openCodeFor`).
- **Configuration.** `workspace.egress_proxy_image` is the neutral key; a Claude-only operator sets only it. The older place, `docker.OpenCodeConfig.ProxyImage`, is still read when the
  neutral one is not set (the production wiring never set it), and two different images are refused. The Bridge **refuses to start** (`workspace.CheckEgressProxy`, also in
  `cirak config check`) when the docker provider has a template to serve and no image, with the line "workspace.egress_proxy_image is required: template <name> runs <harness>, ...".
- **The program.** `cmd/cirak-egress-proxy` (package `internal/workspace/egressproxy`), built by `deploy/cirak-egress-proxy/Containerfile` into an image that is a static binary and nothing else
  (no shell, no CA bundle: a `CONNECT` tunnel does not end TLS). It serves `CONNECT host:443` for the exact names of its environment variable `CIRAK_PROXY_ALLOW` (comma-separated; the list is not a secret, and a file the Bridge wrote, `0600` and its uid, is not readable by the proxy's own sub-uid of the daemon's range: review #1714 P1-1, so there is **no file and no mount**) and refuses everything else: another method (no plain
  HTTP), another port, an address literal (dotted, bracketed, decimal or hex), a name not in the list (no wildcard, no suffix match), a name that resolves to any loopback, private, link-local, CGNAT,
  multicast, documentation, 6to4, Teredo or IPv4-mapped address. It resolves the name itself and dials the address it checked, not the name again. Nothing is shipped or published by a workflow: the
  operator builds the image, pushes it, and pins it by repository digest (DQ-3's rule: `name@sha256:<64 hex>`; the runbook section 2.1b).
- **The fixed hosts of a Claude run** (`docker.ClaudeEgressHosts`), the smallest set for a run under a token: `api.anthropic.com` (the API) and `platform.claude.com` (OAuth token exchange, refresh and
  revocation). Source: Anthropic's network requirements page, https://code.claude.com/docs/en/network-config, read 2026-12-24: "`api.anthropic.com`: Claude API requests", "`platform.claude.com`:
  Anthropic Console account authentication. OAuth token exchange, refresh, and revocation also go to this host for claude.ai accounts"; the Datadog hosts of telemetry and error reports are not needed
  because `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC` "disables both" and every run sets it (with `DISABLE_AUTOUPDATER` and `DISABLE_UPDATES`, which keep the updater hosts, `downloads.claude.ai` and
  `storage.googleapis.com`, off the list). The page does not say which hosts a `claude setup-token` token uses; UNVERIFIED until the first live run (runbook 3.2). The template's own `egress` is added after them,
  each name once; each name is checked as W3 checks them and, since this task, an address literal is refused too (the name pattern alone lets `10.0.0.1` through).
- **The run.** The container is created with `HTTPS_PROXY` and `https_proxy` set to `http://cirak-px-<id>:3128` (what the CLI, `git`, `gh` and `go` read); an exec inherits it, and the spawner repeats it in the exec's
  environment, from the provider only: a proxy variable of the Spec or of the Bridge's own environment is refused like any name outside the closed list, and the proxy is never in an argument. A run is
  refused (`unavailable`) before an exec exists when the proxy is gone or not running. The sandbox settings of a run (`sandbox.network.allowedDomains`, set host-side by the worker profile) are the
  Bash tool's own list and are not the container's: the container's only way out is the proxy.
- **The login helper (A2, CN2).** It needs the browser sign-in hosts as well (`claude.ai`, `claude.com`, `sso.claude.com`, per the page above), so it is a separate, larger list. It can use the same
  program and the same `ProxyHosts`/`ProxyEnv` code with its own list; wiring it is CN3's and is not done here.
- **Residuals.** Domain fronting (ADR-035 Q8); a name on the list that an attacker controls the DNS of is refused only for private answers, not for public ones; the proxy writes a refusal line with the reason class
  and no host, no path, no header; the log is bounded by the daemon (`json-file`, three files of 1 MiB). **Two more residuals (review #1715 P3-4):** a workspace can reach the host's own public
  address on :443 through the proxy if that address answers for an allowed name (a hairpin; the proxy refuses private and reserved answers, not the host's public one); and the model API is
  an allowed host, so a process in the workspace that holds its **own** API key can send data to Anthropic under that key (the list limits where bytes go, not whose account they reach).
  Also: whether a workspace has a proxy is decided from its container (label `cirak.role=egress-proxy`), not from today's configuration; a Claude workspace made before D106 has none
  and must be deleted and recreated to get one (until then its runs are refused `unavailable`). A tunnel ends when either side closes (no half-close) or after five idle minutes; there is
  no absolute lifetime (C P3-3, accepted: TLS closes both ways, and 64 tunnels at most).

### 7.5 Volume layout

`workspace.state_dir/<id>/`:
- `work/`: the repository and working tree (ADR-033 clones here);
- `claude/`: `CLAUDE_CONFIG_DIR`, transcripts;
- `opencode/`: the OpenCode data directory (U2);
- `opencode.password`.

All are host directories, so the Bridge's host-side readers keep working and an export is a copy, not a container operation.
Named Docker volumes are not used: they live in the daemon's data root, where the Bridge cannot read them.

### 7.6 Disk quotas

- A per-container size limit needs xfs with `pquota` (D4) and applies to the container's writable layer. The repository lives
  on a bind mount, which that limit does not cover.
- **Recommendation:** put `state_dir` on its own xfs file system with project quotas, one project ID per workspace directory,
  set by the maintainer's setup. The Bridge checks the quota before `Create`.
- **Fallback when U1 shows no xfs:** a Bridge-side watermark. `Create` refuses when the file system holding `state_dir` has less
  than `max(10 GiB, 2 × disk_gib)` free, and a running workspace whose directory exceeds `disk_gib` is stopped with reason
  `disk_quota`. This is a soft bound, and the record says so.
- **A `Start` is held to less (START-SPACE, task #2505).** A `Start` of a workspace that already exists needs only `workspace.start_min_free_gib`
  free (1 to 64 GiB; 2 GiB unless the operator set another). The reason: starting what already exists writes little (a container, its
  logs, the tools a first open installs), while a `Create` copies a repository and may fill the workspace's whole disk, so only the
  `Create` needs room for that. On a small server the one bound for both refused a Start the disk could easily carry (found live on
  rc.27: under 10 GiB free, a stopped workspace could not start). The refusal says which bound and its numbers, in the console and in
  Chat, and the Health page and Settings say before the press that the disk is too full.

## 8. Kubernetes mode (designed, not built)

Nothing in this section is built before section 9.2 is met. It exists so that the interface of section 4 does not paint the
design into a corner.

- **Namespace.** One dedicated namespace (`cirak-workspaces`) with a ResourceQuota (K7) and the Pod Security **restricted**
  profile enforced (K4).
- **Per workspace.** One pod and one PVC. The StorageClass reclaim policy is **Retain** (K6), so a deleted claim does not
  silently destroy data before the export is verified.
- **Per worker: a ServiceAccount** with **no** Role bound and `automountServiceAccountToken: false` (K5). Its only purpose is
  identity for NetworkPolicy and audit.
- **NetworkPolicy.** Default-deny ingress and egress in the namespace (pods are open by default, K1). Allow ingress only from
  the Bridge's path to the harness port, and egress only to the egress proxy. This requires a network plugin that enforces
  NetworkPolicy (K1); without one, Kubernetes mode refuses to start.
- **How the Bridge reaches pods.** The Bridge stays on the host (section 3, row 3). It reaches each workspace through a
  **Cirak workspace agent** in the pod (the Coder idea, X5, no code): a small `cirak agent` process that serves the harness
  endpoint and the Claude spawn over one authenticated, TLS-pinned connection. Ingress to the agents is a single internal
  Service reachable only from the Bridge host's address.
  - The alternative, `pods/exec` from the Bridge, is not recommended: the good-practices page warns that workload creation
    grants much more than it seems (K3), and what it says about `pods/exec` was not found.
- **RBAC for the Bridge (least privilege).** A namespaced **Role** (K2), never a ClusterRole:
  - `create`, `get`, `list`, `watch` and `delete` on `pods` and `persistentvolumeclaims`;
  - `get` on `pods/log`;
  - nothing on `secrets` beyond `create` and `delete` of the per-workspace password secret (**corrected by ADR-038 A1 section 1.3: Kubernetes RBAC cannot limit `create` by resource name, so this is `create` and `delete` on `secrets` in the namespace; the mitigations below and the admission policy are what narrow it**);
  - no `pods/exec`, no `roles` or `rolebindings`, no `nodes`.

  **This Role is namespace-admin-equivalent** (review #1035 A P3-10). The good-practices page says that creating workloads
  "implicitly grants access to many other resources in that namespace, such as Secrets", and "the API access levels of any
  service account in that namespace" (both verbatim, as fetched by review #1035 A). "Nothing on secrets beyond create and
  delete" therefore reads stronger than it is: a pod the Bridge creates can mount any secret of the namespace by reference.
  The mitigations bound it, they do not remove it:
  - the namespace holds **only** workspace objects (no other secret lives there);
  - the restricted profile (K4) and the quota (K7);
  - an admission policy (when K1 is built) that refuses a pod mounting a secret not named for that workspace.
- **Packaging.** Plain kustomize manifests in `deploy/kubernetes/` (namespace, quota, policies, Role). No Helm chart until a
  second consumer exists.

## 9. Proven-need threshold

### 9.1 Docker mode: justified now

Docker mode may be built when **any** of these holds. Each is true or measurable today:
1. **Isolation between write-capable workers.** Two or more workers write concurrently (A, B, C today), and ADR-035 Q10
   accepted the shared uid only as an interim, pending a per-worker user. A rootless daemon per worker group is that follow-up
   in a form the operator can run. **It isolates a worker from another worker only once no write-capable harness runs as
   the Bridge's uid** (7.1, "Host-mode harnesses hold the same key"); until then it isolates the workspaces from the host,
   not from host-mode workers.
2. **A harness without its own sandbox.** OpenCode has none; a container is its first real bound.
3. **Host pressure.** The file system holding the workspaces has had less than 10 GiB free on 3 or more days in a month, or
   one workspace has used more than 25 % of the host's CPU over a 1-hour window. Worker reports already show 6.7 to 8.1 GiB
   free after clean-up.

### 9.2 Kubernetes mode: not now

Kubernetes code may be written only when **at least one demand** trigger **and all preconditions** hold, and the maintainer
records it as a D-item.

**Demand triggers:**
- (a) **More than one host:** on Docker mode, the running workspaces need more than one host. That means CPU above 80 % p95
  over 7 days, or memory above 85 % p95, with `max_workspaces` already at the host's limit.
- (b) **Multi-user:** a second human operator who needs separate quotas, separate credentials and separate audit (RBAC per
  person).
- (c) **An existing cluster:** the maintainer already operates a Kubernetes cluster for other work, with NetworkPolicy
  enforcement, so the operating cost is not new.

**Preconditions:**
- Docker mode has run in production for at least 30 days with slices W0 to W7 merged and green.
- The workspace agent exists. It can be built for Docker mode first; it is not Kubernetes-specific.
- An egress proxy and image pipeline (section 10.3) are in use.

## 10. Threat model

### 10.1 Actors

- An **injected harness** inside a workspace (prompt injection from repo, PR, issue or CI text: ADR-035 5.1).
- The **remote MCP caller** (ADR-022 7.4).
- A **compromised image** (supply chain).
- A **local user** on the host (outside Cirak's model, as today).

### 10.2 What stops each capability

| Capability | Today (host) | Docker mode |
|---|---|---|
| Read other workspaces and credentials | Claude sandbox only; OpenCode: nothing | The container sees only its mounts; secrets per template; another workspace's directory is not mounted |
| Persist into the Bridge or other workers | Claude sandbox deny list; OpenCode: nothing | Read-only root file system; no host path but its own; no Docker socket |
| Escape to the host | n/a (already the `cirak` user) | Kernel shared. Defaults: seccomp, `--cap-drop ALL`, no `--privileged`. An escape lands as `cirak-ws` on a rootless daemon (D1), never root (rootful refused) |
| Exfiltrate | ADR-035 Q8 allowlist (Claude sandbox only) | Internal network (D7) + egress proxy allowlist, for both harnesses; domain fronting is the accepted residual |
| Exhaust resources | Nothing per workspace | `--memory`, `--cpus`, `--pids-limit` (D6); disk by quota or watermark (7.6) |
| Reach another workspace's harness | Same server for all (OpenCode) | One network and one password per workspace |

### 10.3 Image supply chain

- Images are referenced **by digest only** (5). The Bridge refuses a tag and never pulls on its own. The maintainer's setup
  pulls the digest once and the Bridge checks that it is present.
- Images are built from Dockerfiles kept in this repo under `deploy/workspace-images/`, from pinned base digests, with the
  harness versions the adapters pin. Each build records its provenance (commit, base digest, resulting digest) in
  `docs/evidence/`. Who builds and where is Q3's neighbour, but it is not a D-item: it follows ADR-032's install hardening.
- The harness inside the image is the same version the adapter pins. A mismatch at start is `UPSTREAM_FAILURE
  workspace_image`.

### 10.4 Credential scope

- **The Bridge's own reach grows, and so does every host-mode harness's.** The Bridge controls the workspace daemon, so it
  can run anything in any workspace, and it can read every workspace's secrets.
  - This is **not** "today's reach". Today the Bridge reaches the host-mode harnesses. In Docker mode the same uid also
    reaches the workspace plane: the socket, `state_dir`, `artifact_dir`, the templates and every worker's `gh_dir` and
    `claude/`.
  - Every harness still running in host mode shares that uid, so it shares that reach (7.1). After slice H1 the host OpenCode server is no
    longer one of them (D67 Q6 (c)); the host-mode Claude workers are, until they move. The reach is bounded to
    `cirak-ws`, not root, which is why the rootful socket is refused (Q1).
  - It is bounded per worker only at the end of the migration (section 11).
- **OpenCode passwords:** per workspace, generated, 0600, mounted read-only, never in argv, labels or logs.
- **Worker GitHub tokens:** ADR-035 Q3/Q6 unchanged. A workspace mounts only its own worker's `gh_dir`.
- **ADR-033 read token:** never enters a workspace (clone on the host).

### 10.5 Residuals (stated, accepted only by the maintainer)

- **During the migration, a host-mode harness can drive the workspace plane** (7.1). Claude host-mode workers get the deny
  list; **OpenCode in host mode has no sandbox**, so an injected host-mode OpenCode session can reach the daemon socket and
  every workspace's secrets. D67 Q6 (c) closes it with slice H1 (the host OpenCode server under a separate OS user); the residual stands until H1 is merged and
  is never accepted as a permanent state.

- **Shared kernel:** a kernel exploit crosses the container boundary.
- **The egress proxy is a single control;** a bypass through an allowed domain stays possible (ADR-035 Q8).
- **Bind-mounted host directories** are shared state between `cirak` and `cirak-ws`. A hostile file in `claude/` is read by
  the Bridge's parsers, which are already bounded and treat transcripts as untrusted (R4).

## 11. Migration from host mode

1. W0 to W1 ship with the provider at `host`: no behaviour change.
2. The maintainer installs the rootless daemon (setup, outside Cirak), builds one image and writes one template.
   **Before any secret is placed in the workspace plane,** slice H1 is in place: the host OpenCode server runs under a separate OS user that is not in `cirak-wsx` and
   cannot read the Bridge's state (D67 Q6 (c)).
3. One new lifecycle root gets `template: "go-worker"`, with `workspace.provider: docker`. Only **new** sessions under that
   root get a workspace. Existing host roots and sessions are untouched.
4. **No move of existing sessions.** A host session stays a host session. Moving one would mean copying a native store
   between OpenCode servers, which is not a supported operation (UNVERIFIED and not planned).
5. **Rollback:** `workspace.provider: host` while a root still names a template makes the Bridge refuse to
   start ("names a template, which needs a non-host workspace.provider", `internal/workspace/settings.go`), so the rollback removes each root's `template` key first;
   no code answers a `workspace_provider_off` word. Its workspaces are listed but not started. Nothing is deleted. `workspaces.json` is
   ignored by an older binary (6.4).
6. Workers A, B and C move one at a time, after W7 and after ADR-035's S4 for the Claude worker profile.
7. **During the migration,** every host-mode Claude worker's deny list gains the daemon socket path, `state_dir`,
   `artifact_dir`, `templates_file` and the secret directories (7.1). The host OpenCode server is moved by slice H1 (D67 Q6 (c)), which
   removes its part of the residual.
8. **The isolation between workers is claimed only after the last write-capable host-mode harness has moved** (the host
   OpenCode server no longer runs as the Bridge's uid once H1 is in place, so this is now about the host-mode Claude workers). Until then, the record and the console say "isolated from the host",
   not "isolated from each other".

## 12. Slices

Each slice is RED first and lists its mutants. Tests use fakes only: a fake Engine API server over a Unix socket, fake
harness servers and a temp `HOME`. There is no Docker daemon in CI; the live check is W7's evidence.

| Slice | Content | RED tests (examples) | Mutants (examples) |
|---|---|---|---|
| **W0** | `Provider` interface; host provider = today | the host provider is the default; every existing golden unchanged; `Delete` on host refuses | default provider changed; host `Delete` allowed |
| **W1** | templates file (strict), `workspaces.json` (separate, v1), config keys | tag-only image refused; unknown key refused; corrupt state file refuses every workspace operation but not host roots; an older binary ignores the file | digest check dropped; state error treated as empty |
| **H1** | host OpenCode under a **separate OS user** (D67 Q6 (c)), **before W2 and before any secret enters the workspace plane**: a dedicated user that is not in `cirak-wsx`, cannot read the Bridge's state (`state_dir`, `artifact_dir`, `templates_file`, the registry, tokens, every `gh_dir` and `claude/`) and reaches the repositories it works on by a group or ACL settled in the slice's own design note, never including the Bridge's state | `config check` / `doctor` refuse a provider other than `host` while the OpenCode server's uid is the Bridge's uid (a proposed check, settled when the slice is written); the OpenCode user is not in `cirak-wsx`; a probe as that user cannot read the Bridge's state files; the Bridge still reaches the server (URL and password unchanged) | the uid check dropped; the user added to `cirak-wsx`; the Bridge's state group-readable by the OpenCode user |
| **W2** | Docker provider over the Engine API (create/start/stop/list/status), rootless socket check, quota or watermark | a root-owned socket refused; the create body has exactly the flags of 7.3 (no privileged, no host network, no socket mount); labels filter `List`; orphan never deleted | a flag dropped; rootful socket accepted; orphan deleted |
| **W3** | OpenCode per workspace: password generation, client per endpoint, session → workspace routing, the in-path of 7.4, the egress proxy | a session routes only to its workspace's endpoint; the password never appears in argv, labels or logs; a stopped workspace is not called natively; a create body with any port binding (loopback included) is refused; the proxy has the 7.3 flags and one proxy per workspace | routing by tool argument; password in a label; a loopback `-p` accepted |
| **W4** | Claude Spawner via exec; bind-mounted config directory; the stop path (U4) and the sandbox check (U6) | the `Spec` maps to the exec body exactly (closed environment); the transcript appears in the host path (U3 against a fake); worker profile argv unchanged; an interrupt and the run cap stop the child and prove it reaped (U4); the pinned `settings.json` is read-only in the container; the worker profile refuses to start when the sandbox is not active (U6) | env widened; `Dir` from a tool argument; the guard released without proof of reap; a writable `settings.json` |
| **W5** | lifecycle: idle → stop, autostart with health check, dormant with export and manifest, audit lines | an `unknown` execution blocks stop; a non-runner exec (an attached human) blocks stop; the manifest lists `not_kept`; a workspace with stashes is never auto-deleted; autostart failure sends no prompt; an export over the bound keeps the workspace stopped; the manifest hashes re-verify | idle check ignores `unknown`; prompt sent before health |
| **W6** | delete (allowed by D67 Q2: provider-created workspaces only, default off) | delete without a receipt refuses; delete re-verifies hashes; host workspace never deleted; default off | receipt check dropped |
| **W7** | live check (evidence only): one rootless daemon, one image, one worker run end to end, escape probes (socket absent, host paths absent, egress blocked off the list) | n/a (verdict lines in `docs/evidence/ADR038_EVIDENCE_<date>.md`) | n/a |
| **K1** | Kubernetes provider: **not scheduled**; only after 9.2 and a D-item | n/a | n/a |

**As built (H1, tasks #1116 and #1153).** A **warning and a runbook, nothing more.** `cirak doctor` and `cirak status` print the `opencode user:` line (read-only: the two TCP tables of `/proc/net`, the uid column of the listening socket on the port of `harness.opencode.url`, compared with the Bridge's own uid), and `docs/deploy/OPENCODE-SEPARATE-USER.md` is the operator's runbook for the move to the separate user. Both are UNVERIFIED on a live host. **Not built:** the refusal of a non-host provider while the server's uid is the Bridge's (the "proposed check" of the row above): no provider other than `host` exists yet (W2), and the warning does not refuse anything.
The maintainer's answers to the five questions of the runbook (**D71, 2026-12-12**, all recommendations accepted) are in the runbook and are the text now: **(1)** the workspace root is shared by a dedicated group `cirak-ocws` with the setgid bit on the shared root, **no ACLs**, **changed by D102** (task #1631, PR #1629): the roots are shared by **access lists**, because a group reaches a process only when its service manager restarts and the Bridge, the console and the workers run under that manager; the script `scripts/ops/opencode-separate-user.sh` (`check`, `apply`, `login`, `verify`, `rollback`) is **the** way to do the move, it changes no file mode, sets every list as the owner of the files and restarts nothing but the OpenCode server, and the hand-made steps of the first runbook are gone; **(2)** the user is `cirak-oc`, run by a lingering systemd **user** unit, and Cirak writes nothing under `/etc`; **(3)** the doctor **does not read** the new user's OpenCode data, the runbook's `stat` step is the check; **(4)** **no migration**: the new user starts clean and the old OpenCode database stays as the backup; **(5)** `cirak doctor` **keeps the warning with exit 1 until H1 is set up** (option a), `result: warnings (exit 1)`, no acknowledge token, pinned by a test.
**DESIGN-QUESTION 6** (task #1153) is **closed by D102**. The question was the unit's mask under a group, where `0007` was needed and `0077` would have hidden the server's files from the Bridge's user. With access lists a default entry replaces the mask in a shared root, so the unit keeps `0007` and nothing is left open; what a default entry does not cover (a file created with an explicit mode) is a stated limit of the runbook, UNVERIFIED on the host.

## 13. Maintainer questions (with recommendations)

1. **Q1, which Docker daemon.** A separate **rootless** daemon under a dedicated `cirak-ws` user (recommended), or the
   existing rootful Swarm daemon with `userns-remap`? Recommendation: rootless. Control of the rootful daemon is
   root-equivalent (D3), and `userns-remap` keeps the daemon root (D2). The Bridge would then hold a root-equivalent
   credential, which today it does not.

   **Decided (D67 Q1, 2026-12-10): a rootless daemon under a dedicated `cirak-ws` user.**

2. **Q2, delete after N days versus ADR-036 section 7.** D64 asks for "delete after N days". ADR-036 says "No timer deletes
   anything" (R6). Recommendation:
   - allow a timed delete **only** for provider-created workspaces (never host mode);
   - only after a verified export receipt (6.3), with exports never deleted;
   - default **off**, recommended 30 days when on;
   - record it as a one-paragraph amendment of ADR-036 section 7 ("a workspace's storage may be removed by its retention
     timer after export; native per-session delete stays explicit").

   D67 answered it (below): W6 may be built, default off; without the operator turning it on, dormant is the last automatic state.

   **The same conflict for auto-archive** (review #1035 A P3-6). `dormant_after_days` overlay-archives sessions **by timer**
   whenever a provider is configured. ADR-036 section 7 makes auto-archive opt-in (`lifecycle.auto_archive_idle_days`, default
   **off**). Recommendation: make dormancy follow the same rule. `dormant_after_days` is **off** unless the operator sets it
   (14 recommended), and stop stays automatic. If the maintainer prefers dormancy on by default for workspaces, it is a
   one-line amendment of ADR-036 section 7 for provider-created workspaces only.

   **Decided (D67 Q2, 2026-12-10): a timed delete only for provider-created workspaces, after a verified export receipt, default off (30 days when on)**, recorded as a one-paragraph amendment of ADR-036 section 7 (done in that record). W6 may be built, with the default off. Dormancy follows the opt-in rule of the recommendation above.

3. **Q3, how Claude runs in a workspace.** Engine API exec from the Bridge for Docker mode (recommended now; it reuses R2's
   `Spawner` unchanged), or the Cirak workspace agent from the start (needed for Kubernetes, more code now)?
   Recommendation: exec for Docker; the agent is built when 9.2's preconditions are being met.

   **Decided (D67 Q3, 2026-12-10): Engine API exec for Claude in Docker mode; the workspace agent later.**

4. **Q4, one OpenCode server per workspace.** Recommendation: **yes**. It is the only way the workspaces do not share one
   OpenCode process's file access and session store. The cost is a multi-endpoint adapter (W3) and one server process per
   running workspace.

   **Decided (D67 Q4, 2026-12-10): one OpenCode server per workspace.**

5. **Q5, Swarm services or plain containers.** Recommendation: **plain containers** with `--restart=no` (D5). A service's
   desired state fights stop and dormant, and a single node gains nothing from scheduling.

   **Decided (D67 Q5, 2026-12-10): plain containers with `--restart=no`.**

6. **Q6, host-mode OpenCode during the migration.** While any OpenCode server runs as the Bridge's uid in host mode, an
   injected OpenCode session can reach the workspace daemon's socket and every workspace's secrets (7.1, 10.5). Options:
   - (a) accept the residual until the migration ends, stated in the console;
   - (b) move OpenCode to Docker mode **first**, so no unsandboxed host-mode harness remains before any secret is placed in
     the workspace plane;
   - (c) run the host OpenCode server under a separate OS user that is not in `cirak-wsx` and cannot read the Bridge's state.

   Recommendation: **(b)**. OpenCode gains the most from a container, and doing it first removes the residual instead of
   accepting it. (c) is the fallback if OpenCode cannot run in a container (U2).

   **Decided (D67 Q6, 2026-12-10): option (c)**, not the recommended (b): during the migration the host OpenCode server runs under a separate OS user that is not in
   `cirak-wsx` and cannot read the Bridge state. This is slice **H1** (section 12), before any secret enters the workspace plane. OpenCode may still move into a
   container later through W3; (c) is what makes the migration safe in the meantime.


## 14. Consequences and limitations of this record

- Host mode is unchanged and stays the default. Nothing here is enabled until W0 to W7 are merged, and the questions above
  are answered.
- Docker mode moves harness processes, not the control plane. The Bridge, console, gate, oauth2-proxy, code-server, audit
  and overlay stay on the host as one `cirak` user.
- ADR-037's attach (code-server terminal into a session) assumes host-mode harnesses. For a Docker workspace, the attach
  command would run through the provider's exec. That is a follow-up for ADR-037, not decided here.
- The Kubernetes design is a sketch to keep the interface honest. It is not a plan to build one.
- The Kubernetes facts rest on fetch summaries, not verbatim page text (2.2), and U1 to U5 are open. Each blocks only the
  slice that names it.
- No Coder code or text was used; the ideas named in the header are general practice in the field.

**As built (W7-ACL, task #1659, D103).** The workspace plane is reached through named POSIX access-list entries, not through the group `cirak-wsx` or the group `cirak-ws-sock` (a group of `cirak` would reach the running Bridge only with a restart of its user manager). The two users are the Bridge's and the daemon's (the owner of its socket, which `CheckSocket` already reads: no new key). What the Bridge makes and checks, **exactly** (`internal/workspace/docker/acl.go`, `dirs.go`, `socket.go`): `<state_dir>` and `<state_dir>/<id>` mode 0710 with the one named entry `daemon:--x` (the daemon may search them and cannot list or read what is in them: the profile store, `bridge-id` and the password files keep their own 0600 and 0700 and no list); `work/`, `claude/`, `opencode/` mode 0770, no setgid bit, access list `daemon:rwx` and default list `bridge:rwx`, `daemon:rwx`; `claude/settings.json` 0640 with `daemon:r--` and a secret file 0640 or 0660 with `daemon:r--` or `daemon:rw-`; the socket's directory 0710 with `bridge:--x` and the socket 0660 with `bridge:rw-`. `group::` and `other::` are empty everywhere, no group is named, a list on a file that must have none or one that cannot be read is refused, and the check never repairs. The Bridge writes the lists itself as the owner (`system.posix_acl_access` and `system.posix_acl_default`, eight bytes per entry: no `setfacl` of its own, `DecodeACL` and `ACL.Encode`). A file system without lists, and a `state_dir` that exists and is not the pinned one, are refused at start and in `config check`. **A container's sub-uid** is neither user: the lists give it nothing. Its files **name** `cirak` and the daemon through the default entry whoever owns them, but what those entries allow is bounded by the mask, which the kernel sets to the default list's mask ANDed with the group bits of the mode the creator asked for (the umask is not applied): a file made 0666 or a directory 0777 gives the Bridge `rw-` or `rwx`, 0644 or 0755 only `r--` or `r-x` (it cannot write, nor create or remove in the directory, which W6's removal needs), 0600 or 0700 nothing at all (reviews #1672 and #1673); this is no better than the old group, whose 0600 files were never group-readable, and no worse, and whether it may write at all is still the open U1 question of the W7 runbook (4.2, recorded not pass/fail); if it needs an entry of its own that is a decision (DESIGN-QUESTION DQ-7 of #1659). The forwarder's socket directory accepts the Bridge's private 0700 directory or the pinned 0710 one.

**As built (W7 worker image and apps volume, task #1693).** What a first workspace needs and the repository did not give: `deploy/cirak-worker/Containerfile` (a Debian base pinned by digest, `git`, `gh`, `ripgrep`, `jq`, `bubblewrap` and `socat` for the wrapper, `gcc` for `go test -race`, Go verified against a sha256, numeric user `10001:10001`, `HOME` `/home/ws`, no secret, no login, no harness CLI) and `cirak workspace apps build|pin` (`cmd/cirak/workspaceapps.go`, `internal/workspace/docker/appsbuild.go`), which makes the volume's directory from a signed release and the operator's own Claude Code binary and prints the pin. The release ships the two parts as `cirak-ws-parts_linux_<arch>.tar.gz` (`.goreleaser.yaml`: two linux builds, their own archive, kept out of the `cirak` archive and the packages). The archive is listed in `checksums.txt` and so covered by its cosign signature, which is what `--from-release` verifies. It is **not** yet attested, required in the draft's asset list, rebuilt independently or gated for a clean binary: `release.yml` and `scripts/release/` name only the `cirak_*` archives, and changing a workflow needs `workflow` scope the worker's token does not have. That is a follow-up for the maintainer, with the exact edits written in `deploy/cirak-worker/README.md` ("Release follow-up"), pinned by `internal/releasecheck/wsparts_test.go`. **DQ-3 (does a locally built image have a name the template can use):** with the containerd image store every named image lists `name@<image id>` in `RepoDigests` and that reference is found; with the classic store a local build has none, so no registry is needed only if the rootless daemon uses the containerd store (the default of a fresh Docker Engine 29 install, `features.containerd-snapshotter` otherwise); read in Docker's documentation and in reports, **not run**. If it does not hold, the smallest change is to accept an image id `sha256:<64 hex>` in a template's `image` (DESIGN-QUESTION, not made). The runbook is `deploy/cirak-worker/README.md` and `docs/runbooks/ADR-038-A1-docker-live-check.md` 3.1.

**As built (W7-SCRIPT, task #1692).** The host preparation of the W7 runbook's Part A (1.1 to 1.5) and the state directory's entry of 2.2 is one operator script, `scripts/ops/workspace-host.sh`, in the shape of H1's: `check` (read-only, the default), `apply` (repeatable; stops with one line and changes nothing when something is not as expected), `verify` (the probes of 1.5 and 2.2) and `rollback` (only what `apply` recorded). It never restarts `cirak`'s user manager, the Bridge, the console or OpenCode, and never changes the system Docker, its Swarm or the firewall: `check` plans the package install with `apt-get -s` and refuses a plan that names any Docker package but `docker-ce-rootless-extras`, and `apply` reads `docker.service`, `hb-firewall.service`, the firewall's rules (a hash) and `cirak`'s manager before and after and fails if one moved. Free subordinate ids are found, not asked; `delegate.conf` is host-wide, so `check` shows it and `apply` writes it. Its tests (`cmd/cirak/workspacehost_test.go`) run it for real against stubs of the host's tools that are as strict as the tools (`testdata/workspacehost_stubs.sh`); `workspacehost_docs_test.go` ties the runbook's Part A and Appendix A to it. **DESIGN-QUESTION DQ-11:** an ancestor of `state_dir` that belongs to the Bridge's user and is not searchable (`/var/lib/cirak` is 0700 on the live host) gets the daemon's `--x` entry from `apply`, set by its owner; the text of D103 names `state_dir` and `<id>` only, so this is a decision for the maintainer (the alternative is a refusal that tells the operator to do it).

**W7-SCRIPT, after the two reviews (task #1718).** The script runs as root, so it was tightened: the firewall is read without counters (`nft -s`; `iptables-save` with its chain counters cut) so that traffic cannot look like a change; `rollback` trusts only a record that root made, in a directory of its own that only root can write (`/etc/cirak-workspace-host/record`), takes only the script's own fixed paths, `state_dir` and its real ancestors and a range of exactly the size it makes, refuses the whole record before undoing anything if one line is not that, and reads the system Docker, the firewall and the Bridge's manager before and after its `daemon-reload` as `apply` does; `cirak doctor` runs as the Bridge's user, never as root; the apt plan is read by fields, refuses any upgrade and any package of Docker's, podman, nerdctl, cri-o or a firewall's persistence that was not asked, and the install runs with `NEEDRESTART_MODE=l` (needrestart lists and restarts nothing; a package's own postinst is not stopped by it, so the reading before and after stays the proof).

**W7-SCRIPT, D109 (task #1750).** DESIGN-QUESTION 11 of the first review is answered by **D109**: the script **changes no directory above `state_dir`**. An ancestor that `cirak-ws` cannot search makes `check` and `apply` print the one `setfacl -m u:cirak-ws:--x -- <dir>` line (to be run by that directory's owner, never by root) and stop with nothing changed; `rollback` still removes an `ancestoracl` entry that an earlier version recorded. In the same change, the one-line findings of the two delta reviews (#1729, #1730): the range check no longer reads a leading zero as octal; the H1 line is printed through the character filter; `as_bridge` finds `~/.local/bin`; the script pins its own `PATH`; `rollback` removes its record only after its closing comparison; `nftables` and `iptables` join the refused packages and a foreign-architecture suffix is ignored when names are matched; tests for the record-is-a-regular-file check and the output filter. The reviews' other points were not one-line changes and are not made.

**As built (CONTAINER-UID, task #1763; amends D103's lists, not D103).** Found on the first host, 24 Dec, rootless Docker 29.1.3, by hand: a file of `cirak`, 0640 with `u:cirak-ws:r--`, bound read-only into a container whose user is `10001:10001`, answers `cat: Permission denied`. In the rootless daemon only the container's uid 0 is the daemon's user; uid 10001 is a **subordinate id** (the first id of the range in `/etc/subuid` plus 10001 minus one: `427680 + 10000 = 437680` on that host), so D103's lists, which name `cirak-ws`, made the container's own user "other" on `/work`, `/home/ws/.claude`, `settings.json` and `/run/secrets/*`. The fakes ran with one uid and could not show it. Now:
- **Where the uid comes from** (`docker.ContainerUID`, `cmd/cirak/workspaceuidmap_linux.go`): the daemon's own map, not a guess. The process that listens on the socket is asked for with `SO_PEERCRED` (the kernel's answer), `/proc/<pid>/uid_map` is read (16 KiB, at most 340 lines, decimal fields, no overflow) and the image's numeric user (`10001` or `10001:10001`, never root) is run through it, at every create and again at every later check (a map is never cached). It is refused with the closed reason `workspace_uid_map` when the map cannot be read, the user is not in it, the host uid is root, the Bridge's or the daemon's, **lies below 65536** (a host account), or the range that holds it also holds the Bridge's or the daemon's uid.
- **The lists:** `work/`, `claude/`, `opencode/`: access `user::rwx`, `user:<daemon>:--x`, `user:<C>:rwx`, `group::---`, `mask::rwx`, `other::---`; default `user::rwx`, `user:<Bridge>:rwx`, `user:<C>:rwx`, `group::---`, `mask::rwx`, `other::---` (**the daemon is not in the default list**). `settings.json`, a profile's files and the OpenCode password: `user:<C>:r--` (0640), seed credentials `user:<C>:rw-` (0660); **no file names the daemon**. The daemon keeps only the search it needs to resolve a bind source (the state directory, `<id>/`, the profile directories, and `claude/` for `settings.json`); it does not read or write a workspace's content (UNVERIFIED against the real daemon: the runbook's 2.2, 4.3 and 8.1 show it; if the daemon turns out to need more on a bind source, that is a finding, not a silent widening). D103 stays: exact lists, no group, the Bridge refuses any other.
- **A workspace made before this** has lists without `<C>` and is refused (`workspace_ownership` at its next pin check, `workspace_uid_map` or `workspace_ownership` at a run when the range changed): delete it and make it again. None is live before rc.20. A changed subordinate range does the same to every workspace, by design.
- **Files a program makes with an explicit 0600** (tried on ext4): under a default list the mask of such a file is empty, so the Bridge, named with rwx, reads nothing of it. Claude Code's transcripts may be of that kind. **Chosen: the wrapper repairs it** (`wsrun/repair_linux.go`), because it runs as the same user (the owner of the files) and the agent would be one more exec and one more answer to trust. While a run lives (every 0.5 s) and once more after the child is reaped and before the end marker, it adds **read for the group** (the mask of a file with a list) to every regular file and read-and-search to every directory of `/home/ws/.claude/projects`, inside an `os.Root` of that tree (a link is never followed, never changed). Never write: the Bridge gets no more than it needs to read. The first pass after a file is made is up to half a second late; a transcript read in that window is not read yet. **The budget (reviews #1772 P2-2 and #1773 P3-3, task #1777):** a pass **changes** at most 20,000 entries and looks at no more than 1,000,000; an entry that is already right costs a look, not budget, and the next pass goes on past it, so a tree larger than one budget is repaired completely over the following passes (the first version counted every entry looked at and restarted from the top, so a program that made 20,000 files first kept every later transcript out of the Bridge's reach). Directories are read in batches of 256.
- **Files the Bridge writes into `work/`** (a clone: git makes files 0644 and 0444 and directories 0755): the container's user would get `r--` or `r-x` through the mask. `docker.GrantTree` sets, on every entry of a tree that belongs to the Bridge, the exact list for the Bridge and `<C>` (files `rw-`, plus `x` where the owner has it; directories `rwx` with the default list), whatever the mode; an entry of anyone else is left alone and a link is never followed or changed. It is for a tree written **before the first start**; nothing calls it yet because nothing clones into a docker workspace yet (the day something does, it calls it after the write). **How a swap is refused (review #1772 P2-1, task #1777; the first version said "the file system refuses it", which was wrong: a path-based `setxattr` protects only the last component, so a directory above it swapped for a link was followed and the Bridge's `opencode.password` could be given to `<C>`):** the walk holds a directory descriptor for each directory it enters (`os.Root`, `openat`), looks each entry up relative to it without following a link, opens it with `O_NOFOLLOW`, compares what it opened with what it looked up (`SameFile`, owner, type) and sets the list **on the open descriptor** (`fsetxattr`), never on a path. A swap at any depth is either not seen (the descriptor still names the old object) or ends the walk with an error; nothing a link names is ever given a list. The test swaps a directory above the file and the name of the directory the walk holds, with a seam between the listing and the lookup; the restored path-based walk fails both. **Still no production caller** (review #1773 P3-4): the first code that clones into a docker workspace must call it and carry a test at that call.
- **Removal and export of files that belong to `<C>`** (W6's open question): what works now is what the Bridge's mask lets it do. It owns `work/` and the lists name it with rwx, so it can **list and read** what the container made when the creator's group bits allow (0644, 0755), and it **cannot** read or remove a 0600 or 0700 entry made outside the transcript tree (the mask is empty and only the file's owner, a subordinate id the Bridge cannot act as, can change it). W6's `RemoveAll` therefore fails on such an entry; the receipt says so and nothing is chowned. Say it in the report; no wider mask is made for it here (a decision for the maintainer: a periodic repair of `work/` the way the transcript tree is repaired would make deletes reliable, at the price of the Bridge reading everything the container makes).
- **Tests:** a map parser and `ContainerUID` table (hostile maps and users), the exact lists on the real kernel (`acl_linux_test.go`, with the container's uid), the kernel's empty mask of a 0600 file and what the group read bit does to the Bridge's effective right, `GrantTree` on real files of 0644, 0444 and 0755 with a link, the wrapper's repair (periodic and before the marker) and the reader of `/proc/<pid>/uid_map` through `SO_PEERCRED`. **The container's real uid cannot be shown here:** the test process is one uid and creating a file as another needs root; the lists name the uid and the kernel's rule is tested with the Bridge's own uid. The real daemon is the runbook's 2.2, 4.3 and 8.1.
- **Named residuals and limits of CONTAINER-UID (reviews #1772 and #1773, task #1777).**
  - **One uid for every workspace (review #1773 P2-1; recorded, not changed: D115 keeps the design).** Every container of the rootless daemon runs as the same mapped host uid `<C>` in one user namespace, so **uid-level isolation between workspaces does not exist**: what keeps workspace A from B is the mount namespace of each container (it has only its own binds), and that `<state_dir>` and `<state_dir>/<id>` do not name `<C>` (0710, the daemon's `--x` only, so a process of uid `<C>` that reached the host file system by a path could not walk to another workspace). That holds against a mount-namespace slip; it does **not** hold against a leaked directory file descriptor or a mount-propagation slip in the daemon, which would give `<C>` `rwx` on another workspace's `work/` and its profile secrets. It is also not protection from the daemon's own user, who can start a container as `<C>` with any bind. **DESIGN-QUESTION CUID-DQ-1 (for the maintainer, not implemented):** a **per-workspace uid inside the same subordinate range** (the container's `--user` with a per-workspace offset, still run through `ContainerUID`, the floor and the range checks), so that the lists name one uid per workspace and the isolation is the kernel's as well as the namespace's. Costs: an image whose files are owned by `10001` would need the offset applied to its volumes or an `idmap`, every list and every runbook number becomes per workspace, and the range holds 65,536 ids. Until it is answered, the shared uid stays.
  - **A mapped uid that is also a real account is not detected (review #1773 P3-2).** `MinMappedUID` (65,536, D115) refuses host accounts below it; an account at or above it (an LDAP user, another user's subordinate range) cannot be told from a free id by the map.
  - **The image's group is ignored on purpose (review #1772 P3-4).** `10001:10001` names a group, but no list names a group (D103), so the group half of the image user plays no part and is not looked up.
  - **The map is read from a peer that is checked (reviews #1772 P3-1 and #1773 P3-1).** The process on the socket must be the daemon's user (the kernel's uid for the peer, and the real uid of `/proc/<pid>/status`) and must be the same process (its start time in `/proc/<pid>/stat`) before and after `uid_map` is read; a missing `cred` or a pid of 0 or less is refused, with a test for each.
  - **A workspace made before CONTAINER-UID** shows the existing word `workspace_ownership` (its lists lack `<C>`); the word is closed and carries no sentence, so the console's plain-language table (ADR-038 A6) says "made before CONTAINER-UID? delete it and create it again" next to it (review #1773 P3-5).
