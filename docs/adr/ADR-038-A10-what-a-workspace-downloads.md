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
| Counted in | it lives inside `<state_dir>/<id>/`, so under a **project quota** it is part of the workspace's own bound (like `work/`); under the **watermark** the bound is the free space of the whole state file system, checked at Create and Start, so one run can grow the cache until that fills (the same as `work/` before this release). On top, the **cache limit** (half of `disk_gib`) is checked **at Start only**, see 4 |
| Environment | the closed list of section 3, set on the **container** (create body `Env`), so every exec (the Claude run, a tool the run starts, the apps) inherits it |

A **read** workspace **made before this release** has no cache mount and none of the variables (its container cannot be changed); it keeps working exactly as before (a read run never comes
through the work body check). It says so: `Provider.CacheState` reports `Mounted: false`; the console's answer is "delete it and create it again to have a cache", the same sentence as for every
body of an older release. **An older read workspace therefore needs a new one to get the cache and the JVM proxy** (`JAVA_TOOL_OPTIONS`, the Maven switches, `YARN_HTTPS_PROXY`, `GOFLAGS`): Maven
and Gradle there cannot reach the network (R1910 P3-7). **A work container has no such case** (FIX-1910, #1910 P2-1'): no released version ever made a container with `rights: work` (it came
with #1868, after rc.20), so `pinnedWorkBody` refuses a work container **with no cache mount** (`workspace_work_body`), whatever its environment says; there is no relaxed branch for one.
(The row field on the workspace page is a follow-up, not built: the dashboard source's shape is pinned by A6.)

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
| `MAVEN_OPTS=-Dmaven.repo.local=/home/ws/.cache/maven/repository -Daether.connector.http.useSystemProperties=true -Daether.transport.apache.useSystemProperties=true` | Maven | VERIFIED: `maven.repo.local` is the local repository property (user or system property, `-D`); `MAVEN_OPTS` is passed to the JVM. The two `aether...useSystemProperties` switches are the proxy part, see 3a. `MAVEN_ARGS` (Maven 3.9+) is not used: not confirmed on the pages read |
| `GOFLAGS=-modcacherw` | Go | VERIFIED: `-modcacherw` is a build flag ("leave newly-created directories in the module cache read-write instead of making them read-only") and `GOFLAGS` applies a flag to a go command when the command knows it. Without it `go mod` makes the module cache read-only (0555 directories) and the Bridge's uid cannot empty it (`ClearCache`). **GOFLAGS is replaced, not merged**: a repository cannot set it (only the environment and the user's `go env -w` file can, and `$HOME` is read-only); a run's own `export GOFLAGS=...` in its shell replaces ours for that command, which only costs the read-write cache. |
| `JAVA_TOOL_OPTIONS=-Dhttps.proxyHost=<this workspace's proxy> -Dhttps.proxyPort=3128 -Dhttp.nonProxyHosts=localhost\|127.*\|[::1]` | every JVM tool (Maven, the Gradle client and its daemon, javac) | **set only for a workspace with an egress proxy**, composed from its own proxy's name (3a). The JVM reads this variable at every start (the JVM's own rule: UNVERIFIED on a page here; a JVM prints "Picked up JAVA_TOOL_OPTIONS" to stderr). |
| `YARN_HTTPS_PROXY=http://<this workspace's proxy>:3128` | Yarn Berry (`httpsProxy`) | composed with the proxy (3a); name by the naming rule, **UNVERIFIED by example** |
| `GRADLE_USER_HOME` | Gradle | Gradle's documented user home (its caches and wrapper dists) |
| `PIP_CACHE_DIR` | pip | pip's cache directory variable |
| `UV_CACHE_DIR` | uv | uv's cache directory variable |
| `CARGO_HOME` | Cargo | Cargo's home (registry, git, installed binaries) |
| `CIRAK_TOOLS_DIR` | Cirak: the **next slice's** tools directory (TOOLCHAIN) | nothing reads it yet |

Rows without "VERIFIED" were not re-fetched here; they are the tools' long-standing variables, and the W7 live check lists each as a one-line command. A name that is not in the list is not set.

### 3a. The proxy, for the tools that do not read `HTTPS_PROXY` (M1895)

The workspace's only way out is its egress proxy, told by `HTTPS_PROXY`/`https_proxy` (`ProxyEnv`). Who reads that, from the tools' own pages (25 Dec 2026):

