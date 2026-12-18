# ADR-037: Console → VS Code attach to the session's harness

Date: 2026-12-09. Status: **ACCEPTED (D66, 2026-12-10)**. This is a design document only. It writes no code and changes no default, and nothing in it is
enabled until its slices are merged; the maintainer answered section 8 in D66 (2026-12-10, issue #117, comment 7580092611). It was written for maintainer decision **D63**
(2026-12-09, issue #117): the console's "Open in VS Code" link should open VS Code **already attached** to that session's harness in a
terminal, without the maintainer typing the attach command by hand. It extends ADR-031 section 5 (the code-server deep link) and ties
into ADR-035 section 4 (the single writer) and Q4 (a holder appearing mid-run interrupts Cirak's run).

It changes no D-item. D63 is an extension of D17 Q1/Q2's code-server link, not a reversal of anything.

**Evidence base.** Facts about Cirak cite `main` at `1f6bb0a`. Facts about the harnesses and code-server are static reading of public
sources on 2026-12-09; nothing was run against a live Bridge, OpenCode, Claude Code or code-server. Section 2 lists each fact with its
source, and anything not settled by a source is marked **UNVERIFIED**. Where a fix would need a new write path or an amendment of
ADR-020/-031/-033, section 8 states it as an open maintainer question with a recommendation, instead of deciding it.

**Decision (D66, 2026-12-10, task #1049).** The maintainer accepted **all seven recommendations** of section 8; the answers are written under each question. What they settle for the slices:
- **S0** builds the first-party extension to a pinned `.vsix` in an opt-in path outside the default Go build, with a recorded content hash and provenance (Q1, Q7).
- **S1 (OpenCode) is built first.** The documented 1.19.x client flag is pinned; where no per-session flag exists the writer attach is withheld (Q4, Q5).
- **S2 (Claude)** waits for the ADR-035 worker profile and the S3 single-writer process scan, which also gates `send_prompt` while a human writer is attached (Q5, Q6).
- **S3** is console-detail-only for a busy OpenCode session and instructions-only take-over, never automatic (Q2, Q3). The OpenCode human-attached residual is documented and no marker is added (Q6).

## 1. Problem

The maintainer uses the console's "Open in VS Code" link to reach a session's folder, then has to type the attach command by hand:
which harness, which session id, in which directory. That is exactly the error-prone, manual step D63 wants gone. The link should carry
the session, and code-server should run the right attach command in a named terminal.

The hard part is not the link; it is that attaching is **another writer** to the same session (ADR-010, ADR-035 section 4). Opening a
terminal attached to a session Cirak is currently driving corrupts the transcript (Claude: E4 "messages from one of them can be
missing"; OpenCode: one server, one session, two clients). So the attach must first check single-writer, fall back to watch-only when
busy, and only hand the operator the existing take-over steps — the extension itself never triggers an interrupt or a guard release.

## 2. Verified facts

### 2.1 OpenCode (1.19.x, the live install)

| # | Fact | Source | Status |
|---|---|---|---|
| O1 | Every local OpenCode client connects to one shared background server, which owns sessions, configuration, permissions and tool execution; `--server <url>` connects a client to a specific server | https://opencode.ai/docs/cli/ ("Background service") | VERIFIED (current docs, version not pinned) |
| O2 | `opencode mini` is a minimal interactive client whose `--help` lists "session, model, agent, prompt, and replay options" | https://opencode.ai/docs/cli/ ("Mini") | VERIFIED (current docs, version not pinned) |
| O3 | The TUI/`mini` client opens a *given* session by a `--session <id>` flag (and `opencode run` is the non-interactive prompt path) | not in the docs page; the exact flag and its semantics on 1.19.x | **UNVERIFIED** (S1 re-checks with `--help` of the pinned version) |

The Bridge runs the OpenCode server at the configured `harness.opencode.url` (default `http://127.0.0.1:4096`), authenticated with the
`harness.opencode.password_file` secret (ADR-017/ADR-021, `internal/config/schema.go`). An attach is therefore "a client of that server
opening the given session": `opencode mini --session <id> --server <harness.opencode.url>` (or the equivalent `--session` spelling S1
pins). The URL is taken from configuration, never a literal, and the password is read from the configured file, never placed in a URL or
a log.

### 2.2 Claude Code (2.1.333 pinned, docs up to 2.1.339)

| # | Fact | Source | Status |
|---|---|---|---|
| C1 | `claude --resume <session-id>` resumes a specific session by ID (searches the current project then every project) | https://code.claude.com/docs/en/cli-reference (`--resume`) | VERIFIED |
| C2 | `claude attach <id>` attaches to a running **background** session in the terminal (background sessions only; this ADR does not use `attach`) | same page (`claude attach`) | VERIFIED |
| C3 | The transcript lives at `~/.claude/projects/<project>/<session-id>.jsonl`; the config dir can be moved with `CLAUDE_CONFIG_DIR` | https://code.claude.com/docs/en/sessions | VERIFIED |

An attach for Claude is `claude --resume <id>` run with `cwd` = the session's directory (its `Root`, under the admitted root) and the
same `CLAUDE_CONFIG_DIR`/settings the worker profile will use (ADR-035 Q7 (a), a per-worker `CLAUDE_CONFIG_DIR`).

### 2.3 code-server (4.146.0)

| # | Fact | Source | Status |
|---|---|---|---|
| V1 | code-server loads VS Code extensions; an extension is installed from a `.vsix` file (`--install-extension <path>`), not only from the marketplace | code-server install docs / `code-server --help` | VERIFIED |
| V2 | An extension can create and run a terminal via the VS Code API (`vscode.window.createTerminal({ shellPath, shellArgs, cwd })`); it can also send text to an existing terminal | VS Code extension API (Terminal) | VERIFIED |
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
- the folder is a directory **under an admitted root** (the extension asks the console's `GET /api/state` for the list of sessions and
  refuses an id or a folder that is not in it — the same source the console uses, so a forged or stale id is refused);
- the harness parameter matches the session's harness;
- the working directory is the session's own directory (its `Root` from the console list, the same byte string the console lists), which
  must lie under the admitted root and is **re-checked after validation** against the console list before the terminal opens.

**Console reachability (fail closed).** The extension reads `GET /api/state` over the console's local transport (the same localhost
socket the console forwards for code-server, ADR-031), with the operator identity the gate already established — no new secret, no
network beyond localhost. If the console cannot be reached or the list cannot be read, the extension **fails closed**: no attach and no
watch-only view is opened, and the banner says why.

**The attach command is built shell-less, never from URL text.** The extension opens the terminal with
`vscode.window.createTerminal({ shellPath, shellArgs, cwd })` — the argv is a closed array, so no shell interprets a path or an id. It
never uses `sendText` for the attach command (which would hand the text to a shell). The templates are:

- OpenCode: `shellPath = opencode binary`, `shellArgs = [mini, --session, <id>, --server, <harness.opencode.url>]`, `cwd = <session
  directory>` (O1, O3; the exact flag S1 pins from `--help`). The `--server` URL is the configured `harness.opencode.url` (default
  `http://127.0.0.1:4096`), never a literal, and the client's password is read from the configured `harness.opencode.password_file`
  and passed through the environment, never in a URL and never logged.
- Claude: `shellPath = claude binary`, `shellArgs = [--resume, <id>]`, `cwd = <session directory>` and `CLAUDE_CONFIG_DIR` = the
  session's config dir when one is configured (C1, C3; ADR-035 Q7).

The extension has no network access beyond `localhost` (the console and the harness), runs in code-server behind the oauth2-proxy +
gate (V4), and is a first-party artifact installed from a pinned `.vsix` (V1).

**Confirmation before a writer.** A bare deep link never opens a writer terminal by itself. By default the extension opens the
**watch-only** view (or the session detail) and shows an explicit in-extension confirmation ("Attach to `<harness>` session `<id>` as a
writer?"). A writer terminal is opened only after that confirmation.

## 4. Single writer (before any attach)

Before the extension opens a writer terminal, it asks the console (a GET, read-only) whether the session is currently active or
uncertain:

1. **Idle** (no Bridge execution `running`/`submitting`/`unknown`, no held guard) → after the confirmation of section 3, open the
   attach terminal.
2. **Busy or unknown** → do not attach. Instead open a **watch-only** view with a visible banner:
   - OpenCode: a read-only view of the session if the harness supports one (else the session detail page).
   - Claude: a tail of the transcript (read-only), the same data the console detail shows.
   - The banner says the session is busy and names the run, and shows the take-over **instructions** (step 3).
3. **Take over (instructions only, never automatic).** The extension never calls an interrupt or a guard release: it shows the
   operator the existing commands to run by hand —
   - a `running` run: the Chat `interrupt_execution` tool;
   - an `unknown` session: the operator's own `cirak admin release-guard … --ticket <ticket>` (ADR-020's mandatory ticket and evidence
     step stay in the operator's hands, never reduced to a button).
   Only after the run reads idle (the extension re-polls the console, GET-only) does the extension offer the writer attach again. This
   is ADR-035 Q4 (a holder appearing mid-run interrupts Cirak's run) applied to a human holder, in the other direction.

The watch-only view is a **separate** mode from attach: it never opens the native client, so it cannot corrupt the transcript. The idle
check is re-run once before the terminal opens; the residual race (a prompt arrives between the check and the attach) is **not** "the
same as archive's" (ADR-022 5.1) — after a writer attaches, both Cirak and the human can keep writing to the same session for as long
as the terminal is open. Section 4a states the Bridge's behaviour for that window.

### 4a. While a writer terminal is attached

A human writer is now attached, and the Bridge has no reservation or lease. What Cirak does next is stated here, per harness:

- **Claude:** S2 is gated on ADR-035 §4 S3's single-writer **process scan** shipping first: before a `send_prompt`, the Bridge scans
  for a human `claude --resume`/`attach` process on the session and refuses with `SESSION_BUSY` while one is found (the same scan that
  is the only control that can see a human holder).
- **OpenCode:** there is no equivalent scan today, so a human writer is an **open residual**: a `send_prompt` while a terminal is
  attached can still produce two clients. A durable fix would be a "human attached" marker on the Bridge (a new write path) or a
  `SESSION_BUSY` guard on the harness — both are **maintainer decisions** and are raised in section 8, Q6, with a recommendation.

In both cases, whether Chat additionally surfaces a warning ("a human writer is attached") is the same maintainer question (Q6); the
ADR does not decide it.

## 5. Security

- **No command injection.** The attach argv is a closed array (`shellPath`, `shellArgs`, `cwd`), built from a template with a
  validated id and folder; `sendText` is never used for the attach command, so a folder name containing `$(…)`, `;`, a backtick or a
  space cannot be interpreted by a shell. The id matches a strict shape, and the folder is re-checked against the console list before
  the terminal opens.
- **No session confusion.** The id is harness-qualified and must match the console's current list; a forged, stale or other-user id is
  refused (section 3).
- **No secrets in the URL or argv.** Only `folder`, `harness` and `session` travel in the URL; the OpenCode password is read from the
  configured `harness.opencode.password_file` and passed through the environment, never in a URL, never in argv and never logged.
- **No path outside admitted roots.** The folder must be under an admitted root; the extension refuses anything else.
- **code-server stays behind the oauth2-proxy + gate** (V4), and the extension has no network access beyond `localhost`.
- **Same-UID residual.** The attach terminal runs as the `cirak` user and can read what that user can read; this is the ADR-020 trust
  boundary, unchanged, and the code link has always been "a convenience, not a confinement".

## 6. Slices

Each slice: RED first, then GREEN; a fake harness client and a temp tree; no network, no login, no real `~/.claude`; gates as in the
task template.

### S0: the extension itself (skeleton, build, provenance)

- A first-party "Cirak attach" extension lives in this repo (a `console/` or `internal/console/extension` tree), builds to a pinned
  `.vsix`, and is installed by code-server from that file (V1), never from the marketplace.
- The `.vsix` is pinned by content hash and its provenance is recorded (who built it, from which commit). The repo's "no Node build
  chain" principle (ADR-023 Consequences) is the conflict here: a VS Code extension is TypeScript/Node. This is raised as a maintainer
  question (Q7, section 8); D66 Q7 answered it: the extension stays out of the default build and is built to the pinned `.vsix` in an opt-in path.
- RED tests: the built `.vsix` is the exact artifact from the pinned commit (hash); `sendText` is not used anywhere in the attach path.

### S1: OpenCode attach

- The deep link gains `harness` and `session` (section 3); `CodeLink.Build` and `ParseCodeLink` unchanged in shape (the folder is still
  the admitted root; the two new parameters are validated in the extension).
- The extension's attach template for OpenCode is `createTerminal({ shellPath, shellArgs: [mini, --session, <id>, --server, <url>],
  cwd })`, pinned by a RED test: the wrong `--session` spelling, a dropped `--server`, an injected flag, or `sendText` usage is refused.
- RED tests: a forged id (wrong shape) is refused; an id not in the console list is refused; a folder not under an admitted root is
  refused; the happy path builds the exact argv; no secret is ever in the link; a folder name with `$(…)`, `;`, a backtick or a space
  does not change argv; the `--server` value is the configured `harness.opencode.url`, never a literal; the password comes from the
  configured password file and never appears in the URL, argv or a log.

Mutants: the id shape check dropped; the console-list check dropped; the closed template widened to accept a free command or `sendText`;
a URL parameter reaching argv; a literal server URL; a secret in the URL.

**As built (task #1083, S1 with the S0 artifact, S3's OpenCode half).**
- **The pinned flag differs from the template above, as O3 allowed.** At OpenCode **v1.19.6** the interactive client that opens a given session on a running server is
  `opencode attach <url> --session <id>` (`--session`/`-s`; `attach.ts` at the tag). `opencode mini` is **not a command** at that tag (`mini` is a `--mini` flag of
  `attach` and of the default command) and `--server` does not exist there; the docs page that names `opencode mini --server` describes a newer layout. S1 therefore pins
  `shellArgs = [attach, <harness.opencode.url>, --session, <ses_id>]` with `cwd` = the listed session directory, and authenticates through the environment
  (`OPENCODE_SERVER_PASSWORD`, and `OPENCODE_SERVER_USERNAME` when configured); `--password` exists but is never used. **UNVERIFIED live:** this was read
  from the v1.19.6 source through a fetch summary, not verbatim and not by running `opencode attach --help`; the first live run on the pinned install must confirm it (a
  wrong spelling fails closed: the client exits). `--mini` is not used.
- **Where it lives.** `extension/cirak-attach` (TypeScript: `src/core.ts` pure rules, `src/extension.ts` the flow over injected dependencies, `src/main.ts` the binding). It is
  outside the default Go build and holds no Go file. `build.mjs` builds the `.vsix` with Node only (no package manager, no network): types are erased with `node:module`
  `stripTypeScriptTypes` (Node 22.13+), the closed set of module forms is rewritten to CommonJS (any other form fails the build), and the archive is written stored, with fixed
  timestamps and sorted entries, so the same sources give the same bytes. `PINNED.json` records the `.vsix` sha256, the Node major and the hash of every source, the manifest and
  `build.mjs`; `node build.mjs` also writes `dist/PROVENANCE.json` (builder, Node version, commit, hashes) beside the artifact. The `.vsix` itself is **not committed**; it is a build output.
- **The link.** `console.CodeLink.BuildSession` returns `https://<code host>/?folder=<root>&harness=opencode&session=opencode%3Ases_<id>`: the admitted folder, the harness
  and the qualified ID, in that order, and nothing else. Only OpenCode sessions qualify (a Claude session keeps the folder-only link until S2). The session page uses it through
  `dashboard.Options.SessionLink`, from the listed row only, and falls back to the folder link when the builder refuses an ID.
- **What the extension does.** It parses the link strictly (each of the three keys once, shapes checked, everything else ignored), reads the console list (`GET /api/state`, a
  loopback URL from the setting `cirakAttach.consoleUrl`), requires the session to be listed with the same harness and its directory to be byte-equal to the link's folder, takes
  the working directory from the list, and decides: idle, unheld and no execution is attachable; anything else is watch-only (the console detail page) with a banner and the
  take-over text (Chat `interrupt_execution` for a running run, the operator's own `cirak admin release-guard ... --ticket` for an unknown session, never offered for the other). An
  attachable session asks for the in-extension confirmation, then repeats the lookup and the directory check once, then opens the terminal through `createTerminal` with the closed
  argv. The extension makes no request but GET `/api/state`, uses no `sendText` and no child process, and has no interrupt or release to call.
- **Not verified, not built.** (1) How code-server hands the link's query to an extension (the extension registers a `UriHandler` and a command that accepts the pasted link;
  the live delivery from `?folder=...&harness=...&session=...` is **UNVERIFIED** and is the first thing a live run must show). (2) How the console gate authenticates the extension's
  loopback request to `/api/state`. (3) The OpenCode human-attached residual of section 4a stays as decided (D66 Q6): no marker, no `SESSION_BUSY` guard. (4) S2 (Claude) is not built.

**As built (task #1185, the link's delivery).** The rc.8 desk run (2026-12-13) opened the console's link, trusted the folder, and saw **no attach terminal**: the extension never activated (it activates on `onUri` and `onCommand` only). Static reading of the sources the host runs, code-server 4.146.0 (`src/node/routes/vscode.ts`, `src/node/routes/index.ts`, `patches/series`, `docs/FAQ.md`) and the VS Code 1.146.0 web workbench it embeds (`src/vs/code/browser/workbench/workbench.ts`, `callback.html`), read through a read-only subagent on 2026-12-13, shows **no documented way to hand a page's query to an extension on page load**:
- **`/callback`** (`vscode-reqid`, `vscode-scheme`, `vscode-authority`, `vscode-path`, `vscode-query`): the callback page writes the URI to local storage, and the workbench fires it only for a request id it is waiting for, that is **only a request id the workbench issued itself** (`create()`, the sign-in flows). A link with any other id is never delivered to a `UriHandler`.
- **`payload`**: the workbench parses it and stores it; code-server's FAQ documents one key, `openFile` (a file to open in the editor, optionally `gotoLineMode`). Nothing in it reaches an extension's `UriHandler`.
- **code-server itself** reads `folder`, `workspace` and `ew` (and stores the whole query for the next load); no code-server patch changes the URL callbacks.
- So the console's `harness` and `session` parameters reach nobody: the link only opens the folder. The link is **unchanged** (folder, harness, session, built by `BuildSession`) and the extension's strict `parseLink` is unchanged, so whichever option below is chosen can use it.

**DESIGN-QUESTION 1 (task #1185, owner: the maintainer): how the link reaches the extension.** (a) **`payload` `openFile` with a URI of the extension's own scheme** (`cirak-attach:/?folder=…&harness=…&session=…`): the extension registers a file system or content provider for that scheme and activates on it, so the query arrives as the URI's query; each piece is documented, the composition is not, and it must be shown live first. (b) **A one-shot pending-attach file written by the console**: the link goes to a console route that writes `<state>/<random>.attach` (the same three values, short-lived) and redirects to the folder link; the extension activates on the folder and consumes the file. The console is read-only today, so this is a new write path of the gate. (c) **The folder only**: the extension activates on start-up in a lifecycle root, reads the console list (GET) and offers the sessions rooted at that folder; the session the operator clicked is lost when a folder has several. (d) **The command only**: keep "Cirak: Attach to a session from its link" (already registered) and make the console offer the link as text to paste; nothing is automatic. Until one is chosen, (d) is the only working path, and it still needs DESIGN-QUESTION 2.

**DESIGN-QUESTION 2 (task #1185, owner: the maintainer): a loopback `cirakAttach.consoleUrl`.** The extension reads `GET /api/state` from a loopback URL only (it has no credential for the console gate, S1 open point (2)). The dashboard serves that route on **either** `dashboard.socket` (a Unix socket) **or** `dashboard.addr` (a loopback address), **never both** (`internal/dashboard/config.go`), and the console gate forwards to the socket. On the rc.8 host the dashboard is a socket and the gate listens on a private TLS address, so **there is no loopback URL to set**. Options: (a) let the extension read the dashboard's Unix socket (a new `cirakAttach.consoleSocket`, an absolute path, the code-server user being the socket's user); (b) let the dashboard serve a loopback address beside its socket; (c) let the extension authenticate to the gate (the gate's secret in code-server's settings, a new secret on the editor's side). Each changes a boundary; none is built here.

**DESIGN-QUESTION 3 (task #1194, from review #1189 F1, owner: the maintainer): one more option for DESIGN-QUESTION 1, which is unchanged.** The VS Code 1.146.0 sources show a second producer of URL callbacks besides `/callback`: `BrowserURLOpener` accepts a link **clicked inside the web workbench** (terminal output, a markdown preview, a notification) whose scheme is the product's `urlProtocol` and calls `urlService.open(resource, { trusted: true })`; every registered handler is tried, so a click on such a link addressed to the extension would reach its `UriHandler` with the query. It is not delivery on page load, so the finding above stands, but it lies between (c) and (d): the console or `cirak` prints the link in the editor and the operator clicks it. **UNVERIFIED** live: which `urlProtocol` code-server serves and how the extension host keys a handler (the file that does that was not read).

**DESIGN-QUESTION 4 (task #1194, from review #1189 F2 and F4, owner: the maintainer): two things `--print-settings` prints or refuses that the extension's own rule would not.** (i) `opencodeUrl` can carry a port the extension's `new URL()` rejects (`http://127.0.0.1:99999` is printed, exit 0), and `http://LOCALHOST:4096` is refused where the extension would accept it (fail closed, harmless); refusing a port outside 1 to 65535 would change what is printed. (ii) When `$CREDENTIALS_DIRECTORY` is set and the credential resolves, the printed `opencodePasswordFile` is the credential file's path inside that unit: not a secret, but a path that exists only there; refusing it with a note, as the unresolved case does, would change what is printed. Neither is changed here.

**Built (task #1185):** `cirak console install-extension --print-settings` (with an optional `--config path`) prints the extension's settings.json keys from the effective configuration as one JSON object: `consoleUrl` from `dashboard.addr` (never from a socket or a non-loopback address), `opencodeBinary` from `PATH`, `opencodeUrl` (the plain loopback origin of `harness.opencode.url`, never one with userinfo), `opencodeUsername` (only when not `opencode`), `opencodePasswordFile` (the file's path, **never a secret**: an inline password or an unresolved systemd credential is a note), `claudeBinary` from `harness.claude.command`. What it cannot print is a note on stderr naming the key and the reason, never a value or a path, and the exit is 1 when a key an OpenCode attach needs is missing (on the rc.8 host: `consoleUrl`, DESIGN-QUESTION 2). It runs no command and writes nothing. **UNVERIFIED** live: every option of DESIGN-QUESTION 1 and 2 and the printed settings on the host (the desk re-checks after merge).

**Decided (D72, 2026-12-16, items 1 and 2).** DESIGN-QUESTION 1: option **(c)**, the folder: when a trusted folder opens, the extension lists that folder's sessions (a console read, GET only) and offers "Attach" directly when exactly one is idle; the paste-link command of option (d) stays. No new console write route and no `payload` composition. DESIGN-QUESTION 2: option **(a)**, the extension reads the dashboard's Unix socket (`dashboard.socket`, code-server running as the Bridge's user); no new TCP listener. DESIGN-QUESTIONs 3 and 4 are not part of D72 items 1 and 2 and are unchanged.

**As built (task #1201, D72 items 1 and 2: the folder session picker and the dashboard socket).**
- **Activation.** The manifest adds `onStartupFinished` to `onUri` and `onCommand:cirakAttach.attach` (`extension/cirak-attach/package.json:11`) and keeps `capabilities.untrustedWorkspaces.supported = false` (`:14`). VS Code's activation-events page: `onStartupFinished` "is emitted and interested extensions will be activated some time after VS Code starts up"; `workspaceContains` needs a glob of a file the folder contains, which no lifecycle root has in common, so it is not used. The workspace-trust guide: with `supported: false` the extension "will remain disabled until Workspace Trust is granted" and "will not be activated until trust is given" (https://code.visualstudio.com/api/references/activation-events and https://code.visualstudio.com/api/extension-guides/workspace-trust, read through a read-only fetch on 2026-12-16; the pages state no minimum version). As a second guard `activate` reads the folders only when `workspace.isTrusted` is true, and otherwise waits for `onDidGrantWorkspaceTrust` (`extension/cirak-attach/src/extension.ts:392`). The real entry point does not return the folder check to VS Code, so a notification that waits for an answer never holds the activation or the command.
- **The console endpoint: exactly one of two settings** (`consoleEndpoint`, `extension/cirak-attach/src/core.ts:372`). `cirakAttach.consoleUrl` stays for a loopback `dashboard.addr`; the new `cirakAttach.consoleSocket` names `dashboard.socket`. Both set, or a non-loopback URL, or a socket path that is not absolute and clean, is refused. Before **every** connection the socket and its directory are checked with `lstat`, the rule the Bridge applies to its own socket (`internal/dashboard/listen_linux.go`): the directory is this user's and exactly `0700`, the socket is a socket of this user and exactly `0600` (`srw-------`), and a link at either place is refused (`checkConsoleSocket`, `core.ts:401`; `checkSocket`, `extension/cirak-attach/src/transport.ts:49`).
- **The reads.** GET only, two paths only: `/api/state` and `/api/state/session/claudecode/<uuid>` for the single-writer scan word (`transport.ts:37`). An answer larger than 4 MiB, slower than 5 s or with a status other than 200 fails (`transport.ts:9-10`, `:67`, `:118`); the URL read follows no redirect. A refusal the extension made itself is shown by its rule; any other transport error is shown as "the console cannot be reached" and never echoed.
- **The folder check** (`handleFolders`, `extension.ts:262`). One read of the list, parsed strictly (`sessionsInFolder`, `core.ts:426`): an answer that is not `{"kind":"list","sessions":[…]}` is refused; a row is a candidate only when its **own** fields name `opencode` or `claudecode`, an id of that harness's shape, and a directory (`root`, the session's live directory in the list) byte-equal to an open `file` folder, and it is not archived; a missing guard reads as held and a missing state as unknown (watch-only). The plan (`planFolder`, `core.ts:478`): **exactly one attachable** session is offered in a notification with the button `Attach to <harness>:<id>`; **several attachable** ones are offered in a quick pick (busy ones are left out of it); **busy only**: one is watch-only as in S3 (the banner and "Tell me when it is idle"), several are a quick pick that leads to that banner; **none**: nothing is shown. A Claude session counts as attachable only when its scan word is `none`, read over the same endpoint. Whatever is chosen runs the same flow as a pasted link (`attachFlow`, `extension.ts:152`): the in-extension **writer confirmation**, a **re-read** of the list and the directory check, then the closed argv. The folder offer is therefore two clicks (the notification, then the modal confirmation): the confirmation is the guard of S1 and is not skipped. With no console configured the folder check is silent; a misconfiguration or an unreadable console is one error.
- **No console page over the socket.** The extension knows no address of the console when it reads the socket, so a watch-only banner offers only "Tell me when it is idle" and says to open the session at the console's own address (`labels`, `extension.ts:87`). With a loopback `consoleUrl` the detail page is offered as before.
- **`--print-settings`** prints `cirakAttach.consoleSocket` from `dashboard.socket` (an absolute clean path only; otherwise a note naming the key, never the path) and `cirakAttach.consoleUrl` from `dashboard.addr`, never both (`cmd/cirak/console_settings.go:81`); no console configured is a note naming both keys and exit 1. The console's "Open in VS Code" link is unchanged (folder, harness, session): code-server ignores the last two, and the paste-link command still reads them.
- **The pin changed** (`extension/cirak-attach/PINNED.json`, `internal/console/extension_pin.go`); the new file `src/transport.ts` is part of the `.vsix` and of the pin.
- **Limitations.** (1) Option (c)'s known cost: with several sessions in one folder the session the operator clicked in the console is not known; the quick pick lists them. (2) A truncated console list may not show a session of the folder: it is then not offered. (3) The socket check is by path, then the connection: a swap by the same user or root between the two is the ADR-020 same-UID residual; Node exposes no peer credential of a Unix socket, so the extension cannot check the server's uid after connecting. (4) Multi-root workspaces: every open `file` folder is matched, and the candidates of all of them form one plan. **UNVERIFIED** live: the activation in code-server 4.146.0 after trust, the notification and the quick pick, and the socket read on the host (the desk re-checks in Chrome after the maintainer installs the new pin).

### S2: Claude attach

- The same link for `claudecode:` sessions; the attach template is `claude --resume <id>` with `cwd` = the session directory and
  `CLAUDE_CONFIG_DIR` only when the worker profile (ADR-035 Q7 (a)) is configured. Gated on ADR-035 §4 S3's single-writer process scan
  (section 4a).
- RED tests: the `cwd` is the session directory (never the URL text); `CLAUDE_CONFIG_DIR` is set only for a worker session; a wrong-harness
  parameter is refused; a folder name with shell metacharacters does not change argv.

Mutants: `cwd` taken from the URL; `CLAUDE_CONFIG_DIR` set from the URL; a `claudecode:` id routed to the OpenCode template; `sendText`
used for the Claude command.

**As built (task #1121, S2).**
- **The link.** `console.CodeLink.BuildSession` also builds `https://<code host>/?folder=<root>&harness=claudecode&session=claudecode%3A<uuid>` for the harness `claudecode` and the canonical
  `claudecode:<lower-case uuid>` (`claudecode.ParseSessionID`, nothing else: no upper case, space, newline or suffix); an OpenCode id with the Claude harness, or the reverse, never builds. The session
  page uses it for a Claude session through the same `dashboard.Options.SessionLink`, from the listed row only, and falls back to the folder link when the builder refuses.
- **The single-writer word (section 4a).** The Bridge exposes its ADR-035 section 4 S3 process scan, read-only, as one closed word on the **session detail JSON** of a Claude session
  (`GET /api/state/session/claudecode/<uuid>`, a route the gate already allows): `human_holder` is `none` (the scan completed and found no interactive `claude` of the service user in the
  session directory, below it or in a directory around it), `found`, or `unknown` (no worker profile, no scan, no process list, over the scan's bound, a cancelled request). It is the optional
  `dashboard.ClaudeHolderSource` capability (not a `Source` method: the method-set proof is unchanged), implemented by the Claude harness through `Executor.HolderState`, and kept for 3 s per session so the
  detail poll does not repeat a process scan. It is absent for an OpenCode session and for a Bridge without the capability, and the list never carries it. It starts nothing, takes no guard and reads no environ.
  **D74 (task #1218):** in `single_user` mode the Bridge also scans by session id (ADR-035 S3a), so a host without the worker profile answers `none` or `found` too; the two-user mode still answers
  `unknown`. `found` comes with `human_holder_pids` (at most 8, sorted), and every answer with `human_holder_label`, the text the console detail page shows in its header (`#h-holder`, refreshed by the
  detail poll): `single writer: no other claude holds it`, `single writer: held by another claude, pid <n> (watch-only)`, or `single writer: unknown (scan did not finish)`.
- **What the extension does for Claude.** The same flow as for OpenCode (the strict link, the console list, the directory from the list, the confirmation, the re-check), plus: for a session that reads idle, unheld and
  with no execution it reads the detail word, and attaches only on `none`. `found` is watch-only with the instruction to close the other claude by hand; `unknown`, an absent or odd word, another session's detail or an
  unreadable console is watch-only too (**fail closed: a Bridge whose scan cannot answer gives no writer attach to a Claude session**; since D74 that is the two-user mode or a scan that did not finish).
  D74: the `found` banner names the holder's pid; the folder picker describes an unknown scan as `unknown (scan did not finish)` and a holder as `held by another claude (pid <n>) (watch-only)`, never
  `busy (watch-only): idle`. A busy session is watch-only whatever the scan says and the scan is not asked.
  Both checks are repeated once before the terminal opens. The terminal is `createTerminal({ shellPath: <cirakAttach.claudeBinary>, shellArgs: ['--resume', <uuid>], cwd: <the listed directory>, env })`;
  `env` holds `CLAUDE_CONFIG_DIR` only when `cirakAttach.claudeConfigDir` is set (never from the link or the list) and is empty otherwise. The watch-only view is the console detail page of the session
  (`/session/claudecode/<uuid>`, the transcript the console already shows). The manifest still declares untrusted workspaces unsupported and virtual workspaces unsupported.
- **Not verified, not built.** (1) Everything live: that `claude --resume <uuid>` from the listed directory with `CLAUDE_CONFIG_DIR` resumes the session in code-server's terminal, and how code-server hands the link's query to the extension (as for S1). (2) The scan sees
  processes of the service user only and reads exe, cwd and, for the Node launcher, cmdline: a `claude` of another user, in another PID namespace, or started after the check is not seen; the repeat before the terminal opens narrows the window and does not close it (the residual of section 4). (3) **Which worker's `CLAUDE_CONFIG_DIR`**: the extension has one setting, so a host with several workers needs the right directory for the session's worker, which the extension cannot derive (DESIGN-QUESTION in the PR). (4) Without the worker profile there is no scan and therefore no writer attach to a Claude session (Q5: S2 follows the profile and the scan).

### S3: busy / watch-only + take-over instructions

- The single-writer check (section 4): idle + confirmation → attach; busy/unknown → watch-only + banner; take-over shows the operator
  the commands (Chat `interrupt_execution` for a running run, `cirak admin release-guard … --ticket` for `unknown`) and never calls
  them itself.
- RED tests: a busy session never opens the native client; an `unknown` session offers only the release-guard instruction (no
  interrupt); the extension never issues an interrupt or a release (a fake harness/client records no such call); take-over offers the
  writer attach only after the run reads idle; a bare link never opens a writer without the confirmation.

Mutants: the busy check dropped; the extension calling interrupt/release; the confirmation dropped (writer opens from a bare link); an
unknown session offered `interrupt`.

**As built (task #1131, S3; most of its RED tests were already met by S1 and S2).**
- **Already there, kept and re-pinned.** A busy session (an execution running or submitting, a held guard, a pending permission, an unknown outcome) never opens the native client: the extension shows the banner and the take-over text, and offers the console detail page (a read-only view, no native client). The text is the operator's, never an action:
  `interrupt_execution` from Chat for a running run; `reply_permission` or `interrupt_execution` for a pending permission; **only** `cirak admin release-guard <session> --ticket <ticket>` for an unknown session (no interrupt is offered for it). For a Claude session the single-writer scan of S2 is part of the same check (a holder or an unknown scan is busy). No dependency of the extension can interrupt, release or answer anything (a test pins the set of its dependencies and that every request is a GET).
- **Added by S3: waiting, and the writer offered again only after idle.** The banner of a busy session offers two choices, "Open the session detail" and "Tell me when it is idle". The second polls the console, **GET only**, once every 5 s and at most 60 times (5 minutes), with the same decision as the first look (for a Claude session the list and, when it reads idle, the scan word).
  It stops, with nothing opened, when the console cannot be read, when the bound is reached (a holder that never goes away is a reason to keep waiting, never to attach; since D71 an unknown state or an unknown scan ends the wait) or when the directory in the list changes. **Only when the decision becomes "attach" does it offer the writer**, through the same in-extension confirmation and the same re-check
  (the whole decision and the directory, once more) as an idle session: a bare link, or a poll that saw idle, never opens a writer by itself.
- **D71 (task #1154): only what can resolve is offered, with progress and a Cancel.** (DQ-B) A decision carries whether waiting can make the session attachable. Two never can: a state the extension reads as `unknown` (only the operator's `release-guard` changes it) and an `unknown` single-writer scan (the scan is off or unavailable). For them the banner offers **only "Open the session detail"**, and a wait that reaches one of them ends there with nothing opened. A running run, a pending permission, a waiting question, an idle session still held by a guard or execution, and another claude holding the session can all end, so they still offer the wait.
  (DQ-C) The wait runs under a **cancellable progress indicator** (a code-server notification): one message per check, "check i of 60: about N minutes left; Cancel stops the wait and opens nothing". **Cancel** is seen before and after each pause, so no request is made once it is pressed (at most one 5 s pause passes); a cancelled wait opens nothing, asks nothing and shows no error. The extension pin changed with it (`PINNED.json`, `AttachExtensionSHA256`).
- **`waiting_for_input` (D70 / #1125).** A Claude session whose transcript ends with an unanswered `AskUserQuestion` reads `waiting_for_input`. The ADR's busy definition (a Bridge execution, a held guard, an unknown outcome, a holder) **does not cover it** (nothing of Cirak's holds the session; the claude that asked it does), so this is a DESIGN-QUESTION; the extension treats it as busy, the conservative reading: a watch-only banner that says a question is waiting, that the console detail shows it,
  and that it is answered in the terminal where that claude runs (or that claude closed), never by the extension or by Cirak. It offers neither `release-guard` nor `interrupt_execution` for it.
- **Not verified, not built.** (1) Everything live: how code-server shows the banner (a notification that can be dismissed without ending the wait), and that the modal confirmation appears when the wait ends while the operator is looking elsewhere. (2) Since D71 the wait has a Cancel (closing the window also ends it); it ends by itself after 5 minutes. How code-server draws the cancellable progress notification is UNVERIFIED. (3) The OpenCode human-attached residual of section 4a is unchanged (D66 Q6).

## 7. What this does not do

- No new write path: the extension only reads the console and runs the attach command; interrupt and release stay behind the existing
  tools and are run by the operator, never by the extension.
- No change to the worker profile, the sandbox or the single-writer scan of ADR-035 (those stay the machine-side controls; this is the
  human-side convenience).
- No new route in the Bridge: the extension reuses `GET /api/state` (and the existing session detail) to validate the id and folder.

## 8. Maintainer questions (with recommendations)

1. **Q1, mechanism.** A first-party "Cirak attach" extension installed from a pinned `.vsix` (recommended), or a per-repo
   `tasks.json` (rejected in section 3: trust + writes into repos)?
   **Decided (D66 Q1, 2026-12-10): the first-party "Cirak attach" extension from a pinned `.vsix`.**

2. **Q2, watch-only.** For a busy OpenCode session, is a read-only view acceptable (the console detail, no native client), or should S3
   wait until OpenCode documents a read-only attach? Recommendation: console detail only; attach only when idle.
   **Decided (D66 Q2, 2026-12-10): console detail only for a busy OpenCode session; attach when idle.**

3. **Q3, take over.** "Take over" shows the operator the existing commands — Chat `interrupt_execution` for a `running` run, the
   operator's own `cirak admin release-guard … --ticket` for an `unknown` — and never calls them itself. Recommendation: instructions
   only, never automatic, so ADR-020's mandatory ticket/evidence step and the console's GET-only route (ADR-031) stay intact.
   **Decided (D66 Q3, 2026-12-10): take-over is instructions only, never automatic.**

4. **Q4, the OpenCode flag.** S1 pins the exact `opencode mini --session` (or equivalent) spelling from the pinned 1.19.x `--help`.
   Recommendation: pin the documented `mini` client. If 1.19.x has no per-session open flag, the fallback (`opencode mini` in the
   session directory) does **not** open the given session and therefore does **not** meet D63; in that case S1 ships the link and the
   watch-only view and reports the gap as a follow-up, and the writer attach is withheld.
   **Decided (D66 Q4, 2026-12-10): pin the documented OpenCode 1.19.x client flag; without a per-session flag the writer attach is withheld.**

5. **Q5, scope.** Build S1 (OpenCode) first and gate S2 (Claude) on ADR-035's worker profile shipping (Q7 (a)) and on the §4 S3
   single-writer process scan, so `CLAUDE_CONFIG_DIR` and the scan are settled before the Claude attach is written. Recommendation: yes.
   **Decided (D66 Q5, 2026-12-10): S1 OpenCode first; S2 Claude after the ADR-035 profile and the S3 scan.**

6. **Q6, a human writer is attached (section 4a).** While a writer terminal is open, how does the Bridge stop a `send_prompt` from
   making a second writer?
   - Claude: gate `send_prompt` on the ADR-035 §4 S3 process scan (recommended — no new write path, refuses with `SESSION_BUSY`).
   - OpenCode: no scan exists; a durable fix is a "human attached" marker or a `SESSION_BUSY` guard — a new write path, so a maintainer
     decision. Recommendation: ship the OpenCode attach with the residual documented, and add the marker only if the maintainer wants
     it. Whether Chat additionally shows a warning is the same decision.
   **Decided (D66 Q6, 2026-12-10): Claude is gated on the ADR-035 §4 S3 process scan; the OpenCode residual is documented and no marker or `SESSION_BUSY` guard is added** (a marker stays a later maintainer decision).

7. **Q7, the extension artifact (S0).** A VS Code extension is TypeScript/Node, which conflicts with the repo's "no Node build chain"
   principle (ADR-023 Consequences). Recommendation: keep the extension out of the default Go build, build it to a pinned `.vsix` with a
   recorded content hash and provenance in a separate, opt-in path, and state the pinning in S0. If the maintainer prefers no Node in
   the repo, S0 becomes a follow-up and this ADR keeps the link + watch-only view, with the writer attach gated on the artifact decision.
   **Decided (D66 Q7, 2026-12-10): the TypeScript extension stays outside the default Go build**, built to a pinned `.vsix` with a recorded content hash and provenance in an opt-in path (S0 states the pinning).

## 9. Consequences and limitations of this record

- The OpenCode per-session flag is **UNVERIFIED** (O3) and is settled by S1 against the pinned version's `--help`; O1/O2 are verified
  against the *current* docs, not the pinned 1.19.x, and S1 re-checks them.
- Nothing here changes the archive/delete single-writer rules, ADR-010 or ADR-035; the attach is a read of the console plus a native
  client open, and its only mutation path is the operator's own interrupt/release, never the extension's.
- The same-UID residual of section 5 is the pre-existing ADR-020 trust boundary, not a new one.
- The extension is a new first-party artifact with its own release/pinning story (a pinned `.vsix`); its build and provenance are S0 and
  are subject to the "no Node build chain" question (Q7).
