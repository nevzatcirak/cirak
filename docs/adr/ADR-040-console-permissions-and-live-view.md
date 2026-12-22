# ADR-040: Console permission approval and a live view of running harnesses

Date: 2026-12-17. Status: **PROPOSED** (D76, issue #117, task #1224). This record writes no code, changes no default and changes no D-item. It is a proposal for
maintainer decision; nothing in it is enabled until the maintainer answers section 9 and the slices of section 8 are merged. Revised 2026-12-17 (task #1247) to fold review #1232 (F1 to F6); it stays PROPOSED.

**D76 (maintainer, 2026-12-17):** (1) approve a pending harness permission from the console UI; (2) a terminal-like view in the console to watch running harnesses
directly.

**Relation to earlier decisions.** Part 1 asks for what **D52 Q4** declined ("no console approve/reject buttons; the console stays GET-only", ADR-024 A2 section 4 and
A2.5 item 4; slice S5 "NOT PLANNED"). This record does **not** reverse D52 Q4: it states what a reversal would cost and needs, and the maintainer decides it in
DESIGN-QUESTION 2 (after DESIGN-QUESTION 1, which decides whether the approve path can exist on this host at all). If accepted, it needs the ADR-031 amendment that ADR-033 S5 already used as a pattern (a named write template on a dedicated socket). It builds on,
and invents no API beyond: ADR-024 (permission relay), ADR-024 A2 (policy, `reply_permission`, `ApprovalsSource`), ADR-031 (console gate, invariants), ADR-033 S5
(the one write socket), ADR-023 and its amendments (dashboard, polling model, D34 script caps), ADR-037 (attach to the harness from code-server), ADR-035 (single writer).

## 0. Summary of the recommendations

| Question | Recommendation |
|---|---|
| Approve from the console | **On the current same-user host (ADR-024 A2.1: OpenCode and Cirak run as the same user, so the write socket is refused) the recommended Part 1 delivers no approve button: the console shows the request and deep-links to the harness; an approve control exists only where the harness runs as another user (DESIGN-QUESTION 1).** Recommendation where it can exist: **(b) narrowed, staged:** a human-only `allow once` / `reject` on a **dedicated write socket** (the ADR-033 S5 pattern), for **OpenCode permission requests only**, **never** `always`, **never** a question (`plan_exit`), only after the human has seen the exact tool, arguments and cwd, with a per-request single-use binding, CSRF checks, audit and an idempotency key. Claude Code gets **(c) deep link only** (no documented headless answer path, ADR-024 A2.2). Option (a) (building the whole ADR-024 A2 S2/S4 policy first) is **not a prerequisite**: that policy governs the *Chat agent*, this path is a *human*. |
| Live view | **(a) a read-only, redacted, bounded live tail of messages and of tool calls with name and status, by polling** over the existing dashboard socket; the **output of a tool call is not auto-polled** unless the maintainer chooses it (DESIGN-QUESTION 5: it is a new exposure, section 4.2). **(b) a PTY mirror: not now** (no PTY exists for a headless run; raw bytes cannot be redacted). **(c) a web terminal: rejected**; `code-server` already is one, behind its own gate, and ADR-037 already opens it attached to a session. |
| Order | S0 evidence, then the **live tail** (read-only, low risk) first, then the approve path (security slices, independent review mandatory). |
| Maintainer | Eight DESIGN-QUESTIONs (section 9), **question 1 first**: it decides whether S3 to S5 are worth building on this host, each with a recommendation. |

## 1. Context (what exists, verified against `main` `0ac1ff0`, 2026-12-17)

1. **Answering a permission today.** `reply_permission` is `reject_only` (`CIRAK_PERMISSION_RELAY`, `cmd/cirak/relay.go`); `policy` is refused at startup ("the policy mode
   (ADR-024 S2/S4) is not started"). ADR-024 A2 (ACCEPTED, D52) designs `allow_once` for the **Chat agent** under a server-enforced policy (class A: reads of one concrete
   in-root path; class B human-required; class C refused) and states the limit that does not move: **Cirak cannot verify that a human decided** (A2.1). Its slices S1 to S4
   are **not started**. The harness's own UI answers everything else.
2. **The console is GET-only except one socket.** ADR-031 invariant 1, as amended by ADR-033 S5: GET/HEAD plus two `POST` templates (`/projects`, `/projects/{name}/onboard`),
   proxied **only** to the dedicated projects socket (`console.projects_socket`, `0700`). The dashboard has no mutating route and `Source` is read-only (ADR-023 T11); optional
   reads go through separate read-only interfaces (`ProjectsSource`, `ClaudeTranscriptSource`, `ClaudeHolderSource`; `internal/dashboard/source.go`, `projects_source.go`).
3. **Live data in the console today is polling, not a stream.** `GET /api/state` and `GET /api/state/session/<harness>/<id>` return a view model cached 1 s, with an `ETag` and
   `If-None-Match` 304 (`internal/dashboard/poll.go`). The page scripts follow D34 (ADR-023 A1.17): each at most 16 KiB, all at most 32 KiB, `script-src 'self'`, and a test
   forbids `innerHTML`, `eval`, `WebSocket`, `EventSource`, `sendBeacon`, `'POST'` and similar (`internal/dashboard/d34_scripts_test.go`). So a stream by SSE or WebSocket, and any
   POST from a page script, are **not allowed today** and would each need an explicit amendment.
4. **What the console shows of a Claude session:** a compact, redacted, capped transcript (`ClaudeTranscriptSource`, read on the HTML detail route only, never on the JSON poll)
   and the human-holder word (`ClaudeHolderSource`). For OpenCode: executions, states, and `waiting_for_permission` as a state.
5. **A terminal already exists:** `code-server` behind the ADR-031 gate (the "Open in VS Code" link). ADR-037 (ACCEPTED, D66) adds a first-party extension that opens a terminal
   **attached** to the session's harness, with a single-writer check first and a **watch-only** fallback when Cirak is driving (ADR-037 section 4, S3).
6. **Same-user fact (ADR-024 A2.1).** OpenCode and Cirak run as the same OS user, the harness agent is the likeliest injection victim (it reads hostile text), and the Chat
   agent can drive it with `send_prompt` and read output back through MCP. Any operator channel reachable by the harness's shell is reachable by an injected agent.

## 2. Facts about the harnesses (what each exposes for answering a permission)

Everything here is **carried from ADR-024 A2.2 and ADR-037 section 2** (official sources, read statically through a subagent on 2026-12-03 and 2026-12-09). **Nothing was
re-read or run for this record**: no network, no live Bridge, no harness. Pins: OpenCode `anomalyco/opencode` tag v1.19.4 (A2.2) with a live 1.19.x install (ADR-037); Claude Code
2.1.333 pinned (ADR-035), documentation up to 2.1.339.

| # | Fact | Status |
|---|---|---|
| P1 | OpenCode: `GET /permission` lists pending requests; `POST /permission/:requestID/reply` takes `reply` in {`once`, `always`, `reject`} and an optional `message`; the group is described "Experimental". An older session-scoped route (`POST /session/:id/permissions/:permissionID`) exists, deprecated. | From A2.2; **route UNVERIFIED** (docs differ between fetches); S0 settles it from the pinned source |
| P2 | OpenCode questions: `GET /question`, `POST /question/:requestID/reply` (`answers`) and `/reject`. The built-in `plan_exit` question, answered "Yes", moves the session from `plan` (edit/bash denied) to `build` (edit/bash allowed) without a further permission request. Other `question.ask` callers: **UNVERIFIED** | From A2.2; S0 enumerates |
| P3 | OpenCode event stream (a server-sent-event endpoint) and the schema of message parts and tool-call states: not read for any earlier record | **UNVERIFIED**; S0 reads them first (needed by the live tail) |
| P4 | Claude Code `claude -p`: in Manual mode a call that needs approval "is denied unless something approves it, such as a PermissionRequest hook or a --permission-prompt-tool"; the `permission_denials` entry shape and the `--permission-prompt-tool` **input** schema are NOT FOUND; `AskUserQuestion` is answerable through the Agent SDK `canUseTool` only | From A2.2 |
| P5 | Claude Code `--output-format stream-json` emits tool-use and result events during a run; whether Cirak's history record keeps them with status and output tails, and in what shape, was not read for this record | **UNVERIFIED**; S0 reads `internal/` history code and a fixture |
| P6 | Attach: OpenCode has one shared background server and a client flag to attach (`--server`); Claude `--resume` attaches a second writer and "messages from one of them can be missing" | From ADR-037 section 2 |

Consequence: **for Claude Code there is no documented, in-contract way to answer a permission headlessly**, and ADR-024 A2 parked the Claude relay on that ground (D52 Q5). This
record keeps it parked: Claude Code permissions are answered in its own UI (reached by the ADR-037 attach), and the console may deep-link there (option (c)).

## 3. Part 1: approve a pending permission from the console

### 3.1 What a one-click approve over the public gate risks

The console is reachable from the internet behind forward-auth and the ADR-031 gate (secret header, one allowlisted identity). A button that answers a harness permission turns the
console into a **remote approval device**, so each of the following is a real risk, with the guard that answers it:

| Risk | How it hurts | Minimum guard |
|---|---|---|
| **CSRF** (a hostile page makes the logged-in browser POST) | silent approve | the ADR-033 S5 check set, unchanged: required exact `Origin`, custom header `X-Cirak-Console-Action: 1` once, `Sec-Fetch-Site: same-origin` when sent, `Content-Type: application/json` exactly, 4 KiB body, strict decode, no query |
| **Clickjacking** (the console framed under a hostile page, the click lands on Approve) | an approval the human did not mean | `Content-Security-Policy: frame-ancestors 'none'` and `X-Frame-Options: DENY` on the approvals page **and** a test that pins them; the approve control is a separate step after the request is shown (see "two-step" below), never a single click on a list row |
| **Replay** (a captured request is resent) | a second approval, or an approval of a later request | per-request, **single-use** approval handle (random, server-side, bound to `execution_id`, `permission_id`, incarnation and a **digest of kind + patterns + cwd + the shown tool and arguments**); consumed on use; plus the idempotency key of ADR-033 S5 |
| **Stale request** (the request changed, expired or was answered elsewhere between display and click) | approving something other than what was shown | the POST carries the digest the human saw; the server re-reads the **live native request** and refuses (`stale`) on any mismatch or if the request is no longer pending; an answered-elsewhere request returns `already_resolved` and writes no native call |
| **Prompt-injected tool arguments** (hostile text inside the command, path or URL the human is asked to approve) | a command that looks harmless in a summary, or text that tries to instruct the human or the page | show the **exact** redacted tool, arguments and cwd as **inert text** (escaped, in a fixed-width block, no markdown, no links, long values wrapped not truncated, a visible byte count; if the arguments exceed the cap the page shows "too large to review" and **offers no approve**); never render tool output as instructions; the page adds no model-written summary |
| **Same-user reach** (ADR-024 A2.1): the write socket is a Unix socket the harness's shell can also dial | a harness session whose shell is allowed (`build`, bash allow) could answer **another** session's pending request, or Chat could ask a shell harness to | the socket is a `0700` socket in a `0700` directory owned by the gate's user, as ADR-033's projects socket is (**no extra credential is introduced**: the protection is the directory mode plus the uid gate; a harness running as another user cannot dial it, ADR-031 section 7); `config check` refuses to enable the write socket while the harness listener owner uid equals the socket owner uid, **fail closed** (undeterminable owner means refused), the same gate A2.3.3 uses for `human_code`. In a same-user deployment the console shows the request and **offers no approve** (deep link only). |
| **Approving something the Chat policy forbids** | the console widens what A2 class C refuses | the console path never answers `always`; it never answers kinds that A2 class C names (deny paths, the credential-like list, `external_directory`, anything the Bridge cannot parse); it never answers a **question**. These stay in the harness UI. |
| **Fatigue / rubber-stamping** | a human approves in bulk | one request per page, no "approve all", no keyboard default on Approve, a rate cap (proposal: 6 approvals per hour per execution) |

**Two-step.** The page shows the request and a "Review" state; the approve control is rendered only after the full request is on screen (a disabled control with a 2 s delay is **not**
used, as a timer is not a safeguard). The decision POST carries the digest; the server decides on the digest, not on the screen.

### 3.2 Options

| Option | What it is | Verdict |
|---|---|---|
| (a) Build ADR-024 A2 S2 to S4 and expose its decision in the console | the full policy, `human_code`, `allow_once` for class A, questions, then a console button | **Not a prerequisite.** A2's classes bound what an *agent* may self-approve; a human in the console is a different authority and needs only the guards above. Building A2 first delays the maintainer's ask by four slices, and A2's `ApprovalsSource` (S2) is only a read model that this record can specify on its own. If the maintainer later turns A2 on, the console and Chat paths share the audit shape and the stale-digest check. |
| **(b) Console approve for a small allow-list of permission kinds, human only** | a dedicated write socket (`console.approvals_socket`, `0700`, second to ADR-033's), the gate proxies **one** `POST` template, OpenCode only, `once` and `reject` only | **Recommended**, staged (section 8). The allow-list starts with **no kind** and grows by a maintainer decision per kind (DESIGN-QUESTION 3); the first proposed entries are `read` of one concrete path and `edit`/`write` inside the session root, because they are what the harness is for and the page can show them exactly. **"Inside the root" is decided on the realpath at decision time** (symlinks resolved, as A2 does for class A), and the `edit`/`write` entry **excludes executable-by-convention paths**: anything under `.git/` (hooks), `.github/`, `.vscode/`, `.claude/` and `.opencode/`, the harness project config (`opencode.json`, `CLAUDE.md`, `AGENTS.md`), build and CI scripts (`Makefile`, `*.sh`, `scripts/`, `package.json`), because an in-root edit of a file the harness later runs is code execution with one click. The list is a proposal for DESIGN-QUESTION 3. `bash`, network, delete, `external_directory` and wildcards are **not** in the first list; for them the page shows the exact request and deep-links to the harness UI (ADR-037 attach). |
| (c) Keep approvals in the harness UI; the console only deep-links | read-only list of pending requests with the exact request and the ADR-037 attach link | **Kept as the fallback and as S1** (the read page); it is also the permanent answer for Claude Code and for same-user deployments. |

Why not widen an existing socket: ADR-033's reasoning applies as written. The dashboard stays read-only (T11); the admin socket carries `release-guard`; the projects socket exposes
only the projects service. Approvals get **their own** `0700` socket exposing only `Decide(ctx, handle, digest, decision)`; a test pins the method set. There is **one** read path for pending requests: the dashboard's read-only `ApprovalsSource` (S2); the socket service re-reads the live native request itself when it decides. The handle is minted without a write on read (proposal: an HMAC of `execution_id`, `permission_id`, incarnation and digest under a per-process random key; single use is a consumed-set held by the deciding service).

### 3.3 The write route

One template, `POST /approvals/{id}/decision`, proxied by the gate only to `console.approvals_socket` (a write surface exists only when that key is set). Body (JSON, strict):
`{"decision":"once"|"reject","digest":"<64 hex>","handle":"<random>","idempotency_key":"<8..128>"}`. The server resolves the request by `id` from its own pending list (never from
a path in the request), re-reads the live native request, compares the digest, consumes the handle, and only then makes **one** native call: `reply` with `once` or `reject`
(OpenCode route per P1 as settled by S0). `always` is **unrepresentable** in the type, not refused by a check. A `reject` may carry no message in the first version (a message is
free text that reaches the model; DESIGN-QUESTION 4).

**Amendments (when the write slice merges):** ADR-031 invariant 1 and the gate's rule gain this one template; invariant 6's journal rule gains the template; a test pins that the
**exact** set of `POST` templates is `/projects`, `/projects/{name}/onboard` and `/approvals/{id}/decision` and that the approvals template reaches only the approvals socket
(the pattern of `TestGateExactRoutesArePinned`). ADR-024 A2 section 4 / A2.5 item 4 would be marked "superseded by D76 and ADR-040" **only if** the maintainer accepts
DESIGN-QUESTION 2.

### 3.4 Audit

Every shown request, decision and refusal writes `event=approval_decision` with the operator login (from the identity pair), the route template, `execution_id`, `permission_id`,
the kind, the digest prefix (first 12 hex), `decided_by=console_human` (a new value next to A2's `chat_agent`, `human_code`, `native`), the outcome and a closed error code
(`stale`, `already_resolved`, `handle_used`, `kind_not_allowed`, `too_large`, `same_user`, `rate_limited`, `bad_request`). **`human_verified` is `true` only because the gate's
authenticated identity made the request**; the ADR keeps A2.1's limit for Chat and states that this claim means "the allowlisted operator identity passed forward-auth and the gate", not
more. Never the arguments, the target text, the handle or any secret.

### 3.5 Claude Code

Not built. P4: no documented headless answer path; A2 parked it (D52 Q5). The console shows a Claude session's `waiting` state with the ADR-037 attach link; the permission is
answered in the Claude UI. A future ADR may revisit this when `--permission-prompt-tool`'s input schema or an SDK embedding is documented (DESIGN-QUESTION 8).

## 4. Part 2: a live view of running harnesses

### 4.1 Options

| Option | What it is | Verdict |
|---|---|---|
| **(a) Read-only live tail over the dashboard socket**, names and statuses live, output on expand | the session detail gains a "Live" section: messages, tool calls with the tool name and a status (`pending`, `running`, `completed`, `error`), polled; the **output** of a tool call is fetched only when the operator expands it (the on-demand rule of ADR-023 A2, `dashsource_timeline.go`) | **Recommended.** Reads only; reuses the 1 s model cache, ETag/304 and redaction; no new socket, no write; keeps the rule that tool output is not carried in a poll. |
| (a2) The same, **plus an auto-polled output tail** of each tool call (last 2 KiB) | what an earlier draft of this record proposed | **A maintainer choice (DESIGN-QUESTION 5), not the default.** It relaxes the on-demand rule and is a **new exposure of a known class**: command output is where `env`, `cat .env` and tokens end up, and today the console shows it only after an explicit expand, while `read_session_history` returns it to Chat only under `parts=all` (its default is `text_only`: text, reasoning, tool name and status; `internal/mcp/tools.go:59`). Redaction is the same pass; the exposure is larger. |
| (b) Read-only PTY mirror of the harness process | a pseudo-terminal feed of what the harness prints | **Not now.** OpenCode runs as one shared background server and Cirak's Claude runs are headless `claude -p` (stream-json), so there is **no terminal to mirror**; a PTY exists only for a human-run TUI (this worker's tmux, a code-server terminal). Raw terminal bytes include escape sequences and arbitrary output that **cannot be reliably redacted** (a secret split across redraws), and ADR-031 invariant 4 forbids a secret in pages. Revisit only for an attached terminal, and only watch-only, in a later ADR. |
| (c) Full interactive web terminal | a shell on the host behind the gate | **Rejected.** It is a **remote shell on the internet** behind one gate secret and one identity; one gate bug or stolen session is host compromise as the Cirak user, who owns the Bridge's files. `code-server` already provides terminals, as a separate, intentionally deployed, separately authenticated product; ADR-037 opens it attached to a session. The console adds **no** terminal of its own. |

**Compared with code-server.** code-server gives a real terminal (full interactivity, scrollback, the TUI) with its own session, and is the right tool for *driving* a harness. The live
tail is for *watching without a write path*, from a phone, with redaction and caps, and **without** becoming a second writer (ADR-035 section 4 / ADR-037: an attached TUI is a
writer; the tail never is). The two do not overlap; the tail links to the attach for the "I want to type" case, subject to ADR-037's single-writer check.

### 4.2 Design of the tail (a)

- **Transport: polling with a cursor, not a stream.** `GET /api/state/session/<harness>/<id>/tail?after=<cursor>` (one new GET template) returns the entries after `cursor`, a new
  `cursor`, and `truncated` flags. The page script follows the existing poll pattern (1 to 2 s, 304 when unchanged, back-off when hidden). **No SSE or WebSocket:** D34's script test forbids
  `EventSource` and `WebSocket`, and the dashboard's cached single-flight model is built for polling. Whether SSE would be better is DESIGN-QUESTION 6; the recommendation is no.
- **Bounds:** at most 100 entries per response, each text part capped at 4 KiB, if DESIGN-QUESTION 5 chooses (a2), each tool-output tail capped at 2 KiB (last bytes, cut on a rune boundary), otherwise tool output only through the expand route with the caps of ADR-023 A2, a response of at most 128 KiB
  (the existing `maxBodyBytes` family), first load (no cursor): the newest N entries, where N is the number of entries from the last 30 s, but at least 50 and at most the 100-entry cap; one reader per session per second (single-flight); a global cap on concurrent
  tails (proposal: 8). Numbers are proposals for the maintainer.
- **Redaction:** the same write-time redaction as other fields **plus** the dashboard's page-time `redact.go` pass on every string; **tool arguments are shown as the redacted summary only**
  (the exact arguments belong to the approvals page, which has its own guards); no environment dump, no file contents beyond the output tail. A hostile output cannot inject markup: text
  is set with `textContent`, never `innerHTML` (the D34 scan stays).
- **Source:** a new read-only optional interface `LiveSource` (`Tail(ctx, harness, id, cursor)`), taken by the dashboard **in addition to** `Source` (the ADR-033 `ProjectsSource`
  pattern); the `Source` method-set test is **not** changed and a new test pins `LiveSource`'s method set. The data comes from the history Cirak already keeps or reads for
  `read_session_history`; where a harness does not declare a field the page shows "—", never a guess (the ADR-023 A2 rule). Whether OpenCode's event endpoint is needed or the history
  suffices is settled by S0 (P3, P5); **no endpoint is invented here**.
- **Exposure, stated plainly.** With (a) the tail carries message text and tool names and statuses, which `read_session_history` returns to Chat by default (`parts=text_only`) and the
  console transcript already shows; it adds a browser surface for them, not a new data class. With (a2) it also **auto-polls tool output** every 1 to 2 s without being asked: a new
  exposure of a known class (secrets in command output), larger than the transcript's, and a relaxation of the rule that the console shows tool output only on demand. The redaction pass
  does not change that; it is why (a2) is a maintainer decision. Either way the tail is subject to the console gate and the ACL scope of the session.
- **JSON twin and no-store:** `Cache-Control: no-store` on the tail (it is live output), excluded from the journal's content (the gate journals route template only), and absent from the overview poll model.
- **Script budget:** a new `dashboard-live.js` inside D34 (at most 16 KiB; the sum cap of 32 KiB is checked by the existing test and may force a decision on the cap, DESIGN-QUESTION 7).
- **Without script** the detail page stays as today (read-only transcript).

### 4.3 Threat model

| Option | Attacker | Outcome |
|---|---|---|
| (a) tail, names and statuses | hostile repository or message text | rendered inert; capped; redacted; same residual as the existing transcript |
| (a2) tail with auto-polled output | a hostile tool output; a secret printed by a tool and not matched by redaction | rendered inert, capped, redacted, but the unmatched secret reaches the operator's browser **without an expand**, every poll, and sits in browser memory and any proxy cache that ignores `no-store`; a larger exposure than the existing transcript, bounded by the 2 KiB cap |
| (a) tail | a stolen console session / gate secret | reads session activity (already true for the detail page today); no write |
| (b) PTY mirror | hostile output with escape sequences, a secret split over redraws | cannot be filtered reliably; terminal-injection class (title/OSC sequences). Refused until an attach-only, escaped-text design exists |
| (c) web terminal | gate bug, stolen identity, CSRF-like cross-site WebSocket hijack | **remote code execution as the Cirak user on the internet**. Refused. |
| approve (b) | CSRF, clickjacking, replay, stale, injected arguments, same-user socket reach | section 3.1 table |

## 5. Alternatives considered (short)

- **Make the Chat agent the approver and let the console only show** (status quo under A2): safe against the console's risks, but D76 asks for a human control that does not go through
  an unverifiable Chat client; A2.1 says the Chat path can never be human-verified.
- **A one-time code typed into Chat** (A2 `human_code`): proves possession of a code from an operator channel, nothing in a same-user deployment (A2.3.3); not what D76 asks.
- **SSE for the live view:** less polling traffic, but a long-lived response per viewer through the gate, `EventSource` forbidden by the D34 scan, no ETag/304, harder to cap. Rejected for v1.
- **Extend the dashboard with a POST:** rejected by ADR-033 section 2 (a) for the same reasons (T11, a write path in the process that renders untrusted text).

## 6. Invariants for every slice (a slice that breaks one is refused)

1. The dashboard gains **no** mutating route; `Source` and its method-set test are unchanged; `LiveSource` and `ApprovalsSource` are separate read-only interfaces with their own method-set tests.
2. The only new write is **one** gate template to **one** dedicated socket, present only when configured; no other `POST` template exists (exact-set test).
3. `always` is unrepresentable on the console path; a question is never answerable from the console.
4. No secret value in a page, JSON twin, journal, audit line or test output (ADR-031 invariant 4); the approval handle is a secret that must reach the browser once: **a clarification of ADR-031 invariant 4, as ADR-024 A2 made for the one-time code**, lets it appear in the approvals page only, with `Cache-Control: no-store`, and never in a JSON twin, a poll model, a URL, the journal, an audit line or a log, each pinned by a test (S3/S4).
5. No path or command is built from a request: the request is resolved from the Bridge's own pending list and the **live native** request (ADR-031 invariant 5).
6. Fail closed: an undeterminable owner uid, a stale digest, an oversized request, a missing header or a same-user deployment means **no approve control and no native call**.
7. No new D-item is decided here; the amendments to ADR-031 and ADR-024 A2 take effect only with the slice that needs them and the maintainer's answer to section 9.

## 7. Tests and mutants (shape; the numbers are fixed in each slice)

RED first on every code slice (shown in the PR), fakes only (fake OpenCode permission server, fake history, temp `HOME`/`XDG_*`), no live harness. Golden pages and geometry
(desktop and 390 px) for the new pages.

## 8. Slices (at most 7; one PR each; security slices need an independent A or B review)

| Slice | Content | Mutants (must be killed) |
|---|---|---|
| **S0** (evidence, docs/tests-only fixtures) | Read from the pinned OpenCode source: the permission route, the request and part schema, the event endpoint, **every** `question.ask` caller; read Cirak's history record for tool-call status and output tails (P1, P2, P3, P5); record each as VERIFIED or UNVERIFIED with the source line. | n/a |
| **S1** (read, low risk) | `LiveSource` + `GET .../tail`: cursor, bounds, redaction, names and statuses only (tool output through the expand route unless DESIGN-QUESTION 5 chooses (a2)), `no-store`, method-set test, route pin, script `dashboard-live.js` within D34, page section, "—" for undeclared fields, goldens | no cap on entries/bytes; output tail not cut on a rune boundary; tool arguments shown beyond the summary; unredacted string; tail served for a session outside the ACL scope; `innerHTML`; a write method on `LiveSource`; stale cursor returns old entries; cache header missing; tool output present in the tail model while (a) is chosen |
| **S2** (read) | `ApprovalsSource`: pending requests with the exact redacted tool, arguments and cwd, the digest and the kind; the **read-only** approvals page with the ADR-037 attach deep link, `frame-ancestors 'none'`, inert rendering, "too large to review"; no approve control | argument text rendered as markup; truncated arguments with an approve offered; a missing frame guard; the request taken from a client value; a write method on `ApprovalsSource`; another ACL's request listed |
| **S3** (security) | `console.approvals_socket` (`0700`), `Decide`, the handle, the digest check against the **live native request**, single use, idempotency, `once`/`reject` only (`always` unrepresentable), audit `approval_decision`, closed error codes, the rate cap, the same-user gate in `config check`; the **ADR-031 invariant 4 clarification** for the handle (page only, `no-store`, never in a twin, poll model, URL, journal, audit or log, one pin each) | `always` reachable; a replayed handle accepted; a stale or different digest accepted; an already-resolved request replied again; a non-allow-listed kind decided; same-user deployment enables the socket; undeterminable owner treated as safe; the digest computed from client values; a native call before all checks; the handle logged; the handle in a JSON twin, poll model, URL or audit line; the approvals page served without `no-store` |
| **S4** (security) | the gate template `POST /approvals/{id}/decision` with the ADR-033 S5 checks, the exact-set route pin, ADR-031 amendment text, `approvals.js` (POST only here, the D34 scan allows `'POST'` for this file only, by name) | a missing `Origin` / custom header / `Sec-Fetch-Site` accepted; a query string accepted; an oversize or unknown-field body accepted; any refusal makes an upstream call (counted); another POST template exists; a GET reaches `Decide` |
| **S5** | the two-step page and the approve control (OpenCode only, allow-listed kinds only); live acceptance on a throw-away session (maintainer-run, R5b style) before S5 is called done | approve rendered before the full request; a default-focused Approve; "approve all"; an approve offered on a kind not allow-listed; `edit` of `.git/hooks/*` or another excluded path approvable; "inside the root" decided on the lexical path (a symlink out of the root accepted) |
| (S6, not planned) | Claude Code approval | n/a (P4; DESIGN-QUESTION 8) |

ADR-023/ADR-031/ADR-024 A2 text is updated by the slice that changes it, not by this record.

## 9. DESIGN-QUESTIONs for the maintainer (each with a recommendation)

1. **Same-user deployment (asked first: it decides whether S3 to S5 are worth building).** The write socket is refused while harness and socket share a uid (fail closed). Is a split-user deployment for the harness acceptable, or is the console to stay read-only on this host? *Recommendation: the read pages (S1, S2) now; the approve path only where the split exists (ADR-031 section 7). On the current same-user host, approve stays off and the page deep-links to the harness UI.*
2. **Reverse D52 Q4?** D76 asks for console approve; D52 Q4 said no console buttons. *Recommendation: yes, narrowed as in 3.2 (b), because D76 is the later decision and the guards of 3.1 exist; the ADR-031 amendment lands with S4.* If no, only S1 and S2 are built.
3. **First allow-list.** Which permission kinds may the console answer? *Recommendation: start with none; S5 enables `read` of one concrete path and `edit`/`write` inside the session root (realpath at decision time, excluding the executable-by-convention paths of 3.2); `bash`, network, delete, `external_directory`, wildcards stay in the harness UI. Does the maintainer want that exclusion list as written?*
4. **A message with `reject`?** *Recommendation: no free text in v1 (it reaches the model); a closed set of reasons later.*
5. **Tool output in the live tail.** Names and statuses live and the output only on expand (the recommended (a)), or also an auto-polled 2 KiB output tail (a2)? (a2) is a new exposure of a known class and relaxes the on-demand rule. *Recommendation: (a); revisit (a2) only if watching without expanding proves necessary, with the maintainer accepting the exposure.*
6. **Polling or SSE for the tail.** *Recommendation: polling with a cursor for v1; revisit SSE only if polling load is shown to matter, with its own D34 amendment.*
7. **Script budget.** The new page scripts may need the D34 sum cap (32 KiB) raised, and `approvals.js` needs `'POST'` permitted for that one file. *Recommendation: allow it by file name in the scan, keep 16 KiB per file, raise the sum cap only if a test shows it is needed.*
8. **Claude Code approval.** *Recommendation: keep parked (D52 Q5); revisit when the `--permission-prompt-tool` input schema or an SDK embedding is documented; until then deep link only.*

## 10. Consequences and limitations of this record

- **Design only.** No code, no test, no live call, no network; the harness facts of section 2 are carried from earlier ADRs and **not re-verified**. UNVERIFIED: the OpenCode permission
  route (P1), the other `question.ask` callers (P2), the event endpoint and part schema (P3), Claude's stream-json shape in Cirak's history (P5). S0 resolves them before any code.
- The "human verified" meaning of a console decision is bounded by the gate (one allowlisted identity behind forward-auth); it is not proof against a compromised browser or identity.
- In the same-user deployment the console **cannot** safely offer approve; the benefit of Part 1 is real only with a split-user harness (DESIGN-QUESTION 1).
- The numbers (4 KiB, 2 KiB, 100 entries, 128 KiB, 8 concurrent tails, 6 approvals per hour) are proposals for the maintainer to adjust.
- The live tail (a) gives no more than `read_session_history` gives Chat by default; it adds a browser surface, not a new data class. **The output tail of (a2) is different**: it adds
  auto-polled tool output, a new exposure of a known class and a relaxation of the on-demand rule, and is therefore asked as DESIGN-QUESTION 5, not assumed.

## 11. As built (task #1311, D85 item 4): approving a worker's extension set from the console

D85 item 4 amends ADR-035 D81 item 1 and uses this ADR's write-route pattern for a **different** write: the approved plugin and MCP names of a Claude worker. It does **not** answer a harness permission and does not change section 3. Built as section 3.3 and invariant 2 describe for one more template: its own `0700` socket (`console.extensions_socket`), one gate template `POST /workers/{name}/extensions/approve`, the S5 check set unchanged, a body of one `digest` that the Bridge re-checks against the files it re-reads (the stale-digest rule of 3.1), an audit line with the operator, the worker and the count, and an exact-set test that now pins **three** templates (`TestOnlyThreePostTemplatesExist`, renamed `TestOnlyFourPostTemplatesExist` when D91 added a fourth, then `TestOnlySixPostTemplatesExist` when ADR-038 A2 HP1 added the two profile templates, then `TestOnlySevenPostTemplatesExist` when ADR-038 A2 HP4 added the OpenCode template, and `TestExactlySixPostPathsReachASocket`, which also puts the profiles socket on). The page and the script are in ADR-023 A1.6 ("One write, one script"); the store and the classification are in ADR-035 "As built (task #1311)". **Same-uid rule (task #1359, F1 of the review of #1349; D87 item 1 (3)).** Built as section 3.1 says, **fail closed**. The harness listener is the OpenCode server at `harness.opencode.url` (default `http://127.0.0.1:4096`), found the way the H1 check finds it (`cmd/cirak/opencodeuser.go`: the kernel's TCP tables, one reader, `openCodeListeners`, shared with the doctor's warning), and its uid is compared with the Bridge's, which is the owner of `console.extensions_socket`. One function, `extensionsOwnerGate`, answers a closed word: `same_user` (a listener on that port runs as the Bridge's uid), `owner_unknown` (a URL that is not loopback or not understood, tables unreadable, nothing listening on the port: who runs the harness cannot be shown) or "" (a listener was seen and none runs as the Bridge's uid). Anything but "" refuses. It is enforced in **four** places, each pinned by a test: `cirak config check` REFUSES the key (`checkExtensionsSocketOwner`); at start `openExtensionsSocket` does not open the socket and logs why (the word and a sentence with the URL redacted, never a secret); **every approval** asks the gate again, so a deployment that became same-user after the start still answers `403` (`reason` is the word) with zero writes and an audit line; and the page shows the request with the reason and **offers no approve control** (`Blocked`; an unknown word is blocked too). A same-user deployment therefore approves with `cirak claude extensions approve` on the host. The digest also binds the effective deny list (`harness.claude.worker_mcp_deny`, lower-cased, sorted, once per entry) and the account opt-in, so a list that changed between the page load and the click is `stale` (F2). The gate and the socket refuse a request body with any backslash, so no JSON escape can spell a duplicate `digest` key (F4). **Concurrency of CLI and console:** the service mutex is per process and `cirak claude extensions approve` is another process; the digest check and `Save` are not one atomic step across them, but both write the same observed-minus-denied set through the atomic store, so the last writer wins with the same content. **Limits:** a split-user deployment is judged by what the kernel's tables show from this host; an OpenCode server in another network namespace or on another host reads as `owner_unknown` and is refused. **Workers are denied the socket (task #1368, P2-1 of the delta re-review #1367).** The same-uid rule asks about the OpenCode listener only; in `harness.claude.mode: single_user` the Claude CLI that runs a worker has the Bridge's own uid, and D81 protects a worker's approved set by denying it `ExtensionsDir`. The extensions socket is a second way to write that set, so `claudeDenyList` (`cmd/cirak/claudesingle.go`) names the **directory** of `console.extensions_socket` whenever the key is set, exactly as it names the admin socket's directory: it is in every worker run's inline deny rules and in the `acl.roots` overlap check, so a root that holds the directory is refused. With the key unset nothing is added. Other Claude modes run the worker under another uid, which a `0700` directory already keeps out. The projects and dashboard sockets are not in this list; that is not changed here (see the report of #1368). Not built from section 3.1: the single-use handle (the digest binds the approval to what was shown and a second use is `stale`) and the rate cap.

## 12. As built (task #1448, D91): adding a worker from the console

D91 (the maintainer's answer to DESIGN-QUESTION 2 of task #1448, option B) lets the console add a Claude worker. It uses this ADR's write-route pattern for a **fourth** write and adds no new trust: the action is **enabled only where the Bridge runs as another uid than the workers** (D91's words, kept literally; #1481, the reviews #1476 and #1477). "The workers" are **both** the OpenCode server (the harness listener of section 3.1, `extensionsOwnerGate`) **and every Claude worker** the add creates, and both must differ from the Bridge's uid: `prodWorkerAddGate` asks the listener first and then `workersUIDGate`, on **every request** (a deployment that became same-user after the start refuses) and again when the socket would open. The Claude workers' uid is `workerUIDsOf`: the only mode with a worker profile is `harness.claude.mode: single_user` (ADR-035 D61), where a worker's Claude CLI is a child of the Bridge and runs under the **Bridge's own uid**, so the answer there is `workers_same_user`; any other mode gives a worker no uid this process can read and the answer is `owner_unknown` (fail closed). So **until a mode exists that gives the workers their own uid (container mode, D89), nothing can satisfy the rule and the action stays off everywhere**, which is what D91 says. In the current `single_user` host deployment (also when OpenCode has its own user) the Bridge opens **no** workers socket, `cirak config check` refuses the key (`checkWorkersSocketOwner`, with the closed words `same_user`, `workers_same_user` and `owner_unknown`), and the page `/workers/add` shows the reason, **no control**, the command `cirak worker add NAME --repo OWNER/REPO`, the GitHub token link built from the documented query parameters only and the Claude login command. It becomes active when Cirak and the workers are different users (container mode, D89).

- **Socket and route.** `console.workers_socket` (`0700` directory, `0600` socket, `admin.Listen`, never the admin, dashboard, projects or extensions path, a start refusal otherwise), one template `POST /workers/add`, an operator header the gate sets, a body the Bridge decodes with the **same** function the gate uses (`console.DecodeWorkerAdd`), so the two cannot disagree. Its directory is in `claudeDenyList` like the other write sockets'. A worker that already exists in `harness.claude.worker_roots` is refused (`exists`), and one add runs at a time (`busy`), because a rollback must never remove an older worker. **Single writer (C P2-1 of #1477):** the config is one file edited by read-modify-write with no file lock, so the Bridge's own writers are serialised by the one `busy` flag: a service whose socket is on **starts busy** and `Resume` (which runs after the socket is open) releases it when it has finished, so a POST that arrives during `Resume` answers `409 busy` and writes nothing. **The CLI `cirak worker add` and `remove` take no lock** (unchanged by this PR): a CLI run on the host while the console adds a worker is another process editing the same file; the atomic replace and the backup keep the file valid, the last writer wins, and the operator who runs both at once is the one who must not.
- **No restart inside the request.** The Bridge answers `202 {"accepted":true,"worker":"<name>","restart":"pending"}`, then runs the **same flow as the CLI** (`runWorkerAdd` with `--no-wait --no-restart --json`: the clone, the private directories, the git identity, the links and the config keys; a login that is not done yet is a pending login, not a failure, and the page shows the links and polls the live state). A job record per worker (`<state>/cirak-worker-add/<name>.json`, `0600`) holds the phase (`running`, `restart_pending`, `restarting`, `done`, `rolled_back`, `failed`), a closed reason, the links and the logins seen; it holds no token, no output of a command and no configuration. The restart is handed to the existing restart path through a transient unit of the service manager (`systemd-run --user`, outside the Bridge's control group, so stopping the Bridge does not stop the restart); without it the add is rolled back and reported.
- **Health check and rollback.** The Bridge that starts after the restart runs `Resume`: for a job in `restarting` that is younger than 30 minutes it runs the worker checks of the doctor; a pass is `done`; a refusal takes the worker root out of the config again (the edit `cirak worker remove` makes, which touches no file of the worker), records `rolled_back` and asks for one more restart. A restart that cannot be requested is rolled back at once; a rollback that fails is `failed` with the reason `rollback_failed` and the page says to check the config by hand. An older job is only marked `failed` (`interrupted`). **Container mode has no restart path yet (A DQ-1 of #1476, a DESIGN-QUESTION for the maintainer, not decided here):** `prodWorkerRestart` needs `systemd-run --user`; a Cirak container has no user service manager, and D91's "existing restart/upgrade path with a health check" is not defined there (CC1 is experimental), so the action stays off in container mode until the maintainer says which path to use; this build invents none. **Limit:** a Bridge that never comes back cannot check itself; `cirak status` and `cirak doctor` show it, and the config backup the add wrote (`config.json.bak-<stamp>`) is the manual way back.
- **Audit.** One line per step with `event=worker_add`, `source=console_socket`, the operator, the worker, the step (`request`, `add`, `restart`, `health`, `rollback`), the outcome and a closed reason; at the gate `event=worker_add`, `source=console_gate`. Never the repository, a path, a token or a command's output.
- **The page.** `GET /workers/add` (the form, or the reason and the fallback) and `GET /workers/add/{name}` (the phase, the two logins and the links that are still needed, refreshing every 5 seconds while a phase is running); the dashboard stays read-only and renders only a GitHub link that starts with the token page and has the closed query characters. The script is the existing `dashboard-extensions.js` (one `fetch`, one POST per page, the gate's header, the shape of the name checked before sending); the 32 KiB cap of all page scripts was kept by shortening comments in `dashboard.js` and `dashboard-list.js`.
- **Terminal-free table of ADR-038 A2 (#1450):** "add a worker: console via D91 (different-user deployments only), otherwise `cirak worker add`".