| Tool | Reads `HTTPS_PROXY`? | What is set |
|---|---|---|
| Go | yes (`net/http` `ProxyFromEnvironment`; `go help environment`) | nothing more; not re-fetched |
| npm | **yes** ("If the HTTPS_PROXY or https_proxy or HTTP_PROXY or http_proxy environment variables are set, proxy settings will be honored by the underlying make-fetch-happen library", docs.npmjs.com config) | nothing more |
| pnpm | **yes**, as the fallback of `httpsProxy` ("then the HTTPS_PROXY or https_proxy environment variable", pnpm.io/settings/network) | nothing more |
| Yarn Berry | **no**: the documented route is the `httpsProxy` setting (yarnpkg.com/configuration/yarnrc), no environment variable is documented | `YARN_HTTPS_PROXY` (the `YARN_` + snake-case rule: UNVERIFIED by example) |
| Yarn classic | UNVERIFIED | nothing |
| pip | **yes** ("by setting the standard environment-variables http_proxy, https_proxy and no_proxy", pip user guide) | nothing more |
| uv | **yes** (`HTTPS_PROXY`, uv environment variables page, since 0.1.38) | nothing more |
| Cargo | **yes** (`http.proxy` is read from `CARGO_HTTP_PROXY`, `HTTPS_PROXY`, `https_proxy`, `http_proxy`; The Cargo Book) | nothing more |
| **Maven 3.9** | **no**: the documented routes are `settings.xml` proxies; system properties only through the HTTP transport's switch. Maven 3.9 uses the native transport by default (Resolver 1.9, Apache HttpClient) and "`aether.connector.http.useSystemProperties`: Apache HttpClient will use system properties as well to configure itself (typically used to set up HTTP Proxy via Java system properties)" (maven.apache.org/resolver/configuration.html; renamed `aether.transport.apache.useSystemProperties` in Resolver 2 / Maven 4) | the JVM proxy properties (below) **and the switch, both names**, in `MAVEN_OPTS`. **Chosen over a `settings.xml`** because a settings file needs a file the read-only `$HOME` does not have (a mount, or a path in the parts volume that changes the volume's pin) and one more thing the work body check must pin; system properties are two variables. The page itself calls system properties "not the recommended way"; whether the native transport then honours `https.proxyHost` is **UNVERIFIED** (the pages do not say; Resolver 1.9.27 in Maven 3.9.13 fixed proxy handling of this transport). Fallback if W7 shows it does not: `-Dmaven.resolver.transport=wagon` (3.9 accepts `native`, `wagon`, `auto`) |
| **Gradle** | **no**: "standard JVM system properties", or `systemProp.https.proxyHost` in `gradle.properties` (docs.gradle.org networking) | the JVM properties in `JAVA_TOOL_OPTIONS`, which every JVM the container starts reads, so the Gradle daemon too. Why not `GRADLE_OPTS`: it configures the client JVM only. Whether the daemon keeps the properties is **UNVERIFIED** (W7) |

The JVM properties: `https.proxyHost` (this workspace's proxy name, **composed**, never a fixed value), `https.proxyPort` (3128), and `http.nonProxyHosts=localhost|127.*|[::1]` (the loopback stays direct; the JVM uses this list for the https handler too). **No `http.proxyHost`**: the proxy is an HTTP CONNECT proxy (https only), so a plain-http repository would be refused by it anyway. They are set by `proxyEnv`, after the cache list, only for a workspace that has a proxy; **`pinnedWorkBody` expects the composed values exactly** (with a proxy: this workspace's name and port, nothing appended; without one: the names are absent), so another proxy host, another port, a wider non-proxy list or an extra JVM option in `JAVA_TOOL_OPTIONS` is `workspace_work_body`.

**The Claude run's environment rules** (`containerEnvRules`): every name of the list is `drop` for the Spec's environment, so a worker run's host value of the same name (`GOCACHE`, `GOMODCACHE`
exist there) is never passed, and the container's own value is what the run sees; nothing of the host's reaches the container. **The work body check** (`pinnedWorkBody`, A8): a container with the
cache mount carries exactly this list, every value as fixed, once; one with no cache mount carries none of the names; any other mix (a name moved into `/work`, half the list, a cache mounted
read-only, another source) is `workspace_work_body`. `MAVEN_OPTS` holds the one repository flag and nothing else.

## 4. A full cache

