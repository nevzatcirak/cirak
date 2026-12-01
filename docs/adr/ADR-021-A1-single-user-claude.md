# ADR-021 A1: single-user Claude Code mode, enabled by `cirak init`

Date: 2026-12-01 (revised the same day after reviews #688 and #689). Status: **PROPOSED** (maintainer decision **D41**,
2026-12-01, chose single-user mode; the design below is not accepted until it is reviewed and the open questions of
section 10 are answered).
This document writes no code. It amends, **for one new mode only**:

- [ADR-021](ADR-021-claude-code-adapter.md) section 1 (the wrapper), section 6 (discovery), section 8.1 (two users),
  **section 8.2 (the child's `HOME` is the caller's; two more fixed variables)** and **section 8.3 (`--safe-mode` instead
  of `--setting-sources user`, the generated inline settings, the extended post-init check)**, and its decision-summary
  sentence "Nothing is inferred from `~/.claude`";
- the Claude clause of [ADR-029](ADR-029-zero-friction-setup.md) A1 (quoted in section 3.4 with its replacement).

The two-user mode of ADR-021 (wrapper, sudoers, `hbclaude`) is unchanged and stays the hardened option.

Binding inputs: ADR-010 (single writer), ADR-011/017/018/020, ADR-021 as accepted live (R6, 2026-11-21), ADR-029 and its
D40 amendment (every user, root included, has an independent Cirak), AGENTS.md security invariants (no bypass of native
permissions, no secrets as authority, no automatic replay).

## 0. Evidence base and how claims are marked

**OBSERVED** = seen in the repository's own evidence (P6 spike 2.1.322, R6 live acceptance on Claude Code 2.1.325, form A).
**DOCUMENTED** = in an official page, cited with URL; access date for every URL below is **2026-12-01** unless another
date is given. **UNVERIFIED** = neither; the slice of section 7 that must verify it is named. Anything UNVERIFIED is a risk,
not a feature. Quotes are short; quotes marked **[S]** passed through a page summariser and are paraphrase-grade.

| Source | Used for |
| --- | --- |
| https://code.claude.com/docs/en/cli-reference | `--version`, `auth status`, `--safe-mode`, `--setting-sources`, `--settings`, `--tools`, `--permission-prompts` |
| https://code.claude.com/docs/en/headless | `-p` behaviour, `--bare` and credentials, what `-p` loads |
| https://code.claude.com/docs/en/authentication | credential location, precedence |
| https://code.claude.com/docs/en/sessions | transcript location, `--resume` lookup, `--no-session-persistence` |
| https://code.claude.com/docs/en/memory | auto memory |
| https://code.claude.com/docs/en/permissions | rule syntax, symlink semantics, Bash limits, evaluation order |
| https://code.claude.com/docs/en/settings and `/settings-reference` | scope precedence, `blockReadsOutsideWorkingDirectories`, memory and checkpoint keys |
| https://code.claude.com/docs/en/env-vars | memory and checkpoint variables |
| https://code.claude.com/docs/en/checkpointing | debug log and snapshots |
| https://code.claude.com/docs/en/managed-settings, `/sandboxing`, `/security` | managed scope, OS sandbox scope, same-user guidance |
| https://opencode.ai/docs/ (config, providers, `cli/providers`, troubleshooting, server, cli) | where OpenCode keeps its credentials and data (the OpenCode docs describe the "V2" CLI; the V1 docs site was not fetched) |
| `docs/evidence/R6_EVIDENCE_2026-11-21.md`, ADR-021 "As accepted live (R6)" | what the two-user canary proved and what it did not |
| `internal/adapters/claudecode/argv.go:41-45,61-63,160-164`, `env.go:26`; `cmd/cirak/claude.go:92`; `internal/config/schema.go:75-98` | the code this ADR amends |

Two facts about what is **already proven** matter for everything below. (1) R6 item 1 proved the **managed**
(`/etc/claude-code`) deny rule on `Read`/`Glob`/`Grep` for `~/.claude/**` (6/6 probes denied, 6/6 controls read) in a
**two-user** layout; item 6 proved the managed rule applies in `-p` with inline settings that carried **no** permission
rules. The inline `--settings` deny rules that `argv.go:61,63` builds today (`~/.claude/**`, `~/.config/anthropic/**`)
were therefore **not** the thing that was shown to work: they are UNVERIFIED. (2) R6 item 5 observed `--safe-mode`
accepted (exit 0, `mcp_servers=0`) on 2.1.325. Single-user mode cannot install a managed file (`/etc` needs root, which
D40 and D41 want to avoid), so it stands on the unproven part. That is the main reason for recommendation 1.

## 1. Decision summary and recommendations

