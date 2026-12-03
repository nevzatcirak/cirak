# ADR-034: Uninterrupted supervision — `wait_execution`, compact results, completion notifications (PROPOSED)

Date: 2026-12-03. Status: **PROPOSED** (maintainer direction **D48**, 2026-12-03; task #841). This document
changes no code, no deployment, no MCP wire behaviour and no other ADR. Every slice of section 8 takes
effect only when it is accepted and merged. Mandatory reviewers: **C** (B authored) and **A** for the
notifier secret handling (section 5).

Maintainer direction D48 (verbatim): "Harness işini bitirmiş gibi görünüyor; ne zaman kontrol etmeyi
planlıyordun? Kesintisiz akış için bir yöntem belirlemeliyiz." Maintainer addendum (verbatim):
"Harness'lardan alırken sadece ihtiyacın olan sonucu almalısın; her zaman bütün history'yi alırsan token
kullanımı çok artar."

The live trigger (planner-provided, **OBSERVED** on the live host): a Shyntr security scan
(`opencode:ses_dc4cb641…`, execution `78ed8e32…`) reached its terminal state at 09:29:58Z; the Chat
supervisor noticed only when the maintainer asked. In the same incident `get_execution_result` returned
about **1.5 MB** (the tool output of 79 messages), which overflows a Chat tool result. The goal is not
autonomy hidden inside the Bridge: it is a **bounded, explicit** way for the Chat agent to wait inside one
turn, for the operator to be told when work ends, and for the token cost of a result or a history read to
be proportional to what the caller needs.

Base inspected: `main` `c6d4ab9` (2026-12-03). Evidence marking follows ADR-030: **OBSERVED** = reproduced
in this repository or reported by the planner from the live host (the live execution is the planner's
report, not re-run here); **DOCUMENTED** = a cited repository contract or official page; **UNVERIFIED** =
neither, and the slice that must verify it is named.

## 0. Summary of the recommendations

1. **`wait_execution(execution_id, timeout_s ≤ 55, until: terminal|attention)`** — a bounded long-poll
   over the existing execution monitor. It returns as soon as the execution is terminal or needs
   attention (pending permission/question, suspected stall, unresolved outcome, unknown state) or the
   timeout passes, with the **status only** (never messages). The Chat agent loops on it inside one turn
   (section 2).
2. **Compact results** — `get_execution_result(execution_id, view: summary|final_text|full, max_bytes,
   cursor)`, default `summary` (final assistant text, diff stat, tool counts, errors, cost/tokens if
   declared) with a hard 16 KiB cap; `full` is paginated (≤ 64 KiB per page) with an opaque cursor. The
   current 1.5 MB default is removed (section 3).
3. **Token economy is a first-class requirement** — `read_session_history` defaults to `limit=5` and
   `parts=text_only` (text/reasoning and tool metadata only; tool input/output/error dropped);
   `parts=all` and larger pages are explicit opt-ins. The tool descriptions and server instructions say
   status → summary → targeted history, never a full transcript (section 4).
4. **Completion notifications** — an optional notifier on terminal/attention transitions, off by default,
   with a **file-referenced** secret and a fixed, content-free payload (session/execution id, state,
   console link; never prompt, output, tool text or title). Recommended transport: a generic HTTPS
   webhook (the same payload reaches ntfy/Telegram/email through the operator's own bridge), with an
   ntfy URL adapter for the simplest setup (section 5).
5. **Supervisor continuation** — **defer** a scheduler inside the Bridge. Claude Chat cannot wake itself
   and the Bridge must not invent hidden autonomy. S4 documents the minimal **external** supervisor
   contract (operator-owned plan file, iteration/wall/cost budgets, stop conditions, human approvals per
   D47) and an example; the user (or the desk tick) owns the schedule (section 6).

Four slices carry the work (section 8); five maintainer questions with recommendations are section 9.

## 1. Measured starting point

| Fact | Where (base `c6d4ab9`) |
| --- | --- |
| `get_execution_result` returns `Result{Execution, Messages}` where `Messages` is the execution's **whole** captured message list. | `internal/mcp/server.go:339-343`, `internal/mcp/tools.go:92-96` |
| `Manager.Result` copies `x.messages`; the monitor accumulates them for the run's lifetime. | `internal/execution/manager.go:721-737`, `internal/execution/reconcile.go:342-361` |
| `read_session_history` with no `limit`/`before` calls the **full** `Client.History` (`GET /session/:id/message`, no bound); with a limit it uses `HistoryPage` (client cap 200, 8 MiB response). | `internal/mcp/server.go:276-283`, `internal/adapters/opencode/client.go:241-248,345-370` |
| The only supervision tools are one-shot `get_execution_status` / `get_execution_result`; there is no wait/event tool. The MCP handler answers JSON (not an event stream). | `internal/mcp/server.go:389`, `:317-343`; ADR-029 §0 |
| The execution monitor already polls `observe`/`probe` on an interval and knows terminal states, `PendingPermission`, `Liveness.StallSuspected` and `Unresolved`. | `internal/execution/manager.go:264,552-660`; `internal/execution/manager.go:97-108`; `internal/execution/liveness.go:31-72` |
| There is **no** notifier, webhook, ntfy, Telegram or mail code in the repository, and no `console.public_url`. | repository search; `internal/config/schema.go:107-117` |
| The console route for one session is `GET /session/<harness>/<id>` (HTML) and `/api/session/<harness>/<id>` (JSON), behind the console gate. | `internal/dashboard/handler.go:87-123`; ADR-031 S4 |
| The tool surface is pinned by an exact-list test; `wait_execution` is a new tool and updates it. | `internal/mcp/admin_surface_test.go:13-14` |
| The design contract is `docs/CONTRACTS.md`; `get_execution_result` currently **requires** `messages`, and `read_session_history` accepts `limit`/`before`. | `docs/CONTRACTS.md:19-44,83-86` |
| The roadmap already states: **"Do not assume automatic Chat wake-up, push notification or endless polling. Specify bounded active-turn polling and an explicit user follow-up/reconnect path."** | `docs/ROADMAP.md:331` |
| ADR-024 S1 exposes `pending_permission`/`pending_permission_count` while `waiting_for_permission`; ADR-024 A2 (D47) is the proposed Chat answer path. | `internal/execution/manager.go:97-108`; ADR-024; open PR #840 |
| The run and its messages are **memory only**; a Bridge restart loses them and the generation token expires a stale reference (ADR-010/011). | ADR-010/011; `internal/execution/manager.go:133-160` |

The existing fences are the right ones to extend: the bearer single principal, the per-session
admission, the single-writer guard, the report-only liveness, the in-memory execution record and the
console gate. Nothing below weakens one.

## 2. Item 1 — `wait_execution`

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) | Keep one-shot `get_execution_status` and let Chat guess a polling interval. | **Rejected.** The live incident is exactly this: the agent stops looking or looks at the wrong time; an idle-turn guess has no bound and burns tool calls. |
| (b) | Add an SSE/streamable event channel for executions. | **Rejected for S1.** The MCP handler is a strict single-JSON response (`JSONResponse: true`, ADR-009); an event stream is a new transport contract and a new failure surface. A bounded long-poll fits the existing tool-call model. |
| (c) | **Bounded long-poll**: the server subscribes to the run's existing monitor, returns on a terminal/attention transition or at the timeout, status only. | **Recommended.** One in-flight read per call, no busy loop, no new native read, no state change; the Chat loops inside one turn; the protocol stays one JSON response. |

### Recommendation

Input:

- `execution_id` (required; the existing `executionId` shape).
- `timeout_s` integer, **1..55**, default **25**. The 55 s maximum is the task's bound; the exact Chat/MCP
  per-call client limit is **UNVERIFIED** here, so the value leaves margin under a 60 s client timeout and
  is capped on the server, never trusted from the client.
- `until` enum `terminal|attention`, default **`attention`**. `terminal` waits for a terminal state only;
  `attention` also returns when a human decision or a stall needs the operator.

Output — the same status shape as `get_execution_status` (the `execution` object), plus:

```
{"execution": {...}, "wait": {"reason": "terminal|attention|timeout",
 "attention": "permission|question|stall|unresolved|unknown" (attention only),
 "waited_ms": <int>}}
```

- **Never** messages, parts, prompt or output text.
- `attention` is a **closed set**: `waiting_for_permission` or a live `pending_permission` count
  (ADR-024); a future answerable question (ADR-024 A2/D47) when it lands; `liveness.stall_suspected`
  (ADR-017); `unresolved` (unknown outcome); state `unknown`. `stall_suspected` is report-only and never
  success or failure (ADR-017), so it only wakes the caller; it never changes the state.
- A terminal state (`completed|failed|interrupted`) returns immediately with `reason=terminal`.
- The timeout returns the current snapshot with `reason=timeout`; the caller may loop. There is no
  "completed" fabricated from a timeout.

Server mechanics:

- The monitor (`Manager.work`/`observe`) already changes the run view under `run.mu`. Add **one per-run
  wake channel** (closed and replaced under `run.mu` on every view change, or a `sync.Cond`): `Wait`
  takes a snapshot, checks terminal/attention, then selects on `ctx.Done`, a `time.Timer`, and the wake
  channel, and re-snapshots. No polling loop, no ticker, no manager lock held while waiting; the monitor
  never blocks on a waiter.
- **No new native read.** The wait reads the in-memory execution record; it does not call
  `get_execution_status`'s refresh. A caller that needs a fresh native probe still calls
  `get_execution_status`.
- **Admission first**, exactly as the other execution tools: the execution's session must still be in
  the ACL and the caller must be admitted; an unknown execution is `NOT_FOUND`, a non-admitted session
  is `FORBIDDEN`/`NOT_FOUND` before any wait. A wait is not a guard and never holds one; `interrupt_execution`
  and `reply_permission` keep working while a wait is in flight.
- **Concurrency bound**: at most **4** active waits per authenticated principal (the server is
  single-principal today, so the cap is enforced per server; `limits.wait_max` if made configurable, a
  constant in S1 is acceptable), and **one per execution** — a second wait on the same execution
  returns `SESSION_BUSY`/`BUSY_WAIT` with a retry hint. The cap is a resource guard, not an authorization
  rule; a rejected wait changes nothing.
- A restart loses the run (memory only): `NOT_FOUND` after restart; the client re-discovers and starts a
  new execution (ADR-010/011). This is not a retry of an uncertain mutation.
- The tool is read-only and additive; the MCP tool list test, `docs/CONTRACTS.md` and the server
  instructions are updated in S1.

### Security and invariants

- Read-only: no state, guard, permission, audit or native write changes. One request goroutine is held
  for at most 55 s; the cap bounds that.
- No transcript or native content; the response is the existing status object.
- No hidden autonomy: the wait is inside a Chat tool call; nothing acts while the user is away.
- The per-execution admission prevents a wait on another session's execution; the existing execution
  tools already authorize the session before every call.

### RED-first tests and mutants (S1)

RED: a fake monitor reaches `completed` before the timeout → returns `terminal` early; reaches
`waiting_for_permission` → returns `attention=permission`; a suspected stall → `attention=stall`; no event
→ `timeout` at the bound; unknown id → `NOT_FOUND`; a non-admitted session → refused before the wait; the
response contains no messages; two waits on one execution → the second `BUSY_WAIT`; six concurrent waits →
the cap; the request context cancel returns promptly; no manager/extend lock is held (a concurrent
`Send`/`Interrupt` completes); no extra native read (the fake counts `Get` calls).

Mutants: a busy poll without the wake channel (a snapshot-count test); a wait that returns messages (a
no-messages test); `attention` ignores permission; a timeout longer than 55; a wait that holds the
manager lock (a concurrent-send test); a wait on a non-admitted execution (admission test).

## 3. Item 2 — compact results

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) | Keep `get_execution_result` as the full `messages` array and let the client truncate. | **Rejected.** The 1.5 MB result is transferred, serialized and counted by the model before any truncation; it is the incident. |
| (b) | Replace the result with a summary only. | **Rejected.** The final text and evidence detail are sometimes needed; removing `full` makes a targeted deep read impossible. |
| (c) | **Views**: `summary` (default), `final_text`, `full` paginated with a cursor and a per-page byte cap. | **Recommended.** The default is bounded; the detail stays available page by page; no new native read. |

