# ADR-033: Project onboarding from the console and Chat (repository registry, clone, instruction files)

Date: 2026-12-03. Status: **PROPOSED** (maintainer direction D46, 2026-12-03; task #837). This document changes no code, no
deployment and no other ADR. Every amendment it asks for (ADR-022 section 3.1 a new lifecycle mode, ADR-031 invariant 1 and the gate's
GET-only rule, ADR-021 A1 nothing) takes effect only when a slice of section 9 is merged. The names are **proposals** until slice 1.

**Maintainer direction D46 (2026-12-03), quoted:** "Dashboard'dan hangi GitHub path'ini kullanacağını girelim; bu tarz ayarları
oradan yapalım. Git clone işlerini harness'lara yaptır, her repo için elle çalıştırmayayım. Repoların içinde AGENTS.md ve CLAUDE.md
varsa harness'lar kendisiyle ilgili olanı öncelikle okusun." First real project: the **Shyntr** GitHub organisation (private repositories;
main repository `Shyntr/shyntr`, several support repositories).

## 0. Summary of the recommendations

1. **Write surface (section 2).** One **projects service** inside the Bridge is the only code that registers a project and clones a
   repository. Chat reaches it by MCP tools; the console reaches it by **one** `POST` route that the gate proxies to a **dedicated
   `0700` projects socket**, never to the dashboard socket (the dashboard stays read-only) and never to the admin socket (the gate must
   not reach the guard-release operation). Option (c), staged: MCP first (S1 to S4), the console write in S5. If the maintainer prefers
   the console to stay GET-only, option (b) is slices S1 to S4 plus S6 without S5.
2. **Registry (section 3).** The allowlist of remote prefixes, the clone root and the harness defaults are **file-only** (config, restart to
   change). The registry of projects is a Bridge-owned `0600` file written atomically; the console can add an entry whose remote is
   under an allowlisted prefix, nothing else. The remote is **built by Cirak** from `<org>/<repo>` into `https://github.com/<org>/<repo>.git`;
   a URL with a scheme, credentials, port, query, fragment or any other host is refused.
3. **Credentials (section 4).** Phase 1: a **fine-grained personal access token, read-only (`contents:read`), limited to the selected
   repositories of the organisation**, created by the maintainer on the host into a `0600` file outside every root, in
   `harness.claude.deny_paths`, used only by Cirak's own `git` subprocess through a credential helper scoped to `https://github.com/<org>/`.
   Phase 2 (when a write token is wanted): a **GitHub App installation token** (one hour, per repository, minted by Cirak). Deploy keys are
   rejected for an organisation (one key per repository).
4. **Who clones (section 5).** **Cirak clones**, with a fixed argv and no shell; the harness does all the work afterwards. A clone run
   by the harness would put the credential, an untrusted repository and a shell in one place, and Claude Code's single-user profile has **no
   shell tool** at all.
5. **Instruction files (section 7).** OpenCode reads `AGENTS.md` natively (and falls back to `CLAUDE.md`); Claude Code reads `CLAUDE.md`
   (and `AGENTS.md` only when no `CLAUDE.md` exists, v2.1.277 or later). Cirak **reports** their presence and sends a **fixed preamble**
   with the first prompt of an onboarded session; it never reads or injects their content into its own instructions. The Claude single-user
   profile keeps excluding `CLAUDE.md` from automatic loading: the preamble asks Claude to read it with its own `Read` tool, for projects the
   maintainer marked trusted.
6. **Six slices** (section 9) with RED-first tests and mutants.

Five questions need the maintainer (section 12).

## 1. Context (verified against `main` `c6d4ab9`, 2026-12-03)

- **ADR-031 (accepted, D44) made the console GET-only.** Invariant 1: "no new route that mutates; the `Source` interface stays
  read-only"; the gate answers `405` to every other method and refuses a request with a body. The Bridge's only other mutation channel
  today is the **admin socket** (`cirak admin release-guard`, ADR-020, a `0700` directory).
