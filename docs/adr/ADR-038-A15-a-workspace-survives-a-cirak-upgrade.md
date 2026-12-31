# ADR-038 Amendment A15: a workspace survives a Cirak upgrade (WS-UPGRADE)

Date: 2026-12-26. Status: **PROPOSED** (task #2009 the record and slice 1; task #2017 slice 2, built; main is open again; the replacement is wanted in rc.23). **Numbering:** A13 is the stack-of-services record, A14 the removal of a workspace (WS-DELETE)
(PR #1947); this record takes A15. It changes **no D-item**; where it needs a decision it says so as a DESIGN-QUESTION (section 8).

## 1. The problem (found in the code at rc.22, not seen live)

A work container must bind exactly `workspace.apps_dir` at `/opt/cirak` (`internal/workspace/docker/work.go`, `pinnedWorkBody`, `allowed[AppsMount] = &want{src: p.cfg.AppsDir}`).
Every release so far was installed with a new parts directory (`apps-rcNN`), so after such an upgrade **every existing work workspace is refused** with the general `workspace_work_body`; a project
has one fixed workspace, so it cannot move to a new one. The same happens when the container's body changes between releases (rc.21 to rc.22: `/tmp` with `exec`, the git configuration mount).
A read-rights workspace is not pinned by `pinnedWorkBody`; what happens to it when its parts folder is replaced is section 7.

What a person wants: after `cirak upgrade`, the open projects and workspaces go on working; nothing is typed; nothing is lost (files, uncommitted changes, Claude sessions, the package cache).

## 2. What is kept and what is not (the idea)

`/work`, `/home/ws/.claude` (the Claude sessions and the git configuration), the cache (`HOME-CACHE`), the code-server data and the profile files are **host directories bound into the container**
(`BuildBody`). The container itself holds nothing that must survive: its root is read-only and `/tmp` is a tmpfs. So a container can be **replaced** without losing a byte of what the person made.
The replacement is built **from the workspace's record, the current configuration and the template, exactly like a create** (`BuildBody`): nothing is copied from the old container, so what the old one
looked like decides only **whether** to replace it, never **what the new one has**.

## 3. Item 1: older release, or changed by somebody else (built in slice 1)

A container that is not the pinned body today is one of two things, and only the first may ever be replaced:

- **made by another release of Cirak:** it is this Bridge's own (`cirak.workspace` is this workspace, `cirak.bridge` is this Bridge, `cirak.rights=work`) **and** it becomes exactly the pinned body
  once the **known differences of earlier releases are undone**. The table of known differences is in the code (`madeByAnotherRelease`) and has four rows today: the **parts folder** under another path
  (a read-only bind of `/opt/cirak` whose source differs **and is a sibling of the configured parts directory named as the installation names them, `apps` or `apps-<release>`**: a source anywhere else is somebody's own mount, "changed by somebody else", and is never replaced, so the evidence stays: review #2015 P3-1); the **`/tmp` of before D127 item 2** (`size=1g`, or what the daemon reports of it: `rw,noexec,nosuid,nodev,size=1g`); the **git configuration mount**
  absent (before D133). At least one must have been undone. A release that changes the body adds its own row (and raises `BodyRevision`). **The fourth row, the swap of rc.22 (built with #2022, task #2051, P1-1 of #2043):** rc.22 made a work container with `Memory` and no `MemorySwap`, which a daemon that accounts swap stores as **2 x `Memory`**. A container whose `Memory` equals the limits in force **and** whose `MemorySwap` is exactly 2 x that counts as a difference of an earlier release, **alone too**, and is undone to the swap this host stores for the limit (`swapFor`: the memory, `MemorySwap = Memory`, where swap is accounted, -1 where it is not). Any other swap value (3 x, 1.5 x, -1 where swap is accounted, zero) or a `Memory` that is not the one in force is somebody else's change and stays `workspace_work_body`; the replacement takes its limits from the record or the template, and layout 1 and layout 2 stay what they are; **the fifth row (FIX-2785, P2-1 of #2794): the environment of before PACKAGE-MANAGER.** rc.29 and earlier made the container without `COREPACK_NPM_REGISTRY` and `NODE_USE_ENV_PROXY`; a container that lacks **both** names, and is the pinned body once the two entries are added, is another release's, alone too, and is re-made at its next start (`BodyRevision` 3). One of the two absent, or either with another value, is somebody else's change and stays `workspace_work_body`;
- **changed by somebody else:** anything else that differs (a capability, another source, a writable parts mount, an unknown `/tmp`, another user's work directory), **or a known difference together
  with an unknown one**. It stays `workspace_work_body`, as today, and is never replaced.

Two labels make a container say what it was made with, **a help and never an authority**: `cirak.body` (the revision of the body, `BodyRevision`, 2 from rc.23, 3 from the release of PACKAGE-MANAGER; a container with none was made by rc.22 or earlier) and
`cirak.parts` (the template's pin: the digest of the parts tree the Bridge verified when it made the container). What a container may do is decided from what the daemon reports of it, as ever.
Labels can be forged by whoever can create containers on the daemon, and that person already owns the host (the daemon is root-equivalent): this is not a boundary against them, and the record does not claim it.

**Slice 1 changes only the word.** A container "made by another release" is **still refused**, nothing runs in it and no exec exists; the closed word is `workspace_work_old` instead of
`workspace_work_body`, and its sentence says whose container it is (section 6). A test holds that every case still refuses and starts no exec.

## 4. Items 2 to 4: when a container is replaced, what it costs, and a crash at every step (slice 2, not built)

**When (item 2).** Only at the **start of a stopped workspace**, inside the lifecycle manager's transition (the workspace's lock), after the classification of section 3 said "another release". A **running**
workspace is never touched: a run that is going, a terminal or editor a person has attached (`attached.go`), a dev server: none of them is replaced under the person. It is replaced the next time it is stopped and
started, by the person or by the idle stop; until then the console says "made by another release, will be made again at its next start". A workspace with a run in flight cannot be stopped without ending the run, which
the existing stop rules already decide; the replacement adds no new way to end one.

**What a replacement loses (item 3).** The contents of `/tmp` (a tmpfs), every process left behind (a dev server, a shell, code-server's process: they are the old container's), and anything the old container held
outside the binds (nothing is installed there: the root is read-only). **Kept:** the files and uncommitted changes in `/work`, the Claude sessions, the cache, the code-server data, the profile files.
The person is told **before** (the workspace page: "made by release X; at its next start it is made again: /tmp and running processes are lost, your files, sessions and cache are kept") and **after** (the
audit line `transition=remake` with the old and new body revisions, and the sentence of the start's answer).

**A failure halfway (item 4).** The rule is: **at every moment at least one complete container of the workspace exists under a name from which the next start can decide**. **The containers' own names are the marker (built in slice 2):**
there is no field in the record, because the daemon's state is the truth and a record write cannot be atomic with a rename; `-new` and `-old` are the two transitional names. The order, with the state after a failure at each step:

| # | Step | If the process dies here |
|---|---|---|
| 1 | classify (section 3), take the lock | nothing changed |
| 2 | (no marker: the names are it) | |
| 3 | create the new container under `cirak-ws-<id>-new`, not started (built like a create) | main and a stray `-new`: the next start keeps `-new` if it is still the pinned body of this release, else removes it, and goes on |
| 4 | rename the old container to `cirak-ws-<id>-old` | **no container under the main name**: the next start sees `-old` and `-new` and rolls **forward** (step 5) |
| 5 | rename `-new` to the main name | main name is the new one, `-old` remains: the next start removes `-old` |
| 6 | remove `-old` | done |
| 7 | start normally | nothing to redo |

The recovery rule is one sentence: **roll forward when `-new` is complete (it is this Bridge's own for this workspace and is the pinned body of this release), otherwise roll back (rename `-old` to the main name, remove `-new`)**; **the table and the rule say the same (review #2015 P3-3):** with the main name present, a `-new` that is the pinned body of this release is kept and used (the swap goes on from step 4), any other is removed and rebuilt; with the main name absent the rule above decides; after a
recovery the start looks once more, so a container rolled back that is itself old is re-made in the same start. **Built in slice 2:** `settleRemake` runs at the start of every workspace before anything is started; the engine's allowlist gained
`GET`/`DELETE` of the two transitional names and `POST /containers/{name}/rename?name=` (one query, one of the same workspace's three names, never the name it already has; never a start, stop or exec on a transitional name);
the fault tests make each of the four daemon calls of a replacement fail (the create, the first rename, the second rename, the removal) and assert the state it leaves (this table) and that the next start ends with exactly one container under the main
name, the create's body, and none under the transitional ones. A container under a transitional name that is **not this Bridge's own** is never removed: the start refuses. Only a **stopped, work-rights workspace whose template still exists** is touched.
The daemon's container rename is in the Engine API since v1.25, below `DockerAPIVersion` (1.44); it was **not run against a real daemon** (UNVERIFIED).

## 5. Item 5: one stable parts path, who builds the parts, when old parts go (slice 3, not built)

Today `apps_dir` changes with every release, and a container binds it by path. The wish: an upgrade edits no configuration by hand. Three ways, with what each costs:

1. **Versioned directories, the configuration follows** (today, plus `cirak upgrade` writes the new `apps_dir` and builds the parts): no new mechanism, but `cirak upgrade` edits the configuration.
2. **A stable path that is a symlink** (`.../apps/current -> apps-rcNN`): `checkAppsDir` refuses a symlink for the directory and for every ancestor, on purpose; relaxing it is a security decision.
3. **A stable path that is a real directory, replaced atomically** (`renameat2(RENAME_EXCHANGE)` of `current` and `next`, Linux): `checkAppsDir` stays as it is. A container made before the exchange keeps the **old inode**
   (a bind mount follows the directory it was made with), so the **path no longer says which parts a container runs**. This is why slice 1 already puts the pin on the container (`cirak.parts`): with a stable
   path the check must compare that label with the template's current pin, **or a container would run parts that the current pin did not verify** (the start-time check reads the new tree at the path, the container runs the old
   one). Whether the filesystem of the parts directory supports `RENAME_EXCHANGE` is **UNVERIFIED**.

**Recommendation (DQ-UP-1): 3 with the label comparison**, falling back to 1 where the exchange is not available. **Who builds the parts:** `cirak workspace apps build` (the operator's command, A1 VP1) stays the only
builder; `cirak upgrade` runs it when the template's pin changes (the Claude binary is the operator's own, so it needs it as an argument or a remembered path: **open**). **When old parts may be removed:** a container
that was made with them may still be running, and removing a mounted directory empties `/opt/cirak` under it. So: only when **no container of this Bridge carries the old digest** in `cirak.parts` (all re-made or deleted),
by an explicit `cirak workspace apps gc` that lists what it would remove first. Nothing removes parts by itself.

## 6. Item 6: the message until it is built (slice 1)

`workspace_work_old` (closed word, `ReasonWorkOld`): "This workspace's container was made by another release of Cirak (its parts folder, its /tmp, its git setup or its swap differ from what this release makes), so no run starts
in it. Nothing of it was changed or removed: its files, sessions and download cache are where they were. Stop the workspace and start it again: Cirak then makes the container again (what is in /tmp and any process left running are lost; the files, sessions and download cache are kept). If it is still refused after that, export what you need, then delete the workspace and create it again: the
console's Delete or `cirak workspace delete` (delete is blocked while there are stashes or an unverified export)." The MCP answer of a refused run carries `workspace_work_old: <sentence>` (`runner.WorkOldSentence`);
the console shows the same text for the word (`workspaceReasonSentences`); a test holds the two equal. ADR-038 A8's table gains the row.

## 7. What this does not change, and what is open

- **Read-rights workspaces** are not checked against `apps_dir` by `pinnedWorkBody`. A read workspace whose container mounts a parts directory that no longer exists runs with whatever the daemon still holds; slice 2
  must say what the start of such a workspace does (re-make it the same way). **Not decided here.**
- A work container with **no parts mount at all** passed `pinnedWorkBody` (the mount was allowed but not required): a pre-existing gap, found while writing the slice-1 tests. **Closed in #2034 (D140, review #2015 P3-4):** the pin now requires the parts mount whenever the parts
  directory is configured, as it requires the cache; such a container is `workspace_work_body`, never "old".
- Nothing here removes a container, a directory or a parts tree. Slice 1 only labels new containers and names a refusal.

## 8. DESIGN-QUESTIONs

- **DQ-UP-1 (for the planner/maintainer).** The stable parts path: way 1, 2 or 3 of section 5. Recommendation 3, with 1 as the fallback; 2 only if the maintainer accepts a symlink in `checkAppsDir`.
- **DQ-UP-2 (decided by task #2017, "it is wanted in rc.23").** The Bridge **replaces a stopped workspace's container by itself** at its next start (the person typed nothing); it deletes a container, never data. The audit line
  (`transition=remake`, one of `remade`, `completed`, `rolled_back`, `stray_removed`, or `refused_<check>`: section 11) is built; the **console's notice before the start is not built** (open: slice 2b).
- **DQ-UP-4 (for the planner, found by #2040).** `GrantTree` sets the default list as the access list of `work/` itself, so a seeded workspace no longer has the shape `PinDirs` pins (section 11). Which one changes?
- **DQ-UP-3 (for the planner).** `cirak upgrade` and the Claude binary: it must be supplied to rebuild the parts. Remember the operator's last path, or ask for it each time?

## 9. The slices

1. **This PR:** this record, the labels `cirak.body` and `cirak.parts` on every new container, the classification and the word `workspace_work_old` with its sentences. No behaviour is widened.
2. **Built (task #2017):** the remake at start (section 4), the allowlist's rename, the fault tests, the audit line. **Not built:** the console's notice before the start, the read workspace's rule (a read container is never replaced), the requirement of the parts mount in the pin, and the real-Docker case below.
3. The stable parts path and `cirak workspace apps gc` (section 5).

**The real-Docker case (D140, #2034) is written** (`TestRealDockerAWorkspaceSurvivesAnUpgradeOfTheParts` in `cmd/cirak/wsrealdocker_test.go`, GitHub CI only): a project workspace with a finished run, an uncommitted change in `/work` and a file in the cache is stopped; a second parts directory
is made; the Bridge's provider is rebuilt over it; the workspace is started again; expected: one container under the main name, the new parts mounted, the change, the cache file and the session (a second prompt sees the first) there, and a run that works. Its first form (below) is kept for what it said:
**A case for the real-Docker test (REAL-DOCKER, #1931), slice 2:** make a workspace, build a second parts directory, point `apps_dir` at it, open the workspace again: slice 1 expects `workspace_work_old`
(and the run refused); slice 2 expects a run that works, the same `/work` files and the same Claude session. It is **not** added to the real-Docker test in slice 1: it cannot run on this host, and a case that
cannot be run is not added blind.

## 10. What was not verified

Nothing was run against a Docker daemon (none may be contacted from here); the classification is proved against the fake daemon, which reports what the real one reports for the fields used (`Mounts`, `HostConfig.Tmpfs`,
`Config.Labels`), UNVERIFIED for the exact `Tmpfs` strings of a real rc.21 container (`size=1g` and `rw,noexec,nosuid,nodev,size=1g` are the two forms the repository's own tests use). `RENAME_EXCHANGE` and the daemon's rename were
not tried.

## 11. The cause of the `workspace_ownership` of the first real-Docker run (#2018 P3-3, found on the CI runner)

The first run of the real-Docker case (#2034) was refused with `workspace_ownership` by a second full `PinDirs`; the directory was not named. A re-made container now writes `outcome=refused_<check>` in its audit line when it is refused for ownership, and `PinDirs` has a sibling, `PinCheck`, that returns the word of the first check that refuses (`dir_<name>_<missing|make|type|mode|owner|access_acl|default_acl>`, `state_dir_…`, `id_dir_…`, `settings_file`, `git_file`, `secret_path`; closed, never a path). The real-Docker case logs `PinCheck` of the workspace after it has lived, and the access list of `work/` beside the expected one. Read on the runner's real daemon (run 51996375401, head `c4d89ac966`):

- `PinCheck` = **`dir_work_access_acl`**: only the access list of `work/` differs; mode 0770 and the owner are as pinned.
- The access list of `work/` is **the default list**: `user:<bridge>:rwx` and `user:<container>:rwx`, mask `rwx`. The entry the create gives it, `user:<daemon>:--x`, is gone. The default list is as pinned.
- The writer that sets an access list equal to the default list on `work/` is `GrantTree` (`seed.go` calls it on `work/` after the clone): it sets `dirList` as both the access and the default list of every directory it visits, **including the root**. So a workspace whose project was seeded no longer has the shape `PinDirs` verifies, and a second full `PinDirs` on it refuses. This is why re-make verifies the directories of a lived workspace by owner and type only and re-pins only the two files (§4).

This is read on a runner, where the "daemon" is a stand-in (a socket proxy, uid 1005 that owns nothing); it is **not** known from here whether, on a host with a real rootless daemon, the missing `daemon:--x` on `work/` matters to the bind mount (the daemon reaches `work/` through the traversal entries of `<state_dir>/<id>`, and the container's user holds `rwx`). It is a **DESIGN-QUESTION** for the planner (not decided here): should `GrantTree` leave the root's own access list as `PinDirs` pins it (only the default list and what is below), or is the access list of a seeded `work/` meant to be the default list and `PinDirs` the thing to be relaxed for a workspace that has lived?
