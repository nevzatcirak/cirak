# ADR-038 Amendment A15: a workspace survives a Cirak upgrade (WS-UPGRADE)

Date: 2026-12-26. Status: **PROPOSED** (task #2009; the record and slice 1; main is open again; the replacement is wanted in rc.23). **Numbering:** A13 is the stack-of-services record, A14 the removal of a workspace (WS-DELETE)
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
  once the **known differences of earlier releases are undone**. The table of known differences is in the code (`madeByAnotherRelease`) and has three rows today: the **parts folder** under another path
  (a read-only bind of `/opt/cirak`, source differs); the **`/tmp` of before D127 item 2** (`size=1g`, or what the daemon reports of it: `rw,noexec,nosuid,nodev,size=1g`); the **git configuration mount**
  absent (before D133). At least one must have been undone. A release that changes the body adds its own row (and raises `BodyRevision`);
- **changed by somebody else:** anything else that differs (a capability, another source, a writable parts mount, an unknown `/tmp`, another user's work directory), **or a known difference together
  with an unknown one**. It stays `workspace_work_body`, as today, and is never replaced.

Two labels make a container say what it was made with, **a help and never an authority**: `cirak.body` (the revision of the body, `BodyRevision`, 2 from rc.23; a container with none was made by rc.22 or earlier) and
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

**A failure halfway (item 4).** The rule is: **at every moment at least one complete container of the workspace exists under a name from which the next start can decide**, and a marker in the workspace's
record says which step was reached. The order, with the state after a crash at each step:

| # | Step | If the process dies here |
|---|---|---|
| 1 | classify (section 3), take the lock | nothing changed |
| 2 | write the marker `remake{from, revision}` into the record, durably | marker, old container intact: the next start redoes step 3 |
| 3 | create the new container under `cirak-ws-<id>-new` (labelled `cirak.remake`), not started | a stray `-new`: the next start removes it, then redoes 3 |
| 4 | rename the old container to `cirak-ws-<id>-old` | **no container under the main name**: the next start sees marker + `-old` + `-new` and rolls **forward** (step 5) |
| 5 | rename `-new` to the main name | main name is the new one, `-old` remains: the next start removes `-old` |
| 6 | remove `-old` | done; the marker remains until step 7 |
| 7 | clear the marker; start normally | nothing to redo |

The recovery rule is one sentence: **roll forward when `-new` is complete (it exists and has the current labels), otherwise roll back (rename `-old` to the main name, remove `-new`)**. A fault test crashes
the provider before and after each of the six daemon calls (the repository's `appsbuild_fault_linux_test.go` is the pattern) and asserts the next start ends with exactly one container under the main name and no marker.
The daemon's container rename (`POST /containers/{id}/rename`) is not in the engine's allowlist yet; slice 2 adds it, and whether it is inside `DockerAPIVersion`'s range is **UNVERIFIED** here.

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

`workspace_work_old` (closed word, `ReasonWorkOld`): "This workspace's container was made by another release of Cirak (its parts folder, its /tmp or its git setup differ from what this release makes), so no run starts
in it. Nothing of it was changed or removed: its files, sessions and download cache are where they were. Until Cirak can re-make it by itself, export what you need, then delete the workspace and create it again: the
console's Delete or `cirak workspace delete` (delete is blocked while there are stashes or an unverified export)." The MCP answer of a refused run carries `workspace_work_old: <sentence>` (`runner.WorkOldSentence`);
the console shows the same text for the word (`workspaceReasonSentences`); a test holds the two equal. ADR-038 A8's table gains the row.

## 7. What this does not change, and what is open

- **Read-rights workspaces** are not checked against `apps_dir` by `pinnedWorkBody`. A read workspace whose container mounts a parts directory that no longer exists runs with whatever the daemon still holds; slice 2
  must say what the start of such a workspace does (re-make it the same way). **Not decided here.**
- A work container with **no parts mount at all** passes `pinnedWorkBody` today (the mount is allowed but not required): a pre-existing gap, found while writing the slice-1 tests; the run then fails at its first exec, never
  with extra rights. Not changed in slice 1; to be required in slice 2.
- Nothing here removes a container, a directory or a parts tree. Slice 1 only labels new containers and names a refusal.

## 8. DESIGN-QUESTIONs

- **DQ-UP-1 (for the planner/maintainer).** The stable parts path: way 1, 2 or 3 of section 5. Recommendation 3, with 1 as the fallback; 2 only if the maintainer accepts a symlink in `checkAppsDir`.
- **DQ-UP-2 (for the maintainer).** May the Bridge **replace a stopped workspace's container by itself** at its next start (the person typed nothing), or should the person press an "Update workspace" button? It deletes a
  container, never data. Recommendation: by itself, with the audit line and the page's notice, because "nothing is typed" is the goal.
- **DQ-UP-3 (for the planner).** `cirak upgrade` and the Claude binary: it must be supplied to rebuild the parts. Remember the operator's last path, or ask for it each time?

## 9. The slices

1. **This PR:** this record, the labels `cirak.body` and `cirak.parts` on every new container, the classification and the word `workspace_work_old` with its sentences. No behaviour is widened.
2. The remake at start (section 4), the allowlist's rename, the fault test, the console's notice, the real-Docker case below, and the read workspace's rule.
3. The stable parts path and `cirak workspace apps gc` (section 5).

**A case for the real-Docker test (REAL-DOCKER, #1931), slice 2:** make a workspace, build a second parts directory, point `apps_dir` at it, open the workspace again: slice 1 expects `workspace_work_old`
(and the run refused); slice 2 expects a run that works, the same `/work` files and the same Claude session. It is **not** added to the real-Docker test in slice 1: it cannot run on this host, and a case that
cannot be run is not added blind.

## 10. What was not verified

Nothing was run against a Docker daemon (none may be contacted from here); the classification is proved against the fake daemon, which reports what the real one reports for the fields used (`Mounts`, `HostConfig.Tmpfs`,
`Config.Labels`), UNVERIFIED for the exact `Tmpfs` strings of a real rc.21 container (`size=1g` and `rw,noexec,nosuid,nodev,size=1g` are the two forms the repository's own tests use). `RENAME_EXCHANGE` and the daemon's rename were
not tried.
