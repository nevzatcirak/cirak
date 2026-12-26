# ADR-033 Amendment A1: the Bridge refreshes its clone before the first seed of a workspace (ADR-022 A1 slice WP5, D117)

Date: 2026-12-25. Status: **PROPOSED** (task #1924; slice WP5 of ADR-022 A1; WP-DQ-3 was decided by D117, "accepted for WP2; a refresh is the next slice"; it changes no D-item). A review follows.

## 1. The change to ADR-033

ADR-033 says the Bridge clones once, at onboarding, and **never writes the clone afterwards**. ADR-022 A1 inherited that: a workspace was seeded from the clone **as of onboarding**, so "do X in this
repository" could work on old code. This amendment makes **one exception**: before the **first** seed of a project's workspace the Bridge runs one `git fetch` of the default branch from the
recorded origin into its own clone. Nothing else about ADR-033 changes (the clone's checks, its private environment, its credential rule, its bounds).

## 2. What is built

- **`projects.Refresher.Refresh(ctx, name, remote)`** (`internal/projects/refresh.go`): `RefreshArgv`, the fetch, built element by element; `verifyClone` before and after (the destination is a real
  directory of the Bridge's, `.git` a real directory, the single `origin` equals the URL built from the validated remote, no executable hook); also no `objects/info/alternates`,
  `http-alternates`, `shallow`, `info/grafts` or `commondir`; a `HEAD` that is `ref: refs/heads/<name>` with a name of the safe shape (the shape `mcp.SafeBranch` allows, no `..`, `//`, `@{`,
  trailing `/`, `.` or `.lock`, never one that git could read as an option); the clone not already past `projects.clone_max_bytes`.
- **When:** `workspaceEnsurer.seedBeforeStart`, **inside the project's root lock** (the same lock that serialises a seed of that project: no seed and no refresh of one project run together; a second
  refresh of the same clone in one process is refused as `CONFLICT`), after every refusal that stops a seed (a seed already `done`, a workspace that runs and is not seeded, a container that may
  have run, no daemon user) and only when this call is going to seed. **A workspace that is already seeded is never refreshed for, and no workspace's `work/` is ever touched by it.**
- **Where the new state goes:** the refspecs are `+HEAD:refs/heads/<branch>` and `+HEAD:refs/remotes/origin/<branch>` with `--update-head-ok`: the clone's own branch and its remote-tracking ref move to
  the remote's default-branch commit. The seed clones from the clone's `HEAD` (`git clone --no-local --single-branch`), so the workspace gets that commit. **The clone's working tree and index are
  not touched** (no checkout, no merge, no reset), so no filter, hook or `.gitattributes` of the fetched content runs on the host; the working tree is then behind `HEAD` in the Bridge's own clone
  and **no reader of the clone's working-tree files exists**: the readers of the clone are `verifyClone` (`.git/config` and `.git/hooks` only), the disk measure (sizes) and the seed (`git clone --no-local` reads objects). A feature that later reads the clone's files (a catalog or toolchain look at a project) must read them from `HEAD`, not from the working tree.
- **The sentence:** a refresh that did not happen (git not there, the network, a refusal of a check, the time or size bound) **never stops the workspace**: it is seeded from the last state, a closed
  reason goes to the journal (`refresh_git_unavailable`, `refresh_source`, `refresh_no_branch`, `refresh_failed`, `refresh_timeout`, `refresh_too_large`: no git output, no URL, no path), and the
  answer of `create_session{project}` carries `workspace.note`, **one fixed sentence** with the age rounded to minutes, hours or days (`mcp.RepoStaleNote`). Only the call that filled the workspace carries it, and
  **only `create_session{project}` is a way to a first open of a project's workspace today**, so that is the only answer that carries it (the start guard refuses an unseeded one anywhere else).
- **Who waits, and for how long:** the caller of `create_session{project}` waits for the refresh, under the project's root lock, so other workspaces of the same project queue behind it. The refresh is bounded by
  `MaxRefreshTime` (60 s) and is **not** inside the ensure's two-minute bound (it runs between its two arms); the seed after it has its own bound. A request that is cancelled meanwhile stops the fetch (SIGKILL,
  then `cleanPartial`): the refresh then counts as failed (`refresh_failed`), the seed fails on the cancelled context and the call is refused with the storage word, and **the next call refreshes again**: this is the
  one case where a refresh costs a call, and the clone is left clean.
- **The age** is the time of the last successful refresh (`.git/cirak-refreshed`, the Bridge's own file: its content is the Unix time), else the time `git clone` wrote `.git/HEAD`. When neither
  can be read the sentence says the age is not known; it never says the copy is new.

## 3. Threat notes

| Threat | What stops it | Pinned by |
|---|---|---|
| a fetch from somewhere else (a hostile `.git/config`, a redirect) | the URL is **built** from the validated remote (never read from the clone); the clone's single `origin` must equal it before and after; `protocol.allow=never`, https only, `http.followRedirects=false` | the argv test, the origin refusal |
| a hook, fsmonitor or filter runs on the host | `core.hooksPath=/dev/null`, `core.fsmonitor=false`, an empty private `HOME` and gitconfig, `GIT_CONFIG_NOSYSTEM`, `GIT_LFS_SKIP_SMUDGE`; **no checkout happens at all**; no executable hook may exist before or after | the argv and environment tests, the hook refusal |
| submodules | `--no-recurse-submodules`, `fetch.recurseSubmodules=false`, `submodule.recurse=false`; nothing reads `.gitmodules` | the argv test |
| a hostile object or a malformed history | `transfer.fsckObjects` and `fetch.fsckObjects`; git updates a ref only after the objects are checked, so a failed fetch leaves the clone's refs and objects as they were | the argv test |
| a credential leaks | the same helper as the clone, scoped to the organisation (`credential.https://github.com/<org>.helper`), inherited helpers reset, `credential.useHttpPath`; never argv, environment, URL or `.git/config`; git's output is discarded | the argv test |
| a branch name that git reads as an option or a revision | the name comes from `.git/HEAD`, bounded to 256 bytes, checked against the safe shape; the fetch has `--` before the URL and the refspecs are fixed `+HEAD:refs/...` | the branch refusals |
| unbounded time or disk | the disk monitor of `projects.clone_max_bytes` (as the clone's) and a time bound of **at most 60 s** (`MaxRefreshTime`; `projects.clone_timeout_s` when that is shorter: a refresh is a delta, the first clone is not), a clone already past the bound is not fetched into | the timeout and size tests |
| a stopped fetch fills the clone | the runner ends git with `SIGKILL`, which git cannot clean up after: it leaves `objects/pack/tmp_pack_*`, `tmp_idx_*` and `objects/incoming-*`. Left there (and `gc.auto=0`), they count against `projects.clone_max_bytes` and every later refresh (`refresh_too_large`) and **seed** (`seed_too_large`) of the project would refuse. After any fetch that ended by a stop or an error, and before the size of the clone is looked at (so also after a stop of an earlier run), `cleanPartial` removes exactly those names, regular files only, through an `os.Root`, never following a link | the partial-pack tests, one with the names real git leaves |
| the clone is rewritten under a running seed | one root lock for both; the refresh runs before the seed and not after | the ensurer order test |
| the remote rewrites its history | the refspec is forced (`+`): the Bridge's copy follows the remote; a workspace already seeded keeps its own history | the real-git test |
| a stale age passes as fresh | the age comes from the Bridge's own marker or `.git/HEAD`; unreadable is "not known" | the age tests |

## 4. Not done, and not verified

- A **seeded workspace is never refreshed afterwards**: the agent can `git fetch` inside it under the push conditions (ADR-022 A1 section 5). A "refresh my workspace" action is not built.
- The Bridge's clone has **no refresh outside a first seed** (no timer, no `onboard` re-run), so a clone that nobody opens a workspace on stays as it was.
- A second Bridge process on the same `clone_root` is not coordinated (the lock is in-process, as the seed's).
- Only the **default branch** the clone was made from is fetched; a remote whose default branch was renamed since onboarding maps its new `HEAD` onto the clone's old branch name, so the `branch` the answer tells is the old name.
- `http.followRedirects=false` is the clone's setting too: a repository that was renamed or transferred (GitHub answers a redirect) fails every refresh, as it could not have been cloned, and the note's age grows until
  the project is onboarded again under its new name.
- Tested with the **real git offline** (the https URL rewritten to a local repository, as the clone's test does): the argv is accepted by git, the branch and the tracking ref move, the working tree
  and the config do not, and a clone made as the seed makes it holds the new files. **UNVERIFIED:** a fetch from github.com with the configured credential helper (no network in the tests).

## 5. DESIGN-QUESTIONs

- **WP5-DQ-3 (review #1934 DQ-2, for the maintainer): when no refresh happened, is "a note and a stale copy" enough, or should a first open fail when the copy is older than some age (for example 30 days)?**
  Recommendation: the note; refusing would turn a network fault into a denial. (Review #1934's DQ-1, a bound of its own for the refresh, is built: 60 s, section 3.)

- **WP5-DQ-1: should a person be able to ask for the refresh of an existing workspace?** (a) no (this record), the agent fetches inside; (b) a console action that fetches into the workspace's `work/` as the
  agent would, under its rights. **Recommendation:** (a); (b) touches a workspace's `work/` and is a decision.
- **WP5-DQ-2: should the sentence also be an audit line?** The journal has the closed reason; the answer has the sentence. **Recommendation:** no new audit key until an operator asks.
