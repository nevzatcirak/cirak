# ADR-038 Amendment A10: what a workspace downloads survives its container (HOME-CACHE, D124)

Date: 2026-12-25. Status: **PROPOSED** (task #1890; stacked on PR #1868). Decision **D124** on #117 (the maintainer): the packages a repository needs are fetched when its workspace is first opened,
and after the container went down and came up again neither they nor the libraries are fetched again. This record is slice (1) of the planner's answer (HOME-CACHE); (2) TOOLCHAIN (common long-term
versions of Java, Node, Python and Go in the standard image) is a later task. It continues D84. **Numbering** is the planner's: A8 is WS-WRITE, A9 is TOKEN-HIDE; this record takes the next free number.

## 1. The facts today

The worker image has Go only; the root file system is read-only; what survives a stop is `/work` and `/home/ws/.claude`; `/tmp` is a 1 GiB tmpfs and is lost at every stop. So a Go, npm or Maven
cache under `$HOME` cannot even be written, and with WS-WRITE (A8) a run can start `go build`, `npm ci` or `mvn`.

## 2. What is built

| What | Value |
|---|---|
| Host directory | `<state_dir>/<id>/cache`, made and **pinned like `claude/`** by `PinDirs`: the Bridge's, mode 0770, exactly `daemon:--x` and `container:rwx`, default list `bridge:rwx` and `container:rwx`; a missing one is made, an existing one is only verified (a link, another owner or mode or list refuses the workspace: `workspace_ownership`) |
| Mount | read-write at the ONE fixed path **`/home/ws/.cache`** (the container user's XDG cache directory; under `$HOME`, **never inside `/work`**, so a repository never sees it), for every template, every harness, with or without rights |
| Kept over | stop, start, idle stop, dormant and wake, a Bridge restart; removed only with the workspace (`Delete` removes the whole `<state_dir>/<id>` tree) |
| Shared | never: one directory per workspace (one could poison another); the bind source is exactly this workspace's own |
| Counted in | the disk use and limit of the template: it lives inside `<state_dir>/<id>/`, so the project quota or the watermark of `CheckSpace` counts it; on top the **cache limit** is half of `disk_gib`, see 4 |
| Environment | the closed list of section 3, set on the **container** (create body `Env`), so every exec (the Claude run, a tool the run starts, the apps) inherits it |

A workspace **made before this release** has no cache mount and none of the variables (its container cannot be changed); it keeps working exactly as before, as a read or work workspace
(`pinnedWorkBody` accepts a body with neither). It says so: `Provider.CacheState` reports `Mounted: false`; the console's answer is "delete it and create it again to have a cache", the same
sentence as for every body of an older release. (The row field on the workspace page is a follow-up, not built: the dashboard source's shape is pinned by A6.)

## 3. The environment list

One list in one place (`cacheEnv` in `internal/workspace/docker/cache.go`), every value under `/home/ws/.cache`, none under `/work`, none a secret. Checked against each tool's own page on 25 Dec 2026:

| Variable | Tool | Page / state |
|---|---|---|
| `XDG_CACHE_HOME` | everything that follows the XDG base directory spec (pnpm's metadata cache, among others) | the XDG spec |
| `GOCACHE`, `GOMODCACHE`, `GOPATH` | Go (`go help environment`) | VERIFIED: the three are Go's own variables; `GOPATH/bin` is where `go install` writes |
| `npm_config_cache` | npm | VERIFIED: npm reads `npm_config_<key>`; `cache` is the cache directory |
| `PNPM_HOME` | pnpm | VERIFIED on pnpm.io/settings/store: the store is `$PNPM_HOME/store` when it is set. pnpm 13 does NOT read `npm_config_*`, so no `npm_config_store_dir` is set (it would be a dead name) |
| `YARN_CACHE_FOLDER` | Yarn classic and Berry | VERIFIED (yarnpkg.com: "YARN_CACHE_FOLDER will set the cache folder") |
| `YARN_GLOBAL_FOLDER` | Yarn Berry (`globalFolder`, where the global cache goes by default) | **UNVERIFIED by example**: Yarn documents the rule "prefix `YARN_` and write the setting in snake case" and only gives `YARN_CACHE_FOLDER` as the example; W7 shows it |
| `MAVEN_OPTS=-Dmaven.repo.local=/home/ws/.cache/maven/repository` | Maven | VERIFIED: `maven.repo.local` is the local repository property (user or system property, `-D`); `MAVEN_OPTS` is passed to the JVM. `MAVEN_ARGS` (Maven 3.9+) is not used: not confirmed on the pages read |
| `GRADLE_USER_HOME` | Gradle | Gradle's documented user home (its caches and wrapper dists) |
| `PIP_CACHE_DIR` | pip | pip's cache directory variable |
| `UV_CACHE_DIR` | uv | uv's cache directory variable |
| `CARGO_HOME` | Cargo | Cargo's home (registry, git, installed binaries) |
| `CIRAK_TOOLS_DIR` | Cirak: the **next slice's** tools directory (TOOLCHAIN) | nothing reads it yet |

Rows without "VERIFIED" were not re-fetched here; they are the tools' long-standing variables, and the W7 live check lists each as a one-line command. A name that is not in the list is not set.

**The Claude run's environment rules** (`containerEnvRules`): every name of the list is `drop` for the Spec's environment, so a worker run's host value of the same name (`GOCACHE`, `GOMODCACHE`
exist there) is never passed, and the container's own value is what the run sees; nothing of the host's reaches the container. **The work body check** (`pinnedWorkBody`, A8): a container with the
cache mount carries exactly this list, every value as fixed, once; one with no cache mount carries none of the names; any other mix (a name moved into `/work`, half the list, a cache mounted
read-only, another source) is `workspace_work_body`. `MAVEN_OPTS` holds the one repository flag and nothing else.

## 4. A full cache

The cache limit is **half of the template's `disk_gib`** (the other half is the work tree, the profile and what the tools write elsewhere). A start whose cache has reached it is refused with the closed
word **`workspace_cache_full`**; the console sentence: "The workspace's download cache is full. Stop the workspace and the operator clears its cache (nothing else is removed); the next run downloads
again." Nothing is deleted by itself. The size is read by a bounded walk (it stops at the limit) when the file system can total a tree; one that cannot has no cache check and the file system's own limit still
applies (a tool then fails with its own "no space").

**Clearing only the cache:** `Provider.ClearCache(ctx, id)` empties `cache/` of a **stopped** workspace and nothing else (not the directory itself, not `work/`, `claude/`, the profile, the records, the
container). It refuses (`workspace_busy`) a container that is not stopped, a cache that is a link or another owner's (`workspace_ownership`), a container that is not this workspace's, and it answers
`workspace_storage` when a removal fails (the cause never leaves). **What is left:** no console button or command line wires it yet (the console later, as the task says); until then it is the operator's
call from code only, and a person can delete the workspace instead. Files a container's sub-uid made with a mode of 0755 are not removable by the Bridge (the same limit as the workspace's delete: W7).

## 5. What this does not do

- It does not fetch packages or install a toolchain (TOOLCHAIN, the next slice); it only gives the tools a place to write and keeps it.
- It does not change the rights: a read workspace has the same cache; its run has no shell to use it, but an app (code-server) does.
- The cache is **one uid, one trust domain** (A7): a command of a work run can put anything into it; what a later run builds from the cache is as trustworthy as the earlier runs of the same workspace.
  Not sharing between workspaces is exactly what keeps that inside one workspace. A cache poisoned by a prompt-injected run is cured by clearing it.
- It does not make `/tmp` bigger or kept.

## 6. UNVERIFIED until the live check (W7)

That a real daemon creates the mount point `/home/ws/.cache` in a read-only root file system (it does for `/work` and `/home/ws/.claude`); that the container user can write the directory through the
default list; that `go build`, `npm ci` and `mvn` write below it; `YARN_GLOBAL_FOLDER`; that a real `docker inspect` lists the environment in `Config.Env` as the create body gave it.

## 7. DESIGN-QUESTIONs

- **HOME-CACHE-DQ-1:** the cache limit (half of `disk_gib`) is the author's number. A per-template `cache_gib` is a later key if the first live use shows the need.
- **HOME-CACHE-DQ-2:** ADR number A10 (the planner's).
- **HOME-CACHE-DQ-3:** `ClearCache` has no caller yet; which surface (console button, `cirak workspace cache clear <id>`) and who may press it is the maintainer's.