### Recommendation

Input:

- `execution_id` (required).
- `view` enum **`summary|final_text|full`**, default **`summary`**.
- `max_bytes` integer, default **16384**, max **65536**; the summary has a hard **16 KiB** cap regardless
  of `max_bytes` (the cap is a bound, not a suggestion); `full` pages honor `max_bytes` up to 64 KiB.
- `cursor` opaque (only with `view=full`; empty for the first page).

Output:

```
{"execution": {...},
 "view": "summary|final_text|full",
 "summary": {...} (summary/final_text),
 "messages": [...] (full only; empty for summary/final_text),
 "next_cursor": "..." (full only, when more),
 "truncated": bool,
 "bytes": <marshaled size>}
```

`summary` fields (all derived from the run's own captured messages and `Execution`, no invention):

- `state`, `started_at`, `updated_at`, `ended_at`, `error` (the existing `Execution` fields).
- `final_text`: the text of the last completed assistant message, each part capped at 8 KiB and the whole
  at 16 KiB; a truncation marker with the dropped byte count when cut. The source message id is included
  (an id, not content).
- `diff_stat`: from the user prompt message's `info.summary.diffs` (ADR-023 §1.2): file count,
  additions, deletions, and `computed` (present) vs `not_computed` (absent); **never a patch**.
- `tool_calls`: `[{tool, status, count}]` parsed from the parts; no tool input, output, title, path or
  time. A tool with no state is counted under `unknown`.
- `errors`: `execution.error`, `unresolved` (closed reason), `local_failure` (closed code), `permission_rejection`
  (closed), `exit` (Claude closed class); never raw provider text.
- `cost`: `cost_usd_reported` when the harness declares it; `tokens` only from a declared `step-finish`
  part (OpenCode) — omitted when absent, never estimated. Unknown is omitted, not zero.
- `message_count` and the `truncated`/`bytes` envelope.

`final_text`: only `final_text` plus the execution identity, capped like the summary.

`full`:

- Pages over the run's stored `x.messages` (no native re-read; the run is memory).
- Each page's **marshaled** size is at most `max_bytes` (≤ 64 KiB); a page ends before a message that
  would exceed it (the message is atomic; an oversized message is a single-page marker).
- The cursor is opaque, at most 512 bytes, and bound to the execution id, the page index and a per-process
  random generation; it contains no time, no session content and no secret. A malformed, foreign or
  expired cursor is `INVALID_INPUT`; a stale one after a restart is `NOT_FOUND` (the run is gone).
- No native read, no guard change; the same message content the operator was already authorized to read.

The current `messages` output becomes `view=full`; the default `summary` is a **contract change** and
S2 updates `docs/CONTRACTS.md`, the output schema and the server instructions. The current `Result` field
`messages` stays for `view=full` (compatibility); `summary`/`final_text` return `messages: []`.

### Security and invariants

- The summary and the full pages are the same data the operator is already authorized to read; no new
  authority and no new native read.
- The 16 KiB/64 KiB caps are hard; the summary is computed before any transport, so a huge execution
  cannot recreate the 1.5 MB incident.
- Redaction is unchanged: the MCP result is the operator's own read (the dashboard redactor remains the
  S4 surface). The notifier, not the result, is the content-free surface (section 5).
