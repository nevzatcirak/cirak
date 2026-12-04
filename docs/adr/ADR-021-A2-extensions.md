# ADR-021 A2: Operator-chosen plugins and MCP servers in harness runs (ACCEPTED, D56)

Date: 2026-12-03 (revised the same day after reviews #859 and #860, task #876, and again after the delta re-reviews #892 and #893, task #900). Status: **ACCEPTED (D56, 2026-12-03)** (merged PROPOSED in #851; the maintainer accepted Q1 to Q4 as recommended and named the first extensions in Q5; the answers
are section A2.5). Design only: no code, no deployment, no behaviour change; every slice takes effect only when it is merged (the implementation slices are queued
behind the earlier rc.6 work). Amends, for the single-user Claude mode only, [ADR-021 A1](ADR-021-A1-single-user-claude.md) section 2.5 (the inline settings and
the fixed argv) and the post-init identity check of section 8.3 of [ADR-021](ADR-021-claude-code-adapter.md) (`plugins=0`, `mcp_servers=0`). The two-user
mode and OpenCode behave as today.

**Maintainer direction D50 (2026-12-03):** "Harness'larda olan bazi plugin'leri veya MCP'leri kullanmak isteyebilirim; bunu nasil
ayarlayabiliriz?" Today OpenCode loads whatever its own configuration declares (`~/.config/opencode/opencode.json`, a project
`opencode.json`). A single-user Claude run starts **without claude.ai account-synced plugins and without any MCP server** (#832:
`syncClaudeAiPlugins:false`, `--strict-mcp-config`, `--disallowedTools mcp__*`) and the init check requires `plugins=0` and `mcp_servers=0`; the five
account plugins of the live run ended `IDENTITY_MISMATCH: plugins=5`. The goal: the maintainer opts specific extensions in, explicitly, **without
weakening the fail-closed identity check**.

**Precondition, stated plainly.** #832 stops the **synced** plugins only. A plugin installed **locally** in the account's user scope still loads under
`--setting-sources user`, and `--settings` cannot turn the rest off (A2.1). The name-exact check below rejects such a run. So this feature needs an
account with **no other local plugins** (the dedicated account A1 recommends), or the operator removing each one from that account's own state. A run that
fails with `plugins=N` after vendoring a plugin means a stray local plugin, not a broken feature; `doctor` says so (S1). Q1 asked the maintainer to
confirm the account is clean; **D56 accepted Q1 as recommended, but whether the live account really has no other local plugin is not established by this record: UNVERIFIED, S0 and S1's `doctor` check it.**

## A2.1 Facts (official docs, read-only through subagents, accessed 2026-12-03; [V] = read verbatim, [S] = the tool's summary, to re-verify)

- `--mcp-config` "Load MCP servers from JSON files or strings" [V]; in `-p` it waits for pending servers up to `MCP_TIMEOUT` (30 s by default, v2.1.221) [V].
  `--strict-mcp-config` skips "the MCP servers configured in places such as `.mcp.json`, `~/.claude.json`, or a plugin" and loads the `--mcp-config` ones
  [S]; **"places such as" is not exhaustive**, and a deployed `managed-mcp.json` makes it exit at startup instead (reported by a reviewer, UNVERIFIED here).
  A project `.mcp.json` is also kept out by `--setting-sources` and `disabledMcpjsonServers`; `-p` shows no per-server approval prompt for one otherwise [V].
- Config shape: the `{"mcpServers": {"<name>": {...}}}` wrapper is documented for `.mcp.json`; for `--mcp-config` it is **inferred** (the page says only
  "JSON files or strings"). HTTP servers take `type: "http"` with `url` and `headers` [V]; an entry with `url` and no `type` is read as stdio and is "a
  configuration error" [V]. `${VAR}` and `${VAR:-default}` expand in `command`, `args`, `env`, `url` and `headers` for `.mcp.json` [S]; whether the same holds
  for `--mcp-config` is **UNVERIFIED**. An unset variable leaves the text unexpanded and loads the server anyway [V]; a reviewer reports that credential
  variables in a remote `url`/`headers` read as empty without a warning (UNVERIFIED), so Cirak checks every referenced variable itself.