- **`create_session` never creates directories** (ADR-022 section 4.1 step 2: "Cloning, worktree creation and `mkdir` are out of scope"),
  and `create_session` is OpenCode-only. For Claude Code, session creation is declared unavailable (`SessionCreation: false` in the
  capabilities block); sessions are admitted by root (ADR-021 A1 section 3) when a transcript exists under an allowed root.
- **Lifecycle roots** (ADR-022 section 3.1) are a **trust statement**: opening a directory in OpenCode executes `.opencode` plugins, so
  the operator asserts that everything under the root is trusted.
- **Claude Code single-user profile** (ADR-021 A1): tools `Read, Glob, Grep` only (no `Bash`), inline `--settings` that **excludes the
  root's `CLAUDE.md` files** (`claudeMdExcludes`) and is compared byte for byte with a canonical rendering at every run, deny rules for the
  Cirak and OpenCode secret paths (`harness.claude.deny_paths`).
- **Secrets stay file references** (ADR-027, ADR-031 invariant 4); a token is created by the maintainer on the host, never typed into the
  console or Chat. No tool deletes anything; destructive actions need explicit approval (project invariants).

### Sources read for this record (official documentation, fetched read-only through a subagent 2026-12-03; summaries, not verbatim pages)
- **OpenCode rules page** (https://opencode.ai/docs/rules/, shown in full): loads the global file and every `AGENTS.md` "from the workspace
  directory upward"; "In any directory without an AGENTS.md, OpenCode reads CLAUDE.md instead" and, without a global
  `~/.config/opencode/AGENTS.md`, `~/.claude/CLAUDE.md`; `OPENCODE_DISABLE_CLAUDE_CODE_PROMPT=1` skips every `CLAUDE.md`;
  `OPENCODE_DISABLE_PROJECT_CONFIG=1` skips project `AGENTS.md` discovery; the `instructions` key adds files, globs or **URLs** (fetched at
  config load, five-second timeout). The `/init` command is not stated on that page.
- **Claude Code memory page** (https://code.claude.com/docs/en/memory, read from "Import additional files" onward; the intro only as a
  preview): loads `CLAUDE.md` and `CLAUDE.local.md` "from your current working directory and every directory above it"; reads `AGENTS.md`
  natively **only when no `CLAUDE.md` or `CLAUDE.local.md` exists** (v2.1.277 or later; the `/config` setting `claude-md-and-agents-md`
  loads both); the recommended bridge is `@AGENTS.md` at the top of a `CLAUDE.md`; `@path` imports go four hops deep.
- **GitHub** (docs.github.com, partial fetches): a fine-grained token can be limited to selected repositories with per-permission scopes
  (`contents:read` and `contents:write`, "write always includes read"); organisation owners can require approval (a pending token reads
  public resources only) or forbid tokens; **infinite lifetimes are allowed unless an organisation policy sets a maximum**; a deploy key
  "grants access to a single repository", is read-only by default and "can't be reused for multiple repositories"; an installation access
  token "will expire after 1 hour", can be narrowed with `repositories` and `permissions` and cannot exceed the installation.
- **git** (git-scm.com/docs, partial fetches): `credential.<URL>.*` URL-scoped sections and `credential.useHttpPath`; `GIT_TERMINAL_PROMPT`,
  `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_NOSYSTEM`, `GIT_ASKPASS`; `protocol.allow`, `protocol.<name>.allow` and `GIT_ALLOW_PROTOCOL` (the
  "known-dangerous protocols (ext)" default to never); `git clone --filter=blob:none` and `--depth`. The `--` marker appears only in
  the synopsis; whether a filter needs server support, and the default for `file:`, were not read.

## 2. The write surface

**Constraint.** A console action is a mutation behind an internet-facing gate. ADR-031 section 3 and 6 are the reason the dashboard is
read-only: "a gate logic bug cannot reach writer state, only the read-only socket".

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) Console writes through the dashboard | the dashboard process gains a `POST` handler | **Rejected.** It breaks ADR-023 T11 (the `Source` reader set is the proof that the dashboard cannot mutate) and puts a write path in the process that renders untrusted text. |
| (a') Console writes through the admin socket | the gate dials the admin socket | **Rejected.** The admin socket carries `release-guard`, an operation that overrides the single-writer guard; a gate bug or a stolen gate secret would reach it. |
| (b) Console shows and copies commands; mutations only through Chat (MCP) | no new surface | Safe, but not what D46 asks ("do these settings from there"). **Kept as the fallback** (slices S1 to S4, S6 without S5). |
| **(c) A dedicated projects socket** | the Bridge serves a **second `0700` Unix socket** (`console.projects_socket`) that exposes only the projects service (register, update, onboard, status); the gate proxies **one** `POST /projects` route to it | **Recommended**, in two stages: Chat first, the console after the Chat path is reviewed. |

**The one write route (option c).** `POST /projects` and `POST /projects/<name>/onboard` (two templates), proxied by the gate to the
projects socket, with every ADR-031 check kept (Host, secret header, identity pair) **plus**:

- **Method and body:** `POST` only on those two templates; `Content-Type: application/json` exactly; a body of at most 4 KiB read through
  `http.MaxBytesReader`; unknown fields refused; no query string.
- **CSRF without a token store** (the gate is stateless and cannot rewrite the dashboard's HTML): the request must carry a custom header
  `X-Cirak-Console-Action: 1` (a cross-origin page cannot set it without a CORS preflight, and the gate sends no CORS headers), an `Origin`
  that is exactly `https://<console host>` (required on a `POST`, unlike a `GET`), and `Sec-Fetch-Site: same-origin` when the browser sends it
  (a missing `Sec-Fetch-Site` on a `POST` is accepted only with the first two). A simple HTML form cannot send `application/json` or the custom
  header. The page's script (a new `dashboard-projects.js`, inside the D34 caps: at most 16 KiB, the sum at most 32 KiB, `script-src 'self'`,
  the forbidden-API scan) sends the request with `fetch`; **without script the page stays read-only** and shows the copyable Chat commands.
- **Idempotency key** in the body (8 to 128 bytes), as `send_prompt` and `create_session` have it: a replay returns the recorded result.
- **Audit** of every outcome (accepted and refused): `event=project_register` / `project_onboard`, the operator login, the route template, the
  project name, the outcome and a closed error code; never a URL query, a header or a body value beyond the validated name and `org/repo`.
- **No secret ever enters the browser**: no field accepts a token, a key or a password; the page says where the file-only credential lives.
- **No delete.** The console can add a project and set its state to `paused`; it cannot remove an entry or a directory.

**Amendments this needs (only when S5 merges):** ADR-031 invariant 1 and the gate's "GET/HEAD only" rule become "GET/HEAD, plus the two
templates above"; invariant 6's journal rule gains the route templates; a test pins that **no other** `POST` template exists. The dashboard's
`Source` method-set test is unchanged.

## 3. Repository registry

**Two stores, because they have different trust.**

- **Config (file-only, immutable at runtime, restart to change)**, new keys proposed:
  `projects.remote_allow` (a list of GitHub **organisation** names, lower-case, for example `shyntr`; each entry is `<org>`, never a URL),
  `projects.clone_root` (an absolute path that is also a lifecycle root with the new mode `onboard`, section 6), `projects.default_harnesses`,
  `projects.credential_file` and `projects.max_projects` / `projects.onboard_per_hour` (caps).
- **Registry (runtime, `0600`, Bridge-owned, atomic write like the archive overlay of ADR-025):** entries
  `{name, remote: "<org>/<repo>", harnesses: ["opencode","claudecode"], trust_instructions: bool, state, created_at}`.
  `state` is `registered`, `cloning`, `cloned`, `clone_failed`, `session_ready` or `paused`. The registry **widens nothing**: every entry
  must satisfy the config allowlist at load, and an entry that does not is ignored with a warning.

**Validation (one function, shared by Chat and console; every check fails closed).**

| Input | Rule |
| --- | --- |
| `remote` | exactly `<org>/<repo>` or `github.com/<org>/<repo>` (an optional `.git` suffix is stripped); `org` is compared **lower-case** with `projects.remote_allow`; `org` matches `^[a-z0-9]([a-z0-9-]{0,37}[a-z0-9])?$`, `repo` matches `^[A-Za-z0-9._-]{1,100}$` and is not `.` or `..`; **no** scheme, `@`, `:`, `?`, `#`, `%`, `\`, space, control character or second slash is accepted anywhere, so `file://`, `ssh://`, `ext::`, `git@host:`, `https://user:token@...`, another host and a trailing-dot or upper-case host are refused by construction |
| the URL used | **built by Cirak** as `https://github.com/<org>/<repo>.git` from the validated parts, never taken from the input |
| `name` | `^[a-z0-9][a-z0-9._-]{0,63}$`, unique, not `.`/`..`; the directory is `<clone_root>/<name>` (never a path from the request) |
| `harnesses` | a subset of `opencode`, `claudecode` that the process has enabled |
| size | name, remote and key bounded; unknown JSON fields refused |

The allowlist is **organisation-level on purpose**: D46 names an organisation (Shyntr) with several repositories, and a per-repository list
would need a file edit and a restart for each one. A repository the organisation owns is trusted by the maintainer's own statement, and
the root-trust statement of ADR-022 (section 3.1) is extended to it explicitly (section 6).

## 4. Credential model for private repositories

| Option | Reach | Lifetime | Where it lives | Cost |
| --- | --- | --- | --- | --- |
| **Fine-grained PAT**, `contents:read`, selected repositories | the repositories of one organisation chosen at creation | up to infinite unless the organisation caps it (set 90 days) | one `0600` file | an organisation owner approves it; rotated by hand |
| Deploy key | exactly one repository (an SSH key cannot be reused) | until deleted | one key per repository | does not scale to "several support repositories" |
| **GitHub App installation token** | selected repositories and permissions, set at install and narrowed per token | **1 hour**, minted per clone | the app private key, `0600` | Cirak must sign a JWT and call `api.github.com` (new egress) |

**Recommendation.** Phase 1: the **fine-grained read-only PAT** (the smallest change, no new network code, read-only is enough to clone and
review). The maintainer creates it on the host; Cirak never sees it in a request, a log or an audit line. Phase 2, together with the first
write need (push, a pull request): a **GitHub App** (short-lived tokens; the long-lived secret is then only the app key). This is a separate
ADR when write comes; **this ADR grants no write credential**.

**Where it lives and how `git` uses it.**
- The file is outside every root, mode `0600`, owned by the service user, every ancestor not group- or other-writable (the rule of
  `console.gate_secret_file`), read **only** by the helper (below) and **never** by Cirak's own code beyond `stat`; its path is **added
  automatically to `harness.claude.deny_paths`** (the unit-secret mechanism of R3-LIVE) so the Claude `Read`, `Glob` and `Grep` rules cover it.
- Cirak starts `git` with a **private environment**: `HOME` an empty Cirak-owned directory, `GIT_CONFIG_GLOBAL` a Cirak-owned file,
  `GIT_CONFIG_NOSYSTEM=1`, `GIT_TERMINAL_PROMPT=0`, no inherited `GIT_*` or proxy variables, and
  `credential.helper` **reset** and then set **only for** `https://github.com/<org>/` (URL-scoped, `credential.useHttpPath=true`) to a helper that
  prints the token from the file. The token is therefore handed to `git` over the helper protocol, never put in argv, the environment,
  the remote URL or the cloned repository's `.git/config`.
- **OpenCode's file tools** run as the OpenCode user; if that is the same user, the file is readable by them. The ADR cannot change an
  OpenCode deployment: **the credential file's directory must not be readable by the OpenCode agent user** (the operator's duty, recorded
  as an acceptance check), and the first deployment uses a read-only token so that a leak is bounded to reading repositories the
  maintainer already chose.
