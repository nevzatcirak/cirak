# ADR-038 Amendment A11: Java, Node, Python and Go in a workspace, and the version the repository names (D124, D84)

Date: 2026-12-25. Status: **PROPOSED** (task #1891, TOOLCHAIN-1, rc.22; numbered A11 and amended by task #1903 after review R1896-D and D125 on #117: A10 is HOME-CACHE, `ADR-038-A10-what-a-workspace-downloads.md`, PR #1895). Extends ADR-038 A1 section 3 (toolchain from the repository, presets) and D124 (packages are fetched when a workspace is first opened and
not again after a stop). It replaces nothing. Facts are marked **VERIFIED** (read or measured on 2026-12-25, the source said) or **UNVERIFIED** (from memory, or not tried). Questions for the maintainer are
**DESIGN-QUESTION**s at the end; nothing here changes a D-item.

This record has a short design part (sections 1 to 6) and the code that is not blocked by a question: the `polyglot` image variant (section 2) and the named egress sets (section 5). The installer of section 3 and
the library fetch of section 6 are **designed here and not built**: they wait on HOME-CACHE (ADR-038 A10, #1890, PR #1895) and on its environment variables. The seven questions of section 8 are **answered by D125** (the planner, under the delegation; the maintainer may change it).

## 1. What D124 already decided, and what is left

D124: what a repository needs is fetched when its workspace is first opened, and after the container goes down and up again neither the packages nor the libraries are fetched again. HOME-CACHE (#1890) gives each
workspace one more directory, `<state_dir>/<id>/cache`, writable, kept over stop, idle stop and Bridge restart, removed only with the workspace, never shared between workspaces, with the tools pointed at it by the
container environment. TOOLCHAIN (this task) is the other half: the standard image carries common long-term Java, Node, Python and Go, and a repository that names another version gets it at the first open into the
same directory. `devcontainer.json` build (T2 of A1) is the later step (section 7).

## 2. The image: a second pinned variant, `polyglot` (built here)

`deploy/cirak-worker/Containerfile.polyglot` is the Go-only image plus Temurin 21 and 25, Node 22 and 24 (npm and corepack come with Node), Maven 3.9.16 and Debian's `python3` (3.13 on trixie, with `venv` and `pip`).
The Go-only image stays untouched. Every download is a row of `deploy/cirak-worker/toolchains.tsv` (URL, hash the **vendor** publishes, both architectures) and `install-toolchains.sh` refuses to unpack a file whose hash
does not match; the build stops. Python is Debian's package (apt checks the signed repository). **No download happens when a workspace runs.**

Measured sizes (**VERIFIED**: downloaded from the vendors on this host, hash checked against the vendor-published value, unpacked, `du -sb`; bytes):

| Part | Download arm64 / amd64 | Unpacked arm64 / amd64 |
|---|---|---|
| Temurin 17.0.21.1 | 192 348 076 / 193 630 735 | 334 656 931 / 332 698 638 |
| Temurin 21.0.13.1 | 206 031 041 / 207 869 899 | 362 372 577 / 361 808 918 |
| Temurin 25.0.5.1 | 140 197 557 / 141 362 230 | 316 869 362 / 316 681 319 |
| Node 22.24.0 | 30 307 896 / 31 188 248 | 193 679 142 / 196 212 586 |
| Node 24.24.0 | 31 173 808 / 32 331 820 | 198 413 525 / 201 911 937 |
| Go 1.27.5 | 67 208 130 / 70 771 336 | 239 110 793 / 244 595 927 |
| Maven 3.9.16 | 9 278 065 | 10 869 833 |
| Python 3.13.5 (Debian) | **UNVERIFIED**: no trixie on this host | estimated 50 to 70 MB |

**The default set is Go, Java 21, Node 24, Maven and Python (D125)**: `TOOLCHAINS` defaults to `go temurin/21 node/24 maven/3.9.16`, Python is Debian's. Java 17 and 25 and Node 22 are added by naming them in
`TOOLCHAINS` (all pinned in the manifest, both architectures). The default four unpack to **810 766 728 bytes (773 MiB) on arm64 and 819 186 615 bytes (781 MiB) on amd64**: the sum of their rows above
(**VERIFIED**; the same kind of sum for the larger set I first built, 1 260 MiB, was confirmed by running the real installer on the real downloads). Go is already in the Go-only image, so the polyglot image adds
about 0.5 GiB of toolchains and Python (50 to 70 MB, **UNVERIFIED**) to it: about **1.7 GB** against about 1 GB, an **estimate** (the image was not built, there is no daemon). Each added JDK is about 0.33 GiB, Node 22 about
0.18 GiB. The host has about 18 GB free and **workspaces stop at 10 GiB free** (D125), so the polyglot image and its build cache are a modest part of what is above that line. `PATH` and `JAVA_HOME` name Java 21, Node 24,
Maven and Go; the tools stage of the build **stops with a line that says which one and what to do** when `TOOLCHAINS` lacks one of them or its program (`bin/java`, `bin/node`, `bin/npm`, `bin/corepack`, `bin/mvn`,
`bin/go`) is not there. What the installer unpacks is not owned by the vendor's uid and is not writable by group or others (`--no-same-owner`, `chmod -R go-w`: R1896-D P3-1), a redirect may not leave https
(`--proto-redir`: P3-2), and a manifest row must have exactly eight columns (an empty hash cell no longer shifts the others: P3-3).
Adoptium lists 8, 11, 17, 21 and 25 as long-term (**VERIFIED**, its API). The current Node long-term lines are 22 and 24; 26 became long-term on 2026-12-17 and is **not** pinned yet (**VERIFIED** date; the choice
is DQ-T3). Gradle is not in the image: a Gradle project carries its wrapper (section 4) and the wrapper downloads the version the project names, which needs the hosts of the `gradle` set.

## 3. Another version than the image's: a small installer of our own, not a version manager

At the first open, before the first prompt is answered, a step **inside the container** (never on the host) reads the version files of the checked-out repository and installs a toolchain the image lacks into
`<cache>/toolchains/<tool>/<version>` of the kept directory, then puts it first on the workspace's PATH. Chat and the console show `preparing` while it runs and a one-line reason when it fails (a closed word and
the name of the tool and the version; no output of the repository).

**Which files** (what the installer reads; the grammar is closed, a line it does not understand is ignored and noted, never executed): `.tool-versions` (`java`, `nodejs`, `python`, `golang` lines),
`.nvmrc`, `.node-version`, `package.json` (`engines.node`, `packageManager`, `devEngines.runtime`), `.java-version`, `.sdkmanrc` (`java=`), `pom.xml` (`maven.compiler.release`/`java.version`, only as a hint to
pick an installed JDK) and Gradle's `languageVersion`, `.python-version`, `go.mod` (`toolchain` line first, else the `go` line). Maven and Gradle projects usually carry a wrapper, which fetches its own build
tool: the installer does not read `mvnw` or `gradlew` properties.

**Comparison** (mise, https://mise.jdx.dev, was read on 2026-12-25; every line is a quote of its documentation, **VERIFIED as read, not as run**: mise was not installed here):

| | mise in the image | our own installer |
|---|---|---|
| License | MIT | ours |
| Size | binary 208 to 241 MB per platform (GitHub release assets v2026.12.18, glibc 241 MB amd64, 209 MB arm64) | a few MB (**UNVERIFIED**: not written) |
| Reads the repository's files | `.tool-versions`, `.nvmrc`, `.node-version`, `.python-version`, `.java-version`, `go.mod` only for the tools enabled by `idiomatic_version_file_enable_tools` (default none); not `engines.node`; not `pom.xml`/Gradle | the closed list above |
| What a hostile file can make it run | `mise install/exec` trust the loaded config implicitly outside CI and, in CI, "treat every config as trusted"; `[env]`, `[hooks]` (pre/post install), template `exec()`, tasks and plugins (asdf scripts, vfox Lua) are code | nothing: no hook, no plugin, no env, no template, no task; a version string is matched against a closed pattern and used only as a path part and in a URL |
| Off-switches | `--no-config`, `MISE_NO_HOOKS`, `MISE_NO_ENV`, `MISE_SAFE`, `disable_backends`, `paranoid`; no single allowlist that forbids every non-core backend was found | not needed |
| Verification | node: SHASUMS plus GPG; go: the `.sha256` next to the file; java: the checksum of mise's **own catalog** (`mise-java.jdx.dev`); python-build-standalone: GitHub attestation | the vendor's own published hash, read from the vendor's own endpoint (below), compared before unpacking |
| Hosts | nodejs.org, dl.google.com, github.com, `mise-java.jdx.dev`, `mise-versions.jdx.dev`, `mise.jdx.dev`, the GitHub API; no single list | the vendor hosts of the sets of section 5 only |

**Recommendation: a small installer of our own** (a Go program in the apps volume, for example `cirak-ws-tool`, like the other Cirak parts, never in the image), for four reasons. (1) A repository file is hostile
input (A1 3.7) and mise's model is to run what the config says; turning every such switch off is a list that must be kept right on every mise release, while an installer that has no such feature cannot be
talked into it. (2) mise's Java checksums come from a catalog mise itself hosts, one more party in the chain; the vendor's hash is the better root. (3) mise is 200 MB or more, about the size of a JDK, in
the parts volume of every operator. (4) Its host list is longer and not closed. The cost is our own code: five tools (Java, Node, Python, Go, Maven wrapper hints) and their version grammar; a sixth tool is a new
row and a review. mise stays an option if the maintainer wants many languages (DQ-T1).

**Vendor endpoints and checks** (each **VERIFIED** reachable on 2026-12-25 with `curl -I`; the hash is read from the vendor, not from the archive's own site of download):

- Java: `api.adoptium.net/v3/assets/...` gives the package link and its `checksum` (sha256); the file is on `github.com/adoptium/...` and is served from `release-assets.githubusercontent.com` (redirect **VERIFIED**).
- Node: `nodejs.org/dist/v<version>/SHASUMS256.txt` and the archive on the same host. The signature of that file (`SHASUMS256.txt.sig`, release key) can be checked too: **UNVERIFIED** here, DQ-T4.
- Go: `go.dev/dl/?mode=json` gives the sha256 of each file; the file redirects to `dl.google.com` (**VERIFIED**).
- Python: a Python other than Debian's comes from python-build-standalone (`github.com/astral-sh/python-build-standalone` releases, `SHA256SUMS` next to the files; the redirect goes to the GitHub
  hosts **VERIFIED**): the hash file and the archive are served by the same project, so a compromise of that project is not caught (stated).
- Maven and Gradle: left to the wrapper (the project's own file, with its own `distributionSha256Sum` if the repository sets it: **UNVERIFIED** whether it is set, and the wrapper is code of the repository that
  runs at build, see section 6).

A mismatch, a version no endpoint lists, a repository that asks for more than one toolchain version of a kind, or a download over the size bound (**UNVERIFIED** value, proposed 600 MB) stops that tool only, and
the step reports it.

## 4. Where the installer runs, and what it may see

Inside the workspace container, as the numeric user, under the workspace's own egress (section 5), with the kept directory as the only place it writes (HOME-CACHE, D124). It does not touch the host, systemd,
Docker or the Bridge. It runs **before the first prompt is answered** because the first prompt may want to build; a long install shows `preparing` and the prompt waits (a bound, DQ-T5). It sees the repository
files and no secret (the installer holds no token of its own; what the Claude process itself holds, and whether a command of a `work` run can read it, is A8's and A9's open question, not settled here: R1896-D P3-5). A hostile `.tool-versions` can name any version string and nothing else: the string is validated
(`^[0-9A-Za-z._+-]{1,40}$` and a known-tool word), looked up in the vendor's list, and only a version the vendor lists is downloaded. The `untrusted` template turns the whole step off (A1 3.7).

## 5. Egress: named sets (built here)

A format 2 template may carry `"egress_sets": ["node", "maven"]`. The sets are a **closed registry in code** (`internal/workspace/egresssets.go`), exact host names only, added after the template's own `egress` list
(a host already listed is not repeated), the whole list still bounded by 64 hosts; an unknown, repeated, null or non-list value is a load error and format 1 does not know the key. A repository, a workspace and
Chat cannot add a set; only the operator's templates file can (as `egress` today). Because the proxy takes exact names, a set is a list of the hosts its tools were seen to use, **VERIFIED by curl -IL on
2026-12-25** (redirect chains), except where stated:

| Set | Hosts |
|---|---|
| `go` | proxy.golang.org, sum.golang.org |
| `go-versions` | go.dev, dl.google.com |
| `node` | registry.npmjs.org, registry.yarnpkg.com (added by task #2753; see below) |
| `node-versions` | nodejs.org |
| `maven` | repo.maven.apache.org, repo1.maven.org |
| `gradle` | services.gradle.org, plugins.gradle.org, github.com, release-assets.githubusercontent.com (the distribution redirects to GitHub release assets) |
| `java-versions` | api.adoptium.net, github.com, release-assets.githubusercontent.com, archive.apache.org |
| `python` | pypi.org, files.pythonhosted.org |
| `python-versions` | github.com, release-assets.githubusercontent.com |

`github.com` and `release-assets.githubusercontent.com` are shared by several sets and open the whole of GitHub's release downloads to the workspace, which is wide: the sets that need them say so in their
name or this table, and the default egress already contains `github.com`. A narrower host for release assets was not found (**UNVERIFIED**: the signed URL's host is the one above). Both
`go` and `go-versions` are separate so that a workspace that never changes the version of a language does not open its version hosts. A
repository that names a private registry needs the operator's own `egress` entry (A1 3.5).

**Package managers (task #2753, D219 (5)), VERIFIED on 2026-12-30.** Measured with Node 24 and its corepack 0.36 through the real egress proxy, every other route closed
(`internal/workspace/docker/pkgmanagers_net_test.go`, which CI runs):

- corepack does not read `HTTPS_PROXY`: it went straight out, and the workspace has no such route (the live failure of 30 December). `NODE_USE_ENV_PROXY=1` makes Node's own fetch use
  the proxy (Node 22.21+ and 24.5+). A workspace with a proxy now has it.
- corepack fetches Yarn 1 from `registry.yarnpkg.com` and Yarn 2+ from `repo.yarnpkg.com`. `COREPACK_NPM_REGISTRY=https://registry.npmjs.org` moves both to the npm registry, so
  `repo.yarnpkg.com` is not needed. Every workspace now has it.
- Yarn 1 and Yarn 4 fetch packages from `registry.yarnpkg.com`, their default. A Yarn 1 lock file names that host in every address, and Yarn 1 never rewrites it to the npm registry.
  So `node` gains that one host. `YARN_REGISTRY` is not set, so a lock file that Yarn writes keeps the addresses it always had.
  The maintainer's answer (D244 (6)): `registry.yarnpkg.com` is a yes for the egress proxy, beside the npm registry.
- pnpm and npm need `registry.npmjs.org` only.

## 6. Libraries: who fetches, and when

Decision by reasons, **the agent on the first build, not Cirak at first open**, with the kept directory in both cases:

1. `npm ci` and `mvn dependency:go-offline` run **install scripts and plugins of the repository and of every dependency**: they are code. Run by Cirak before the first prompt, that code would run with no
   person having asked for a build, in a step whose only visible sign is `preparing`; run by the agent, it is an act in a session (with the rights of A8) that appears in the transcript.
2. A repository has several ways to build (`npm ci` or `pnpm`, the Maven profile, the Gradle task); a fixed first-open command fetches the wrong thing or too much. The agent knows what the task needs.
3. The kept directory means the second open is quick either way: HOME-CACHE points `npm_config_cache`, `MAVEN_OPTS=-Dmaven.repo.local`/`~/.m2`, `GRADLE_USER_HOME`, `GOMODCACHE`, `GOCACHE`, `PIP_CACHE_DIR` into
   it (the variables are Worker C's list; the names here are **UNVERIFIED** until #1890 lands).
4. The cost: the first build is slower and needs the sets of section 5, and a repository that expects an installed `node_modules` when it is opened finds none. If the maintainer prefers a Cirak-run
   fetch for a template, the safe form is `npm ci --ignore-scripts` and `mvn -o dependency:go-offline` with plugins resolved but not executed (**UNVERIFIED** that go-offline runs none), in the container,
   under the same step as section 4 (DQ-T2).

## 7. How this leads to `devcontainer.json` (T2)

The image of section 2 is the `polyglot` preset of A1 3.4, so a template with `toolchain: {source: preset, preset: polyglot}` and the image's digest in `image` is complete. The first-open installer is the step
that serves detection when the repository names a version; T2 (a repository's own image, built on the rootless daemon outside the workspace) replaces both for a repository that ships a `devcontainer.json`,
and its result is an image a template pins by digest like any other. The version files of section 3 remain the fallback when no devcontainer exists. Nothing here depends on T2, and T2 does not need the
installer to exist.

## 8. Design questions

All seven are **answered by D125** (on #117, the planner under the delegation; the maintainer may change any of them); the question is kept above its answer.

- **DQ-T1 (answered (D125): an installer of our own, not mise).** Own installer or mise in the image for the first-open step? The own installer covers Java, Node, Python, Go; a sixth language costs a row and a
  review. The mise choice costs about 200 MB per operator and a switch list kept current.
- **DQ-T2 (answered (D125): the agent fetches the libraries at its first build; Cirak runs no repository script by itself; they stay in the kept cache).** Libraries: the agent on the first build, or Cirak at first
  open with scripts off (`npm ci --ignore-scripts`, offline Maven resolve) per template?
- **DQ-T3 (answered (D125): Go, Java 21, Node 24, Maven, Python; Java 17 and 25 and Node 22 by naming them in `TOOLCHAINS`; Node 26 in the manifest when its long-term line has had some releases).** Which versions are
  in the default image? Each Java is about 0.35 GB.
- **DQ-T4 (answered (D125): the hash over TLS is enough now, as for the others; a signature check may come later).** Is a verification of the signature of Node's `SHASUMS256.txt` (a pinned release key) wanted?
- **DQ-T5 (answered (D125): 10 minutes, 600 MB).** How long may `preparing` hold the first prompt, and what is the size bound of one toolchain download?
- **DQ-T6 (answered (D125): accepted in the named sets, because the operator chooses a set by name and `github.com` is in the normal template already).** `github.com` and
  `release-assets.githubusercontent.com` in the sets of `gradle`, `java-versions` and `python-versions` are wide hosts. (Review R1896-D suggested a separate `github-releases` set so that naming `gradle` does not
  widen to GitHub by accident; D125 did not take it, so the sets stay as built.)
- **DQ-T7 (answered (D125): Debian's `python3`).** Is Debian's `python3` (3.13) the right default, or a pinned python-build-standalone like the others?

## 9. What is built, and what is not

**Built by task #1891 (PR #1896):** the pinned image recipe, its manifest and installer script (tested with local archives), the named egress sets and this record.

**Built by task #1920 (TOOLCHAIN-2, slice 1: the detection and the installer in `cirak-ws-run`):** `internal/workspace/toolinstall` and the command `cirak-ws-run prepare-tools <absolute repo dir>`.
- **Detection** (`Detect`) reads the files of section 3 through an `os.Root` of the seeded repository: a regular file of at most 64 KiB, no link followed, no directory read, nothing executed. Per file a closed
  grammar (a single dotted number after the prefixes `v`, `^`, `~`, `>=`, `=`, a vendor word before or after a Java number, `1.8` is Java 8); anything else (an `lts/*` alias, `20 || 22`, a range, a
  pre-release, a shell word) is a `Note` and not used. When two files disagree about one tool the first file in the fixed order wins and the other one is noted. Maven's `pom.xml` properties and Gradle's
  `JavaLanguageVersion.of(N)` give a Java **major**; a Java update number is not honoured (the vendor's newest of that major is installed, the image's Java of that major satisfies it, **a kept install of that major is the same install**, and each start says so in a `Note`, "the update number is not honoured"; R1939-B P2-2). Whether to honour an exact update is DQ-2, still the maintainer's. **Found while fixing, not changed:** Python has the same shape (python-build-standalone lists only the newest patch of each minor, so `.python-version 3.12.1` is answered `unknown_version` when the image lacks 3.12): it is a question for the same decision as DQ-2.
- **What the image has** is looked up, never run: Java and Node by major (`/opt/toolchains/temurin/<major>/bin/java`, `/opt/toolchains/node/<major>/bin/node`; a newer update of the same major is the same line), Go by
  "at least" against `/opt/toolchains/go/VERSION` (a `go 1.25` line is a minimum, `GOTOOLCHAIN=local`), Python by major.minor against `usr/lib/python3.*`. What an earlier start installed is found in
  `<CIRAK_TOOLS_DIR>/<tool>/<version>` by its marker file `.cirak-ok`, which is written last. **A start that finds everything present makes no request** (a test counts them).
- **The fetch** goes only to the vendor endpoints of section 3, through the egress proxy the environment names (`HTTPS_PROXY`), https only (a redirect to http is refused too; five hops at most) **and only to the hosts of that tool's own list** (`ProductionHosts`, the same hosts the egress sets name): a vendor's JSON or a redirect that names another host is refused as `host_not_allowed` before a request is made (task #1949, R1939-B P3-3), so the egress proxy is a second bound, not the first: Adoptium's
  `assets/latest` (its sha256), nodejs.org `index.json` and `SHASUMS256.txt`, go.dev's JSON (its sha256), python-build-standalone's `releases/latest` redirect and `SHA256SUMS` (the tag must be eight digits).
  Each answer shape was read off the live vendor on 2026-12-25 (**VERIFIED**; the Adoptium one is the array `[{release_name, binary:{package:{checksum, link}}}]`). A download is at most **600 MB** and
  the whole preparation at most **10 minutes** (D125), written to `<tools>/.dl`, hashed while it is written, and kept only if the sha256 is the vendor's.
- **The unpack** (`unpackTarGz`) goes through an `os.Root` of a fresh directory: no absolute or `..` name, no control byte, no link that leaves the tree (**links are made last and then every one is checked as a whole**: each target is resolved component by component through the links that exist, so a chain such as `a -> ..` then `e -> a/..` is refused in either order, while node's `bin/npm -> ../lib/...` and a link to a link inside the tree are kept: R1939-B P2-1) (a hard link is only to a file already unpacked inside),
  no device or fifo, at most 200 000 entries and 3 GiB; the setuid, setgid and sticky bits are dropped and group and others never get write permission; the result is renamed into place only after the marker
  is written, and a directory with no marker (a crash) is replaced. A lock file (`flock`) makes two starts at once fetch an archive once, and **once the lock is held what a crash left in `.dl` and `.tmp` is removed** (R1939-B P3-7).
- **What it says:** the result is one JSON line (`present`, `installed`, `problems`, `notes`; every list an array) and the exit code is 0 whatever was found, because the workspace opens anyway. A problem has a
  closed `reason` (`no_network`, `unknown_version`, `bad_hash`, `too_big`, `timeout`, `bad_archive`, `not_https`, `host_not_allowed`, `no_tools_dir`, `failed`) and one sentence, for example `Node 22.99.0 (named by .nvmrc) was not
  installed: its vendor lists no such version; check the version file.` For `no_network` the sentence names the egress set to add (`node-versions`, `go-versions`, `java-versions`, `python-versions`); a test
  checks that every host the installer uses is inside the set of its tool.
- **#1911 (R1896-D2):** the installer script also clears the setuid and setgid and sticky bits (P3-A; tested with a `tar` that keeps them as root's does), and the check loop of the Containerfile's tools stage is
  **run** by a test against a fake tree, with the `ENV PATH` directories compared with the ones it names (P3-B).

**Built by task #2050 (TOOLCHAIN-3, slice 2 (a) to (c)):**
- **(a) The Bridge runs it.** `workspaceEnsurer.workDir` (cmd/cirak/workspaceensure.go) calls the Docker provider's `PrepareTools` right after **a call that started the container** and before that call returns, so before the first prompt of the session it opens is answered; a call on a workspace that is already running does not run it again, a restart does. `PrepareTools` is an exec of the workspace's own container (its user, its egress proxy and its kept cache; the exec body has no environment of its own, no stdin, working directory `/work`): `cirak-ws-run prepare-tools /work`. It reads the wrapper's one line as untrusted text: a tool outside {java, node, python, go}, a reason outside the closed set or a version that does not match the installer's own pattern is dropped, at most 8 problems are kept, the wrapper's own sentence (`say`) is never used and stderr is never read; output over 64 KiB, a second line, a non-zero exit or a line that is not the shape is `failed`. **A wrapper without the command refuses it with exit 125, which is read as `no_command`: the workspace opens as before** (this probes the command instead of bumping the wrapper's number, so the PT5 pins of A5 do not move). A project that asks for nothing the image lacks costs this one exec and makes no request. The `untrusted` template does not run it (A1 3.7). It never fails the open.
- **Several agents (#2023):** one preparation per workspace at a time (a lock in the provider; a second caller waits, bounded by its own context, and then asks again, which finds everything present and makes no request). The installer's own `flock` stays as the second guard across processes.
- **(b) The state `preparing` and the sentence.** While the exec runs `Provider.Preparing(id)` is true; the workspace view (`workspace.View.Preparing`, filled by `wslife` from the provider) makes the console say **Preparing** ("The workspace is installing the toolchains its repository asks for. The first prompt waits for it.") for a running workspace, and only for one. In Chat the `create_session` call does not return until the step ends (that is the wait), and its `workspace` object carries `tool_problems`: one sentence per toolchain that could not be installed, for example `Node 22.99.0 was not installed: the vendor lists no such version.`, built in the Bridge from closed words (`docker.ToolsSentence`) and checked again against a closed shape in `internal/mcp` (at most 8). The bound is the installer's own ten minutes plus the exec's minute (D125).
- **(c) What a later run sees, and what changes in the pinned work body and environment (D119).** The Bridge's exec body of a Claude run is **unchanged** (the pinned work body, the environment allowlist `containerEnvRules` and the container's own environment are not touched; `PATH` is still dropped from the Bridge's side). What changes is inside the container, in `cirak-ws-run run`: before the child starts, `toolinstall.ToolEnv` reads the same version files of `/work` that Detect reads and, for each toolchain the repository asks for that the image does not have and an earlier start installed (found by the marker `.cirak-ok`, a real `bin` directory, no link), puts `<tools>/<tool>/<version>/bin` first on the child's `PATH` and sets `JAVA_HOME` to the kept Java. **So the environment of a run gains at most these two values, only for a project that asked for such a toolchain;** with nothing kept the environment is exactly what it was; the Claude token rule is untouched. No new variable name is introduced (`PATH` and `JAVA_HOME` are already in the container's environment).
- **After the merge with SHARE-1 (task #2060, FIX-2057): layout 2.** With layout 2 (ADR-022 A2) a project's repositories are `/work/<agent>` and `/work` holds none, so the installer is asked about **the agent's own directory**: `Provider.PrepareTools(ctx, id, dir)` takes `/work` (layout 1, and a root that is not a project's) or `/work/<name>` (one component of `[A-Za-z0-9][A-Za-z0-9._-]{0,63}`; any other shape is refused before an exec). The ensurer asks **after the agent is chosen**, when this call started the container **or made a new agent** (a second agent in a running workspace may ask for another version; an existing agent in a running workspace asks nothing, a restart asks again). In `cirak-ws-run run`, `toolRepoOf` takes the repository of a run from its directory: the nearest directory at or above it, never above `/work`, that has a `.git` entry, else `/work`; so a run in `/work/a2/pkg` reads `/work/a2`'s version files and a layout 1 workspace reads `/work`'s as before. Two agents of one workspace with different versions each get their own toolchain first on `PATH` and their own `JAVA_HOME` (the installs are side by side in the one kept directory). A real-Docker case (`TestRealDockerTheInstallerReadsTheVersionFileOfTheAgentsOwnDirectory`, CI only) has the clone name Node 99.99.99 for the first agent and 98.98.98 for the second and checks that each answer's `tool_problems` names its own agent's version. **The vendor is not stood in for there**: the wrapper takes the vendors' own addresses (no environment override, on purpose: a repository or the container's environment must not redirect a download), so the case proves the directory, not an install.
- **Not built:** (d) the library fetch; (e) `devcontainer.json`; (f) the image on a daemon. **The real-Docker run with a stand-in vendor is not built:** the provider refuses any daemon that is not rootless, a CI runner's Docker is not, and a worker may not touch a daemon; what runs instead is the real wrapper code inside the fake daemon (an empty project: an empty report and no request), the installer against a fake vendor on a loopback port (slice 1) and the environment of `run` against a real child process.

## 10. Tests

`internal/workspace/egresssets_test.go` (the registry: exact hosts, bound, copy; the template key: expansion, order, no repeats, refusals, format 1; the installer's hosts inside the sets), `internal/workspace/polyglot_image_test.go`
(the manifest, the Containerfile, the installer script and the check loop run against archives and a tree made in the test), `internal/workspace/toolinstall/*_test.go` (detection by file; hostile files, links and sizes; hostile
archives; a fake vendor world on a loopback port: install, second start with no request, a wrong hash, a false size, a timeout, an unreachable vendor, an unknown version, https only, two starts at once, the newest of a line,
a crash leftover, a bad tag) and `internal/workspace/wsrun/tools_test.go` (`prepare-tools`: one JSON line, exit 0, a refused command line). Slice 2: `toolinstall/env_test.go` (`ToolEnv`), `wsrun/toolenv_linux_test.go` (the child's PATH and JAVA_HOME), `docker/tools_test.go` (the exec, the closed reading, one at a time, `preparing`), `cmd/cirak/workspacetools_test.go` (after a start, before the open returns, once per open, off for untrusted), `internal/mcp` (the shape of the sentences), `wslife/preparing_test.go` and `dashboard` (the Preparing state).