- Tool names: `mcp__<server>__<tool>`; plugin servers `mcp__plugin_<plugin>_<server>__<tool>` [V]. Allow rules take globs only after a literal
  `mcp__<server>__` prefix; an unanchored `mcp__*` allow is skipped; a rule with parentheses is skipped [V]. `--disallowedTools "mcp__*"` "removes every MCP
  tool" [V]. `--tools` does not affect MCP tools [S].
- A call that needs approval in `-p` is denied unless something approves it: allow rules, `PermissionRequest` hooks and the permission mode decide first
  (headless page). In **this profile** (`disableAllHooks`, `--permission-prompts none`, mode `default`) an allow rule is the practical path; the
  MCP-specific statement is UNVERIFIED.
- Init event (headless page table): `plugins` (each `name` and `path`, listed without a version note), `plugin_errors` (each `plugin`, `type`, `message`),
  `mcp_servers` (each `name` and `status`), `mcp_server_errors`. **The note "The `path` field requires Claude Code v2.1.283 or later" qualifies
  `plugin_errors[].path`** (the resolved path of a `--plugin-dir` that failed to load), not `plugins[].path`; the minimum version for `plugins[].path` is
  therefore **not documented: UNVERIFIED**, and S0(d) measures it on the pinned version. `mcp_servers[].status` is one of `pending`, `connected`, `failed`,
  `needs-auth`, `disabled` [V, agent-sdk/mcp page]. The init `tools` array **lists the `mcp__` tools of each server that has connected by then, plus those of servers with a cached tool list**; tools of a
  server that has not connected are absent [V, same page]. Whether plugin-provided MCP servers appear in `mcp_servers`: NOT FOUND.
- Plugins per invocation: `--plugin-dir <dir or .zip>` and `--plugin-url` "for this session only"; an enabled `--plugin-dir` plugin "replaces a same-named
  installed marketplace plugin" [V]. **A per-invocation way to enable ONLY a listed set of marketplace plugins: NOT FOUND**; `--settings` merges above user,
  project and local and can add or override per-id `enabledPlugins` entries, it does not turn the rest off [V, S]. `--safe-mode` (all customizations off) and
  `--bare` (needs an API key, not the subscription login) cannot be combined with an allowlist.

## A2.2 The invariant

**The identity check stays strict and becomes exact on identity, not on counts or names alone.** After init, all of these must hold, or the run ends
`unknown` (`IDENTITY_MISMATCH`, closed words, counts only, never a name or path in the diagnostic, as R3-LIVE):
1. **Plugins:** for every plugin the CLI reports, the pair `(name, resolved path)` equals a vendored entry `(name, staging path)` of the allowlist, and every
   allowlist entry is reported; compared as a **multiset** (a name reported twice fails). A plugin whose `path` is absent from the init event fails closed
   (the feature refuses to start when the pinned version does not report it, S0(d)). `plugin_errors` must be present-and-empty or absent-and-known; any entry fails.
   (This closes the case where the vendored directory fails to load while an account plugin of the same name loads instead.)
2. **MCP servers:** the multiset of reported names equals `mcp_servers`; each `status` is exactly the word `connected` (any other word, `pending` included, fails, which also removes the cached-tool-list case before
   item 3 runs); `mcp_server_errors` is **absent or empty** (the official table lists it only when there are errors, the same form as `plugin_errors`: present-and-empty
   or absent-and-known passes, any entry fails). **`pending` costs availability:** a healthy but slow server (the connection wait is bounded by `MCP_TIMEOUT`, 30 s) can still be
   `pending` at init, and that run then ends `unknown` and **holds the guard** (D14 Q3), needing an operator release; S0(g) measures how often the pinned version reports
   `pending` for a healthy local server, and a bounded wait for the servers before the first prompt is an option for S2, not a change to the check (how to wait in `-p` is UNVERIFIED).