- **Rotation:** replace the file and restart (read once at start, like the gate secret); a runbook section lists the token's expiry date.

## 5. Who clones: Cirak or the harness?

| | Cirak clones (recommended) | The harness clones ("harness'lara yaptır") |
| --- | --- | --- |
| Credential | held by Cirak's own `git` subprocess only | must be reachable by the agent's shell, so its file tools can read it |
| Determinism | fixed argv, one outcome, an audit line | free-form commands, retries and prompt-dependent behaviour |
| Prompt injection | the repository is cloned, **not read**, before onboarding finishes | the agent reads a hostile repository while holding the credential |
| Claude Code | works (no shell needed) | **impossible**: the single-user profile has no `Bash` tool |
| Effort for the maintainer | one tool call or one console click | same, but each clone is a conversation |

**Recommendation: Cirak runs the `git clone`; the harness does everything else.** This satisfies the intent of D46 (the maintainer does not
run anything by hand per repository) without making the agent the holder of the credential. If the maintainer wants the harness to run later
`git` commands (fetch, status), that is a separate decision with its own tool permission and credential (Q3).

**The clone (fixed argv, never a shell, no `sh -c`):**

```
git -c protocol.allow=never -c protocol.https.allow=always -c core.hooksPath=/dev/null -c core.fsmonitor=false \
    -c credential.helper= -c credential.https://github.com/<org>.helper=<helper path> -c credential.useHttpPath=true \
    clone --no-tags --single-branch -- https://github.com/<org>/<repo>.git <clone_root>/<name>
```

