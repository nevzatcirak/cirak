# ADR-022 Amendment A2: several agents of a project share a workspace, or split over named ones; its limits are the project's (SHARE-WS)

Date: 2026-12-26. Status: **PROPOSED** (task #1932, a record only: no product code before its review; two reviews follow). Decisions **D128** and **D129** on #117 (the maintainer). **Numbering:**
ADR-022 has the amendment A1 (workspaces for cloned projects, with its slice records WP2 and WP4); this is the next one. It changes A1 where it says so (section 2.4, the branches; section 3, the identity).

- **D128:** "aynı projede çalışan 4 worker varsa hepsine ayrı container mı ayaklandıracağız; ajanlar aynı container'ı paylaşabilmeli, 2+2 ayrılabilmeli". Several agents of one project **share** one workspace
  by default, and the person can **split** them into groups over several workspaces of the same project.
- **D129:** "Container sınırları projeye göre ayarlanırsa daha dinamik olur, yoksa statik yaparsak sorun yaşarız." The limits of a workspace (memory, CPU, processes, disk, simultaneous runs) belong to
  the **project**: the template gives the default and the ceiling, the project its own values.

## 1. What is true today (read off the code at `049da4a`)

- **One workspace per project.** Its id is fixed by its root: `ws_` and base32 of `sha256("cirak-workspace-v1\0" + bridge_id + "\0" + root)` (`workspaceIDFor`, `cmd/cirak/workspaceensure.go:186`); the
  root is `<clone_root>/<name>`. `create_session{project}` finds or makes exactly that workspace, seeds it (one `git clone` into `/work` itself, from the Bridge's own clone of the project) and starts it.
- **Every session shares `/work`.** A session's run directory is `/work` or a `subdirectory` of it; nothing keeps two sessions out of the same directory. A1 section 2.4 says so: "one clone per workspace, at
  `/work` itself ... a branch per session is the agent's own `git switch`/`git worktree` inside the workspace; the Bridge manages none" (`docs/adr/ADR-022-A1-workspaces-for-cloned-projects.md:98`).
- **What serialises runs.** A run of a session is refused while the same session runs (`SESSION_BUSY`, the executor's per-session map). In the container, the agent's holder scan
  (`HolderScan`, `CwdRelated`) refuses a start (`workspace_session_held`) while any Claude runs in the same directory, one below it or one above it. **Two runs in two sibling directories of one
  workspace are already allowed**; a run at `/work` and one at `/work/a` are not. The lifecycle's lock (`wslife.Manager.lock`) is held around a start only, not for a run.
- **One trust domain.** The container, its `~/.claude`, its profile and its one Claude token (`/run/secrets/claude_oauth_token`) are the workspace's; every run in it is the same uid.
- **Limits are the template's.** `cpus`, `memory_mib`, `pids` (caps 8, 32 GiB, 4096) are set at create (`BuildBody`) and never changed; `disk_gib` is no container limit, only the free-space check
  (`CheckSpace`: free at least `max(10 GiB, 2 x disk_gib)`, at create and start, skipped under an xfs project quota). The work body check (`pinnedWorkBody`) does not look at memory, CPU or pids; the
  engine's allowlist has no update call. `max_workspaces` (default 8) counts every record that is not deleted; `projects.max_projects` counts bound workspaces.
- **Leftovers (D122)** are counted per container (the daemon's process list against the run's baseline) and kept per workspace (the largest count since the last stop); a sibling's process that is
  reparented to the container's first process after this run's baseline counts as this run's (`reap.go`). It only makes the idle stop later (240 minutes), never refuses.

## 2. One agent, one directory (D128, sharing)

**2.1 The layout.** A workspace made after this amendment has the layout **2**: `/work/<agent>/` per agent, siblings, each its own repository. The seed becomes `/work/main` (the agent `main`, the first
one). An agent's name is `^[a-z][a-z0-9-]{0,15}$`, unique in its workspace; the Bridge gives one when the person does not (`a2`, `a3`, ...). A session belongs to one agent and runs in its directory or a
subdirectory of it, so the holder scan sees two agents as unrelated and **two runs of two agents may run at the same time**; two sessions of one agent take turns, as today. A workspace made before has the
layout **1** (`/work` is the one repository) and keeps it: it has the one agent `main` and nothing changes for it (section 3.4 on how a person gets sharing for such a project).

**2.2 How an agent's copy is made: neither a worktree nor a shared object store.** The planner asked which of `git worktree` and a clone with a shared object store survives a hostile repository and a
removed neighbour better. **Neither does well enough, and a third way is better:**

- *`git worktree`:* every worktree's `.git` is a file that points into the first repository's `.git/worktrees/<name>`; the refs, the config, the hooks directory and the object store are one. Removing
  the first agent's directory breaks every other one; an agent (or a hostile repository's content run by it) can rewrite the shared config (`core.hooksPath`, `core.fsmonitor`) and every neighbour's next
  git command runs it.
- *A clone with `--shared` (alternates):* the objects are the neighbour's; its `git gc` or its removal makes the copy unreadable, and a neighbour can plant objects that the copy then trusts.
- **Chosen: an independent clone from the Bridge's own clone,** by the same code and the same command line as the seed (`git clone --no-local --no-hardlinks --template= --no-tags --single-branch`, then
  `remote set-url origin`): the source is the Bridge's own clone of the project, never a directory the container wrote, so no hostile repository is read by a host git; nothing is shared between two
  agents' repositories, so a removed or broken neighbour costs nothing. **The price** is the disk: one repository per agent (the work tree and its objects), which `disk_gib` and the watermark bound
  (section 5); a repository of 1 GB with four agents takes 4 GB.
- **Where it is made:** in a directory of the Bridge's own that the container never sees (`<state_dir>/<id>/stage/<agent>`, 0700), then moved into `work/` by one `renameat2(RENAME_NOREPLACE)` through a
  descriptor of `work/` opened without following a link: the container (which can write `work/`) cannot plant a link or a directory of that name to have the Bridge write elsewhere; a name that is
  taken refuses (`workspace_agent_exists`). The stage directory is on the same file system as `work/` (both under `<state_dir>/<id>`).
- **Its branch:** the Bridge creates `cirak/<agent>` in the new copy before it is moved (the copy is still its own, made from its own clone), from the branch the seed took. **This changes A1 section 2.4**
  ("the Bridge manages none"): the Bridge manages exactly one branch per agent, at its creation, and never touches a repository after it is in `work/`.

**2.3 How work comes back together.** Through branches only: an agent reaches its neighbours' repositories as plain directories (`git fetch ../a2 cirak/a2`), which is the one trust domain the workspace
already is (2.4). The push to the remote is a later slice (A1's "push" record), per agent and per branch.

**2.4 What is shared, and therefore what may never be.** The container and its limits, the download and tool cache (`/home/ws/.cache`, A10), the application ports, the profile and its one Claude token,
`~/.claude` (every agent's transcripts are in one directory: an agent can read another's). **Agents of one workspace are one trust domain: they can read and change each other's files.** Therefore: **two
profiles are never in one workspace** (a project whose agents need two Claude accounts, or two egress rules, is split, section 3), and nothing in this record claims an agent is isolated from its
neighbour; the holder scan is a guard against two writers on one transcript by mistake, not a wall.

**2.5 A bound on simultaneous runs.** A template key `max_runs` (default 4, at most 16) bounds the runs of one workspace that run at the same time; one more is **refused** with the new closed word
`workspace_runs_full` and the sentence "The workspace already runs N agents at once, its limit; try again when one has finished, or split the project's agents over two workspaces." (no queue in this record:
a queued run is a run whose start the person does not see, DQ-3). The bound is counted where the starts are made (the provider's spawner, per workspace, under its own mutex), not from the container.

## 3. Splitting: named workspaces of a project (D128)

**3.1 Identity.** A project may have several workspaces, each with a **name** (`^[a-z][a-z0-9-]{0,15}$`; `main` is the default). The id of a named workspace is `ws_` and base32 of
`sha256("cirak-workspace-v2\0" + bridge_id + "\0" + root + "\0" + name)`; **for `main` it stays the v1 id** of today, so every existing record is the project's `main` with nothing to do for the person. The
binding's identity becomes the project plus the name: the record gets `Binding.Workspace` (empty means `main`, which is what every existing record has).

**3.2 Chat.** `create_session{project, workspace, agent}`: `workspace` (default `main`) names the workspace and makes it when it does not exist (the same admission as today); `agent` (default: a new one)
names the agent in it, or a new agent when the name is new. 4 agents as 2+2 is two names: `create_session{project:"p", workspace:"main"}` twice and `create_session{project:"p", workspace:"b"}` twice.

**3.3 Caps.** `max_workspaces` (all workspaces of the Bridge) stays; a new `projects.max_workspaces_per_project` (default 4, at most 16) bounds the names of one project; `projects.max_projects` keeps
counting projects, not workspaces. The disk watermark stays and grows (section 5.4).

**3.4 A project made before.** Its `main` workspace has the layout 1 and one agent. Sharing for it means a second name (`workspace:"b"`, layout 2), or deleting `main` once it is exported (W6) and making it
again (layout 2). Moving a layout-1 `/work` to `/work/main` in place is not done: the container mounts `/work` and code-server opens it; a move under running sessions loses their paths (DQ-1).

## 4. Leftover processes and Stop with several agents (D122)

- **Whose a leftover is:** the workspace's. The count is per container and cannot tell two agents' processes apart from outside (the daemon's process list has no directory). It is kept as today, the
  largest count since the last stop; with parallel runs it **over-counts** (a sibling's process can be counted as this run's), which only makes the idle stop later. The guard of the run's own session is
  released only when the agent's holder scan, asked for the run's own directory, answers none (as today, D126); a sibling running in its own directory is not related to it and does not withhold.
- **The baseline with parallel runs:** taken per run at its start, excluding the trees of the other live runs of the Bridge (as `reap.go` does today); a process a sibling starts after this baseline and that
  is reparented to the first process is counted for both (over-count, the safe direction).
- **Stop with one agent running:** refused `workspace_busy`, as today; the person stops the agent's run first (interrupt) or waits. A Stop of the workspace stops every agent: it is never "stop one agent's
  directory". A later record may add "stop when the last run ends" (DQ-4).

## 5. Limits belong to the project (D129)

**5.1 Where they live.** In the **project's settings**, edited in the console by the operator role only (never through Chat or MCP: an agent must not raise its own limit), applied to every workspace of the
project, with an override per workspace name. The values: memory (MiB), CPUs, processes, `disk_gib` (the watermark's input and, under an xfs quota, the quota) and `max_runs`. The **template** keeps the
default (what a project without settings gets) and gains a **ceiling** per value (`max_memory_mib`, `max_cpus`, `max_pids`, `max_disk_gib`, `max_max_runs`); a project's value above its template's ceiling
is refused in the console. The host has a ceiling for the sum (5.4). The record (`workspace.Record`) gets `Limits`: the values **applied** to its container, as last applied (not the settings' wish).

**5.2 Changed in place, nothing lost.** The engine's `POST /containers/{name}/update` changes `Memory`, `MemorySwap`, `NanoCpus` and `PidsLimit` of a container "without having to recreate it" (Docker
Engine API v1.57, ContainerUpdate). The allowlist gains exactly that call for a workspace's own container (`cirak-ws-<id>`), with a closed body (those four keys and nothing else, checked before it is
sent, like the connect call's body). `MemorySwap` is always set equal to `Memory` (no swap above the limit, as the create body's intent). Rules:
- **Raising** a value is applied to a running container at once, then written to `Record.Limits`.
- **Lowering** memory is applied only to a **stopped** container (at the next start, before `StartContainer`): lowering under the current use of a running container would make the kernel reclaim or kill a
  run's process. Lowering CPU or pids is applied at once (it slows, it does not kill; a pids value under the current count refuses new processes only).
- **The work body check** (`pinnedWorkBody`) learns the three values: the container's `Memory`, `NanoCpus` and `PidsLimit` must be exactly `Record.Limits` (a container whose limits were changed by
  anyone else is `workspace_work_body`); the record accepts exactly the recorded value, and the update writes the record only after the daemon answered.
- **Rootless:** the daemon's limits work only with cgroup v2 and systemd, and "typically, only `memory` and `pids` controllers are delegated to non-root users by default" (Docker rootless tips, "Limiting
  resources"); a CPU limit needs `Delegate=cpu ...` for the daemon's user. The host check (`cirak host check`) and the runbook gain that line; without the `cpu` controller the CPU value is shown "not
  enforced on this host". **UNVERIFIED** here (no daemon): whether `update` on a running rootless container applies each value at once.

**5.3 A sensible start value, as a proposal.** The console proposes values from the number of agents the project has asked for and what the repository is (read by the toolchain detection of A11, its
version files only): per agent 1.5 GiB for Go, Node and Python, 3 GiB for a Maven or Gradle build, plus 0.5 GiB for the workspace itself; CPUs `min(agents, 4)`; processes 512 per agent; `max_runs` the
number of agents. It is a **proposal the operator accepts or edits**, never applied by itself.

**5.4 A limit is a cap, not a reservation: the host rule.** Several workspaces may together have more memory in their limits than the host has (most of them idle); the kernel does not reserve it. The rule:
- **Memory:** a new host key `workspace.host_memory_mib` (default three quarters of the host's memory, read at start-up) bounds the **sum of the memory limits of the running workspaces**; a start that would
  pass it is refused `workspace_host_full` ("The host has no room for this workspace's memory; stop another workspace or lower a limit."). The overcommit beyond it is the operator's choice (raise the key).
- **Disk:** the watermark stays per start (free at least `max(10 GiB, 2 x disk_gib)`) and is joined by a sum: the `disk_gib` of every workspace that is not deleted may not pass `workspace.host_disk_gib`
  (default: the state directory's file system size minus 10 GiB) at create or when a project's `disk_gib` is raised; under an xfs project quota the quota is the bound and the sum is not counted.
- **CPU and processes** are not summed: they slow, they do not fail the host.

**5.5 Say when a limit hurts.** A run that ended by a signal 9 is checked against the daemon: the container's `State.OOMKilled` ("killed because it ran out of memory since the container was last started",
Docker Engine API, ContainerState) is read before and after the run, and the engine's `oom` event of that container in the run's time window (a new allowlisted `GET /events` with exactly the filters
`container` and `event=oom`, bounded by `since` and `until`). Either one says the run ended out of memory: the run's error becomes the closed word `workspace_out_of_memory` and the sentence "The run ended
because the workspace ran out of memory (its limit is N MiB); raise the project's memory in its settings." The workspace page shows use against the limit (the engine's one-shot stats, `GET
/containers/{name}/stats?stream=false`, memory and pids only).

## 6. Chat and the console

- `list_catalog` gives each project its workspaces (`name`, `state`) and each workspace its agents (`name`, `directory`, `running`).
- The `create_session{project}` answer's `workspace` object gains `name`, `agent` and `directory`.
- The console's workspace page shows its agents (name, directory, branch, running or not, last run), the limits as applied against their use, and the project's settings link; the project page lists its
  workspaces with their names.
- **The archive (WP4)** of one agent's sessions removes that agent's directory (`work/<agent>`) only after its sessions are archived and its branch is exported (A1's export), by the same pinned removal as
  W6's delete, and never a neighbour's; the agent `main` of a layout-1 workspace is never removed this way (its directory is `/work`).

## 7. Slices

1. **The project's limits and the change in place (D129, first: useful before any sharing).** Project settings in the console (operator only), template defaults and ceilings, `Record.Limits`, the update
   call with its closed body, `pinnedWorkBody` checking the recorded values, lowering memory only when stopped, the host memory sum, the out-of-memory sentence and the use on the page, the rootless `cpu`
   delegation line in the host check and the runbook.
2. **Named workspaces (splitting).** The v2 id with `main` kept as v1, `Binding.Workspace`, `create_session{workspace}`, `max_workspaces_per_project`, the disk sum, `list_catalog` names.
3. **Agents in one workspace (sharing).** Layout 2 for new workspaces, the agent copy (stage, clone from the Bridge's own clone, `cirak/<agent>`, `RENAME_NOREPLACE`), `create_session{agent}`, `max_runs` and
   `workspace_runs_full`, the page's agents, the archive of one agent's directory (after WP4, PR #1936).
4. **Bringing work back** (later): the push per agent and branch (A1's push record).

## 8. Design questions

- **SHARE-WS-DQ-1:** a layout-1 workspace (made before) keeps `/work` as its one repository and gets sharing only through a second name or a re-made `main`. Is that acceptable, or must the slice move
  `/work` to `/work/main` in place for a stopped workspace (which changes the container's mounts and needs a new container)?
- **SHARE-WS-DQ-2:** an agent's copy is an independent clone from the Bridge's own clone (no shared objects, N times the disk). Is the disk acceptable, or is a shared object store wanted despite section 2.2?
- **SHARE-WS-DQ-3:** a run over `max_runs` is refused with a plain word. Refuse (this record), or queue it?
- **SHARE-WS-DQ-4:** Stop with one agent running stays refused (`workspace_busy`). Keep it, or add "stop when the last run ends"?
- **SHARE-WS-DQ-5:** the Bridge creates the branch `cirak/<agent>` in a new agent's copy, which changes A1 section 2.4 ("the Bridge manages none"). Confirm.
- **SHARE-WS-DQ-6:** the host ceilings `workspace.host_memory_mib` (default three quarters of the host's memory) and `workspace.host_disk_gib` (default the file system minus 10 GiB): the defaults, and whether a
  start over the memory sum is refused or only warned.

## 9. What this record does not claim

- It builds nothing; every value and word above is a proposal for its review.
- **UNVERIFIED** here (no daemon may be touched): a rootless `update` on a running container, the `oom` event of a rootless daemon, the one-shot stats of a rootless container.
- Agents of one workspace are not isolated from each other (2.4); the record does not make them so.
