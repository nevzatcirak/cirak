# ADR-022 Amendment A2: several agents of a project share a workspace, or split over named ones; its limits are the project's (SHARE-WS)

Date: 2026-12-26. Status: **ACCEPTED** by D139 (section 10; it was **PROPOSED** in task #1932, a record only: no product code before its review; two reviews follow; revised by FIX-1950, task #1988, for
the five P2 and the P3s of review #1964). Decisions **D128** and **D129** on #117 (the maintainer). **Numbering:**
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
- **The steps, in order (review #1964 P2-4).** The seed (`internal/workspace/seed`) is built for a workspace whose container never ran (`stillNeverStarted`, the `copying`/`done` marker); an agent's
  copy is made into a workspace that may be running, so it is its own sequence that reuses the seed's pieces, not the seed's proof:
  1. **Free space first.** `CheckSpace` (`docker/quota.go`) runs today at create and start only; the stage clone is a third place that fills the disk, so the same check (free at least
     `max(10 GiB, 2 x disk_gib)`, skipped under an xfs project quota) runs before the clone, and a refusal is `workspace_storage` with nothing made.
  2. **The clone** into the stage, by the seed's command line (above), from the Bridge's own clone **as it is at that moment** (P3-2: no refresh precedes an agent's copy in this record; WP5's
     refresh runs once before the first seed. Two agents made on different days may therefore start from different commits; the page shows each agent's start commit. Whether a refresh should
     precede each copy is **SHARE-WS-DQ-11**).
  3. **The checks of the seed on the copy:** `.git/logs` removed (a reflog would name the source path and the host's identity) and `projects.VerifyClone` against the project's remote; a copy that fails
     is removed from the stage and the call is `workspace_storage`.
  4. **The branch** `cirak/<agent>` (below).
  5. **`GrantTree` in the stage, before the rename.** The clone is the Bridge's own files (git makes them 0644/0755); the container's user writes them only through the access list `GrantTree`
     (`docker/grant_linux.go`) sets. A directory moved in by `rename` **keeps its own access list**: the default list of `work/` is applied only to what is created in it, never to what is moved into
     it. Without this step the agent could not write its own `/work/<agent>`. `GrantTree`'s entry bound applies; a tree past it is removed from the stage and refused (`workspace_storage`).
  6. **The rename** (above). A name that appeared in `work/` meanwhile (the container made it) is `workspace_agent_exists`, the analogue of `seed_started`: the stage copy is removed and nothing in
     `work/` is touched.
- **Under an xfs project quota (P3-4, UNVERIFIED: no xfs here)** a rename across two **project ids** fails (`EXDEV` with project inheritance), so the condition is not "the same file system" but "the same
  project": `quota.go` gives one project per workspace directory, `<state>/<id>/stage` and `<state>/<id>/work` are both in it, and the stage clone therefore **counts against the workspace's quota** while it
  is made.
- **Its branch:** the Bridge creates `cirak/<agent>` in the new copy before it is moved (the copy is still its own, made from its own clone), from the branch the seed took. **This changes A1 section 2.4**
  ("the Bridge manages none"): the Bridge manages exactly one branch per agent, at its creation, and never touches a repository after it is in `work/`. It is made with the hardened command line of A1
  section 5 and **without a checkout** (`git branch cirak/<agent>` then `git symbolic-ref HEAD refs/heads/cirak/<agent>`, not `git switch -c`: no filter and no hook runs, P3-1). A repository whose own
  branch is named `cirak` blocks `cirak/<agent>` (a ref cannot be both a branch and a directory of branches): the copy is removed from the stage and the call is refused with the closed word
  `workspace_agent_branch`.
- **Git's trust of the agent's directory (D133, P3-1).** Layout 2 puts each repository at `/work/<agent>`; the workspace's pinned `GIT_CONFIG_GLOBAL` trusts them by `safe.directory = /work/*`, which git
  understands from **git 2.46** on (A8 section 10). The images carry 2.47; on an older git every agent directory is "dubious ownership" (layout 1 needed only `/work`). A template whose image has a git
  older than 2.46 is therefore refused layout 2 (its workspaces keep layout 1). The pinned file is per workspace, so a second name changes nothing there.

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

**3.1a Several workspaces on one root (review #1964 P2-5).** Today the code keys a workspace on its **root**: `workspaceIDFor(bridgeID, root)` (`cmd/cirak/workspaceensure.go`) is the only derivation, the
ensurer's `ids` map goes from the fixed ID to the root, a found record is refused when `have.Root != root`, one lock is held per root, and `RootOf`/`RootResolver` map a session's directory back to its
root because the caps of `create_session` count sessions per root. With several names on one root, slice 2 changes each of them:
- **The derivation** takes the root and the name (`workspaceIDFor(bridgeID, root, name)`, the v1 id for `main`); the ensurer's map becomes ID -> (root, name), and a found record must match both
  (`have.Root == root` and `have.Binding.Workspace == name`, empty for `main`).
- **`RootOf`/`RootResolver`** keep answering the root (a session of any name of a project is that project's), and gain a sibling `WorkspaceOf(dir)` that answers the ID, for the pages and the per-name
  counts.
- **The lock** stays one per root: the first create of two names of one project is serialised (both clone from one Bridge clone, and the refresh of WP5 must not run under a seed). It is held for the
  create and the seed, never for a run.
- **The per-root session caps** count the sessions of every name of the root together (the project's cap, as today); whether each name should also have its own cap is **SHARE-WS-DQ-10**.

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
Engine API v1.57, ContainerUpdate). The allowlist gains exactly that call for a workspace's own container (`cirak-ws-<id>`), with a closed body (at most those four keys and nothing else, checked before
it is sent, like the connect call's body). **Swap is undecided (review #1964 P2-1):** `BuildBody` (`internal/workspace/docker/body.go`) sets `Memory`, `NanoCpus` and `PidsLimit` and **no `MemorySwap`**,
so today's containers have the daemon's default swap, not "no swap above the limit". Two options, **SHARE-WS-DQ-8**:
  - *(a)* set `MemorySwap = Memory` at create too, pin it in `pinnedWorkBody`, and send it with every memory update. Every older work container then fails the work body (as the `/tmp` case did,
    HOLDER-DQ-1) and must be re-made.
  - *(b)* leave swap out entirely: the update's body has no `MemorySwap` and the create stays as it is.

  How the daemon answers a `Memory` raise over an existing `MemorySwap` in one call, and what its default swap is under rootless, is **UNVERIFIED** (no daemon). Rules:
- **Raising** a value is applied to a running container at once, then written to `Record.Limits`.
- **Lowering** memory is applied only to a **stopped** container (at the next start, before `StartContainer`): lowering under the current use of a running container would make the kernel reclaim or kill a
  run's process. Lowering CPU or pids is applied at once (it slows, it does not kill; a pids value under the current count refuses new processes only).
- **The daemon's API range (P3-7).** The update call is enabled only when the daemon's `GET /version` (which the engine already reads) answers an API version whose `ContainerUpdate` has every field
  the body sends; an older daemon keeps the create-time limits and the console says the change needs a re-made workspace. The version cited above was not checked from here.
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
- **The sum is checked on every path that raises it (review #1964 P2-2),** not only at a start: a **raise of a running workspace** (5.2, applied at once) and a **project-wide setting** (5.1, applied to
  every workspace of the project, so its raise counts once per running workspace of the project) are checked against the same sum before any update is sent; for a project-wide setting the whole
  change is checked at once, never one workspace after another. Whether such a raise over the sum is **refused** (as a start is) or **applied with a warning** on the settings page is
  **SHARE-WS-DQ-9** (with DQ-6); either way a raise that is applied to the stopped workspaces only waits for their start, where the start's own check applies.
- **Disk:** the watermark stays per start (free at least `max(10 GiB, 2 x disk_gib)`) and is joined by a sum: the `disk_gib` of every workspace that is not deleted may not pass `workspace.host_disk_gib`
  (default: the state directory's file system size minus 10 GiB) at create or when a project's `disk_gib` is raised; under an xfs project quota the quota is the bound and the sum is not counted.
- **CPU and processes** are not summed: they slow, they do not fail the host.

**5.5 Say when a limit hurts.** A run that ended by a signal 9 is checked against the daemon, and only when **the Bridge did not send that kill itself** (its own SIGKILL after the interrupt's grace,
the wall-clock cap, a person's interrupt, a stop: each is recorded with the run and is never an out-of-memory). The container's `State.OOMKilled` is a **flag of the container, not of a run**: it stays true
from the first out-of-memory kill until the container's next start (from memory of the daemon, **UNVERIFIED** here), so in a workspace that lives for days it says nothing about a later run by itself.
The signal is therefore (review #1964 P2-3):
- the **change** of `State.OOMKilled` from false (read at the run's start) to true (read at its end), or
- an `oom` event of that container **inside the run's own window** (from its start to its end), from a new allowlisted `GET /events` with exactly the filters `container` and `event=oom`, always bounded
  by both `since` and `until` (it is a stream otherwise) and by a time limit of its own (P3-3).

Either one, with no kill of the Bridge's own, makes the run's error the closed word `workspace_out_of_memory` and the sentence "The workspace ran out of memory while this run was going (its limit is N
MiB), and a process of it was ended; raise the project's memory in its settings." With several agents in one container the kernel picks the process to end, which may be a sibling's: the sentence speaks of
the **workspace**, never "your run". The workspace page shows use against the limit (the engine's one-shot stats, `GET /containers/{name}/stats?stream=false`, memory and pids only). The engine's
allowlist accepts no query today except the one of `top` (`engine.go`): `/events` and `stats` each get a validator of their own (exactly these parameters, values of the closed shape).

**Built (OOM-SENTENCE, task #2264; FIX-2267, task #2279):** the **second** signal, the daemon's `oom` event of the workspace's harness container **inside the run's own window**: the
spawner takes the window's start just before the run's exec (with the container's `State.StartedAt` and the Bridge's own stop count), and only when the run ended by SIGKILL the
provider asks `GET /events?since=<s>&until=<u>&filters={"container":["cirak-ws-<id>"],"event":["oom"],"type":["container"]}`: whole seconds (the start rounded down, the end rounded
up, so the daemon answers what it has and ends the answer), a window of at most a week, the answer bounded like every answer, and each event checked again (its kind, its container, its
time inside the window to the nanosecond). The engine's own validator (`eventsQueryOK`) refuses any other query before sending it. The daemon emits one `oom` event for each kill, so a
second kill in the same container is said too, also the one after a person raised the memory in place as the sentence advises (review #2272 P2-1: the first signal, the **change** of
`State.OOMKilled`, missed every kill after the first because the flag stays true until the next start; it is no longer used). The **same container start** (`State.StartedAt` unchanged)
and **no stop of the Bridge's own** between (counted before it asks the daemon) are still required. A start that cannot be inspected, and an events answer that fails or cannot be read,
say nothing for that run. The run's error is `<code or reason>: workspace_out_of_memory: <sentence>` for a failed or unknown end whose exit **stayed known** (a known exit that a live
process group turns into an unknown one is not told, review #2272 P3-4; the verdict and the guard rules are unchanged; a completed or interrupted run is never told), Chat reads it in
`get_execution_result`'s error, and the console's execution row shows the sentence. The Bridge never sends SIGKILL to a run itself (the escalation stops at SIGTERM, ADR-021 section 4), so
"its own SIGKILL after the interrupt's grace" above is the daemon's kill of a stop, which the stop count covers. **Limit (UNVERIFIED here):** the daemon keeps its recent events in memory
only (a bounded log, lost at its restart), so a kill whose event was pushed out or lost is not said; the sentence is never said without one.

## 6. Chat and the console

- `list_catalog` gives each project its workspaces (`name`, `state`) and each workspace its agents (`name`, `directory`, `running`).
- The `create_session{project}` answer's `workspace` object gains `name`, `agent` and `directory`.
- The console's workspace page shows its agents (name, directory, branch, running or not, last run), the limits as applied against their use, and the project's settings link; the project page lists its
  workspaces with their names.
- **The archive (WP4)** of one agent's sessions removes that agent's directory (`work/<agent>`) only after its sessions are archived and its branch is exported (A1's export), by the same pinned removal as
  W6's delete, and never a neighbour's; the agent `main` of a layout-1 workspace is never removed this way (its directory is `/work`).

  **Built (AGENT-ARCHIVE, task #2264; FIX-2270, task #2279):** from the console's template `POST /workspaces/{id}/agents/{agent}/archive` (`{"confirm":"<agent>"}`, ADR-031's
  twenty-seventh), on the workspaces socket, `wslife.Manager.ArchiveAgent` runs, under the workspace's lock and with its own `archive_agent` lines, **only in a stopped workspace**
  (`workspace_not_stopped`): every agent of a workspace shares its one container, its uid and the whole `/work`, so a run of another agent, a run in `/work` itself or a person's
  terminal could write into the agent's tree, and only a stopped container keeps them all out (review #2273 P1-1). (1) The provider's **mark**: a door on the workspace's own Start
  (a start is refused, `workspace_agent_archiving`, until the archive ends; the mark is not taken while a start is inside the door, nor while another archive of the workspace runs,
  `workspace_busy`), and then the daemon must say the workspace is stopped; (2) **A1's export of the agent alone**: the export helper (the same closed container, the work tree
  read-only) with `cirak-ws-run export <max-bytes> <agent>`, which writes the files of `/work/<agent>` only: the bundle of every ref, the tracked changes, the untracked files, the
  stash count and `<agent>.refs` (HEAD and every ref with the object it names, `show-ref --head`), and the workspace's transcripts; a repository of its own anywhere below the agent's
  top (a nested clone, a linked worktree's `.git`) refuses it (`workspace_agent_nested_repo`), because git never looks inside one; (3) the export **verified** by the archive itself
  and holding **no stash** (`workspace_has_stashes`); (4) the agent's **sessions archived** (those under `work/<agent>`); (5) the **pinned removal** of `work/<agent>`: only against
  the export this archive just made (at most 30 minutes old), re-verified (hashes, sizes, modes, owner; holding this agent's diff), the workspace's directory, `work/` and the agent's
  directory real directories of the Bridge's own, `work/.git` absent (layout 1 is `workspace_agent_layout`), the workspace still stopped, and then **the same helper runs again and
  what it writes must be the export's, byte for byte** (the refs, the tracked changes, the untracked files and the stash count): any work written after the export refuses
  (`workspace_agent_changed`) and nothing is removed. What the Bridge's uid cannot remove is emptied by a cleaner that mounts the agent's directory alone. A removal that fails takes
  the label off the agent's sessions again. The workspace's record and container are untouched; an export is never removed. **What the export does not keep** (the project page's
  agents card says it, before the person types the name; `wslife.AgentArchiveNotKept`): the files git ignores (an `.env`, build outputs, caches), linked worktrees' files, hooks, the
  reflog and the repository's own configuration. **The page's button (AGENT-ARCHIVE-BTN, task #2297):** the agents card of one project's page carries each workspace's ID and, when the console's workspaces socket is on and the Bridge has an artifact directory, an **Archive** column: a button only in a **stopped** workspace and for an agent of its own directory (`/work/<agent>`); a running workspace says "Stop the workspace first.", and the one agent of a workspace made before agents says it is not archived. The button opens a disclosure that says **what the export keeps and what it does not keep** (review #2288 P3-1) **before** the field where the person types the agent's name; the button is enabled only when the name is typed exactly, and sends one `POST` of `{"confirm":"<agent>"}` with the console's action header. Each refusal is said in plain words; a success says where the export lies (the Bridge's `workspace.artifact_dir`, under the workspace's ID and the export's UTC time). The project page's own script is at its cap, so the button has a script of its own, `dashboard-agents.js` (4 KiB, outside the D94 sum, as D107, D112 and D162's), loaded only when a button is on the page. An export older than 30 minutes is refused with `workspace_receipt`, whose sentence says so and says to archive the agent again (review #2288 P3-3).

## 7. Slices

1. **The project's limits and the change in place (D129, first: useful before any sharing).** Project settings in the console (operator only), template defaults and ceilings, `Record.Limits`, the update
   call with its closed body, `pinnedWorkBody` checking the recorded values, lowering memory only when stopped, the host memory sum on a start **and on every raise**, the out-of-memory sentence (the change of the flag, never a kill of the Bridge's own) and the use on the page, the rootless `cpu`
   delegation line in the host check and the runbook.
2. **Named workspaces (splitting).** The v2 id with `main` kept as v1, `Binding.Workspace`, the ensurer's map, lock and `RootOf` for several names on one root (3.1a), `create_session{workspace}`, `max_workspaces_per_project`, the disk sum, `list_catalog` names.
3. **Agents in one workspace (sharing).** *(Built by SHARE-1, task #2012: section 11.)* Layout 2 for new workspaces (git 2.46 or later in the image), the agent copy (free space, stage, clone from the Bridge's own clone, the seed's checks,
   `cirak/<agent>` without a checkout, `GrantTree` in the stage, `RENAME_NOREPLACE`), `create_session{agent}`, `max_runs` and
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
- **SHARE-WS-DQ-7** (review #1964 P3-6): `create_session{workspace:"b"}` makes a workspace, so the **number** of a project's containers (up to `max_workspaces_per_project`) is in Chat's hands while their
  **limits** are the console's only. May Chat make a named workspace, or only the console (Chat then only uses the names that exist)?
- **SHARE-WS-DQ-8** (P2-1): swap. (a) `MemorySwap = Memory` at create too, pinned (older work containers are then refused and re-made, like HOLDER-DQ-1), or (b) swap left out of the update and the create.
- **SHARE-WS-DQ-9** (P2-2, with DQ-6): a raise of a running workspace, or a project-wide setting, that would pass the host memory sum: refused, or applied with a warning?
- **SHARE-WS-DQ-10** (P2-5): the session caps of `create_session` count per root (the project). Do they count every name of a project together (this record), or does each name get its own cap as well?
- **SHARE-WS-DQ-11** (P3-2): does a refresh of the Bridge's clone (WP5) precede each agent's copy, so that every agent starts from the remote's tip, or only the first seed (this record)?

These questions are the maintainer's (D19): nothing above decides them.

## 9. What this record does not claim

- When proposed it built nothing; every value and word above was a proposal for its review. Section 10 says what D139 decided and what slice 1 (LIMITS-1, #2011) built; section 11 says what slice 3 (SHARE-1, #2012) built; slices 2 and 4 are still unbuilt.
- **UNVERIFIED** here (no daemon may be touched): a rootless `update` on a running container, the `oom` event of a rootless daemon, the one-shot stats of a rootless container.
- Agents of one workspace are not isolated from each other (2.4); the record does not make them so.
- **UNVERIFIED** as well: the lifetime of `State.OOMKilled` (5.5), the daemon's default swap and its answer to a memory raise over it (5.2), `EXDEV` across xfs project ids (2.2), and the API version
  that first has every `ContainerUpdate` field (5.2).
- **At acceptance** A1 section 2.4 gets one line pointing here (the Bridge then manages the one branch `cirak/<agent>`); until then A1 is unchanged.

## 10. Decided (D139) and as built

**The answers of D139** (comment 8095488027 on #117), recorded as decided; section 8 above is the question as it was put:

| Question | D139 |
|---|---|
| SHARE-WS-DQ-1 | Accepted: a layout-1 workspace gets sharing through a second name or a re-made container; no in-place move of `/work`. |
| SHARE-WS-DQ-2 | Independent clones from the Bridge's own clone; no shared object store. |
| SHARE-WS-DQ-3 | A run over `max_runs` is refused in plain words, not queued. |
| SHARE-WS-DQ-4 | Stop with a running agent stays refused. |
| SHARE-WS-DQ-5 | Confirmed: the Bridge creates `cirak/<agent>`. |
| SHARE-WS-DQ-6 | The proposed defaults; a start over the memory sum is refused. |
| SHARE-WS-DQ-7 | D136: Chat may make a named workspace, up to the number the console sets. |
| SHARE-WS-DQ-8 | (a): `MemorySwap = Memory` at create, pinned, and sent with a memory change; older containers are re-made by the upgrade task (#2009); the real-Docker test shows one raise and one lowering. |
| SHARE-WS-DQ-9 | A raise that would pass the host sum is refused, with the numbers in the message. |
| SHARE-WS-DQ-10 | The session caps count every name of a project together. |
| SHARE-WS-DQ-11 | The Bridge's clone is refreshed before each new agent's copy; the copy is made from what is there, and says so, when the refresh fails. |

**Slice 1, PR 1 as built (LIMITS-1, #2011, rc.23).**

- **Template.** A format-2 template may name ceilings in its `limits` object: `max_memory_mib`, `max_cpus`, `max_pids`, `max_disk_gib` (each from the template's own value up to the code's bound: 32 GiB, 8 CPUs, 4096
  processes, 200 GiB). **A template that names none has the code's bound as its ceiling** (a choice of this slice; `max_max_runs` waits for slice 3, which is the one that enforces `max_runs`).
- **Project.** `projects.Entry.Limits` (`memory_mib`, `cpus`, `pids`, `disk_gib`, `max_runs`; a zero field is the template's own value) in the registry file, written only by `Registry.SetLimits`. The console's
  `POST /projects/{name}/limits` (the gate's twelfth template, the projects socket's third; the same CSRF, Origin, operator and strict-body checks; **operator only, never Chat or MCP**) stores it after the Bridge has
  checked it as a whole against the ceilings of `workspace.default_template` and the host memory sum; a refusal carries the closed reason (`over_ceiling`, `host_full`, `no_template`, `bad_value`), the field and the
  numbers. `max_runs` is stored and not yet enforced (slice 3).
- **Workspace.** `workspace.Record.Limits` (the values applied to the container: the project's, else the template's) is written at create. `BuildBody` sets `Memory`, `MemorySwap = Memory`, `NanoCpus` and
  `PidsLimit`. A start takes its disk from the record. `pinnedWorkBody` requires the container's `Memory`, `MemorySwap`, `NanoCpus` and `PidsLimit` to be exactly the record's (a record without limits: the template's),
  else `workspace_work_body`; a container made before this has no swap value and is refused until it is re-made (#2009 detects and re-makes; this slice builds no second detector).
- **Host memory.** `workspace.host_memory_mib` (default three quarters of the host's `MemTotal`, read at start-up; unreadable: the smallest bound, 256 MiB, never "none"). A start that would take the memory limits of
  the running workspaces over it is refused `workspace_host_full`, and the console refuses a setting that would do so for the running workspaces (the project's at the new value) with the numbers.
- **Not in PR 1.** A change of a project's limits reaches a workspace made **after** it; an existing container keeps what it was made with until it is re-made (the engine's update call, the out-of-memory sentence,
  the use on the page and the `cpu` delegation line of the host check are PR 2). `workspace.host_disk_gib` is slice 2 (the disk sum). The console form was not in PR 1; **LIMITS-FORM** (#2030) adds it: the dashboard's project pages (`GET /projects`, `GET /projects/{name}`, two read routes of the gate, a menu item
  "Projects" when the Bridge runs a docker provider) show each limit in force, whether it comes from the template or was set for the project, and its ceiling, and carry the form (`dashboard-projects.js`,
  one POST of the five numbers to `/projects/{name}/limits`; a refusal is said in plain words with the numbers). The page says that a change reaches a workspace made afterwards. The form is offered only
  when `console.projects_socket` is set, this process writes the registry and `workspace.default_template` names a template to check against; otherwise the page says why not.
  the use on the page and the `cpu` delegation line of the host check are PR 2). `workspace.host_disk_gib` is slice 2 (the disk sum). The console form itself is **not** in PR 1: the console has no project page yet
  (the write surface is the route above; DESIGN-QUESTION in the report on #2011).

- **Going back to a binary older than rc.23 (FIX-2022-2, review #2025 P2-1).** From this change every workspace record in `workspaces.json` carries a `limits` object (also when the project has no
  settings) and `projects.json` an entry's `limits` once the console set one. Both files are read strictly (`DisallowUnknownFields`, version 1), and an older binary does not know the field.
  **What the person sees:** the older binary refuses the whole `workspaces.json`: no workspace can be listed, started or stopped (its calls fail because the record cannot be read), and a malformed
  `projects.json` is a refusal to start for a Bridge with projects configured. It fails closed and loses nothing. (Read from the strict decoders, not run with an old binary.) **How to go back:** before the upgrade, copy the two files (`cp workspaces.json workspaces.json.rc22` in `workspace.state_dir`'s overlay
  directory, and `cp projects.json projects.json.rc22` in the projects directory); to go back, stop the service, install the older binary, put the two copies back and start it. A workspace made
  after the upgrade is then unknown to the older binary (its container stays; the Bridge of that release does not list it), and a project's limits set in the console are gone with the copy.
  There is **no version bump** of either file: an older binary would refuse a bumped file by name, but a reader that ignores `limits` is the one change that would make a rollback silent, and
  that is not wanted. The same text is in `docs/QUICKSTART.md` section 8.
- **Swap on a host without swap accounting (FIX-2022-2, review #2025 P3-5 and #2024 P3-3).** moby's `verifyPlatformContainerResources` stores `MemorySwap = -1` for a container made with a memory limit
  when the kernel has no swap accounting ("Your kernel does not support swap limit capabilities ... Memory limited without swap"), so a pin of `MemorySwap == Memory` would refuse every work container
  there and re-make it for ever. The Bridge reads `SwapLimit` from `GET /info` (already the one allowed read of the daemon's facts) when it checks that the daemon is rootless, makes the container with
  `MemorySwap` = its memory where swap is accounted and `-1` where it is not (what the daemon would store), and `pinnedWorkBody` expects the same value. A container whose swap is anything else on
  that host is not the pinned one.
- **Floors and the `max_runs` bound (FIX-2022-2, review #2025 P3-2 and P3-3).** A value that is set must be at least 512 MiB of memory and 64 processes (0 still means the template's value), refused by
  the console's check as `below_floor` with the field and the floor, so a project cannot be made unusable from the page. `max_runs` is bounded at **16**, the template's own bound in SHARE-1 (#2023),
  so the two slices agree.
- **LIMITS-2 (task #2046): a limit changed in place, as built.**
  - **The call.** The engine's allowlist gains exactly `POST /containers/cirak-ws-{id}/update` (the harness container only: not its proxy, cleaner or a transitional name) and `GET /containers/cirak-ws-{id}/stats?stream=false&one-shot=true`
    (the query is exactly that). The update's body is closed (`updateBodyOK`, checked on the bytes about to be sent): exactly `Memory`, `MemorySwap`, `NanoCpus`, `PidsLimit`, whole numbers; memory 1 MiB to 32 GiB (never 0 =
    unlimited), swap equal to memory or `-1`, whole CPUs 1 to 8, processes 1 to 4096 (never -1). All four go every time, so a memory raised over an older swap is one call with both (moby refuses a swap under the memory).
    The API range the engine speaks (`v1.44` and later) has every one of those fields in `ContainerUpdate`; the "enabled only by version" gate of P3-7 is therefore not needed (**not verified against the swagger of each version**).
  - **The rules.** `Config.WantedLimits` says what a workspace's limits should be (the project's own settings under the workspace's template; nothing where the project has none: clearing a project's settings
    leaves existing workspaces as they are). `ApplyWanted` compares it with what the **container** carries (a crash between the daemon's answer and the record is then repaired, not trusted), **raises at once**, applies
    fewer CPUs or processes at once, and applies a lower memory **only to a container that is not running** (the next start applies it, before `StartContainer`; a start that cannot apply is refused). A raise of a running
    workspace's memory is checked against the host sum (the running records and the starts in flight, FIX-2022) **before** the call, and refused `workspace_host_full` if it passes (D139 DQ-9). The record gets the new
    limits **only after** the daemon answered; a refused or failed update leaves the record as it was. One apply at a time (`limMu`).
  - **Who triggers it.** A start (above), and the console's limits route: after it stored a setting it applies it to every workspace of the project, one after the other, bounded at 12 seconds, and answers
    `applied: {now, waiting, failed}` (the sum of the whole change was checked before it was stored); the form says what happened and then reloads.
  - **Use on the page.** The one-project page reads one-shot stats of each running workspace of the project (memory without the reclaimable file cache, as `docker stats` does, and processes) and shows "In use now: X of Y MiB ...
    in N running workspaces" against the limits the containers carry (the record's); the list never asks the daemon. The page text no longer says a change reaches only a workspace made afterwards.
  - **CPU delegation.** `workspace-host.sh verify` asks `docker info` for `CpuCfsQuota` and fails the probe `the daemon cannot limit CPU` with the fix (the `Delegate=cpu ...` line that `apply` writes). Read from moby's
    `verifyPlatformContainerResources` (**UNVERIFIED** on a live host): a container made with `NanoCPUs` on a daemon without CPU CFS is an **error**, not a discarded value, so there is no "not enforced on this host" middle
    state for CPU; the sentence of 5.2 ("shown not enforced") does not describe what the daemon does, and the page does not say it (DESIGN-QUESTION in the report).
  - **After review #2061 (FIX-2058, task #2074).** A raise of a running workspace reserves its new memory; the host sum counts a running workspace at the **larger of its record and its
    reservation**, so another start is checked against the raise while it is in flight (P2-1; before, the running record's old value was counted until the record was put). Two windows are
    stated, not closed (P3-1, P3-2): if the record cannot be written after the daemon answered, the reservation is given back and the sum counts the old value until the next apply or start
    repairs the record from the container; and an apply that read the container as stopped may lower the memory of a container that a start is just starting (a fresh container uses almost
    nothing, so no reclaim is expected).
  - **Not in this PR: the out-of-memory sentence (5.5)**, as the task allowed ("as its own PR").

## 11. Slice 3 as built (SHARE-1, task #2012, rc.23)

The maintainer's words (D128): four workers of one project must share one container, and split 2+2; **sharing comes before splitting**. D139 answered DQ-1 to DQ-6 and DQ-11 (the answers are applied
below; DQ-7 to DQ-10 are for slices 1 and 2). This section says what the code does, where it differs from the proposal above, and what is not built. Nothing here decides a question of section 8
that D139 did not answer.

**Built (the first PR of the slice).**
- **Layout 2 for every new project workspace.** The seed (`internal/workspace/seed`) makes the first agent at `work/<agent>` (`main` unless the caller named it) and writes `<state>/<id>/layout` with the
  word `2`, before anything is written into `work/`. **The layout is that file, not a field of `workspace.Record`** (the record is unchanged; a workspace without the file has layout 1, which is every
  workspace made before). A crashed layout 2 seed that is seeded again as layout 1 removes the file. A workspace of layout 1 keeps `/work` as its one repository and its one agent `main` (DQ-1).
  `create_session{project}` on a layout 1 workspace answers as before; another agent there is refused `workspace_agent_layout`.
- **The agent's copy** (`Seeder.AddAgent`), in the order of 2.2: the free-space check (`CheckSpaceOf`), the clone into `<state>/<id>/stage/<agent>` from the Bridge's own clone (independent, DQ-2),
  `VerifyClone`, `cirak/<agent>` by `git branch` and `git symbolic-ref` with no checkout (DQ-5), the reflog removed after the branch, `GrantTree` in the stage, and one `renameat2(RENAME_NOREPLACE)` through
  descriptors of the two directories (`x/sys/unix`, Linux; other systems refuse). A name that is taken is `workspace_agent_exists` and nothing in `work/` is touched; the stage copy is always removed.
  **Before each new agent's copy the Bridge's clone is refreshed** (DQ-11, D139); a refresh that fails does not stop the copy, and the answer says the age as it does for the seed.
- **`create_session{project, agent}`.** `agent` is a name of `^[a-z][a-z0-9-]{0,15}$` and goes with `project`. A name that is an agent is that agent's directory (a second session of it, as before
  for the one directory); a new name is a new agent; **no name is a new agent** (`a2`, `a3`, ...), except that the first agent of a workspace made by this very call is the one the call gets (`main`).
  This is 3.2's default read literally: a caller that wants the same directory again names the agent. The answer's `workspace` object gains `name` (`main`: the only name until slice 2), `agent` and
  `directory` (`/work/<agent>[/<subdirectory>]`, in the container's terms, never a host path). The branch of the answer is the agent's (`cirak/<agent>`).
- **`max_runs`** is `limits.max_runs` of a format 2 template, 1 to 16, default 4 (`Template.RunsLimit`). The provider's Claude spawner counts the runs that hold a slot per workspace under its own mutex,
  from before the holder scan to the end of the child, and refuses the next one with `workspace_runs_full` (DQ-3: refused, not queued) and the sentence of 2.5 with the number. A refused create
  makes no session. A slot is given back once, whatever the number of `Wait` calls.
- **`list_catalog`** gives a bound project `workspaces` (`name`, `state`) and each its `agents` (`name`, `directory`, `running`: a run holds a slot in that directory or below it). Every word is
  checked against its closed set before it is told (`CleanCatalogProject`).
- **Closed words** added: `workspace_runs_full`, `workspace_agent_exists`, `workspace_agent_branch` (the three of this record), and two that it did not name: `workspace_agent_layout` (an agent other
  than `main` in a layout 1 workspace, or an agent of a root that is not a project's) and `workspace_agent_name` (not an agent's name). Every other refusal of a copy (no space, a failed clone,
  a failed grant) is `workspace_storage` with nothing made.
- **The seam for slice 2** is kept open and unbuilt: the workspace's name is the constant `main` in the answers, the ensurer's lock and id are as before, and `Binding.Workspace` does not exist yet.

**After the reviews (task #2033, D142).** A create without an agent makes a new agent, and the server's instructions to Chat say so ("to go on with an agent, name it or continue its session"). The free-space
check of a new agent's copy has a context of its own, so that a slow refresh of the clone cannot end it in `workspace_storage`. The chooser of a name skips **every name that exists in `work/` as anything**
(`seed.WorkNames`: a plain directory, a file or a link the container made), and a `work/` that cannot be listed is `workspace_storage`. `max_runs` **fails closed**: a registry that cannot answer refuses the run
(nothing is exec'd), and a template that is gone limits the workspace to one run. Two creates at the same moment without a name get two names: the root's lock holds the choice and the copy (a test pins it).

**After LIMITS-1 and LIMITS-FORM (task #2044, D140).** This slice is merged on top of the project's limits. **`max_runs` of the project counts when the console set one, else the template's** (`Provider.SetProjectRuns`, read at
each run: a change counts at the next run, in the same container; a value outside 1 to 16 is read as not set), and the project page shows the value in force with its source instead of "not enforced yet". The free-space check of
an agent's copy reads **the disk of the workspace's record** (`Record.Limits`, as `Start` does; a record without limits has its template's). The refusal sentences of `workspace_runs_full` and `workspace_work_old` (WS-UPGRADE)
are both in `StartRefusalTextLimit`. **The re-make keeps layout 2** (the real-Docker case: two agents, an upgrade of the parts, a second prompt to each). **The run slots are in the Bridge's memory** (review #2026 P3-2): after a
restart `max_runs` counts from zero, while a run that was left in the container is counted only by the leftover count of section 4, which makes the idle stop later and does not refuse. `Agents` lists a directory only when
its `.git` is a real directory (a file or a link there is not an agent; pinned).

**The project's page lists the agents (SHARE-2, task #2048, the page part of the second PR).** `GET /projects/{name}` gains "Workspaces and agents": per workspace its name and state, and per agent
its name, its directory in the container's own terms (`/work/<agent>`, `/work` for the one agent of a workspace made before agents), its **branch** (the repository's `.git/HEAD`, read through
`os.Root` as the Chat answer reads it, shown only when it has a safe shape), whether a run holds a **slot** in it now (`Provider.AgentRunning`) and when it **last ran** (the newest session
transcript of the agent under `claude/projects/`: the encoded directory `-work-<agent>[-<subdirectory>]` belongs to the agent with the **longest** name that is its name or a prefix of it before
a `-`; layout 1's transcripts are all `main`'s; a link is not followed and the scan is bounded). The source is read-only and every name, directory, branch and state is checked against its
closed shape before it is written (an unsafe branch is "unknown", a name that is not one is left out); at most 16 workspaces and 32 agents of each are listed, with a count of the rest. **The page lists every live workspace of the project** (SPLIT-1 is in: `LookupAll` of the root, `main` first and then the further names in order), each with its own agents. No host
path leaves the reader. **The reader never trusts a tree the container writes** (review #2076, task #2079): the transcripts are read through an `os.Root` of the workspace's `claude/` directory (`projects` must be a real directory, a transcript directory and a file that are links count for nothing, one bounded batch of at most 512 directories and 256 files each, never `os.ReadDir`), an agent's branch through a root of `work/` (the name must still be a real directory), `Agents` and `WorkNames` fail closed past 4096 entries, and **only the page of one project reads its workspaces** (`ProjectPagesOf`): the list of projects reads none.

**Not built here (the second PR of the slice, or later).** The archive of one agent's directory (A2 section 6, after WP4); slice 1 (the project's limits and the
change in place) and slice 2 (named workspaces and the v2 id), which are Worker B's afterwards; `max_runs` is a template value only, not yet a project setting; the number of agents of one workspace has
no cap of its own (the session caps of `create_session` count the project's sessions, and the free-space check refuses a copy that does not fit).

**Where this differs from the proposal, and what is unverified.**
- The git version of the image is not checked per template (2.2 asked for a template with git older than 2.46 to keep layout 1): the pinned image has git 2.47.3 (the task's own statement), and
  `GitConfigText` already trusts `/work/*`. A template whose image has an older git would make every agent directory "dubious ownership"; **UNVERIFIED** here, and a template check is a later change.
- The stage and the work directory are under one `<state>/<id>`; **UNVERIFIED** (no xfs here) is what a rename across two xfs project ids does (2.2).
- The real-Docker test of this slice (two agents in one container, both write, neither sees the other's change, both run at once) runs in CI only: no daemon was touched while writing it.

## 12. Slice 2 as built (SPLIT-1, task #2047, rc.23)

The maintainer's words (D128): four workers of one project share and split 2+2; D136: Chat may open a further container for a project, up to the number the person sets in the console, set there
only, and at the number the call names the limit and where it is set. This section says what the code does on top of slice 3 (section 11) and the project's limits (section 10), where it differs from
3.1 to 3.3, and what is not built. It decides nothing D128, D136 and D139 did not.

**Built.**
- **The identity (3.1).** A workspace's name is `^[a-z][a-z0-9-]{0,15}$` (an agent's shape). `main` keeps the v1 id of today (`workspaceIDFor`, and its WS-DELETE generations), so every record that
  exists is its project's `main` with nothing to do. Any other name is `ws_` and base32 of the first 16 bytes of `sha256("cirak-workspace-v2\0" + bridge_id + "\0" + root + "\0" + name)`; its later
  generations (after a delete) add `"\0" + generation`, as v1 does (`namedWorkspaceIDForGen`). `workspace.Binding.Workspace` holds the name; **empty is `main`** and `main` is never stored by name.
  `workspaces.json` writes it as `project_workspace` only for a further name (so every earlier record and every `main` keeps its bytes); the reader refuses `main`, a name that is not one and a name
  without a project.
- **The ensurer (3.1a).** `workDirNamed(root, name, agent, subdir)`; `workDirAgent` is `main`. The id is derived from the root and the name; a record found under it must carry the root, the template
  and the whole binding, the name included, else `workspace_spec_conflict` (never used). **The lock stays one per root**, so the first creates of two names of one project are serialised (both seed
  from one Bridge clone); it is held for the create, the seed and an agent's copy, never for a run. A further name gets a workspace of layout 2 and its first agent `main` (section 11), seeded from the
  project's clone like the first. A configured templated root has only `main`: a name there is `workspace_name`, as is a name that is not one.
- **The number (D136).** A project's console limits gain **`max_workspaces`** (`projects.json`, next to the five limits; 0 or none is **1**, so nothing changes until the person raises it; at most 16).
  The project page shows it as "Workspaces" with its source ("the default" or "set for this project"), and the form posts **six** numbers (the gate and the projects socket decode exactly six). It is
  set only there: Chat has no way to change it. A new name is refused when the project already has that many live workspaces (`main` counts; a tombstone does not), with the closed word
  `workspace_names_full` and the sentence "the project already has N workspaces, the most it may have; the number is set in the Cirak console only, on the project's page (Workspaces, next to its
  limits)". Lowering the number never takes a workspace away: an existing name is always served. **A further name needs a live `main`** (FIX-2054, P2-1 of review #2055): a create
  under another name on a project without one is refused `workspace_main_first`, naming the names that exist (both refusals name them), so a Chat call cannot take the only slot of the default
  `main` and lock it out of the number the person set. Refusing, rather than making `main` first, is the planner's default where A2, D128 and D136 do not settle it (DESIGN-QUESTION of #2062). **`projects.max_projects` counts projects**, not workspaces (3.3): a further name of a project that
  has a live workspace is not a new project.
- **Chat (3.2, section 6).** `create_session{project, workspace, agent}`: `workspace` (default `main`) has the agent's schema pattern and goes with `project`; it is in the idempotency key's
  fingerprint. The answer's `workspace.name` is the workspace's name. `list_catalog` gives a bound project every admitted workspace, `main` first and then by name, each with its agents. The binding
  layer's `Lookup` (the admission of the root: create_session's template of an existing binding and the run-time directory check) answers with `main` when it exists, else with the first other
  name: the admission is the project's (its remote and its directory), the same for every name; `LookupAll` is every live record of the root.
- **The session caps (3.1a, DQ-10).** Unchanged: the sessions of every name of a project count together under its root (`RootOf` maps any of its workspaces' directories to the root through the
  records, `BoundRoots`).
- **The host sums (5.4).** The memory sum already counted every running workspace, so several names of one project count once each. The **disk sum** is new: `workspace.host_disk_gib`
  (`CIRAK_WORKSPACE_HOST_DISK_GIB`, docker only, 1 to 1048576 GiB, unset in the product: the state directory's file system size less 10 GiB, read once at start-up; a size that cannot be read is
  1 GiB, which refuses every create, never "no limit"). A create whose `disk_gib` with that of every workspace that is not deleted (the record's own, the template's where it records none) would pass it
  is refused `workspace_disk_full`; a console change of a project's `disk_gib` that would raise the sum past it (every workspace of the project at the new value, one when it has none) is refused
  `disk_full` with the two numbers. Under an xfs project quota the sum is not counted (the quota is the bound), as 5.4 says.
- **The real-Docker case** (`TestRealDockerTwoWorkspacesOfAProjectWithTwoAgentsEach`, CI only): two containers of one project (`main` and `b`, the v2 id), two agents in each, all four write in
  their own copies, nobody sees another's file, each container has the project's memory, and a third name is refused with the number and no container.

**Where this differs from the proposal.**
- 3.3 proposed a host key `projects.max_workspaces_per_project` (default 4); D136 put the number in the console, per project, and the planner's task set its default to 1. There is no host key.
- 3.1a proposed `WorkspaceOf(dir)` next to `RootOf` "for the pages and the per-name counts". With DQ-10 (counts together per project) and no page listing a project's workspaces yet, nothing needs it,
  and it is not built.

**Going back to an older binary.** Section 10's text holds and grows by two fields: a record of a further name carries `project_workspace`, and a project entry whose number was set carries
`max_workspaces`; an older binary refuses both files as it refuses `limits`. A copy of the two files from before the upgrade has no further name and no number.

**Names after the task and by the scientist (D166, D169, D171, 2026-12-28, tasks #2337, #2338 and #2349).** A workspace is named after its task (`login-keycloak`, `docs-traefik`) and an agent after a scientist by the kind of work, never `a`, `b`, `1`, `2`.
- *The list (D171, which replaced D169's crafts), in one place, `internal/crafts`:* agents are named after people of science whose work fits the kind of work, plain ASCII, no living person ever, each with a gloss of one or two words (not a biography):
  `nightingale` (pages and charts), `cezeri` (infrastructure), `kindi` (security), `popper` (tests), `katipcelebi` (documents), `hopper` (fixes), `sinan` (architecture), `curie` (research), `harezmi` (algorithms), `amdahl` (performance), `shannon` (data and networks),
  then `turing` (new features), `lovelace` (interfaces), `arf` (mathematics), `biruni` (measurement), `noether` (refactoring), `euler` (graphs) and `gauss` (statistics). The first eleven are the maintainer's desk list; the glosses of the others and the plain words of a
  title that choose each (test, docs, fix, ui, security, ...) are the desk's, read from the list and never written twice: the tool's description, the Bridge's pick and the console's page all use it. The package keeps the name `crafts` from D169.
- *Chat names them:* `create_session`'s description (with the names alone, `crafts.Bare()`), its `agent` field (with the names **and their glosses**, `crafts.Names()`: the description is pinned at 3400 bytes, 2973 on main, and the glossed list does not fit in it; a test holds the glossed list in the field and out of the description), its `workspace` and `title` fields and the server's instructions say: the workspace after the task, the agent after a scientist by the kind of work chosen from the list, or a good name
  of Chat's own, never a letter or a number. The tool contract (the golden file) changed by exactly these texts and the new `name_note` field of the answer's `workspace` object.
- *No name given for a new agent:* before, the Bridge made `a2`, `a3`, ... Now it picks from the list (`crafts.Pick`): the craft of the first plain word of the `title` that has one and is free, else the next free craft of the list; never a name that is taken in the
  workspace (an agent, or anything else under `work/`); when every craft is taken, a numbered one (`cezeri-2`; the numbers go round the list, the craft of a word first), always within 16 characters. The workspace source gets the title in the context
  (`mcp.WithAgentTitle`, no interface changed) because it alone knows which names are taken. The answer's `workspace.name_note` (one sentence, only then) says which craft the Bridge chose and that Chat may choose by the kind of work or give its own. The call never
  fails for it. A name that is given is Chat's own (a scientist's name too): no pick and no note. (D166's first rule, a name made from the title itself, is replaced by this one for agents.) Nothing that exists is renamed.
- *The first agent of a workspace made now stays `main`* (D169 item 4 says it may be named like the others if nothing depends on `main`; **things do**, so it is not done): the Bridge's code does not (the seed takes the name it is asked), but
  fifteen tests of the fakes in `cmd/cirak` and ten real-Docker tests (CI only) assert `main` for the first agent and its directory `/work/main`, the three real-Docker walks of rc.23 to rc.25 build their upgrade worlds from it, the publish branch
  `cirak/<workspace>/main` and every guide and Chat text that says "the first one, main" name it, and a Chat that has learnt `main` and passes it for a new workspace would add a second, new agent named `main` beside the first. A workspace made before agents
  (layout 1) has the one agent `main` at `/work` in any case. Naming the first agent is a step of its own: the decision of its owner, then those tests and texts together.
- *Length:* **stays 16.** 32 was weighed and not raised. It would touch the shape (`^[a-z][a-z0-9-]{0,15}$`) in seventeen places of the Go code and two page scripts (the seed, the ensurer, the Chat tool, the publish branch check, the archive paths and wrapper, the console's
  and the dashboard's patterns, the closed reason texts, the contract golden), none of them a number kept in one place; the container names come from the workspace's id and no socket carries an agent's name, and the publish branch
  `cirak/<workspace>/<agent>` (at most 6 + 32 + 1 + 32 = 71) and the records would hold. What does not hold is **rc.26 after a rollback**: its agent listing skips a directory whose name is not of its shape, so an agent of 17 to 32
  characters would vanish from the catalog, the project page and the archive, and could not be published, while its directory stays under `work/`. A rollback must not hide a person's work. The examples of the decision
  (`login-keycloak`, 14; `docs-traefik`, 12) and the longest name of the list with its number (`katipcelebi-999`, 15) fit in 16. It can be raised in a release after the one that has the longer shape in its readers.
- *The console:* the project's page says the same where the workspaces and agents are listed, and shows each craft name with its gloss beside it, once, in the agent's row (`nightingale (pages and charts)`). The console has no field for a workspace's or an agent's name (the only field is the number of workspaces), so there is no field to put
  a hint at. The task's title beside a name is **not built**: a Claude Code session of a workspace has no title stored (`no title stored` in the tool's description), so the Bridge has none to show.

**Not built, and unverified.**
- The console's project page does not list the project's workspaces by name (section 6); the dashboard's workspace pages list every workspace as before, each under its id.
- The disk sum is read from the records under the root's lock of one project: two first creates of two different projects at the same moment can both pass it once (as the watermark can); the memory
  sum of a start has its own lock, the disk sum does not.
- The real-Docker case runs in CI only: no daemon was touched while writing it.

## 13. MEMORY-GATE as built (D224 (2), task #2774)

Live, 30 December, a 7.7 GB host ran four agents of one project at once in one 2 GB workspace (`max_runs` 4, the default whatever the memory): memory and swap were full and tests were
killed, while the sum of the workspaces' limits (LIMITS-1, three quarters of MemTotal) said yes. Nobody looked at what was free.

**The gate.** A run's Start in the Docker provider, once it holds its slot (SHARE-1), asks the memory free now (`internal/workspace/docker/memgate.go`):

- **The host's `MemAvailable`** (`/proc/meminfo`): the kernel's own estimate of what a new program can have without swapping, droppable page cache included. Below one run's memory,
  `workspace.RunMemoryMiB` = 1024 MiB, the run is refused. `MemFree` would refuse a host whose memory is only cache; the sum of the limits says nothing of other programs.
- **Free swap with the pressure numbers** (`/proc/pressure/memory`, `some avg10`). Swap in use alone is not a shortage: the kernel moves untouched pages there and `MemAvailable` stays
  good (the second live report: 2.5 GB available with 3.8 of 4 GB swap in use). A nearly full swap (less than a tenth free) refuses only while programs wait for memory (`some avg10`
  of 10 % or more): then the work is growing into the last of the swap. A kernel without the pressure file leaves this out; `MemAvailable` still decides.
- **The workspace's own memory**, only beside other runs in the same workspace: its harness container's use (the one-shot stats of LIMITS-2, inactive file pages taken off) against its
  limit must leave one run's share free (one run's memory, or the limit over the workspace's agents at once when that is less, so that an own `max_runs` above the memory's default,
  such as four agents in 512 MiB, stays what was set), or one more run would push its siblings into the container's OOM. The first run is held by the container's limit alone.

A refusal is the closed word `workspace_memory_low` with its numbers (`reasontext.Detail.Memory` host, swap or workspace; `FreeMiB`, `NeedMiB`, `TotalMiB`, `Count`), for example
"the server has 0.6 GB of memory free, and a run needs 1 GB; 3 agents are at work. To go on: try again when an agent has finished, or stop a workspace that is not needed". It is
never a queue (SHARE-WS-DQ-3 stays): nothing is exec'd, the slot is given back.

**Unreadable fails open, and says so in the log.** A host whose `/proc/meminfo` has no `MemAvailable` (a Bridge whose host is not the daemon's, such as macOS) or a workspace whose stats
cannot be read lets the run start: the closed bounds stay (the sum of the limits under `workspace.host_memory_mib`, a hard memory limit on every container, the OOM sentence of
OOM-SENTENCE when one is reached), so an unreadable number risks an OOM inside one workspace, never the host. Refusing every run there would stop all work for a number that is not
the safety bound. Two starts at the same moment can both pass the host check once: memory cannot be reserved like a slot.

**Agents at once follows the memory.** A template without `max_runs` gives a workspace one agent per `RunMemoryMiB` of its memory (its project's memory, else the template's), at
least one and at most `DefaultMaxRuns` 4: 1 GB one, 2 GB two, 4 GB and more four (`workspace.RunsFor`, `Template.RunsLimitFor`). A template's or a project's own `max_runs` stays as
it is. The console's project page says it: the Limits row reads "the default for 2 GB of memory", and the form's field has the hint "Empty: one agent per GB of the workspace's
memory, at most 4 (2 for 2 GB)." The Kubernetes provider keeps its own `claudeMaxRuns`.

**Swap of a workspace today.** A harness container is made with `MemorySwap` equal to `Memory` (D139 DQ-8) where the daemon's kernel accounts swap (`GET /info` SwapLimit): a
workspace may not use the host's swap at all, its memory limit is its whole memory. Where the kernel does not account swap the daemon stores -1 and the container can swap without a
bound; that is the case the swap check above catches from outside. This task changes neither.

**list_catalog** gives each workspace of a bound project `memory_mib` and `agents_at_once` (the provider's `RoomOf`: no daemon call), so that Chat can choose before a start is
refused. The room of ROOM (#2759) is that task's.

## 14. ROOM as built (D222, task #2759)

(Section 13 is MEMORY-GATE, PR #2801.) The maintainer's host had 8 of 8 workspaces, four of them old and of no project; `onboard_repository` said `session_ready` and only
`create_session` said `workspace_quota`.

**The room is asked with the functions that refuse.** The Docker provider's `RoomCreate` runs a Create's own bounds before the daemon (the server's count `countBound`, `CheckSpace`,
`checkDiskSum`) and the memory bound of the first start; `RoomStart` runs a Start's free space (START-SPACE) and the memory bound (`memorySumLocked`, shared with
`reserveHostMemory`, without reserving and without settling records). The lifecycle manager's `StartsInHour` reads the start cap without taking a start. None calls the daemon or
writes. `Census` reads the records: the number against `max_workspaces`, and the workspaces, the ones asleep longest first (a stopped record's last change is "asleep since").

**What a project's room is** (`cmd/cirak/room.go`): a running workspace of the project has room (no workspace bound applies; a run's own gates speak at its start); a sleeping one
asks `RoomStart` and the start cap; a project without a workspace asks `RoomCreate` with its own limits and the default template (without one no room is told: a create would be
`workspace_not_bound`). A refusal's closed word (`server_full`, `disk_free`, `disk_sum`, `memory`, `starts`, else `unknown`) and its sentence come from the same `workspace.Error`
and `reasontext.Sentence` as `create_session`'s. A records read that fails tells no room rather than a guess. When two bounds refuse at once, the word is the FIRST one in the fixed order the functions run (the server's count, the free disk, the disk sum, the memory; for a start the cap last): not the numerically tightest, and only that one is named.

**Where it is said:** `list_projects` (`workspaces` and each project's `room`), `onboard_repository` (adding is not refused: the clone is useful, `room` says "no room for a
workspace"), `list_catalog` (`room.workspaces`, `room.list` and each project's `room`), the refusal of `create_session` (up to eight sleeping workspaces, longest first, and the
console's Workspaces page), and that page ("N of M" at the top, and item 7: a card marked "Can go" when the workspace is of no project, nothing runs in it by the
record, the daemon or a session, and it was last used 5 days ago or more; the mark says the work is exported first, on the workspace's page, and nothing goes by itself).

**Item 3: a part of `list_catalog`, not a tool `list_workspaces`.** One read gives Chat the projects, their workspaces with agents and the server's room together; it adds no tool
(the tool counts, the access table's rows and the contract stay as they are) and it is filtered like the catalog: a row of a project the caller may not see is not listed, and a
workspace of no project is the fixed owner's. Nothing removes a workspace; the person does, on the console's Workspaces page (D222).

**Item 5: the default rises to 24; the console does not change `max_workspaces` yet.** What stands against a console key now: the number lives in the lifecycle file, the
operator's file whose roots, modes and rates are one validated document read at start; a console key for it would be a second source of one number (which wins, and does a
lifecycle file's value still count?), and the provider reads it once at start, so a change would need a restart or a live re-read the provider does not have. Both are a decision
(DESIGN-QUESTION in the task's report), not a slice of this one.

**Not built:** the console page `G-Cleanup` (#2722) for workspaces; until then the refusal names the Workspaces page. A Kubernetes runtime has no room (its provider has no
`RoomCreate`): the answers carry none.

## 15. RESOURCES-BY-JOB, part 1 as built (D227, task #2781)

**Ceiling and one workspace's share.** A project's `limits` (the console's, the second yes) are now the **ceiling** of one workspace; where the project sets a field, that value, else
what the template gives a workspace today (`Template.Ceiling`, the own values under the template; the runs: the project's `max_runs`, else the template's default for that memory). A
value the template no longer allows is no ceiling: the template's own then. Nothing changes at the upgrade: a workspace made without a choice gets exactly what it got before.

**create_session{project, resources:{memory_mib, cpus, agents, disk_gib}}.** Each field optional, in the code's bounds (512 to 32768 MiB, 1 to 8 CPUs, 1 to 16 agents, 1 to 200
GiB: the schema and the call check them, the Bridge again). Only for a workspace made by this call: the ensurer checks each field against the ceiling **before** anything is made
(`workspace_over_ceiling`, with the field, the value and the ceiling, and that the person raises a ceiling in the console); the Create then asks the host's memory and disk sums as
before. The record keeps the choice (`workspaces.json` `chosen`, only its set fields; a record without one keeps every earlier byte), so a later start or a console change brings
the workspace to its choice under the ceiling as it is then (a ceiling lowered under it brings it down), and `agents` are its runs at once, never above the ceiling read at each run.
A workspace that exists keeps its own (`workspace.resources_note`). The answer's `workspace.resources` says what a workspace made now got and from where (`chosen`, `project`,
`template`); the fingerprint of the key holds the choice only when one is given. Processes are never chosen.

**Chat reads.** `list_catalog` gives each project its `ceiling` (four numbers; for a bindable project under the default template) and each workspace its `cpus`, `disk_gib` and
`resources_from` beside `memory_mib` and `agents_at_once`.

**Not yet:** changing a workspace that exists (part 2: the update call is already on the filter's list, LIMITS-2), the most used memory (`memory.peak`, part 3, with the console's
view), and a request above the ceiling the person says yes to (part 4, after CLEAN-UP-REQUEST #2780). A Bridge downgraded under a record with a choice refuses `workspaces.json`
(strict decoding), as for every field added to it.

## 15. RESOURCES-BY-JOB, part 2 as built (D227 item 3, task #2781)

**set_workspace_resources{project, workspace, resources, idempotency_key}** changes a workspace that exists (default `main`), with the access row of `create_session` (`act: start
an agent`), on a writer whose Docker runtime applies limits in place; a read-only process does not register it. The change is merged into the workspace's choice (a field not given
stays as chosen), checked against the ceiling as it is now (`workspace_over_ceiling`) and the disk only upwards (`workspace_disk_down`); an unknown, deleted or other project's
workspace is `workspace_not_found`. The choice is kept, then LIMITS-2's apply brings the container to it: the daemon's update call **is already on the filter's list** (the
harness container only, the closed body of four numbers), so nothing new is opened on the root daemon's side. A memory raise asks the host's memory sum first; the CPUs count at once
(fewer CPUs slow a working agent, which the answer says: `agent_slowed`); a lowering of a running workspace's memory waits for its next start (`applied: at_next_start`,
`memory_waits`); the agents count from the next run (`agents_next_run`); a disk raise asks `workspace.host_disk_gib` first (the provider now checks the disk sum on every raise in
place, the console's included). Under an xfs project quota the quota itself, set outside Cirak, is not changed (`disk_quota`, DQ-1 of the proposal). A refusal of the provider puts
the choice back. One change of one key once (an in-memory record of 256 keys; a restart forgets them, and setting the same values again is `unchanged`). The audit line
`workspace_resources` names the principal, the project, the workspace and the outcome.

**FIX-2865 (task #2904, D's review #2880).** (1) The ceiling falls back **field by field**: an own value the template no longer allows (over its `max_*`, or negative) is the
template's own for that field alone, so the person's other values, a lower CPU ceiling say, stay the ceiling (before, one invalid field made every field the template's). (2) A
choice's `agents` are bounded by what the runtime will let work for the memory chosen (`Template.Sized`: the project's `max_runs`, else the template's, else one agent per 1024 MiB of
that memory); more is `workspace_over_ceiling` with the memory named and "more memory_mib" as what raises it, and a choice without agents is told that number (memory 1024: 1, not the
ceiling's 4), in `create_session` and `set_workspace_resources` alike. `list_catalog`'s `ceiling.agents` stays the runs at the ceiling's memory (the most a workspace can have), and
`agents_at_once` is what the runtime counts for the workspace's own memory. (3) `set_workspace_resources` writes the choice with `workspace.Registry.Update`: only `chosen`, on the
record as the store has it then, under the overlay store's own write lock (`UpdateWorkspace`, the lock every write of `workspaces.json` takes; the store's own state of the record,
the template version, options, machine and seed state, is kept), so a status the provider set after the list was read is kept and a record removed
meanwhile is not written back (`workspace_not_found`); the rollback after a refusal leaves a choice another change took, and a rollback that cannot be written is told
(`workspace_choice_kept`, with the provider's word: the new choice stays recorded and a start applies it). The provider's own writes still put whole records (a Start that read
before the change can write the earlier `chosen` back; the next change or start settles it). The answer's `resources` is the target until `applied` says `now`; the disk-down check of a
record made before limits counts its template's disk, as `CheckSpaceOf` and Start do.