- argv is a Go slice built from validated parts, with `--` before the URL and destination; the destination is `<clone_root>/<name>` after a
  `Lstat` that finds **nothing** there (an existing path is `CONFLICT`, never reused or overwritten).
- A full clone is the default: `--filter=blob:none` is **not** recommended, because a later lazy fetch of an old blob needs the credential
  again after the clone and would fail for the harness (an option, with its cost recorded, for a repository that is too large; `--depth`
  likewise cuts the history a reviewer reads).
- `GIT_LFS_SKIP_SMUDGE=1` and no `--recurse-submodules`: no filter driver, no submodule URL from a repository is followed.
- Bounds: a wall-clock timeout (default 10 minutes), the output of `git` read through a size cap and **never** logged, one clone at a time
  (the existing writer-lock pattern), `projects.onboard_per_hour`.
- **After the clone** (before any session): the destination is a real directory owned by the service user, `.git` is a real directory (no
  symlink, no `gitdir:` file), the Git top level equals the destination, the resolved `origin` equals the built URL **without** credentials,
  and no `.git/hooks` file is executable (they are not copied by `clone`; checked anyway).
- A timeout or a lost process is `UNKNOWN_OUTCOME` with state `clone_failed`, **never auto-retried** (the project rule for uncertain
  mutations): the operator retries with a new key after looking at the directory.