- The cursor carries no secret; forging it changes only which page of the same execution is returned.

### RED-first tests and mutants (S2)

RED: the planner's shape (79 messages, ~1.5 MB of tool outputs) → the default summary is **< 16 KiB**;
the summary contains the final text, diff stat, tool counts and errors; a `view=final_text` response is
bounded; a `view=full` page is ≤ 64 KiB and the cursor resumes exactly; a bad/foreign/stale cursor is
refused; the summary contains no `messages`; a 5 MB final text is truncated with the byte count; the
marshaled summary is measured, not estimated.

Mutants: the summary includes all messages (size test); `full` is unbounded (page test); the cursor is an
index without the execution/generation (foreign-cursor test); the summary invents tokens (golden); the
diff stat is read from the assistant instead of the user message (golden); `max_bytes` is ignored.

## 4. Item 3 — token economy (`read_session_history` and the instructions)

D48 addendum (a)–(e) makes token economy a first-class requirement. S3 covers (b), (d) and (e);
S2 covers (a); S1 covers (c) (`wait_execution` returns status only).

### Recommendation

- `HistoryInput` gains `parts` enum **`text_only|all`**, default **`text_only`**.
  - `text_only` keeps `text`/`reasoning` parts and the **tool metadata** (`id`, `type: "tool"`, `tool`,
    `status`); it drops tool `input`, `output`, `error`, `title`, `metadata`, `time` and any other
    part payload. A tool call stays visible as a name/status, never as its output.
  - `all` is the current raw native shape, explicit opt-in.
  - For Claude, the Bridge-normalized part is the record's API whitelist (`claudecode.Record.API`);
    `text_only` drops `content` (tool result), `block.input` and other payload fields and keeps the
    prompt text, `block.text` and the tool name/state. `all` keeps the record's current form.