The cache limit is **half of the template's `disk_gib`** (the other half is the work tree, the profile and what the tools write elsewhere). A start whose cache has reached it is refused with the closed
word **`workspace_cache_full`**; the console sentence (as corrected by A12 section 4, R1895-B P3-2, and again by WS-CLEAN-2 when the button and the command exist): "The workspace's download cache is full. Stop the
workspace, then clear its downloads: the Clear downloads button on its page, or `cirak workspace cache clear <id>` as the service user (nothing else is removed; the next run downloads again)." Nothing is deleted by itself. The size is read by a bounded walk (it stops at the limit) when the file system can total a tree; one that cannot has no cache check and the file system's own limit still
applies (a tool then fails with its own "no space").

**A walk that met a directory it could not read** returns the sum so far with its error: a sum already over the limit is full, below it the tree is unmeasured and the start goes on (R1895-E P3-1). The size is apparent file sizes only (no inodes, hard links twice, sparse files full size).

**Clearing only the cache:** `Provider.ClearCache(ctx, id)` empties `cache/` of a **stopped** workspace and nothing else (not the directory itself, not `work/`, `claude/`, the profile, the records, the
container). It refuses (`workspace_busy`) a container that is not stopped, a cache that is a link or another owner's (`workspace_ownership`), a container that is not this workspace's, and it answers
`workspace_storage` when a removal fails (the cause never leaves). **What is left:** no console button or command line wires it yet (the console later, as the task says); until then it is the operator's
call from code only, and a person can delete the workspace instead. **What the Bridge can remove (R1895-E P2-1, UNVERIFIED: one uid on a worker host):** what the container's uid makes in `cache/` inherits the default list, and the Bridge's effective right is its entry AND the mask, which is the group bits of the mode the creator **asked for** (the umask is not applied; `WorkDefaultACL`). A tool that asks for 0666/0777 (Go's `MkdirAll`, `os.Create`; most tools) gives the Bridge rwx; one that extracts an archive with its own modes (0644/0755) or chmods to read-only (Go does that to its module cache by default: 0444/0555) gives r-x or nothing, and `os.RemoveAll` as the Bridge then fails (`workspace_storage`), as does the workspace's delete for the same files. `GOFLAGS=-modcacherw` (section 3) keeps Go's module cache at the modes it was made with, which is what lets the Bridge empty it; **other tools and archives are not covered**. The live check says which (W7 step 3). **HOME-CACHE-DQ-4 (the maintainer's, E's recommendation (a)):** if a tool leaves what the Bridge cannot remove, clear by a short exec inside the stopped-then-started container as the container's own uid (so `ClearCache` stops being a stopped-only call), after the live check shows the failure; options: `chmod -R u+w` from an exec first, or accept it and say "delete the workspace", or a `umask 0` of the wrapper's child (changes every file the container makes: not decided here).

**Not serialized:** `ClearCache` inspects, looks at the directory, then removes; a start between them runs tools while the cache is emptied (data loss only, no caller yet): take the workspace's lock when it is wired (R1895-E P3-3).

## 5. What this does not do

- **Clearing the cache may fail on tool-made read-only files (R1895-E P2-1, UNVERIFIED).** No fake can show it (one uid here); `ClearCache` and the walk fail closed (`workspace_storage`). Not widened: the Bridge's rights stay as A10 section 4 says; W7 step 6 checks it, HOME-CACHE-DQ-4 decides the cure. `ClearCache` must take the workspace's lock when the console wires it (no caller yet).
- **The work body check pins only its own names.** Other environment of the container (`GOPROXY`, `LD_PRELOAD`, `BASH_ENV`, anything the image has) is not looked at and cannot be exactly (the daemon merges the image's own with the create body's); it rests on the container's name and `cirak.*` labels and on only the Bridge's daemon user creating containers, as A8 already does (R1895-E P3-4).
- **The create body's `Env` replaces an image's own value of the same name** (an image's `MAVEN_OPTS` flags, **a `-Djavax.net.ssl.trustStore` or heap option in its `JAVA_TOOL_OPTIONS`: `proxyEnv` replaces the whole value, so a template's own trust store option goes with it, R1910 P3-9**, a Go image's `GOPATH`, `GOFLAGS`, `JAVA_TOOL_OPTIONS`), because the daemon merges by name: the template author's image loses that setting (R1895-E P3-5).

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
- **HOME-CACHE-DQ-4:** how to clear what the Bridge cannot remove (section 4); decided after the W7 check shows it.
- **HOME-CACHE-DQ-3:** `ClearCache` has no caller yet; which surface (console button, `cirak workspace cache clear <id>`) and who may press it is the maintainer's.