## 6. Sessions after the clone

**ADR-022 amendment (S2):** `projects.clone_root` is a lifecycle root with a new mode `onboard` (next to `create` and `archive`): the
Bridge may create **exactly one new directory directly under it**, by `git clone`, and nothing else. The existing "the Bridge never creates
directories" rule is otherwise unchanged. The root-trust statement now reads: *everything the allowlisted organisation puts in a repository
is trusted by the operator*, including `.opencode` plugins.

- **OpenCode:** after a successful clone, the projects service calls the **existing** ADR-022 `create_session` path for the new directory
  (one session, `title` from the project name, no first prompt, the same caps and audit). **Guard:** if the clone contains `.opencode/` or an
  `opencode.json`, session creation is refused (closed reason `project_config_present`) unless the project is marked
  `trust_project_config` in the **config file** (never the console), because opening such a directory executes the plugins (ADR-022 F-2).
- **Claude Code:** Cirak has **no** supported way to create a Claude session (`SessionCreation: false`); sessions are admitted by root
  once a transcript exists. Onboarding therefore **registers the root** (it is inside `clone_root`, an allowed Claude root) and reports
  `claudecode: root_ready`; the first session comes from the operator's own `claude` run in that directory or from a future decision of the
  maintainer (Q4).
- The onboarding result and the state of each step are shown on the Projects page and in `get_repository` (section 8).