- The default limit becomes **5** (not the full list): `limit=0`/omitted → 5; `limit` 1..200; a `before`
  cursor pages; the former "omit pagination for the full legacy list" path is removed. The Claude path
  slices the last `limit` records as today; it has no cursor (unchanged).
- The response stays the `History` shape (`messages`, `next_cursor`, and for Claude the
  `history_complete`/`history_truncated` flags), with the `text_only` messages substituted.
- The **tool descriptions and server instructions** say, in one sentence each: call
  `get_execution_status`/`wait_execution` for status; `get_execution_result` `summary` for the result;
  `read_session_history` `limit` 5 and `text_only` for what the summary cannot answer; use `view=full`
  or a larger history page only when needed; never request a whole transcript. The descriptions are
  part of the S2/S3 contract bump.
- The **golden** test is the planner's live shape: a 79-message, ~1.5 MB execution; the default
  `get_execution_result` summary and the default `read_session_history` page are each **< 16 KiB**, with
  no tool output. A second golden covers a 5 MB tool output in one history page.

### Security and invariants

- `text_only` removes data (tool outputs) rather than exposing more; the default is smaller.
- No new read path: the OpenCode path uses the same `History`/`HistoryPage`; the Claude path uses the
  same store read. The 200-message/8 MiB native bounds are unchanged.
