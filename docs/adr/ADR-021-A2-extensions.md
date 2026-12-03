# ADR-021 A2: Operator-chosen plugins and MCP servers in harness runs (PROPOSED, D50)

Date: 2026-12-03. Status: **PROPOSED** (design only; no code, no deployment, no behaviour change). Amends, for the single-user Claude
mode only, [ADR-021 A1](ADR-021-A1-single-user-claude.md) section 2.5 (the inline settings and the fixed argv) and the post-init identity
check of section 8.3 of [ADR-021](ADR-021-claude-code-adapter.md) (`plugins=0`, `mcp_servers=0`). The two-user mode and OpenCode behave as today.

**Maintainer direction D50 (2026-12-03):** "Harness'larda olan bazi plugin'leri veya MCP'leri kullanmak isteyebilirim; bunu nasil
ayarlayabiliriz?" Today OpenCode loads whatever its own configuration declares (`~/.config/opencode/opencode.json`, a project
`opencode.json`). A single-user Claude run is plugin-free **by construction** (#832: `syncClaudeAiPlugins:false`, `--strict-mcp-config`,
`--disallowedTools mcp__*`) and the init check requires `plugins=0` and `mcp_servers=0`; the five account plugins of the live run ended
`IDENTITY_MISMATCH: plugins=5`. The goal: the maintainer opts specific extensions in, explicitly, **without weakening the fail-closed identity
check**.

## A2.1 Facts (official docs, read-only through a subagent, accessed 2026-12-03; [V] = read verbatim, [S] = the tool's summary, to re-verify)

- `--mcp-config` "Load MCP servers from JSON files or strings" [V]; `--strict-mcp-config` skips "the MCP servers configured in places such as
  `.mcp.json`, `~/.claude.json`, or a plugin" and loads only the `--mcp-config` ones [S]. Whether it ignores **every** other source (claude.ai
  connectors, managed MCP) is NOT FOUND as an exhaustive statement.
- Config shape: `{"mcpServers": {"<name>": {"command", "args", "env"}}}`; HTTP servers take `type: "http"` with `url` and `headers` [V]. An entry with
  `url` and no `type` is read as stdio and is "a configuration error" [V]. `${VAR}` and `${VAR:-default}` expand in `command`, `args`, `env`, `url`
  and `headers` [S]; an unset variable leaves the text unexpanded and loads the server anyway [V].
- Tool names: `mcp__<server>__<tool>`; plugin servers `mcp__plugin_<plugin>_<server>__<tool>` [V]. Allow rules take globs only after a literal
  `mcp__<server>__` prefix; an unanchored `mcp__*` allow is skipped; a rule with parentheses is skipped [V]. `--disallowedTools "mcp__*"` "removes
  every MCP tool" [V]. `--tools` does not affect MCP tools [S].
- A call that needs approval in `-p` with nothing to answer is **denied** ([V], mcp and headless pages). With `--permission-prompts none` (the A1
  profile) an MCP tool therefore works unattended **only if an allow rule names it**.
- Init event: `plugins` (each `name` and `path`; `path` needs v2.1.283 or later), `plugin_errors`, `mcp_servers` (each `name` and `status`),
  `mcp_server_errors` [V, headless]. Whether plugin-provided MCP servers appear in `mcp_servers`: NOT FOUND. Whether the init `tools` list includes MCP
  tool names: **UNVERIFIED** (the pages read do not say).
- Plugins per invocation: `--plugin-dir <dir or .zip>` and `--plugin-url` "for this session only"; an enabled `--plugin-dir` plugin "replaces a
  same-named installed marketplace plugin" [V]. **A per-invocation way to enable ONLY a listed set of marketplace plugins: NOT FOUND**; `--settings`
  merges above user, project and local and can add or override per-id `enabledPlugins` entries, it does not turn the rest off [V, S]. `-p` shows no
  per-server approval prompt and connects the servers of a project `.mcp.json` unless `--bare` or `--strict-mcp-config` is used [V]. `--safe-mode` (all
  customizations off) and `--bare` (needs an API key, not the subscription login) cannot be combined with an allowlist.

## A2.2 The invariant

**The identity check stays strict and becomes name-exact:** the set of loaded plugin names and MCP server names must equal the operator's allowlist
**exactly**; one extra or one missing name, an unreadable name list, or a server whose `status` is not the connected word ends the run `unknown`
(`IDENTITY_MISMATCH`, closed words, counts only, never a name or path in the diagnostic, as R3-LIVE). With an empty allowlist the check is today's
`plugins=0`, `mcp_servers=0`. The allowlist is **file-only** (config, restart to change); nothing from Chat, the console or a repository extends it.

## A2.3 Design (one recommendation per item; alternatives in each)

### 1. Allowlist model