## 7. Instruction files (`AGENTS.md`, `CLAUDE.md`)

**What each harness reads natively (section 1 sources).** OpenCode: `AGENTS.md` upward from the workspace; `CLAUDE.md` only as the fallback in a
directory that has no `AGENTS.md`. Claude Code: `CLAUDE.md` and `CLAUDE.local.md` from the working directory upward; `AGENTS.md` only when no
`CLAUDE.md` exists (v2.1.277 or later); the documented bridge for a repository that has both is `@AGENTS.md` inside `CLAUDE.md`. **UNVERIFIED:**
whether a `CLAUDE.md` that Cirak's inline `claudeMdExcludes` removes counts as "no `CLAUDE.md`" for the `AGENTS.md` fallback.

**What Cirak does (never reads the content into its own instructions; the files are untrusted repository content):**
1. **Reports presence.** `get_repository` and `get_session` gain an additive `instructions: {agents_md, claude_md}` (each `absent`, `file` or
   `unsafe`), from a bounded `Lstat` of the two names in the project root (a symlink, a directory or a file over 256 KiB is `unsafe`; the
   content is not opened). The Projects page shows the same two words.
2. **A fixed preamble on the first prompt of an onboarded session.** Two constant strings, chosen by harness and by what exists, appended
   to the operator's prompt with a fixed separator and **never built from repository text**:
   - OpenCode: "If `AGENTS.md` exists in the repository root, read it first and follow it for this repository."
   - Claude Code: "If `CLAUDE.md` exists in the repository root, read it first with your Read tool; if it does not and `AGENTS.md` exists, read that."
   The preamble is sent only when the project has `trust_instructions: true` (default **true** for projects under `projects.remote_allow`, set
   in the file or at registration) and only on the **first** execution of the session (a recorded flag, replay-safe through the idempotency key).
3. **The Claude profile does not change.** The single-user profile keeps excluding `CLAUDE.md` from automatic loading (ADR-021 A1: an
   untrusted file must not become instructions by default); the preamble makes reading it an explicit, per-project, audited choice, using the
   tool the profile already allows, inside the root. No `claudeMdExcludes` variation is introduced, so the byte-for-byte settings check is
   untouched.
4. **OpenCode `instructions` URLs** (a documented key that fetches remote text) are never configured by Cirak and the onboarding writes
   no OpenCode configuration.

## 8. Console UI

**Projects page (`/projects`, GET, read-only, new `Source` reader `Projects(ctx)`):** list (name, `<org>/<repo>`, harnesses, state, the
`instructions` words, the sessions of the project, "Open in VS Code" from ADR-031 S5 for a listed session), the onboarding step states, the
last error code. **Add project (script-enabled only):** `remote` (`<org>/<repo>`), `name`, harness choice, then **Onboard**.

| Editable in the console | File-only |
| --- | --- |
| add a project; choose its harnesses; pause it; start its onboarding | the allowlisted organisations, `clone_root`, the credential file path, lifecycle roots and caps, `trust_project_config`, model and agent allowlists, all secrets, TLS, identities, gate settings |

Model and agent allowlists are **not** console-editable here: they are immutable-at-runtime configuration (ADR-027), and a hot-reload path is a
separate decision. The console never shows a credential path's content or a token.

## 9. Slices (at most six, one PR each, RED-first tests, mutants)

Each slice first writes its tests and watches them fail for the right reason. Mutants run on a sandbox copy, must compile and each must be
killed by a named test; a survivor adds a test. `GOOS=darwin go build ./...` and `go vet` stay green.

