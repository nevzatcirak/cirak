# ADR-038 Amendment A8: Claude may write and run commands in a workspace, by template (D119)

Date: 2026-12-25. Status: **PROPOSED** (task #1858, WS-WRITE). Decision D119 on #117: **in a workspace the container is the boundary; no bubblewrap there. The host rule does not change.** It
extends ADR-038 A2 (the Claude spawner in the container) and ADR-038 U6 (the in-container sandbox probe); it replaces nothing for any run that is not a `work` run. Not for rc.21: the next release.

## 1. What changes, in one paragraph

A template may say `"rights": "work"`. A Claude Code session in a workspace made from such a template may then use the file tools and the shell (`Read, Glob, Grep, Edit, Write, Bash`) inside
the container, with no tool sandbox. Every other template, and every workspace made before this key existed, stays read-only exactly as before. The sandbox rule of U6 still holds for every
argv that is not the work argv.

## 2. The key, and how rights change

- `templates.json` (format 2) takes one closed key, `rights`: `"read"` (the default when the key is absent) or `"work"`. Any other value, a number, `null` or a second spelling is a load error.
- `cirak config check` prints one **warning** per `work` template and says the D119 risk (section 6). It is a warning, not an error: it is the operator's choice.
- A workspace keeps the rights it was made with. The container carries the label `cirak.rights=work` from its creation. **Effective rights = the label says `work` AND the template still says
  `work`.** So a template changed to `read` narrows every workspace at the next run; a template changed to `work` widens **nothing** that exists: a workspace made as read-only never becomes
  `work` (no silent widening). To widen, make a new workspace (delete the old one, or use a new root). This is the only way rights go up.

## 3. Refusals (closed words, before an exec exists)

The decision is made from the workspace's record (label, template) and the **inspected container**, never from the argv alone. A work argv that is refused starts nothing and carries one word:

| Word | When |
|---|---|
| `workspace_work_off` | the workspace has no `work` rights (label missing or template not `work`), or the run is a **host** run: the router refuses the work argv on any route that is not a Docker workspace |
| `workspace_work_proxy` | the provider has no egress proxy, or the workspace's proxy container is not there |
| `workspace_work_body` | the container is not the pinned work body: capabilities not all dropped, `no-new-privileges` missing, a user that is not the numeric non-root one, a mount that is not on the allowlist (below), a writable settings file, a privileged or host-namespace setting |

The pinned work body adds `no-new-privileges` (read-only workspaces keep their body, so their containers do not change). The mount allowlist is exact: `/work` (read-write), `/home/ws/.claude`
(read-write), its `settings.json` (read-only), `/run/secrets/opencode`, `/run/secrets/claude_oauth_token`, `/home/ws/.gitconfig`, the code directory when the template serves code, the apps mount.
A container that shows any other bind, volume or device is `workspace_work_body`. Earlier checks of the spawner (ownership of the settings file, the proxy running) keep their own words.

## 4. The run

A closed argv of its own (`claudecode.BuildContainerWorkArgv`, checked by `CheckArgvContainerWork` before the spawn and by `IsWorkArgv` in the docker spawner): `-p`, the container transcript,
`stream-json`, the model, `--permission-mode dontAsk --permission-prompts none`, `--setting-sources user`, `--strict-mcp-config` (no MCP server is given), the pinned `--settings` document
(single-user, container home, hooks off), `--tools Read,Glob,Grep,Edit,Write,Bash`, `--allowedTools` for exactly those (Edit and Write only under the session's root), `--disallowedTools mcp__*`,
`--max-turns`, `--max-budget-usd` when set. Anything else in the argv, an extra flag, a second settings document, a different root, is refused.

**Permission mode (from the current official pages).** `dontAsk` is the mode in which "anything that would prompt is denied", and tools in `--allowedTools` run
(https://code.claude.com/docs/en/permission-modes, https://code.claude.com/docs/en/permissions); `--permission-prompts none` states the same for the print mode (CLI reference,
https://code.claude.com/docs/en/cli-reference); denials appear as `permission_denied` system messages and in the result's `permission_denials` (https://code.claude.com/docs/en/headless). `acceptEdits`
is not enough (it approves only a few file commands and still asks for a shell) and `bypassPermissions` is refused outright.

**What still asks: nothing.** A run cannot stop at a question nobody can answer, so `waiting_for_permission` never occurs for a work run, and Chat has nothing to answer with `reply_permission`;
a call outside the allowlist is denied and the model is told so. Limits are the existing ones: `--max-turns`, the budget, and the run's time limit (`ClaudeRunMax`), which ends a run with the
reap proof of A7. Same defaults as a read-only run (DQ-3).

`CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1` is set for a work run (https://code.claude.com/docs/en/env-vars). It is **one layer, not the boundary**: the page does not list every variable it removes, and the
files below are not variables.

## 5. Create, prompt, resume, restart, and what is told

Create, prompt and resume keep the profile because the profile is the workspace's (label + template), read again at every run; a Bridge restart reads the same two things. A create in a
workspace stays the toolless bootstrap whatever the rights are. `get_session` has `rights` (`read` or `work`; absent for a session that is not a workspace's), `create_session` returns it, the
console session page has a Rights row, and the audit lines of `create_session` and `send_prompt` carry `rights=`.

**git.** Commits work: the container has the profile's `.gitconfig` (identity only). **No push right comes with this slice:** no credential helper, token or SSH key is mounted for git. A
`push` needs a credential the slice does not give; if a profile mounts one, the operator has put it where the shell can read it (section 6).

## 6. The risk, stated (D119)

With no tool sandbox, the shell runs as the container's user and can: read `/run/secrets/claude_oauth_token` (the Claude token the CLI itself needs), every other file under `/run/secrets` the
profile mounted, the rendered OpenCode configuration with its provider keys when the profile has one, `/home/ws/.gitconfig`; read and **rewrite** `/home/ws/.claude` (its own transcripts and the
session store) and anything under `/work`; reach whatever the workspace's egress proxy allows. The ADR-038 A2 line "the worker sandbox is what kept tools from reading the environment" does not
hold in a work run. That is the price D119 accepts; the container (no capabilities, no-new-privileges, the proxy, the quota, the user namespace) is what is left, and the `config check` warning
says so.

## 7. DESIGN-QUESTIONS (not decided here)

- **WS-WRITE-DQ-1: the work profile can read the workspace's own credentials.** The Claude token file is mounted because the CLI needs it, and a shell can print it. Options: (1) accept it,
  with the token scoped to the workspace's own account and rotated, as D119 reads *(recommended now; this PR)*; (2) deliver the token through a local helper the CLI calls (`apiKeyHelper`) so no
  file holds it, which needs a verified CLI behaviour and a slice of its own; (3) refuse `work` for a profile that has any secret other than the token. This PR does (1): the allowlist of section 3 admits the token file and the OpenCode secret mount, and nothing else under `/run/secrets`.
- **WS-WRITE-DQ-2: a `work` profile that mounts OpenCode provider keys.** The rendered OpenCode config (with inlined provider keys) is on the allowlist, so a work run's shell can read it. Say
  whether a `work` template may carry the `opencode` harness at all (recommended: no; refuse it at load, a small follow-up), or whether the keys are accepted like the Claude token.
- **WS-WRITE-DQ-3: limits for coding runs.** A coding run needs more turns than a read-only one. This PR keeps the read-only defaults so nothing widens silently; a template-level `max_turns`
  would be a second key and is left to the maintainer.

## 8. Known conflicts

PR #1853 (SANDBOX-CREATE) changes the same probe condition in `spawner.Start`: it reads `!singleUser && !IsToolless` there, and this PR adds the work branch before it
(`if IsWorkArgv { checkWorkStart } else if !singleUser {probe}`); the two merge as a textual conflict of one line, not a logical one (a toolless create is neither). The rehearsal test of #1850 is
not on `main`; the rehearsal here is `cmd/cirak/wse2e_test.go`'s own.