- The caller can still opt into `parts=all` for the operator's own diagnostics; the choice is visible in
  the request, not silently widened.

### RED-first tests and mutants (S3)

RED: default `read_session_history` is 5 messages and text_only; a 1.5 MB tool-output history returns
< 16 KiB; `parts=all` returns the tool output; `text_only` keeps the tool name/status and drops the
output; the OpenCode and Claude paths both obey; the default is not the full list; the cursor still
pages; the description/instructions contain the sequence. Mutants: default full; `text_only` keeps
`output`; the limit ignored; the parts filter drops the message rather than the payload; Claude output
leaks.

## 5. Item 4 — completion notifications

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| ntfy | One HTTP POST to a topic URL; the topic URL is the secret; no account. | **Good minimal option.** Recommended as the first adapter and the simplest live setup. |
| Generic webhook | One HTTPS POST of the fixed JSON with an optional `Authorization: Bearer` from a file; the receiver fans out to Telegram, mail or a chat bridge. | **Recommended primary.** One transport, one secret file, no per-provider code; ntfy is reachable through it too if the receiver relays. |
| Telegram bot / SMTP | Native integrations. | **Not in S4.** New SDK/credentials/protocol per provider; a webhook/ntfy bridge is smaller and off the hot path. |
| No push, only `wait_execution` | The Chat/user polls. | **Insufficient for "away".** The user is not in the Chat turn; a pushed notice is the point. Keep the poll for the active turn. |