1. **S1 Registry and validation** (`internal/projects`, config keys, `list_projects` read tool). Tests: the validation table of section 3, a
   registry file round trip (atomic, `0600`), an entry outside the allowlist ignored, caps. Negative: `file://`, `ssh://`, `ext::`, `git@`,
   credentials in the URL, another host, a port, a trailing dot, an upper-case org, `..`, a control character, a name that escapes.
   **Mutants:** a URL with credentials accepted; a non-allowlisted org accepted; the URL taken from the input instead of built.
2. **S2 Clone runner and credential handling** (fixed argv, helper, post-clone verification, the ADR-022 `onboard` mode, `onboard_repository`
   tool, audit). Tests with a **fake git runner** asserting the exact argv (the `--`, the `-c` list, no shell, no credential in argv or
   environment), a fake helper, private `HOME`, the timeout and `UNKNOWN_OUTCOME` without retry, an existing destination refused, a symlinked
   `.git` refused, the idempotency replay, `FORBIDDEN` under `BRIDGE_READ_ONLY`, the audit line with no URL query. **Mutants:** clone through
   `sh -c`; the credential placed in argv; the `--` dropped; an existing destination overwritten; a retry after a timeout.
3. **S3 Sessions after the clone** (OpenCode via ADR-022, Claude root registration, the `project_config_present` guard). Tests: one session
   per project, the guard for `.opencode/`, no first prompt, caps, replay. **Mutants:** the guard skipped; a second session created on replay.
4. **S4 Instruction files** (`instructions` words, the two preambles, first-execution flag). Tests: the bounded `Lstat` (a symlink, a
   directory and an oversized file are `unsafe`), the preamble text is a constant and contains no repository text, it is sent once, a title
   or file content with injection text never reaches any Cirak output. **Mutants:** the preamble built from file content; sent on every prompt.
5. **S5 Console write surface** (gate templates, projects socket, CSRF rules, audit). Tests: `POST` without the custom header, with a foreign
   `Origin`, with `Content-Type: application/x-www-form-urlencoded`, with a body over 4 KiB, with a query, a `GET` with a body, an unlisted
   path, a `PUT`/`DELETE`, no identity, a wrong secret: each refused with **zero** calls to the projects socket (a counting fake); the
   dashboard method-set test unchanged; a test that exactly two `POST` templates exist. **Mutants:** a console `POST` accepted without the
   custom header; `Origin` not checked; the dashboard socket used instead of the projects socket; a third `POST` template added.
6. **S6 Projects page and docs** (`/projects`, `dashboard-projects.js` within the D34 caps, `docs/deploy/ONBOARDING.md`, the credential
   runbook, the acceptance checklist, README and CONTRACTS entries). Tests: golden HTML for the list and the add form, every text escaped, no
   inline script, the CSP unchanged, the docs test (no token value, the credential expiry stated, the not-verified items marked).
   **Mutants:** a text rendered unescaped; the form posting with a token field.

Dependencies: S2 needs S1; S3 needs S2 and, for Claude, the outcome of Q4; S5 needs S2; S6 needs S1, S4 and (for the form) S5.

## 10. Threat model and invariants

| Threat | Control |
| --- | --- |
| A forged or cross-site request adds or onboards a project | forward-auth, gate secret, identity pair, exact `Origin`, custom header, JSON-only body, idempotency key; the allowlist is file-only so the worst accepted request clones a repository of the allowlisted organisation |
| A hostile remote (another host, `file://`, `ext::`, a credential-bearing URL) | the URL is built from validated parts; `protocol.allow=never` with only `https` allowed; no input URL is ever used |
| The credential reaches the agent | helper protocol only, no argv/env/URL/`.git/config`; the file is in `deny_paths`; read-only scope; the OpenCode user's access is an operator duty with an acceptance check |
| A repository executes code on clone | `core.hooksPath=/dev/null`, no filters or submodules, no checkout hooks from the source; the repository content is not read by Cirak |
| A hostile `.opencode` plugin runs when the session opens | the `project_config_present` guard and the root-trust statement; the organisation allowlist |
| Instruction files carry prompt injection | they are not read by Cirak; only a fixed preamble asks the harness to read them, per trusted project, for allowlisted organisations; the Claude profile keeps excluding `CLAUDE.md` from automatic loading |
| Disk or time exhaustion | one clone at a time, timeout, `max_projects`, `onboard_per_hour`, bounded output |
| A mutation without an audit line | every outcome, accepted or refused, writes one line with closed fields |

