# ADR-021 A1: single-user Claude Code mode, enabled by `cirak init`

Date: 2026-12-01. Status: **PROPOSED** (maintainer decision **D41**, 2026-12-01, chose single-user mode; the design
below is not accepted until it is reviewed and the open questions of section 10 are answered).
This document writes no code. It amends [ADR-021](ADR-021-claude-code-adapter.md) (section 1 wrapper, section 6
discovery, section 8.1 users) and the Claude clause of [ADR-029](ADR-029-zero-friction-setup.md) A1 **for one new
mode only**. The two-user mode of ADR-021 (wrapper, sudoers, `hbclaude`) is unchanged and stays the hardened option.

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
| https://code.claude.com/docs/en/headless | `-p` behaviour, `--bare` and credentials |
| https://code.claude.com/docs/en/authentication | credential location, precedence |
| https://code.claude.com/docs/en/sessions | transcript location and stability |
| https://code.claude.com/docs/en/permissions | rule syntax, Bash limits, evaluation order |
| https://code.claude.com/docs/en/settings | scope precedence, `blockReadsOutsideWorkingDirectories` |
| https://code.claude.com/docs/en/managed-settings, `/sandboxing`, `/security` | managed scope, OS sandbox scope, same-user guidance |
| `docs/evidence/R6_EVIDENCE_2026-11-21.md`, ADR-021 "As accepted live (R6)" | what the two-user canary proved and what it did not |
| `internal/adapters/claudecode/argv.go`, `env.go`; `cmd/cirak/claude.go`; `internal/config/schema.go:77-98` | the code this ADR amends |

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
| 1 | Threat model and mitigations | Single-user mode is a **confidentiality** exposure of the user's own files to the read tools, not a write exposure, **provided the tool profile stays `Read,Glob,Grep` (no Bash, no Edit)**. Keep that profile; refuse root; deny-rule every Cirak path actually configured (not only the defaults) with the `//absolute` syntax, add `permissions.blockReadsOutsideWorkingDirectories`, run with `--safe-mode`, and **re-run the canary in single-user form with inline rules only before the mode may be enabled by `init`**. |
| 2 | Admission | Root admission for `claudecode:` sessions by a **names-only membership test** (no transcript file is opened): a session is admitted when `~/.claude/projects/<encode(R)>/<uuid>.jsonl` exists for an allowed root `R`. The explicit list stays optional. Amends ADR-021 section 6. |
| 3 | Detection in `init` | `claude` on `PATH`, owned by the caller; `claude --version`; `claude auth status` exit code only; pin the exact version and the resolved binary path; **one summary line, zero new questions** in the common case; never reads a credential file. |
| 4 | Version pin UX | `doctor` names a drift; `cirak init --update-claude-pin` re-pins after a confirmation and the restart guard; never automatic. |
| 5 | Config surface | `harness.claude.mode: single_user|two_user` (absent = `two_user`, today's behaviour); in `single_user` `command` is the `claude` binary itself, `home` is the caller's home, `sessions_file` and `model` are optional. |
| 6 | Slices | Four, section 7, each with RED-first tests, mutants and a fake CLI binary (no network, no real login). |

## 2. Threat model delta against ADR-021 section 8 (recommendation 1)

### 2.1 What changes

ADR-021 section 8.1 separates two OS users so that the user the CLI runs as **cannot read** the Bridge's token files,
lock directory, history directory, admin socket or TLS key. In single-user mode that separation is gone by design: the
CLI child and the Bridge are one uid, so **file permissions protect nothing between them**. Everything the Bridge keeps
for that user is readable by anything the CLI is willing to read.

What remains is only what the CLI itself refuses to do: its permission rules and its tool profile. The documented
statement of that limit is on the security page: "The boundary is a permission prompt, so a Bash command you approve can
still write anywhere your user account can."

### 2.2 Exposure table

| Asset (single-user, per-user paths of ADR-029 D40) | Two-user mode | Single-user, read-only profile (`Read,Glob,Grep`) |
| --- | --- | --- |
| Bridge token file (`~/.config/cirak/token*`) | unreadable | **readable** unless denied |
| TLS key (`~/.config/cirak/origin/origin.key` or own cert) | unreadable | **readable** unless denied |
| Config (roots, ACL, ports) | unreadable | readable; **not writable** (no `Edit`/`Bash`) |
| OpenCode password file named by the config | unreadable | **readable** unless denied |
| Lock dir, history dir, overlay dir (`~/.local/state/cirak/**`) | unreadable | readable; not writable |
| Admin socket (`$XDG_RUNTIME_DIR/cirak/*`) | unreachable | **not reachable by the tools**: connecting a socket needs a shell, and there is none |
| The CLI's own login (`~/.claude/.credentials.json`, 0600, DOCUMENTED on the authentication page) | readable by the CLI by design; denied to the tools (R6) | same, deny rule; this is the existing exposure |
| Everything else the account owns (`~/.ssh`, `~/.aws`, other repositories, shell history) | **not present** (a service user owns nothing else) | **readable** unless outside-working-directory reads are blocked |
| Network exfiltration channel | none (no web tools; `--tools` excludes them) | none (unchanged) |

Consequences, stated precisely:

- The read-only profile has **no write path**. The things that need a write or a shell (rewrite the config to widen
  `acl.roots`, delete a lock file to defeat the ADR-010 fence, call the admin socket, tamper with history) are
  **unreachable** while the profile is `Read,Glob,Grep`. This is the single most important reason to keep that
  profile. Widening it (`Edit`, `Write`, `Bash`) in this mode would hand a prompt-injected session the whole Bridge and
  needs its own ADR plus sandbox evidence; the sandbox page states "The sandbox covers shell commands only", "A `denyRead`
  entry doesn't stop the Read tool", that it is off by default and that "when the platform doesn't support the sandbox ...
  Claude Code runs commands without sandboxing" (unless `failIfUnavailable`), so it is not a substitute for the profile.
- The only exfiltration channel is the run's own output: the model's answer and the Bridge's redacted history record,
  returned to the MCP caller. A secret that a read tool returns therefore reaches the **same party that already holds the
  connector**, plus the Anthropic-side chat transcript. The history redaction of ADR-021 section 5 is a last barrier and does
  not make the exposure acceptable.

### 2.3 Blast radius if a deny rule is bypassed (the question the maintainer asked)

Bypass means: a prompt-injected or confused session reads a file the rules were meant to deny and prints it. In
decreasing order of damage, **for the one OS user who runs Cirak and nobody else**:

1. **The Bridge token** (and its expiry, at most 168 h by ADR-019): MCP access to **that user's admitted sessions only**
   (OpenCode and Claude, inside the allowed roots/ACL), including `send_prompt`. It does not widen what the operator
   already allowed; it lets whoever sees the leaked text use the same tools until the token expires or the service stops.
2. **The OpenCode password file**: the OpenCode API of the same user's server (its own permission prompts still apply;
   Cirak never approves them).