### Recommendation

- Optional notifier, **off by default**, on **terminal/attention** transitions only (the same closed
  reason set as `wait_execution`), at most once per `(execution_id, event)`.
- Config (new, S4): `notify.kind` (`none|webhook|ntfy`, default `none`); `notify.url_file` (0600 file,
  a file reference, never a config value); `notify.token_file` (webhook bearer, also a file reference);
  `notify.timeout_s` default 3; `notify.queue` default 8. A webhook/ntfy kind without a readable,
  correctly-permissioned file is a **startup error** (explicit opt-in fails closed); `none` needs no file.
  The file lives outside every lifecycle/clone root and inside `harness.claude.deny_paths` (Claude
  single-user). `config check`/`doctor` name the file and the problem, never its content or URL.
- Payload (fixed, ≤ 2 KiB, content-free):

```
{"v":1,"event":"execution.terminal|execution.attention",
 "execution_id":"...","session_id":"opencode:...|claudecode:...",
 "state":"...","attention":"permission|question|stall|unresolved|unknown" (attention only),
 "console_url":"https://<console.public_url host>/session/<harness>/<id>",
 "at":"RFC3339"}
```

  Nothing else: no prompt, assistant text, tool name/title/output, error text, model, agent, path or
  token. The `console_url` is informational and does **not** bypass the gate; it carries no signed
  token or capability. `console.public_url` is a new optional key (https only; host must be one of
  `console.hosts`; no userinfo/port/path/query/fragment); a `notify.kind` other than `none` requires it
  (the payload always carries the link; a missing public URL is a startup error, fail closed). The live
  value is `https://console.nevzatcirak.com`.
- Delivery: one bounded worker goroutine and a buffered queue; a full queue drops with one rate-limited
  log line (never blocks the monitor or a run); one HTTP attempt with a 3 s timeout, TLS verification,
  **no redirects** (a redirect is a failure), and a 2xx required; a failure logs `{kind, outcome,
  status}` without the URL, body or secret; no retry storm (the next `wait_execution`/status is the
  recovery path). Shutdown drains the queue for a bounded interval and then stops.
- The notifier is a push to an **operator-chosen endpoint**; it never acts, never wakes the Chat and
  never changes an execution. It is not an approval channel (D47 approvals stay human).

### Security and invariants

- The URL/token are **file references**, 0600, outside roots, never printed, never in argv or the config
  file, never in the payload or a log.
- The payload carries only ids/state/link; the session/execution id and state are the minimum needed to
  act; no transcript or prompt.
- TLS verification, no redirects, a fixed host, a small timeout and a queue bound; the monitor's critical
  path is untouched.
- Off by default; an explicit misconfiguration fails closed at start.

### RED-first tests and mutants (S4)

RED: a terminal event produces the exact golden payload; an attention event carries the closed
`attention`; a payload golden with a hostile session id/title/prompt is still content-free; `kind=none`
sends nothing; a failing endpoint does not block a `Send`/`interrupt` (the monitor completes within the
bound); a full queue drops and logs once; the secret never appears in the formatted log; a redirect is a
failure; a 0600 check is enforced; `console_url` is omitted when unset and rejected when the host is not
in `console.hosts`.

Mutants: add `prompt`/`output`/`title` to the payload (content test); log the URL/token (log test);
synchronous send inside the monitor (blocking test); infinite retries (count test); notifier on by
default; a request header/Host injected into the link (host test).

## 6. Item 5 — supervisor continuation

**Recommendation: defer an in-Bridge scheduler.** The Bridge must not gain hidden background autonomy
and Claude Chat cannot invoke itself (D48 and `docs/ROADMAP.md:331`). The supported way to continue a
multi-step plan while away is an **external** scheduler the user owns — the same pattern as the desk
tick — driving the existing MCP tools; S4 documents the minimal contract and an example, with no new
Bridge scheduler.

Minimal external contract (runbook, S4):