**Invariants a slice must keep (refused otherwise):** the dashboard `Source` interface stays read-only; no project, credential or token value is
accepted from a browser or from Chat; nothing deletes a repository, a directory or a registry entry; no argument of any `git` run is built
from a repository's content or from an unvalidated string; a destructive or uncertain mutation is never automatically retried; the two-user
Claude mode and the MCP tools that exist are unchanged (the new tools are additive).

## 11. Alternatives considered

- **Let the harness run `git clone` (D46's literal wording).** Rejected for the reasons of section 5; recorded as Q3 because it is the
  maintainer's stated preference.
- **A per-repository allowlist.** Rejected: one file edit and restart per repository is exactly the manual step D46 wants gone.
- **Deploy keys.** Rejected for an organisation with several repositories (one key each).
- **A GitHub App first.** Deferred: it adds a signed-JWT client and a new egress for a read-only need; it is the recommended path when write
  is needed.
- **A token typed into the console.** Rejected: invariant 4 of ADR-031 and the project rule that a credential is created on the host.
- **Edit the config file from the console.** Rejected: the config is the trust anchor and is immutable at runtime by design.

## 12. Questions for the maintainer (at most five)

1. **Write surface.** Do you accept option (c): a dedicated projects socket and **one** console `POST` family (S5), with ADR-031 invariant 1
   amended? The recommendation is yes, after the Chat path (S1 to S4) is reviewed. The alternative is (b): the console stays GET-only and shows
   copyable Chat commands.
2. **Credential.** A fine-grained **read-only PAT** limited to the Shyntr repositories now (recommended), a GitHub App later when write is
   needed, or the App from the start?
3. **Who clones.** Cirak runs the `git clone` with the fixed argv (recommended), or do you want the harness to run `git` itself (it then needs a
   shell tool, a credential reachable by the agent and a per-prompt conversation per repository)?
4. **Claude Code sessions.** Cirak cannot create one. Should a future slice let Cirak start the first Claude session of an onboarded project
   (the single-user driver already does it with `--session-id` in the acceptance canary), or is "you start `claude` once in that directory" enough?
5. **Instruction trust.** May the fixed preamble ask the harness to read `AGENTS.md` / `CLAUDE.md` for every project under the allowlisted
   organisation by default (recommended), keeping the Claude profile's automatic exclusion unchanged, and is a full clone (with its disk cost)
   acceptable instead of a partial one?

## 13. Limitations and UNVERIFIED

- **Documentation facts are summaries.** The pages were fetched through a summarising tool on 2026-12-03; several were partial (the Claude
  memory intro, the GitHub and git pages as listed in section 1). No claim here was run against a live OpenCode, Claude Code, GitHub or git.
- **UNVERIFIED:** whether `claudeMdExcludes` interacts with the `AGENTS.md` fallback; the exact fine-grained token lifetime presets and any
  SSO authorisation step for the organisation; that a private clone over `https` with a URL-scoped helper works through the maintainer's
  proxy and firewall; `git clone` partial-clone server support; the default policy of the `file:` protocol (the argv does not rely on it:
  `protocol.allow=never` with only `https` allowed); that the `--` marker is documented beyond the synopsis (git's option parser honours it).
- **Operator duties the code cannot enforce:** the credential file's directory is not readable by the OpenCode agent user; the clone root is
  not writable by the agents; the organisation's token policy and approval; the token's expiry and rotation.
- **Not designed here:** write credentials, push and pull requests; model and agent allowlist editing from the console; a hot-reload of the
  configuration; Claude Code session creation (Q4); the Windows and macOS hosts (the gate and the projects socket follow ADR-031 and ADR-028).
