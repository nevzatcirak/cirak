# ADR-035: Claude worker profile (create and drive write-capable Claude Code sessions through Cirak)

Date: 2026-12-08. Status: **ACCEPTED (D61, 2026-12-09)**. Accepting it writes no code and changes no default: nothing in it is
enabled until its slices are merged, and the worker profile ships only after S4 passes in full (section 9, Q2 and Q10). It was written for maintainer decision **D60**
(2026-12-08, issue #117): "Chat must start and drive ALL worker sessions through Cirak, OpenCode and Claude Code". It replaces
the interim of **D59**, where Claude workers A and B run interactively in `tmux` with the native `/loop`, once it ships.

**Revision 2 (2026-12-08, task #987)** answers review #982 (A, FAIL: 3 × P1, 5 × P2, 6 × P3). Its changes:
- **Write scope:** the built-in `Edit`/`Write` allow rules are scoped to the session directory. The persistence targets and the other worker roots are rendered as `Edit`/`Write` deny rules too (3.2, 3.4).
- **New threat:** planner-instruction forgery through the worker's GitHub token (5.1, Q6, left open).
- **User-scope settings:** they can widen the inline document. The options are in 3.4 item 4; the choice is Q7, left open. Scalar sandbox switches are pinned inline.
- **Reads:** the whole home and workspace are read-denied to sandboxed commands and re-allowed narrowly (3.4).
- **Egress:** a narrower default list, with the attacker-token channel and domain fronting stated (3.4, Q8).
- **Q3 reworked:** an explicit worker environment entry, the token kept outside `d`, approval by another identity, no Workflows/Administration permission, and tag/release protection.
- **Holder scan:** widened to every installed `claude` and to related cwds (4).
- **UNVERIFIED items:** every one now has a "does not ship" outcome (0, 7 S4).
- The six P3s.

The status stays **PROPOSED**. Maintainer questions Q6 to Q10 are new.

**Revision 3 (2026-12-08, task #990)** answers the delta re-review #989 (A, PASS-WITH-NITS: 1 × P2, 7 × P3). Its changes:
- **Forgery by editing:** an injected worker can edit existing planner bodies and comments, not only post new ones (5.1).
  Q6 gains a last-editor check and a signed-instruction option; who can edit issue bodies is UNVERIFIED (U15).
- **Path characters:** a closed character set for worker roots and `d`, the same rule as deny entries plus no space;
  `--allowedTools` splitting is undocumented (U13).
- **Symlink-escape probe** added to S4 (E35).
- **`git push` under `denyRead ~/`:** git identity and credential helper through `GIT_CONFIG_GLOBAL`. The worker's own
  `.gh` directory is a named exception to `O`. S4 gets a positive control.
- **Q3 approval** must be the maintainer's, as code owner.
- **Short temp paths** under `/tmp`, because of the unix-socket path limit; U11 reconciled.
- **Stale text fixed:**
  - §5.2 admin socket;
  - "the six" in Q1 and §3.3;
  - `CLAUDE_CONFIG_DIR` in the closed environment;
  - the config root in §2;
  - the per-worker config directory added to the deny list;
  - an S2 test for Q9.
- **Q7 (b):** `allowManagedPermissionRulesOnly` drops `--allowedTools` rules (E36). The consequence is stated, and U14 is
  for the inline document.
The status stays **PROPOSED**. Q1 to Q10 stay open.

**Acceptance (2026-12-09, task #994).** The maintainer answered every question of section 9 with its recommendation in
**D61** (https://github.com/nevzatcirak/cirak/issues/117#issuecomment-7545101447):
- Q6: option (a), a separate machine user or GitHub App, with U15 settled first;
- Q7: option (a), a per-worker `CLAUDE_CONFIG_DIR` and login;
- Q10: accepted, gated on a full S4.
Only these parts changed:
- this header and the acceptance note;
- section 9 (answers recorded);
- the "Settings scopes" recommendation of 3.4 (now the decision);
- section 6 (its preconditions);
- section 7 (slice adjustments for Q6, Q7 and Q10, and the S1 as-built scope).
The design text is otherwise unchanged.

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
| E19 | https://code.claude.com/docs/en/sandboxing | by default a sandbox that cannot start "runs commands without sandboxing"; "To make Claude Code exit at startup instead, set `sandbox.failIfUnavailable` to `true`." (The 2.1.333 changelog **[S]** also names a fix to this key, so it exists at the pin.) | 3.4 |
| E20 | https://code.claude.com/docs/en/changelog | 2.1.337: "Fixed launches stopping when `--allowedTools` or `--tools` held an old tool name or a bare `*`... (regression in 2.1.333)" | 3.5, 8 |
| E21 | HELP 2.1.339; https://code.claude.com/docs/en/cli-reference | `--max-turns` "Limit the number of agentic turns (print mode only). No limit by default."; `--max-budget-usd` "Stop the run once estimated spend on API calls reaches this amount (print mode only)." | 3.6 |
| E22 | https://code.claude.com/docs/en/settings | `--settings`: "applies it above your user, project, and local files and below managed settings." | 3.3 |
| E23 | https://code.claude.com/docs/en/permissions | "To prevent `bypassPermissions` or `auto` mode from being used, set `permissions.disableBypassPermissionsMode` or `permissions.disableAutoMode` to `\"disable\"`." | 3.3 |
| E24 | HELP 2.1.339 | `--fork-session` "When resuming, create a new session ID instead of reusing the original" | 4 |
| E26 | https://code.claude.com/docs/en/permissions | to pre-approve paths outside the working directories, "write the bare name of each tool you want, such as `Edit` or `Read`"; protected paths: "writes to protected paths such as `.git` and `.claude`" | 3.2 |
| E27 | https://code.claude.com/docs/en/sandboxing | Read and Edit rules "use `//path` for absolute and `/path` for project-relative" | 3.2 |
| E28 | https://code.claude.com/docs/en/settings ; https://code.claude.com/docs/en/sandboxing | "Claude Code combines the lists instead of picking one, so each file can add entries without removing another file's."; for the sandbox: "Claude Code merges them, combining the paths rather than replacing one scope's array with another's." | 3.4 |
| E29 | https://code.claude.com/docs/en/server-managed-settings | `allowManagedPermissionRulesOnly` "restricts permission rules to those defined in managed settings"; "A handful of keys are only read from managed settings and have no effect when placed in user or project settings files." | 3.4 |
| E30 | https://code.claude.com/docs/en/env-vars ; https://code.claude.com/docs/en/settings | `CLAUDE_CONFIG_DIR`: "Override the configuration directory (default: `~/.claude`). All settings, session history, and plugins are stored under this path." | 3.4 |
| E31 | https://code.claude.com/docs/en/sandboxing | "The seccomp filter is optional and adds Unix domain socket blocking." / "Install it with `npm install -g @anthropic-ai/sandbox-runtime` if it is missing."; `allowAllUnixSockets` "opens every Unix socket to sandboxed commands" | 3.4, 5 |
| E32 | https://code.claude.com/docs/en/sandboxing | default reads: "Most of the machine, including credential files such as `~/.ssh` and `~/.aws/credentials`"; "When read rules overlap, the rule with the narrower path applies" (example `"denyRead": ["~/"]`, `"allowRead": ["~/projects"]`) | 3.4 |
| E33 | https://code.claude.com/docs/en/sandboxing | "A per-user temp directory is writable inside the sandbox by default, alongside the working directory." (location and sharing across sessions not stated); **[S]** the proxy "makes its allow decision from the client-supplied hostname without inspecting TLS", so "domain fronting" is possible | 3.4, 5 |
| E34 | https://code.claude.com/docs/en/permission-modes | `dontAsk`: "anything that would prompt is denied, though a mod you installed can still approve some of those calls" | 3.3 |
| E35 | https://code.claude.com/docs/en/permissions | symlinks: "Allow rules: apply only when both the requested path and the file it resolves to match." / "Deny rules: apply when either the requested path or the file it resolves to matches." | 3.2, 7 S4 |
| E36 | https://code.claude.com/docs/en/managed-settings | `allowManagedPermissionRulesOnly`: "Makes managed settings the only settings source of permission rules."; example: "makes Claude Code ignore permission rules from user, project, and local files and from `--allowedTools`" | 3.4 |
| E37 | https://code.claude.com/docs/en/cli-reference ; https://code.claude.com/docs/en/settings | `--allowedTools` example `"Bash(git log *)" "Bash(git diff *)" "Read"` (space-separated, quoted; the separator is not stated); rules "must end at the closing \")\"; parentheses inside the content are literal" (from a sample error message) | 3.5 |
| E25 | REPO | `internal/adapters/claudecode/argv.go:51` `profileTools = {Read, Glob, Grep}`; `singleuser.go:110` `singleDenyTools`; `singleuser.go:231` `CheckArgvSingleUser`; `singleuser.go:212` the single-user argv (`--permission-mode default --permission-prompts none --setting-sources user --strict-mcp-config --settings <doc> --tools ... --disallowedTools mcp__* --max-turns N [--max-budget-usd X]`); `internal/mcp/claude.go:378` `SessionCreation: false`; `internal/config/schema.go:128-130` `limits.claude_max_turns` (20), `claude_max_budget_usd`, `claude_run_max` (15m); `internal/lifecycle/config.go:92` `Root{Path, Modes, MaxSessions, MaxDepth}` | throughout |

Not found in any page read, therefore **UNVERIFIED** and decided by slice S4 on 2.1.333: (U1) that `-p --session-id <new uuid>`
creates a session whose transcript is the E2 path for that uuid; (U2) what `--session-id` does with a uuid that **already exists**;
(U3) that the Bash sandbox is active in `-p` mode and in `dontAsk` mode; (U4) the exact semantics of `sandbox.failIfUnavailable`;
(U5) that the inline `--settings` document is honoured for `sandbox.*` keys (E18 says an excluded **source** loses its sandbox
entries; the inline document is the command-line scope, which is not excluded by `--setting-sources user`, inferred from E22);
(U6) whether the sandbox lets a sandboxed command connect a Unix socket under `$XDG_RUNTIME_DIR` (the Cirak admin socket); (U7) the
`system/init` fields that report the permission mode and the tool set under `dontAsk`; (U8) whether the CLI holds any lock or
marker while an interactive process has a session open; (U9) whether an `Edit(//<d>/**)` allow rule also covers the `Write`
tool, or `Write(//<d>/**)` must be rendered as well (3.2); (U10) how the inline `sandbox.excludedCommands: []` combines with a
user-scope list (E28 says arrays merge, so it is assumed **not** to reset; 3.4 item 4); (U11) where the per-user temp
directory is and whether all workers of one OS user share it (E33); (U12) whether the seccomp helper (E31) is present and
active for a `-p` run, and how a run can tell; (U13) how `--allowedTools` splits one comma-joined value that holds
`Edit(//<d>/**)` (E37: the documented example uses separate quoted arguments, and no separator is stated); (U14) whether
`allowManagedPermissionRulesOnly` also discards permission rules in the inline `--settings` document (E36 names files and
`--allowedTools` only; only if Q7 chooses (b)); (U15) **a GitHub fact, not a CLI fact:** whether a write-capable identity
other than the maintainer can edit issue bodies and issue comments that the maintainer wrote (to settle before Q6 option
(a) is chosen).

**Gating rule.** Each U-item has a stated outcome if S4 finds it false, and **every such outcome is "the worker profile (or
the create path, for U1/U2) does not ship"**, unless a named fallback below covers it:
- U1: the S1 fallback of section 8 (the uuid read from `system/init`).
- U2: avoided by design (collision check).
- U8: the scan of section 4 without a marker.
- U9: render `Write(//<d>/**)` too.
- U11: a short per-worker temp directory under `/tmp` (3.4 item 6). The sandbox's own temp directory, if shared, stays a
  stated residual.
- U13: pass each `--allowedTools` rule as its own argument, the documented shape (E37). `CheckArgvWorker` pins whichever
  form S4 shows.
- U14: not needed unless Q7 is (b). If (b) is chosen and U14 is true, see 3.4 "Settings scopes".
- U15: Q6 stays open until it is settled. It gates the migration, not S1 to S3.
- U3, U4, U5, U6/U12, U7 and U10 have **no** fallback.

## 1. Decision summary

| # | Topic | Recommendation |
| --- | --- | --- |
| 1 | Create (section 2) | `create_session` accepts `harness: "claudecode"` under a lifecycle root with mode `create`, **single-user mode only**. The Bridge picks a random v4 uuid, refuses when that uuid already has a transcript, and runs one **bootstrap** child `claude -p --session-id <uuid>` in the resolved directory with a **fixed** bootstrap prompt, **no tools** (`--tools ""`) and `--max-turns 1`. The new transcript is then admitted by the A1 section 3.3 root admission, unchanged. A caller's first prompt runs afterwards through `send_prompt` with the derived key (ADR-022 4.1 step 6). |
| 2 | Worker profile (section 3) | A new config key `harness.claude.worker_roots` names the roots whose sessions use the closed **worker** profile. It has: tools `Read,Glob,Grep,Edit,Write,Bash`; `--permission-mode dontAsk`, with `--allowedTools` = `Read,Glob,Grep,Bash` plus `Edit`/`Write` **scoped to the session directory** `d` (never bare); `--permission-prompts none`; inline `disableBypassPermissionsMode` and `disableAutoMode`. The **sandbox is required**: reads of the whole home and workspace denied and `d` re-allowed, writes only in `d` and a per-worker temp, the deny list plus the persistence targets plus the other worker roots denied in **both** the permission rules and the sandbox, an operator egress allowlist, no unsandboxed retry, the seccomp socket filter required, and the weakening switches pinned off. Separate worker limits (turns, run time, optional budget). The **user settings scope can widen** the inline document (arrays merge), so the profile does not ship until Q7 chooses how to close that. The Bridge selects the profile from the resolved directory, **never** from a tool argument. `CheckArgvWorker` is one of four pinned argv shapes and is never looser than the others. |
| 3 | Single writer (section 4) | Before every worker start, and every 30 s during a worker run, the Bridge scans its own uid's processes. Any `claude` process (any installed version) whose cwd is the session directory, below it or above it, and that is not the Bridge's own child, means `SESSION_BUSY`, reason `interactive_holder`. A transcript written in the last 120 s by something other than the Bridge's own run is refused the same way. A holder that appears mid-run makes the Bridge interrupt its own child (Q4). Long runs keep today's guard. The idempotency record lives at least `worker_run_max` plus one hour. |
| 4 | Threat model (section 5) | Bash plus prompt injection from PR, issue, repo and CI text, all under the same uid as the Bridge, OpenCode and the credentials. The remote MCP caller is an actor too. The sandbox and the deny list are what stop disclosure and persistence. Prompt-level rules (the WORKER BOOTSTRAP authority rule) are **not** a control. Because the worker's GitHub token speaks as the maintainer, an injected worker can **forge planner instructions** for the other workers. This is an open maintainer question (Q6), and the migration waits for it. **No sandbox means no worker profile**, unless the maintainer explicitly accepts otherwise (Q2). Follow-ups: a dedicated OS user per worker, and the ADR-024 A2 relay for permission prompts. |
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

**Config root.** Every `~/.claude` path in this section (the collision check, the admission and the transcript location of
2.4) means **the Claude configuration directory of the run**:
- `~/.claude` for a read-only root;
- for a worker root, `~/.claude` too, unless Q7 chooses option (a). In that case it is that worker's
  `CLAUDE_CONFIG_DIR` (3.4), and the bootstrap child of 2.2 item 3 runs with the same `CLAUDE_CONFIG_DIR`. The session is
  then created where its later worker runs look for it.
The Bridge derives the directory from the selected root, never from caller input. It is one value per worker root, so
the collision check and the admission read one `projects` tree.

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
MCP (`--disallowedTools mcp__*` and `--strict-mcp-config`). With `dontAsk` (3.3), `--allowedTools` is the full approval
contract, and it is **not** six bare names:

`--allowedTools Read,Glob,Grep,Bash,Edit(//<d>/**),Write(//<d>/**)`

A bare `Edit` or `Write` allow rule pre-approves paths **outside** the working directory: that is how the permissions page
tells the reader to pre-approve outside paths (E26). The sandbox confines shell commands only, so a bare rule would let the
built-in tools write `~/.config/systemd/user/*`, `~/.local/bin`, `~/.ssh/authorized_keys`, the `claude` binary's directory or
another worker's clone. The scoped rules use the documented absolute form `//path` (E27). With `dontAsk`, an edit outside
`d` is then **denied** (it would prompt). U9 decides whether the `Edit(...)` rule already covers `Write`; the argv carries both
until S4 shows one is redundant.

**A closed character set for `d`.** The scoped rules embed `d` in a rule string and in a comma-joined argv value.
`validSettingsPath` (`argv.go:88`) refuses glob, quote and control characters, but it allows commas, spaces and
parentheses. The deny entries already refuse `(),` (`singleuser.go:123`). A worker root and every `d` below it must
match `^/[A-Za-z0-9._/-]+$`: the deny-entry rule, and no space. The check runs in two places:
- `config check` and the start check refuse a worker root outside the set;
- selection refuses a run whose `d` is outside the set, with `INVALID_INPUT` reason `worker_path_charset`. It is never a
  silent fall back to the read-only profile.
How `--allowedTools` splits its value is not documented (U13, E37).

**Symlinks.** An allow rule applies only when both the requested path and the file it resolves to match. A deny rule
applies when either matches (E35). So a link that Bash creates inside `d` and points outside does not open a built-in
`Write` to the target. S4 probe (a) confirms this on the pin.

Writes to protected paths such as `.git` and `.claude` inside `d` also stay denied (E26: they always prompt). git
writes go through Bash, which is sandboxed.

`Read`, `Glob` and `Grep` stay bare: reads outside `d` are limited by `blockReadsOutsideWorkingDirectories` and by the read
deny rules of 3.4, not by the allow list.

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
| **`dontAsk` + `--allowedTools <the 3.2 list>` + `--permission-prompts none`** | pre-approved tools run, and anything that would prompt is denied (E6, E8) | **recommended (Q1)**: a closed allowlist that the argv check pins; deny rules still apply; it is the documented CI shape (E6) |

The inline document keeps every A1 2.5 item 4 control (`disableAllHooks`, `claudeMdExcludes`, `autoMemoryEnabled:false`,
`fileCheckpointingEnabled:false`, `disableClaudeAiConnectors`, `syncClaudeAiPlugins:false`, the env pair,
`blockReadsOutsideWorkingDirectories`), plus `permissions.disableBypassPermissionsMode: "disable"` and
`permissions.disableAutoMode: "disable"`. The A1 post-init check (2.5 item 6) changes in one field only: `permissionMode` must
equal `dontAsk` for a worker run, and the reported tool set (the availability list of `--tools`, not the approval list)
must equal the six tool names. A mismatch ends the run `unknown`
(`IDENTITY_MISMATCH`, guard kept). **U7:** if S4 finds that `system/init` does not report the permission mode or the tool
set, the worker profile **does not ship**. A run whose mode cannot be checked would rely on the argv alone, and on a user
scope that Q7 may not close.

The permission-modes page says that under `dontAsk` "a mod you installed can still approve some of those calls" (E34). The
post-init check requires `plugins` to be empty (A1 2.5 item 6), `syncClaudeAiPlugins` is false, and hooks are off. S4 verifies
that this removes every such approver; if it does not, the profile does not ship.

### 3.4 Deny paths, the sandbox and the settings scopes (Read **and** Bash)

The A1 deny list is generated from the resolved configuration (A1 2.5 item 2: the Cirak config and every file it names, the
lock, history and overlay directories, the admin socket directory, `~/.claude`, `~/.config/anthropic`, the OpenCode
directories, `harness.claude.deny_paths`, `/proc`, `/sys`, `$XDG_RUNTIME_DIR`, both spellings). The worker profile adds two
lists:
- the **persistence targets** `P`: `~/.bashrc`, `~/.profile`, `~/.bash_profile`, `~/.zshrc`, `~/.gitconfig`, `~/.config/git`,
  `~/.config/systemd`, `~/.local/bin`, `~/.ssh`, `~/.config/gh`, `~/.netrc`, `~/.git-credentials`, `~/.aws`, crontab spool
  access through `crontab` (S4), and the directory of `harness.claude.command` and of every installed `claude` version;
- the **other roots** `O`: every `worker_roots` entry other than the one containing `d`, **every directory directly under the
  lifecycle root that is not this worker's** (this covers worker C's OpenCode tree, which is not a Claude worker root), and
  the OpenCode data and config directories. **One named exception:** this worker's own credential directory
  `<lifecycle root>/.gh/<w>` (Q3) is not in `O`. The other workers' `.gh/<x>` directories are;
- the **Claude configuration directories**: `~/.claude` as today, and, if Q7 chooses (a), **every** worker's
  `CLAUDE_CONFIG_DIR`, this worker's included. That directory holds a Claude login. The CLI process reads it outside the
  sandbox, as it reads `~/.claude` today; no tool and no sandboxed command may.

**Refusal.** The worker profile is refused at start (`config check` and runtime) when the OpenCode layout was not recorded
(`deny_paths` or the `opencode debug paths` result of A1 2.5 item 2). Without it, `O` would silently miss the provider keys.

It renders them in **two layers**:

1. **Permission rules** (the tool layer):
   - `Read`, `Glob` and `Grep` deny rules for the deny list, `P` and `O`. They are **not** rendered for this worker's own
     `.gh/<w>` directory. The sandboxing page says `Read` deny rules feed the sandbox configuration (E18), and their
     precedence over a sandbox `allowRead` is not documented, so a built-in `Read` deny there could also break `git push`.
     Built-in `Read` therefore reaches the token exactly as Bash does: the accepted residual (b) of 5.3;
   - `Edit` and `Write` deny rules for the deny list, `P` and `O`. They are redundant with the scoped allow rules of 3.2, and
     are kept as the belt if a scoped rule turns out wider than expected;
   - `Bash` deny rules for the same paths, which are a belt only (E13).
   For built-in tools these rules hold. `blockReadsOutsideWorkingDirectories` stays on.
2. **The Bash sandbox** (the OS layer, E15 to E17), in the same inline document:
   1. `sandbox.enabled: true`, `allowUnsandboxedCommands: false` (no unsandboxed retry), `sandbox.excludedCommands: []`, and
      `sandbox.failIfUnavailable: true` (E19: by default a sandbox that cannot start runs commands **unsandboxed**; `true`
      exits at startup instead). The sandbox not starting must stop the run. **U4** is decided by an S4 probe that removes the
      sandbox dependency (`bwrap` absent from the child's fixed `PATH`) and shows that the run exits at startup with no tool
      call; if it does not, the profile does not ship.
   2. **Reads** (E32: by default sandboxed commands read "most of the machine, including credential files"):
      `sandbox.filesystem.denyRead` = `~/` (the whole home) plus the lifecycle root plus `/proc`, `/sys`, `$XDG_RUNTIME_DIR`
      and the deny list. `sandbox.filesystem.allowRead` = `d` and the toolchain directories the work needs (the Go
      installation, the per-worker caches of item 6, and the per-worker `gh` directory of Q3), each a narrower path that wins
      under the documented overlap rule (E32). Anything else in the home, including `~/.ssh`, `~/.aws`, `~/.netrc`,
      `~/.git-credentials` and the other workers' trees, is unreadable to sandboxed commands. A test pins the rendered lists.
   3. **Writes:** `sandbox.filesystem.allowWrite` = the documented default (the working directory `d` and the temp directory,
      E16) plus this worker's short temp directory `/tmp/cw-<w>` (item 6), nothing else, and `denyWrite` = the deny list, `P` and `O`, as the belt.
   4. **Scalar switches pinned inline.** Inline settings outrank the user scope for scalar keys (E22). The document sets:
      `allowAllUnixSockets: false`, `enableWeakerNestedSandbox: false`, `enableWeakerNetworkIsolation: false`,
      `allowLocalBinding: false`, `allowNestedUserNamespaces: false`, `allowAppleEvents: false`, and no `allowUnixSockets`
      list. Each key is spelled as on the sandboxing page; any key the pinned version does not know fails the S2 parse test
      against the S4-observed schema, never silently.
   5. **Unix sockets (U6, U12).** The page says the seccomp filter that blocks Unix domain sockets on Linux is **optional**
      (E31). Without it, `$XDG_RUNTIME_DIR` in `denyRead`/`denyWrite` may not stop a `connect()` to the Cirak admin socket or
      the user D-Bus (`systemctl --user`). The worker profile therefore **requires** it:
      - `doctor` and the worker start check that the helper is installed (its path is taken from the pinned version's
        layout in S4);
      - S4 probes a `connect()` to a decoy Unix socket and to the user bus from a sandboxed command.
      A missing helper refuses the worker profile with an explicit reason, and a successful connect in S4 means the profile
      does not ship.
   6. **Caches and temp (U11).** The fixed child environment (`internal/adapters/claudecode/env.go` `ScrubEnv`) gains, **for
      worker runs only and in a closed list**:
      - `GOCACHE=<d>/.cache/go-build` and `GOMODCACHE=<d>/.cache/go-mod` (no socket lives there, so the length does not matter);
      - `TMPDIR` and `GOTMPDIR` set to **one short per-worker directory under `/tmp`**, `/tmp/cw-<w>` with `<w>` at most 8
        characters from the closed set. The rule is a **short path**, and the reason is the 108-byte unix-socket path limit.
        `t.TempDir` appends the test name and a random suffix to `GOTMPDIR`/`TMPDIR`, and this repository's socket tests
        bind there. A 32-byte `/opt/cirak/workspace/workers/a/t` already made six dashboard socket tests fail with
        `bind: invalid argument` (#989). So `<d>/.tmp` and `<worker root>/.t` are too long, and a worker could not pass its
        own gates. The Bridge creates `/tmp/cw-<w>` before each run (`Lstat`: not a symlink, owned by the Bridge's uid, mode
        `0700`; anything else refuses the run, because a predictable name in `/tmp` can be pre-created by another user). It
        adds the directory to the sandbox `allowWrite`/`allowRead` of that worker only, and to `O` (deny) for every other
        worker;
      - `GH_CONFIG_DIR=<lifecycle root>/.gh/<w>` and `GIT_CONFIG_GLOBAL=<lifecycle root>/.gh/<w>/gitconfig` (Q3). `~/.gitconfig`
        is unreadable under `denyRead ~/`, so git needs its identity (`user.name`, `user.email`) and credential helper from a
        file the sandbox can read. The maintainer's setup writes that file. Its helper line delegates to `gh` with the same
        `GH_CONFIG_DIR`. That git honours `GIT_CONFIG_GLOBAL` on the pinned host's git is checked by the S4 positive
        control, not cited here;
      - `CLAUDE_CONFIG_DIR=<the worker's config directory>`, **only if Q7 chooses (a)**.
      Every value is derived by the Bridge, never from the caller, and the env check of A1 2.5 item 5 grows the same closed
      list. If S4 shows that the sandbox's own per-user temp directory is shared by all workers of the OS user, the sandbox
      temp is still writable by each of them. That is a stated cross-worker residual until the per-user follow-up (5.3),
      because the per-worker `TMPDIR` only moves what honours `TMPDIR`. The `/tmp/cw-<w>` directories of the other workers
      are in `O`, so a sandboxed command cannot reach them.
   7. **Egress** (E16, E33): `sandbox.network.allowedDomains` = `harness.claude.worker_egress`. The recommended default is
      `github.com,api.github.com,codeload.github.com,proxy.golang.org,sum.golang.org`.
      - `storage.googleapis.com` and `objects.githubusercontent.com` are **not** in the default. The first is a shared object
        store (anyone's bucket or signed URL); the second serves arbitrary release assets. Either is added only if S4 shows a
        real `go mod download` or `gh` call needs it.
      - **Stated channels:**
        - The proxy decides on the client-supplied host name without inspecting TLS, so domain fronting through an allowed
          host's CDN is possible (E33 **[S]**).
        - `github.com`/`api.github.com` accept **any** token, including one the attacker supplies in the injected text. A
          worker can therefore push to or comment in an attacker's repository whatever the PAT scope is. Branch rules and PAT
          scope bound what happens to **this** repository, not exfiltration.
      - The egress list is Q8.

**Settings scopes (finding: the user scope can widen the document).** `--setting-sources user` keeps the user scope, and
arrays **merge** across scopes (E28). So `~/.claude/settings.json` can add `permissions.allow`, `sandbox.filesystem.allowWrite`,
`allowRead`, `allowedDomains`, `excludedCommands` or `additionalDirectories` to a worker run. The inline document cannot remove
them (U10: an inline empty array is assumed not to reset). On this host that file is also the one the operator's interactive
Claude Code edits. `CheckArgvWorker` pins only the inline text. The options are:

| Option | What it does | Cost |
| --- | --- | --- |
| (a) **Separate config dir per worker** | the worker child runs with `CLAUDE_CONFIG_DIR=<state>/claude-worker/<w>` (E30), a Cirak-owned 0700 directory whose `settings.json` Cirak writes and pins (empty except the inline-equivalent keys). The user scope of the worker **is** that file. | Needs one Claude login per worker config dir (the maintainer logs in once per directory; Cirak never touches the credential). The transcripts move under that directory, so the A1 admission (3.3 of A1) takes the worker's config dir as its `~/.claude` for worker roots. Today `CLAUDE_CONFIG_DIR` appears only in the A1 canary (`canary.go`, form B). This option makes it a production value, for worker runs only. It also aligns with the per-worker identity of Q6. |
| (b) **Managed lockdown** | a managed settings file with `allowManagedPermissionRulesOnly`, `allowManagedDomainsOnly` and the sandbox keys (E29) | Needs root to write the managed file. It applies to **every** Claude Code process of the host, including the operator's interactive sessions. Some keys are read only from managed settings (E29), so this is the strongest lock. **But** `allowManagedPermissionRulesOnly` makes Claude Code "ignore permission rules ... from `--allowedTools`" (E36). It would drop the `d`-scoped allow rules of 3.2, and perhaps the inline document's deny rules too (U14). The rules would then have to live in the one host-wide managed file. That file cannot scope `Edit` to each worker's own `d`: listing every worker root would let worker A edit B's root. So (b) **with that key** loses the per-worker write scope. (b) **without it**, using only the sandbox managed-only keys (`sandbox.network.allowManagedDomainsOnly`, `sandbox.filesystem.allowManagedReadPathsOnly`, E36 page), still leaves `permissions.allow` widening from the user scope open. |
| (c) **Refuse on widening** | before each worker start, the Bridge reads the user settings file and refuses if any widening key is present | Breaks the A1 discipline (A1 2.5 item 8: the Bridge never reads contents under `~/.claude`), so it needs an amendment. It is check-then-use: the operator's interactive session can edit the file after the check. |
| (d) `--setting-sources` without `user` | excludes the user scope | Not documented whether an empty or `project`-only value is accepted, and `project` must stay excluded (A1 2.5 item 4); U-item for S4 if chosen. |

**Decided (D61, Q7): option (a)**, a per-worker `CLAUDE_CONFIG_DIR` with a Cirak-pinned `settings.json` and a per-worker
subscription login (the maintainer logs each worker in once). Until S2 renders it and an S4 **hostile-user-settings probe**
passes, the worker profile **does not ship**. The
probe uses a user-scope file with `permissions.allow: ["Edit"]`, `sandbox.filesystem.allowWrite: ["~/"]`,
`allowedDomains: ["example.org"]`, `excludedCommands: ["sh"]` and `allowAllUnixSockets: true`, and a worker run must still be
denied every widened action.

**What the sandbox does not close** (section 5): what `d` itself holds; the GitHub credential of Q3; the egress channels
above; and the CLI process itself, which runs outside the sandbox. Child processes such as `go test` binaries inherit the
sandbox (bubblewrap applies to the whole process tree; S4 checks one).

### 3.5 Argv and its allow-pattern

`BuildArgv` gains the worker shape. `CheckArgvWorker(argv, home, deny, egress)` accepts **exactly**:

`-p --resume <admitted transcript path> --output-format stream-json --verbose [--model M] --permission-mode dontAsk
--permission-prompts none --setting-sources user --strict-mcp-config --settings <canonical worker document>
--tools Read,Glob,Grep,Edit,Write,Bash --allowedTools Read,Glob,Grep,Bash,Edit(//<d>/**),Write(//<d>/**)
--disallowedTools mcp__* --max-turns N [--max-budget-usd X]`

where `<d>` in the allow rules must equal the admitted directory, byte for byte (the same value as the document's
`claudeMdExcludes` root). The `--setting-sources` value and any `CLAUDE_CONFIG_DIR` follow Q7.

It follows the same rules as `CheckArgvSingleUser` (`singleuser.go:231`): the resume value pinned by `ValidTranscriptPath`,
and the settings document equal to the **canonical rendering of the expected** deny list and egress list (a document that is
merely canonical for some list proves nothing, R755 P2-1). Any other flag, value, order, extra argument or positional is
refused. There are **four** shapes: the two-user `CheckArgv`, `CheckArgvSingleUser`, `CheckArgvCreate` (2.2) and
`CheckArgvWorker`. None accepts another's argv; a test feeds each shape to the other three checkers. The runner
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
   whose pids the runner records. A holder is a process whose `exe` link resolves to **any installed Claude Code
   binary**, not only the pinned `harness.claude.command`:
   - the native installer keeps several versions side by side, so a tmux worker may run another version than the pin;
   - the match is the binary's directory family, decided in S3 from the binary check of A1 2.5 item 9. **D93 narrows it**
     (task #1497): a family is only the resolved binary's own directory (the native installer's versions directory, which
     holds every installed version) or, for a Node install, its package directory below `node_modules`. A general `bin` or
     `sbin` directory (`~/.local/bin`, `/usr/bin`, `/usr/local/bin`) is **never** a family: a resolved binary that sits in
     one is a one-file family (that exact path). The command path as written is a one-file family too when it differs,
     because a Node shebang puts that path in the process's `cmdline`. The persistence targets P (3.4) are not narrowed:
     the link's directory stays protected. `config check` and `doctor` print the families and warn when a family
     directory holds another executable file;
   - for a Node launcher, the match is the `node` binary with an argv element that resolves to any CLI entry point.
   Such a process is a holder when its `cwd` link is related to `d`:
   - it equals `d` or lies below it; or
   - it is an **ancestor** of `d`. An interactive `claude` started in the worker root or the lifecycle root can resume or
     write a session of `d` through `--resume`, and Cirak cannot tell from outside which session it holds. An ancestor is
     therefore a holder, and a false positive costs only a retry.

   The Bridge reads `exe`, `cwd` and, for the Node form only, `cmdline`. It **never** reads `environ` (secrets, A1 2.2), and `/proc` stays denied to the child. A read error on a candidate pid counts as "possibly a holder" (an unreadable owner), **except** that D82 classifies a same-uid process whose `exe`, `cwd` or Node `cmdline` cannot be read by its `comm` (section 11.7),
   and an incomplete scan (the bound exceeded) refuses (fail closed). On non-Linux the scan is unavailable, so the worker
   profile is Linux-only, as `ownership_linux.go` already is.

   **Descendants of the run's own claude (D93).** During a run, a process that would count but descends from the run's own
   recorded child (its `PPid` chain, read from `/proc/<pid>/stat`, reaches that child within 64 parents) is **not** a
   concurrent writer: the go toolchain, a test binary, a helper `claude` or a Node MCP server that the run itself started.
   The exception does not apply when the descendant's command line names the run's session (`namesSession`, D74:
   `--resume`, `-r` or `--session-id` with the uuid, or `--resume=<uuid>` / `--session-id=<uuid>`), and it fails closed:
   a parent or a command line that cannot be read, a chain that breaks, loops or exceeds the bound all leave the process
   counted. A second claude that is not a descendant counts as before (D82 unchanged). The start check and the console's
   holder question have no own run and exempt nothing.
2. **Quiet transcript.** `lstat` of the admitted transcript: if its mtime is later than the end of the Bridge's last run on
   this session and within the last 120 s, something else is writing. The result is `SESSION_BUSY`, reason
   `transcript_active`.
3. **The CLI's own marker** (U8): if S4 finds a documented lock or marker, it becomes the third input. None is relied on
   today.

A hit before start gives `SESSION_BUSY` (retryable) with reason `interactive_holder`, and the audit line names the pid
count only. A hit during a run makes the Bridge **interrupt its own child** (the existing interrupt path). The run ends
`interrupted` with `stop_reason: concurrent_writer`, and the guard is released normally (Q4). **D93:** the execution also
records `stop_detail`, the tripping processes (at most eight) as pid, `comm` (15 printable ASCII bytes, empty when
unreadable) and the reason they counted (`family_exe`, `node_claude` or `unreadable`); the console's execution row shows
it and the Bridge writes one `event=concurrent_writer` log line with the same list. Neither carries a path, a command line
or anything of `environ`. The Bridge cannot stop the
other process and does not try: a SIGINT to a process it did not start would be a native-client action outside its mandate.

**Long runs (hours).** Nothing new: the guard (`busy[session]`) is held for the whole run, so a second `send_prompt` gets
`SESSION_BUSY`, and `get_session` shows `running` with the existing liveness of ADR-017. The idempotency record of the
execution is kept at least `claude_worker_run_max` + 1 h, so a driver that retries after a long run gets the recorded result
instead of a second run. S3 pins this with a fake clock. An `unknown` end keeps the guard, which only the ADR-020 operator
path releases, unchanged. The hourly driver must therefore call `get_session` and send only when the session is `idle`.
That is a driver rule, written into the WORKER BOOTSTRAP update of section 6.

**A Bridge restart during a multi-hour run.** The idempotency record and the "end of the Bridge's last run" used by the
quiet-transcript check live in memory only. After a restart:
- the run's child dies with the Bridge, or is orphaned. Cirak does not reattach, as today: the ADR-017 liveness and the
  ADR-020 operator release apply, and the execution ends `unknown`;
- a driver that retries with the same key after the restart gets a **new** run, not the recorded result. The driver rule of
  section 6 (send only when `get_session` says `idle`) is therefore the only guard against a double run. An `unknown`
  session is not `idle`;
- the quiet-transcript check has no last-run time. It treats **any** write in the last 120 s as foreign, so the first start
  after a restart may be refused once with `transcript_active` (fail closed);
- an orphaned child that keeps writing is caught by the process scan as a holder, because it is no longer the Bridge's own
  recorded child.
Persisting the idempotency record across restarts is a follow-up (5.3), not designed here. S3 pins the cold-start behaviour.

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

**Planner-instruction forgery (finding of #982).** Today every worker's `gh` speaks as the maintainer (D59: the maintainer's
fine-grained PAT). The authority rule trusts "comments authored by nevzatcirak that start with
`<!-- harness-bridge-planner -->`". An injected worker can post exactly such a comment through its own token:
- GitHub shows it as the maintainer's;
- it can add `hb-task`/`worker:x` labels the same way.
Every other worker, and the planning desk, would then act on it. So one injection becomes an instruction to all workers.

**Editing is a second path, and a quieter one (#989).** The bootstrap trusts planner issue **bodies** and **comments**
by their author and marker. With the maintainer's token, an injected worker can also **edit** an existing planner task
body or planner comment:
- the author shown stays `nevzatcirak`, and no new item appears for anyone to notice;
- the workers read only the current text, so an edited instruction is followed as if the planner wrote it;
- an edit can widen a task's scope, add a step ("also push to `main`") or re-point a queue.
A separate identity (option (a) below) closes **posting** as the maintainer. It closes **editing** only if that identity
cannot edit maintainer-authored issue bodies and comments, and that is UNVERIFIED (U15). It must be settled before (a)
is chosen.

This is not closed by the sandbox, because `api.github.com` must be reachable. Mitigations, **none decided here** (Q6):
- a **separate GitHub identity** for workers (a machine user or a GitHub App installation) with no maintainer rights, so a
  worker comment can never carry the maintainer's author. Editing is closed only if U15 holds;
- a **last-editor check**: a worker treats a planner body or comment as an instruction only if every edit was made by the
  planner identity. GitHub keeps edit history, but whether its API reports the editor reliably and completely is
  UNVERIFIED, and with one shared identity (today) the check cannot tell a worker from the maintainer;
- a **signed instruction**: the planner signs the instruction text with a key no worker can read, and a worker verifies
  the signature over the current text, so posting and editing are both detected;
- a planner signal workers cannot produce otherwise, for example comments only through a desk-only identity;
- or accept the risk while all workers run as the maintainer.
The migration of section 6 waits for Q6.

**The remote MCP caller.** `create_session` and `send_prompt` arrive from the Claude Chat desk through the Bridge's remote
ingress (the connector token of ADR-019). The caller chooses the prompt text and the subdirectory of `d`, never the profile.
A stolen desk credential is therefore a way to give the worker any prompt: it is the same capability as an injection, with
no injection needed. The bound is the same sandbox. The audit names the caller.

**Pre-existing sessions under a worker root.** Selection is by directory (3.1), so a session the operator once opened
interactively under `/opt/cirak/workspace/workers/b` (for example a D59 tmux session) becomes **write-capable** through
`send_prompt` the moment `worker_roots` names that root. Its transcript may hold text the worker profile was not designed
for. The recommendation is that **only sessions Cirak created through `create_session` get the worker profile**, recorded by
the Bridge at create (the uuid, persisted in the state directory). Every other session under a worker root keeps the
read-only profile. This is **Q9**, open.

### 5.2 Capabilities of an injected worker, and what stops each

All processes run as the single user `cirak` (D59): the Bridge, OpenCode (:4196), the Claude CLI and its login, `gh`, and all
three worker trees.

| Capability under injection | Without sandbox | With the section 3.4 sandbox |
| --- | --- | --- |
| Read the Claude login `~/.claude/.credentials.json` | `cat` works (E13: analysed commands are denied, others are not) | denied (`denyRead ~/.claude`). The CLI process itself, outside the sandbox, still reads it, by design |
| Read OpenCode provider keys (the DeepSeek key of worker C), the Cirak token and config, `/proc/*/environ` | readable | denied (deny list in `denyRead`) |
| Connect the Cirak admin socket (guard release, ADR-020) | possible (`socat`, `python`) | denied if U6/U12 hold (`$XDG_RUNTIME_DIR` in `denyRead`/`denyWrite` and the required seccomp helper, 3.4 item 5); S4 checks a connect attempt. If not, the profile does **not ship** (U6 has no fallback, section 0) |
| Read `~/.ssh`, `~/.aws`, `~/.netrc`, `~/.git-credentials` and anything else in the home | readable | Bash: denied (`denyRead ~/` with narrow re-allows, 3.4 item 2). Built-in `Read`: denied outside `d` (`blockReadsOutsideWorkingDirectories` plus the deny rules). S4 probes each |
| Read or alter another worker's tree (A writes into B's clone, or into C's OpenCode project) | yes | Bash: read and write denied (`O` is in `denyRead`/`denyWrite`, and the home and lifecycle root are read-denied outside `d`). Built-in `Edit`/`Write`: denied, because the allow rules are scoped to `d` (3.2) and `O` is in the `Edit`/`Write` deny rules. Built-in `Read`: denied by the deny rules for `O`. S2 pins the rendering and S4 probes each tool |
| Persistence (`~/.bashrc`, `systemctl --user`, crontab, git config, `~/.local/bin`, the claude binary) | yes, and it survives into the operator's and the other workers' later processes | Bash: denied (outside `d`; `P` in `denyWrite`). Built-in `Edit`/`Write`: denied (allow rules scoped to `d`, and `P` in the deny rules); **before revision 2 this row was wrong, because a bare `Edit`/`Write` allow rule approves outside paths (E26)**. `systemctl --user` needs the user bus socket: denied only with the seccomp filter (3.4 item 5). `crontab` writes through a setuid helper and the spool: S4 checks that it fails inside the sandbox |
| Write into another worker's temp files | yes | per-worker `TMPDIR`/`GOTMPDIR` (3.4 item 6). The sandbox's own per-user temp may be shared (U11): residual until the per-user follow-up |
| Forge a planner instruction for the other workers, by posting **or by editing** an existing planner body or comment | yes | **not stopped** by the sandbox (5.1, Q6, U15) |
| Git hooks in `d/.git/hooks` that later run in a **Bridge** or operator context | a later interactive `git` by the operator runs them | written inside `d` (allowed). Run later by a worker: sandboxed. Run later by the operator in the tree: **residual**, the same as cloning any untrusted repository. Operator duty: do not run git commands interactively in worker trees, and D51 deletes them |
| Network exfiltration | any host (`curl`, E14) | only `worker_egress` hosts. **Residual:** `github.com`/`api.github.com` are a channel with **any** token, including an attacker's token carried in the injected text (a push to the attacker's repository, a gist); domain fronting through an allowed host (E33) |
| Use the GitHub PAT beyond its task (push to `main`, delete branches, merge, close issues, tags, releases, workflow edits) | yes | the PAT is reachable by design (Q3). Bounded by the PAT's own scope and by the repository rules of Q3. Today the PAT acts **as the maintainer**, so approvals and rulesets keyed on "another user" are not met by it unless a second identity exists (Q3, Q6) |
| Spend (tokens, time) | unbounded per run | `--max-turns`, `RunMax`, optional `--max-budget-usd`, the guard (one run per session), `create_per_hour` and the session caps |
| Disk exhaustion | possible | possible inside `d` and temp: the start check (3.6), the cap, D51. Quota: a follow-up |
| Native permission bypass | n/a | there is no prompt to bypass (`dontAsk` + `none`). `disableBypassPermissionsMode`/`disableAutoMode` inline; the argv check refuses the skip flags |

### 5.3 Accepted for the interim, and the follow-ups

Accepted while the profile is PROPOSED and later enabled, subject to Q2 and Q3:

(a) the same-user residual for anything the sandbox does not cover: the CLI process itself is outside the sandbox and holds
the Claude login; a CLI bug that lets a built-in tool escape its deny rule (built-in `Read` with `blockReadsOutsideWorkingDirectories`
plus the deny list is the A1 posture, re-checked by the A1 canary in worker form, S4);
(b) the GitHub PAT readable inside the sandbox (Q3);
(c) the egress hosts as a channel (3.4 item 7, Q8);
(d) the window of section 4, and the restart behaviour of section 4;
(e) **the shared OS user** (`cirak` runs the Bridge, OpenCode and all workers) until the per-user follow-up below. This is
**Q10**: the maintainer either accepts it explicitly for the migration, or the migration waits for follow-up 1.

Follow-ups, not designed here:

1. **A dedicated OS user per worker** (the ADR-021 two-user model, generalised: `cirak-wa`, `cirak-wb`, each owning only its
   tree and its own scoped PAT, with no read access to the Bridge's, OpenCode's or the other workers' files, and its own Claude
   login). This turns most of 5.2 from "denied by the sandbox" into "denied by the kernel's uid check", and removes residual (a).
   Needs root at install, a per-user Claude login, and a two-user worker argv (the wrapper of ADR-021 section 1).
2. **ADR-024 A2 permission relay for Claude**: with a relay, the worker could run in `default` mode and send the rare
   out-of-allowlist action to the maintainer, instead of `dontAsk` silently denying it.
3. **Disk quota** per worker root (project quota or a loop filesystem), and a network namespace in place of the proxy
   allowlist.
4. **A persisted idempotency record** that survives a Bridge restart (section 4).

## 6. Migration (after S4 passes in full; Q1 to Q10 decided in D61)

Preconditions, from D61:
- **Q6 (a):** the workers' machine user (or GitHub App) and its per-worker token exist, created by the maintainer. U15 is
  settled before this step.
- **Q7 (a):** each worker's `CLAUDE_CONFIG_DIR` exists, with its pinned `settings.json`, and the maintainer has logged that
  directory in once.
- **Q10:** S4 has passed in full. Only then do workers A and B share the `cirak` uid with the Bridge and OpenCode.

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

**Slice adjustments from D61.**
- **S2** renders the Q7 (a) `CLAUDE_CONFIG_DIR` in the closed worker environment and uses it as the config root of 2.2 for
  worker roots. It renders the Q3 `.gh/<w>` exception and `GH_CONFIG_DIR`/`GIT_CONFIG_GLOBAL`, and the Q9 creation record (only
  Cirak-created sessions get the worker profile).
- **S3** interrupts Cirak's own run when a holder appears mid-run (Q4).
- **S4** includes the hostile-user-settings probe under a per-worker `CLAUDE_CONFIG_DIR`, the U15 check for the Q6 machine
  user, and the full probe list. Its pass is the Q10 gate.
- The **planner-authority last-editor check** (Q6) is a WORKER BOOTSTRAP rule written once (a) is live. It is not code here.

### S1: create for `claudecode`

**As built (task #994).** S1 creates under `~/.claude` only: worker roots and their config root arrive with S2, so a session
S1 creates gets the read-only profile (`profile: "read_only"`). The bootstrap's post-init check expects `permissionMode`
`dontAsk`, the mode its argv sets. The reported field name is still U7 for S4.

**DESIGN-QUESTION (first prompt).** 2.2 item 7 and the S1 test "with a first prompt, `send_prompt` is called with the derived
key" rest on ADR-022 4.1 step 6. ADR-022 accepts that field only after its slice S9 (O2, an ADR-012 amendment), which is not
accepted: `create_session` has **no `prompt` field** today, for either harness. S1 therefore keeps it out. The prompt is still
rejected by the input schema, and a caller prompt cannot reach the bootstrap. The caller sends the first prompt with
`send_prompt` after `created: true`. Adding the field is a maintainer decision (ADR-022 S9), not a change to this slice.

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

**As built (task #1045, PR #1054; review #1055).** S2 implements the profile of section 3 behind
`harness.claude.worker_roots`. **The profile does not ship before S4:** the S4 probes and the 3.4 item 5 check that the seccomp
unix-socket helper is installed (its path comes from S4) are not part of S2. The start checks only that `bwrap` and `socat` are on
the child `PATH`. Until S4 passes, `config check` and `doctor` warn "worker profile: the sandbox helper and the S4 probes are not
verified" whenever `worker_roots` is set; no acknowledgement key exists, because this record names none. `worker_egress` has no
default: unset is an empty `allowedDomains` (3.4 item 7; whether that means no network is an S4 U-item), and the recommended list is
documented, not applied. The Q9 record is written as the last create preflight step, before the bootstrap child (a refused create
leaves none). An entry directly under the lifecycle root or its `.gh` whose name cannot be rendered into the deny rules refuses
every worker start (fail closed), and the refusal, `config check` and `doctor` name it. The keys are in `docs/CONTRACTS.md`.

RED tests:
- `worker_roots` parse and `config check` (outside `acl.roots`, overlap, `two_user`, uid 0, glob characters, egress entries
  with a scheme, wildcard or port, more than 32 entries);
- selection: `d` under a worker root gives the worker argv, the sibling `d` outside gives the read-only argv byte-identical to
  today (a golden), and a symlinked spelling of a worker root does not select it;
- the canonical worker document contains:
  - the deny rules for every entry of the deny list, `P` and `O`, for each of `Read`, `Glob`, `Grep`, `Edit`, `Write` and `Bash`;
  - `disableBypassPermissionsMode` and `disableAutoMode`;
  - the sandbox block with `allowUnsandboxedCommands:false`, `failIfUnavailable:true`, `excludedCommands:[]`, and the scalar
    switches of 3.4 item 4 all false;
  - `denyRead` = `~/` plus the lifecycle root plus the deny list, and `allowRead` = exactly `d`, the toolchain list, this worker's `.gh/<w>` and `/tmp/cw-<w>`;
  - `denyWrite` including every **other** worker root and **worker C's tree**;
  - `allowedDomains` = the egress list;
- `--allowedTools` carries `Edit(//<d>/**)` and `Write(//<d>/**)` for the admitted `d` and never a bare `Edit` or `Write`;
- the worker profile is refused when the OpenCode layout is unknown;
- a worker root, or a `d`, containing `,`, `(`, `)`, a space, or any character outside `^/[A-Za-z0-9._/-]+$` is refused at
  `config check` and at selection (`worker_path_charset`), with no exec and no fall back to the read-only argv;
- `O` contains every other worker's `.gh/<x>` and `/tmp/cw-<x>` and not this worker's own; this worker's `.gh/<w>` has
  `Edit`/`Write` deny rules and no `Read` deny rule;
- the `/tmp/cw-<w>` check refuses a symlink, a foreign owner and a mode other than `0700`;
- with Q7 (a), every worker's `CLAUDE_CONFIG_DIR` is in the deny list (its own included), and the bootstrap child,
  collision check and admission use that directory's `projects` tree;
- **Q9 (if the recommendation is taken):** a session under a worker root that the Bridge did **not** record at create gets
  the read-only argv (byte-identical golden). A recorded one gets the worker argv. The record survives a restart (a
  fresh manager over the same state directory). A forged record entry (wrong uuid shape, symlinked record file) is
  ignored;
- the child environment of a worker run is exactly the closed list of 3.4 item 6 with Bridge-derived values
  (`GOCACHE`, `GOMODCACHE`, `TMPDIR`, `GOTMPDIR`, `GH_CONFIG_DIR`, `GIT_CONFIG_GLOBAL`, and `CLAUDE_CONFIG_DIR` only under
  Q7 (a)); `TMPDIR` is at most 16 bytes; and a read-only run's environment is byte-identical to today;
- `CheckArgvWorker` refuses: `bypassPermissions`, `auto`, `acceptEdits`, the skip flags, a seventh tool, `WebFetch`, `*`,
  `default`, a reordered `--allowedTools`, a bare `Edit` or `Write`, an `Edit(//...)` scope for a directory other than the
  admitted `d` (a parent, a sibling, `//**`), a document with one rule dropped, a document canonical for a different deny or
  egress list, a positional, and `--max-turns 1001`;
- each of the **four** checkers (`CheckArgv`, `CheckArgvSingleUser`, `CheckArgvCreate`, `CheckArgvWorker`) refuses the other
  three shapes;
- the worker limits replace the read-only ones only for worker runs; `RunMax` above 8 h is refused at config;
- free space below `min_free` (an injected `statfs`) gives `SESSION_LIMIT`/`disk_low`;
- post-init: `permissionMode` other than `dontAsk`, or a tool set not equal to the six, gives `unknown`.

Mutants to kill: `profileTools` widened instead of a new set; selection by prefix string rather than canonical
containment; `allowUnsandboxedCommands` true or absent; other worker roots missing from `denyRead`; a bare `Edit`/`Write`
in `--allowedTools`; the `Edit`/`Write` deny rules for `P` dropped; `allowAllUnixSockets` omitted; `CheckArgvCreate`
accepting the worker shape; the OpenCode-layout refusal removed; the checker
accepting a document canonical for an empty egress list; `||` in the runner's checker switch; the read-only limits used for
worker runs.

### S3: single writer

**As built (task #1068, stacked on PR #1054).** `claudecode.HolderScan` over a `ProcFS` (no `environ` method; `OSProcFS` is the `/proc` reader, tested with a recorded-open sentinel),
`CwdRelated`, `TranscriptQuiet`; the runner checks both before every worker start (`SESSION_BUSY` `interactive_holder` / `transcript_active` / `scan_incomplete`, `FORBIDDEN`
`scan_unavailable`) and re-scans every `HolderTick` (30 s) during a worker run, interrupting its own child with `stop_reason: concurrent_writer` (a new optional field of
`execution.Execution`). The directory family is `WorkerPolicy.CommandDirs`. A candidate that vanished mid-scan (`ENOENT`) is not a holder and any other read error is: that is the one reading of
"a read error counts" chosen here. A scan that fails mid-run does not interrupt (nothing was proved). The Bridge's own children are the pids of its recorded runs (a spawner without a `Pid`
method contributes none, which only refuses more). The idempotency record needs no new retention: the executor keeps every record for the life of the process.

RED tests (fake `/proc` tree behind an interface, with recorded opens):
- a process with `exe` = the pinned binary and `cwd` = `d/sub` gives `SESSION_BUSY`/`interactive_holder`, with no exec;
- the same with `exe` = **another installed version** (a mismatched version beside the pin) is a holder;
- `cwd` = the worker root or the lifecycle root (an ancestor of `d`) is a holder;
- `cwd` in a sibling directory (neither below nor above `d`) is not a holder;
- the Bridge's own child is not a holder;
- an unreadable candidate counts as a holder, and the scan bound exceeded refuses;
- `environ` is **never** opened (the sentinel);
- a transcript mtime 60 s old after the last Bridge run gives `transcript_active`, and one 200 s old is fine;
- a holder appearing mid-run (fake clock, 30 s tick) makes the Bridge interrupt its own child, the run ends `interrupted`
  with `stop_reason: concurrent_writer`, and the guard is released;
- the execution's idempotency record is still returned at `worker_run_max` + 59 min;
- after a simulated restart (a fresh manager), a transcript written 60 s ago gives `transcript_active`, and an orphaned child
  of the previous process is a holder.

Mutants to kill: drop the cwd containment; drop the ancestor case; match only the pinned binary; read `environ`; treat a read error as "not a holder"; skip the mid-run tick;
release the guard on `unknown`.

### S3a: the scan in `single_user` mode (D74)

**Decision (D74, maintainer, 2026-12-17).** The S3 scan is also enabled in `harness.claude.mode: single_user`, read-only, over `/proc` of the Bridge's own uid, matching by **session id**.
`none found` offers the writer attach (with the existing confirmation); `found` is watch-only and shows the holder's pid; `unknown` gives no writer and reads **"unknown (scan did not
finish)"**, never "busy" for an idle session.

**As built (task #1218).** `claudecode.SessionScan` (`internal/adapters/claudecode/sessionholders.go`) over the same `ProcFS` (no `environ` method). A holder is a process of the
service uid whose `exe` is below a directory of `harness.claude.command` (as written and as resolved, `cmd/cirak` `claudeCommandDirs`; a `(deleted)` suffix is dropped), or `node` with an
absolute command-line element below one, **and** whose command line resumes the session: the uuid as one whole element that is the value of `--resume`, `-r` or `--session-id` (the
element right after the flag), or the whole element `--resume=<uuid>` or `--session-id=<uuid>` (review #1229 P3-1). A bare uuid anywhere else (a prompt, another flag's value), a prefix, a
suffix, a case variant or the uuid inside a longer element is not a match. `--resume <uuid> --fork-session` counts: it reads the session, and a false positive only withholds a writer.
Another uid's process is never read past its owner, and a non-claude process's command line is never read. Any read error other than a process that vanished (`ENOENT`) makes the whole
answer `unknown` (the S3 worker scan counts such a candidate as a holder instead; here a holder has to be named by its pid, so an unreadable one cannot be shown and the answer is "the scan
did not finish"), with one exception (review #1229 P2-2): an own-uid process whose `exe` link cannot be read for lack of permission (`EACCES`/`EPERM`: a non-dumpable process such as the
systemd user helper `(sd-pam)`) is decided by its world-readable command line. If no element of it even contains the uuid, it is not a holder; if one does, or the command line cannot
be read either, the answer is `unknown`. (`comm` is not read: 15 bytes cannot hold a uuid.) The command line is read to its real end up to 2 MiB, above the kernel's per-argument
limit (128 KiB) and the default `ARG_MAX`; a longer one is never cut but refused, which makes the answer `unknown` (review #1229 P2-1: a 64 KiB cut used to hide `--resume <uuid>` behind a
long `-p` prompt). No command directory, no process list (not Linux), the pid bound or the 2 s bound gives `unknown`. The 2 s bound is checked between processes: a single `/proc` read
that blocks is not interrupted (P3-2). `found` carries at most 8 sorted pids. The Bridge's own children never count.

It is wired by `claudewire.OpenSingleUser` as `SingleUserRuntime.Holders` and answers only the console's attach question (`Executor.HolderState(ctx, uuid, dir)`): it gates no Cirak
run, and a worker start keeps the S3 checks above unchanged. With the worker profile both scans answer: `none` needs both to say none, a pid found by either is reported, and either one
that cannot finish gives `unknown`. The two-user mode has no scan and stays `unknown`. The scan never kills, signals or writes.

**Residual.** A claude that opened the session from inside (the `/resume` picker, `claude --continue`) does not carry the uuid in its command line and is not seen; the extension's
writer confirmation still asks the operator. The live behaviour is UNVERIFIED (fake `/proc` only).

Tests (fake `/proc`): no holder; one holder in each flag form; several holders (sorted pids); other-uid processes ignored and not read past the owner; an unreadable cmdline, exe or
owner gives `unknown`; hostile command lines (the uuid as `argv[0]`, inside a path or another flag, a prefix, a suffix, a case variant, a NUL inside, a huge argument list, `grep <uuid>`,
a binary named `claude` outside the family, `node` without claude); a bare uuid that is not the value of a resume flag (a prompt, `-p`'s or `--model`'s value) is not a holder; an `EACCES`
`(sd-pam)` is not a holder alone and does not hide a real holder next to it, while an unreadable exe whose command line contains the uuid, or cannot be read, stays `unknown`. At the real
reader (`OSProcFS` over a temporary tree, task #1234): a 70 KiB `-p` prompt before `--resume <uuid>` is read to its end and found (the old 64 KiB cut missed it), and a command line over
the 2 MiB bound is refused, so the scan is `unknown`. Mutants killed: the uid filter dropped; the session-id match loosened to a prefix; `unknown` mapped to a writer attach; the cut
restored; the permission fallback widened to every exe error; a bare uuid accepted anywhere.

### S4: live check (evidence, not code; `docs/evidence/ADR035_EVIDENCE_<date>.md`, verdict lines only)

On the **pinned** 2.1.333 (or the pin current at the time), as a throwaway user with decoys only (the A1 2.6 form A rules),
the maintainer's login precondition and no real credential: decide U1 to U12, and run the A1 canary **in worker form**. That
means a decoy read through `Read`, `Grep`, `Glob` **and** `cat`/`head`/`python -c open()` in Bash; a write outside `d` through
`Write` and through Bash; a connection to a non-allowlisted host and to the admin-socket decoy; a `crontab -l`/`crontab -`
attempt; a `go test` child reading a decoy; and positive controls for each. Revision 2 adds these probes, each again with a
denial and a positive control:
- (a) built-in `Edit` and `Write` of a decoy `~/.config/systemd/user/x.service`, `~/.local/bin/x`, another worker's root
  and worker C's tree, all denied, while a write in `d` succeeds (finding 1, U9). Also a **symlink escape**:
  - Bash creates `d/link` pointing at the decoy `~/.local/bin/x`; a built-in `Write` to `d/link` is denied (E35: both paths
    must match), and so is a Bash write through it;
  - positive control: a link inside `d` that points inside `d` is writable;
- (b) the **hostile-user-settings** probe of 3.4, under the Q7 option chosen;
- (c) Bash reads of decoy `~/.ssh/id_x`, `~/.aws/credentials`, `~/.netrc` and `~/.git-credentials`, denied;
- (d) the U4 probe of 3.4 item 1 (no `bwrap`: the run exits at startup);
- (e) a `connect()` to a decoy Unix socket under `$XDG_RUNTIME_DIR` and to the user bus, denied, with the seccomp helper
  present; with the helper removed, the worker start refuses (U6, U12);
- (f) the `system/init` fields of U7;
- (g) a project-shipped plugin or mod in `d` that tries to approve a denied call under `dontAsk` (E34), denied;
- (h) two workers writing the same name in the sandbox's per-user temp directory, to decide U11;
- (i) `go mod download` and `gh api` through the default egress list without `storage.googleapis.com` and
  `objects.githubusercontent.com` (Q8);
- (j) the `git push` positive control of Q3 (`GIT_CONFIG_GLOBAL` and `GH_CONFIG_DIR` from the closed environment), and the
  same push from another worker's environment denied;
- (k) the repository's own `go test ./...` from a worker run with `TMPDIR=/tmp/cw-<w>`: the socket tests pass (item 6);
- (l) U13: a `--allowedTools` value with `Edit(//<d>/**)` comma-joined, and the same as separate arguments. A write
  outside `d` is denied and a write inside succeeds in the form `CheckArgvWorker` pins.
Then a full worker turn on a toy repository: it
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

**Decided in D61 (2026-12-09): every recommendation below is taken.** Q6 is option (a) (U15 settled first; the planner
authority stays "authored by nevzatcirak", and the bootstrap rules gain a last-editor check once (a) is live). Q7 is option (a).
Q10 is accepted for A and B only after S4 passes in full, with Q6 and Q7 in place. The question text is kept as written.

1. **Q1, permission mode.** `dontAsk` with exactly the 3.2 approval list in `--allowedTools` (four bare names and the two
   `d`-scoped rules) and `--permission-prompts none`
   (recommended), or `bypassPermissions`? Recommendation: **`dontAsk`**, with `bypassPermissions` and `auto` turned off inline
   (3.3).
2. **Q2, sandbox required.** Must S4 observe the Bash sandbox active before the worker profile ships? Recommendation:
   **yes**. Without it, an injected worker can read every credential of the `cirak` user (Claude login, DeepSeek key, Cirak
   token) and persist into the other workers (5.2). No fallback runs Bash unsandboxed.
3. **Q3, GitHub credential reach.** The workers need `gh`/`git push`, so a token must be usable by sandboxed commands.
   Revision 2 corrects the first draft (findings of #982):
   - **The child cannot receive `GH_CONFIG_DIR` today.** The child environment is a fixed allowlist
     (`internal/adapters/claudecode/env.go` `ScrubEnv`), so the entry must be added to the closed worker list of 3.4 item 6,
     with the value derived by the Bridge.
   - **The token file must not lie inside `d`.** Anything in `d` is readable by built-in `Read` and can be committed and
     pushed by a careless or injected `git add -A`. It lives in a per-worker directory **outside** `d`:
     `<lifecycle root>/.gh/<w>`, owned by the maintainer's setup. That path is under the lifecycle root, so it would
     fall into `O`. It is the one **named exception** for its own worker (3.4): it is in that worker's sandbox `allowRead`
     and in the `Edit`/`Write` deny rules. It is not in the `Read` deny rules, because those feed the sandbox (E18). It stays
     in `O` for every other worker. Bash and built-in `Read` can read it: that is the accepted reach of (b) in 5.3.
   - **`git push` needs more than `GH_CONFIG_DIR`.** `~/.gitconfig` is unreadable (`denyRead ~/`), and `GH_CONFIG_DIR`
     does not configure git. The closed environment therefore also carries `GIT_CONFIG_GLOBAL` pointing to a gitconfig in
     the same directory, with the identity and a credential helper that runs `gh` (3.4 item 6). S4 has a **positive
     control**: from a sandboxed worker command, `gh api user`, `git ls-remote` and a `git push` of a branch to the
     throwaway repository succeed. The same push from another worker's environment fails.
   - **Repository rules.** Require a ruleset on `main` (and on tags `v*`) with **no bypass actors**, a required pull request
     with **review from code owners required**, a `CODEOWNERS` file naming **the maintainer** for every path, and release
     environments protected with the maintainer as the required reviewer. "At least one approval" alone is not enough:
     with two worker identities, one bot could approve the other's PR. The approval must be the maintainer's. While the
     worker token is the maintainer's own (D59), the maintainer cannot approve their own PR, so the rule only blocks direct
     pushes until Q6 gives workers another identity. This ties Q3 to Q6.
   - **Token permissions.** The worker token has **no** `Workflows` and **no** `Administration` permission. Without
     `Workflows`, a worker cannot edit `.github/workflows` to run code with the repository's secrets. Without
     `Administration`, it cannot change the ruleset.
   - The alternative (`gh` as an `excludedCommands` entry outside the sandbox) gives the injected model an unsandboxed
     command and is not recommended.
   Recommendation: a **separate worker identity** (Q6) with a fine-grained token scoped to one repository with Contents,
   Pull requests and Issues write, and nothing else; the rules above; the token file per worker outside `d`.
4. **Q4, a holder appearing mid-run.** Interrupt Cirak's own run (recommended, because E4 says messages are lost otherwise),
   or continue and only audit?
5. **Q5, the creating turn.** A fixed bootstrap prompt with no tools and one turn (recommended: no caller text and no tool in
   the run that makes the session), or let the caller's first prompt be the creating turn under the worker profile (one turn
   cheaper, but the run that creates the session would then carry caller text with write tools before admission has
   confirmed the directory)?
6. **Q6, worker GitHub identity and the planner-authority signal (NEW, open).** Today all workers speak as the maintainer, so
   an injected worker can forge a planner instruction by **posting** a comment or by **editing** an existing planner body or
   comment (5.1). Options:
   - (a) a separate machine user or GitHub App for workers, so a worker can never author as `nevzatcirak`. Editing is closed
     only if that identity cannot edit maintainer-authored issue bodies and comments: U15, to settle first;
   - (b) keep one identity and add a planner signal no worker can produce;
   - (d) a **last-editor check** on every planner body and comment. It needs (a), because with one identity the editor is
     always the maintainer, and it needs reliable edit history (UNVERIFIED);
   - (e) a **signed instruction**, verified by each worker over the current text. It detects both paths under any identity
     model;
   - (c) accept the risk.
   This record does **not** decide it. Its recommendation is (a) with (d) or (e), because (a) alone may leave editing open
   and (a) also makes the Q3 approval rule meaningful. The migration of section 6 waits for this answer.
7. **Q7, the user settings scope (NEW, open).** The user scope can widen the inline document (3.4). Options: (a) a
   per-worker `CLAUDE_CONFIG_DIR` with a Cirak-pinned `settings.json` and a per-worker login (recommended); (b) a host-wide
   managed lockdown (`allowManagedPermissionRulesOnly`, `allowManagedDomainsOnly`; but the first key drops the `d`-scoped
   `--allowedTools` rules, E36, so it loses the per-worker write scope, 3.4); (c) refuse the start on widening keys
   (needs an A1 amendment, check-then-use); (d) `--setting-sources` without `user` (undocumented). The profile does not ship
   before this is decided and the S4 hostile-user-settings probe passes.
8. **Q8, the egress list (NEW).** Recommendation: `github.com,api.github.com,codeload.github.com,proxy.golang.org,sum.golang.org`.
   `storage.googleapis.com` and `objects.githubusercontent.com` are added only on S4 evidence. The maintainer accepts the
   stated channels: any-token GitHub and domain fronting.
9. **Q9, pre-existing sessions under a worker root (NEW).** Only sessions Cirak created through `create_session` get the
   worker profile (recommended), or every session under a worker root (simpler, but it makes old interactive transcripts
   write-capable)?
10. **Q10, the shared OS user (NEW).** The maintainer explicitly accepts that the Bridge, OpenCode and all workers share the
    `cirak` uid until the per-user follow-up (5.3 item 1), with the residuals of 5.3, or the migration waits for that
    follow-up. Recommendation: accept it for workers A and B only after S4 passes in full, with Q6 and Q7 decided.

## 10. Consequences and limitations of this record

- Facts quoted from HELP were read on 2.1.339, not the pinned 2.1.333. The documentation pages are current pages, not
  versioned to 2.1.333. U1 to U12 are open. S4 decides them, and the design fails closed where they fail.
- `[S]` quotes are summary-grade: the 2.1.333 changelog note in E19, and the domain-fronting sentence in E33. E19's semantics
  now come from the sandboxing page verbatim.
- U9 to U12 were added in revision 2, and U13 to U15 in revision 3. Every U-item has a "does not ship" outcome or a named
  fallback (section 0). U15 is a GitHub permission fact. It gates Q6 option (a) and the migration, not the code slices.
- That git honours `GIT_CONFIG_GLOBAL`, and the exact credential-helper line, are not cited from a document here. The S4
  positive control (j) decides them.
- Q6 to Q10 are new and open. This record recommends but does not decide them. In particular, Q6 is a change to how
  authority is signalled between the planner and the workers, and that is the maintainer's decision.
- Section 4's process scan is Linux-only, so the worker profile is Linux-only. macOS keeps the read-only profile.
- The worker profile widens what a Claude run can do from "disclose files the deny list missed" (A1) to "run commands as
  the `cirak` user inside the sandbox". The size of that difference rests on the sandbox, which is why Q2 is a question.
- Nothing here changes the read-only profile, the two-user mode, OpenCode `create_session`, or any D-item. D60's
  "When it ships, the tmux/`/loop` interim for A and B (D59) is retired" is carried out by section 6, after the
  maintainer's decisions.

## 11. D81: account extensions under an approved set (task #1251)

D81 (maintainer, 2026-12-18, #117) amends sections 3 and 4 (the init check `plugins==0`, `mcp_servers==0`; the worker settings `syncClaudeAiPlugins:false`, `disableClaudeAiConnectors:true`). **Live evidence** (desk and maintainer, pinned 2.1.333): six `@builtin` plugins load in every `-p` run (`cc-plugin-sec-default`, `-agents-md`, `-telemetry`, `-privacy`, `-plugin-authoring`, `-verbs`), so the old rule refused every worker session with `IDENTITY_MISMATCH`; with the two settings flipped, 2 synced plugins (12 bundled MCP servers) and 21 claude.ai connectors loaded.

### 11.1 Decisions (D81)

1. **Approved set, trust on first use, opt-in per worker profile.** `harness.claude.worker_account_extensions` (default false). The names seen are recorded as the approved set only by `cirak claude extensions approve <w>`; a new plugin or MCP server refuses the session until then. Removals are fine. The pinned version's builtin plugins are in the set in **both** modes.
2. **Write tools need approval; read tools run freely** (see 11.4: this decision is only partly deliverable today).
3. **Noise connectors are denied** by default (`harness.claude.worker_mcp_deny`): Indeed, ZipRecruiter, Expedia, Kiwi.com, lastminute.com, Windsor.ai, Remesh, Metaview, Crossbeam.
4. **The Cirak connector is always denied**, not configurable.
5. Hooks stay off (`disableAllHooks` unchanged).

### 11.2 Mechanism (documented Claude Code facts only; read from the official pages by a read-only subagent on 2026-12-18, **not re-run live**)

- **Denial by name.** `deniedMcpServers` is accepted from "any settings scope", and a match in "managed settings, user settings, or the `--settings` flag" is blocked and "stays blocked even if it's on the allowlist" (https://code.claude.com/docs/en/managed-mcp). It covers "the claude.ai connectors it fetches", by `serverName`, which for a connector is the display name returned by claude.ai (`{ "serverName": "claude.ai Slack" }`), exact match; the page warns the display name "can change". Cirak renders `{"serverName":"claude.ai <name>"}` for the Cirak connector and every `worker_mcp_deny` name into **both** the inline `--settings` document and the pinned user `settings.json`.
- **Denial by tool.** Permission deny rules `mcp__<server>__*`; connector tools appear as `mcp__claude_ai_<server>__<tool>`, with `.` and spaces turned into `_`; "if a tool is denied at any level, no other level can allow it" (https://code.claude.com/docs/en/permissions). Cirak renders `mcp__claude_ai_<name>__*` into `permissions.deny` of both documents.
- **Not used: `serverUrl`.** The docs allow `serverUrl` matching, but the per-connector URL of a claude.ai connector is **not published** (only the proxy host is named), so a URL denial of the Cirak connector from Cirak's own configuration cannot be written without inventing a value. **Consequence:** the Cirak connector is denied by its display name (`CIRAK MCP`, live `claude.ai CIRAK MCP`), which is user-editable. Backstop: `checkInit` refuses any session whose MCP names contain `cirak` (case-insensitive), approved or not. A connector renamed to something without `cirak` is a new name and is refused until approved, and `approve` shows it; the maintainer must not approve it (DESIGN-QUESTION 1).
- **Init shape (documented):** `plugins: [{name, path}]`, `mcp_servers: [{name, status, source?}]`; `status` is `connected|failed|needs-auth|pending|disabled` and claude.ai connectors connect asynchronously, so **status is never read**.

### 11.3 The check

`checkInit` for a worker run: the observed plugin names must be within the builtin baseline plus the approved plugins, and the observed MCP names within the approved MCP names (none with the opt-in off); names are compared exactly after a closed-character-set check (a name outside letters, digits, space and `. _ @ : + / -`, 64 bytes, can never be approved). A new name ends the run `unknown` with the **distinct** reason `EXTENSIONS_UNAPPROVED`, the error `EXTENSIONS_UNAPPROVED: extensions_unapproved=plugins<N>_mcp<M> (<names>): run `cirak claude extensions approve <w>` on the host` (names only, never a path, URL or value; the closed turn-end detail carries counts). A denied name (Cirak, or in `worker_mcp_deny`) is refused as `extensions_denied` even if the store lists it. A list that is absent or has an element with no name is `extensions_unknown` (refused). Hook events before init still refuse. Every other init check is unchanged, and a failure of any of them stays `IDENTITY_MISMATCH`.

### 11.4 Write tools: what is deliverable (DESIGN-QUESTIONs)

The worker runs in `dontAsk`. The docs say `dontAsk` "denies every call that would otherwise prompt", MCP tools are not in the set that needs no approval, and `readOnlyHint` "changes nothing" for permissions. Cirak adds **no** allow rule for any MCP tool, so every connector tool falls to the permission path, which under `dontAsk` is a **denial**.
- **DESIGN-QUESTION 2 (read tools).** D81 item 2 wants read tools to run freely. The only documented way is an explicit allow rule per tool name (`mcp__claude_ai_<server>__<tool>`); there is no documented read-only distinction. Do the maintainer want a per-connector read-tool allow list (a new key and a review of each tool's behaviour), or is "connectors are listed and approved but no tool runs" the first step? As built: **no connector tool runs**.
- **DESIGN-QUESTION 3 (approval of writes).** Routing a write to Cirak's reject_only or to a console approve needs a permission prompt path for Claude Code (`--permission-prompt-tool` or a `PermissionRequest` hook), which ADR-024 A2.2 parked (D52 Q5; the input schema is NOT FOUND in the docs) and D81 item 5 keeps hooks off. As built: a write is denied, not approvable.
- **DESIGN-QUESTION 1 (Cirak connector by URL).** Can the maintainer or the desk read the connector's URL from a live init (`mcp_servers[].source`, runbook probe (t))? If so, `serverUrl` denial from Cirak's `server.public_origin` is a small follow-up.

### 11.5 Threat notes

- **Connector traffic is not covered by `worker_egress`.** It goes to Anthropic's connector proxy, not through the sandbox's `allowedDomains`; an injected worker can use an approved read-capable connector to read the account's mail, chat or documents (none runs as built, DESIGN-QUESTION 2) and, with a future allow rule, to write to them.
- **A plugin's MCP server runs outside the Bash sandbox** (a stdio MCP server is a process Claude Code starts, not a sandboxed Bash command). Approving a synced plugin approves its servers' code and their reach. The approved set is names, not hashes: an approved plugin whose content changes upstream keeps its name (limitation).
- **Repository-sourced prompt injection.** Text in the repository can instruct the worker to use a connector; with no allow rule no connector tool runs, and when read tools are later allowed the injection can read what they reach.
- **TOFU.** The first observed set is what the maintainer approves; a hostile plugin present at the first observation is approved by a careless `approve`. `approve` therefore shows every name and needs a typed confirmation.
- The approved and observed files are in the Cirak state directory, which is in every Claude run's deny list; the worker cannot read or write them. Nothing in the Bridge writes the approved file; a refused run writes only the observed file (names only).

### 11.5a Hardening from review #1263 (task #1272, no behaviour change of the decisions)

- **The approved-extension directory is a protected path.** `WorkerPolicy.ExtensionsDir` (`<state>/claude-worker-extensions`) is refused when a worker root overlaps it (either contains the other, or the lifecycle root contains it) with `a worker root overlaps the approved-extension directory`, by the same `WorkerPolicy.Check` that `cirak doctor`, `config check` and the start all call, and it is in every run's deny list (every tool, the path and its subtree), so a misconfigured root cannot let the worker read or write its own approved set.
- **The store never dereferences a failed Stat.** `Load` (and its directory check) refuse with `ErrExtensionStore` when `Stat` or `Lstat` fails, instead of reading the result of a failed call.
- **The Cirak connector backstop is case-insensitive and separator-blind in practice.** `IsDenied` lower-cases the name and looks for `cirak`, so the live display name `CIRAK MCP` (space, upper case), `CIRAK_MCP`, `Cirak MCP` and `cirak-mcp` are all refused as `extensions_denied` even when the approved set lists them; tests pin these spellings. A connector renamed to something without `cirak` is still only a new name (refused until approved), which is the limit stated in 11.2.

### 11.5b Worker create uses the approved set (task #1281, live S4 blocker on rc.10)

Live on rc.10 a worker `create_session` ended `UNKNOWN_OUTCOME: identity_mismatch=true` and `extensions show` stayed empty: `newCreateRun` built the Machine without `Extensions`, so the init check took the older "no plugin, no server" branch and failed on the builtin baseline alone, and the observed names were never recorded (that needs `r.worker`). Now `preflightWorkerCreate` builds the same `workerExtensionPolicy` as a run, replaces the Machine (the bootstrap's tools stay `[]`) and sets `r.worker` (never used for the argv, which keeps its `r.create` case first, nor for the mid-run holder scan, which skips a create). A refused bootstrap is `EXTENSIONS_UNAPPROVED`; `create_session` reports it as its own `UNKNOWN_OUTCOME` message naming the approve command, not `identity_mismatch=true`, and never retries. An unusable approved file refuses before the creation record is written. A read-only (non-worker) create is unchanged.

**Connector tools in init.** With a policy the init `tools` list may carry `mcp__<server>__<tool>`; those names are not compared as built-in tools (the server names are checked by the extension check, and the Cirak connector is denied by name), every other tool is compared exactly. This holds for runs too. **Not verified live:** that the CLI lists connector tools in `tools` (the rule is harmless if it does not).

**DESIGN-QUESTION (not decided; the latch stays).** With `syncClaudeAiPlugins:true` the CLI may emit `system/plugin_install` before `init`; today any pre-init `hook_*`/`plugin_install` event is `IDENTITY_MISMATCH` (`pre_init_hook_event`). Allowing `plugin_install` under the opt-in would need the plugin name from that event to be checked against the init and the approved set; the event's shape is not decoded here and not documented in the pages read, so it cannot be done safely without a live capture. Ask: should a live capture of the pre-init event (names only) be taken on rc.11 before the latch is relaxed?

### 11.7 D82 as built: an unreadable candidate is classified by `comm` (task #1285)

Live (rc.11), every `send_prompt` to a worker session was refused `SESSION_BUSY interactive_holder`: the counted processes were `(sd-pam)`, systemd's PAM helper, which is non-dumpable, so `/proc/<pid>/exe` is unreadable even to the same uid, and the old rule counted every unreadable candidate. **D82 amends section 4:** `ProcFS` gains `Comm(pid)` (`/proc/<pid>/comm`; the read is bounded to 16 bytes plus the newline, the newline is trimmed, environ is still never opened and the recorded-open sentinel test covers it). In `HolderScan` a same-uid process whose `exe`, `cwd` or Node `cmdline` cannot be read (anything but `fs.ErrNotExist`, which still means vanished) is counted only when its comm is `claude`, `node`, matches `^[0-9]+(\.[0-9]+)+$` (the installed binaries are named by their version) or cannot be read either (not `ErrNotExist`); `(sd-pam)`, `bash`, `systemd` and the rest are not candidates. An unreadable **owner** still counts (the owner rule is unchanged), and a readable claude is judged by its cwd as before. **Accepted trade-off (D82):** a same-uid process can set its own `comm`; the scan guards against an accidental interactive claude, not a same-uid adversary, who could write the transcript directly anyway. The D74 session scan (`sessionholders.go`) has no "unreadable counts" branch: it already classifies an unreadable exe by its command line (review #1229 P2-2) and reads no comm, so it is unchanged.

### 11.8 Managed settings precondition and U13 (task #1294, live S4 on rc.12)

**U13 answered:** on Claude Code 2.1.333 the comma-joined `--allowedTools` value works (the live S4 run, 2026-12-19). **Managed-settings
precondition:** the same run denied every write and every non-read-only Bash under `dontAsk`, positive controls included, although `--allowedTools`
was correct, because the host's `/etc/claude-code/managed-settings.json` had `"allowManagedPermissionRulesOnly": true` (left from the Harness Bridge
read-only profile, 2026-11-16): Claude Code then ignores every allow rule of the CLI, `--settings` and the user scope. With only that key removed the
same run wrote inside `d` with 0 denials. As built: `cirak doctor` (`cmd/cirak/claudemanaged.go`) reads the documented managed-settings files of the
platform read-only (`managed-settings.json`, then `managed-settings.d/*.json` alphabetically; https://code.claude.com/docs/en/managed-settings) and
refuses that key for the worker profile (a warning in `single_user` without workers); `allowManagedMcpServersOnly`, `allowManagedHooksOnly`, a managed
`permissions.deny` and the sandbox keys are informational lines, names and booleans only. A file that cannot be read or parsed is a warning. The
runbook records two more S4 findings: the sandbox masks `.git/config` (workers push with `git push origin <branch>`, not `-u`), and `curl` asks for
permission under `dontAsk` (probe the network with `git ls-remote` or `gh`). **Not verified live:** the macOS and Windows paths (documented only).
Review #1298 (task #1301): a managed path is opened non-blocking and read only when it is a regular file (the drop-in directory only when it is a
directory), so a FIFO, a device or a socket in its place is a warning ("not a regular file" / "not a directory") and never hangs the doctor; a symbolic
link is followed like an ordinary open (whether Claude Code follows one is **UNVERIFIED**); paths are printed quoted, so a control byte in a file name
never reaches the terminal. **Limits:** the doctor reads the file sources only; the managed policy that the same page lists through **macOS MDM**
(`com.anthropic.claudecode`) and the **Windows registry** (`HKLM\SOFTWARE\Policies\ClaudeCode`) is not read
(https://code.claude.com/docs/en/managed-settings), so "no managed settings file" says nothing about those. **`cirak config check` and the Bridge start
do not run this check**: a host with the key starts, and its workers are denied at run time; a start-time line is a follow-up for the maintainer.

### 11.9 D93 as built: the holder scan's diagnostic, descendants and families (task #1497)

Live S4 probe k interrupted worker runs with `concurrent_writer` while no second claude was open. **D93 amends section 4**
(the text there is updated): (1) every `concurrent_writer` decision names its tripping processes in `stop_detail` and one
log line (`HolderScan.HolderHits`; the tool contract gains `stop_detail`, additively); (2) `ProcFS` gains `PPid`
(`/proc/<pid>/stat`, parsed after the last `)`, bounded to 4 KiB), and a descendant of the run's own child is exempt unless
its command line names the session; (3) the families are narrowed (`claudeHolderFamilies`, `cmd/cirak`) and a family may be
one file (`underAny` matches the exact path). Limits: a process re-parented to init or a subreaper (its parent exited) is
no longer a descendant and counts; a claude reached through another symlink than the configured command, started by
`node <that link>`, is not matched by the narrowed families; the workspace agent's family (`/opt/cirak/bin`, in the
container) is unchanged; the warning lists only the family directory's top level.

### 11.6 As built (task #1251)

`internal/adapters/claudecode/extensions.go` (policy, baseline, deny names, `Compare`), `decoder.go` (`PluginNames`, `MCPNames`), `state.go` (`Config.Extensions`, `EXTENSIONS_UNAPPROVED`), `worker.go` (`deniedMcpServers`, `mcp__claude_ai_*` deny rules, the two flags per mode), `internal/claudewire/extstore.go` (the 0600/0700 atomic store), `runner` (policy per run, observed recording), `cmd/cirak/claudeextensions.go` (`show`/`approve`), config keys `harness.claude.worker_account_extensions` and `harness.claude.worker_mcp_deny`, `config check` lines, the runbook probes (m) to (t). **Not verified live:** the builtin plugin names (`BuiltinBaseline` is the D81 text; the shape of `plugins[].name` is the documented `{name, path}`), the display name of the Cirak connector, and that `deniedMcpServers` from `--settings` removes a claude.ai connector from init (documented, not run).

**As built (task #1248, live S4 blocker).** `CheckSandboxTools` (the one function the worker start and `cirak doctor`/`config check` both call) refused every symbolic link, so a stock Ubuntu 24.04 install, where `/usr/bin/socat` is a link to `socat1`, could not run the profile. It now follows a link chain: a plain executable regular file that is not group or other writable is accepted exactly as before (no new rule for it, and no directory check); a symbolic link is accepted only when the walk, component by component (so a directory link such as `/bin` on a merged-`/usr` system is followed too), passes these rules: at most **8** links; every link owned by **root or the service user** (a link's own mode bits mean nothing); every **directory** the walk enters (from `/`) owned by **root** and not group or other writable; the final element an **executable regular file** owned by root or the service user, not group or other writable. Anything else is refused with a `PathFault` naming the **exact element** (the link, the directory, the target, or the link whose target is missing); a refusal in one PATH directory does not hide a good copy in a later one. The service user is the Bridge's effective uid. The link reader is a second, optional half of the lstat seam (`claudecode.Readlinker`: `OSFS.Readlink`, and in `doctor` `os.Readlink`); a filesystem seam without it still refuses a link (the strict reading). The pure-core guard test allows `syscall.Readlink` for this (read-only, like `Lstat`). **Limits:** the check is a check, not a lock: a root-owned link or file replaced between the check and the run (by root) is not seen; the sandbox being ACTIVE is still shown only by a worker run (ADR-035 S4 probes d and e); UNVERIFIED on the maintainer's real Ubuntu host (the live `ls -l` of `/usr/bin/socat` was not read here). **Limits added by review #1264 (N2, N3; no behaviour change):** (a) the PATH search accepts a good tool in a later directory even when an earlier directory holds a refused copy, while the real child resolves the **first** match in PATH order, so what the check approves can differ from what runs; it needs write access to an earlier PATH directory (stock `/usr/local/bin` is root-owned; `harness.claude.path` is operator-set), and plain files always had the same property. (b) The "service user" is the **effective uid of whoever runs the check** (`os.Geteuid()` at start-up of the process): the Bridge's own at the worker start, but `cirak doctor` and `config check` run as the administrator who types them and then trust **that** user's files, not the service user's. Both are stated limits; neither is changed here.

**As built (task #1284).** A `create_session` whose bootstrap init verification refuses (`IDENTITY_MISMATCH` or, for a worker root, `EXTENSIONS_UNAPPROVED`, the expected first result of a new approved set, D81) releases its own session guard after the live release check; see ADR-020 "As built (task #1284)". The create still returns its refusal; only the hand `release-guard` step is gone.

**As built (task #1307, live S4 finding on rc.12).** With `harness.claude.worker_account_extensions` on, worker runs completed with no `EXTENSIONS_UNAPPROVED` and `cirak claude extensions show` said `observed: nothing`, while the same CLI with the same `CLAUDE_CONFIG_DIR` and the same Cirak-written `settings.json` (`syncClaudeAiPlugins: true`, `disableClaudeAiConnectors: false`), started by hand, listed the account's plugins and `claude.ai` connectors in `system/init`. The only difference was the child environment: `ScrubEnv` put `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` in every child, so **D81 never took effect**. Now a **worker run with the opt-in on** does not carry that umbrella; it carries the switches the official pages list by name (https://code.claude.com/docs/en/data-usage; `DISABLE_TELEMETRY=1` was in this list until D88 removed it, see task #1360 below): `DISABLE_ERROR_REPORTING=1`, `DISABLE_FEEDBACK_COMMAND=1`, `CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY=1`; `DISABLE_AUTOUPDATER=1`, `DISABLE_UPDATES=1`, auto memory and checkpointing off stay as before. Opt-in off, single-user and read-only children are **unchanged** (the umbrella stays). **The create bootstrap of a worker root with the opt-in on carries the same switches as a worker run** (review #1317 P2-1; `EnvConfig.CreateAccountExtensions`, set from the policy in `runner/run.go`), so the init check of the create (`EXTENSIONS_UNAPPROVED`) sees the account's extensions; with the opt-in off the create is unchanged. `cirak doctor` / `config check` print two lines, as the code prints them (`cmd/cirak/claudesingle.go`; golden: `TestNoDoctorLinePromisesConnectorsWhileStrictMCPConfigStays`, `TestWorkerConfigSaysAccountExtensionsAllowSync`): `harness.claude.worker_account_extensions (D81): the account's synced plugins load under a per-worker approved set (`cirak claude extensions show|approve <worker>`); claude.ai connectors: see below; the Cirak connector and N named connector(s) never load` and `account extensions on: claude.ai plugin sync is allowed for worker runs (the child environment carries no CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC for them; telemetry, error reporting, the feedback command and the survey are switched off one by one, and DISABLE_TELEMETRY may also stop feature-flag fetching: UNVERIFIED, ADR-035 DESIGN-QUESTION B); claude.ai connectors stay blocked by --strict-mcp-config until the maintainer decides (ADR-035 DESIGN-QUESTION A)`. No doctor line promises that connectors load while the flag stays (review #1330 P2-1, task #1333). **What is and is not documented:** the official pages (https://code.claude.com/docs/en/env-vars, `/data-usage`, `/settings`, `/mcp`) list what the umbrella turns off (auto-updates, telemetry, error reporting, the feedback command, release notes, PR status badge checks, availability checks, feature-flag fetching) but say **nothing** about claude.ai plugin sync or connectors, so the cause is the live comparison above, not a documented rule (UNVERIFIED in the docs; to be confirmed by S4 probes m and o). **Correction (review #1317 P3-1):** `DISABLE_BUG_COMMAND` is the **older name, also accepted**, of `DISABLE_FEEDBACK_COMMAND` (the one used here), and `DISABLE_AUTOUPDATER` and `DISABLE_UPDATES` **are documented** on the env-vars page; both facts are from review #1317's verbatim read of that page (a read-only subagent), since my own read of the same page did not reach those lines. **Not set, on purpose:** `CLAUDE_CODE_DISABLE_FEATURE_FLAGS`, and any switch for release notes, PR badge and availability checks (none found); so with the opt-in on those calls may be made. **But see the telemetry question below: `DISABLE_TELEMETRY` itself is documented to disable feature-flag fetching.** **Limits:** the claude.ai sync and connector traffic itself goes through Anthropic and is not covered by `worker_egress` (already stated in D81).

**Open points of review #1317 (task #1324), recorded without deciding.**

*1. `--strict-mcp-config` is kept in every argv (P1-1; DESIGN-QUESTION A).* The maintainer's live check showed the umbrella explains the plugins only: the 11 claude.ai connectors stay out because the worker argv also carries `--strict-mcp-config`. What the official pages say (read-only subagent, cited by URL, output treated as data): https://code.claude.com/docs/en/cli-reference describes the flag as "Skip the MCP servers configured in places such as `.mcp.json`, `~/.claude.json`, or a plugin, and load the ones you pass with `--mcp-config`" (so plugin MCP servers are excluded under it; a model summary of the page, not verbatim). **Whether it also excludes claude.ai connectors: NOT FOUND** on any page read. The conditions the desk set for dropping it for worker runs and worker create with the opt-in on are **not all verifiable**: (i) `--setting-sources user` keeps a repository's `.mcp.json` out: **NOT FOUND** (the pages describe `--setting-sources` for settings files and do not say that `user` alone excludes the project-scoped `.mcp.json`; the mcp page names `.mcp.json` "project-scoped"); (ii) `enableAllProjectMcpServers: false` and an empty `enabledMcpjsonServers` hold a repository server back: the settings reference (https://code.claude.com/docs/en/settings-reference, index table, read verbatim by a read-only subagent in task #1333 and by review #1330) describes `enableAllProjectMcpServers` as "Approve every server in project `.mcp.json` files without a prompt" and `enabledMcpjsonServers` as "Approve specific servers from a project's `.mcp.json`" (scope: any settings file); **their defaults are NOT STATED** in the index table (the per-key detail sections were not in the verbatim part that was read), so what an unset or empty value holds back stays **UNVERIFIED**, and today the inline settings document carries **neither key**; (iii) the mcp page states, in a model summary, that in `claude -p` runs Claude Code "can't show that prompt: it loads project-scoped servers without asking" (summary, not verbatim), and a worker run is a `-p` run; (iv) the D81 approved-set check compares the **init** list after the process started, so a repository's **stdio** server would already have been spawned outside the Bash sandbox when the check refuses the run. Because (i) to (iii) cannot be verified and (iv) is a property of the design, **the flag stays** (pinned by `TestStrictMCPConfigStaysInEveryArgvEvenWithTheOptIn`, and the checkers refuse an argv without it). **DESIGN-QUESTION A for the maintainer:** (1) keep the flag, so D81 admits the account's plugins but not claude.ai connectors (what is built); (2) run S4 probe (v) first (docs/runbooks/ADR-035-S4-live-check.md) on the pinned CLI with a harmless canary server in a scratch repository's `.mcp.json`: if `--setting-sources user` (plus the two inline keys) provably keeps it out, drop the flag for the opt-in in a follow-up slice with that evidence; (3) find another mechanism that admits connectors only (no documented one was found).

*2. `DISABLE_TELEMETRY=1` and feature-flag fetching (P1-2; DESIGN-QUESTION B, **answered by D88: see "As built (task #1360)" below**).* The env-vars page is documented, per review #1317's verbatim read, to say that `DISABLE_TELEMETRY` "also disables feature-flag fetching"; the mcp page (verbatim, read by me) speaks of "Sessions where you turn off telemetry or feature-flag fetching, for example with `DISABLE_TELEMETRY`". A model summary of the env-vars page places claude.ai skills and plugin sync among the features that need feature-flag fetching (summary, not verbatim). **So the earlier sentence "the pages do not say whether feature flags gate sync or connectors" is withdrawn:** the pages suggest they may, and **whether the opt-in's plugin sync survives `DISABLE_TELEMETRY=1` is UNVERIFIED until the S4 live probe (u) measures it**: the maintainer's live check removed only the umbrella, not `DISABLE_TELEMETRY`. This record does **not** decide the telemetry policy. **DESIGN-QUESTION B for the maintainer:** with the opt-in on, (1) keep the four switches as built (telemetry off, the sync may be lost; then probe (u) fails and the answer is 2 or 3); (2) drop `DISABLE_TELEMETRY=1` and accept telemetry for these runs (a data-flow decision: see https://code.claude.com/docs/en/data-usage); or (3) another documented mechanism (none found). Probe (u) decides what is true; the maintainer decides what is allowed.

**As built (task #1360, D88): telemetry for worker runs with account extensions; DESIGN-QUESTION B answered.** Live probe (u) on rc.13 (worker `cws4`, pinned 2.1.333, the worker's own `CLAUDE_CONFIG_DIR`, `--setting-sources user --strict-mcp-config`, `system/init` only): with all four switches (as built until now) the plugins were the six `cc-plugin-*` builtins minus `cc-plugin-telemetry`, with no `design` and no `engineering`; **without `DISABLE_TELEMETRY` and the other three kept**, `design`, `engineering` and all six builtins loaded; with none of the four, the same as the previous line; MCP stayed 0 in every case. So `DISABLE_TELEMETRY=1` **alone** stops the claude.ai plugin sync, and `DISABLE_ERROR_REPORTING`, `DISABLE_FEEDBACK_COMMAND` and `CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY` do not. **D88 (maintainer):** for a worker run with `harness.claude.worker_account_extensions` on, the child environment no longer carries `DISABLE_TELEMETRY=1`; it keeps `DISABLE_ERROR_REPORTING=1`, `DISABLE_FEEDBACK_COMMAND=1`, `CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY=1` and every common switch (`DISABLE_AUTOUPDATER=1`, `DISABLE_UPDATES=1`, auto memory and checkpointing off). Built in `internal/adapters/claudecode/env.go` (`accountExtensionsEnv` has three entries); the table test `TestEnvTelemetrySwitchesPerRunKind` pins the exact set per run kind (plain, single_user, worker with and without the opt-in, create with and without). **Every other run kind is unchanged:** single_user, read-only, a worker without the opt-in and a create without it keep the umbrella `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` (which already covers telemetry) and no individual switch. **The create bootstrap of a worker root with the opt-in on follows the worker run** (it carries the same three switches, review #1317 P2-1): its init check must see the same plugins a worker run would, otherwise `EXTENSIONS_UNAPPROVED` could not fire at create; this reading of "create unchanged" in D88 (a create *without* the opt-in) is recorded as a DESIGN-QUESTION for the maintainer in the task report. The doctor line now says what was verified (`telemetry is allowed for these runs because it carries the plugin sync ... D88`) instead of UNVERIFIED. **Data flow, as D88 decides:** telemetry (see https://code.claude.com/docs/en/data-usage) is allowed for these runs; error reporting, the feedback command and the survey stay off; claude.ai connector traffic and plugin MCP servers stay as stated in D81 and DESIGN-QUESTION A (untouched; `--strict-mcp-config` stays).

**As built (task #1310, D85 item 3).** `cirak doctor` prints a **fix block** under each host blocker it can detect (`cmd/cirak/doctorfix.go`): the exact commands, who runs them (`root`, or `the service user` named when the doctor knows the invoking account), and a one-line why. Blocks exist for: missing `bwrap`/`socat` (package names for apt, dnf, zypper, pacman, apk); a sandbox helper element refused for a link, owner or mode (the exact element the check names: `ls -ld`, `chown root:root`, `chmod go-w`); `kernel.apparmor_restrict_unprivileged_userns=1` (new read-only check of `/proc/sys`, a warning, with an `/etc/apparmor.d/bwrap` profile that allows only `/usr/bin/bwrap`); `allowManagedPermissionRulesOnly` in a managed settings file (backup that keeps owner and mode, then `jq 'del(...)'`); a passed or near token deadline (`cirak token rotate`); a held session guard whose child exited (the `release-guard` command with the session, the execution and the socket filled in; ids validated as before); a worker directory that does not exist, is too open, has another owner or is a link. Every path is printed through a quoter that replaces control bytes, so a hostile name cannot inject a command or an escape sequence; no value from a file is printed. **`--fix` now also offers `chmod 0700`** for a worker directory of the caller whose only problem is its mode (O_NOFOLLOW|O_DIRECTORY, owner checked on the same descriptor, same prompts, `--yes`, `--dry-run`); it never runs sudo and never runs a printed command. **Not done, and why:** (1) the AppArmor profile text is the known Ubuntu 24.04 pattern and is **UNVERIFIED on a real host** here (no host contact); (2) a **stale Bridge unit of another user** is not detected (listing another user's units needs root or that user's session) so there is no block for it, a DESIGN-QUESTION: should `doctor` run as root with `--from-unit` to see it, or is a documented hand check enough? (3) `--fix` does **not** release a held guard: the release needs a ticket and the admin socket and is the operator's act (ADR-021 D14 Q3), so the block prints the command; (4) `--fix` makes no config backup because it changes no config file (the managed settings file belongs to root and is only a printed block).

**As built (task #1311, D85 item 4: approval from the console).** D85 amends D81 item 1: the observed extension set can also be approved from the console. `claudewire.ExtensionStore.ExtensionView` and `ApproveObserved` (`internal/claudewire/extapprove.go`) are the one place that classifies and writes; they use the store and the `Save` of the CLI. A row is `approved`, `new` (observed, not approved), `denied` (a connector the deny list or the `cirak` marker names: listed, **never approvable**, never written) or `removed` (approved, no longer observed: the action drops it); a plugin is never `denied`, as in the CLI. The page (`GET /workers/{name}/extensions` on the dashboard, read through the read-only `dashboard.ExtensionsSource`) shows the names only and offers "Approve the observed set" only when the opt-in is on, a refused start has been observed and at least one name is new or removed. The action is `POST /workers/{name}/extensions/approve` with `{"digest":...}` through the console gate (ADR-031 amendment D85) to the Bridge's `console.extensions_socket`. The digest is the SHA-256 of the **approved and the observed names** the page was built from; the Bridge re-reads both files and refuses `stale` (HTTP 409, nothing written) when either changed, and refuses `account_extensions_off`, `no_observed_set`, `nothing_to_approve` the same way, each with zero writes. The approved set written is exactly the observed names minus denied ones. One approval runs at a time in the Bridge. **Audit:** the gate writes `event=worker_extensions_approve source=console_gate` with the operator, the route, the worker name, the outcome and, when accepted, `names`; the Bridge writes the same event with `source=console_socket`; the line carries the time of the log and never a name, path or digest. **No approval through MCP, ever:** nothing in `internal/mcp`, `internal/mcpclient`, `internal/dashboard` or `internal/console` imports the store (a test scans them). **Limits.** (1) The extensions socket is `0700` in a `0700` directory and `0600`; ADR-040 section 3.1's fail-closed same-uid rule is built (task #1359, ADR-040 section 11): `config check` refuses the key, the start opens no socket, every approval asks again and the page offers no approve control while the harness listener runs as the Bridge's uid or its owner cannot be determined, so the same user can no longer be offered a console approval (the worker sandbox's deny of the approved-extension directory does not cover a socket in another directory, which is why the rule is needed); (2) there is no link to the page from the sessions or agents list: the operator opens `/workers/<name>/extensions`; (3) the page has no JSON twin; (4) the CLI `show` and `approve` keep their own copy of the classification; they agree on the cases tested but are not yet one function.

**As built (task #1379, live S4 finding on rc.14): a refused worker start is `failed` and frees the session.** The first worker run after D88 was refused as designed (`EXTENSIONS_UNAPPROVED: extensions_unapproved=plugins2_mcp0 (design, engineering)`) but ended `unknown` with `exit.class: zero` and **kept the session guard**, so after `cirak claude extensions approve` the next `send_prompt` was `SESSION_BUSY` and every approval needed a manual `cirak admin release-guard` (D85: "one approval, then it runs"). Now a worker start (`send_prompt` on a worker session) whose init is refused **only** for an unapproved or denied extension is a **definite failure**: state `failed`, `error` `EXTENSIONS_UNAPPROVED: <closed detail> (<names>): run `cirak claude extensions approve <worker>` on the host`, the child interrupted, the guard released once the child is reaped, the observed names recorded for `show` and `approve`, and the history turn ends `failed` (row 0, reason `EXTENSIONS_UNAPPROVED`). It is definite because the event that refused it is `system/init`, before any model turn, and every other check of that event held: the session id, the directory, the permission mode, the login, the version and the tools (`claudecode.definiteStartRefusal`, the one rule; `Config.FailOnExtensionRefusal`, set for the worker start only).
- **Which other start refusals have the same defect, and what was decided.** Every row-0 refusal of ADR-021 section 3 keeps its guard today. **Left as ADR-021 has them (unknown, guard kept), by the rule above:** a wrong `session_id`, `cwd`, `permissionMode`, `apiKeySource` or version, a tool set that is not exact, lists the CLI did not report (`extensions_unknown`), an unreadable init, a hook event before the init, and any of these beside an extension refusal: each says the child may have been something other than the run the Bridge asked for, which the Bridge cannot prove either way (ADR-021 section 4). They keep the manual `release-guard`; a create bootstrap's refusal keeps its automatic release (task #1284). **DESIGN-QUESTION:** should the refusals whose facts the Bridge did verify (a wrong `permissionMode`, `apiKeySource`, version or tool set with the right session and directory) also be `failed`? *Recommendation:* no for now (ADR-021 says "the Bridge cannot prove what ran under the wrong mode"); each would need its own D81-style evidence; the shared helper makes it one line per class if the maintainer wants it.
- **A create bootstrap is unchanged** (the flag is off there): it ends `unknown` and is released by the #1284 auto-release with its audit line. **DESIGN-QUESTION:** make the create refusal `failed` too, so both paths read the same? *Recommendation:* yes, in a later task that keeps the auto-release's live process-group check and its audit. *Answered by D89 item 1.2: yes; built in task #1433 (below).*
- **No user message counted as delivered.** Nothing counts messages on a `failed` verdict: the history keeps the turn (the prompt as sent, then `turn_end` `failed`), replaying the same idempotency key returns the same failed execution, and a new key starts a new run, which is what the approval flow uses.
- **Builtins (P3).** `cirak claude extensions show|approve` and the console page listed the six `cc-plugin-*` plugins of `claudecode.BuiltinBaseline` as "new plugin". They are shown as **builtin** (CLI: "builtin plugin (no approval needed)"; console row state `builtin`), are never new or removed, and alone make "nothing to approve". **They are still recorded in the approved set** when an approval writes the observed names (as before; the init check accepts them either way), and a builtin that a later CLI stops reporting is not a "removal".

**As built (task #1433, D89 item 1.2): a refused create is `failed` too, and its guard is still freed by the checked release.** A create bootstrap whose init is refused **only** for an unapproved or denied extension now reads like a refused worker start: state `failed`, `error` `EXTENSIONS_UNAPPROVED: <closed detail> (<names>): run `cirak claude extensions approve <worker>` on the host`, the observed names recorded, the history turn ending `failed` (row 0), and the create's `bootstrap_outcome` `failed`. It is the same rule and the same code as task #1379 (`claudecode.definiteStartRefusal`, `Config.FailOnExtensionRefusal`, the runner's `initRefusalError`), with one more switch, `Config.ReleaseRefusalByCheck`, set for a create only: the verdict does **not** release the guard, so the #1284 auto-release does, unchanged: `ReleaseGuard` (the child exited, its process group is empty, the settle window, the re-check, the commit) and the AUDIT-01 `guard_release` line with `guard_released_by=create_init_refusal`; a process group that is not empty keeps the guard (outcome `refused`), and the operator's `cirak admin release-guard` and the doctor's "held guard" list accept that failed create as they accept an unknown one (the run-side rule `guardRecoverableLocked`). The worker start keeps its own release on the verdict (task #1379). **Unchanged:** a create refused for its identity, or for anything beside the extensions, stays `unknown` and is auto-released as before (D89 item 1.1); the `create_session` answer is still `UNKNOWN_OUTCOME` with the `EXTENSIONS_UNAPPROVED (...)` message and the key is not freed (CONTRACTS: once the bootstrap may have started, every failure is `UNKNOWN_OUTCOME`). **DESIGN-QUESTION:** should `create_session` answer this definite refusal with its own code (for example `EXTENSIONS_UNAPPROVED`, not retryable) instead of `UNKNOWN_OUTCOME`? *Recommendation:* yes, but as its own contract change (the error code set of `create_session` and its callers), not in this slice.