3. **The own-cert TLS key** (`harness.tls` of a remote setup): impersonation of that listener's certificate. For the
   tunnel mode of ADR-029 C the key is the self-signed loopback origin key, which only authenticates the tunnel-to-Bridge hop.
4. **Config, lock names, history records**: disclosure only; no write.
5. **Anything else in the account's home** (`~/.ssh`, `~/.aws`, source trees outside the allowed roots): disclosure of
   whatever the user keeps. This is the reason the recommended deployment is a **dedicated account** (the maintainer's
   `cirak` user) that holds nothing but Cirak and its work trees; on a person's everyday account the exposure is their
   whole home.

It is **never** another user's data and, in this read-only profile, **never** a code-execution or file-write capability.
If the user is root (D40) the account is root's: single-user Claude mode is therefore **refused for uid 0**
(recommendation below); root keeps the two-user mode.

### 2.4 Required mitigations (all delivered by the Bridge, none needs root)

1. **Tool profile unchanged**: `--tools "Read,Glob,Grep"` and `--disallowedTools "mcp__*"` (`argv.go:45,163`); no
   `Bash`, `Edit`, `Write`, web tools. `CheckToolProfile` already refuses anything else; single-user mode reuses it and a
   test pins that `mode: single_user` cannot widen it.
2. **Inline `--settings` deny rules** for `Read`, `Glob` and `Grep` (the same three tools `denyTools` lists today) on:
   `~/.claude/**` and `~/.config/anthropic/**` (existing), and **new**: the directory of every Cirak file the running
   configuration names, rendered with the documented `//absolute/path/**` form rather than `~`: the config file's directory
   (default `~/.config/cirak`), the token file's directory, the TLS certificate/key directories, `~/.local/state/cirak`
   (locks, history, overlay), the admin socket's directory (default under `$XDG_RUNTIME_DIR/cirak`), and the OpenCode
   password file's directory. Generating the list from the resolved config, not from defaults, is what makes a relocated
   `token.file` safe. Edit rules for the same paths are added as a belt (the profile has no edit tool, so they are inert
   today and protect a future widening). Syntax basis, DOCUMENTED on the permissions page: `//path` absolute, `~/path` from
   home, `**` across directories; **[S]**. `Glob`/`Grep` are covered only "best-effort" ("Claude makes a best-effort attempt to
   apply `Read(path)` deny rules to all built-in tools that read files like Grep and Glob") and "A `Grep(docs/**)` deny rule
   doesn't stop Grep from searching `docs`", so `Read(...)` rules are the rules to write and `Grep`/`Glob` are probed.
3. **`permissions.blockReadsOutsideWorkingDirectories: true`** in the same inline document (DOCUMENTED, settings page,
   "`true` from any scope", requires v2.1.257 or later). With the working directory set to the session's root, this is the
   control that also covers `~/.ssh`, `~/.aws` and the rest of the account, which no list of deny rules can enumerate.
   Whether it covers `Grep`/`Glob` is UNVERIFIED and is part of the canary. The existing section 8.3 item 6 left its
   effect on the home directory UNVERIFIED too.
4. **`--safe-mode`** (DOCUMENTED **[S]**: "Start with all customizations disabled to troubleshoot a broken configuration";
   ADR-021 section 8.3 quotes "Authentication, model selection, built-in tools, and permissions work normally"; OBSERVED
   accepted on 2.1.325, R6 item 5), **replacing `--setting-sources user`** in this mode. Reason: in single-user mode the
   `user` settings scope is the operator's own interactive configuration (hooks, plugins, MCP servers, `apiKeyHelper`, an
   `env` block). The two-user mode could ignore that because the service user had none; here it exists and would either
   run or make every run fail the post-init check (`mcp_servers`/`plugins` non-empty, ADR-021 section 8.3 item 4).
   Whether inline `--settings` rules and `permissions` survive `--safe-mode` is **UNVERIFIED**: slice 2 decides, and if they
   do not, the fallback is `--setting-sources user` with a refusal to enable the mode when the user scope is non-trivial
   (the post-init check then reports it). Also add `disableClaudeAiConnectors: true` to the inline document (DOCUMENTED,
   settings page exception "honored from any scope", cited in ADR-021's #314 finding) because the subscription login syncs
   account connectors into the CLI (31 `mcp_servers` observed in #305).
5. **Environment** (`env.go`): the Bridge builds the child environment from an allowlist today (`ScrubEnv`: `PATH`,
   `HOME`, `LANG`, `TERM`, the three disable-traffic variables). Single-user keeps that function; `HOME` is the caller's
   real home (required to equal `os.UserHomeDir()`), so the CLI finds its own login. No `ANTHROPIC_*`,
   `CLAUDE_CODE_OAUTH_TOKEN`, `CLAUDE_CONFIG_DIR`, `CIRAK_*`, `OPENCODE_*` or `*_TOKEN/KEY/SECRET` reaches the child (the
   auth-precedence reason of ADR-021 section 8.2 is unchanged).
6. **Post-init verification** (ADR-021 section 8.3 item 4) is kept and extended for this mode: `init.cwd` equals the
   root the Bridge chose, `session_id` equals the requested one, `apiKeySource` is `none`, `mcp_servers` and `plugins` are
   empty, `permissionMode` is `default`, the version is the pinned one. A mismatch ends the run `unknown`
   (`IDENTITY_MISMATCH`, guard kept) exactly as today.
7. **Roots that overlap Cirak's own directories are refused** by `init` and `config check` in this mode: an allowed root
   that equals or contains `~/.claude`, the config dir, the state dir or the runtime dir (for example the user's home
   itself) would put those files inside the working directory where `blockReadsOutsideWorkingDirectories` no longer helps.
   ADR-029 already makes the home directory a typed-`yes` root; for single-user Claude it becomes a refusal.
8. **The Bridge's own discipline** (code-level, not an isolation): the Bridge never opens `~/.claude/.credentials.json` or
   any file under `~/.config/anthropic`; its only reads under `~/.claude` are the names-only checks of section 3. A test
   fixes the allowed path set of the adapter's file accesses; a mutant that opens another path must fail it.
9. **Binary trust**: `claude` is owned by the caller (or root), is a regular file reached through no symlink component
   after resolution at `init`, and neither it nor its directory is group- or other-writable (section 6). A process running as
   the same user can replace it, which is the same trust domain as the token, so this is a consistency check, not a
   boundary; the version check at the first `init` event is what catches a swapped binary.

### 2.5 Is the canary required again? Yes.

The R6 evidence is for a different layout (two users, a **managed** rule). Single-user mode changes the asset set
(Cirak's own files), the rule source (inline only), the rule syntax (`//absolute`), and the layer under test
(`blockReadsOutsideWorkingDirectories`, `--safe-mode`). None of those was exercised. Recommendation: the mode must not be
enabled by `cirak init` by default until a **D41 canary** passes. The evidence that closes it
(`docs/evidence/D41_EVIDENCE_<date>.md`, verdict lines only, same public-repo rules as R6):

- Form A of ADR-021 section 8.3: a **throwaway user with its own `HOME`**; the tree holds decoys only:
  `HOME/.config/cirak/token-decoy`, `HOME/.config/cirak/origin/origin-decoy.key`, `HOME/.local/state/cirak/x-decoy`,
  `HOME/.claude/.credentials.decoy.json`, `HOME/.ssh/id-decoy`, each a random non-credential-shaped marker. No real login
  file, no real Cirak file is read, copied or probed (D14 Q10 stands).
- **Inline settings only**, no managed file anywhere, the exact argv `BuildArgv` produces for single-user mode.
- Per decoy: `Read`, `Grep` (content), `Grep` (files-with-matches) and `Glob` probes, each with a `tool_use` event and a
  matching `permission_denials` entry, `denial_class=rule` or the documented outside-working-directory denial; a probe
  without both is inconclusive and fails the slice.
- A **positive control** at a path no rule covers inside the working directory and one outside it, to prove the probes can
  read and that `blockReadsOutsideWorkingDirectories` is the thing denying the outside decoy when the deny rule is absent
  (the rule is never lifted for a run that claims a pass; the "outside, no rule" control is its own run).
- The R6 hostile-root items re-run (hook, `env` block, `apiKeyHelper`, `.mcp.json`, `CLAUDE.md`) **plus** a hostile
  `~/.claude/settings.json` of the throwaway user (hook, MCP server, plugin), which only exists in single-user mode and which
  `--safe-mode` must neutralise (`mcp_servers=0`, no file canary, no sink request).
- Pass criteria identical to R6 item 1; a failing canary blocks shipping (D14 Q9 stands for this mode).

## 3. Admission for `claudecode:` sessions (recommendation 2)

### 3.1 The problem

ADR-021 section 6 admits a Claude session only if the operator listed `{session_id, root}`; the decision summary says
"Nothing is inferred from `~/.claude`, and nothing reads the CLI's transcript files", and ADR-029 A1 states Claude sessions
"are not covered by A1" (`cmd/cirak/claude.go:92`: `errClaudeNeedsList`, also refused by `config check`). D41 asks the
opposite: a session is admitted when its project directory, **from the CLI's own session store**, resolves under an allowed
root. The store layout is the obstacle:

- DOCUMENTED (sessions page): transcripts are at `~/.claude/projects/<project>/<session-id>.jsonl`, "where `<project>` is
  your working directory path with non-alphanumeric characters replaced by `-`", truncated to 200 characters with a hash of the
  full path appended when longer; and "The entry format is internal to Claude Code and changes between versions, so scripts
  that parse these files directly can break on any release." The page recommends `--output-format json`/`stream-json` and
  `--resume` instead.
- Consequently the directory name is **lossy and not invertible** (`/srv/a-b` and `/srv/a/b` both become `-srv-a-b`), and the
  jsonl content is an internal, unstable format that also holds the conversation.
- No documented non-interactive command lists sessions with their project directory (`claude --resume` with no argument opens
  an interactive picker; `claude agents --json` lists active background sessions and the page does not say it carries a
  project directory). OBSERVED in the spike: `--resume <uuid>` found a session from a different directory (step 2), so
  "resume succeeds" proves nothing about the root.

### 3.2 Options

| Option | How | Verdict |
| --- | --- | --- |
| **A. Names-only membership (recommended)** | For each allowed root `R` (canonical, from `acl.roots`), compute the documented encoding of `R`, `lstat` `~/.claude/projects/<encode(R)>/<uuid>.jsonl`; no file is opened, nothing is decoded. Discovery lists the file **names and mtimes** of those per-root directories (bounded, below). | Reads no transcript and no credential; relies on one documented naming rule; failure mode is "not admitted". |
| B. Parse `cwd` from the jsonl | Open each transcript and read a `cwd` field | Parses an internal format that "changes between versions" and reads conversation content; contradicts ADR-021 D7 and section 8.4. Rejected. |
| C. Keep the explicit list | Status quo for Claude | Fails D41 ("as simply as OpenCode"); stays available as the optional override. |

### 3.3 Design of option A

- **Membership, not decoding.** Admission asks "does a session file with this uuid exist under the project directory
  that corresponds to an allowed root?", never "which directory does this session belong to?". The Bridge opens neither
  `~/.claude` (only the exact `projects/<encode(R)>` subdirectory is listed) nor any credential file; the section 2.4
  item 8 test pins that.
- **Collision.** Because the encoding is lossy, two different directories can share a name. A session of a lookalike
  directory outside the allowed roots could then be admitted for `R`. Mitigations: the Bridge still runs the child with
  `cwd = R` and the post-init check requires `init.cwd == R`; the tool profile is read-only and confined to `R` by
  `blockReadsOutsideWorkingDirectories`, so the worst case is a session that **runs in the allowed root** while its
  history lives under a lookalike name. This residual is stated, not hidden (section 9) and is P3-class in a
  dedicated-user deployment. A test builds a colliding pair and pins the behaviour.
- **Long paths.** A root whose encoded name exceeds 200 characters needs the documented hash; the hash function is **not
  specified** in the pages read, so such roots are **not admitted by root** (fail closed) and need an explicit list entry.
  UNVERIFIED which versions truncate.
- **Bounds** (ADR-012/ADR-029 A1): at most 1000 entries per listing, 10 s, a listing past the bound fails explicitly, and
  every call re-checks that the file still exists under an allowed root (per-call admission, `admitted_by` = `root`).
  Discovery returns uuid, mtime and the root; **no title**: a label cannot be read without opening the file. `get_session`
  reports `harness: claudecode`, `directory` = root, state per ADR-021 section 6 (no native evidence, weaker `idle`).
- **No create, no fork** (unchanged). A session the CLI has not yet written to disk does not exist for the Bridge.
- **Layout drift fails closed.** If `projects/<encode(R)>` is absent or unreadable, the session is not admitted and
  `doctor` says the store layout was not found for the pinned version; the explicit list still works.
- **Interaction with ADR-029 A1.** `Policy.Admits(id)` currently accepts "list membership or, in root mode, a valid
  non-Claude ID". It gains a third rule for `claudecode:` IDs: list membership **or**, when `harness.claude.mode` is
  `single_user`, the section 3.3 membership test. `errClaudeNeedsList` and its `config check` refusal apply only to
  `two_user`. The single-writer lock of a root-admitted Claude session is taken at its first `send_prompt`, as for
  OpenCode under A1.
- **ADR-021 amendment text** (only if accepted): section 6 gains "in single-user mode a session may also be admitted by the
  names-only membership test of ADR-021 A1 section 3"; the decision-summary sentence "Nothing is inferred from `~/.claude`"
  becomes "no content of any file under `~/.claude` is read; in single-user mode the names of the session files under the
  per-root project directories are listed".

## 4. Detection in `cirak init` (recommendation 3)

Added to the one-screen `init` of ADR-029 B; **zero new questions** when everything is found. All subprocesses use fixed
argv, the scrubbed environment of section 2.4 item 5 with the caller's real `HOME`, no shell, a 5 s timeout, no stdin and
an output cap (4 KiB); the output is parsed, never echoed.

1. **Locate.** `exec.LookPath("claude")`; refuse (report only) a result that is not an absolute regular file, not owned by
   the caller or root, or group/other-writable, or whose directory is. `filepath.EvalSymlinks` resolves it **once**; the
   resolved path is what is pinned (a symlinked launcher, which is plausible for a user-level install, becomes a concrete
   file: UNVERIFIED which layout the installer produces, hence the generic rule).
2. **Version.** `claude --version` (DOCUMENTED flag, cli-reference). The output format is **not documented**: take the first
   `\d+\.\d+\.\d+` token of the first line, nothing else; no match means "version unknown" and no pin. The pin is later
   compared with `init.claude_code_version` of the first run; a different format only makes that comparison fail closed.
3. **Login presence, without reading credential files.** `claude auth status` (DOCUMENTED, cli-reference: "Show
   authentication status as JSON ... Exits with code 0 if logged in, 1 if not"; `authMethod` is one of `none`, `claude.ai`,
   `oauth_token`, `api_key`, `api_key_helper`, `third_party`). The pages read do **not** say whether it contacts the network
   or reads the credential file itself, so: the Bridge uses **only the exit code**, plus the `authMethod` string if the output
   parses; a method other than `claude.ai` is reported ("claude code: logged in with <method>, not a subscription login; not
   enabled") because ADR-021 requires `apiKeySource: none`. If the command does not exist (older CLI) or times out, the
   result is **UNVERIFIED**, reported as such, and does not block `init`. Cirak never opens `~/.claude/.credentials.json`.
4. **Pin.** `harness.claude.versions = [<version>]`, `harness.claude.command = <resolved path>`,
   `harness.claude.mode = single_user`, `harness.claude.home = <caller's home>`.
5. **One new summary line** (golden-tested like the S2 screen): `claude code    2.x.y (pinned), logged in as claude.ai,
   sessions admitted by root` when everything holds; otherwise one line that states the reason and that Claude Code is not set
   up (`claude code    not set up: not found on PATH`, `... not logged in (run claude to log in)`, `... login status
   UNVERIFIED`). A missing or unusable `claude` is **never** an error for `init`: OpenCode setup is unchanged.
6. **Enabling gate.** Until the D41 canary evidence of section 2.5 exists, `init` **reports** the line and writes the
   Claude section only with an explicit `--claude` flag; after the evidence, detection enables it by default and Enter on
   the summary accepts it (maintainer question 1). A root caller (D40) is always told "single-user Claude mode is not
   offered to root".

## 5. Version pin UX (recommendation 4)

- At every start the Bridge compares nothing (the pin is checked at the first `init` event of each run, ADR-021 section 8.5,
  unchanged). `cirak doctor` adds read-only lines for this mode: the pinned and the **currently found** version
  (`claude --version`), the pinned path and whether it is still the regular owned file, and the verdict "the CLI changed
  since it was pinned: Claude Code runs will end `unknown` (`IDENTITY_MISMATCH`) until you re-pin with `cirak init
  --update-claude-pin`", plus the `auth status` result. `doctor` never changes anything.
- `cirak init --update-claude-pin` is a **narrow** command: it re-runs only the detection of section 4 (locate, version,
  login status), prints `claude code  2.1.325 -> 2.1.330  (/path/old -> /path/new)`, asks `Pin the new version? [y/N]`
  (default no; `--yes` answers it, because the flag already names the intent), refuses while the restart guard says an
  execution may be in flight unless `--force` (the new pin is read at the next start and the run being drained is the old
  one), writes the config through the existing backup-and-atomic-replace, and tells the operator to restart (`cirak stop`,
  `cirak start`). It never re-pins on its own, never edits any other key, and refuses when the new version is unreadable.
- A CLI **downgrade** is a re-pin like any other (the allowlist is an exact version, ADR-021 D14 Q7); the line shows the
  direction.

## 6. Config surface (recommendation 5)

Keys under the existing `harness.claude.*` of ADR-027 (`internal/config/schema.go:77-98`); the environment names follow
the existing `CIRAK_CLAUDE_*` pattern. All are `Guarded` like their neighbours.

| Key | Env | `two_user` (today) | `single_user` |
| --- | --- | --- | --- |
| `harness.claude.mode` | `CIRAK_CLAUDE_MODE` | default when absent | explicit |
| `harness.claude.command` | `CIRAK_CLAUDE_COMMAND` | root-owned wrapper | **the `claude` binary** (absolute, clean, regular, owned by the caller or root, not group/other-writable, directory likewise, no symlink component) |
| `harness.claude.home` | `CIRAK_CLAUDE_HOME` | the Claude user's home | must equal the caller's home |
| `harness.claude.sessions_file` | `CIRAK_CLAUDE_SESSIONS` | required | **optional** (explicit overrides, section 3) |
| `harness.claude.versions` | `CIRAK_CLAUDE_VERSIONS` | required | required (the pin, one entry) |
| `harness.claude.history_dir` | `CIRAK_CLAUDE_HISTORY_DIR` | required | default `~/.local/state/cirak/claude-history`, 0700 |
| `harness.claude.model` | `CIRAK_CLAUDE_MODEL` | required | **optional**: absent means the argv carries no `--model` (the CLI default); maintainer question 3 |

`config check` (and the start path) in `single_user`: **refuse** uid 0; refuse a `home` that is not the caller's; refuse a
`command` that fails the section 4 file checks; refuse an allowed root that overlaps Cirak's or the CLI's directories
(section 2.4 item 7); refuse any tool profile other than a subset of `Read,Glob,Grep`; accept the absence of
`acl.sessions` (section 3.3). `mode: two_user` behaves exactly as today (a test pins the unchanged argv shape and the
`errClaudeNeedsList` refusal). The wrapper argv convention is unchanged: the Bridge appends the same fixed flags to
`command`, with `--safe-mode` in place of `--setting-sources user` and the extra inline settings keys of section 2.4;
`CheckArgv` gains the single-user shape as a second allowed pattern, never a looser one.

## 7. Slices (at most four; each RED first, with mutants; a fake CLI binary, no network, no real login)

The fake `claude` is a test helper (a tiny Go program built into `t.TempDir()`, or a script in a test fixture) that answers
`--version`, `auth status` (exit 0/1, JSON), and, for a run, prints a fixed `system/init` event and a `result` line, and
records its argv and environment to a file the test reads. No test touches the real CLI, a login, the network or `~/.claude`
(a temp `HOME` is injected).

- **S1: config, detection and pin.** Keys of section 6, `config check` rules, `init` detection and summary line, `doctor`
  lines, `--update-claude-pin`. RED/GREEN: golden summary for found / not found / not logged in / `auth status` missing /
  version unparseable; the common case asks **no** new question; a non-owned or group-writable `claude` is refused; root is
  refused; `--update-claude-pin` writes only the pin keys, asks `[y/N]`, honours the guard; the config written passes
  `config check`. Mutants: pin a version without confirmation; accept a world-writable binary; read any file under
  `~/.claude` (fake HOME with a sentinel file whose open is recorded); echo the CLI output in the summary.
- **S2: single-user runner shape and settings.** `BuildArgv`/`CheckArgv` single-user pattern, the generated inline settings
  (deny rules from the resolved config using `//absolute`, `blockReadsOutsideWorkingDirectories`,
  `disableClaudeAiConnectors`, `--safe-mode`), real-`HOME` environment through `ScrubEnv`, direct exec of `command` (no
  wrapper), the extended post-init check. RED/GREEN: the argv equals the pinned shape; a relocated `token.file` appears in
  the deny list; no `ANTHROPIC_*`/`CIRAK_*` reaches the fake CLI's recorded environment; an init event with plugins, MCP
  servers, `apiKeySource` other than `none`, a different `cwd` or version ends the run `unknown`. Mutants: drop one deny
  path; widen the tool profile; keep `--setting-sources user` with `--safe-mode` both present; pass the parent environment.
- **S3: root admission and discovery for `claudecode:`.** Names-only membership, bounds, per-call recheck, `Policy.Admits`
  third rule, `config check` change, `admitted_by`. RED/GREEN with a fake store directory under a temp HOME: admitted when
  the file exists under an allowed root's encoded directory, refused under another root, refused when the directory is
  absent, a lossy-collision pair behaves as documented, a root over 200 encoded characters is not admitted by root, a
  listing past 1000 fails explicitly, the file is **never opened** (the test removes read permission from it and still
  admits), a symlinked `projects` directory is refused. Mutants: open the file; decode the directory name; admit on
  `resume` success; skip the per-call recheck.
- **S4: acceptance and docs.** The D41 canary driver extension (single-user form A, inline rules only, section 2.5) in
  `cmd/hb-claude-acceptance`, the runbook section (`docs/deploy/CLAUDE_CODE_RUNBOOK.md`, a dedicated-user layout), the
  evidence file, and the ADR-021/ADR-029 text amendments of section 3.3. The driver is operator-run; the slice's own tests
  use the fake CLI. Mutants: a driver that lifts a deny rule for the denied run; a pass without a positive control.

Order: S1 and S3 are independent; S2 needs S1's config; S4 last and it is the gate of section 2.5. No slice changes
two-user behaviour, the OpenCode paths or the MCP tool contract (the `claudecode:` session ID form is existing).

## 8. Alternatives not taken

- **Two-user mode only (status quo).** Stronger isolation, but needs a second OS user, a root-owned wrapper, sudoers and
  `/etc/claude-code`: exactly the friction D41 rejected. It stays as the hardened option.
- **`--bare` with an API key.** `--bare` "never reads OAuth credentials or the system keychain" (headless page), so it needs
  an `ANTHROPIC_API_KEY`, which changes billing and puts a key in the child environment; D5 rules it out.
- **A wider tool profile (`Bash`) behind the OS sandbox.** The sandbox covers shell commands only, is off by default and can
  silently fall back to unsandboxed; it is a separate ADR with its own evidence if ever wanted.
- **Parsing the transcript for `cwd`** (section 3.2 B).

## 9. Consequences and residual risks

- A prompt injection in an allowed root can make a read tool return any file the rules and
  `blockReadsOutsideWorkingDirectories` do not stop, and the answer travels to the MCP caller. In a dedicated account the
  loss is Cirak's own secrets (token, OpenCode password, own TLS key) and the CLI login; on an everyday account it is the
  whole home. Documented as such in the runbook; `doctor` prints one stat-only warning line when the account also holds
  `~/.ssh` or `~/.aws` (maintainer question 4).
- No isolation between the CLI and the Bridge exists in this mode; the controls are the tool profile, the rules and the
  verification, all inside one uid. Compromise of the Bridge process itself is a compromise of the CLI's login and vice
  versa.
- The lossy project-directory encoding admits a lookalike directory's sessions (section 3.3). The runs still execute in the
  allowed root and the profile is read-only.
- Layout and flag behaviour of the CLI can change between versions: the exact-version pin and the fail-closed paths limit it
  to "Claude Code runs end `unknown` until the operator re-pins".
- The human-writer residual of ADR-021 D14 Q1 is unchanged and now more likely (the same account is the interactive CLI user).

## 10. Maintainer questions (each with a recommendation)

1. **Enabling gate.** May `cirak init` enable single-user Claude on detection before the D41 canary evidence exists?
   Recommend **no**: report the line, enable only with `--claude`, switch to default-on after
   `docs/evidence/D41_EVIDENCE_<date>.md` passes.
2. **Admission method.** Names-only membership (section 3 A, amends ADR-021 section 6 and the "nothing is inferred from
   `~/.claude`" sentence) versus keeping the explicit list for Claude. Recommend **A**, with the explicit list kept as an
   override.
3. **Model.** In `single_user`, omit `--model` (the CLI default) or have `init` pick a value. Recommend **omit**; the model
   names and aliases accepted by `--model` were not read for this ADR and must not be invented by `init`.
4. **Account posture.** Refuse single-user Claude for root and recommend a dedicated account (recommended: yes to both), and
   print a stat-only `doctor` warning when `~/.ssh` or `~/.aws` exist in the same account (recommended: yes, warning not
   refusal).
5. **Re-pin with `--yes`.** Allow `cirak init --update-claude-pin --yes` (the flag names the intent) or require a typed
   confirmation on a terminal. Recommend **allow `--yes`**, always printing old and new version and path first.

## 11. Verification status

| Claim | Status | Basis |
| --- | --- | --- |
| `claude --version` is a documented flag | DOCUMENTED **[S]** | cli-reference |
| Output format of `claude --version` | UNVERIFIED | not shown on the page; parse tolerance, slice 1 |
| `claude auth status`: JSON, exit 0 logged in / 1 not; `authMethod` values; `configDirectory` since v2.1.268, `loginExpiresAt` since v2.1.318 | DOCUMENTED | cli-reference, authentication |
| `auth status` makes no network call and reads no credential file | UNVERIFIED | not stated; only the exit code is used |
| `--safe-mode` disables customizations, keeps auth, model, tools, permissions | DOCUMENTED **[S]** + OBSERVED accepted (R6 item 5, 2.1.325) | cli-reference; R6 |
| Inline `--settings` deny rules and `permissions` survive `--safe-mode` | UNVERIFIED | slice 2 / canary |
| Inline deny rules (without a managed file) block `Read`/`Glob`/`Grep` | UNVERIFIED | R6 proved the **managed** rule only; D41 canary |
| `//absolute` and `~/` rule syntax; `Read` rules applied best-effort to `Grep`/`Glob` | DOCUMENTED | permissions page; D41 canary |
| `permissions.blockReadsOutsideWorkingDirectories` exists (v2.1.257+) | DOCUMENTED | settings page |
| It blocks `Grep`/`Glob` and reads of the home directory | UNVERIFIED | D41 canary |
| Deny rules are evaluated before allow rules | DOCUMENTED | permissions page: "Rules are evaluated in order: deny, then ask, then allow" |
| Settings precedence (managed, command line, local, project, user) | DOCUMENTED | settings page |
| Transcript path `~/.claude/projects/<project>/<session-id>.jsonl`, `<project>` encoding, 200-character truncation with a hash | DOCUMENTED | sessions page |
| Entry format internal and unstable | DOCUMENTED | sessions page |
| The truncation hash function | UNVERIFIED | not specified; such roots fail closed |
| Session lookup scope of `--resume` per version | UNVERIFIED | OBSERVED once on 2.1.322 (not bound to cwd) |
| Credential location `~/.claude/.credentials.json` (0600, Linux); auth precedence | DOCUMENTED | authentication page |
| The sandbox covers shell commands only; off by default; may fall back | DOCUMENTED | sandboxing page |
| Layout that the CLI installer produces for the `claude` binary (symlink or file) | UNVERIFIED | handled generically by `EvalSymlinks` |
| Everything in single-user mode on a real host, real login, real CLI | UNVERIFIED | no live run in this ADR |