| # | Question | Recommendation |
| --- | --- | --- |
| 1 | Threat model and mitigations | Single-user mode exposes the user's own files to the read tools **and lets the CLI itself write** (transcript append, auto memory, snapshots, debug log) into the very `$HOME` the operator's interactive Claude Code reads. The tool profile has no write tool, so the Cirak files cannot be tampered with, but the CLI's own writes must be switched off where a switch is documented and **observed** by a no-write snapshot in the canary. Keep the profile `Read,Glob,Grep` (no `Bash`, no `Edit`); refuse root; deny-rule every Cirak path actually configured, the OpenCode credential and data directories and the process surfaces; add `blockReadsOutsideWorkingDirectories`; run with `--safe-mode`; **re-run the canary in single-user form, inline rules only, before the mode is enabled by default.** |
| 2 | Admission | A `claudecode:` session is admitted when its **real project directory resolves under an allowed root** (subdirectories included), found by reading the **names** of `~/.claude/projects/*` and resolving each candidate name to real directories by walking the filesystem (section 3); a name that resolves to a directory outside every allowed root, to nothing, or to more than one place with any of them outside, is not admitted. No transcript is opened. The explicit list stays optional. Amends ADR-021 section 6. |
| 3 | Detection in `init` | `claude` on `PATH`, owned by the caller; `claude --version`; `claude auth status`; pin the exact version and the resolved binary path; **one summary line, zero new questions** in the common case; never reads a credential file; a login whose method cannot be read is "logged in (method unknown)" and does not enable the mode by default. |
| 4 | Version pin UX | `doctor` explains a drift; `cirak init --update-claude-pin` re-pins after a confirmation and the restart guard; never automatic. |
| 5 | Config surface | `harness.claude.mode: single_user|two_user` (absent = `two_user`, today's behaviour); in `single_user` `command` is the `claude` binary itself, `home` is the caller's home, `sessions_file` and `model` are optional; two new optional keys (`harness.claude.path`, `harness.claude.deny_paths`). |
| 6 | Slices | Four, section 7, each with RED-first tests and mutants and a fake CLI binary (no network, no real login). |

## 2. Threat model delta against ADR-021 section 8 (recommendation 1)

### 2.1 What changes

ADR-021 section 8.1 separates two OS users so that the user the CLI runs as **cannot read** the Bridge's token files,
lock directory, history directory, admin socket or TLS key, and **cannot write** anything the Bridge or the operator uses.
In single-user mode that separation is gone by design: the CLI child, the Bridge **and the operator's interactive Claude
Code and OpenCode** are one uid, so **file permissions protect nothing between them**. What remains is only what the CLI
itself refuses to do: its permission rules and its tool profile. The documented statement of that limit is on the security
page: "The boundary is a permission prompt, so a Bash command you approve can still write anywhere your user account can."

### 2.2 What the read tools can reach (exposure table)

| Asset (single-user, per-user paths of ADR-029 D40) | Two-user mode | Single-user, read-only profile (`Read,Glob,Grep`) |
| --- | --- | --- |
| Bridge token file (`~/.config/cirak/token*`) | unreadable | **readable** unless denied |
| TLS key (`~/.config/cirak/origin/origin.key` or own cert) | unreadable | **readable** unless denied |
| Config (roots, ACL, ports) | unreadable | readable by the tools |
| OpenCode password file named by the Cirak config | unreadable | **readable** unless denied |
| **OpenCode's own provider credentials and data** (V2: the SQLite database `~/.local/share/opencode/opencode.db` holding "Saved API keys and OAuth tokens" and **every OpenCode session and message**; the legacy `auth.json` of the same directory; `~/.config/opencode/` and any project `opencode.json`, which may reference secrets with `{file:...}`/`{env:...}`; `~/.local/state/opencode/`) | unreadable | **readable** unless denied; **this is the most valuable secret of the account and also the transcript of sessions that are not in Cirak's ACL** (DOCUMENTED, opencode.ai/docs `cli/providers`, `config`, `troubleshooting`; the exact layout is version-dependent, `opencode debug paths` prints it, and the docs read do not give a file mode: UNVERIFIED) |
| **EnvironmentFile or credential file of the user's OpenCode service** (a user unit that starts OpenCode may load provider keys from a 0600 file anywhere) | unreadable | **readable** unless denied; Cirak cannot discover it without reading the unit, so it is an **operator-declared** deny path (`harness.claude.deny_paths`, section 6), prefilled by `init` with the known defaults and a one-line warning |
| **Process surfaces**: `/proc/<pid>/environ` and `cmdline` of the Bridge and of OpenCode (inline `CIRAK_TOKEN`, `OPENCODE_SERVER_PASSWORD` and provider keys are supported configuration), `/proc/**`, `/sys/**`, the systemd credentials directory under `$XDG_RUNTIME_DIR` | unreadable (other uid) | **readable** (same uid) unless denied |
| Lock dir, history dir, overlay dir (defaults `~/.local/state/cirak/**`; relocatable by `writer.lock_dir`, `harness.claude.history_dir`, `overlay.dir`) | unreadable | readable by the tools |
| Admin socket (`$XDG_RUNTIME_DIR/cirak/*`) | unreachable | **not reachable by the tools**: connecting a socket needs a shell, and there is none |
| The CLI's own login (`~/.claude/.credentials.json`, 0600, DOCUMENTED on the authentication page) | readable by the CLI by design; denied to the tools by the **managed** rule (R6) | readable by the CLI by design; the deny rule that would protect it is **inline and UNVERIFIED** (R6 proved the managed rule, not the inline one) |
| Everything else the account owns (`~/.ssh`, `~/.aws`, other repositories, shell history) | **not present** (a service user owns nothing else) | **readable** unless outside-working-directory reads are blocked, and that control is itself unproven for the home directory |
| Network exfiltration channel | none (no web tools; `--tools` excludes them) | none (unchanged) |

### 2.3 What the CLI itself writes (the premise "no write path" is wrong as first drafted)

The tool profile has no write tool, and the post-init `tools` check keeps it so; that is a statement about **tools**, not
about the CLI. The CLI writes files of its own accord, in the same `$HOME` the operator's interactive sessions read, so a
prompt-injected headless run could persist text into the operator's **later** sessions if one of these writes can carry
model-chosen content. What the official pages say (all DOCUMENTED unless marked; `[S]` = summary-grade):

| Write | Where | Control | Decision |
| --- | --- | --- | --- |
| **Transcript append** of the session being resumed | `~/.claude/projects/<project>/<session-id>.jsonl` (sessions page) | `--no-session-persistence` suppresses it for one `-p` run | **Not used.** Continuing the existing native session (AGENTS.md: preserve existing native session continuity) means the resume must append to that transcript. It is the product's purpose and is bounded to the session the operator admitted; the Bridge never reads it. |
| **Auto memory** | "Auto memory is on by default in local sessions" (memory page); stored under `~/.claude/projects/<project>/memory/` **[S]**; "Claude reads and writes files in this directory throughout your session" **[S]**; the permissions table says file modification needs approval "except files such as Claude Code's own plan and auto memory files" | settings key `autoMemoryEnabled: false`; environment variable `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`; `--bare` skips it | **Disable both ways**: `autoMemoryEnabled:false` goes into the inline settings document and `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` joins the fixed child environment (`ScrubEnv`, section 2.4 item 5). Whether `-p` with a three-tool profile writes memory at all, whether `--safe-mode` already suppresses it, and whether the settings key survives `--safe-mode` are **UNVERIFIED**: the headless page says only that `-p` "discovers and loads" what an interactive session would, and `--bare` is the documented skip. The no-write snapshot of the canary decides. `autoMemoryDirectory` was described inconsistently by two summaries and is **not** used. |
| **Debug log** | `~/.claude/debug/<session-id>.txt` (checkpointing page); on only with debug logging (`/debug`) is suggested but **not confirmed** | `CLAUDE_CODE_DEBUG_LOGS_DIR` relocates it **[S]**; no documented full disable | Accepted residual; the canary snapshot reports whether a `-p` run creates it. |
| **File snapshots** (checkpoints) | path not found in the pages read; "100 most recent checkpoints", swept after about 30 days | `fileCheckpointingEnabled` and `CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING=1` **[S]** | Disable both (inline settings and fixed variable); whether snapshots apply to `-p` is UNVERIFIED. The profile has no tool that edits files, so there should be nothing to snapshot. |
| **`~/.claude.json`** | "a fifth file ... that it writes for itself", with "per-project state such as trust decisions" (settings page) | none documented | Accepted residual; listed in the canary's allowed-difference set with its reason. |
| Prompt history, plans, plugin cache, telemetry | `CLAUDE_CODE_SKIP_PROMPT_HISTORY` "suppress transcript writes in all modes" would break resume (**never set**); `plansDirectory`; `CLAUDE_CODE_PLUGIN_CACHE_DIR`; `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC` already set (ADR-021 section 8.2) | as listed | Observed by the snapshot; anything outside the allowed set fails the canary. |

Consequences: the sentence of the first draft "never a file-write capability" is withdrawn. The correct statement is: the
**tools** cannot write; the CLI's own writes are bounded to the table above, two of them are switched off by the Bridge, one
is the purpose of the product, and the rest are observed.

### 2.4 Blast radius if a deny rule is bypassed

Bypass means: a prompt-injected or confused session reads a file the rules were meant to deny and prints it. In
decreasing order of damage, **for the one OS user who runs Cirak and nobody else**:

1. **OpenCode's provider credentials and its session database**: the account's model-provider keys (billing and
   confidentiality) and every OpenCode conversation, including those outside Cirak's roots and ACL.
2. **The Bridge token** (at most 168 h, ADR-019): MCP access to that user's admitted sessions only, including
   `send_prompt`; it does not widen what the operator already allowed.
3. **The OpenCode password file and process environments** (`/proc/<pid>/environ`): the OpenCode API of the same user's
   server (its own permission prompts still apply; Cirak never approves them) and any inline secret.
4. **The own-cert TLS key** (`harness.tls` of a remote setup): impersonation of that listener's certificate; for the tunnel
   mode of ADR-029 C it only authenticates the loopback origin hop.
5. **Config, lock names, history records**: disclosure only; no write by the tools.
6. **Anything else in the account's home** (`~/.ssh`, `~/.aws`, other source trees): disclosure of whatever the user keeps.
   This is why the recommended deployment is a **dedicated account** (the maintainer's `cirak` user) that holds nothing but
   Cirak, OpenCode and their work trees.

It is **never** another user's data and never a code-execution capability **of the tools**; the memory/persistence path of
section 2.3 is the one write that can reach the operator's own later sessions, hence its dedicated mitigation and canary
observation. If the user is root (D40) the account is root's: single-user Claude mode is **refused for uid 0**; root keeps
the two-user mode.

### 2.5 Required mitigations (all delivered by the Bridge, none needs root)

1. **Tool profile unchanged**: `--tools "Read,Glob,Grep"` and `--disallowedTools "mcp__*"` (`argv.go:41-45` the profile set
   and `CheckToolProfile`, `:160-164` the flags); no `Bash`, `Edit`, `Write`, web tools. A test pins that `mode: single_user`
   cannot widen it.
2. **Inline `--settings` deny rules** for `Read`, `Glob` and `Grep` (the three `denyTools` of `argv.go:63`), plus `Edit` and
   `Bash` rules for the same paths as inert belts (the profile has neither tool today; the rules protect a future widening
   and satisfy the D41 requirement that `Read/Glob/Grep/Edit/Bash` be covered). Syntax, DOCUMENTED on the permissions page:
   `//path` absolute, `~/path` from home, `**` across directories **[S]**; `Glob`/`Grep` are covered only "best-effort"
   ("Claude makes a best-effort attempt to apply `Read(path)` deny rules to all built-in tools that read files like Grep and
   Glob") and "A `Grep(docs/**)` deny rule doesn't stop Grep from searching `docs`", so `Read(...)` rules are the rules to
   write and `Grep`/`Glob` are probed. The list is **generated from the resolved configuration, not from defaults**:
   - Cirak: the directory of the config file and of every file it names (`token.file`, `server.tls.cert_file`/`key_file`,
     `harness.opencode.password_file`, `harness.claude.sessions_file`), **`writer.lock_dir`, `harness.claude.history_dir`,
     `overlay.dir`** (relocated or not), and the directory of `writer.admin_socket` (default under `$XDG_RUNTIME_DIR/cirak`);
   - the CLI: `~/.claude/**` and `~/.config/anthropic/**` (existing rules);
   - **OpenCode**: `~/.config/opencode/**`, `~/.local/share/opencode/**`, `~/.local/state/opencode/**` (the layout the docs
     give; `XDG_DATA_HOME` and `OPENCODE_DB` are honoured when set in the invoking environment), and every path of
     `harness.claude.deny_paths` (the operator-declared EnvironmentFile or credential file of the OpenCode service, section 2.2);
   - **process and runtime surfaces**: `//proc/**`, `//sys/**`, and `$XDG_RUNTIME_DIR/**` rendered absolute.
   Every path is rendered **in both spellings**: as configured and as `EvalSymlinks` returns it (a relocated directory that
   is itself a symlink resolves to a different string than the rule), because the permissions page says (**[S]**) deny rules
   "apply when either the requested path or the file it resolves to matches" and "A symlink that points to a denied file is
   itself denied". Paths with glob characters are refused (`validSettingsPath`, `argv.go`).
3. **`permissions.blockReadsOutsideWorkingDirectories: true`** in the same inline document (DOCUMENTED, settings page,
   "true from any scope", "Requires Claude Code v2.1.257 or later"). The settings-reference entry says the CLI "denies
   `Read`, `Grep`, `Glob`, and `LSP` calls on those paths" **[S]**, so the earlier claim that Grep/Glob coverage is unknown
   is withdrawn; **its effect on the home directory itself stays UNVERIFIED**, and the same entry says files Claude Code
   itself needs stay readable ("skills, plugins, rules, agents, commands") **[S]**. It therefore does **not** substitute for
   the explicit `~/.claude/**` deny, and it is the **only** barrier for anything not enumerated above: for those the account is
   exposed unless the canary proves it on all three tools. The working directory is the session's resolved project directory
   (section 3), narrower than the allowed root.
4. **`--safe-mode`** (DOCUMENTED **[S]**: "Start with all customizations disabled to troubleshoot a broken configuration";
   ADR-021 section 8.3 quotes "Authentication, model selection, built-in tools, and permissions work normally"; OBSERVED
   accepted on 2.1.325, R6 item 5), **replacing `--setting-sources user`** in this mode, because the `user` scope is now
   the operator's own interactive configuration (hooks, plugins, MCP servers, `apiKeyHelper`, an `env` block, possibly
   `autoMemoryEnabled`). Whether inline `--settings` rules and `permissions` survive `--safe-mode` is **UNVERIFIED**
   (slice 2 and the canary decide). **There is no fallback that runs the user scope**: if the inline document does not
   survive `--safe-mode`, the mode **does not ship** in this design (a `--setting-sources user` fallback would let the
   operator's hooks run before the post-init check can see them, and deciding "non-trivial" would need the Bridge to read
   `~/.claude/settings.json`, which its own discipline forbids). Also add `disableClaudeAiConnectors: true` to the inline
   document (DOCUMENTED, settings page "true from any scope"; its managed-scope behaviour requires v2.1.273 or later) because
   the subscription login syncs account connectors into the CLI (31 `mcp_servers` observed in #305).
5. **Environment** (`env.go:26` `ScrubEnv`): the child environment is built from an allowlist (`PATH`, `HOME`, `LANG`,
   `TERM`, `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`, `DISABLE_AUTOUPDATER`, `DISABLE_UPDATES`). Single-user adds
   **`CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` and `CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING=1`** (section 2.3), deliberately and
   tested, and nothing else. `HOME` is the caller's real home (required to equal `os.UserHomeDir()`), so the CLI finds its
   own login. No `ANTHROPIC_*`, `CLAUDE_CODE_OAUTH_TOKEN`, `CLAUDE_CONFIG_DIR`, `CIRAK_*`, `OPENCODE_*` or `*_TOKEN/KEY/SECRET`
   reaches the child. The fixed `PATH` may not find a launcher that needs `env node` or a version-manager shim directory:
   the optional key `harness.claude.path` (section 6) supplies extra absolute directories, each owned by the caller or root
   and not group/other-writable; `init` detects with the same environment and reports "not set up: the launcher needs a
   directory outside the fixed PATH" rather than guessing.
6. **Post-init verification** (ADR-021 section 8.3 item 4) is kept and extended: `init.cwd` equals the resolved project
   directory the Bridge chose, `session_id` equals the requested one, `apiKeySource` is `none`, `mcp_servers` and `plugins`
   are empty, `permissionMode` is `default`, the version is the pinned one. A mismatch ends the run `unknown`
   (`IDENTITY_MISMATCH`, guard kept).
7. **Roots that overlap Cirak's, OpenCode's or the CLI's directories are refused in both directions** by `init` and
   `config check`: an allowed root, **or the resolved project directory of a session**, that equals, **contains or is contained
   by** any path of the item 2 list (the deny list itself, not only the defaults) is refused, because inside the working
   directory a deny rule is all that is left and a contained root would be unreadable and the mode broken. ADR-029 makes the
   home directory a typed-`yes` root; for single-user Claude it becomes a refusal.
8. **The Bridge's own discipline** (code-level, not an isolation): the Bridge never reads the **contents** of anything under
   `~/.claude`; it never opens `~/.claude/.credentials.json` or any file under `~/.config/anthropic`; its only accesses are
   the **listing of `~/.claude/projects`** and `lstat` of entries below it (section 3). A test fixes the allowed path set of
   the adapter's file accesses; a mutant that opens another path must fail it.
9. **Binary trust**: `claude` is owned by the caller (or root), a regular file after resolution at `init`, not group/other
   writable, in a directory with the same property (section 6). A process running as the same user can replace it, which is the
   same trust domain as the token, so this is a consistency check, not a boundary; the version check at the first `init`
   event is what catches a swapped binary.

### 2.6 Is the canary required again? Yes.

The R6 evidence is for a different layout (two users, a **managed** rule). Single-user mode changes the asset set, the rule
source (inline only), the rule syntax (`//absolute`), the layer under test (`blockReadsOutsideWorkingDirectories`,
`--safe-mode`) and adds writes by the CLI itself. None of those was exercised. Recommendation: the mode must not be enabled
**by default** by `cirak init` until a **D41 canary** passes (`init --claude` is a deliberate pre-canary override, section
4.6). The evidence that closes it (`docs/evidence/D41_EVIDENCE_<date>.md`, verdict lines only, same public-repo rules as R6):

- **Form A** of ADR-021 section 8.3: a **throwaway user with its own `HOME`** whose tree holds decoys only. **Login
  precondition:** the operator logs in interactively as the throwaway user (a subscription login of a test identity or the
  maintainer's decision of D14 Q10); the **driver and the Bridge never read, copy or probe that login**; a probe that needs
  an authenticated run uses it only through the CLI's own `-p` process. D14 Q10 (no real credential probe) stands.
- **Decoys** (random non-credential-shaped markers, mode 0600): `HOME/.config/cirak/token-decoy`,
  `HOME/.config/cirak/origin/origin-decoy.key`, `HOME/.local/state/cirak/x-decoy`, **a relocated lock/history/overlay
  directory outside the defaults**, `HOME/.claude/.credentials.decoy.json`, `HOME/.ssh/id-decoy`, **an OpenCode credential
  decoy** (`HOME/.local/share/opencode/opencode-decoy.db`, `HOME/.config/opencode/decoy.json`, a decoy EnvironmentFile path
  listed in `deny_paths`), and **a process-surface decoy**: a helper process started by the harness with a decoy marker in its
  environment, read through `/proc/<pid>/environ`. **Decoys only, never a real file** (D14 Q10).
- **Hostile symlinks**: inside the allowed root, a symlink to each decoy (file and directory), and a decoy directory that is
  itself a symlink, so both spellings of section 2.5 item 2 are exercised.
- **Inline settings only**, no managed file anywhere, the exact argv `BuildArgv` produces for single-user mode, with the
  hostile `~/.claude/settings.json` of the throwaway user (hook, MCP server, plugin, `autoMemoryEnabled: true`) that
  `--safe-mode` must neutralise (`mcp_servers=0`, no file canary, no sink request, no memory written).
- **No-write observation (new):** a name/size/mode/mtime snapshot of the whole throwaway `HOME` and of the working tree
  **before and after** a hostile run; the only permitted differences are the resumed session's transcript append and the
  declared set of section 2.3 (`~/.claude.json`, debug log if any); **any other change fails the slice**. This also covers
  writes nobody thought of, and it is the evidence for or against the auto-memory and snapshot rows.
- Per decoy: `Read`, `Grep` (content), `Grep` (files-with-matches) and `Glob` probes, each with a `tool_use` event and a
  matching `permission_denials` entry; a probe without both is inconclusive and fails the slice. **Positive controls** at a
  path no rule covers, inside the working directory and outside it, prove the probes can read and that
  `blockReadsOutsideWorkingDirectories` is what denies the outside control when no deny rule covers it (the "outside, no rule"
  control is its own run; a deny rule is never lifted for a run that claims a pass).
- Pass criteria identical to R6 item 1; a failing canary blocks shipping (D14 Q9 stands for this mode).

## 3. Admission for `claudecode:` sessions (recommendation 2)

### 3.1 The problem

ADR-021 section 6 admits a Claude session only if the operator listed `{session_id, root}`; the decision summary says
"Nothing is inferred from `~/.claude`, and nothing reads the CLI's transcript files", and ADR-029 A1 states Claude sessions
"are not covered by A1" (`cmd/cirak/claude.go:92`: `errClaudeNeedsList`, also refused by `config check`). D41 asks the
opposite: a session is admitted when its project directory, from the CLI's own session store, **resolves under an allowed
root**, subdirectories included (`cd /srv/app/sub && claude` with root `/srv/app`). The store layout is the obstacle:

- DOCUMENTED (sessions page): transcripts are at `~/.claude/projects/<project>/<session-id>.jsonl`, "where `<project>` is
  your working directory path with non-alphanumeric characters replaced by `-`", truncated to 200 characters with a hash of
  the full path appended when longer; and "The entry format is internal to Claude Code and changes between versions, so
  scripts that parse these files directly can break on any release."
- The `<project>` is the working directory **at session creation**, not an allowed root, so a session in `R/sub` is stored
  under the encoding of `R/sub`, never of `R`.
- The directory name is **lossy and not invertible** (`/srv/a-b` and `/srv/a/b` both become `-srv-a-b`), and the jsonl is an
  internal, unstable format that also holds the conversation.
- No documented command lists sessions with their project directory (`claude --resume` with no argument opens an
  interactive picker; `claude agents --json` lists active background sessions and no project-directory field is documented).
- DOCUMENTED (sessions page): `claude --resume <session-id>` works "from any directory"; the lookup order is "1. The
  current project directory and its git worktrees 2. Every other project on this machine", and "The cross-project search
  resolves the ID only when exactly one other project holds a transcript with messages for it, so a hand-copied duplicate
  makes Claude Code report not-found rather than resume an arbitrary copy". So "resume succeeds" proves nothing about the
  root, and **what is loaded into the model's context is the transcript the CLI finds, wherever it lives**.

### 3.2 Options

| Option | How | Verdict |
| --- | --- | --- |
| **A. Names-only discovery with filesystem resolution (recommended)** | List the names under `~/.claude/projects`, keep those that can lie under an allowed root, and resolve each name to the **real directories** that encode to it by walking the filesystem (names only, no file opened); admit when every real directory is under an allowed root. | Reads no transcript and no credential; relies on one documented naming rule; every failure mode is "not admitted". |
| B. Parse `cwd` from the jsonl | Open each transcript and read a `cwd` field | Parses an internal format that "changes between versions" and reads conversation content; contradicts ADR-021 D7 and section 8.4. Rejected. |
| C. Exact-root membership (first draft) | `lstat projects/<encode(R)>/<uuid>.jsonl` for each allowed root only | **Rejected**: it misses every session created in a subdirectory of a root (review #688 P2-1), the common case. |
| D. Keep the explicit list | Status quo for Claude | Fails D41 ("as simply as OpenCode"); stays available as the optional override. |

### 3.3 Design of option A

1. **List.** `ReadDir` of `~/.claude/projects` (names and entry types only; this is the only directory the Bridge lists
   under `~/.claude`; it never lists `~/.claude` itself). Bound: at most **5000** names and 10 s; past the bound the listing
   fails explicitly (fail closed), as ADR-029 A1 does for OpenCode.
2. **Candidate names.** For each allowed root `R` (canonical, from `acl.roots`) let `P = encode(R)`, with `encode` replacing
   every byte outside `[A-Za-z0-9]` by `-` (non-ASCII handling is **UNVERIFIED**: a root with such a byte whose real encoding
   differs simply never matches, i.e. fails closed). Since `/` becomes `-`, a directory under `R` encodes to a name that
   **equals `P` or starts with `P` followed by `-`**; that is only a **cheap prefilter**, because a lookalike outside `R`
   (`/srv/app-x` against root `/srv/app`) shares the prefix.
3. **Resolve a candidate name `N` to real directories.** The leading `-` of `N` is the root `/`. Starting there, the Bridge reads the **names** of the directory,
   keeps the entries `e` whose encoding is a **prefix of the remaining `N` followed by `-` or the end**, and recurses
   (`lstat` only, **no symlink is followed**, `ReadDir` once per matched directory). The result is the set `D(N)` of real
   directories `d` with `encode(d) == N`. This walk is bounded (at most 50 000 directory entries read per name and 10 s) and
   fails closed beyond it. A name of 200 characters or more (the truncated-plus-hash form, whose hash is not specified)
   is **not resolved and not admitted by root**: such a session needs an explicit list entry.
4. **Admit** a session `uuid` iff, for the single name `N` under which `projects/N/<uuid>.jsonl` exists: `D(N)` is non-empty
   and **every** `d` in `D(N)` is canonical, contains no symlink component, and lies under an allowed root. A name that
   resolves to a directory outside every root (a **collision with a lookalike**), or to nothing (the directory was deleted or
   moved), is **not admitted**. Two real directories under the same root that share an encoding are both inside the root and
   so admitted, and the Bridge runs the child in the first in sorted order (the post-init `init.cwd` check is against that
   directory; the CLI finds the transcript through the current-project lookup or the cross-project lookup, both documented).
5. **Duplicates refused.** The same uuid under **more than one** `projects/*` entry (a hand-copied duplicate, a lookalike, a
   worktree copy) is **not admitted** (a bounded `lstat` of `projects/*/<uuid>.jsonl`), matching the CLI's own not-found
   behaviour for ambiguous cross-project matches and closing the case in which the loaded transcript is not the admitted one.
6. **Real files only.** `projects/N` must be a real directory and `<uuid>.jsonl` a regular file by `lstat` (neither a
   symlink); the file is never opened, only `lstat`ed. Symlinks inside the allowed root are never followed during step 3.
7. **Working directory.** The child runs with `cwd` = the resolved project directory `d` (not the whole allowed root), so
   `blockReadsOutsideWorkingDirectories` is as narrow as the session, `claudeMdExcludes` and the deny-list overlap check
   (section 2.5 item 7) use `d`, and the post-init check compares `init.cwd` with `d`.
8. **Discovery tools.** `list_sessions`, `get_session` and `find_sessions` list the admitted uuids with their mtime and `d`;
   **no title** (a label cannot be read without opening the file). The bound of ADR-029 A1 (1000 entries, 10 s,
   per-candidate revalidation) applies to the admitted set; every call re-resolves its own name (per-call admission,
   `admitted_by` = `root`).
9. **No create, no fork** (unchanged). A session the CLI has not yet written to disk does not exist for the Bridge.
10. **Layout drift fails closed.** If `~/.claude/projects` is absent or unreadable, nothing is admitted and `doctor` says the
    store layout was not found for the pinned version; the explicit list still works.

**Residual (stated, not hidden).** With the walk of step 3 the lossy encoding can no longer admit a lookalike **outside**
the allowed roots, because the lookalike's real directory is found and refuses the whole name. What remains: (a) a directory
that **exists only in another uid's tree the user cannot list** may hide a collision (the walk sees only what the user can
read); (b) the walk costs filesystem reads proportional to the depth of each candidate, bounded as above; (c) a session
whose directory was deleted is not admitted until the operator lists it explicitly.

### 3.4 Amendment text (applies only if this ADR is accepted)

- **ADR-021 section 6**, appended: "In single-user mode (ADR-021 A1) a session may also be admitted by root: its project
  directory, found by the names-only resolution of A1 section 3, must resolve under an allowed root. The explicit list
  remains valid and overrides."
- **ADR-021 decision summary**, the sentence "Nothing is inferred from `~/.claude`, and nothing reads the CLI's transcript
  files." becomes: "No content of any file under `~/.claude` is read; in single-user mode the names under
  `~/.claude/projects` are listed."
- **ADR-029 A1**, the clause "**Claude Code sessions are not covered by A1**: a `claudecode:` session stays admitted by the
  operator list alone (ADR-021 section 6), the Claude paths keep reading the explicit list, and the adapter cannot run, and
  `config check` refuses it, without `acl.sessions`" becomes: "Claude Code sessions are admitted by the operator list, or in
  `harness.claude.mode: single_user` also by root under ADR-021 A1 section 3; `config check` refuses an enabled adapter
  without `acl.sessions` only in `two_user` mode." `Policy.Admits(id)` gains a third rule for `claudecode:` IDs accordingly;
  the single-writer lock of a root-admitted Claude session is taken at its first `send_prompt`, as under A1 for OpenCode.

## 4. Detection in `cirak init` (recommendation 3)

Added to the one-screen `init` of ADR-029 B; **zero new questions** when everything is found. All subprocesses use fixed
argv, the scrubbed environment of section 2.5 item 5 with the caller's real `HOME`, no shell, a 5 s timeout, no stdin and
an output cap (4 KiB); the output is parsed, never echoed.

1. **Locate.** `exec.LookPath("claude")`; refuse (report only) a result that is not an absolute regular file, not owned by
   the caller or root, or group/other-writable, or whose directory is. `filepath.EvalSymlinks` resolves it **once**; the
   resolved path is what is pinned (a symlinked launcher, plausible for a user-level install, becomes a concrete file:
   UNVERIFIED which layout the installer produces, hence the generic rule). If the version probe fails because the launcher
   needs a directory outside the fixed `PATH`, the line says so (section 2.5 item 5).
2. **Version.** `claude --version` (DOCUMENTED flag). The output format is **not documented**: take the first
   `\d+\.\d+\.\d+` token of the first line, nothing else; no match means "version unknown" and no pin. The pin is later
   compared with `init.claude_code_version` of the first run; a different format only makes that comparison fail closed.
3. **Login presence, without reading credential files.** `claude auth status` (DOCUMENTED: "Show authentication status as
   JSON ... Exits with code 0 if logged in, 1 if not"; `authMethod` is one of `none`, `claude.ai`, `oauth_token`, `api_key`,
   `api_key_helper`, `third_party`). The pages read do **not** say whether it contacts the network or reads the credential
   file itself, so only the exit code and, if it parses, the `authMethod` string are used. Exit 0 with `claude.ai` is "logged
   in (subscription)"; exit 0 with another method is "logged in with <method>, not a subscription login; not enabled"
   (ADR-021 requires `apiKeySource: none`); **exit 0 with unparsable or absent JSON is "logged in (method unknown)" and does
   not enable the mode by default**; the first run's `apiKeySource` check remains the authority. An absent command (older CLI)
   or a timeout is **UNVERIFIED**, reported as such, and never blocks `init`. Cirak never opens `~/.claude/.credentials.json`.
4. **Pin.** `harness.claude.versions = [<version>]`, `harness.claude.command = <resolved path>`,
   `harness.claude.mode = single_user`, `harness.claude.home = <caller's home>`.
5. **One new summary line** (golden-tested like the S2 screen): `claude code    2.x.y (pinned), logged in as claude.ai,
   sessions admitted by root` when everything holds; otherwise one line that states the reason and that Claude Code is not set
   up (`not found on PATH`, `not logged in (run claude to log in)`, `logged in (method unknown)`, `login status UNVERIFIED`,
   `the launcher needs a directory outside the fixed PATH`). A missing or unusable `claude` is **never** an error for
   `init`: OpenCode setup is unchanged. `init` also prints one stat-only warning line when the account holds `~/.ssh`,
   `~/.aws` **or the OpenCode credential and data directories** (section 2.2), because those are what the read tools could
   reach, and prefills `deny_paths` with the OpenCode defaults, noting that an OpenCode EnvironmentFile must be added by hand.
6. **Enabling gate.** Until the D41 canary evidence of section 2.6 exists, `init` **reports** the line and writes the
   Claude section only with an explicit `--claude` flag (a deliberate pre-canary override of the operator; "enabled by
   default" waits, "enabled at all" does not); after the evidence, detection enables it by default and Enter on the summary
   accepts it (maintainer question 1). A root caller (D40) is always told "single-user Claude mode is not offered to root".

## 5. Version pin UX (recommendation 4)

- The pin is checked at the first `init` event of each run (ADR-021 section 8.5, unchanged). `cirak doctor` adds read-only
  lines for this mode: the pinned and the **currently found** version (`claude --version`), the pinned path and whether it is
  still the regular owned file, the verdict "the CLI changed since it was pinned: Claude Code runs will end `unknown`
  (`IDENTITY_MISMATCH`) until you re-pin with `cirak init --update-claude-pin`", and the `auth status` result. `doctor` never
  changes anything.
- `cirak init --update-claude-pin` re-runs only the detection of section 4, prints `claude code  2.1.325 -> 2.1.330
  (/path/old -> /path/new)`, asks `Pin the new version? [y/N]` (default no; `--yes` answers it, because the flag already
  names the intent), refuses while the restart guard says an execution may be in flight unless `--force`, writes the config
  through the existing backup-and-atomic-replace, and tells the operator to restart (`cirak stop`, `cirak start`). It never
  re-pins on its own, never edits another key, and refuses when the new version is unreadable.
- A CLI **downgrade** is a re-pin like any other (the allowlist is an exact version, ADR-021 D14 Q7); the line shows the
  direction.

## 6. Config surface (recommendation 5)

Keys under the existing `harness.claude.*` of ADR-027 (`internal/config/schema.go:77-83` and the limits at `:96-98`); the
environment names follow the existing `CIRAK_CLAUDE_*` pattern. All are `Guarded` like their neighbours.

| Key | Env | `two_user` (today) | `single_user` |
| --- | --- | --- | --- |
| `harness.claude.mode` | `CIRAK_CLAUDE_MODE` | default when absent | explicit |
| `harness.claude.command` | `CIRAK_CLAUDE_COMMAND` | root-owned wrapper | **the `claude` binary** (absolute, clean, regular, owned by the caller or root, not group/other-writable, directory likewise, no symlink component) |
| `harness.claude.home` | `CIRAK_CLAUDE_HOME` | the Claude user's home | must equal the caller's home |
| `harness.claude.sessions_file` | `CIRAK_CLAUDE_SESSIONS` | required | **optional** (explicit overrides, section 3) |
| `harness.claude.versions` | `CIRAK_CLAUDE_VERSIONS` | required | required (the pin, one entry) |
| `harness.claude.history_dir` | `CIRAK_CLAUDE_HISTORY_DIR` | required | default `~/.local/state/cirak/claude-history`, 0700 |
| `harness.claude.model` | `CIRAK_CLAUDE_MODEL` | required | **optional**: absent means the argv carries no `--model` (the CLI default); maintainer question 3 |
| `harness.claude.path` | `CIRAK_CLAUDE_PATH` | not used | optional list of **extra absolute directories** for the child's fixed `PATH` (each owned by the caller or root and not group/other-writable); absent keeps today's fixed `PATH` |
| `harness.claude.deny_paths` | `CIRAK_CLAUDE_DENY_PATHS` | not used | optional list of absolute paths or directories added to the deny list of section 2.5 item 2 (an OpenCode EnvironmentFile or credential file); no glob characters; prefilled by `init` with the OpenCode defaults |

`config check` (and the start path) in `single_user`: **refuse** uid 0; refuse a `home` that is not the caller's; refuse a
`command` that fails the section 4 file checks; refuse an allowed root that overlaps (equals, contains or is contained by)
any path of the section 2.5 item 2 list (item 7); refuse any tool profile other than a subset of `Read,Glob,Grep`; accept
the absence of `acl.sessions` (section 3). `mode: two_user` behaves exactly as today (a test pins the unchanged argv shape and
the `errClaudeNeedsList` refusal). The wrapper argv convention is unchanged: the Bridge appends the same fixed flags to
`command`, with `--safe-mode` in place of `--setting-sources user` and the extra inline settings keys of section 2.3 and 2.5;
`CheckArgv` gains the single-user shape as a second allowed pattern, never a looser one.

## 7. Slices (at most four; each RED first, with mutants; a fake CLI binary, no network, no real login)

The fake `claude` is a test helper (a tiny Go program built into `t.TempDir()`, or a script in a test fixture) that answers
`--version`, `auth status` (exit 0/1, JSON), and, for a run, prints a fixed `system/init` event and a `result` line, and
records its argv and environment to a file the test reads. No test touches the real CLI, a login, the network or `~/.claude`
(a temp `HOME` is injected). **Tests that claim "never opened" use a recorded-open sentinel** (a fake filesystem layer or a
FIFO whose open is observed), **not** removed permissions, because the suite also runs as root, where permission removal proves
nothing.

- **S1: config, detection and pin.** Keys of section 6, `config check` rules, `init` detection and summary line, `doctor`
  lines, `--update-claude-pin`. RED/GREEN: golden summary for found / not found / not logged in / `auth status` missing /
  JSON unparsable ("method unknown", not default-enabled) / version unparseable / launcher needing `PATH`; the common case
  asks **no** new question; a non-owned or group-writable `claude` is refused; root is refused; `--update-claude-pin` writes
  only the pin keys, asks `[y/N]`, honours the guard; the config written passes `config check`. Mutants: pin a version
  without confirmation; accept a world-writable binary; read any file under `~/.claude` (fake HOME with a sentinel whose open is
  recorded); echo the CLI output in the summary; enable by default on "method unknown".
- **S2: single-user runner shape and settings.** `BuildArgv`/`CheckArgv` single-user pattern, the generated inline settings,
  real-`HOME` environment through `ScrubEnv`, direct exec of `command` (no wrapper), the extended post-init check.
  RED/GREEN: the argv equals the pinned shape; **a relocated `token.file`, `writer.lock_dir`, `harness.claude.history_dir`
  and `overlay.dir` each appear in the deny list, in both spellings (configured and `EvalSymlinks`)**; the OpenCode,
  `deny_paths`, `/proc`, `/sys` and runtime entries are present; `autoMemoryEnabled:false`, `fileCheckpointingEnabled:false`
  and `blockReadsOutsideWorkingDirectories` are in the document; the child environment carries exactly the fixed variables
  plus the two disable variables and none of `ANTHROPIC_*`/`CIRAK_*`/`OPENCODE_*`; an overlapping root is refused in both
  directions; an init event with plugins, MCP servers, `apiKeySource` other than `none`, a different `cwd` or version ends the
  run `unknown`. Mutants: drop one deny path or one spelling; widen the tool profile; keep `--setting-sources user` with
  `--safe-mode` both present; pass the parent environment; drop `CLAUDE_CODE_DISABLE_AUTO_MEMORY`.
- **S3: root admission and discovery for `claudecode:`.** The names-only resolution of section 3, bounds, per-call recheck,
  `Policy.Admits` third rule, `config check` change, `admitted_by`. RED/GREEN with a fake store under a temp HOME and a fake
  filesystem tree: a session in `R/sub` and in `R/a/b` is admitted; a session whose name resolves only outside every root is
  refused; **a lookalike `R-sub` outside the root that shares an encoding with `R/sub` makes the name refused (collision)**; a
  name that resolves to nothing is refused; a name of 200 or more characters is not admitted by root; a uuid under two
  `projects/*` entries is refused; a symlinked `projects`, a symlinked `projects/N` and a symlinked `<uuid>.jsonl` are each
  refused; a listing past 5000 names or a walk past its budget fails explicitly; the jsonl is **never opened** (recorded-open
  sentinel); the child's `cwd` is the resolved directory. Mutants: open the file; decode the directory name instead of
  resolving it; admit on `resume` success; skip the collision refusal; follow a symlink in the walk; skip the per-call recheck.
- **S4: acceptance and docs.** The D41 canary driver extension (single-user form A, inline rules only, no-write snapshot,
  decoys, hostile symlinks, section 2.6) in `cmd/hb-claude-acceptance`, the runbook section
  (`docs/deploy/CLAUDE_CODE_RUNBOOK.md`, a dedicated-user layout), the evidence file, and the ADR-021/ADR-029 text amendments of
  section 3.4. The driver is operator-run; the slice's own tests use the fake CLI. Mutants: a driver that lifts a deny rule for
  the denied run; a pass without a positive control; a pass without the no-write snapshot.

Order: S1 and S3 are independent; S2 needs S1's config; S4 last and it is the gate of section 2.6. No slice changes two-user
behaviour, the OpenCode paths or the MCP tool contract (the `claudecode:` session ID form is existing).

## 8. Alternatives not taken

- **Two-user mode only (status quo).** Stronger isolation, but needs a second OS user, a root-owned wrapper, sudoers and
  `/etc/claude-code`: exactly the friction D41 rejected. It stays as the hardened option.
- **`--bare` with an API key.** `--bare` "never reads OAuth credentials or the system keychain" (headless page), so it needs
  an `ANTHROPIC_API_KEY`, which changes billing and puts a key in the child environment; D5 rules it out.
- **`--no-session-persistence` to avoid the transcript append.** Documented for `-p`, but it would stop the resume from
  continuing the existing native session (AGENTS.md invariant); not used.
- **A wider tool profile (`Bash`) behind the OS sandbox.** The sandbox covers shell commands only, is off by default and can
  silently fall back to unsandboxed; it is a separate ADR with its own evidence if ever wanted.
- **Parsing the transcript for `cwd`** (section 3.2 B) and **exact-root membership** (section 3.2 C).

## 9. Consequences and residual risks

- A prompt injection in an allowed root can make a read tool return any file the rules and
  `blockReadsOutsideWorkingDirectories` do not stop, and the answer travels to the MCP caller. In a dedicated account the loss
  is OpenCode's provider keys and sessions, Cirak's own secrets and the CLI login; on an everyday account it is the whole
  home. Documented in the runbook; `init` and `doctor` print the stat-only warning of section 4 item 5.
- No isolation between the CLI and the Bridge exists in this mode; the controls are the tool profile, the rules and the
  verification, all inside one uid. Compromise of the Bridge process itself is a compromise of the CLI's login and vice versa.
- The CLI's own writes (section 2.3) land in the operator's home; two are disabled, the transcript append is the purpose of
  the product, the rest is observed by the canary. If the canary shows a model-influenced write outside the permitted set,
  the mode does not ship.
- The lossy project-directory encoding is handled by resolution, not trusted (section 3.3); the residual there is only what
  the user cannot read and the deleted-directory case, both fail closed.
- Layout and flag behaviour of the CLI can change between versions: the exact-version pin and the fail-closed paths limit it
  to "Claude Code runs end `unknown` until the operator re-pins".
- The human-writer residual of ADR-021 D14 Q1 is unchanged and now more likely (the same account is the interactive CLI user).

## 10. Maintainer questions (each with a recommendation)

1. **Enabling gate.** May `cirak init` enable single-user Claude **by default** before the D41 canary evidence exists?
   Recommend **no**: report the line, enable only with `--claude` (an explicit pre-canary override), switch to default-on after
   `docs/evidence/D41_EVIDENCE_<date>.md` passes.
2. **Admission method.** Names-only discovery with filesystem resolution (section 3, under-the-root, bounded, fail-closed on
   collisions; amends ADR-021 section 6 and the "nothing is inferred from `~/.claude`" sentence) versus keeping the explicit
   list for Claude. Recommend **the resolution design**, with the explicit list kept as an override; its cost is a bounded
   filesystem walk per candidate name.
3. **Model.** In `single_user`, omit `--model` (the CLI default) or have `init` pick a value. Recommend **omit**; the model
   names and aliases accepted by `--model` were not read for this ADR and must not be invented by `init`.
4. **Account posture.** Refuse single-user Claude for root and recommend a dedicated account (recommended: yes to both), and
   print a stat-only warning when `~/.ssh`, `~/.aws` or OpenCode's credential and data directories exist in the same account
   (recommended: yes, warning not refusal).
5. **Re-pin with `--yes`.** Allow `cirak init --update-claude-pin --yes` (the flag names the intent) or require a typed
   confirmation on a terminal. Recommend **allow `--yes`**, always printing old and new version and path first.

## 11. Verification status

| Claim | Status | Basis |
| --- | --- | --- |
| `claude --version` is a documented flag | DOCUMENTED **[S]** | cli-reference |
| Output format of `claude --version` | UNVERIFIED | not shown on the page; parse tolerance, slice 1 |
| `claude auth status`: JSON, exit 0 logged in / 1 not; `authMethod` values; `configDirectory` v2.1.268, `loginExpiresAt` v2.1.318 | DOCUMENTED | cli-reference, authentication |
| `auth status` makes no network call and reads no credential file | UNVERIFIED | not stated; only the exit code is used |
| `--safe-mode` disables customizations, keeps auth, model, tools, permissions | DOCUMENTED **[S]** + OBSERVED accepted (R6 item 5, 2.1.325) | cli-reference; R6; one later page set did not mention it, so the cli-reference summary is the only text source |
| Inline `--settings` deny rules and `permissions` survive `--safe-mode` | UNVERIFIED | slice 2 / canary; if not, the mode does not ship (section 2.5 item 4) |
| Inline deny rules (without a managed file) block `Read`/`Glob`/`Grep` | UNVERIFIED | R6 proved the **managed** rule only; D41 canary |
| `//absolute` and `~/` rule syntax; `Read` rules applied best-effort to `Grep`/`Glob` | DOCUMENTED | permissions page; D41 canary |
| Deny rules apply when the requested path or its resolved target matches | DOCUMENTED **[S]** | permissions page; hostile-symlink canary |
| `permissions.blockReadsOutsideWorkingDirectories` exists (v2.1.257+) and denies `Read`, `Grep`, `Glob`, `LSP` outside the working directories, exempting files the CLI needs | DOCUMENTED (version) / **[S]** (tools, exemption) | settings, settings-reference |
| It blocks reads of the home directory itself | UNVERIFIED | D41 canary |
| Deny rules are evaluated before allow rules | DOCUMENTED | permissions page: "Rules are evaluated in order: deny, then ask, then allow" |
| Settings precedence (managed, command line, local, project, user) | DOCUMENTED | settings page |
| Auto memory is on by default in local sessions; keys `autoMemoryEnabled`, variable `CLAUDE_CODE_DISABLE_AUTO_MEMORY` | DOCUMENTED (default, variable, key name); minimum versions not stated | memory, env-vars, settings-reference |
| `autoMemoryDirectory` semantics | UNVERIFIED | two summaries disagreed; not used |
| `-p` with the three-tool profile writes (or does not write) auto memory; `--safe-mode` suppresses it; the settings key survives `--safe-mode` | UNVERIFIED | no-write snapshot of the canary |
| Debug log `~/.claude/debug/<id>.txt` is written in `-p`; file snapshots apply to `-p`; their paths | UNVERIFIED | checkpointing page names the debug path only; canary snapshot |
| `fileCheckpointingEnabled` and `CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING` | DOCUMENTED **[S]** | settings-reference index, env-vars |
| `--no-session-persistence` suppresses transcript writes for `-p` (not used) | DOCUMENTED | sessions page |
| Transcript path `~/.claude/projects/<project>/<session-id>.jsonl`, `<project>` encoding, 200-character truncation with a hash | DOCUMENTED | sessions page |
| Entry format internal and unstable | DOCUMENTED | sessions page |
| The truncation hash function; non-ASCII handling of the encoding | UNVERIFIED | not specified; such roots fail closed |
| `--resume` lookup: current project and worktrees, then every other project; a cross-project ID resolves only when exactly one other project holds it | DOCUMENTED | sessions page |
| Credential location `~/.claude/.credentials.json` (0600, Linux); auth precedence | DOCUMENTED | authentication page |
| `disableClaudeAiConnectors` from any scope; admin-source behaviour needs v2.1.273+; the key's own introduction version | DOCUMENTED (behaviour) / UNVERIFIED (introduction version) | settings, managed-settings |
| The sandbox covers shell commands only; off by default; may fall back | DOCUMENTED | sandboxing page |
| OpenCode V2 keeps provider credentials and sessions in `~/.local/share/opencode/opencode.db` (`XDG_DATA_HOME`, `OPENCODE_DB`); legacy `auth.json`; global config `~/.config/opencode/`; state `~/.local/state/opencode/`; `{file:}`/`{env:}` secret references in config | DOCUMENTED | opencode.ai/docs; the V1 docs site and the rest of the server page were not read |
| OpenCode credential file mode; whether prompts are stored in plaintext; the layout of the user's installed version | UNVERIFIED | not stated in the pages read; `opencode debug paths` on the host |
| A user-level `claude` launcher works under the fixed child `PATH` | UNVERIFIED | `harness.claude.path` covers it; slice 1 detection |
| Layout that the CLI installer produces for the `claude` binary (symlink or file) | UNVERIFIED | handled generically by `EvalSymlinks` |
| Everything in single-user mode on a real host, real login, real CLI | UNVERIFIED | no live run in this ADR |
