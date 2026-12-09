# ADR-037: Console → VS Code attach to the session's harness

Date: 2026-12-09. Status: **PROPOSED**. This is a design document only. It writes no code and changes no default, and nothing in it is
enabled until its slices are merged and the maintainer has answered section 8. It was written for maintainer decision **D63**
(2026-12-09, issue #117): the console's "Open in VS Code" link should open VS Code **already attached** to that session's harness in a
terminal, without the maintainer typing the attach command by hand. It extends ADR-031 section 5 (the code-server deep link) and ties
into ADR-035 section 4 (the single writer) and Q4 (a holder appearing mid-run interrupts Cirak's run).

It changes no D-item. D63 is an extension of D17 Q1/Q2's code-server link, not a reversal of anything.

**Evidence base.** Facts about Cirak cite `main` at `94ac4b6`. Facts about the harnesses and code-server are static reading of public
sources on 2026-12-09; nothing was run against a live Bridge, OpenCode, Claude Code or code-server. Section 2 lists each fact with its
source, and anything not settled by a source is marked **UNVERIFIED**.

## 1. Problem

The maintainer uses the console's "Open in VS Code" link to reach a session's folder, then has to type the attach command by hand:
which harness, which session id, in which directory. That is exactly the error-prone, manual step D63 wants gone. The link should carry
the session, and code-server should run the right attach command in a named terminal.

The hard part is not the link; it is that attaching is **another writer** to the same session (ADR-010, ADR-035 section 4). Opening a
terminal attached to a session Cirak is currently driving corrupts the transcript (Claude: E4 "messages from one of them can be
missing"; OpenCode: one server, one session, two clients). So the attach must first check single-writer, fall back to watch-only when
busy, and only take over through the existing interrupt path.

## 2. Verified facts

### 2.1 OpenCode (1.19.x, the live install)

| # | Fact | Source | Status |
|---|---|---|---|
| O1 | Every local OpenCode client connects to one shared background server, which owns sessions, configuration, permissions and tool execution; `--server <url>` connects a client to a specific server | https://opencode.ai/docs/cli/ ("Background service") | VERIFIED |
| O2 | `opencode mini` is a minimal interactive client whose `--help` lists "session, model, agent, prompt, and replay options" | https://opencode.ai/docs/cli/ ("Mini") | VERIFIED |
| O3 | The TUI/`mini` client opens a *given* session by a `--session <id>` flag (and `opencode run` is the non-interactive prompt path) | not in the docs page; the exact flag and its semantics on 1.19.x | **UNVERIFIED** (S1 re-checks with `--help` of the pinned version) |

The Bridge runs the OpenCode server at `127.0.0.1:4196` (ADR-017/ADR-021). An attach is therefore "a client of that server opening the
given session": `opencode mini --session <id> --server http://127.0.0.1:4196` (or the equivalent `--session` spelling S1 pins).

### 2.2 Claude Code (2.1.333 pinned, docs up to 2.1.339)

| # | Fact | Source | Status |
|---|---|---|---|
| C1 | `claude --resume <session-id>` resumes a specific session by ID (searches the current project then every project) | https://code.claude.com/docs/en/cli-reference (`--resume`) | VERIFIED |
| C2 | `claude attach <id>` attaches to a running background session in the terminal | same page (`claude attach`) | VERIFIED |
| C3 | The transcript lives at `~/.claude/projects/<project>/<session-id>.jsonl`; the config dir can be moved with `CLAUDE_CONFIG_DIR` | https://code.claude.com/docs/en/sessions | VERIFIED |

An attach for Claude is `claude --resume <id>` run with `cwd` = the session's directory and the same `CLAUDE_CONFIG_DIR`/settings the
worker profile will use (ADR-035 Q7 (a), a per-worker `CLAUDE_CONFIG_DIR`).

### 2.3 code-server (4.146.0)

| # | Fact | Source | Status |
|---|---|---|---|
| V1 | code-server loads VS Code extensions; an extension is installed from a `.vsix` file (`--install-extension <path>`), not only from the marketplace | code-server install docs / `code-server --help` | VERIFIED |
| V2 | An extension can create and run a terminal via the VS Code API (`vscode.window.createTerminal`) and send text to it | VS Code extension API (Terminal) | VERIFIED |
| V3 | code-server's open-folder deep link is `/?folder=<path>` (the link ADR-031 section 5 already builds) | ADR-031 section 5, `internal/console/deeplink.go` | VERIFIED (repo) |
| V4 | code-server is served behind the oauth2-proxy + the console gate (ADR-031 section 1) | ADR-031 section 1 | VERIFIED (repo) |

## 3. Mechanism (recommendation: a first-party extension, not a `tasks.json`)

Two ways to make "open the folder and run a command" happen. The ADR recommends a **first-party "Cirak attach" extension**.

| Option | What it is | Verdict |
|---|---|---|
| (a) **First-party extension** | A small VS Code extension, installed from a pinned `.vsix` (never a marketplace fetch), that reads the session from the deep link and opens a named terminal running the attach command | **Recommended** |
| (b) `.vscode/tasks.json` with `runOn: folderOpen` | A task file committed into the repository, auto-run when the folder opens | Rejected: needs automatic-task trust; writes into the operator's repositories (untrusted worker trees); and the command would be fixed per repo, not per session |

**The deep link.** The existing link is `https://<code host>/?folder=<root>`. S1 adds one query parameter, `session=<harness>:<id>`
(percent-encoded, the harness-qualified id the console already renders as `/session/<harness>/<id>`), and a `harness=<opencode|claudecode>`
parameter. Nothing else is carried, and **no secret, path or command is ever in the URL**. The extension reads `folder`, `harness` and
`session` and ignores everything else.

**Validation of the session id.** The extension never trusts the URL. It validates the id the same way the console does:
- the shape: `opencode:ses_<hex>` (ADR-022) or `claudecode:<uuid>` (`claudecode.ParseSessionID`);
- the folder is an **admitted root** (the extension asks the console's `GET /api/state` for the list of sessions and refuses an id or a
  folder that is not in it — the same source the console uses, so a forged or stale id is refused);
- the harness parameter matches the session's harness.

The attach command is then **built by the extension from a closed template**, never from URL text:

- OpenCode: `opencode mini --session <id> --server http://127.0.0.1:4196` (O1, O3; the exact flag S1 pins from `--help`).
- Claude: `claude --resume <id>` with `cwd` = `<folder>` and `CLAUDE_CONFIG_DIR` = the session's config dir when one is configured
  (C1, C3; ADR-035 Q7).

The extension has no network access beyond `localhost` (the console and the harness), runs in code-server behind the oauth2-proxy +
gate (V4), and is a first-party artifact installed from a pinned `.vsix` (V1).

## 4. Single writer (before any attach)

Before the extension opens the terminal, it asks the console (a GET, read-only) whether the session is currently active or uncertain:

1. **Idle** (no Bridge execution `running`/`submitting`/`unknown`, no held guard) → open the attach terminal.
2. **Busy or unknown** → do not attach. Instead open a **watch-only** view with a visible banner:
   - OpenCode: a read-only view of the session if the harness supports one (else the session detail page).
   - Claude: a tail of the transcript (read-only), the same data the console detail shows.
   - The banner says the session is busy and names the run, and offers an explicit **"take over"**.
3. **Take over** (explicit, never automatic): the button calls the existing interrupt path — the console's `interrupt_execution` for a
   `running` execution, or the operator `release_guard` (ADR-020) for an `unknown` one — and only after the interrupt is acknowledged
   and the session reads idle does the extension open the attach terminal. This is ADR-035 Q4 (a holder appearing mid-run interrupts
   Cirak's run) applied to a human holder, in the other direction.

The watch-only view is a **separate** mode from attach: it never opens the native client, so it cannot corrupt the transcript. The
check is re-run once before the terminal opens, and the residual race (a prompt arrives between the check and the attach) is the same as
archive's (ADR-022 5.1) and is made rare by the idle check.

## 5. Security

- **No command injection.** The attach command is a closed template with a validated id and folder; no URL text reaches argv except the
  validated id (which matches a strict shape) and the folder (a byte-equal admitted root, percent-decoded then re-checked).
- **No session confusion.** The id is harness-qualified and must match the console's current list; a forged, stale or other-user id is
  refused (section 3).
- **No secrets in the URL.** Only `folder`, `harness` and `session`; never a token, a path outside an admitted root, or a command.
- **No path outside admitted roots.** The folder must be an admitted root; the extension refuses anything else.
- **code-server stays behind the oauth2-proxy + gate** (V4), and the extension has no network access beyond `localhost`.
- **Same-UID residual.** The attach terminal runs as the `cirak` user and can read what that user can read; this is the ADR-020 trust
  boundary, unchanged, and the code link has always been "a convenience, not a confinement".

## 6. Slices

Each slice: RED first, then GREEN; a fake harness client and a temp tree; no network, no login, no real `~/.claude`; gates as in the
task template.

### S1: OpenCode attach

- The deep link gains `harness` and `session` (section 3); `CodeLink.Build` and `ParseCodeLink` unchanged in shape (the folder is still
  the admitted root; the two new parameters are validated in the extension).
- The extension's attach template for OpenCode, pinned by a RED test: the wrong `--session` spelling, a dropped `--server`, or an
  injected flag is refused.
- RED tests: a forged id (wrong shape) is refused; an id not in the console list is refused; a folder not byte-equal to an admitted root
  is refused; the happy path builds the exact argv; no secret is ever in the link.

Mutants: the id shape check dropped; the console-list check dropped; the closed template widened to accept a free command; a URL
parameter reaching argv.

### S2: Claude attach

- The same link for `claudecode:` sessions; the attach template is `claude --resume <id>` with `cwd` = the folder and `CLAUDE_CONFIG_DIR`
  only when the worker profile (ADR-035 Q7 (a)) is configured.
- RED tests: the `cwd` is the session directory (never the URL text); `CLAUDE_CONFIG_DIR` is set only for a worker session; a wrong-harness
  parameter is refused.

Mutants: `cwd` taken from the URL; `CLAUDE_CONFIG_DIR` set from the URL; a `claudecode:` id routed to the OpenCode template.

### S3: busy / watch-only + take over

- The single-writer check (section 4): idle → attach; busy/unknown → watch-only + banner; take-over → interrupt/release then attach.
- RED tests: a busy session never opens the native client; an `unknown` session offers only release (no interrupt); take-over opens the
  terminal only after the run reads idle.

Mutants: the busy check dropped; take-over opens the terminal before the interrupt; an unknown session offered `interrupt`.

## 7. What this does not do

- No new write path: the extension only reads the console and runs the attach command; interrupt/release stay behind the existing tools.
- No change to the worker profile, the sandbox or the single-writer scan of ADR-035 (those stay the machine-side controls; this is the
  human-side convenience).
- No new route in the Bridge: the extension reuses `GET /api/state` (and the existing session detail) to validate the id and folder.

## 8. Maintainer questions (with recommendations)

1. **Q1, mechanism.** A first-party "Cirak attach" extension installed from a pinned `.vsix` (recommended), or a per-repo
   `tasks.json` (rejected in section 3: trust + writes into repos)?
2. **Q2, watch-only.** For a busy OpenCode session, is a read-only view acceptable (the console detail, no native client), or should S3
   wait until OpenCode documents a read-only attach? Recommendation: console detail only; attach only when idle.
3. **Q3, take over.** "Take over" interrupts Cirak's run through the existing `interrupt_execution` (running) or operator
   `release_guard` (unknown). Recommendation: yes, both, and never an automatic take-over.
4. **Q4, the OpenCode flag.** S1 pins the exact `opencode mini --session` (or equivalent) spelling from the pinned 1.19.x `--help`.
   Recommendation: pin the documented `mini` client; if 1.19.x has no per-session open flag, fall back to `opencode mini` in the
   session directory and report the gap as a follow-up.
5. **Q5, scope.** Build S1 (OpenCode) first and gate S2 (Claude) on ADR-035's worker profile shipping (Q7 (a)), so the
   `CLAUDE_CONFIG_DIR` value is settled before the Claude attach is written. Recommendation: yes.

## 9. Consequences and limitations of this record

- The OpenCode per-session flag is **UNVERIFIED** (O3) and is settled by S1 against the pinned version's `--help`.
- Nothing here changes the archive/delete single-writer rules, ADR-010 or ADR-035; the attach is a read of the console plus a native
  client open, and its only mutation path is the existing interrupt/release.
- The same-UID residual of section 5 is the pre-existing ADR-020 trust boundary, not a new one.
- The extension is a new first-party artifact with its own release/pinning story (a pinned `.vsix`); that packaging is out of scope
  here and is named in section 3.
