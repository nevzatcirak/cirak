# ADR-035: Claude worker profile (create and drive write-capable Claude Code sessions through Cirak)

Date: 2026-12-08. Status: **PROPOSED**. This is a design document only: it writes no code and changes no default, and nothing in it is
enabled until its slices are merged and the maintainer has answered section 9. It was written for maintainer decision **D60**
(2026-12-08, issue #117): "Chat must start and drive ALL worker sessions through Cirak, OpenCode and Claude Code". It replaces
the interim of **D59**, where Claude workers A and B run interactively in `tmux` with the native `/loop`, once it ships.

It amends, **for one new profile only**, and only when a slice is merged:

- [ADR-022](ADR-022-session-lifecycle.md) section 4.4 ("Until then only `opencode` is accepted"): `create_session` gains the
  harness selector for `claudecode` (section 2);
- [ADR-021](ADR-021-claude-code-adapter.md) section 7 and [ADR-021 A1](ADR-021-A1-single-user-claude.md) section 2.5 item 1
  ("Tool profile unchanged: `Read,Glob,Grep`"; "A test pins that `mode: single_user` cannot widen it") and A1 section 3.3
  item 11 ("No create, no fork"): **inside an operator-declared worker root only**, a second, closed tool profile and a
  second pinned argv shape exist (section 3). Every other session keeps the read-only profile and the existing argv,
  byte for byte.

It amends none of ADR-010 (single writer), ADR-011, ADR-017, ADR-018, ADR-020 (operator-only guard release) or ADR-024: the
worker profile is driven by the same `send_prompt` execution machinery and the same guard. AGENTS.md invariants stay: no
bypass of a native permission (the profile never answers a prompt: nothing can prompt, section 3.3), no secret as
authority, no automatic replay.

## 0. Evidence base and how claims are marked

**DOCUMENTED** = an official page, cited with URL, **access date 2026-12-08** for every URL below (read through a read-only
fetch subagent; its output was treated as data). Quotes marked **[S]** came from a summary of a part of a long page that was
not read verbatim, and are paraphrase-grade. **HELP** = `claude --help` of the CLI installed on the build host, which is
**2.1.339**, not the pinned **2.1.333** (`claude --version` printed `2.1.339 (Claude Code)`; only `--version` and `--help` were
run, with no login, prompt or network call). A HELP fact is therefore inferred for 2.1.333, and slice S4 re-checks it on the
pinned version. **REPO** = this repository at `main` `b67f393`. **UNVERIFIED** = none of these; the slice that must decide it is
named. An UNVERIFIED claim is a risk, not a feature. The design **fails closed** wherever an UNVERIFIED claim turns out false.

| # | Source | Quote (short) | Used in |
| --- | --- | --- | --- |
| E1 | HELP 2.1.339 | `--session-id <uuid>` "Use a specific session ID for the conversation (must be a valid UUID)" | 2.2 |
| E2 | https://code.claude.com/docs/en/sessions | "stores transcripts as JSONL at `~/.claude/projects/<project>/<session-id>.jsonl`, where `<project>` is your working directory path with non-alphanumeric characters replaced by `-`" | 2.2, 2.4 |
| E3 | https://code.claude.com/docs/en/sessions | "leaves sessions created with `claude -p` ... out of the session picker ... You can still resume one by passing its session ID to `claude --resume <session-id>`" | 2.2 |
| E4 | https://code.claude.com/docs/en/sessions | "If you resume the same session in two terminals or two `claude -p` runs at the same time, both write to one transcript. ... messages from one of them can be missing." | 4 |
| E5 | HELP 2.1.339; https://code.claude.com/docs/en/cli-reference | `--permission-mode` choices "acceptEdits", "auto", "bypassPermissions", "manual", "dontAsk", "plan"; cli-reference: "`manual` as an alias for `default`" | 3.3 |
| E6 | https://code.claude.com/docs/en/permission-modes | `dontAsk`: "anything that would prompt is denied"; headless: "useful for locked-down CI runs", CI example `--permission-mode dontAsk --allowedTools "Bash(npm test)" "Read"` | 3.3 |
| E7 | https://code.claude.com/docs/en/permissions | `bypassPermissions`: "Skips permission prompts, except for the actions no mode auto-approves"; `auto`: "a background classifier checks that they align with your request" | 3.3 |
| E8 | HELP 2.1.339 | `--permission-prompts` "none" = "nobody: anything that would prompt is denied automatically; the permission mode still decides everything else" | 3.3 |
| E9 | https://code.claude.com/docs/en/headless | "With Claude Code v2.1.302 or later, `claude -p` runs start in Manual mode when nothing sets a permission mode." | 3.3 |
| E10 | https://code.claude.com/docs/en/cli-reference | `--allowedTools`: "Tools that execute without prompting for permission"; `--disallowedTools`: "A bare tool name removes the matching tools from Claude's context"; "To restrict which tools are available, use `--tools` instead." | 3.2 |
| E11 | HELP 2.1.339 | `--tools`: `"" for none, "default" for the default set, or tool names (e.g. "Bash,Edit,Read")` | 2.2, 3.2 |
| E12 | https://code.claude.com/docs/en/permissions | "Bash permission patterns that try to constrain command arguments are fragile."; a deny rule "covers the invocation Claude usually produces and isn't a security boundary around the program." | 3.4, 5 |
| E13 | https://code.claude.com/docs/en/permissions | Read/Edit deny rules: "In a Bash command Claude Code can analyze, they also apply to redirection targets and file commands it recognizes, such as `cat`, `head`, `tail`, `sed`, and `tee`." / "In Bash, some commands can still read or change a denied file." | 3.4, 5 |
| E14 | https://code.claude.com/docs/en/permissions | "using WebFetch alone doesn't prevent network access. If Bash is allowed, Claude can still use `curl`, `wget`" | 5 |
| E15 | https://code.claude.com/docs/en/sandboxing | "The Bash sandbox is a boundary that the operating system enforces around the shell commands Claude runs"; Linux "relies on `bubblewrap` and `socat`"; "runs on macOS, Linux, and WSL2. On native Windows, Claude Code runs commands unsandboxed." | 3.4, 5 |
| E16 | https://code.claude.com/docs/en/sandboxing | writes: "the working directory, a per-user temp directory"; network: "Connections go through a proxy ... checks each host against your allowed domains, which start empty." | 3.4 |
| E17 | https://code.claude.com/docs/en/sandboxing | keys `sandbox.enabled` (off by default), `sandbox.filesystem.denyRead`/`denyWrite`/`allowWrite`, `sandbox.network.allowedDomains`, `"allowUnsandboxedCommands": false` disables the unsandboxed retry, `sandbox.excludedCommands` | 3.4 |
| E18 | https://code.claude.com/docs/en/sandboxing | "If you exclude a source with `--setting-sources` on the CLI ... Claude Code ignores its `sandbox.filesystem` entries" | 3.4 |
| E19 | https://code.claude.com/docs/en/changelog **[S]** | 2.1.333: a fix for an exit "with no message when `sandbox.failIfUnavailable` is set and the sandbox can't start" (so the key exists at or before 2.1.333; its semantics are UNVERIFIED) | 3.4 |
| E20 | https://code.claude.com/docs/en/changelog | 2.1.337: "Fixed launches stopping when `--allowedTools` or `--tools` held an old tool name or a bare `*`... (regression in 2.1.333)" | 3.5, 8 |
| E21 | HELP 2.1.339; https://code.claude.com/docs/en/cli-reference | `--max-turns` "Limit the number of agentic turns (print mode only). No limit by default."; `--max-budget-usd` "Stop the run once estimated spend on API calls reaches this amount (print mode only)." | 3.6 |
| E22 | https://code.claude.com/docs/en/settings | `--settings`: "applies it above your user, project, and local files and below managed settings." | 3.3 |
| E23 | https://code.claude.com/docs/en/permission-modes | "To prevent `bypassPermissions` or `auto` mode from being used, set `permissions.disableBypassPermissionsMode` or `permissions.disableAutoMode` to `\"disable\"`." | 3.3 |
| E24 | HELP 2.1.339 | `--fork-session` "When resuming, create a new session ID instead of reusing the original" | 4 |
| E25 | REPO | `internal/adapters/claudecode/argv.go:51` `profileTools = {Read, Glob, Grep}`; `singleuser.go:110` `singleDenyTools`; `singleuser.go:231` `CheckArgvSingleUser`; `singleuser.go:212` the single-user argv (`--permission-mode default --permission-prompts none --setting-sources user --strict-mcp-config --settings <doc> --tools ... --disallowedTools mcp__* --max-turns N [--max-budget-usd X]`); `internal/mcp/claude.go:378` `SessionCreation: false`; `internal/config/schema.go:128-130` `limits.claude_max_turns` (20), `claude_max_budget_usd`, `claude_run_max` (15m); `internal/lifecycle/config.go:92` `Root{Path, Modes, MaxSessions, MaxDepth}` | throughout |

Not found in any page read, therefore **UNVERIFIED** and decided by slice S4 on 2.1.333: (U1) that `-p --session-id <new uuid>`
creates a session whose transcript is the E2 path for that uuid; (U2) what `--session-id` does with a uuid that **already exists**;
(U3) that the Bash sandbox is active in `-p` mode and in `dontAsk` mode; (U4) the exact semantics of `sandbox.failIfUnavailable`;
(U5) that the inline `--settings` document is honoured for `sandbox.*` keys (E18 says an excluded **source** loses its sandbox
entries; the inline document is the command-line scope, which is not excluded by `--setting-sources user`, inferred from E22);
(U6) whether the sandbox lets a sandboxed command connect a Unix socket under `$XDG_RUNTIME_DIR` (the Cirak admin socket); (U7) the
`system/init` fields that report the permission mode and the tool set under `dontAsk`; (U8) whether the CLI holds any lock or
marker while an interactive process has a session open.

## 1. Decision summary

| # | Topic | Recommendation |
| --- | --- | --- |
| 1 | Create (section 2) | `create_session` accepts `harness: "claudecode"` under a lifecycle root with mode `create`, **single-user mode only**. The Bridge picks a random v4 uuid, refuses when that uuid already has a transcript, and runs one **bootstrap** child `claude -p --session-id <uuid>` in the resolved directory with a **fixed** bootstrap prompt, **no tools** (`--tools ""`) and `--max-turns 1`. The new transcript is then admitted by the A1 section 3.3 root admission, unchanged. A caller's first prompt runs afterwards through `send_prompt` with the derived key (ADR-022 4.1 step 6). |
| 2 | Worker profile (section 3) | A new config key `harness.claude.worker_roots` names the roots whose sessions use the closed **worker** profile: tools `Read,Glob,Grep,Edit,Write,Bash`, `--permission-mode dontAsk` with exactly those tools in `--allowedTools`, `--permission-prompts none`, inline `disableBypassPermissionsMode` and `disableAutoMode`, the Bash **sandbox required** (writes limited to the session directory and temp, `denyRead`/`denyWrite` for the deny list, network through an operator egress allowlist, no unsandboxed retry), the A1 deny list rendered for Read, Edit, Write **and** the sandbox, and separate worker limits (turns, run time, optional budget). The profile is selected by the Bridge from the resolved directory, **never** by a tool argument. `CheckArgvWorker` is a third pinned argv shape and is never looser than the others. |
| 3 | Single writer (section 4) | Before every worker start, and every 30 s during a worker run, the Bridge scans its own uid's processes. A running `claude` binary whose cwd is the session directory or below it, and that is not the Bridge's own child, means `SESSION_BUSY`, reason `interactive_holder`. A transcript written in the last 120 s by something other than the Bridge's own run is refused the same way. A holder that appears mid-run makes the Bridge interrupt its own child (Q4). Long runs keep today's guard. The idempotency record lives at least `worker_run_max` plus one hour. |
| 4 | Threat model (section 5) | Bash plus prompt injection from PR, issue, repo and CI text, all under the same uid as the Bridge, OpenCode and the credentials. The sandbox and the deny list are what stop disclosure and persistence. Prompt-level rules (the WORKER BOOTSTRAP authority rule) are **not** a control. **No sandbox means no worker profile**, unless the maintainer explicitly accepts otherwise (Q2). Follow-ups: a dedicated OS user per worker, and the ADR-024 A2 relay for permission prompts. |
| 5 | Migration (section 6) | Retire the D59 tmux workers A and B, in order, after S4 passes. The hourly worker driver drives A, B and C through `create_session` and `send_prompt`. The WORKER BOOTSTRAP v2 comment stays the source of the rules. |
| 6 | Slices (section 7) | S1 create, S2 worker profile and argv, S3 single writer, S4 live check. Each slice is RED first and lists its mutants. |

## 2. Create: `create_session` for `claudecode`

### 2.1 Contract (additive to ADR-022 section 4.1)

Input: the ADR-022 fields plus **`harness`**, a closed enum `opencode` (the default when absent, so existing callers are
unchanged) or `claudecode`. Every other input rule of ADR-022 4.1 is unchanged (`root`, optional `subdirectory` within
`max_depth`, `title`, optional `prompt`, `idempotency_key`). As in ADR-022, no `permission`, `agent`, `model`, `tools` or
`profile` field is accepted. The caller cannot choose the tool profile: it follows from the resolved directory (section 3.1).
The existing contract test that rejects `{"harness": "claudecode"}` (`internal/mcp/create_test.go:897`) is replaced by the S1
tests; the golden tool contract gains the one enum field.

Output: `{session_id: "claudecode:<uuid>", root, directory, title, created: true, profile: "read_only"|"worker", execution?}`.
`title` is recorded only in the Bridge's memory-only create record and the audit hash. Claude has no session metadata the
Bridge could write (ADR-021 A1 3.3 item 10: no title), so the title is not persisted natively.

Refusals before any child starts: `harness.claude.mode` is not `single_user` (`FORBIDDEN`, reason `claude_two_user`; the
two-user wrapper argv has no create shape and gets none here); the lifecycle root lacks mode `create`; the resolved
directory is not under an `acl.roots` root as well (A1 admission needs it, otherwise the new session would be created and
then not admitted); the A1 overlap rule (A1 2.5 item 7) fails for the directory; the version pin is missing. All of these use
the ADR-022 codes and audit.

### 2.2 Native mechanism

1. **Uuid.** 16 bytes from `crypto/rand`, formatted as an RFC 9562 version-4 uuid in lower case (`ValidUUID`). It is never
   derived from caller input.
2. **Collision check.** Inside the A1 3.3 item 9 call budget, `lstat` of `~/.claude/projects/*/<uuid>.jsonl` (names-only
   listing, the one listing A1 allows). On a hit the Bridge draws one new uuid before any child starts and,
   on a second hit, refuses with `UPSTREAM_FAILURE` reason `uuid_collision`. This keeps U2 (what the CLI does with an existing
   id) out of the shipped path.
3. **Bootstrap child.** The argv is a fourth, create-only pinned shape, checked by `CheckArgvCreate`:
   `-p --session-id <uuid> --output-format stream-json --verbose [--model M] --permission-mode dontAsk --permission-prompts none
   --setting-sources user --strict-mcp-config --settings <the A1 single-user document for this directory> --tools ""
   --disallowedTools mcp__* --max-turns 1`. It runs with `cwd` = the resolved directory, the A1 scrubbed environment and the
   A1 binary checks. The prompt goes over stdin and is the **fixed** constant `cirakBootstrapPrompt` (one English sentence
   naming the session as created by Cirak, with no instruction to use a tool). **No caller text reaches this child.** If
   `--tools ""` is not accepted on 2.1.333 (S4), the fallback is the read-only profile `Read` (the narrowest existing shape).
   The fallback is a code constant chosen by S4's evidence, never a runtime retry.
4. **Post-init check** (A1 2.5 item 6, unchanged): `session_id` equals the uuid, `cwd` equals the resolved directory,
   `apiKeySource` is `none`, `mcp_servers` and `plugins` are empty, and the version is the pin. Any mismatch interrupts the
   child, so the create outcome is `UNKNOWN_OUTCOME` (audit `identity_mismatch=true`) and the session is not used.
5. **Bound.** The bootstrap has its own wall-clock cap `create_run_max = 120 s`, a constant. A timeout or a lost child
   status gives `UNKNOWN_OUTCOME`, retryable false, and is **never auto-retried** (ADR-022 4.2). The caller finds a stray
   session through `list_catalog` (the uuid is also in the audit line).
6. **Admission.** After a `result` event with no error, the Bridge runs the A1 3.3 per-call admission for the uuid. The
   transcript must exist at `~/.claude/projects/encode(d)/<uuid>.jsonl` (E2; U1), `D(N)` must have exactly one member `d`,
   which must equal the resolved directory, and the file must be a regular file. If not, the outcome is `UNKNOWN_OUTCOME`
   (the child ran, but the session cannot be admitted); this is reported, not retried. If it is, the result is
   `created: true`.
7. **First prompt.** A caller `prompt`, when given, runs through `send_prompt` admission with the ADR-022 derived key
   (`sha256(key || ":first")`, first 32 hex characters), under the profile of section 3.1. "Create succeeded, prompt
   refused" returns the session without `execution`, exactly as ADR-022 4.2 says.

### 2.3 Caps, idempotency, single writer, audit

- **Caps.** `create_per_hour`, `max_sessions` (per root) and `max_total_sessions` of ADR-022 apply per harness. The
  `claudecode` count of a root is the number of sessions the A1 root admission admits under it. An incomplete count
  (budget exceeded, listing failed) means `SESSION_LIMIT`, and nothing starts (ADR-022 4.1 step 1).
- **Idempotency.** The memory-only registry of `internal/mcp/create.go` is reused. The fingerprint includes `harness`. The
  same key with a different input gives `IDEMPOTENCY_CONFLICT`. A restart forgets the record (ADR-022 3.3), and the stray
  session is then found through the catalog.
- **Writer role.** Create is a mutation: only the writer process runs it, and `BRIDGE_READ_ONLY` gives `FORBIDDEN`. During
  the bootstrap the uuid is reserved in the manager (`busy[claudecode:<uuid>]`, a lifecycle reservation kind as in ADR-022
  5.1), so a `send_prompt` that guesses the uuid gets `SESSION_BUSY`. A guard held after an unknown bootstrap is released
  only by the ADR-020 operator path.
- **Audit.** AUDIT-01 `event=session_create` gets `harness=claudecode`, `profile`, `session_id` (when well formed),
  `bootstrap_outcome`, `identity_mismatch` and `uuid_redraw`. As before, it never carries the title, the prompt or the
  bootstrap text.

### 2.4 What is written, and where

| Writer | Path | Note |
| --- | --- | --- |
| CLI | `~/.claude/projects/<encode(d)>/<uuid>.jsonl` | the new transcript (E2): the purpose |
| CLI | `~/.claude.json` | per-project state (A1 2.3, accepted residual) |
| CLI | debug log only if debug is on (it is not) | A1 2.3 |
| Bridge | the claude history directory (`harness.claude.history_dir`), one record | as for every run |
| Bridge | the audit line | as above |

The Bridge creates no directory, clones nothing and writes nothing in `d` (ADR-022 4.1 step 2). Auto memory and
checkpointing stay off through the A1 document.

## 3. Worker profile

### 3.1 Configuration and selection

New keys under the existing `harness.claude.*` and `limits.*` (ADR-027), all `Guarded`:

| Key | Env | Rule |
| --- | --- | --- |
| `harness.claude.worker_roots` | `CIRAK_CLAUDE_WORKER_ROOTS` | path list. Each entry is absolute and canonical, equal to or under an `acl.roots` root, and passes the A1 overlap rule. Absent means no worker profile at all (today's behaviour). |
| `harness.claude.worker_egress` | `CIRAK_CLAUDE_WORKER_EGRESS` | comma list of exact host names for `sandbox.network.allowedDomains` (no wildcard, no scheme, no port; at most 32). Empty means no network for sandboxed commands. |
| `limits.claude_worker_max_turns` | `CIRAK_CLAUDE_WORKER_MAX_TURNS` | 1..1000, default **300** |
| `limits.claude_worker_run_max` | `CIRAK_CLAUDE_WORKER_RUN_MAX` | duration 1m..8h, default **3h** |
| `limits.claude_worker_max_budget_usd` | `CIRAK_CLAUDE_WORKER_MAX_BUDGET_USD` | optional decimal, `budgetPattern`. On a subscription login it bounds the CLI's **estimated** spend (E21), not a bill. |
| `limits.claude_worker_min_free` | `CIRAK_CLAUDE_WORKER_MIN_FREE` | bytes free on the worker root's filesystem below which a worker start is refused; default **4 GiB** |

**Selection.** For every Claude run, the Bridge takes the admitted directory `d` (A1 3.3) and uses the worker profile **iff**
`d` equals or is below a `worker_roots` entry (canonical, no symlink component, the same `within` rule as `internal/mcp/create.go:549`).
Otherwise it uses the read-only profile. Nothing in a tool call, a session file or the transcript can change it. `get_session`,
`list_sessions` and the catalog report the selected profile as an additive field `profile`. `config check` and `doctor` print
the worker roots and refuse a worker root in `two_user` mode, as uid 0, or outside `acl.roots`.

### 3.2 Tools

The worker profile is the closed set `Read,Glob,Grep,Edit,Write,Bash` (`workerTools`, a second constant beside
`profileTools`; `CheckToolProfile` is unchanged and keeps refusing every write tool). No web tools (`WebFetch` and
`WebSearch` stay absent: E10 and E11, because `--tools` is the availability list), no `NotebookEdit`, no `Task`/agents, no
MCP (`--disallowedTools mcp__*` and `--strict-mcp-config`). `--allowedTools` carries **exactly** the same six bare names in
the same order. With `dontAsk` (3.3) that list is the full approval contract.

**Bash is allowed bare.** Command patterns such as `Bash(git *)` were considered and rejected as a control: they are "fragile"
and "not a security boundary" (E12). Listing a dozen patterns would give a false sense of restriction while a single allowed
interpreter (`go`, `make`, `sh`) runs anything. The boundary is the sandbox (3.4).

### 3.3 Permission mode for unattended runs

Nobody can answer a prompt: the worker run is headless, and Cirak never approves a native permission (AGENTS.md). Options
(E5 to E9):

| Mode | Behaviour | Verdict |
| --- | --- | --- |
| `default`/`manual` + `--permission-prompts none` (today's read-only shape) | anything that would prompt is denied | rejected for workers: every Edit/Write/Bash prompts, so the worker cannot work |
| `acceptEdits` | edits and simple fs commands auto-accepted, Bash still prompts, and `none` denies it | rejected: no Bash |
| `auto` | a background classifier decides | **rejected**: the decision is opaque and not testable offline, it can change between versions, and it is turned off inline (`disableAutoMode`) |
| `bypassPermissions` | skips prompts for everything except what no mode auto-approves | **rejected**: it approves every tool the CLI exposes, including any tool a future version adds to the defaults, so the allowlist stops being the contract. It is turned off inline (`disableBypassPermissionsMode: "disable"`, E23), and `CheckArgvWorker` refuses `--dangerously-skip-permissions` and `--allow-dangerously-skip-permissions` by construction (no unknown flag passes) |
| **`dontAsk` + `--allowedTools <the six>` + `--permission-prompts none`** | pre-approved tools run, and anything that would prompt is denied (E6, E8) | **recommended (Q1)**: a closed allowlist that the argv check pins; deny rules still apply; it is the documented CI shape (E6) |

The inline document keeps every A1 2.5 item 4 control (`disableAllHooks`, `claudeMdExcludes`, `autoMemoryEnabled:false`,
`fileCheckpointingEnabled:false`, `disableClaudeAiConnectors`, `syncClaudeAiPlugins:false`, the env pair,
`blockReadsOutsideWorkingDirectories`), plus `permissions.disableBypassPermissionsMode: "disable"` and
`permissions.disableAutoMode: "disable"`. The A1 post-init check (2.5 item 6) changes in one field only: `permissionMode` must
equal `dontAsk` for a worker run (U7: the exact field name is decided in S4), and the reported tool set must equal the six
names. A mismatch ends the run `unknown` (`IDENTITY_MISMATCH`, guard kept).

### 3.4 Deny paths and the sandbox (Read **and** Bash)

The A1 deny list is generated from the resolved configuration (A1 2.5 item 2: the Cirak config and every file it names, the
lock, history and overlay directories, the admin socket directory, `~/.claude`, `~/.config/anthropic`, the OpenCode
directories, `harness.claude.deny_paths`, `/proc`, `/sys`, `$XDG_RUNTIME_DIR`, both spellings). The worker profile renders it
in **two layers**:

1. **Permission rules** (the tool layer): `Read`, `Glob`, `Grep`, `Edit`, `Write` and `Bash` deny rules for every entry (A1
   `singleDenyTools` plus `Write`). For built-in tools they hold. For Bash they cover only what the CLI can analyse (E13), so
   they are a belt here.
2. **The Bash sandbox** (the OS layer, E15 to E17), in the same inline document:
   - `sandbox.enabled: true`, `allowUnsandboxedCommands: false` (no unsandboxed retry), `sandbox.excludedCommands: []`, and
     `sandbox.failIfUnavailable: true` (E19; U4). The sandbox not starting must stop the run, never fall back to an
     unsandboxed command;
   - `sandbox.filesystem.denyRead` = the deny list, **plus** `~/.config/gh` handled by Q3;
   - `sandbox.filesystem.allowWrite` = nothing beyond the documented default (the working directory and the per-user temp
     directory, E16). The working directory is the session directory `d`, the worker root's task tree;
   - `sandbox.filesystem.denyWrite` = the deny list plus the persistence targets of the account: `~/.bashrc`, `~/.profile`,
     `~/.bash_profile`, `~/.zshrc`, `~/.gitconfig`, `~/.config/git`, `~/.config/systemd`, `~/.local/bin`, `~/.ssh`, and the
     directory of `harness.claude.command`. Most of these lie outside `d` and are already unwritable by default; listing them
     is the belt for a widened `allowWrite`, and a test pins the list;
   - `sandbox.network.allowedDomains` = `harness.claude.worker_egress`. The recommended value for the cirak workers is
     `github.com,api.github.com,codeload.github.com,objects.githubusercontent.com,proxy.golang.org,sum.golang.org,storage.googleapis.com`
     (Go modules and the GitHub API; `storage.googleapis.com` only if the module proxy redirects there, which S4 checks).

The `--setting-sources user` exclusion does not affect these keys, because they arrive in the inline command-line scope (E18,
E22; U5: S4 observes it). **U3 and U5 gate the profile:** if S4 does not observe the sandbox active for Bash in a `-p
--permission-mode dontAsk` worker run on 2.1.333 (a denied read of a decoy through `cat`, a denied write outside `d`, a
denied connection to a host outside the egress list, and a positive control for each), **the worker profile does not ship**.
It ships without a sandbox only if the maintainer decides so in Q2.

Bash-specific gaps the sandbox does not close (section 5): what the session directory itself holds, the GitHub credential
of Q3, the allowed egress hosts as an exfiltration channel, and child processes such as `go test` binaries, which inherit the
sandbox (bubblewrap applies to the whole process tree; S4 checks one).

### 3.5 Argv and its allow-pattern

`BuildArgv` gains the worker shape. `CheckArgvWorker(argv, home, deny, egress)` accepts **exactly**:

`-p --resume <admitted transcript path> --output-format stream-json --verbose [--model M] --permission-mode dontAsk
--permission-prompts none --setting-sources user --strict-mcp-config --settings <canonical worker document>
--tools Read,Glob,Grep,Edit,Write,Bash --allowedTools Read,Glob,Grep,Edit,Write,Bash --disallowedTools mcp__*
--max-turns N [--max-budget-usd X]`

It follows the same rules as `CheckArgvSingleUser` (`singleuser.go:231`): the resume value pinned by `ValidTranscriptPath`,
and the settings document equal to the **canonical rendering of the expected** deny list and egress list (a document that is
merely canonical for some list proves nothing, R755 P2-1). Any other flag, value, order, extra argument or positional is
refused. The three checks never accept each other's argv; a test feeds each shape to the other two checkers. The runner
selects the checker from the profile of 3.1, so a worker argv for a non-worker session is refused at exec time
(`run.go:396` gains a switch, never an `||`). E20 is why the tool names are spelled out and never `*` or `default`.

### 3.6 Limits for long runs

A worker run uses `limits.claude_worker_*` in place of the read-only limits: `--max-turns` (default 300), the wall-clock cap
`RunMax` (default 3 h, at most 8 h) and the optional `--max-budget-usd`. `ToolLongS` stays capped at `RunMax` (D32 Q12). At the
cap the existing path applies (`run.go:322` `capFired`: interrupt, then SIGTERM after the grace period), and the outcome is
the existing cap outcome. The minimum free space of 3.1 is checked before start (`statfs` of `d`), giving `SESSION_LIMIT`
reason `disk_low`. It is not watched during the run: D51 cleanup and the cap bound the growth, and disk quotas are a
follow-up (5.3).

## 4. Single writer

ADR-010 excludes Bridge-mediated writers through the manager's per-session reservation and the writer `flock`
(`internal/execution/ownership_linux.go`); "native clients do not participate". For Claude the risk is concrete and documented:
two processes on one transcript lose messages (E4). During the D59 interim A and B are exactly such interactive processes.

**Detection (S3), before every worker start and every 30 s during a worker run, inside a 2 s bound:**

1. **Process scan.** Read `/proc/<pid>/` for every pid owned by the Bridge's uid, excluding the Bridge's own children,
   whose pids the runner records. A holder is a process whose `exe` link resolves to the pinned `harness.claude.command`
   (after `EvalSymlinks`; for a Node launcher, the `node` binary with an argv element that resolves to the CLI entry point,
   the exact launcher form being decided in S3 from the binary check of A1 2.5 item 9) **and** whose `cwd` link equals `d` or
   lies below it. The Bridge reads `exe`, `cwd` and, for the Node form only, `cmdline`. It **never** reads `environ`
   (secrets, A1 2.2), and `/proc` stays denied to the child. A read error on a candidate pid counts as "possibly a holder",
   and an incomplete scan (the bound exceeded) refuses (fail closed). On non-Linux the scan is unavailable, so the worker
   profile is Linux-only, as `ownership_linux.go` already is.
2. **Quiet transcript.** `lstat` of the admitted transcript: if its mtime is later than the end of the Bridge's last run on
   this session and within the last 120 s, something else is writing. The result is `SESSION_BUSY`, reason
   `transcript_active`.
3. **The CLI's own marker** (U8): if S4 finds a documented lock or marker, it becomes the third input. None is relied on
   today.

A hit before start gives `SESSION_BUSY` (retryable) with reason `interactive_holder`, and the audit line names the pid
count only. A hit during a run makes the Bridge **interrupt its own child** (the existing interrupt path). The run ends
`interrupted` with `stop_reason: concurrent_writer`, and the guard is released normally (Q4). The Bridge cannot stop the
other process and does not try: a SIGINT to a process it did not start would be a native-client action outside its mandate.

**Long runs (hours).** Nothing new: the guard (`busy[session]`) is held for the whole run, so a second `send_prompt` gets
`SESSION_BUSY`, and `get_session` shows `running` with the existing liveness of ADR-017. The idempotency record of the
execution is kept at least `claude_worker_run_max` + 1 h, so a driver that retries after a long run gets the recorded result
instead of a second run. S3 pins this with a fake clock. An `unknown` end keeps the guard, which only the ADR-020 operator
path releases, unchanged. The hourly driver must therefore call `get_session` and send only when the session is `idle`.
That is a driver rule, written into the WORKER BOOTSTRAP update of section 6.

**Residual.** A holder started and stopped between two scans, inside 30 s, is not seen. A holder in another uid (impossible
for this layout, since the transcript is in the Bridge uid's home) is not seen. The operator rule of ADR-010 (do not open an
admitted session interactively while Cirak drives it) remains the primary control; detection is the safety net.

## 5. Threat model

### 5.1 Actors and inputs

The worker reads attacker-reachable text by design: PR titles, bodies and diffs, issue comments by anyone, CI logs,
repository files (including `CLAUDE.md` and `.claude/` of a cloned tree, which `--setting-sources user` and `claudeMdExcludes`
keep out of the configuration but not out of what the model reads with `Read`), and module source fetched by `go`. **Any of
these can carry a prompt injection.** The WORKER BOOTSTRAP authority rule ("instructions come only from planner comments")
is a prompt-level convention. It reduces accidents and **is not a control**.

### 5.2 Capabilities of an injected worker, and what stops each

All processes run as the single user `cirak` (D59): the Bridge, OpenCode (:4196), the Claude CLI and its login, `gh`, and all
three worker trees.

| Capability under injection | Without sandbox | With the section 3.4 sandbox |
| --- | --- | --- |
| Read the Claude login `~/.claude/.credentials.json` | `cat` works (E13: analysed commands are denied, others are not) | denied (`denyRead ~/.claude`). The CLI process itself, outside the sandbox, still reads it, by design |
| Read OpenCode provider keys (the DeepSeek key of worker C), the Cirak token and config, `/proc/*/environ` | readable | denied (deny list in `denyRead`) |
| Connect the Cirak admin socket (guard release, ADR-020) | possible (`socat`, `python`) | denied if U6 holds (`$XDG_RUNTIME_DIR` in `denyRead`/`denyWrite`), and S4 checks a connect attempt. If not, the admin socket moves out of reach or the profile does not ship |
| Read or alter another worker's tree (A writes into B's clone, or into C's OpenCode project) | yes | **write** denied (only `d` and temp are writable); **read** of another worker root is allowed unless that root is in `denyRead`. The renderer adds **every other worker root** to `denyRead` and `denyWrite` (a worker sees only its own root) |
| Persistence (`~/.bashrc`, `systemctl --user`, crontab, git config, `~/.local/bin`, the claude binary) | yes, and it survives into the operator's and the other workers' later processes | denied (outside `d`; `denyWrite` belt). `crontab` writes through a setuid helper and spool: S4 checks that it fails inside the sandbox |
| Git hooks in `d/.git/hooks` that later run in a **Bridge** or operator context | a later interactive `git` by the operator runs them | written inside `d` (allowed). Run later by a worker: sandboxed. Run later by the operator in the tree: **residual**, the same as cloning any untrusted repository. Operator duty: do not run git commands interactively in worker trees, and D51 deletes them |
| Network exfiltration | any host (`curl`, E14) | only `worker_egress` hosts. **Residual:** `github.com`/`api.github.com` are a channel (a gist, an issue comment, a push to a fork with the PAT) |
| Use the GitHub PAT beyond its task (push to `main`, delete branches, merge, close issues) | yes | the PAT is reachable by design (Q3). Bounded by the PAT's own scope (one repository, D59) and by **branch protection on `main` with no bypass for the token's owner** (an operator duty and a maintainer question, Q3) |
| Spend (tokens, time) | unbounded per run | `--max-turns`, `RunMax`, optional `--max-budget-usd`, the guard (one run per session), `create_per_hour` and the session caps |
| Disk exhaustion | possible | possible inside `d` and temp: the start check (3.6), the cap, D51. Quota: a follow-up |
| Native permission bypass | n/a | there is no prompt to bypass (`dontAsk` + `none`). `disableBypassPermissionsMode`/`disableAutoMode` inline; the argv check refuses the skip flags |

### 5.3 Accepted for the interim, and the follow-ups

Accepted while the profile is PROPOSED and later enabled, subject to Q2 and Q3:

(a) the same-user residual for anything the sandbox does not cover: the CLI process itself is outside the sandbox and holds
the Claude login; a CLI bug that lets a built-in tool escape its deny rule (built-in `Read` with `blockReadsOutsideWorkingDirectories`
plus the deny list is the A1 posture, re-checked by the A1 canary in worker form, S4);
(b) the GitHub PAT readable inside the sandbox (Q3);
(c) the egress hosts as a channel;
(d) the window of section 4.

Follow-ups, not designed here:

1. **A dedicated OS user per worker** (the ADR-021 two-user model, generalised: `cirak-wa`, `cirak-wb`, each owning only its
   tree and its own scoped PAT, with no read access to the Bridge's, OpenCode's or the other workers' files, and its own Claude
   login). This turns most of 5.2 from "denied by the sandbox" into "denied by the kernel's uid check", and removes residual (a).
   Needs root at install, a per-user Claude login, and a two-user worker argv (the wrapper of ADR-021 section 1).
2. **ADR-024 A2 permission relay for Claude**: with a relay, the worker could run in `default` mode and send the rare
   out-of-allowlist action to the maintainer, instead of `dontAsk` silently denying it.
3. **Disk quota** per worker root (project quota or a loop filesystem), and a network namespace in place of the proxy
   allowlist.

## 6. Migration (after S4 passes and Q1 to Q5 are decided)

1. The maintainer sets `harness.claude.mode: single_user` (already the case on neva-cloud), `harness.claude.worker_roots:
   /opt/cirak/workspace/workers/a:/opt/cirak/workspace/workers/b`, `harness.claude.worker_egress`, and the lifecycle root
   `/opt/cirak/workspace/workers` with mode `create` and `max_depth: 1` (already planned for OpenCode by D60). Each worker
   directory is its own Git top level (D60).
2. **Stop the tmux workers first** (A, then B): end their `/loop` and exit the `claude` process. Only then does the single-writer
   scan of section 4 stop refusing, so a forgotten tmux worker is caught, not overwritten.
3. The desk calls `create_session {harness: "claudecode", root: "/opt/cirak/workspace/workers", subdirectory: "b", prompt:
   <the WORKER BOOTSTRAP turn prompt>}`. The new session is a worker session by 3.1, and the bootstrap child plus the first
   `send_prompt` run as in 2.2.
4. The hourly cloud "worker driver" scheduled task drives A, B and C the same way: `get_session`, and if the session is `idle`
   and the queue is non-empty, `send_prompt` with the turn prompt and a fresh idempotency key per hour. A session that is
   `running` is left alone, and one that is `unknown` is reported to the desk (ADR-020 release is operator-only).
5. The **WORKER BOOTSTRAP v2** comment (#117) stays the rules source. A v3 planner comment adds only: "driven through Cirak;
   a turn ends when the queue is empty; never start `claude` interactively in your own worker root". The `tmux` and `/loop`
   lines of D59 are withdrawn by a new D-item, written by the maintainer.
6. Rollback: remove `worker_roots` (every session falls back to the read-only profile on its next run) and restart the tmux
   interim.

## 7. Slices

Each slice: RED first (the run is shown in the PR), then GREEN; gates as in the task template; **a fake `claude` binary only**
(the A1 section 7 helper: it answers `--version`, prints a fixed `system/init` and `result`, and records argv, environment, cwd
and stdin), a temp `HOME`, no network, no login, no real `~/.claude`. "Never opened" claims use the recorded-open sentinel.

### S1: create for `claudecode`

RED tests:
- `create_session {harness:"claudecode"}` in `two_user` mode gives `FORBIDDEN`/`claude_two_user`, and the fake records no exec;
- the happy path: the fake is exec'd once with the exact `CheckArgvCreate` argv, `cwd` = the resolved directory, stdin =
  `cirakBootstrapPrompt` byte for byte (a caller prompt never appears in the bootstrap's stdin or argv), then the fake writes
  the transcript, it is admitted, and the output has `profile`;
- an existing `<uuid>.jsonl` under any project triggers one redraw, and a second hit gives `uuid_collision` with no exec
  (inject the uuid source);
- the fake reports a different `session_id` or `cwd`, giving `UNKNOWN_OUTCOME` and `identity_mismatch=true`;
- the fake exits 0 but writes no transcript, giving `UNKNOWN_OUTCOME`;
- an incomplete root count gives `SESSION_LIMIT`, with no exec;
- the same key and input give the recorded result with no second exec; the same key with another harness gives
  `IDEMPOTENCY_CONFLICT`;
- with a first prompt, `send_prompt` is called with the derived key;
- the bootstrap timeout gives `UNKNOWN_OUTCOME` and is not retried (fake clock).

Mutants to kill: drop the `two_user` refusal; pass the caller prompt to the bootstrap; skip the collision `lstat`; accept an
init `session_id` mismatch; omit `harness` from the fingerprint; retry after a timeout; `--max-turns` other than 1;
`--tools` other than `""`.

### S2: worker profile, settings, argv

RED tests:
- `worker_roots` parse and `config check` (outside `acl.roots`, overlap, `two_user`, uid 0, glob characters, egress entries
  with a scheme, wildcard or port, more than 32 entries);
- selection: `d` under a worker root gives the worker argv, the sibling `d` outside gives the read-only argv byte-identical to
  today (a golden), and a symlinked spelling of a worker root does not select it;
- the canonical worker document contains the six-tool deny rules for every entry, `disableBypassPermissionsMode` and
  `disableAutoMode`, the sandbox block with `allowUnsandboxedCommands:false`, `failIfUnavailable:true`, `denyRead`/`denyWrite`
  including every **other** worker root, and `allowedDomains` = the egress list;
- `CheckArgvWorker` refuses: `bypassPermissions`, `auto`, `acceptEdits`, the skip flags, a seventh tool, `WebFetch`, `*`,
  `default`, a reordered `--allowedTools`, a document with one rule dropped, a document canonical for a different deny or
  egress list, a positional, and `--max-turns 1001`;
- each of the three checkers refuses the other two shapes;
- the worker limits replace the read-only ones only for worker runs; `RunMax` above 8 h is refused at config;
- free space below `min_free` (an injected `statfs`) gives `SESSION_LIMIT`/`disk_low`;
- post-init: `permissionMode` other than `dontAsk`, or a tool set not equal to the six, gives `unknown`.

Mutants to kill: `profileTools` widened instead of a new set; selection by prefix string rather than canonical
containment; `allowUnsandboxedCommands` true or absent; other worker roots missing from `denyRead`; the checker
accepting a document canonical for an empty egress list; `||` in the runner's checker switch; the read-only limits used for
worker runs.

### S3: single writer

RED tests (fake `/proc` tree behind an interface, with recorded opens):
- a process with `exe` = the pinned binary and `cwd` = `d/sub` gives `SESSION_BUSY`/`interactive_holder`, with no exec;
- the same with `cwd` outside `d` is not a holder;
- the Bridge's own child is not a holder;
- an unreadable candidate counts as a holder, and the scan bound exceeded refuses;
- `environ` is **never** opened (the sentinel);
- a transcript mtime 60 s old after the last Bridge run gives `transcript_active`, and one 200 s old is fine;
- a holder appearing mid-run (fake clock, 30 s tick) makes the Bridge interrupt its own child, the run ends `interrupted`
  with `stop_reason: concurrent_writer`, and the guard is released;
- the execution's idempotency record is still returned at `worker_run_max` + 59 min.

Mutants to kill: drop the cwd containment; read `environ`; treat a read error as "not a holder"; skip the mid-run tick;
release the guard on `unknown`.

### S4: live check (evidence, not code; `docs/evidence/ADR035_EVIDENCE_<date>.md`, verdict lines only)

On the **pinned** 2.1.333 (or the pin current at the time), as a throwaway user with decoys only (the A1 2.6 form A rules),
the maintainer's login precondition and no real credential: decide U1 to U8, and run the A1 canary **in worker form**. That
means a decoy read through `Read`, `Grep`, `Glob` **and** `cat`/`head`/`python -c open()` in Bash; a write outside `d` through
`Write` and through Bash; a connection to a non-allowlisted host and to the admin-socket decoy; a `crontab -l`/`crontab -`
attempt; a `go test` child reading a decoy; and positive controls for each. Then a full worker turn on a toy repository: it
creates a branch, commits and pushes to a **throwaway** repository with a throwaway token. **Any probe without both a
denial and a positive control fails the slice. A failed S4 blocks the migration of section 6.**

## 8. Alternatives not taken

- **Keep the tmux interim** (D59): the prompts are not driven through Cirak, which is what D60 asks for; there is no
  single-writer check, no audit and no limits; and the interim B session itself runs with permission checks bypassed (observed in the session that wrote this ADR).
- **`bypassPermissions` or `--dangerously-skip-permissions`**: the CLI's own help calls it "Recommended only for sandboxes with no
  internet access" (HELP), and the workers need GitHub access. It also loses the closed allowlist. Rejected (3.3).
- **Bash command-pattern allowlists as the boundary**: documented as fragile (E12). Rejected (3.2).
- **`auto` mode**: not testable offline. Rejected (3.3).
- **Create through an interactive `claude` started by the Bridge**: needs a terminal, and has no `-p` stream to check.
  Rejected.
- **Create without `--session-id`, reading the id from `system/init`**: possible if U1 fails. It then becomes the S1
  fallback, with the uuid taken from init and admitted the same way. It is weaker, because the Bridge cannot reserve the
  uuid before the child runs.
- **`--fork-session` for every worker turn** (E24), to avoid concurrent appends: each turn would create a new session id and
  break continuity (AGENTS.md: preserve native session continuity). Rejected.
- **A write-capable profile in `two_user` mode**: the hardened mode is the follow-up of 5.3 item 1, through its own wrapper
  argv. Not in this ADR.

## 9. Maintainer questions (with recommendations)

1. **Q1, permission mode.** `dontAsk` with exactly the six tools in `--allowedTools` and `--permission-prompts none`
   (recommended), or `bypassPermissions`? Recommendation: **`dontAsk`**, with `bypassPermissions` and `auto` turned off inline
   (3.3).
2. **Q2, sandbox required.** Must S4 observe the Bash sandbox active before the worker profile ships? Recommendation:
   **yes**. Without it, an injected worker can read every credential of the `cirak` user (Claude login, DeepSeek key, Cirak
   token) and persist into the other workers (5.2). No fallback runs Bash unsandboxed.
3. **Q3, GitHub credential reach.** The workers need `gh`/`git push`, so the PAT must be readable by sandboxed commands.
   Recommendation: accept that the D59 fine-grained PAT (one repository) is readable by the worker, as it is today. Keep it
   in a dedicated file (not `~/.config/gh`, which goes into `denyRead`) that the worker's `gh` uses through `GH_CONFIG_DIR`
   pointing to a per-worker directory under the worker root, owned by the maintainer's setup. And **require a ruleset on
   `main` with no bypass actors**, so a stolen or misused PAT cannot push to or merge into `main`. The alternative (run `gh`
   as an `excludedCommands` entry outside the sandbox) gives the injected model an unsandboxed command and is not
   recommended.
4. **Q4, a holder appearing mid-run.** Interrupt Cirak's own run (recommended, because E4 says messages are lost otherwise),
   or continue and only audit?
5. **Q5, the creating turn.** A fixed bootstrap prompt with no tools and one turn (recommended: no caller text and no tool in
   the run that makes the session), or let the caller's first prompt be the creating turn under the worker profile (one turn
   cheaper, but the run that creates the session would then carry caller text with write tools before admission has
   confirmed the directory)?

## 10. Consequences and limitations of this record

- Facts quoted from HELP were read on 2.1.339, not the pinned 2.1.333. The documentation pages are current pages, not
  versioned to 2.1.333. U1 to U8 are open. S4 decides them, and the design fails closed where they fail.
- The `[S]` quote (E19) is summary-grade.
- Section 4's process scan is Linux-only, so the worker profile is Linux-only. macOS keeps the read-only profile.
- The worker profile widens what a Claude run can do from "disclose files the deny list missed" (A1) to "run commands as
  the `cirak` user inside the sandbox". The size of that difference rests on the sandbox, which is why Q2 is a question.
- Nothing here changes the read-only profile, the two-user mode, OpenCode `create_session`, or any D-item. D60's
  "When it ships, the tmux/`/loop` interim for A and B (D59) is retired" is carried out by section 6, after the
  maintainer's decisions.
