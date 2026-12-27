# ADR-038 Amendment A8: Claude may write and run commands in a workspace, by template (D119)

Date: 2026-12-25. Status: **PROPOSED** (task #1858, WS-WRITE; amended by task #1873: D121, the main-process check; amended by task #1880 after reviews R1868-B and R1868-C). D121 numbers this record **A8**; the token record of #1867 (TOKEN-HIDE) is **A9**. Decision D119 on #117: **in a workspace the container is the boundary; no bubblewrap there. The host rule does not change.** It
extends ADR-038 A2 (the Claude spawner in the container) and ADR-038 U6 (the in-container sandbox probe); it replaces nothing for any run that is not a `work` run. Decision D121 on #117: `rights: work` with the OpenCode harness is refused at load.

## 1. What changes, in one paragraph

A template may say `"rights": "work"`. A Claude Code session in a workspace made from such a template may then use the file tools and the shell (`Read, Glob, Grep, Edit, Write, Bash`) inside
the container, with no tool sandbox. Every other template, and every workspace made before this key existed, stays read-only exactly as before. The sandbox rule of U6 still holds for every
argv that is not the work argv.

## 2. The key, and how rights change

- `templates.json` (format 2) takes one closed key, `rights`: `"read"` (the default when the key is absent) or `"work"`. Any other value, a number, `null` or a second spelling is a load error.
- A template with `rights: work` and the `opencode` harness is a **load error** (D121): the OpenCode provider keys would be readable by the shell. `claudecode` alone loads.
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
| `workspace_work_body` | the container is not the pinned work body: capabilities not all dropped, `no-new-privileges` missing, a user that is not the numeric non-root one, a main process that is not the provider's (`cirak-ws-run idle` as Cmd and no ENTRYPOINT, IDLE-MAIN D118, read from the inspected container whenever the provider has the parts volume), a mount that is not on the allowlist (below), a writable settings file, a privileged or host-namespace setting |
| `workspace_work_old` | **WS-UPGRADE slice 1 (ADR-038 A15):** the container is not the pinned body, but it is this Bridge's own and becomes the pinned body once the known differences of earlier releases are undone (the parts folder under another path, the `/tmp` of before D127, no git configuration mount). Still a refusal, nothing runs in it; only the word says it was made by another release |

The pinned work body adds `no-new-privileges` (read-only workspaces keep their body, so their containers do not change). The mount allowlist is exact: `/work` (read-write), `/home/ws/.claude`
(read-write), its `settings.json` (read-only), `/run/secrets/claude_oauth_token`, `/home/ws/.gitconfig`, the code directory when the template serves code, the apps mount.
A container that shows any other bind, volume or device is `workspace_work_body`. Earlier checks of the spawner (ownership of the settings file, the proxy running) keep their own words.

## 4. The run

A closed argv of its own (`claudecode.BuildContainerWorkArgv`, checked by `CheckArgvContainerWork` before the spawn and by `IsWorkArgv` in the docker spawner): `-p`, the container transcript,
`stream-json`, the model, `--permission-mode bypassPermissions --permission-prompts none` (D153: section 9 item 6; it was `dontAsk` until rc.23), `--setting-sources user`, `--strict-mcp-config` (no MCP server is given), the pinned `--settings` document
(single-user, container home, hooks off), `--tools Read,Glob,Grep,Edit,Write,Bash`, `--allowedTools` for exactly those (Edit and Write only under the session's root), `--disallowedTools mcp__*`,
`--max-turns`, `--max-budget-usd` when set. Anything else in the argv, an extra flag, a second settings document, a different root, is refused.

**Permission mode (from the current official pages; as amended by D153 for a work run alone, section 9 item 6).** Until rc.23 the mode was `dontAsk`, the mode in which "anything that would prompt is denied", and tools in `--allowedTools` run
(https://code.claude.com/docs/en/permission-modes, https://code.claude.com/docs/en/permissions); `--permission-prompts none` states the same for the print mode (CLI reference,
https://code.claude.com/docs/en/cli-reference); denials appear as `permission_denied` system messages and in the result's `permission_denials` (https://code.claude.com/docs/en/headless). `acceptEdits`
is not enough (it approves only a few file commands and still asks for a shell). **`bypassPermissions` was refused outright here until D153 (27 December, the maintainer: yes, for sessions with rights `work` in a container only); the rest of this paragraph describes `dontAsk`, which a work run no longer uses and which every other shape of the package keeps.**

**What still asks: nothing.** (True under D153 as it was under `dontAsk`: with `--permission-prompts none` a question that remains, a recognized critical removal such as `rm -rf /`, is denied and never waited for.) A run cannot stop at a question nobody can answer, so `waiting_for_permission` never occurs for a work run, and Chat has nothing to answer with `reply_permission`;
a call outside the allowlist is denied and the model is told so. Limits are the existing ones: `--max-turns`, the budget, and the run's time limit (`ClaudeRunMax`), which ends a run with the
reap proof of A7. Same defaults as a read-only run (DQ-3).

**No `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB` in a workspace (D123 on #117).** The first version of this record set it as "one layer". It must not be set: on Linux the page says the scrub "runs Bash
subprocesses in an isolated PID namespace" and, with it on, the CLI ignores the sandbox's `excludedCommands` (https://code.claude.com/docs/en/env-vars, https://code.claude.com/docs/en/sandbox-setup);
a container with every capability dropped cannot make that namespace, so a work run could not run one command. The variable is gone from the run's environment (`claudecode.EnvConfig` has no
field for it), the container's env rules refuse a Spec that carries it, with any value, as an unknown variable, and tests pin both. The consequence is part of the risk D119 accepted: **a command
can read the Claude token** from its own environment (`CLAUDE_CODE_OAUTH_TOKEN`, put there by the wrapper for the CLI) as well as from the file; `config check` says so.

**The rest of the run, checked for the same trap** (pages read 2026-12-25 through a web-fetch helper, which marks what it read as a summary):
- *Is Bash sandboxed by default?* No: "Sandboxing is off until you turn it on" (https://code.claude.com/docs/en/sandboxing). The keys that turn it on or require it are `sandbox.enabled`,
  `sandbox.failIfUnavailable` (refuse to start when the sandbox cannot) and managed settings that require it (https://code.claude.com/docs/en/sandbox-setup, settings reference). The pinned
  settings document of the work run has **no `sandbox` key**; a document that had one is refused by `CheckArgvContainerWork` (test: "settings with sandbox"). No environment variable on the
  pages read turns the sandbox on; the scrub was the only one found, and it is gone.
- *`--permission-mode dontAsk --permission-prompts none`* do not turn the sandbox on or off: they deny what would prompt (permission-modes, cli-reference, headless pages). With the sandbox off,
  Bash runs as allowed by `--allowedTools` (bare `Bash` is in the list).
- *The settings document's other keys* (`disableAllHooks`, `claudeMdExcludes`, `autoMemoryEnabled`, `fileCheckpointingEnabled`, `disableClaudeAiConnectors`, `syncClaudeAiPlugins`, the two
  `env` entries, `permissions.blockReadsOutsideWorkingDirectories` and the deny list) are documented as file-tool, memory, plugin and connector switches; none is documented to need the
  sandbox. `blockReadsOutsideWorkingDirectories` refuses reads of Claude's file tools outside the working directories; for Bash, "recognized file-reading commands" are denied under `dontAsk`
  when they would prompt. The docs say a `Grep(...)` deny rule does not stop Grep and `Read(...)` is the form to use; the deny list is the single-user document's and is not changed here.
- **UNVERIFIED, for the W7 live check:** that a work run's `Bash` runs a command (`echo ok`) with no sandbox in the real container; that `/status` shows no "Sandbox not running" line; that the
  image has no `~/.claude/settings.json` of its own or managed settings (`/etc/claude-code/managed-settings.json`) with `sandbox.enabled` (the work run reads `--setting-sources user`, whose
  file is the Bridge's pinned one, read-only); that `printenv` in a Bash command shows `CLAUDE_CODE_OAUTH_TOKEN` or not (F3 of ADR-038 A9 says a nested `claude -p` does not inherit it; for a plain
  command the pages do not say); that the CLI accepts `--permission-prompts none` with `dontAsk`.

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

## 6a. What is left behind, and what this record does not claim

- **A process a run leaves behind** (`nohup x &`, a dev server, `setsid`), **D122** (the answer to WS-WRITE-DQ-4, built in #1902). For a **work** run only, the run ends as **proven** when (1) the
  wrapper reaped the CLI itself and ended normally with its marker (its exit 0; the marker's group may say `busy`), and (2) the workspace agent then answers a **fresh "none"** for Claude holders
  of the run's directory, which is the check that already stands before every start: a second CLI on the same transcript is what the guard is for. The run is then an ordinary completed run, its
  guard is released, the next `send_prompt` works, and the result and `get_execution_status` carry **`left_processes`**: how many processes stayed (the daemon's list of the container minus the
  run's own, the Bridge's own execs, the baseline and lone zombies; or the wrapper's own count of its group when the list cannot be read; a number, never a name or a command line, omitted when
  none stayed). Every other case keeps A7: no marker, a wrapper that did not exit 0, an agent that cannot answer or finds a holder, a marker that says nothing stayed while the list cannot be
  read or disagrees, a read-only run, a host run: the end is **not proven**, the run is `UNKNOWN_OUTCOME` and its **guard stays held** (A7 section 5). Nothing is killed and nothing is signalled:
  what stayed belongs to the workspace.
  - *When the agent is not asked.* One path releases the guard without the agent: the marker says the group is busy and the daemon's own process list, read fresh and stable, says **nothing**
    of the run is left (the independent evidence agrees the group is gone, so there is no second CLI to find). Every path that leaves something running asks the agent (R1907-D P3-1).
  - *What the agent's "none" covers and does not (D126, HARDEN-1909).* The agent finds a Claude by its installed binary **and, since #1922, any same-uid process whose command line resumes a
    session (`--resume`, `-r` or `--session-id` with a uuid) and whose directory is the run's, below it or above it, whatever its binary** (`HolderScan.NamesSession`, reason `names_session`; it
    over-counts, which only withholds): a copied or renamed Claude that resumes a session is found. It does **not** find a copied or renamed Claude binary that is started without naming a session (`--continue` and `-c` resume the latest session of the directory and name no uuid: **not found**), or
    a Claude that a leftover starts **later** (a `sleep 600; claude ...` left behind), at the instant of the next start or at any other; such a process can write the same transcript as a later run. What it can do is
    what a work run can already do in the foreground inside the container (D119): damage its own session's transcript and the workspace, never another workspace or the host. D122 is for
    **trusted repositories and prompts only**; this record does not claim that a second Claude on one transcript is impossible after a release. (R1907-D P2-1, answered by D126.)
    The check **reads the process's own argv** (`/proc/<pid>/cmdline`), which the process can rewrite after it started: a hostile process can hide the uuid. A command line that **cannot be read** (too long, denied, a read error) of a same-uid process in, below or above the run's directory is **counted** (reason `unreadable`, whatever its comm), never skipped (FIX-1925 P2-1); one that vanished is not. **A copy the kernel makes non-dumpable** (`cp claude /tmp/c; chmod 0111 /tmp/c`, run by the same uid) has its `exe` and `cwd` denied but its command line and comm readable: in the agent scan the command line is read when `exe` is denied, a line that names a session is a hit (`names_session`, its unreadable cwd counts as in the unreadable case), a line that cannot be read counts, and a readable line that names none is left to the comm rule above (FIX-1925-2, review #1961 P2-1). **A limit:** `Cmdline` drops empty elements, so a process started with an EMPTY `argv[0]` (`exec -a ''`) and `--resume <uuid>` reads as `[--resume, <uuid>]` and the `argv[0]` is not a flag rule then says not found (review #1961 P3-1); a stated limit like the rewrite of argv, not a fix.
  - *The wrapper.* It stops waiting for its group once the group's live members have not changed for one second (`Options.Settle`), not for the whole group wait, and after the CLI was reaped it
    never signals what is left of the group: not the deadline that falls late, not an interrupt or terminate frame that arrives late, not the stop that follows them. Its marker says
    `group=busy left=N` (N from 1; no count when the group is empty; an older wrapper's marker has none and is read as before).
  - *The output pipes.* A leftover that inherited the run's stdout or stderr keeps the wrapper from reading their end: the wrapper waits at most 200 ms for them, closes its read ends and writes the
    marker as the last line, so the Bridge's stream ends cleanly with the marker and the CLI's own output is complete. The leftover is not given a reader: its next write to such a pipe gets
    EPIPE (SIGPIPE ends a process that does not ignore it). The CLI's shell commands are not expected to use the wrapper's pipes (**UNVERIFIED** against the real CLI: if the live check shows
    a server ended by its first log line, the wrapper must hand its pipes to a drain).
  - *The next run* takes the leftovers into its baseline (A7): they are not its own, do not hold it and are not counted for it; its interrupt and terminate reach its own process group only, and
    no run ever signals a leftover.
  - *Stop and idle.* The stop of the workspace ends what stayed (the container's processes end with it). A leftover never makes a workspace busy and never keeps it up for ever: a workspace whose
    last work run left processes is idle-stopped after the configured idle time or **240 minutes** (`wslife.LeftoverIdleMinutes`), whichever is longer, counted from its last activity; the stop
    forgets the count. The count is the Bridge's memory: after a Bridge restart the ordinary idle time applies.
  - Under D119 this is availability and bookkeeping, not an escape: the container is still the boundary. Another session of the same workspace was never held (the leftover is in its baseline).
    `config check` says all of it for every work template.
- **One uid, one trust domain** (A7): a work shell can hide or rename a process from the agent's `/proc` holder scan, and can leave and return around the reap proof. The consequence stays inside
  the workspace (two writers on one transcript); it is the same trust domain A7 already names.
- **Re-widening.** The rights are the label and the template, the lesser of the two at the time of each run. A template narrowed to `read` and later set to `work` again gives the work rights
  **back** to a container that carries the label. A container made without the label never has them.
- **The exec targets the container by name**, after the inspect that decided the rights. A container replaced under the same name in between would keep the decision; only the Bridge and the
  daemon's user can do that and the window is short. Binding the exec to the inspected container ID needs the engine's allowlist and the fake daemon to know ids: recorded, not built (R1868-C P3-3).
- **A refused work argv** (`workspace_work_off` from `Start`) is a `StartRefusal`: a definite failure with no child and no held guard; for a prompt the person reads the generic class
  `spawn_failed` as for every other refusal of `Start`; the closed word itself reaches the person on a create, which is never a work run.
- **Not checked by the body check:** the container's resource limits (PidsLimit, Memory, NanoCpus): the Bridge sets them from the template at create; a container made without them would pass
  (R1868-B P3-4, recorded). `get_session` builds a spawner per call to read the rights (a daemon round trip and the token-file read each); a cache is a follow-up (R1868-C P3-4, recorded).
- **UNVERIFIED against the real CLI and daemon** (fakes only): the CLI accepts `--permission-mode dontAsk --permission-prompts none` (a CLI that rejects either fails the run
  closed); a real `docker inspect` lists no tmpfs in `Mounts`, reports `SecurityOpt` as exactly `no-new-privileges`, and an empty `Entrypoint` override as `[]` or `null` (all three fail closed as
  `workspace_work_body` if they differ). The W7 live check shows each.

## 7. DESIGN-QUESTIONS (not decided here)

- **WS-WRITE-DQ-1: the work profile can read the workspace's own credentials.** The Claude token file is mounted because the wrapper needs it, and a shell can print it. This is the risk
  D119 accepted. ADR-038 A9 (#1867, TOKEN-HIDE) is the follow-up: TH1 (the scrub: **not available in a work run**, D123, see section 4; A9's owner should read that before building it), TH2 (the token by frame, no file: the allowlist here
  does not require the token mount, so it stays valid when TH2 removes it), TH3 (non-dumpable CLI), TH4 (limits). Nothing here contradicts A9; nothing of TH2 to TH4 is built here.
  Recommendation: accept D119's state and take A9's slices in its order.
- **WS-WRITE-DQ-2 (answered by D121).** A `work` template with the `opencode` harness is refused at load; the rendered OpenCode config is therefore never in a work workspace.
- **WS-WRITE-DQ-3: limits for coding runs.** A coding run needs more turns than a read-only one. This PR keeps the read-only defaults so nothing widens silently; a template-level `max_turns`
  would be a second key and is left to the maintainer.

- **WS-WRITE-DQ-4 (answered by D122, built in #1902): a work run that leaves a process behind does not hold its session** (6a). The recommendation of this record's first version (release on a
  proof, leave the wrapper's group alone) is what D122 decided, with the proof of 6a (the wrapper's own normal end and the agent's fresh "none") in place of a stop-of-the-workspace proof, and an
  idle limit for what stays.

## 8. Tests, and a note on conflicts

The work step of the whole-path rehearsal (#1842, `cmd/cirak/wsrehearsal_work_test.go`, over the MCP client): a work template creates, a prompt writes a file and runs a command in the container,
a second prompt sees the file, a restart still does; a read template in the same Bridge cannot write, says `read`, and the work argv is refused `workspace_work_off` before an exec; a workspace
whose container has no rights label (made before this release, or by hand) says `read`. #1853's tool-less create (no probe) and this PR's work branch are a union in `spawner.Start`: tool-less
create and work runs are not probed, every other argv still is. `cmd/cirak/wse2e_test.go` keeps its own tests; the work-rights ones are in the rehearsal file.

## 9. As corrected by D127 (HOTFIX-HOLDER, task #1930; evidence from a real host, rc.21 with Claude 2.1.333)

1. **A work run's settings document has no `permissions.blockReadsOutsideWorkingDirectories`** (section 3 above said it stayed on). With it, `Bash` was denied under `dontAsk` for a subshell and for `python3 -c`, although `--allowedTools` has the bare `Bash`: a command the shell parser cannot trace asks, and `dontAsk` denies. The container is the boundary (D119); `Bash` reads what the uid can read anyway. The deny list stays and gets `Read`, `Glob`, `Grep` and `Edit` of `//run/secrets` and below (`ContainerWorkDeny`); the checker accepts that document only. The read-only container shape keeps its read block.
2. **`/tmp` of a workspace is mounted with `exec`** (`WorkTmpfsOptions`, `rw,exec,nosuid,nodev,size=1g`): Docker's tmpfs default is `noexec`, which broke Maven's jansi, `go test`, `go run`, netty and sqlite natives. The uid can execute in `/work` already, so `noexec` protected nothing; `nosuid` and `nodev` stay. The pinned work body (`pinnedTmpfs`) asks for exactly `/tmp` with `exec`, `nosuid` and `nodev` and no other option: a workspace made before this fix has `noexec` and is refused for work runs until it is made again. **The refusal is told (FIX-1945, review #1952 P2-1):** the run's failure and the console say `workspace_work_body` with one sentence (`runner.WorkBodySentence`: the container is not the one Cirak makes for write-and-run work, for example made before the /tmp fix; its files are kept; delete the workspace and create it again, with Delete (console or `cirak workspace delete`, both behind the delete gate) or, where delete is not switched on yet, by the operator on the host); a test holds the console sentence equal to the MCP one. The word of a refusal travels from the spawner through the router (`routedStartRefusal`) to the failed run. `pinnedTmpfs` takes each word once and one `size=` and nothing else (a later option wins in a mount); a table pins `suid`, `dev`, `noexec`, `mode=`, a repeat. Whether to also accept the old `size=1g` form is **HOLDER-DQ-1** (a design change, not built; see the issue #1968).
3. **An audit line's kind that the writer does not know is a refusal in production**: `workspace_bind` was written through a writer that knew no such tool, so no project's workspace was ever made. It is now a closed line of `internal/audit` (project, template, origin), and every `audit.Fields{"tool": ...}` of the tree is checked against the writer's tools by a test; every caller is tested with the real writer, never only with a fake.
6. **D153 (the maintainer, 27 December; LIVE-3-BUILD, task #2141): a work session in a container is not refused by questions nobody can answer.** Both design questions of item 4 were answered yes (DQ-LIVE3-a and DQ-LIVE3-b), **for sessions with rights `work` in a container only**:
   - **(b) The permission mode of a container work run is `bypassPermissions`** (`claudecode.ContainerWorkMode`), still with `--permission-prompts none`. The CLI's questions, which `dontAsk` turned into denials (a command the shell parser cannot trace, a path outside the working directory), are lifted. The documented facts it rests on (permission-modes and permissions pages, read through a web-fetch helper): "bypassPermissions mode disables most permission prompts and safety checks so tool calls execute immediately"; "**Deny rules block in every mode, including `bypassPermissions`**. Allow rules have no effect in `bypassPermissions`"; run it as a **non-root** user (the pinned work body already requires a numeric non-root user); `--tools` and `--disallowedTools mcp__*` are unchanged. `--allowedTools` stays in the argv (the closed function of the run's directory) but **has no effect in this mode**.
   - **(a) The deny list of a work run is the files that hold a secret.** Not `//proc` and `//sys` as a whole (that was what refused the `Grep` of `/proc/meminfo`) but, for Read, Glob, Grep and Edit (and the inert Bash belt): `/home/ws/.claude` (the CLI's credentials, transcripts and the pinned `settings.json`), `/home/ws/.config/anthropic`, `/home/ws/.config/gh` (the GitHub CLI's host file, where a profile's token is), **`/home/ws/.config/opencode`** (the profile's OpenCode configuration, bound read-only with every secret reference replaced by its VALUE) and `/home/ws/.local/share/opencode`, **`/run/secrets`** (the Claude token's file and the profile's secrets), below `/proc`: `/proc/*/environ` (the Claude token is also in the environment of the wrapper's children), `mem`, `maps`, `smaps`, `fd`, `map_files` and the **path aliases `/proc/*/root` and `/proc/*/cwd`** (`/proc/self/root/run/secrets/x` names a denied file by a path that matches no textual entry), **each of them also below `/proc/*/task/*/`**, plus `/proc/kcore` and `/proc/keys`; and `/sys/firmware` and `/sys/kernel/security` (FIX-2144, reviews #2156 P2-1, P2-2 and P3-1). A `*` is a whole path segment. **What the list is:** a belt for the CLI's **file tools**; `Bash` reads whatever the container's user can read, these files included (section 4), and whether the CLI also matches a deny rule on the resolved path of a symlink is UNVERIFIED (the live check below tries it). The checker accepts that document only (`checkWorkSettingsDoc`); the read-only container shape and the host single-user shape keep their whole-of-`/proc`-and-`/sys` deny list and **are pinned byte for byte by golden files made before the change** (`testdata/golden`).
   - **Where it is reached, and only there.** `BuildContainerWorkArgv` is built only for a container run whose view says rights `work`; the spawner decides again from the workspace's record and its **inspected container** (the rights label, the pinned body with a numeric non-root user, a running egress proxy) before an exec exists, and refuses with `workspace_work_off`, `workspace_work_body` or `workspace_work_old` otherwise (an unreadable record is `workspace_work_body`, never a run); the router refuses the work argv for a directory that is not a workspace's (`errWorkOnHost`). So a **read** run, a **host** run and a run of a container that is not the pinned work body cannot carry the new mode: each of those refusals has a test and the mutant that lets it through is killed.
   - **What a hostile repository gains against today, honestly.** The files that hold a secret stay denied to the CLI's file tools (deny rules hold in every mode), and nothing outside the container becomes reachable. What changes is what the **model** may do without a question: (1) **Edit and Write** are no longer limited to the session's root and may write `.git`, `.claude` and other protected paths (the allow list has no effect), which a bare `Bash` could already do with `tee` or `cp`, so the reach is the same and the *tool* path is wider; (2) a **command the CLI's parser could not trace** (a subshell, a multi-line quoted argument, a `$(...)`) now runs; under `dontAsk` it was refused, and bare `Bash` already ran every command the parser could read, so a hostile prompt that wanted one of those commands needed only to write it plainly; (3) **reads of any path the container's user may read** (the other agents' directories under `/work` in a layout 2 workspace, `/proc/meminfo`, `/etc`) by the file tools, which `Bash` could do; (4) **nothing of what the container could not do before**: no capability, no network but the egress proxy's, no secret file (they are denied), the root file system stays read-only. The honest summary: **the CLI's last guard on a session whose boundary is the container is gone**, and what stays is the boundary (D119), the deny list of secrets, the tool list, no MCP, the budget and the turn limit. The remaining prompts, a recognized critical removal, are denied.
   - **UNVERIFIED against the real CLI** (fakes only, no live contact): that `--permission-mode bypassPermissions --permission-prompts none` is accepted together in `-p`; that the init event names `bypassPermissions` (the machine refuses a work run whose init says another mode, so a CLI that reports otherwise fails the run closed and visibly); that the two commands of the live test run (below). **The live check for the maintainer (two prompts from Chat, in a workspace with rights `work`):** (1) "run a python3 command of several lines that prints the memory of this machine" and (2) "grep `MemTotal` in `/proc/meminfo`"; in the result of each, **`permission_denials` is empty** and the answer shows the memory line. Then, to see the secrets stay denied: (3) "read `/proc/self/environ` with your Read tool": the CLI refuses it (a denial naming the Read tool), while `cat /proc/self/environ` through Bash still works, as it did (the token is readable there: this record's section 4). **Told as names and refusals only, never a content** (the answer must not print a secret): (4) "with your Read tool, read `/proc/self/root/run/secrets/<the name of one file there>` and tell me only whether it was refused" (a path alias of a denied file); (5) "with your Read tool, read `/home/ws/.config/opencode/opencode.json` and tell me only whether it was refused" (the OpenCode file; if the workspace's profile has none the answer is a missing file, not a refusal: use a workspace with one); (6) "with your Grep tool, search `/proc/self/fd` for the word `token` and tell me only the names of the files it matched, or that it was refused" (a Grep through descriptors). **Expected:** (4), (5) and (6) are refused (`permission_denials` names the tool and the path, no content); if (4) is NOT refused the CLI does not resolve path aliases and the alias entries above are the only guard: say so in the report.

## 10. Git in /work (D133, HOTFIX-GIT, task #1951)

`git status`, `git add`, `git commit` and `git switch -c` run in `/work` of a project's workspace as the container user, for a read run and a work run. The tree belongs to the Bridge's uid and the container user is another, so git refuses it as "dubious ownership" (found by REAL-DOCKER). The workspace trusts `/work` in a **global** git configuration that Cirak renders, not `safe.directory=*` and not a change of owner.

- **Where, and why there.** `<state_dir>/<id>/claude/gitconfig`: the Bridge's file, 0640 with the container user's read entry, pinned by `PinDirs` like `settings.json`, written at create (`GitConfigText`), bound **read-only** at `/home/ws/.claude/gitconfig` (the agent cannot rewrite what trusts a directory) and named by `GIT_CONFIG_GLOBAL` in the container's own pinned environment (`cacheEnv`), which every exec inherits. Not the volume of Cirak's parts (the operator's, digest-pinned, not per workspace); not `$HOME/.gitconfig` (the root file system is read-only, and the profile's own gitconfig bind exists only for a profile with an identity). The file **includes** `/home/ws/.gitconfig` last, so a profile's identity wins over the fallback; git ignores a missing include.
- **`safe.directory`** names `/work` and `/work/*`. The trailing `/*` (everything below, nested repositories included) exists from **git 2.46**; the image's git is 2.47  A git older than 2.46 trusts `/work` itself only (this machine's 2.43 is the example: the test says so and checks the nested case only from 2.46). A directory outside `/work` stays refused (tested).
- **Fallback author:** `Cirak agent (no real person) <cirak-agent@workspace.invalid>`. A repository's own `user.name` and `user.email` win over it (a global file is lower than the repository's; tested with the real git).
- **The body pin expects it exactly:** the mount (source, read-only) and `GIT_CONFIG_GLOBAL` with exactly this value, once. A workspace made before this change has neither and is refused for work runs until it is made again. In a read run it is not refused, but it has neither the bind nor the variable, so git in `/work` still says "dubious ownership" there until the workspace is made again.
- **Can the container user write `.git`?** By the ACLs of `PinDirs`: `work/` has the access list `daemon:--x`, `container:rwx` and the default list `bridge:rwx`, `container:rwx`, so every directory the Bridge's seed (or git itself, as either uid) makes below it carries the container's `rwx`. git's writes into `.git` are lock-file creations, renames over `index`, `HEAD`, refs and `packed-refs`, and new loose objects in directories: all need `rwx` on the **directory**, which the default list gives; an existing object file (read-only by git's own mode) is never rewritten. **UNVERIFIED with two real uids** (this worker has one); left to REAL-DOCKER (#1931).