3. **Tools:** the init `tools` array lists **every** `mcp__` tool of each connected server (A2.1), while `mcp_tools` is only the subset the run may call without a prompt, so an
   exact-set comparison against `mcp_tools` would fail every run of the recommended least-privilege configuration. The check is therefore split: (a) the **non-MCP** names (every
   name that does not start with `mcp__`) are compared **exactly** to the profile's built-in set (`sameSet` of `internal/adapters/claudecode/state.go`), which still catches a plugin
   adding `Bash` or any other built-in; (b) every `mcp__` name must start with `mcp__<server>__` of an allowlisted server that item 2 found `connected`, and any other
   prefix (an unlisted server, a `mcp__plugin_...` name that is not an allowlisted plugin server) fails the run; (c) every `mcp_tools` entry must be present in the array. A server
   tool that is **not** in `mcp_tools` is expected and does not fail the run (the allow list, not the identity check, decides what can be called without a prompt). Applies once S0(a)
   confirms that MCP tool names are listed.
4. With an empty allowlist the check is today's `plugins=0`, `mcp_servers=0`. The allowlist is **file-only** (config, restart to change); nothing from Chat, the
   console or a repository extends it. D14 Q7's exact-version allowlist stays, and S1/S3 gate every quoted init field on the pinned version.

## A2.3 Design (one recommendation per item; alternatives in each)

### 1. Allowlist model