New keys under `harness.claude.*` (ADR-027, `Guarded`, env names `CIRAK_CLAUDE_*`), all optional, all absent means today's behaviour:
- `plugins`: a list of `{name, dir, digest}`: `dir` an absolute directory the operator **vendored** (a copy of the plugin, not a marketplace
  install), `digest` the sha256 of a canonical manifest of the tree (relative paths, modes, sizes, content hashes; bounded: at most 2,000 files and
  16 MiB). Cirak passes `--plugin-dir <dir>` per entry (fixed position, fixed form) and recomputes the digest at start and again before each exec (the
  pre-exec recheck pattern of A1 section 3.3). *Alternative:* name a marketplace plugin `<marketplace>/<name>@<version>`: **not recommended**, because
  no per-invocation way to enable only that set is documented and a marketplace install is mutable state of the account. Locally installed plugins of the
  account still load (`--setting-sources user` keeps user scope), so the name-exact check is also what rejects them.
- `mcp_config`: an absolute path to an operator-written JSON file, mode `0600`, owned by the caller, every ancestor not group- or other-writable,
  at most 32 KiB, **added automatically to the deny paths** (the R3-LIVE mechanism) so the read tools cannot open it. Cirak parses it at start,
  refuses any server whose name is not in `mcp_servers`, refuses a name in `mcp_servers` that the file lacks, refuses entries it cannot classify (an
  `http` entry without a literal `https://` URL, a `command` that is not an absolute clean path, an unknown field), and passes `--mcp-config <path>`
  after the existing `--strict-mcp-config` (the flag stays: it is what skips every other source).
- `mcp_servers`: the exact list of server names; `mcp_tools`: the exact list of `mcp__<server>__<tool>` names the run may call without a prompt.
  Cirak renders them as `permissions.allow` entries in the **canonical inline settings** (so the byte-for-byte settings check covers them) and
  keeps `--disallowedTools mcp__*` out of the argv **only** when `mcp_tools` is non-empty (the allow rules and the blanket deny cannot both hold; a test pins which
  one the argv carries). A tool not in the list is denied by the CLI itself.

### 2. Secrets of MCP servers

Values only in files: the server's own token file, or an `mcp_env_file` (`0600`, same ancestry rule, in the deny paths, at most 8 KiB, names
`[A-Z][A-Z0-9_]{0,63}`) that Cirak reads at each exec and exports **only the variables the `mcp_config` references as `${VAR}`**, to the child
only. Never in a Cirak config value, in argv, in the inline settings, in a log, an audit line or an error. **Recommended:** a server that takes a file
path (`--token-file`) so no secret is in an environment at all; the env-file route is the fallback. `doctor` checks modes, ownership, ancestry and
that every `${VAR}` has a value, and prints names only, never a value. UNVERIFIED: that an unset variable is detected before the run (the CLI loads the
server with the text unexpanded, so Cirak checks it itself).

### 3. Permissions and the relay

An MCP tool that is not named in `mcp_tools` is denied (headless default), and the profile has no approval prompt to answer (ADR-024 A2 has no Claude
relay path), so **naming a tool in `mcp_tools` is the operator's standing approval** for that tool. Each `mcp_servers` entry carries a `trust` label
set by the operator, `read_only` (default) or `write`: a `write` server may be listed only with exact tool names (a glob is refused), `doctor` prints it,
and the capabilities block shows the label. Cirak cannot classify a tool as read-only from its name: the label is the operator's claim, shown, not
verified. Once ADR-024 A2's classes exist for OpenCode, an MCP tool that writes, sends or reaches the network is human-required there.

### 4. OpenCode

OpenCode's MCP servers and plugins come from its own configuration and Cirak does not write it. Recommended, optional, later: Cirak **reports** the
names it can read from the native API and may refuse a session whose loaded set differs from an operator allowlist (`harness.opencode.expect_extensions`).
**UNVERIFIED:** which native endpoint lists loaded MCP servers and plugins on v1.19.4 (not read for this record); slice S0 reads it. Until then OpenCode
extensions are "operator-owned, unreported".

### 5. Visibility and audit

`get_harness_capabilities` (claudecode block) gains an additive `extensions: {plugins: [name], mcp_servers: [{name, trust}], mcp_tools: [name]}`:
names only, from the config ("declared by the Bridge"), plus `extensions_verified_at` (the time of the last run whose init matched). The console session
page shows the same. The audit line of a run carries the extension names the init event reported, as closed words (names are operator-chosen and
bounded to 64 bytes; a name outside `[A-Za-z0-9._-]` is refused at config load so it can never carry text). A mismatch diagnostic stays counts only.

### 6. What an extension can reach (risk notes)