- A plan file the **operator** owns (outside the roots; no secret): `session_id`, the goal, the ordered
  steps, the acceptance, `max_iterations` (default 20), `max_wall_minutes` and `max_cost_usd` (when the
  harness declares cost), and `stop_on: [terminal, attention]`.
- The loop: `send_prompt` once (with the plan's prompt) or resume the known session → `wait_execution`
  (`until=attention`) → on terminal, `get_execution_result(view=summary)`; on attention, **stop and
  notify the human** (the notifier) — never auto-approve; on timeout, the bounded loop continues until
  the budgets/stop conditions.
- One supervisor per session (an operator lock file); the token and connector are the operator's
  existing ones; the supervisor runs as the user, never root; the plan is data, not authority; every
  permission/approval stays human per D47; the approval path remains ADR-024 A2, not this ADR.
- The example is a shell/systemd timer (or the desk tick) that calls the MCP endpoint; the Bridge is not
  in the scheduling path.

Rejected alternatives: an in-Bridge scheduler (hidden autonomy, new authority, token cost, the ROADMAP
line, D47 approval constraints); a Chat self-prompt/auto-continue (Chat cannot wake itself); a wait that
never ends (endless polling; the ROADMAP forbids it).

S4 RED/docs: a runbook test pins the contract lines (plan fields, max iterations, stop conditions,
human approval, no root, one supervisor); an example fixture; no code path in the Bridge schedules a
prompt.

## 7. Invariants and amendments

- **No hidden background autonomy.** The notifier only pushes an operator notice; `wait_execution` is a
  bounded read inside a Chat turn; the supervisor is external and explicit.
- **Chat cannot wake itself.** The active-turn loop is bounded (≤ 55 s per call); the away path is a
  pushed notice or the user's external supervisor.
- **No new authority.** `wait_execution` is read-only and admitted like the other execution tools; the
  summary/full/history views return only data the caller could already read; the notifier has no tool or
  approval path.
- **Single writer, guard, audit and permission contracts unchanged** (ADR-010/011/020/022/024).
- **No secret in any output/log/notification/cursor**; file references only (ADR-019/027/031).
- **Hard bounds** (55 s wait, 4 waits, 16 KiB summary, 64 KiB full page, 5 history messages, 2 KiB
  notification); a bound hit is an explicit timeout/truncation, never a silent partial.
- **Fail closed**: a notifier config error with an explicit kind fails start; a bad cursor is
  `INVALID_INPUT`; an unknown execution `NOT_FOUND`; a timeout is not a completion.
- **Contract changes** (S2/S3): `docs/CONTRACTS.md` input/output schemas, the `get_execution_result`
  default, `read_session_history` defaults/`parts`, a new `wait_execution`, the MCP tool surface test
  and the server instructions. No other ADR amendment is required; the console link uses the S4 route.
  If the desk prefers no contract break, the fallback is `view=full` default with a deprecation notice
  and `summary` opt-in (question 1).
- ADR-024 A2 (D47) remains the approval/question design; `wait_execution` only reports the attention.

## 8. Slices (≤ 4), RED-first

| Slice | Scope | RED-first tests | Mutants (examples) | Acceptance |
| --- | --- | --- | --- | --- |
| **S1 `wait_execution`** | Per-run wake channel + `Manager.WaitExecution`; MCP tool; attention set; 25/55 s; 4 waits/1 per execution; tool surface/instructions. | Terminal early, permission early, stall early, timeout, unknown/non-admitted, no messages, cap, cancel, concurrent Send/Interrupt not blocked, no extra native read. | Busy poll; transcript in response; attention misses permission; >55 s; holds manager lock; admits a foreign execution. | The fake-monitor suite green; the exact tool list updated; the contract input added; no message in the output. |
| **S2 compact results** | `view`/`max_bytes`/cursor; summary builder; final_text; full pages; 16/64 KiB; contract/instructions. | 79 messages/1.5 MB → summary <16 KiB; final_text bound; full page ≤64 KiB + resumable; bad/foreign/stale cursor; no messages in summary; 5 MB text truncates; marshaled measurement. | Summary includes messages; unbounded full; index-only cursor; invented tokens; wrong diff source; ignored `max_bytes`. | Golden 1.5 MB; page/cursor tests; `docs/CONTRACTS.md` and the instructions updated. |
| **S3 token economy history** | `parts` enum/default; default limit 5; OpenCode/Claude filters; descriptions/instructions; golden 1.5 MB and 5 MB. | Default 5/text_only; 1.5 MB → <16 KiB; `all` shows output; metadata kept; both harnesses; cursor; old full path removed. | Default full; output leaks; limit ignored; drops the message; Claude output leaks. | Golden; both harnesses; contract/description updated. |
| **S4 notifications + supervisor doc** | `internal/notify` (webhook/ntfy), config file refs, payload, queue/timeout, console link; runbook/example. | Payload golden; content-free; off by default; failure not blocking; queue full; no secret in logs; redirect failure; 0600; link host; runbook contract lines. | Content added; secret logged; synchronous/blocking send; retry storm; on by default; request header in link. | Golden/no-content/no-block suite; the runbook test; no in-Bridge scheduler. |

S1/S2 both touch the execution manager/read path; they can land in either order. S3 is independent. S4
uses the same terminal/attention transition as S1 (the observer can be shared). Each slice adds its
RED test before the code (where a slice changes a default, the test asserts the new default and the old
behaviour fails).

## 9. Questions for the maintainer (≤ 5), with recommendations

1. **`get_execution_result` default `summary` is a breaking change.** Accept it (recommended: summary
   default, 16 KiB hard cap, `full` opt-in with pages, update `docs/CONTRACTS.md`), or keep `full` as
   the default for one release with `summary` opt-in? Recommendation: **summary default now**; the
   current 1.5 MB default is the incident.
2. **`read_session_history` default 5 + `text_only` is a breaking change.** Accept it (recommended), or
   keep the full/raw default and only document `parts=text_only`? Recommendation: **new defaults now**;
   `parts=all`/larger pages remain available; update the contract.
3. **Notification transport.** Recommended: **generic HTTPS webhook as the primary** (file-referenced
   URL and optional bearer) plus an **ntfy URL adapter**; the operator's receiver fans out to Telegram or
   mail. Alternatives: ntfy-only, native Telegram/SMTP. Which endpoint/secret file will the live host
   use, and is `console.public_url = https://console.nevzatcirak.com` correct?
4. **`wait_execution` defaults.** Recommended: 25 s default, 55 s maximum, `until=attention` default,
   4 active waits per server and 1 per execution; the attention set is
   permission/question/stall/unresolved/unknown. Approve, or change the bound/cap?
5. **Supervisor.** Recommended: **defer** an in-Bridge scheduler and ship the external contract +
   runbook/example in S4; the user or the desk tick runs it, approvals stay human (D47). Alternative:
   build an in-Bridge scheduler (not recommended: hidden autonomy, new authority, token cost). Approve
   the deferral?

## 10. Evidence and sources

- Repository facts above are **OBSERVED** in `c6d4ab9`; the live 1.5 MB/79-message result and the
  09:29:58Z completion are the planner's **OBSERVED** report, not re-run here.
- `docs/ROADMAP.md:331` (**DOCUMENTED**): no assumed Chat wake-up, push notification or endless polling;
  bounded active-turn polling and an explicit user follow-up.
- ADR-009 (JSON MCP handler), ADR-010/011 (memory execution/idempotency), ADR-017 (report-only
  liveness), ADR-019/027 (file-referenced secrets), ADR-023 §1.2 (diff summary presence), ADR-024 S1/A2
  (pending permission, D47), ADR-031 S4 (console session route/Host gate): **DOCUMENTED**.
- The 55 s maximum is the task's design bound; the actual Chat/MCP client timeout is **UNVERIFIED**
  (no official page was fetched for this ADR). The slice keeps the server bound and does not rely on
  the client limit.
- No live host, Bridge, OpenCode, Claude CLI, console, proxy, tunnel or connector was contacted; no
  credential or provider/harness config file was read; no code, deployment or release was changed.
