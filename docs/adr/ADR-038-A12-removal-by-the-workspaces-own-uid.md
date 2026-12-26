# ADR-038 Amendment A12: what a workspace's tools made is removed by the workspace's own uid (WS-CLEAN)

Date: 2026-12-25. Status: **PROPOSED** (task #1913; stacked on PR #1895, HOME-CACHE, A10; slice 2, the button and the command, is task #1956: section 8). **Numbering:** A8 is WS-WRITE, A9 is reserved for TOKEN-HIDE (PR #1867), A10 is HOME-CACHE, A11 is
the toolchains record (PR #1896); this record takes the next free number. It answers the finding R1895-E P2-1 of the HOME-CACHE review, and the planner's points 1 to 4 of task #1913.

## 1. The problem

The directories a workspace's container writes (`<state_dir>/<id>/work`, `claude`, `cache`, `opencode`, `code`) are the Bridge's, 0770 plus an access list that names the Bridge's uid and the
container's mapped uid (`WorkDefaultACL`), with the same default list. What the container makes inside inherits the default list, so the Bridge's uid is a **named user entry** of every new
directory. A named entry is limited by the list's **mask**, and the mask follows the group bits of the mode the creating process asked for. A tool that makes a directory `0755`, and Go's module
cache, which leaves its directories `0555` and its files `0444` on purpose, leave a mask of `r-x`: the Bridge can list such a directory but cannot remove an entry of it. So neither `ClearCache`
(A10) nor the delete of a workspace (W6) can empty it, and gigabytes stay on a disk that is short of them. The owner (the container's uid) can always `chmod` its own directory again.

## 2. The proof (point 1 of the task)

**What was shown, on a worker host, with one uid and no daemon:** in a directory whose list is `u:<me>:rwx,u:<other>:rwx,g::---,m::rwx,o::---` with the same default list, a plain `mkdir` gives
`user:<other>:rwx` with mask `rwx`; `mkdir -m 0755` gives `user:<other>:rwx #effective:r-x` with mask `r-x`; `chmod 0555` of an existing directory gives the same `#effective:r-x`. So the mechanism
holds exactly as stated: the named entry the Bridge has is cut to `r-x` by the tool's own mode, and `r-x` on a directory removes nothing below it.

**What could not be run here (UNVERIFIED):** the two-uid run itself (the container's uid makes the tree, the Bridge's uid tries to remove it). On the worker host `unshare -r` is refused
(`/proc/self/uid_map: Operation not permitted`); `unshare --map-auto --map-root-user` makes a namespace, but `setpriv --reuid` inside it fails with `setresuid: Operation not permitted`
(`apparmor_restrict_unprivileged_userns=1` leaves no `CAP_SETUID` in it), so no second uid can act. The repository has no privileged test that fits (its live tests need the daemon, which no
worker may touch). The runbook step below (section 6) is the check on a live host.

## 3. The decision (point 2): a cleaner of the workspace's own image and uid

When, and only when, the Bridge's own removal failed, the provider runs a **cleaner**: a short-lived container `cirak-clean-<id>`.

- **What it is:** the workspace's template image, with the image's own user (the user the workspace's container has; numeric, not root, or nothing is made); its one command is
  `/opt/cirak/bin/cirak-ws-run clean <cache|all>` from the read-only parts volume, with the image's entry point cleared.
- **What it is not given:** no network (`NetworkMode none`), no environment, no secret, no profile, no capability (`CapDrop ALL`), a read-only root file system, `no-new-privileges`,
  32 processes, 256 MiB, one CPU, restart `no`, a bounded log. The only writable things in it are the directories to empty, each mounted at `/clean/<name>`; a directory that is not the
  Bridge's own real directory (a link, another owner's) is never mounted.
- **What the wrapper does:** for every directory directly under `/clean`, everything below it is removed and the directory itself is kept (it is the Bridge's, pinned, and it is the mount
  point). A link is removed as a link and never followed; a directory is opened without following a link, checked to be the entry that was looked at, made `u+rwx` through its own descriptor
  (an `fchmod`, never a path), emptied depth first and removed. The walk visits at most 4,000,000 entries. Exit 0: nothing is left; 1: something is left or the bound was reached (nothing is said
  of what or where); any other command line is refused with 125 and nothing is touched (an old wrapper without `clean` gives the same 125, which the provider answers `wrapper_old`).
- **Bounded in time:** 10 minutes for create, start, the clean and the wait (`CleanTimeout`); a cleaner that has not ended is stopped and removed, and the call is `workspace_storage`.
  Whatever happens the cleaner is stopped and removed on a context of its own. A leftover cleaner of this Bridge and this workspace (a crash between create and delete) is removed first; a
  container of that name that is not one is refused (`workspace_ownership`) and kept.
- **The daemon calls:** the allowlist gains the cleaner's start, stop, inspect and remove (`cirak-clean-<id>`), and never an exec, a kill, a log, an archive or a top of it.
- **Who calls it:** `ClearCache` when its `ClearDir` failed (word `cache`, the cache only), then `ClearDir` again; `Delete` when its `RemoveAll` of `<state_dir>/<id>` failed (word `all`,
  every one of `work`, `claude`, `cache`, `opencode`, `code` that is there), then `RemoveAll` again. A failure leaves what was: a delete stays dormant and can be repeated.
- **Under the workspace's lock, audited:** a delete already runs under the Manager's lock between an attempt and an outcome line. The clear of a cache gets `Manager.ClearCache`: it takes
  the workspace's lock, writes an attempt line, asks the provider, and writes the outcome (`transition=clear_cache`, reason `clear_manual`, or `clear_failed`); a host workspace or no clearer
  is one `refused` line. This answers A10's "not serialized" (R1895-E P3-3) for every caller that goes through the Manager.

**Why not something else.** The Bridge's uid cannot be given a stronger right: the mask is the tool's own choice, made at every `mkdir`. A setuid helper, or the daemon's own `chown` as root,
would give the Bridge a way to act as a uid that is not its own on any path. An exec in the workspace's own container would need it started, with its network, secret and profile, for a
removal. The cleaner runs the workspace's own code (the wrapper from the volume the workspace already runs) with less than the workspace has.

## 4. The surfaces (point 3, DQ-3): slice 2 (built: section 8)

The console button "Clear downloads" for a stopped workspace (operator role, a confirmation, the size shown from `CacheState`) and `cirak workspace cache clear <id>` are slice 2; both call
`Manager.ClearCache`. Slice 1 wires no caller (the Manager's `Cache` is set nowhere, as its `Deleter` is not). Until then the console sentence of `workspace_cache_full` says what a person can
do today: "The workspace's download cache is full. Stop the workspace; the operator then empties its cache on the host (the runbook's step, nothing else is removed). There is no button for this
yet; the next run downloads again." (R1895-B P3-2: the sentence of A10 promised an operator action nothing wired.)

## 5. The walk of a cache (point 4)

`TreeSizer.TreeBytes` takes the caller's context (looked at every 1,024 entries) and visits at most 1,000,000 entries; past them it answers `ErrTreeTooLarge` with the sum so far. The start check
counts such a cache as **full** (`workspace_cache_full`: the person clears it); `CacheState` leaves it unmeasured. (R1895-B P3-1.)

## 6. The operator's step until slice 2 (now the last resort), and the live check

Both are in `docs/runbooks/ADR-038-A12-clear-a-workspace-cache.md`. With the workspace **stopped** in the console, on the Bridge's host, as root (the files are the container's mapped uid's):
`find <state_dir>/<id>/cache -mindepth 1 -delete`. Nothing else of the workspace is touched; the next run downloads again.

**The live check of the cleaner (not run by any worker):** in a stopped workspace whose cache holds Go's module cache (`go mod download` in a run), call the clear; expect exit 0 and an empty
`cache/`, the directory itself kept; `docker ps -a` shows no `cirak-clean-` container afterwards.

## 7. What is not built, and limits

- The cleaner is proven against the fake daemon only, and the wrapper's walk against one uid's trees (0555 directories, 0444 files, a FIFO, links out of the tree): **UNVERIFIED** on a live
  daemon.
- An entry the container's uid does not own and cannot remove (a file a tool made as another uid of the namespace) is left, and the call is `workspace_storage`.
- The size of what was removed is not reported (the outcome line carries no bytes).
- A workspace made before this release runs the cleaner as well (it needs only the image and the parts volume); a parts volume older than this release has no `clean` and answers
  `wrapper_old` (rebuild the volume).

## 8. Slice 2, built (WS-CLEAN-2, task #1956)

**The two surfaces of section 4 exist, and both ask `Manager.ClearCache`.** The Bridge's lifecycle manager is now built **with** the provider's clear (`Deps.Cache`; slice 1 left it nil, so
every clear was `unavailable`). The manager holds the workspace's lock, writes the `transition=clear_cache` attempt and outcome lines (reason `clear_manual`, or `clear_failed`) and asks the
provider, which refuses a running workspace (`workspace_busy`) and falls back to the cleaner of section 3.

- **The console button "Clear downloads".** The page of one workspace has a **Downloads** part: the size of the cache and its limit (`CacheState`, read for that page only, bounded to 5
  seconds: a longer walk says "not measured"), a line when it is full, and the button only for a workspace the daemon reports **stopped** (no drift) whose container mounts the cache, when
  `console.workspaces_socket` is configured. The button asks the person first, naming the workspace and the size ("its tools download them again on their next run; nothing else of the
  workspace is removed"), then sends one `POST /workspaces/{id}/clear-cache` with the body `{}`: the **twelfth** template of the gate (ADR-031 amendment), the third of the workspaces socket,
  with every check of start and stop (operator, owner gate, the strict body). Its audit line has the action `clear_cache`. The script is `dashboard-workspaces.js`, with its own 4 KiB cap
  (D112, outside the D94 sum), loaded only when the button is there; a refusal shows the sentence of its closed word, or the word itself.
- **`cirak workspace cache clear <id> --ticket <ticket>`.** It asks the running Bridge through the service user's **admin socket** (ADR-020 b, as `cirak admin release-guard` does): the new
  operation `workspace_cache_clear` takes a workspace ID of the closed shape and a ticket, and writes one AUDIT line `event=workspace_cache_clear` with the principal and the ticket. Its
  connection has a bound of its own (3 minutes for the clear, against 60 seconds for a release). The command prints the JSON answer, says the closed word of a refusal in a sentence, and exits
  0 (cleared), 1 (refused or unreachable) or 2 (usage). The admin package links no workspace code: an adapter of the Bridge turns a workspace error into the closed code and reason the
  workspaces socket answers too.
- **The sentence of `workspace_cache_full`** now names both: "The workspace's download cache is full. Stop the workspace, then clear its downloads: the Clear downloads button on its page, or
  `cirak workspace cache clear <id>` as the service user (nothing else is removed; the next run downloads again)."

**The P3s of the gate of #1918 (slice 1).**

- **A directory whose owner bits lack `r`** (0300, 0000, 0100) cannot be opened before its mode changes: the wrapper's walk now makes it `u+rwx` through the root it is in (`os.Root.Chmod`,
  which never leaves that root) and opens it again, still checking that what it opened is the directory it looked at (planner's point).
- **A depth bound** (review #1921 P3-2): every level of the walk holds an open directory, so it stops at **256 levels**; a deeper tree is left and counted (exit 1), nothing above it is
  missed.
- **The cleaner's removal is armed only after its create succeeded** (review #1921 P3-1): a create that fails sends no stop and no delete of that name, so a container of that name made by
  someone else between the look for a leftover and the create is never removed.

**Not done here.** The real-Docker test (#1931, PR #1940, not on `main` when this was written) should clear the cache of a workspace that holds Go's module cache, and delete one; that is the
test's own next step. The clear is still proven against the fake daemon only (**UNVERIFIED** on a live daemon, section 7). A Bridge whose workspaces socket is configured but not opened
(a read-only process, or the same-user refusal) still shows the button; the gate then answers that the console did not answer, and nothing is cleared.