| Risk | Note and control |
|---|---|
| An MCP server sees whatever the agent sends it and returns text the agent reads | tool output is untrusted data (AGENTS.md); the default stays "none"; each tool is named; `read_only` servers first |
| A plugin is code and prompts the CLI loads (skills, commands, agents, hooks, MCP) | vendored directory, digest recomputed before each exec, `disableAllHooks` stays (whether it also stops plugin hooks is UNVERIFIED, S0), plugin MCP servers are skipped by `--strict-mcp-config` and must be listed in `mcp_config` |
| An HTTP MCP server exfiltrates prompt or file content | `https` only, names the host in the config, listed in the capabilities and the audit; the deny rules do not govern a server's own network access (the `read_only` label is a claim, not a sandbox) |
| A stdio server runs with the CLI's privileges | the `command` is an absolute clean path from the operator's file; its directory must be owned by the caller or root and not group- or other-writable (the A1 command rule); same-UID tampering is out of scope (ADR-020) |
| A secret leaks through argv, env or logs | files only; the env-file route exports only referenced names to the child; tests scan argv, the settings document, logs and audit for a decoy value |
| Extension set drifts silently (an account plugin appears) | the name-exact init check ends the run `unknown`; the guard stays held (unchanged) |
| A repository's `.mcp.json` or plugin enters | `--strict-mcp-config` skips `.mcp.json`; project plugins are not enabled (`--setting-sources user`); the check would catch either |

## A2.4 Slices (at most four; each RED first, a fake CLI binary and fake MCP/plugin trees only; security slices get an independent review)

| Slice | Content | Mutants (must be killed) |
|---|---|---|
| **S1** | Config keys, validation (names, modes, ancestry, sizes, the digest manifest, `https`-only, absolute commands), `config check` and `doctor` refusals with the exact fix, auto deny paths, the unchanged behaviour when the keys are absent | extra server name accepted; `0644` file accepted; a symlinked config accepted; the digest not compared; an `http://` URL accepted |
| **S2** | Argv and canonical settings: `--plugin-dir` per entry, `--mcp-config <path>`, `permissions.allow` from `mcp_tools`, the `--disallowedTools` rule, `CheckArgvSingleUser` for the new shapes; the pre-exec digest recheck; env-file export of referenced names only | a secret in argv or in the settings document; the allow glob for a `write` server; the digest recheck dropped; an unreferenced variable exported |
| **S3** | Identity check by names: the decoder reads `plugins[].name`/`path` and `mcp_servers[].name`/`status` (bounded), the name-exact comparison, closed-word diagnostics (counts only), fake CLI reporting allowlisted, extra, missing and unreadable sets | count-only check (an equal count with a different name passes); an extra server accepted; a disconnected server accepted; a name in the diagnostic |
| **S4** | `extensions` in the capabilities block (golden, additive), the console line, audit names, and the A1 canary/acceptance driver expectations with an allowlisted fake server | a name outside the pattern shown; the capabilities block lists a name the config lacks |

S0 (evidence, before S3, not a PR of this record): run the pinned CLI with an allowlisted fake MCP server and a vendored plugin, under the operator's eye, and
record (a) whether init `tools` lists MCP tool names, (b) whether a plugin's MCP server appears in `mcp_servers`, (c) whether `disableAllHooks` stops plugin
hooks, (d) the init `plugins[].path` form on the pinned version. Nothing in S3 is final until S0.

## A2.5 Maintainer questions (five)

1. **Plugin source.** Vendored directories with a recomputed digest (recommended), or marketplace plugins by name (no documented per-invocation enable-only-these)?
2. **MCP tool approval.** Exact tool names in `mcp_tools` (recommended; naming a tool is your standing approval), or a per-server wildcard for `read_only` servers?
3. **MCP secrets.** The server reads its token from a file (recommended), or Cirak exports referenced variables from a `0600` env file?
4. **OpenCode.** Report-only (recommended, after S0 finds the endpoint) or refuse a session whose loaded set differs from an allowlist?
5. **First extension.** Which concrete plugin or MCP server do you want first? It decides what S0 exercises and whether `trust: write` is needed at all.

## A2.6 Limitations

Design only: nothing was run against the CLI, a plugin or an MCP server. UNVERIFIED: whether `--strict-mcp-config` covers every source; whether init `tools` lists
MCP tools; whether plugin MCP servers appear in `mcp_servers`; whether `disableAllHooks` stops plugin hooks; the `${VAR}` expansion rules (summary only); the
OpenCode native endpoint for loaded extensions; the version at which each documented field appeared beyond those quoted (v2.1.283 for `plugins[].path`,
v2.1.221 for the `--mcp-config` wait). The numbers (2,000 files, 16 MiB, 32 KiB, 8 KiB, 64 bytes) are proposals. If accepted, ADR-021 A1 sections 2.5, 6 and
the post-init check wording are updated by S1 to point here.
