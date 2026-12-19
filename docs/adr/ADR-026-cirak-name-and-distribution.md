# ADR-026: product name "Cirak", distribution channels and release pipeline

Date: 2026-11-21. Status: **ACCEPTED (2026-11-21, maintainer decision D29, recorded in issue #117)**. Maintainer decisions **D25** (distribution) and **D26** (rename) were
taken on 2026-11-21 and are recorded by the Planning Desk; this ADR designs how to carry them out, and is
accepted under D19 when it merges after the mandatory review (B) passes; the maintainer answered every open question of §10 with its recommendation (**D29**, 2026-11-21, issue #117), so §10 records decisions. Written for planner task #461 by
Worker C. **Docs only: nothing here renames, builds or publishes anything.** Every statement about the current
code was measured at `main` `e2ac772` (2026-11-21); every statement about an upstream tool is marked
**verified (docs read 2026-11-21)** or **UNVERIFIED**.

**What the maintainer already decided (not re-opened here).**
- **D25, distribution, all four channels:** (1) GitHub Releases plus `install.sh`; (2) a Homebrew tap
  (`brew install nevzatcirak/tap/cirak`); (3) an npm wrapper (`npx cirak`, `npm i -g cirak`) that only downloads
  and verifies the platform Go binary (Node is never a backend); (4) `.deb` and `.rpm` packages shipping a
  systemd unit. The backend stays one Go binary.
- **D26, a full rename to Cirak:** repository `nevzatcirak/cirak` (the GitHub rename is a maintainer action,
  done last), Go module path, binary `cirak`, MCP server name, docs, dashboard title; environment prefix
  `CIRAK_*`; the legacy `BRIDGE_*` names stay accepted for one minor release with a single startup warning per
  variable; if both forms are set with different values the binary refuses to start; equal values are accepted.

> **Amendment (D33, recorded in issue #117):** the npm package is scoped **`@nevzatcirak/cirak`**, superseding D29 Q8 "unscoped `cirak`" (§4.3 and §10 Q8); the platform packages stay under the user scope. No other text of this ADR changed.

**What this ADR does not touch.** ADR-010 to ADR-025, the MCP tool contract, the security invariants of
`AGENTS.md`, and the roles: the Coding Agent never tags, publishes or releases (§3.2 makes every publication a
maintainer step).

## 1. Evidence base

### 1.1 Measured in the repository (`main` `e2ac772`)

| Fact | Value |
|---|---|
| Module path | `github.com/nevzatcirak/harness-bridge` (`go.mod`, `go 1.25.0`; CI and the H5 build use `go1.27.2`) |
| Occurrences of the module path | 281 in 137 Go files, plus 172 occurrences on 146 lines in non-Go files (docs, workflows, scripts and JSON; method: `git grep -I -o` for the occurrences and `git grep -I -n` for the lines over `':!*.go'` at `e2ac772` and at `cdaf5bd`, this ADR excluded, since it is not on main) (all of `internal/` is non-importable by third parties: only the `cmd/*` binaries are installable) |
| `cmd/` | `bridge` (the daemon and its `admin` subcommand), `hb-claude-acceptance`, `mcpsmoke`, `privatecheck`, `smoke` |
| Environment variables read by the daemon | **31** `BRIDGE_*` names (table in §2.2) plus `OPENCODE_URL`, `OPENCODE_SERVER_USERNAME`, `OPENCODE_SERVER_PASSWORD` (and `_FILE`), and the systemd-provided `CREDENTIALS_DIRECTORY`; the dev tools read `H1_*`/`H2_*` |
| How the daemon reads them | 34 literal reads go through an injected `env func(string) string`; `cmd/bridge/main.go` also calls `os.Getenv` directly (lines 40, 51 and 59: `BRIDGE_ALLOWED_ROOTS`, `BRIDGE_ALLOWED_SESSIONS`, `BRIDGE_WRITER_LOCK_DIR`) and passes `os.Getenv` itself as the injected function in places; two exported constants carry names into error messages (`lifecycle.EnvConfig`, `dashboard.EnvRedactExtra`); the dev tool `cmd/mcpsmoke` reads `BRIDGE_TOKEN`. A **single choke point is feasible** |
| Hard-coded paths | **none** in the daemon: `/etc/harness-bridge/...` appears only as a flag default of `cmd/privatecheck` and in the confinement test fixture; every runtime path is an operator-set variable |
| Product-name strings in code | MCP server `Implementation.Name` `"harness-bridge"` (`internal/mcp/server.go:321`, `Version: "0.2.0"` hard-coded), probe clients `harness-bridge-local-client` and `harness-bridge-private-probe` (`internal/mcpclient`), `WWW-Authenticate` realm `harness-bridge` (`internal/mcp/server.go:294`, `internal/security/remote.go:120`), dashboard title `Harness Bridge dashboard` (4 strings in `internal/dashboard`) |
| Names that are contract, not branding | tool names and fields (including `created_by_bridge`), the native session metadata labels `hb_origin` / `hb_key` (`internal/mcp/create.go:403`; the value `bridge`), AUDIT-01 `event=` names and attributes, error codes |
| Version stamping | a binary built with `-buildvcs=true` carries the module version (`mod github.com/nevzatcirak/harness-bridge v0.0.0-20261121034852-e2ac772bf94c` in the H5 build, H5 evidence #454/#455), so a tagged build needs no `-X` flag |
| Licence | Apache-2.0 (`LICENSE`) |

### 1.2 Cross-compilation probe (`CGO_ENABLED=0 go build -trimpath ./cmd/bridge`, go1.27.2)

| Target | Result |
|---|---|
| linux/amd64, linux/arm64 | builds |
| darwin/amd64, darwin/arm64 | builds, **but** the Linux-only features fail closed: the dashboard unix socket (`internal/dashboard/listen_other.go`), the admin socket (`internal/admin/socket_other.go`, needs `SO_PEERCRED`), the Claude Code runner (`runner/spawn_other.go`) and every lifecycle metadata read (`internal/lifecycle/readfile_other.go`, so `create_session` is refused) |
| windows/amd64 | **does not compile**: `syscall.Flock` and `syscall.LOCK_EX` are undefined in `internal/overlay/overlay.go:182` (the writer lock) |
| freebsd/amd64 | builds (not a target) |

No test was run on darwin: macOS runtime behaviour is **UNVERIFIED** (CI has only `ubuntu-24.04`).

### 1.3 Names (public read-only requests, 2026-11-21)

`registry.npmjs.org/cirak` and `registry.npmjs.org/@nevzatcirak%2fcirak`: **404** (not taken);
`formulae.brew.sh/api/formula/cirak.json`: 404 (no `cirak` formula in homebrew-core); GitHub
`nevzatcirak/cirak` and `nevzatcirak/homebrew-tap`: **404** (do not exist; the rename target is free);
`pkg.go.dev` has no page for the new path. Whether npm's similarity check would refuse `cirak`, whether the
npm account owns the scope `nevzatcirak`, and any trademark or name clash for "Cirak" are **UNVERIFIED**.

### 1.4 Upstream facts used (docs read by a read-only fetch on 2026-11-21; the sources are public pages)

| Claim | Status |
|---|---|
| GoReleaser `builds`: `flags` accepts `-trimpath`; `env` takes `CGO_ENABLED=0`; the **default** ldflags are `-s -w -X main.version=... -X main.commit=... -X main.date=... -X main.builtBy=goreleaser`; `mod_timestamp: "{{ .CommitTimestamp }}"` is the documented reproducibility setting | verified |
| Whether a user-set `ldflags` list **replaces** that default (never mentions `-buildid=`), whether `-buildvcs=true` may be passed in `flags`, whether a dirty tree stops GoReleaser, and how `dist/` interacts with Go's `vcs.modified` stamp | **UNVERIFIED**; §3.1 makes each a gate |
| GoReleaser `checksum` default `sha256`, `{{ .ProjectName }}_{{ .Version }}_checksums.txt`; `sboms` default tool Syft (`spdx-json`); `signs` with cosign keyless (`sign-blob --bundle=${signature} ... --yes`, `artifacts: checksum`); `id-token: write` for cosign OIDC; the action is `goreleaser/goreleaser-action` (`args: release --clean`, `contents: write`) | verified |
| GoReleaser `brews` (Homebrew **formula**) is **deprecated since v2.10 in favour of `homebrew_casks`**; a cross-repo push needs a separate token with content write on the tap, the default action token cannot do it | verified |
| `nfpms`: `formats` include `deb` and `rpm`; `contents` entries with `type: config` / `config\|noreplace` (rpm: `%config(noreplace)`); `scripts:` `preinstall`/`postinstall`/`preremove`/`postremove` as file paths | verified |
| How a systemd unit and a system user are shipped through nfpm | **UNVERIFIED** in the pages read (a unit is an ordinary `contents` file and a user is created by the `preinstall` script: design in §4.4, proven in S4) |
| `release.draft` ("all GitHub releases start as drafts while artifacts are uploaded"); `changelog` `use: git` with `groups` (RE2 `regexp` on the first line) and `filters` | verified (the documented bug example regexp does not match `fix:`: our groups name `fix` explicitly) |
| GitHub artifact attestations: `actions/attest` (v4; `actions/attest-build-provenance` is now "simply a wrapper"), permissions `id-token: write`, `contents: read`, `attestations: write`; consumer check `gh attestation verify <file> -R <owner>/<repo>`; available for public repositories on all plans | verified |
| cosign keyless: `cosign sign-blob <file> --bundle <b>.sigstore.json --yes` needs `id-token: write`; `cosign verify-blob <file> --bundle ... --certificate-identity=... --certificate-oidc-issuer=https://token.actions.githubusercontent.com`; `sigstore/cosign-installer` | verified |
| npm `publish --provenance`: npm >= 9.5.0, a GitHub-hosted runner, `permissions: id-token: write`, a public repository, `--access public` on first publish. **Trusted publishing (OIDC)** removes the long-lived token (npm CLI >= 11.5.1, Node >= 22.14; the trusted publisher is configured per package on npmjs.com; provenance is then automatic) | verified; whether a package that does not exist yet can have a trusted publisher configured is **UNVERIFIED** |
| esbuild pattern: the main package "depends on a separate optional package for each platform-specific binary"; with `--no-optional` the install script downloads the binary; with `--ignore-scripts --no-optional` "cannot work at all" | verified (the `os`/`cpu` package.json fields are standard npm but were not on the page read: UNVERIFIED by fetch) |
| Homebrew third-party tap: the repository should be named `homebrew-<name>` (a recommendation), `brew install user/repo/formula`; non-official taps need explicit trust | verified |

## 2. The rename

### 2.1 Every surface, and what happens to it

| Surface | Now | After | Notes |
|---|---|---|---|
| GitHub repository | `nevzatcirak/harness-bridge` | `nevzatcirak/cirak` | maintainer action, **last** (§2.4) |
| Go module path | `github.com/nevzatcirak/harness-bridge` | `github.com/nevzatcirak/cirak` | mechanical; 137 Go files |
| Daemon package | `cmd/bridge` | `cmd/cirak` | the structural tests of `main.go` move with it |
| Binary | `harness-bridge-<tag>` (host-installed names) | `cirak` | the live host keeps its installed binary until it adopts a release |
| Dev and acceptance tools | `cmd/smoke`, `mcpsmoke`, `privatecheck`, `hb-claude-acceptance` | **names kept** (only their imports change) | not product surfaces; the runbooks name them |
| Host artifacts | `hb-claude-wrapper`, user `hbclaude`, `/opt/harness-bridge-test` | **kept** | operator-owned; renaming is host work with no benefit |
| Environment prefix | `BRIDGE_*` (31 names) | `CIRAK_*` | table in §2.2; `OPENCODE_*` and `CREDENTIALS_DIRECTORY` are **not** renamed (upstream and systemd names) |
| MCP server name | `harness-bridge` | `cirak` | also `Version`, today the literal `"0.2.0"`: derive it from the build info (§5) |
| Probe client names | `harness-bridge-local-client`, `...-private-probe` | `cirak-local-client`, `cirak-private-probe` | internal tools |
| `WWW-Authenticate` realm | `harness-bridge` | `cirak` | check with a live connector at the first adoption (Q4, decided D29) |
| Dashboard title | `Harness Bridge dashboard` (4 strings) | `Cirak dashboard` | tests that assert the title change with it |
| Docs | "Harness Bridge" and `harness-bridge` throughout | "Cirak" / `cirak` | historical evidence files and accepted ADR texts keep their wording (dated records); live runbooks and the README are updated. `HARNESS_BRIDGE_SPEC.md` keeps its file name in S1 (`AGENTS.md` names it as the source of truth): renaming it is Q11, decided D29: unchanged for now |
| systemd units | host unit `harness-bridge-private.service` | the **package** unit is `cirak.service`; the host unit is untouched | no collision |
| Dev-tool env and defaults | `cmd/mcpsmoke` reads `BRIDGE_TOKEN` (`cmd/mcpsmoke/main.go:111`); `cmd/privatecheck` defaults `/etc/harness-bridge/tls/ca.crt` and `/opt/harness-bridge-test/workspace` (`cmd/privatecheck/main.go:29,31`) | proposed: `CIRAK_TOKEN` with a legacy fallback; the defaults kept | outside the daemon's `cirakEnv` shim; Q18, decided D29 |
| Paths | `/etc/harness-bridge`, `/var/lib/harness-bridge`, `/run/harness-bridge-*` | the **packages** use `/etc/cirak`, `/var/lib/cirak`, `/run/cirak*` | **decision: the binary reads no fixed path (measured), so there is nothing to keep reading**: a host that keeps its old paths needs no change; no dual-path logic is added |

**What stays unchanged, on purpose** (a journal grep, a client or a stored record keeps working):
tool names and their input/output fields (including `created_by_bridge`); the native metadata labels `hb_origin`
(value `bridge`) and `hb_key`, which are persisted in existing native sessions and read back as provenance;
AUDIT-01 `event=` names and attribute names; error codes and reasons; the text of existing log lines apart from
the product name; the agent/planner protocol markers `<!-- harness-bridge-agent -->` and
`<!-- harness-bridge-planner -->` (they are the trust protocol of `AGENTS.md`, changed only by a separate
maintainer decision); ADR and decision identifiers; the git history.

### 2.2 The environment table (generated from the code)

The new name is `CIRAK_` plus the suffix; the `_FILE` form follows (`CIRAK_TOKEN_FILE`). The third column is a
file that reads the name (the first one, there may be more).

| Legacy | New | Read in |
|---|---|---|
| `BRIDGE_ADMIN_SOCKET` | `CIRAK_ADMIN_SOCKET` | `cmd/bridge/admin.go` |
| `BRIDGE_ALLOWED_ROOTS` | `CIRAK_ALLOWED_ROOTS` | `cmd/bridge/claude.go`, `main.go` |
| `BRIDGE_ALLOWED_SESSIONS` | `CIRAK_ALLOWED_SESSIONS` | `cmd/bridge/claude.go`, `main.go` |
| `BRIDGE_CLAUDE_COMMAND` | `CIRAK_CLAUDE_COMMAND` | `cmd/bridge/claude.go` |
| `BRIDGE_CLAUDE_HISTORY_DIR` | `CIRAK_CLAUDE_HISTORY_DIR` | `cmd/bridge/claude.go` |
| `BRIDGE_CLAUDE_HOME` | `CIRAK_CLAUDE_HOME` | `cmd/bridge/claude.go` |
| `BRIDGE_CLAUDE_LANG` | `CIRAK_CLAUDE_LANG` | `cmd/bridge/claude.go` |
| `BRIDGE_CLAUDE_MAX_BUDGET_USD` | `CIRAK_CLAUDE_MAX_BUDGET_USD` | `cmd/bridge/claude.go` |
| `BRIDGE_CLAUDE_MAX_TURNS` | `CIRAK_CLAUDE_MAX_TURNS` | `cmd/bridge/claude.go` |
| `BRIDGE_CLAUDE_MODEL` | `CIRAK_CLAUDE_MODEL` | `cmd/bridge/claude.go` |
| `BRIDGE_CLAUDE_RUN_MAX` | `CIRAK_CLAUDE_RUN_MAX` | `cmd/bridge/claude.go` |
| `BRIDGE_CLAUDE_SESSIONS` | `CIRAK_CLAUDE_SESSIONS` | `cmd/bridge/claude.go` |
| `BRIDGE_CLAUDE_VERSIONS` | `CIRAK_CLAUDE_VERSIONS` | `cmd/bridge/claude.go` |
| `BRIDGE_DASHBOARD_ADDR` | `CIRAK_DASHBOARD_ADDR` | `cmd/bridge/dashboard.go` |
| `BRIDGE_DASHBOARD_REDACT_EXTRA` | `CIRAK_DASHBOARD_REDACT_EXTRA` | `internal/dashboard/redact.go` |
| `BRIDGE_DASHBOARD_SOCKET` | `CIRAK_DASHBOARD_SOCKET` | `cmd/bridge/dashboard.go` |
| `BRIDGE_LIFECYCLE_CONFIG` | `CIRAK_LIFECYCLE_CONFIG` | `cmd/bridge/lifecycle.go` |
| `BRIDGE_LISTEN` | `CIRAK_LISTEN` | `cmd/bridge/ingress.go` |
| `BRIDGE_OVERLAY_DIR` | `CIRAK_OVERLAY_DIR` | `cmd/bridge/lifecycle.go` |
| `BRIDGE_PERMISSION_INCARNATION` | `CIRAK_PERMISSION_INCARNATION` | `cmd/bridge/main.go` |
| `BRIDGE_PERMISSION_RELAY` | `CIRAK_PERMISSION_RELAY` | `cmd/bridge/main.go` |
| `BRIDGE_PRINCIPAL` | `CIRAK_PRINCIPAL` | `cmd/bridge/ingress.go` |
| `BRIDGE_PUBLIC_ORIGIN` | `CIRAK_PUBLIC_ORIGIN` | `cmd/bridge/ingress.go` |
| `BRIDGE_READ_ONLY` | `CIRAK_READ_ONLY` | `cmd/bridge/ingress.go` |
| `BRIDGE_TLS_CERT` | `CIRAK_TLS_CERT` | `cmd/bridge/ingress.go` |
| `BRIDGE_TLS_KEY` | `CIRAK_TLS_KEY` | `cmd/bridge/ingress.go` |
| `BRIDGE_TOKEN` | `CIRAK_TOKEN` | `cmd/bridge/startup.go`, `main.go` |
| `BRIDGE_TOKEN_EXPIRES` | `CIRAK_TOKEN_EXPIRES` | `cmd/bridge/ingress.go` |
| `BRIDGE_TOKEN_FILE` | `CIRAK_TOKEN_FILE` | `cmd/bridge/startup.go` (via `readSecret`) |
| `BRIDGE_TOKEN_MAX_LIFETIME` | `CIRAK_TOKEN_MAX_LIFETIME` | `cmd/bridge/ingress.go` |
| `BRIDGE_WRITER_LOCK_DIR` | `CIRAK_WRITER_LOCK_DIR` | `cmd/bridge/claude.go`, `main.go` |

Names that appear in docs or test scripts but are not read by the daemon (`BRIDGE_CLAUDE_HISTORY_MAX_AGE`, not
wired; `BRIDGE_PERMISSION_POLICY`, named in ADR-024 prose only: no Go code reads or refuses it, so the daemon ignores it and it is not one of the 31; `BRIDGE_BINARY`, `BRIDGE_CA_FILE`, `BRIDGE_UNIT`,
`BRIDGE_SPEC`, test and operator scripts) are renamed in the documents and scripts only; the daemon does not
learn them.

### 2.3 The compatibility rule (the one place where the rename can weaken a security setting)

A single function, `cirakEnv(os.Getenv)`, is the only reader of the process environment; every existing
`env func(string) string` receives it, and the four direct `os.Getenv` calls go through it. For a canonical name
`CIRAK_X` with legacy twin `BRIDGE_X` (and the `_FILE` forms, which follow):

| `CIRAK_X` | `BRIDGE_X` | Result |
|---|---|---|
| unset or empty | unset or empty | empty (unset), no message |
| set | unset or empty | the new value, no message |
| unset or empty | set | the legacy value, **one warning for this variable** |
| set | set, **equal** | the value, one warning (the legacy twin is redundant) |
| set | set, **different** | **the binary refuses to start**, naming the two variable names, never a value, before any listener, lock or native call |

- **Empty counts as unset on both sides.** This keeps the idiom the H5 runbook relies on (an empty
  `Environment=BRIDGE_TOKEN=` neutralises an inherited value, #450) working: it neutralises the legacy twin.
  The converse is the rule's weak spot: an empty `CIRAK_X` does **not** neutralise a non-empty `BRIDGE_X`
  (Q3, decided D29).
- **The scan covers every known name up front**, not only the names a given configuration reads, so a conflict
  in the dashboard variables is found even when the dashboard is off.
- **The existing exclusions run on the merged view**: `CIRAK_TOKEN_FILE` together with `BRIDGE_TOKEN` is still the
  "mutually exclusive" refusal of `readSecret`; the empty-as-unset rule (`cmd/bridge/secret.go:15-23`) is unchanged.
- **The warning** is one line per variable and per process start, naming the legacy and the new name and the
  release in which the legacy name stops working, never a value:
  `legacy environment variable BRIDGE_X is deprecated; set CIRAK_X instead (not accepted from v0.2.0)`. From v0.2.0 a legacy
  name is no longer accepted: it is refused at startup in v0.2.x and ignored from v0.3.0 (Q1, decided D29).
- **The window, and why it ends closed, not open.** v0.1.x (the first public release, which already contains
  the rename) accepts both with the warning, which is the "one minor release" of D26. **Addition decided
  (Q1, D29):** v0.2.x **refuses to start** if any known legacy name is set (`BRIDGE_X is no longer
  supported; use CIRAK_X`), and v0.3.0 ignores them. Silently ignoring a legacy name at the end of the window
  would turn `BRIDGE_READ_ONLY=1`, `BRIDGE_ALLOWED_ROOTS` or `BRIDGE_TOKEN_MAX_LIFETIME` into no-ops on an
  upgraded host, so the daemon would start as a writer, with no ACL root, or with a longer lifetime than the
  operator wrote. Refusing for one more minor makes the mistake a startup error.

### 2.4 Order of operations

1. **S1, the code rename PR** (module path, `cmd/cirak`, names of §2.1, the environment shim of §2.3, docs). It
   lands while the repository is still called `harness-bridge`: CI and local builds do not depend on the
   hosting name. Until the GitHub rename, `go install github.com/nevzatcirak/cirak/...` cannot work (the
   repository does not exist yet: measured, 404); nobody installs this way (the project is a binary; `internal/`
   is not importable).
2. **S2, release tooling** (§3), still on the old repository name, with the workflow guarded so that it cannot
   publish before the rename and the secrets exist.
3. **The maintainer renames the repository** (Settings, rename). GitHub redirects the old web and git URLs and
   keeps issues, pull requests, branch protection and the required check name `Go checks` (standard GitHub
   behaviour: **UNVERIFIED here**, no rename was attempted; the maintainer verifies after the rename). Then the
   instruction texts that name `github.com/nevzatcirak/harness-bridge` (the planner and worker prompts, this
   repository's docs) are updated.
4. **The first tag `v0.1.0`**, by the maintainer, on the renamed repository, after the checklist of §5.2.
5. **S3 (tap, npm) and S4 (packages)** publish only after the maintainer publishes the release (§3.2).

**`go get` and the old module path.** After the rename the old path resolves to the new repository, whose
`go.mod` declares the new path, so the go command reports a path mismatch for `harness-bridge` import paths.
That is acceptable because there are no importers: the code lives under `internal/` and the only installable
artifacts are the `cmd/*` binaries (this is the reason the rename can be done in one step; no `replace`, no
dual module path). The Go module proxy caches by path and may lag a rename: **UNVERIFIED**.

### 2.5 Deprecation notice and the migration note for the live H5 host

- The startup warning of §2.3; a README banner and the release notes of v0.1.0 ("Harness Bridge is now Cirak");
  `docs/deploy/*` show both names for the window.
- **The live H5 host must keep working without edits.** It runs a build of a `main` commit with `BRIDGE_*`
  variables in `zzzz-h5.conf` and an `EnvironmentFile`. Nothing changes until the operator chooses to adopt a
  release: (1) install the release binary next to the old one (`/usr/local/libexec/cirak-<version>`); (2) point
  `ExecStart` at it and leave every `BRIDGE_*` line as it is; the journal then shows one warning per variable and
  nothing else changes; (3) migrate at leisure, variable by variable: set `CIRAK_X` to the same value and remove
  `BRIDGE_X` (different values refuse the start, so a half-edited drop-in is caught); (4) the `harness-bridge-
  private.service` unit name, the `/etc/harness-bridge` and `/var/lib/harness-bridge` paths stay valid for ever
  (the binary has no fixed path); (5) the rollback is the previous `ExecStart`. The one connector-visible change
  is the MCP server name and realm (Q4, decided D29): the operator checks the connector once at the first
  adoption.

## 3. The release pipeline

### 3.1 Build: GoReleaser in GitHub Actions on a `v*` tag

- **Trigger and permissions.** `on: push: tags: ['v*']`; default permissions `contents: read`; the release job
  adds `contents: write`, `id-token: write` and `attestations: write`. All actions are pinned to commit SHAs with
  a comment, as `.github/workflows/ci.yml` does; the toolchain is `GOTOOLCHAIN: local` with the exact `go1.27.2`
  (recorded in the release notes: the same source with another toolchain gives another binary).
- **Targets.** `linux/amd64`, `linux/arm64` (both verified to build), `darwin/amd64`, `darwin/arm64` (build; Linux
  features fail closed, §1.2; runtime **UNVERIFIED**). **Windows: not in v0.1.0**: it does not compile
  (`syscall.Flock` in `internal/overlay`) and the safety rules (single-writer lock, owner and mode checks,
  `SO_PEERCRED`, `os.OpenRoot` confinement) have no verified Windows equivalent, so a port needs its own ADR
  (Q5, decided D29).
- **The recipe is the H4/H5 one**: `CGO_ENABLED=0`, `flags: [-trimpath, -buildvcs=true]`, `ldflags:
  [-buildid=]`, archive timestamps `mod_timestamp: "{{ .CommitTimestamp }}"`. Because GoReleaser's default
  ldflags (`-s -w -X main.version=...`) change the bytes and its docs do not say whether a user list replaces
  them, **the first gate of S2 is an equality test**: the `linux/arm64` binary inside the GoReleaser archive must
  be byte-identical to `go build -trimpath -buildvcs=true -ldflags=-buildid=` of the same commit with the same
  toolchain; the gate fails the release otherwise.
- **A clean tree, as in H5 (finding F-H5-5).** `vcs.modified=true` appeared whenever `out/` or the Go cache were
  untracked inside the clone. GoReleaser writes `./dist` into the clone; the repository adds `dist/` to
  `.gitignore` and the workflow runs a step, **for every artifact**, `go version -m <binary> | grep
  vcs.modified=false` (a failure stops the release). That the dirty-tree check and `dist/` behave this way in
  GoReleaser is **UNVERIFIED** and is exactly what the gate measures.
- **Checksums, SBOM, signatures, provenance** (next section).
- **A snapshot build on every pull request** (`goreleaser build --snapshot --single-target`, no publish) so that
  a broken release configuration is caught before a tag.

### 3.2 Publication is a maintainer gate, in two steps

AGENTS.md: the Coding Agent never tags, publishes or releases. The pipeline keeps that:

1. The maintainer pushes `v*`. The workflow builds, checks and creates a **draft** GitHub release
   (`release.draft: true`; verified documented option). Nothing is announced.
2. A second job rebuilds **independently** (the plain recipe, on a different runner image, no GoReleaser) and
   compares the sha256 of every binary with the archives (the H5 reproducibility check, automated); a mismatch
   leaves the release a draft and fails the workflow.
3. The maintainer reviews the draft (checksums, the verification block, the reproducibility result) and
   **publishes it by hand** (a **final** tag; an **rc** tag is published automatically, **D85 item 1**: see "As built (task #1308)" at the end of this record). The channel jobs (tap, npm, packages) trigger on `release: published`, run in a
   protected GitHub environment `release` whose required reviewer is the maintainer, and hold the secrets of §6.
   A repository ruleset restricts who may push `v*` tags.

### 3.3 Signing and provenance: comparison and recommendation

| | cosign keyless (`sign-blob --bundle`) | GitHub artifact attestations (`actions/attest`) |
|---|---|---|
| What it proves | a Sigstore certificate bound to the workflow identity signed these bytes | a provenance statement: repository, workflow, commit and the artifact digests, signed |
| Verifier needs | `cosign` (a single static binary) | the GitHub CLI `gh` (`gh attestation verify <file> -R nevzatcirak/cirak`) |
| Works offline / in `install.sh` | yes, with the bundle next to the checksums | needs `gh` and network access to GitHub |
| Cost, secrets | none beyond `id-token: write` | none beyond `attestations: write`; public repositories on all plans (verified) |
| Weak point | an operator must pin the expected identity (workflow path and ref) | tied to GitHub as the verifier |

**Recommendation: both, because they answer different questions and cost no secret.** cosign signs the
`checksums.txt` (one bundle; `install.sh` and the npm and tap jobs verify the archives through it); the
attestation records provenance for every archive and the checksum file (consumers with `gh` verify provenance).
Neither is a substitute for the reproducibility job of §3.2, which is the check that does not trust the
builder. The release notes carry a **Verification** block with the three commands (sha256, `cosign
verify-blob` with the certificate identity of the release workflow, `gh attestation verify`). An SBOM per archive
is produced by GoReleaser's default Syft `sboms` (`spdx-json`).

## 4. The four channels

### 4.1 `install.sh`

- **Where it lives.** A **release asset** (`install.sh`, listed in `checksums.txt`, covered by the attestation)
  and a copy in the repository; the documented command is
  `curl -fsSL https://github.com/nevzatcirak/cirak/releases/latest/download/install.sh | sh`, so the script is
  the one that was released, not whatever `main` holds. The page that offers `curl | sh` also shows the
  download-inspect-run form.
- **Behaviour.** POSIX `sh`, `set -eu`, no `eval`, no bashisms. Detects `uname -s`/`uname -m` (`linux`/`darwin`,
  `x86_64`/`aarch64`/`arm64`) and **refuses anything else** with a message that names the supported platforms.
  Downloads only from `https://github.com/nevzatcirak/cirak/releases/...` (HTTPS only: `curl --proto '=https'
  --tlsv1.2`), the archive, `checksums.txt` and, when present, its cosign bundle. **Verifies sha256 always**
  (`sha256sum` or `shasum -a 256`; none available is an error); **verifies the cosign bundle when `cosign` is on
  the PATH** and treats a failure as an error (`CIRAK_VERIFY=require` makes a missing `cosign` an error too). Nothing
  is executed before verification.
- **Where it installs.** `$HOME/.local/bin` by default (no `sudo`); `--system` installs to `/usr/local/bin` and
  runs `sudo` only for that copy and only when the user asked. It never pipes to a root shell by itself.
- **Idempotent.** The installed version is read with `cirak version`; the same version is a no-op (exit 0), another
  version replaces the binary through a temporary file and an atomic `mv`; `--version vX.Y.Z` pins, `--dry-run`
  prints the plan. It never edits shell profiles, units, drop-ins or configuration, and does not start a service.
- **Offline and air-gapped.** `--from-dir <dir>` installs from a directory holding the archive, `checksums.txt`
  and optionally the bundle (verified the same way); `CIRAK_DOWNLOAD_BASE` points at an internal mirror of the
  release layout. The script makes no request in that mode.

### 4.2 Homebrew tap

- Repository `nevzatcirak/homebrew-tap` (public; the `homebrew-` prefix is the recommended form, verified), so
  `brew install nevzatcirak/tap/cirak` works after an automatic tap.
- **Formula, not cask.** The binary is a command-line tool for Linux and macOS: a Homebrew **formula** serves
  both (Linuxbrew included), while a cask is a macOS artifact with signing and quarantine expectations. GoReleaser's
  `brews:` (formula) is **deprecated since v2.10** in favour of `homebrew_casks` (verified): the options are to use
  `brews:` while it works, or to generate the formula from a template in our own workflow (a few lines: the url,
  the sha256 from `checksums.txt`, `bin.install "cirak"`, `test do assert_match version.to_s, shell_output(
  "#{bin}/cirak version")`). **Recommendation: our own small template step**, because it removes the dependency on
  a deprecated option and the formula is easy to test; Q7, decided D29.
- **Token.** The default `GITHUB_TOKEN` cannot push to another repository (verified); the job needs a
  fine-grained token limited to the tap repository (contents: read and write), stored as `HOMEBREW_TAP_TOKEN`
  in the `release` environment (§6).

### 4.3 npm wrapper

- **Rule from D25.** The package only locates, downloads or contains, and verifies a platform Go binary and then
  `exec`s it. Node is a launcher, never a backend: `child_process.spawn` with `stdio: 'inherit'`, the exit code
  and the SIGINT/SIGTERM forwarded unchanged (the daemon handles them: `cmd/bridge/main.go` shutdown).
- **Layouts compared.**
  - **A. Per-platform packages in `optionalDependencies`** (the esbuild pattern, verified): `cirak` depends on
    `cirak-linux-x64`, `cirak-linux-arm64`, `cirak-darwin-x64`, `cirak-darwin-arm64`, each with `os`/`cpu`
    fields and the binary inside. No install script, no network at install time beyond npm itself, works with
    `--ignore-scripts` and with a mirrored registry; npm's integrity hashes and the package provenance cover the
    bytes; the release job checks that the binary inside each platform package has the sha256 of the release
    archive. Drawbacks: five packages to publish and keep in lock step; `--no-optional` leaves no binary.
  - **B. One package with a postinstall download** pinned by an embedded sha256 per platform: one package, but an
    install script (blocked by `--ignore-scripts`, which esbuild documents as a fatal combination with
    `--no-optional`), a runtime download from GitHub, and a hash table that must be regenerated per release.
  - **Recommendation: A**, with a launcher that, when no platform package is present, prints the exact
    `install.sh` command and exits non-zero (it never downloads silently).
- **Names.** `cirak` was **not taken** on 2026-11-21 (404); npm's similarity check and the account's ownership of
  the scope are **UNVERIFIED**. Fallback: the scoped `@nevzatcirak/cirak` (a scope matching the user name, per the
  npm scope page). Platform packages are scoped under the user scope (`@nevzatcirak/cirak-linux-x64`, ...) to avoid
  creating an npm organisation (Q8, decided D29).
- **Provenance and the token.** `npm publish --provenance --access public` from the protected job (npm >= 9.5.0,
  `id-token: write`, a public repository, a matching `repository` field: verified). **Trusted publishing** (OIDC,
  npm CLI >= 11.5.1, Node >= 22.14) would remove `NPM_TOKEN` entirely, but it is configured per package on
  npmjs.com and whether it can be set before the first publish is **UNVERIFIED**: the plan is a granular
  publish-only `NPM_TOKEN` for the first publish, then trusted publishing and deletion of the token. **A newly
  created trusted-publisher configuration must complete its first successful publish within 2 days, or it expires
  and can no longer be used or edited** (npm documentation, "Trusted publisher configuration expiry", read
  2026-11-21; whether a publisher can be configured before the package exists is not stated there). So the
  publisher is configured **immediately before the release that will use it**, never in advance, and the release
  procedure checks that the publish is made within the 2 days (otherwise delete and recreate the configuration).

### 4.4 `.deb` and `.rpm` (nfpm through GoReleaser)

- **Contents.** `/usr/bin/cirak`; the unit `/usr/lib/systemd/system/cirak.service`; the example environment file
  `/etc/cirak/cirak.env.example` as `config|noreplace`; `/usr/share/doc/cirak/` (the `LICENSE`, README and the
  deploy runbooks). A system user and group `cirak` (no login, no home), created idempotently by the `preinstall`
  script.
- **The unit (proposal).** A sketch to be proven in S4, not a copy of the live host's unit (which this repository
  does not contain):

  ```ini
  [Unit]
  Description=Cirak (MCP bridge for coding-agent sessions)
  After=network-online.target

  [Service]
  User=cirak
  Group=cirak
  EnvironmentFile=-/etc/cirak/cirak.env
  LoadCredential=token:/etc/cirak/token
  Environment=CIRAK_TOKEN_FILE=%d/token
  RuntimeDirectory=cirak-admin cirak-dashboard
  RuntimeDirectoryMode=0700
  StateDirectory=cirak cirak/overlay cirak/writer-locks
  StateDirectoryMode=0700
  ExecStart=/usr/bin/cirak
  ProtectSystem=strict
  ProtectHome=true
  PrivateTmp=true
  NoNewPrivileges=true
  Restart=no
  ```

  **`Restart=no` is deliberate (ADR-010 step 4, accepted: "retain `Restart=no`"; the live validation unit also has
  `Restart=no`, `docs/deploy/SYSTEMD_LOCAL_VALIDATION.md:58`).** A crash restart would start a new writer lifetime
  without the ADR-010 fence: the process-local idempotency records and the guard state are gone, and a replay or
  a new key could be accepted while an earlier submission is unresolved. Any automatic restart policy is an
  ADR-010 amendment and a separate maintainer decision, not part of this packaging ADR. (An earlier draft of this
  sketch had `Restart=on-failure`; review #479 P1-1 showed that it contradicted ADR-010 and this section's own
  "no automatic restart" rule.)

  Parts **proven live** in the H5 sitting (and recorded in `H5_EVIDENCE_2026-11-21.md`): a token delivered through
  `LoadCredential` (`mcp-token`), `RuntimeDirectory=` for the admin and dashboard sockets, `StateDirectory=` with
  mode `0700` for the overlay (finding F-H5-3: a hand-made directory failed under `ProtectSystem`). The other
  hardening keys and the `%d` expansion in `Environment=` (documented in `docs/deploy/CREDENTIAL_FILES.md`) are
  **proposed**: the value of `ProtectSystem` on the live host is not recorded in the repository, so S4 proves the
  whole unit on a disposable container or VM, never on a live host.
- **No automatic restart, no automatic start.** The package neither enables nor starts the service (it cannot run
  without a token and an ACL), and **an upgrade never restarts it**: a restart drops the idempotency records and
  needs the ADR-010 fence (an idle session, no pending permission). `postinstall` runs `systemctl daemon-reload`
  and prints the next steps and "restart when idle"; the unit change takes effect at the operator's restart.
- **The maintainer scripts are guarded on the upgrade argument.** nfpm maps `scripts.preremove` to the deb
  `prerm` and the rpm `%preun`, and both are also run on an upgrade (Debian policy 6.5: `old-prerm upgrade
  <new-version>`; rpm `%preun` gets `$1` = 1 on an upgrade and 0 on a removal). The script therefore stops the
  service **only** for a removal: deb `$1` is `remove` (never `upgrade`, `failed-upgrade` or `deconfigure`), rpm
  `$1 -eq 0`; for a deb `$1 = upgrade` and an rpm `$1 -ge 1` it does nothing. `postinstall` and `postremove` never
  start, stop or restart the unit either (only `daemon-reload`). An unguarded stop on an upgrade would drop the
  idempotency records exactly as a restart does (ADR-010).
- **Remove and purge.** `remove` stops the service (the binary is going away) and keeps configuration, state
  (`overlay.json`, the writer locks) and the user; `purge` removes only `/etc/cirak`. State directories are never
  deleted by a package (no permanent delete, as everywhere in the product). Upgrade replaces the binary and the
  unit file and leaves `config|noreplace` files alone.
- **What the unit sketch does not wire (stated, not forgotten).** The unit creates `RuntimeDirectory=` and
  `StateDirectory=` but sets none of `CIRAK_ADMIN_SOCKET` (for example `/run/cirak-admin/admin.sock`),
  `CIRAK_DASHBOARD_SOCKET` (`/run/cirak-dashboard/dash.sock`), `CIRAK_OVERLAY_DIR` (`/var/lib/cirak/overlay`),
  `CIRAK_WRITER_LOCK_DIR` (`/var/lib/cirak/writer-locks`) or `CIRAK_LIFECYCLE_CONFIG`; without them the daemon opens
  no admin or dashboard socket and the directories stay unused (the H5 drop-in sets the legacy twins of the first
  two, `docs/deploy/H5_RUNBOOK.md`). These are **operator configuration**, shipped as commented examples in
  `/etc/cirak/cirak.env.example`, and are config-file items for ADR-027 (PROPOSED; this ADR cross-references it
  and decides nothing there). With `ProtectHome=true` and a `cirak` user without a home, enabling the Claude Code
  adapter needs `CIRAK_CLAUDE_HOME` under a state directory (for example `/var/lib/cirak/claude`, which would be
  added to `StateDirectory=`); the adapter is off by default.
- **Compatibility.** No `Provides`/`Conflicts` with anything: the live host uses other unit and path names (§2.1).
  The admin command is `sudo -u cirak cirak admin release-guard ...`.

## 5. Versioning, changelog, support

### 5.1 Versioning
Semantic versioning with `0.y.z` semantics: **the contract is the API**: tool names and schemas, environment
names, audit event and attribute names, and the config file formats; a breaking change of any of them is a minor
bump before 1.0 and is listed in the changelog. The first public tag is **`v0.1.0`**. The version shown by
`cirak version`, the MCP `Implementation.Version` and the SBOM all come from the module version stamped by
`-buildvcs=true` (already visible in the H5 binary), not from a literal (S1 replaces the hard-coded `"0.2.0"`).

### 5.2 Changelog and release notes
GoReleaser `changelog` with `use: git`, groups by conventional-commit type (`feat`, `fix`, `docs`, `chore`,
`perf`, with an explicit `fix` group because the documented example regexp does not match it), `filters` removing
`^test:` and merge commits. Each release carries: the toolchain version, the verification block of §3.3, the
deprecation notice of §2.5, and the **tested-with** line (OpenCode 1.19.4, the version pinned by ADR-017; Claude
Code 2.1.325 where R6 applies).

**Tag gate for v0.1.0 (the maintainer's checklist, `AGENTS.md`: "a feature is not released until its required real
acceptance evidence exists").** S1 to S4 merged; the H5 evidence present (2026-11-21); the Claude Code adapter
stays **off by default and documented experimental** (the R6 live acceptance is COMPLETE as of 2026-11-21, items 4 and 6 PASS in run 5, per task #485; its evidence PR #471 is open and not yet on main at `cdaf5bd`, and the H5 evidence file still says "run 5 pending"; the adapter stays off by default, experimental and enable-able: Q16, decided D29); the
reproducibility job green on a rehearsal tag in a fork or a pre-release; the secrets and repositories of §6
created; the repository renamed.

### 5.3 Support statement
A single-maintainer project: **no SLA**. Supported: the latest minor of the latest release, on linux/amd64 and
linux/arm64 with the tested-with OpenCode version; darwin builds are **experimental, core features only**
(§1.2); Windows is not supported. Security reports follow the repository's `SECURITY` instructions if any (none
exists today: Q15, decided D29). No telemetry is added.

## 6. What the maintainer must create (nothing is published before)

| Item | Purpose | Scope and notes |
|---|---|---|
| Repository rename `nevzatcirak/harness-bridge` to `nevzatcirak/cirak` | D26 | last step of §2.4, before the first tag |
| Repository `nevzatcirak/homebrew-tap` | the tap | public, with a README; the formula is committed by the release job |
| Secret `HOMEBREW_TAP_TOKEN` | tap push | fine-grained token, **only** the tap repository, contents read/write; stored in the environment `release` |
| Secret `NPM_TOKEN` | first npm publish | granular, publish-only, limited to the new packages; delete after trusted publishing works; stored in `release` |
| npm account / scope `nevzatcirak` | scoped names | the account must own the scope (UNVERIFIED) |
| GitHub environment `release` | the human gate | required reviewer = the maintainer; the channel jobs run in it |
| Ruleset for `v*` tags | who may release | only the maintainer pushes `v*` |
| Repository setting | Actions permissions | the release workflow requests `id-token`, `attestations` and `contents: write` itself; no organisation-wide change |

cosign keyless and the attestations need **no secret** (the OIDC token of the run). No package-signing key (GPG) is
planned for `.deb`/`.rpm` in v0.1.0 (the checksum, cosign bundle and attestation cover the files; a repository
signing key is a later ADR if an apt/yum repository is ever hosted: Q14, decided D29).

## 7. Slices (one PR each; order S1, S2, then the maintainer's rename, then S3 and S4)

| Slice | Scope | Depends on |
|---|---|---|
| **S1** | module path, `cmd/cirak`, names of §2.1, the `cirakEnv` shim with the rule of §2.3, `cirak version`, build-info version for the MCP name, docs and README | this ADR accepted |
| **S2** | GoReleaser config, the release and snapshot workflows, the byte-equality and `vcs.modified` gates, checksums, SBOM, cosign and attestation, the independent reproducibility job, `install.sh` and its tests, `.gitignore` `dist/` | S1 |
| *(maintainer)* | repository rename, secrets, environment, tag ruleset | S2 merged |
| **S3** | tap formula job, npm wrapper (layout A) and its release job | the rename, a published release |
| **S4** | nfpm packages, the unit, the scripts, container install tests | S2 (can run before S3) |

**As built (S3, 2026-11-29).** `.github/workflows/channels.yml` runs on `release: published` only (no manual trigger)
and holds the two channel jobs, both in the `release` environment: `tap` renders `packaging/homebrew/cirak.rb.tmpl`
with `scripts/render-formula.sh` (our own template, D29 Q7) and commits `Formula/cirak.rb` to `nevzatcirak/homebrew-tap`
with `HOMEBREW_TAP_TOKEN`, then a `smoke` job runs `brew install` on Linux and macOS; `npm` assembles the layout A
packages with `scripts/build-npm.js` (`@nevzatcirak/cirak` plus the four platform packages, D33) and publishes them with
`npm publish --provenance --access public` and `NPM_TOKEN`, the launcher last. Both jobs first verify the Sigstore
signature of `checksums.txt` against this repository's release workflow at the tag; the npm builder re-checks every
archive against `checksums.txt`, and the launcher checks the packaged binary against `binaries.json`. No package has an
install script. The runbook is `docs/deploy/CHANNELS_RUNBOOK.md`. Still **UNVERIFIED** until a real release: the tap
commit, `brew install` on both runners, `ruby -c`/`brew style` of a rendered formula, the npm publish with provenance
and the ownership of the npm scope.

## 8. Test plan (RED first; no live service, no host, no publication)

**S1.**
- The environment table of §2.3 as a table test: neither / new only / legacy only (one warning) / equal (one
  warning) / different (refusal naming both names and no value) / empty on either side, for **all 31 names** and
  for the `_FILE` forms; the warning appears once per variable and never contains a value; the conflict scan runs
  before any listener is opened (the existing `startup_order` tests extended); `CIRAK_TOKEN_FILE` with
  `BRIDGE_TOKEN` is still refused; the H5 idiom (`BRIDGE_TOKEN=` empty) still neutralises.
- A contract test: the tool list and every input/output schema are **byte-identical** before and after the
  rename (the rename must not touch the contract); AUDIT-01 lines identical except the product name.
- The messages that name a variable (the two exported constants and every `... must be ...` error) show the new name, and the tests that assert them are updated with the rename.
- A grep test: no remaining `nevzatcirak/harness-bridge` in Go files and workflows; `go build ./...`, `go vet`,
  the full `go test ./...` and `-race` pass; the structural pins of `cmd/bridge/main.go` (lifecycle and shutdown)
  are renamed with the package and still reject their mutants.
- Mutations: a missing name in the table; the conflict compared case-insensitively or after trimming; the legacy
  value winning silently; the warning printing the value; the empty value treated as set; the scan skipped when the
  feature is off; a legacy name accepted after the end of the window.

**S2.**
- `goreleaser check` and a snapshot build on every pull request; the byte-equality gate (GoReleaser binary against
  the plain recipe); `go version -m` shows `vcs.modified=false` and the expected revision for every artifact
  (a mutation with an untracked file inside the tree must fail the gate); the checksum file covers every archive;
  the independent rebuild job fails on a one-byte difference.
- `install.sh`: `shellcheck`; the tests use `--from-dir` with a local fixture layout (no network), and one test
  proves that a `CIRAK_DOWNLOAD_BASE` that is not `https://` is refused; they cover: a bad checksum is refused, a tampered archive is refused, an unsupported OS or
  architecture is refused, a missing `sha256sum` and `shasum` is an error, an idempotent second run is a no-op,
  `--dry-run` writes nothing, `--system` is the only path that uses `sudo`, the script never writes outside the
  target and a temporary directory.

**S3.** The formula installs and `cirak version` runs on a macOS and a Linux runner (UNVERIFIED until the
runners exist); the npm layout: `npm pack` of every package, an install into a temporary prefix from the packed
tarballs, the launcher forwards the exit code and signals, a missing platform package prints the `install.sh`
command, the sha256 of each packaged binary equals the release checksum.

**S4.** `nfpm` builds both formats; in a Debian and a Fedora container: install creates the user and the files
with the expected modes, `systemd-analyze verify` accepts the unit, an upgrade does not restart a service and
keeps `config|noreplace` files, remove keeps state and the user, purge removes only `/etc/cirak`. **Restart and upgrade
 safety (reviews #479 P1-1, P2-1):** (a) the shipped unit has `Restart=no` (`systemctl show -p Restart cirak` and a
 grep of the packaged unit file), and a service that exits non-zero is **not** started again (`NRestarts=0`, state
 `failed`); (b) with the service started by the test (a stub binary that holds a long-running state), a package
 **upgrade** leaves the unit **active** with the **same main PID** and `NRestarts=0`; this assertion, not the absence
 of a restart, is the upgrade-safety test; (c) a **removal** stops it. Mutations that must turn the suite RED:
 the unit with `Restart=on-failure`; a `preremove` that stops the service unconditionally (the upgrade then
 stops the unit or changes the PID); a `postinstall` that restarts it.

## 9. Risks

| Risk | Mitigation |
|---|---|
| The rename changes a security setting silently (a legacy name ignored) | the conflict rule, the refusal window of §2.3, tests on all 31 names |
| A non-reproducible or "dirty" release binary | the byte-equality and `vcs.modified` gates, the independent rebuild, the draft release |
| `curl \| sh` abuse | release-pinned script, checksum and signature verification, user-level install by default, inspect-first form |
| Supply chain of the channels (npm, tap) | no install scripts (layout A), provenance, tokens scoped to one repository or package, a protected environment, the maintainer's publish click |
| Users on macOS expect lifecycle features | the support statement; the Linux-only features fail closed and say so |
| An upgrade restarts or stops a service mid-execution | the packages never restart; `Restart=no`; the maintainer scripts stop only on removal (guarded on the upgrade argument); the S4 test asserts the unit stays active with the same PID; the ADR-010 fence stays an operator step |
| The repository rename breaks tooling | S1 and S2 do not depend on the hosting name; GitHub redirects; the instruction texts are updated after the rename |

## 10. Questions for the maintainer: decided (D29)

The maintainer answered every question below (**D29**, 2026-11-21 20:5xZ, issue #117). Each question keeps its text; the **Decided (D29)** line is the decision.

1. **End of the legacy window.** v0.1.x accepts `BRIDGE_*` with a warning (D26). Do you want v0.2.x to **refuse**
   them (recommended: ignoring them would silently drop `BRIDGE_READ_ONLY`, the ACL roots or the token lifetime)
   and v0.3.0 to ignore them?
   **Decided (D29):** v0.1.x accepts legacy `BRIDGE_*` with the warning; v0.2.x **refuses to start** if any known legacy name is set; v0.3.0 ignores them.
2. **Both forms set and equal:** warn (recommended, the legacy twin is dead weight) or stay silent?
   **Decided (D29):** both forms set and equal: **warn**.
3. **Empty value across the two families:** keep "empty is unset on both sides" (an empty `CIRAK_X` then does not
   neutralise a non-empty `BRIDGE_X`), or make a set-but-empty `CIRAK_X` win?
   **Decided (D29):** **empty is unset on both sides** (an empty `CIRAK_X` does not neutralise a non-empty `BRIDGE_X`).
4. **MCP server name and realm** (`harness-bridge` to `cirak`): how the claude.ai connector uses `serverInfo.name`
   and the realm is **UNVERIFIED**; accept a one-time connector check at the first live adoption?
   **Decided (D29):** accept a **one-time connector check** of the MCP server name and realm at the first live adoption.
5. **Windows:** confirm "not in v0.1.0" (it does not compile and the safety rules have no Windows equivalent).
   **Decided (D29):** **no Windows in v0.1.0**.
6. **darwin:** ship `darwin/amd64` and `arm64` as experimental (core features only, runtime unverified), add a
   macOS CI job, or leave darwin out of v0.1.0? (D25's Homebrew channel mostly serves macOS.)
   **Decided (D29):** `darwin/amd64` and `darwin/arm64` are **shipped as experimental** (core features only, runtime unverified).
7. **Homebrew:** our own formula template (recommended) or GoReleaser `brews:` (deprecated since v2.10)?
   **Decided (D29):** **our own formula template** (not GoReleaser `brews:`).
8. **npm layout and names:** layout A (recommended) or B; the unscoped `cirak` (free today) or `@nevzatcirak/cirak`;
   platform packages under the user scope (recommended) or a new `@cirak` organisation?
   **Decided (D29):** **layout A**; the **unscoped `cirak`** package; platform packages **under the user scope**.
9. **`install.sh` hosting and default:** release asset (recommended) and `~/.local/bin` default?
   **Decided (D29):** `install.sh` is a **release asset**; the default install location is **`~/.local/bin`**.
10. **Signing:** both cosign and attestations (recommended) or only one?
   **Decided (D29):** **both** cosign and GitHub attestations.
11. **Names of governance files:** keep `HARNESS_BRIDGE_SPEC.md`, `AGENTS.md` wording and the agent/planner protocol
    markers `harness-bridge-agent` / `harness-bridge-planner` for now (recommended), and decide their rename
    separately?
   **Decided (D29):** governance, spec and agent/planner protocol marker names are **unchanged for now** (any rename is decided separately).
12. **Dev and host names** (`hb-claude-acceptance`, `hb-claude-wrapper`, user `hbclaude`, `/opt/harness-bridge-test`):
    keep (recommended)?
   **Decided (D29):** dev and host names are **unchanged**.
13. **Paths:** the daemon has no fixed path (measured), so packages use `/etc/cirak` etc. and no dual-path reading is
    added: confirm.
   **Decided (D29):** packages use `/etc/cirak` etc.; **no dual-path reading**.
14. **Package repository and signing key:** none in v0.1.0 (files only on GitHub Releases); an apt/yum repository
    needs its own ADR.
   **Decided (D29):** **no apt/yum repository** in v0.1.0 (files only on GitHub Releases).
15. **Name and legal:** no trademark or name-clash search for "Cirak" was made; a `SECURITY.md`/reporting address
    does not exist yet. **Recommendation (the decision stays the maintainer's):** do a name and trademark search
    in the jurisdictions the maintainer cares about before the repository rename (§2.4 step: last), and add a
    `SECURITY.md` with a reporting address before `v0.1.0`; this ADR does not claim the name is free beyond the
    registry probes of §1.3.
   **Decided (D29):** the name/trademark search and the `SECURITY.md` reporting address are a **maintainer TODO before v0.1.0 and before the repository rename**; this ADR claims nothing beyond the registry probes of §1.3.
16. **The first-tag gate:** is "adapter off by default and marked experimental until R6 passes" acceptable for
    v0.1.0, or must R6 pass first?
   **Decided (D29):** **R6 passed** (the maintainer's statement; the evidence PR #471 was not merged at `cdaf5bd`, so this is UNVERIFIED in the repository); the Claude Code adapter is **off by default, experimental and enable-able**.
17. **Support statement** of §5.3 (single maintainer, no SLA, latest minor only).
   **Decided (D29):** the support statement of §5.3 stands (single maintainer, no SLA, latest minor only).
18. **Dev tools in the rename (reviews #479 P3-4, P3-5).** `cmd/mcpsmoke` reads `BRIDGE_TOKEN` directly and
    `cmd/privatecheck` has the flag defaults `/etc/harness-bridge/tls/ca.crt` and `/opt/harness-bridge-test/workspace`.
    Recommended: `mcpsmoke` reads `CIRAK_TOKEN` first and falls back to `BRIDGE_TOKEN` for the legacy window (it
    cannot import the `cmd/bridge` shim; the fallback ends with the window); the `privatecheck` defaults stay (they
    name the live host's kept paths, §2.1 "Host artifacts") and a packaged install passes `-ca`/`-workspace`. Confirm.
   **Decided (D29):** `cmd/mcpsmoke` reads `CIRAK_TOKEN` and falls back to `BRIDGE_TOKEN` for the legacy window; the `cmd/privatecheck` defaults are **unchanged**.

## 11. Limitations

Docs only. No rename, build, signing or publication was attempted. The cross-compilation probe and the name
checks are measurements of 2026-11-21; the upstream tool facts are from public documentation pages read once
(§1.4) and every unverified item is marked. Nothing was run on darwin, nothing on a Windows host, and the unit
of §4.4 was not run anywhere.

## 12. Review #479 dispositions (task #485, 2026-11-21)

Review #479 (Worker B, PR #468 at `baab808`): FAIL, one P1, one P2, nine P3. Every cited line was re-checked on
main `cdaf5bd` and on the PR head and held (ADR-010 step 4 `Restart=no`; the module-path count; no Go reader of
`BRIDGE_PERMISSION_POLICY`; `cmd/mcpsmoke/main.go:111`; `cmd/privatecheck/main.go:29,31`). No finding was false.
Status at that time: PROPOSED (now ACCEPTED, header); D25 and D26 are conformed to, not reopened.

**P1-1, before and after.** *Before* (§4.4 unit sketch): `Restart=on-failure`. *After:* `Restart=no`, with the reason
(ADR-010 step 4) and the rule that any restart policy is an ADR-010 amendment. S4 asserts `Restart=no` on the
packaged unit and `NRestarts=0` after a failing exit, with the mutation `Restart=on-failure`.

**P2-1, before and after.** *Before* (§4.4): "`remove` stops the service" with no argument guard, and S4 "an
upgrade does not restart a service". *After:* `preremove` stops only for a removal (deb `$1 = remove`, rpm `$1 -eq 0`)
and does nothing for deb `$1 = upgrade` / rpm `$1 -ge 1`; S4 asserts the unit is still active with the same main
PID and `NRestarts=0` after an upgrade, with the mutations "unguarded stop on upgrade" and "postinstall restarts".

| Finding | Disposition | Where |
| --- | --- | --- |
| P1-1 `Restart=on-failure` | **FIXED** | §4.4, S4, §9 |
| P2-1 upgrade stops the service, test too weak | **FIXED** | §4.4, S4, §9 |
| P3-1 non-Go count | **FIXED**: 172 occurrences on 146 lines, method stated | §1.1 |
| P3-2 `BRIDGE_PERMISSION_POLICY` | **FIXED**: not read anywhere, not "refused" | §2.2 |
| P3-3 warning text vs Q1 | **FIXED**: "not accepted from v0.2.0", true under either Q1 outcome | §2.3 |
| P3-4 `mcpsmoke` `BRIDGE_TOKEN` | **IN THE INVENTORY**, recommendation raised as Q18 (open) | §2.1, Q18 |
| P3-5 `privatecheck` defaults | **IN THE INVENTORY**, recommendation raised as Q18 (open) | §2.1, Q18 |
| P3-6 unit does not wire its directories | **FIXED**: listed as operator configuration and ADR-027 (PROPOSED) items, the Claude HOME under `StateDirectory` named | §4.4 |
| P3-7 stale R6 wording | **FIXED**: R6 COMPLETE per task #485; evidence PR #471 open (UNVERIFIED on main) | §5.2 |
| P3-8 npm trusted-publisher expiry | **FIXED**: 2-day rule (verified on the npm page) and the sequencing | §4.3 |
| P3-9 Q15 recommendation | **FIXED**: recommendation added; the question stays open | §10 |

**Out of scope, recorded:** nothing new.

## 13. As built (slice S4, dated 2026-11-26, task #574)

Facts about the code, no new decision. The S4 files are `.goreleaser.yaml` (`nfpms`), `packaging/cirak.service`,
`packaging/cirak.env.example`, `packaging/scripts/{preinstall,postinstall,preremove,postremove}.sh`,
`.github/workflows/packages.yml` and `tests/packages/`.

- **The packages.** `nfpms` builds `deb` and `rpm` for the two Linux targets. The built binary goes to
  `/usr/bin/cirak` through `bindir`; the contents are the unit at `/usr/lib/systemd/system/cirak.service`, the
  example environment at `/etc/cirak/cirak.env.example` with `type: config|noreplace` (a Debian conffile,
  `%config(noreplace)` in the rpm), and `LICENSE`, `README.md` and `docs/deploy/*.md` under
  `/usr/share/doc/cirak/`. The unit is the §4.4 sketch with `Restart=no`; the only addition is a standard
  `[Install] WantedBy=multi-user.target`, so an operator can `systemctl enable` it. The package itself never
  enables it (the tests assert `is-enabled` is `disabled`).
- **The user and the scripts.** `preinstall` creates the `cirak` group and user idempotently (`--system`,
  no home, `nologin`/`false`). `postinstall` runs `systemctl daemon-reload` and prints the next steps; it never
  enables, starts or restarts. `preremove` stops the unit only for deb `$1 = remove` and rpm `$1 -eq 0`; it does
  nothing for `upgrade`, `failed-upgrade`, `deconfigure` or rpm `$1 -ge 1`. `postremove` never calls systemctl;
  its `purge` branch removes only `/etc/cirak`. State directories and the user are never removed by a script.
- **The container tests.** `tests/packages/run.sh` builds v1.0.0 and v1.0.1 from the real `.goreleaser.yaml`
  (only the snapshot version differs), builds disposable `debian:bookworm-slim` (`.deb`) and `fedora:41`
  (`.rpm`) images with systemd as PID 1, and runs `container-test.sh` in each. Both containers passed on
  2026-11-26 on linux/arm64: install created the user and every file with the expected mode; `systemd-analyze
  verify` accepted the unit; `Restart=no` was visible in the packaged unit and in `systemctl show`; a non-zero
  exit stayed failed with `NRestarts=0`; an upgrade left the unit active with the same main PID and `NRestarts=0`
  and kept the edited conffile; a removal stopped the unit and kept the state directories and the user; a deb
  purge removed only `/etc/cirak`. The CI job `Package install tests` runs the same script on linux/amd64.
- **The §1.4 UNVERIFIED row is now proven:** the unit is an ordinary `contents` file and the system user is
  created by `preinstall`; both install and behave as the row predicted in the two containers. The remaining
  UNVERIFIED items: no production host and no real service configuration were used; the container's `systemd
  analyze` and install are not a live-host validation; rpm has no purge, so `rpm -e` removes the packaged config
  file while the state directories and the user stay (only Debian's `dpkg -P` exercises "purge removes only
  `/etc/cirak`").
- **RED mutations (all turned the suite RED).** `Restart=on-failure` in the unit: the file check fails.
  An unconditional `preremove` stop: the script check fails and the Debian container upgrade reports "the
  upgrade stopped the unit". A `postinstall` that restarts: the script check fails and the Debian container
  upgrade reports a changed main PID.

## As built (task #1308, D85 item 1): rc tags publish themselves, final tags stay drafts

D85 (the maintainer, 2026-12-19) asked for zero-touch releases: after rc.10 to rc.12 each release needed hand work. What changed, and what did not:
- **An rc tag** (the strict shape `vX.Y.Z-rc.N`) **is published automatically** by a last job of `release.yml`, **`publish`**, which `needs` both `build` (the gates, the cosign bundle over `checksums.txt`, the attestations) and `reproduce`
  (the independent rebuild on another runner image). Any failure of either, or of the job's own checks, leaves the release a **draft**, as before. A **final tag stays a draft** for the maintainer (section 3.2 step 3 is unchanged for it).
- **The job's checks** (it holds `contents: write` and nothing else, and uses only the built-in `GITHUB_TOKEN`): the ref is a tag of the strict rc shape (the job-level condition and the shell both check it); the release is still a draft and
  holds the four platform archives, `checksums.txt`, `checksums.txt.sigstore.json`, `install.sh` and exactly one `cirak-attach` package; **`cosign verify-blob` of `checksums.txt` against its bundle**, with the pin that `cirak upgrade`
  uses (this workflow at `refs/tags/<tag>`, the GitHub Actions OIDC issuer); then one `gh release edit --draft=false --prerelease --latest=false`: **a published rc is a prerelease and never "latest"**.
- **Not changed:** the trigger (a `v*` tag push and nothing else), no new secret, no environment, no tag created, no repository setting, `.goreleaser.yaml` (`draft: true`, `prerelease: auto`), the channels. **The channels (`channels.yml`, tap and npm) start on `release: published`**; a release published with the
  built-in token is not expected to start another workflow (GitHub documents that events caused by `GITHUB_TOKEN` do not), so publishing an rc this way starts no channel job: **UNVERIFIED here** (no tag was pushed); if it does start one, the
  `release` environment's required reviewer still gates it. The maintainer's hand publication of a final tag starts them as before.
- **Consumers:** `cirak upgrade --channel rc` (the newest published and verified rc, through the releases API: a fixed host, no token) and the opt-in `cirak autoupdate`; see the QUICKSTART upgrade section.
- **Guards:** `internal/releasecheck/zero_touch_test.go` pins the job (needs, the rc-only condition, the verification before the one edit, the permissions, no other `gh release` verb, no secret but `GITHUB_TOKEN`), and the permission and no-publication
  guards of `workflows_test.go` now name the `publish` job as the one exception.
- **Limits:** live behaviour is **UNVERIFIED** until an rc tag is pushed (the desk pushes them, by its authorisation of 2026-11-29); a rate-limited or unreachable GitHub API stops `--channel rc` with a message; an rc published by mistake is a prerelease the maintainer can unpublish.