New keys under `harness.claude.*` (ADR-027, `Guarded`, env names `CIRAK_CLAUDE_*`), all optional, all absent means today's behaviour. **Encoding:** ADR-027's `List`
kind is a list of strings, so `plugins` (a list of objects) is **JSON text**, the pattern of `harness.opencode.agent_permissions`, with the same text in the
environment form. **`mcp_servers` is JSON text too** (a list of `{name, trust}`; `trust` is `read_only` (default) or `write`, section 3), because a string list has no place for the per-server label; the plain string lists
(`mcp_tools`, `mcp_secret_files`) use the existing list forms.
- `plugins`: JSON text of a list of `{name, dir, digest}`: `dir` an absolute directory the operator **vendored** (a copy of the plugin, not a marketplace install),
  `digest` the sha256 of a canonical manifest of the tree. **Tree rules (S1):** the walk refuses symlinks, hardlinks (link count above one), special files and any
  path outside `dir`; every file is owned by the caller or root; `dir` and every ancestor are not group- or other-writable (the `mcp_config` ancestry rule); at most
  2,000 files and 16 MiB. **Staging:** Cirak verifies the tree, copies it into a private `0700` per-run staging directory, recomputes the digest **over the copy**, passes
  the **staging path** as `--plugin-dir`, and removes the staging directory only after the child has exited; after init the reported `plugins[].path` must equal the
  staging path (A2.2.1). **Location and lifetime:** the parent is a Cirak-owned `0700` directory under the caller's state directory (owned by the caller, every ancestor not
  group- or other-writable: the `mcp_config` ancestry rule), never a shared temporary directory; each staging directory is created with `O_EXCL` under a random name and `0700`; at
  start Cirak sweeps directories of that parent that match the naming pattern, are owned by the caller and belong to no live run (a crashed run's leftovers), refusing to follow a
  symlink while doing so. This removes the window between the check and the CLI's read for everyone but the same user. **Same-user residual:** a process of the same OS user
  (the live OpenCode agent) can write into the staging copy between the digest and the CLI's read; ADR-020 places same-UID tampering out of scope, and the ADR does not claim
  otherwise.
  *Alternative:* name a marketplace plugin `<marketplace>/<name>@<version>`: **not recommended**, because no per-invocation way to enable only that set is documented
  and a marketplace install is mutable state of the account.
- `mcp_config`: an absolute path to an operator-written JSON file, mode `0600`, owned by the caller, every ancestor not group- or other-writable, at most 32 KiB.
  It is **added to the Claude deny list explicitly** (S1 wires it into `claudeDenyList`, `cmd/cirak/claudesingle.go`; the R3-LIVE unit scan reads unit files and does
  not know this key) so the read tools cannot open it. Cirak parses it at start and refuses: any server whose name is not in `mcp_servers`; a name in `mcp_servers`
  the file lacks; entries it cannot classify (an `http` entry without a literal `https://` URL, a `command` that is not an absolute clean path, an unknown field); and
  **any `headers` or `env` value that is not exactly `${VAR}`**, a `url` carrying userinfo (`user:pass@`) or a query that looks like a credential, and an `args` element that is a credential flag with a literal value (`--token X`, `--token=X`, `--password`, `--api-key`, `--secret`, `--auth` and the like) unless the value is `${VAR}` or an absolute path listed in `mcp_secret_files`. The refusals are a **closed heuristic**, not a classifier: Cirak cannot recognise an arbitrary argument that happens to be a secret, so "the file holds references only" holds for `headers`, `env`, `url` userinfo and the listed flag shapes, and an operator-written secret in another argument is not detected (a `doctor` warning names every argument that is not an obvious path or flag); argv of the stdio command is also readable through `/proc/<pid>/cmdline` by any same-user process, which is why the file route is preferred (S1 mutants below). It passes `--mcp-config <path>`
  after the existing `--strict-mcp-config`; the flag stays, noting that A2.1 says "places such as", so S0 tests a managed-MCP deployment before the wording "skips every
  other source" is used anywhere.
- `mcp_servers`: the exact list of server names (each with its `trust` label, JSON text as above); `mcp_tools`: the exact list of `mcp__<server>__<tool>` names the run may call without a prompt. Cirak renders them as
  `permissions.allow` entries in the **canonical inline settings** (so the byte-for-byte settings check covers them; S2 also checks the rendered document against
  `ErrSingleSettingsTooLarge` and caps the number of entries) and keeps `--disallowedTools mcp__*` out of the argv **only** when `mcp_tools` is non-empty (a test pins
  which one the argv carries).

### 2. Secrets of MCP servers

Values only in files, and **every secret file Cirak knows about (`mcp_config`, each `mcp_secret_files` entry and the optional env file) is protected from the Claude `Read` tool and refused otherwise; a secret file the operator does not list is not detected**, because the profile keeps `Read, Glob, Grep` and an injected agent could
read a token into its context and send it out through an allowlisted MCP tool.
- New key `mcp_secret_files`: the exact list of absolute paths of every file a server reads a secret from (a `--token-file`, a credentials file) plus the optional
  `mcp_env_file`. Each is mode `0600`, owned by the caller, every ancestor not group- or other-writable, at most 8 KiB for the env file. **All of them are added to the
  Claude deny list explicitly and `config check` and the start refuse unless every one is covered** by the effective deny list (S1 test and mutant "token file outside the
  deny list accepted"); where Cirak can recognise a secret-file argument in an `mcp_config` entry (an absolute path argument), it must be one of the listed files, and an
  unrecognised reference is a `doctor` warning, never silence.
- `mcp_env_file` (names `[A-Z][A-Z0-9_]{0,63}`) is read at each exec and Cirak exports **only the variables the `mcp_config` references as `${VAR}`**, to the child only.
  A secret in the child's environment is readable by any same-user process through `/proc/<pid>/environ` (a same-user OpenCode agent included); the wording "to the child
  only" does not mean isolated, and the file route is preferred for that reason. Never in a Cirak config value, argv, the inline settings, a log, an audit line or an error.
- **Residual, stated:** where OpenCode runs as the same OS user (the live deployment), its shell can read these files too (ADR-033 section 4 states the same for its token);
  the deny list protects the **Claude** side only. Q3 asks the maintainer to accept that residual or to isolate the server's credentials another way.
- `doctor` checks modes, ownership, ancestry, deny coverage and that every `${VAR}` has a value; it prints names only, never a value. UNVERIFIED: that `${VAR}` expands in
  `--mcp-config` at all, so the env-file route is a fallback that S0 must test before it ships.

### 3. Permissions and the relay

An MCP tool that is not named in `mcp_tools` is denied in this profile (A2.1), and the profile has no approval prompt to answer (ADR-024 A2 has no Claude relay path), so
**naming a tool in `mcp_tools` is the operator's standing approval** for that tool. Each `mcp_servers` entry carries a `trust` label set by the operator, `read_only`
(default) or `write`: a `write` server may be listed only with exact tool names (a glob is refused), `doctor` prints it, and the capabilities block shows the label.
Cirak cannot classify a tool as read-only from its name: the label is the operator's claim, shown, not verified. Once ADR-024 A2's classes exist for OpenCode, an MCP tool
that writes, sends or reaches the network is human-required there. **The claim "a tool not in the list is denied by the CLI itself" depends on S0(c):** a plugin may ship
hooks, and a plugin `PermissionRequest` hook is documented as something that approves a headless call; if `disableAllHooks` does not stop plugin hooks, a vendored plugin could
approve tools the allowlist does not name, and the blanket `--disallowedTools mcp__*` is dropped only to let the allow list work. So **S0 gates S2 (argv and settings) as well
as S3**, and an operator-chosen, digest-checked plugin is trusted code, as this ADR says.

### 4. OpenCode

OpenCode's MCP servers and plugins come from its own configuration and Cirak does not write it. Recommended, optional, later: Cirak **reports** the names it can read from the
native API and may refuse a session whose loaded set differs from an operator allowlist (`harness.opencode.expect_extensions`). **UNVERIFIED:** which native endpoint lists
loaded MCP servers and plugins on v1.19.4 (not read for this record); slice S0 reads it. Until then OpenCode extensions are "operator-owned, unreported".

### 5. Visibility and audit

`get_harness_capabilities` (claudecode block) gains an additive `extensions: {plugins: [name], mcp_servers: [{name, trust}], mcp_tools: [name]}`: names only, from the config
("declared by the Bridge"), plus `extensions_verified_at` (the time of the last run whose init matched). The console session page shows the same. **The audit line of a run
carries the allowlist names from the config on a run whose init matched** (the check proved them equal to what the CLI reported; names are operator-chosen, at most 64 bytes,
and a name outside `[A-Za-z0-9._-]` is refused at config load), and **counts only on a mismatch**: an init-reported name is never copied into the audit, a diagnostic or a log
(S3 test with a fake extra plugin whose name carries control characters and an oversized string).

### 6. What an extension can reach (risk notes)

| Risk | Note and control |
|---|---|
| An MCP server sees whatever the agent sends it and returns text the agent reads | tool output is untrusted data (AGENTS.md); the default stays "none"; each tool is named; `read_only` servers first |
| A plugin is code and prompts the CLI loads (skills, commands, agents, hooks, MCP) | vendored directory, tree rules, a verified per-run staging copy, `disableAllHooks` stays (whether it also stops plugin hooks is UNVERIFIED and gates S2/S3, S0(c)), plugin MCP servers are skipped by `--strict-mcp-config` and must be listed in `mcp_config` |
| A plugin hook approves a tool the allowlist does not name | S0(c) decides; until then the feature is not enabled; the trusted-code statement of section 3 |
| An HTTP MCP server exfiltrates prompt or file content | `https` only, names the host in the config, listed in the capabilities and the audit; the deny rules do not govern a server's own network access (the `read_only` label is a claim, not a sandbox) |
| A server's token file is read by the agent | every secret file is in the Claude deny list and refused at start otherwise; the same-user OpenCode residual is stated (section 2, Q3) |
| A stdio server runs with the CLI's privileges | the `command` is an absolute clean path from the operator's file; its directory must be owned by the caller or root and not group- or other-writable (the A1 command rule); same-UID tampering is out of scope (ADR-020) |
| A secret leaks through argv, env or logs | files only; a literal `headers`/`env` secret is refused; the env-file route exports only referenced names to the child and is readable through `/proc` by a same-user process; tests scan argv, the settings document, logs and audit for a decoy value |
| Extension set drifts silently (an account plugin appears, or a same-named one replaces a vendored plugin) | the `(name, path)` multiset check, `plugin_errors` and the exact `connected` word end the run `unknown`; the guard stays held (unchanged) |
| A repository's `.mcp.json` or plugin enters | `--strict-mcp-config` and `--setting-sources user` keep a project `.mcp.json` and project plugins out; the check would catch either |

## A2.4 Slices (at most four; each RED first, a fake CLI binary and fake MCP/plugin trees only; security slices get an independent review)

**Dependencies:** S2 needs S0 and S1; S3 needs S0 and S1; S4 needs S1 and S3; the version gate of D14 Q7 for every quoted init field is in S1 and S3.

| Slice | Content | Mutants (must be killed) |
|---|---|---|
| **S1** | Config keys and their encoding (`plugins` as JSON text), validation (names, modes, ancestry, sizes, the digest manifest and the tree rules, `https`-only, absolute commands, only `${VAR}` for `headers`/`env`), `mcp_config`, the secret files and the env file **wired explicitly into the Claude deny list** with `config check` and the start refusing a file not covered, `doctor` refusals with the exact fix (including "a stray local plugin"), the unchanged behaviour when the keys are absent | extra server name accepted; `0644` file accepted; a symlinked config accepted; a symlinked or hardlinked plugin file accepted; the digest not compared; an `http://` URL accepted; a literal `headers` value accepted; **a token file outside the deny list accepted**; a `url` with userinfo accepted; a `--token` literal argument accepted |
| **S2** | Argv and canonical settings: `--plugin-dir <staging>` per entry (verified copy, digest over the copy), `--mcp-config <path>`, `permissions.allow` from `mcp_tools` (size bound and entry cap), the `--disallowedTools` rule, `CheckArgvSingleUser` for the new shapes; the pre-exec digest recheck; env-file export of referenced names only | a secret in argv or in the settings document; the allow glob for a `write` server; the digest recheck dropped; the digest taken from the source tree instead of the staging copy; an unreferenced variable exported |
| **S3** | Identity check: the decoder reads `plugins[].name`/`path`, `plugin_errors`, `mcp_servers[].name`/`status`, `mcp_server_errors`, `tools` (bounded); the exact `(name, path)` multiset, the exact `connected` word, errors empty, the tools reconciliation, closed-word diagnostics (counts only), the audit name source; fake CLI reporting allowlisted, extra, missing, duplicated, same-name-different-path and unreadable sets | count-only check (an equal count with a different name passes); **same name, different path accepted**; **`plugin_errors` ignored**; a duplicated name accepted; an extra server accepted; a `pending` or `failed` server accepted; an init-reported name in the audit or the diagnostic; the tools check dropped; **"a server tool outside `mcp_tools` fails the run"** (it must NOT fail: a server exposing `a`, `b`, `c` with only `a` allowed passes); **"an `mcp__` name of an unlisted server accepted"**; **"a non-MCP extra tool (`Bash`) accepted"**; a missing `mcp_tools` entry accepted; `mcp_server_errors` absent treated as failure (or present-and-non-empty as success) |
| **S4** | `extensions` in the capabilities block (golden, additive), the console line, audit names (config names on a match, counts on a mismatch), and the A1 canary/acceptance driver expectations with an allowlisted fake server | a name outside the pattern shown; the capabilities block lists a name the config lacks |

**S0 (evidence, before S2 and S3, not a PR of this record):** besides the fake-server run below, S0 **verifies the five first extensions of D56 Q5 (section A2.5)** from their official sources; run the pinned CLI with an allowlisted fake MCP server and a vendored plugin, under the operator's eye, and record
(a) whether init `tools` lists MCP tool names (the docs say it does for connected servers), (b) whether a plugin's MCP server appears in `mcp_servers`, (c) whether `disableAllHooks`
stops plugin hooks and whether a plugin `PermissionRequest` hook can approve a call, (d) that `plugins[].path` is reported on the pinned version and the minimum version for it,
(e) whether `${VAR}` expands in `--mcp-config`, (f) the managed-MCP behaviour of `--strict-mcp-config`, and (g) how often the pinned version reports `pending` at init for a healthy local server, and whether a bounded wait before the first prompt is possible in `-p`. Nothing in S2 or S3 is final until S0.

**S0b (the D56 Q5 extensions; part of S0, read-only, official sources only, no config written before it is done).** For each of GitHub MCP (read-only), Context7 MCP, codegraph MCP
(https://github.com/colbymchenry/codegraph), Hallmark (https://www.usehallmark.com/) and superpowers skills (https://claudecowork.im/resources/superpowers), S0 records: the **type**
(MCP server, plugin, or skills), the **transport** (stdio, http), the **secrets needed** (which token, which file), whether it exposes **read-only or write tools** (and whether the write ones
can be excluded), the **license**, and a **pinnable version** (a tag, a digest, a vendored copy). Anything S0 cannot establish from an official source is marked UNVERIFIED in its record and the
extension is not configured. **No secret is created by a worker**: a token or key file is the maintainer's to create and place (item 2 of section A2.3). Until S0b is done, all five are
UNVERIFIED on the six points above; nothing in this record states any of them.

## A2.5 Maintainer questions and the D56 answers (five)

**D56** (maintainer, 2026-12-03, recorded in #117) accepted Q1 to Q4 as recommended and answered Q5; each answer follows its question.

1. **Plugin source and the account.** Vendored directories with a recomputed digest copied to a per-run staging directory (recommended), or marketplace plugins by name; **and is the
   account clean** (no local plugins in its user scope; the dedicated account of A1)?
   **Decided (D56 Q1, 2026-12-03): vendored plugin directories with a recomputed digest, copied to a per-run staging directory.** The clean dedicated account stays the precondition; whether the live account is clean is UNVERIFIED (S0, S1's `doctor`).
2. **MCP tool approval.** Exact tool names in `mcp_tools` (recommended; naming a tool is your standing approval), or a per-server wildcard for `read_only` servers?
   **Decided (D56 Q2, 2026-12-03): exact MCP tool names in `mcp_tools`** (naming a tool is the standing approval); no per-server wildcard.
3. **MCP secrets.** The server reads its token from a file listed in `mcp_secret_files` and covered by the deny list (recommended), or Cirak exports referenced variables from a `0600`
   env file; and do you accept the residual that a same-user OpenCode agent can read those files?
   **Decided (D56 Q3, 2026-12-03): MCP secrets live in files covered by the deny list** (`mcp_secret_files`); **the same-user residual is accepted.**
4. **OpenCode.** Report-only (recommended, after S0 finds the endpoint) or refuse a session whose loaded set differs from an allowlist?
   **Decided (D56 Q4, 2026-12-03): OpenCode is report-only** (after S0 finds the native endpoint); no refusal on a differing loaded set.
5. **First extension.** Which concrete plugin or MCP server do you want first? It decides what S0 exercises and whether `trust: write` is needed at all.
   **Decided (D56 Q5, 2026-12-03): the first extensions are** GitHub MCP (read-only), Context7 MCP, codegraph MCP (https://github.com/colbymchenry/codegraph), Hallmark
   (https://www.usehallmark.com/) and the superpowers skills (https://claudecowork.im/resources/superpowers). **S0 exercises and verifies each from official sources** (S0b above:
   type, transport, secrets needed, read-only versus write tools, license, pinnable version) **before any configuration; no secret is created by a worker.** Everything about these
   five is **UNVERIFIED** in this record (nothing was fetched for it). Open points, not decisions:
   - **`trust: write`:** needed for none of the five **only if** S0b confirms that GitHub MCP can be limited to read-only tools; if any of them exposes write tools that cannot be
     excluded, that is a DESIGN-QUESTION for the maintainer, not decided here.
   - **DESIGN-QUESTION (not decided here):** this amendment models two extension kinds, plugin directories (`--plugin-dir`) and MCP servers (`--mcp-config`). Hallmark and the
     superpowers skills may be skills or plugin-packaged skills; if S0b finds a skills-only artifact that neither kind carries, whether A2 gains a third kind (the skills vendored inside
     a plugin directory is already allowed by the existing model) is a maintainer decision.
   - Whether each of the five works at all in a headless single-user `claude -p` run (an MCP server reported `pending` at init, S0 item g) is UNVERIFIED.

## A2.6 Limitations

Design only: nothing was run against the CLI, a plugin or an MCP server. UNVERIFIED: how often a healthy server is still `pending` at init and whether a bounded wait is possible in `-p`; whether `--strict-mcp-config` covers every source and the managed-MCP behaviour; whether plugin MCP
servers appear in `mcp_servers`; whether `disableAllHooks` stops plugin hooks and whether a plugin hook can approve a call; the minimum version that reports `plugins[].path`; the
`${VAR}` expansion rules for `--mcp-config` (summary only) and the empty-variable behaviour; the shape wrapper for `--mcp-config`; the OpenCode native endpoint for loaded extensions;
the version at which each other documented field appeared (v2.1.283 is for `plugin_errors[].path`, v2.1.221 for the `--mcp-config` wait). The numbers (2,000 files, 16 MiB, 32 KiB,
8 KiB, 64 bytes) are proposals. If accepted, ADR-021 A1 sections 2.5, 6 and the post-init check wording are updated by S1 to point here.
